package main

import (
	"bytes"
	"compress/gzip"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"hash/fnv"
	"io"
	"io/fs"
	"log"
	mrand "math/rand/v2"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

//go:embed index.html
var indexHTML []byte

// Tamaño máximo de un test: se aplica al subir y al leer (evita cargar en RAM
// archivos enormes que alguien deje en la carpeta de datos).
const maxQuiz = 4 << 20

var (
	root    = env("DATA_DIR", "/data")
	gz      []byte
	etag    string
	csp     string
	errPath = errors.New("ruta no válida")
)

func env(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

// writeToken devuelve la clave de edición. Admite QUIZES_WRITE_TOKEN_FILE para
// leerla de un secreto de Docker en lugar de una variable de entorno.
var writeToken = sync.OnceValue(func() string {
	if f := os.Getenv("QUIZES_WRITE_TOKEN_FILE"); f != "" {
		if b, err := os.ReadFile(f); err == nil {
			return strings.TrimSpace(string(b))
		}
		log.Println("no se pudo leer QUIZES_WRITE_TOKEN_FILE; modo solo lectura")
		return ""
	}
	return os.Getenv("QUIZES_WRITE_TOKEN")
})

// clean convierte la ruta del cliente en una ruta relativa dentro de la
// biblioteca. Rechaza "..", nombres ocultos (".git", temporales ".quiz-…"),
// caracteres de control y nombres absurdamente largos. os.Root impide además
// escapar por enlaces simbólicos.
func clean(p string) (string, error) {
	p = strings.ReplaceAll(p, "\\", "/")
	if len(p) > 1024 {
		return "", errPath
	}
	c := path.Clean("/" + p)[1:]
	if c == "" {
		return "", nil
	}
	for _, part := range strings.Split(c, "/") {
		if part == "" || part[0] == '.' || len(part) > 255 {
			return "", errPath
		}
		for _, r := range part {
			if unicode.IsControl(r) {
				return "", errPath
			}
		}
	}
	return filepath.FromSlash(c), nil
}

type Question struct {
	Q           string          `json:"q"`
	Options     []string        `json:"options"`
	Answer      json.RawMessage `json:"answer"`
	Explanation string          `json:"explanation,omitempty"`
}
type Quiz struct {
	Title     string     `json:"title"`
	Questions []Question `json:"questions"`
}

func validate(q *Quiz) string {
	if strings.TrimSpace(q.Title) == "" {
		return "falta 'title'"
	}
	if len(q.Questions) == 0 {
		return "no hay preguntas"
	}
	for i, x := range q.Questions {
		n := strconv.Itoa(i + 1)
		if strings.TrimSpace(x.Q) == "" || len(x.Options) < 2 {
			return "pregunta " + n + ": falta 'q' o hay menos de 2 'options'"
		}
		if len(x.Options) > 26 {
			return "pregunta " + n + ": máximo 26 opciones"
		}
		var one int
		var many []*int
		if string(bytes.TrimSpace(x.Answer)) == "null" || len(bytes.TrimSpace(x.Answer)) == 0 {
			return "pregunta " + n + ": falta respuesta"
		}
		if json.Unmarshal(x.Answer, &one) == nil {
			many = []*int{&one}
		} else if json.Unmarshal(x.Answer, &many) != nil || len(many) == 0 {
			return "pregunta " + n + ": 'answer' debe ser un número o una lista de números"
		}
		seen := map[int]bool{}
		for _, answer := range many {
			if answer == nil {
				return "pregunta " + n + ": falta respuesta"
			}
			a := *answer
			if seen[a] {
				return "pregunta " + n + ": respuesta duplicada"
			}
			seen[a] = true
			if a < 0 || a >= len(x.Options) {
				return "pregunta " + n + ": 'answer' fuera de rango"
			}
		}
	}
	return ""
}

type Entry struct {
	Path  string `json:"path"`
	Dir   bool   `json:"dir"`
	Title string `json:"title,omitempty"`
	N     int    `json:"n,omitempty"`
}

// Caché de título/nº de preguntas por archivo (solo relee si cambia tamaño o fecha).
type meta struct {
	mod, size int64
	title     string
	n         int
}

var (
	mu    sync.Mutex
	cache = map[string]meta{}
)

func openRoot(w http.ResponseWriter) *os.Root {
	data, err := os.OpenRoot(root)
	if err != nil {
		log.Println("biblioteca:", err)
		http.Error(w, "biblioteca no disponible", http.StatusServiceUnavailable)
		return nil
	}
	return data
}

// walk recorre la biblioteca saltando ocultos y enlaces simbólicos.
func walk(data *os.Root, dir string, fn func(p string, d fs.DirEntry) error) error {
	start := "."
	if dir != "" {
		start = filepath.ToSlash(dir)
	}
	return fs.WalkDir(data.FS(), start, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == start {
				return err
			}
			return nil
		}
		if p == "." {
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") || d.Type()&fs.ModeSymlink != 0 {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		return fn(p, d)
	})
}

func tree(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "método no permitido", http.StatusMethodNotAllowed)
		return
	}
	data := openRoot(w)
	if data == nil {
		return
	}
	defer data.Close()
	mu.Lock()
	defer mu.Unlock()
	out := []Entry{}
	seen := make(map[string]meta, len(cache))
	walk(data, "", func(p string, d fs.DirEntry) error {
		if d.IsDir() {
			out = append(out, Entry{Path: p, Dir: true})
			return nil
		}
		if !strings.HasSuffix(p, ".json") {
			return nil
		}
		fi, err := d.Info()
		if err != nil || !fi.Mode().IsRegular() {
			return nil
		}
		m, ok := cache[p]
		if !ok || m.mod != fi.ModTime().UnixNano() || m.size != fi.Size() {
			m = meta{mod: fi.ModTime().UnixNano(), size: fi.Size()}
			if fi.Size() <= maxQuiz {
				if f, err := data.Open(p); err == nil {
					// Decodifica en streaming: no guarda las preguntas, solo las cuenta.
					var q struct {
						Title     string
						Questions []struct{}
					}
					if json.NewDecoder(f).Decode(&q) == nil {
						m.title, m.n = q.Title, len(q.Questions)
					}
					f.Close()
				}
			}
		}
		seen[p] = m
		out = append(out, Entry{Path: p, Title: m.title, N: m.n})
		return nil
	})
	cache = seen
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(out)
}

func quiz(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Query().Get("path")
	f, err := clean(p)
	if err != nil || f == "" || !strings.HasSuffix(f, ".json") {
		http.Error(w, "la ruta debe acabar en .json", http.StatusBadRequest)
		return
	}
	data := openRoot(w)
	if data == nil {
		return
	}
	defer data.Close()
	switch r.Method {
	case http.MethodGet:
		file, err := data.Open(f)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer file.Close()
		if info, err := file.Stat(); err == nil && info.Mode().IsRegular() && info.Size() <= maxQuiz {
			w.Header().Set("Content-Type", "application/json")
			http.ServeContent(w, r, f, info.ModTime(), file)
		} else {
			http.NotFound(w, r)
		}
	case http.MethodPut:
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxQuiz))
		if err != nil {
			http.Error(w, "archivo demasiado grande (máx. 4 MB)", http.StatusRequestEntityTooLarge)
			return
		}
		var q Quiz
		if err := json.Unmarshal(body, &q); err != nil {
			http.Error(w, "JSON inválido: "+err.Error(), http.StatusBadRequest)
			return
		}
		if msg := validate(&q); msg != "" {
			http.Error(w, msg, http.StatusBadRequest)
			return
		}
		if err := saveQuiz(data, f, body); err != nil {
			log.Println("guardar", f+":", err)
			http.Error(w, "no se pudo guardar", http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	case http.MethodDelete:
		if fi, err := data.Lstat(f); err == nil && !fi.Mode().IsRegular() {
			http.Error(w, "no es un test", http.StatusBadRequest)
			return
		}
		if err := data.Remove(f); err != nil && !errors.Is(err, fs.ErrNotExist) {
			log.Println("borrar", f+":", err)
			http.Error(w, "no se pudo borrar", http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		http.Error(w, "método no permitido", http.StatusMethodNotAllowed)
	}
}

func saveQuiz(data *os.Root, name string, body []byte) error {
	dir := filepath.Dir(name)
	if err := data.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	var suffix [16]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return err
	}
	temp := filepath.Join(dir, ".quiz-"+hex.EncodeToString(suffix[:]))
	file, err := data.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	defer data.Remove(temp)
	_, err = file.Write(body)
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return data.Rename(temp, name)
}

func folder(w http.ResponseWriter, r *http.Request) {
	f, err := clean(r.URL.Query().Get("path"))
	if err != nil || f == "" {
		http.Error(w, "ruta inválida", http.StatusBadRequest)
		return
	}
	data := openRoot(w)
	if data == nil {
		return
	}
	defer data.Close()
	switch r.Method {
	case http.MethodPost:
		if err := data.MkdirAll(f, 0o755); err != nil {
			log.Println("carpeta", f+":", err)
			http.Error(w, "no se pudo crear la carpeta", http.StatusInternalServerError)
			return
		}
	case http.MethodDelete:
		if fi, err := data.Lstat(f); err == nil && !fi.IsDir() {
			http.Error(w, "no es una carpeta", http.StatusBadRequest)
			return
		}
		if err := data.RemoveAll(f); err != nil {
			log.Println("borrar carpeta", f+":", err)
			http.Error(w, "no se pudo borrar la carpeta", http.StatusInternalServerError)
			return
		}
	default:
		http.Error(w, "método no permitido", http.StatusMethodNotAllowed)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func move(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "método no permitido", http.StatusMethodNotAllowed)
		return
	}
	from, err1 := clean(r.URL.Query().Get("from"))
	to, err2 := clean(r.URL.Query().Get("to"))
	if err1 != nil || err2 != nil || from == "" || to == "" || to == from ||
		strings.HasPrefix(to, from+string(filepath.Separator)) {
		http.Error(w, "movimiento no válido", http.StatusBadRequest)
		return
	}
	data := openRoot(w)
	if data == nil {
		return
	}
	defer data.Close()
	mu.Lock()
	defer mu.Unlock()
	src, err := data.Lstat(from)
	if err != nil {
		http.Error(w, "no existe el origen", http.StatusNotFound)
		return
	}
	// Un test sigue siendo .json y una carpeta no puede parecer un test.
	if src.Mode().IsRegular() != strings.HasSuffix(to, ".json") {
		http.Error(w, "los tests deben acabar en .json y las carpetas no", http.StatusBadRequest)
		return
	}
	if _, err := data.Lstat(to); err == nil {
		http.Error(w, "ya existe algo con ese nombre en el destino", http.StatusConflict)
		return
	}
	if err := data.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		log.Println("mover", to+":", err)
		http.Error(w, "no se pudo crear el directorio", http.StatusInternalServerError)
		return
	}
	if err := data.Rename(from, to); err != nil {
		log.Println("mover", from, "->", to+":", err)
		http.Error(w, "no se pudo mover", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type mixQuestion struct {
	Question
	Src string `json:"src"`
	Si  int    `json:"si"`
}

// mix devuelve n preguntas al azar de todos los tests de una carpeta (o de toda
// la biblioteca). Usa muestreo por reservorio: lee los tests de uno en uno y solo
// conserva en memoria las n preguntas elegidas.
func mix(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "método no permitido", http.StatusMethodNotAllowed)
		return
	}
	dir, err := clean(r.URL.Query().Get("dir"))
	if err != nil {
		http.Error(w, "ruta inválida", http.StatusBadRequest)
		return
	}
	n, err := strconv.Atoi(r.URL.Query().Get("n"))
	if err != nil || n < 1 || n > 200 {
		http.Error(w, "n debe estar entre 1 y 200", http.StatusBadRequest)
		return
	}
	data := openRoot(w)
	if data == nil {
		return
	}
	defer data.Close()
	picked := make([]mixQuestion, 0, n)
	seen := 0
	err = walk(data, dir, func(p string, d fs.DirEntry) error {
		if d.IsDir() || !strings.HasSuffix(p, ".json") {
			return nil
		}
		fi, err := d.Info()
		if err != nil || !fi.Mode().IsRegular() || fi.Size() > maxQuiz {
			return nil
		}
		f, err := data.Open(p)
		if err != nil {
			return nil
		}
		var q Quiz
		err = json.NewDecoder(f).Decode(&q)
		f.Close()
		if err != nil || validate(&q) != "" {
			return nil
		}
		for i, x := range q.Questions {
			seen++
			item := mixQuestion{x, p, i}
			if len(picked) < n {
				picked = append(picked, item)
			} else if j := mrand.IntN(seen); j < n {
				picked[j] = item
			}
		}
		return nil
	})
	if err != nil {
		http.Error(w, "carpeta no encontrada", http.StatusNotFound)
		return
	}
	if len(picked) == 0 {
		http.Error(w, "no hay preguntas válidas en esa carpeta", http.StatusNotFound)
		return
	}
	mrand.Shuffle(len(picked), func(i, j int) { picked[i], picked[j] = picked[j], picked[i] })
	title := "Examen aleatorio · " + func() string {
		if dir == "" {
			return "toda la biblioteca"
		}
		return filepath.ToSlash(dir)
	}()
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(struct {
		Title     string        `json:"title"`
		Questions []mixQuestion `json:"questions"`
	}{title, picked})
}

func info(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]bool{"writable": writeToken() != ""})
}

// La interfaz se comprime una sola vez al arrancar y se sirve desde memoria.
// La CSP autoriza solo el script embebido mediante su hash SHA-256.
var scriptRe = regexp.MustCompile(`(?s)<script>(.*?)</script>`)

func initIndex() {
	var b bytes.Buffer
	z, _ := gzip.NewWriterLevel(&b, gzip.BestCompression)
	z.Write(indexHTML)
	z.Close()
	gz = b.Bytes()
	h := fnv.New64a()
	h.Write(indexHTML)
	etag = `"` + strconv.FormatUint(h.Sum64(), 36) + `"`
	hashes := ""
	for _, m := range scriptRe.FindAllSubmatch(indexHTML, -1) {
		sum := sha256.Sum256(m[1])
		hashes += " 'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
	}
	csp = "default-src 'none'; script-src" + hashes + "; style-src 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"
}

func index(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	h := w.Header()
	h.Set("ETag", etag)
	h.Set("Cache-Control", "no-cache")
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Vary", "Accept-Encoding")
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		h.Set("Content-Encoding", "gzip")
		w.Write(gz)
		return
	}
	w.Write(indexHTML)
}

func wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy", csp)
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=(), usb=()")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			h.Set("Cache-Control", "no-cache")
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				token := writeToken()
				if token == "" {
					http.Error(w, "biblioteca en modo solo lectura", http.StatusForbidden)
					return
				}
				if subtle.ConstantTimeCompare([]byte(token), []byte(r.Header.Get("X-Quiz-Write-Token"))) != 1 {
					http.Error(w, "clave de edición incorrecta", http.StatusUnauthorized)
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

func handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", index)
	mux.HandleFunc("/api/tree", tree)
	mux.HandleFunc("/api/quiz", quiz)
	mux.HandleFunc("/api/folder", folder)
	mux.HandleFunc("/api/move", move)
	mux.HandleFunc("/api/mix", mix)
	mux.HandleFunc("/api/info", info)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok")) })
	return wrap(mux)
}

func main() {
	health := flag.Bool("healthcheck", false, "comprueba que el servidor responde y sale")
	flag.Parse()
	// Por defecto solo escucha en este equipo; Docker fija ADDR=:8080.
	addr := env("ADDR", "127.0.0.1:8080")
	if *health {
		host := addr
		if strings.HasPrefix(host, ":") {
			host = "127.0.0.1" + host
		}
		c := http.Client{Timeout: 3 * time.Second}
		res, err := c.Get("http://" + host + "/healthz")
		if err != nil || res.StatusCode != http.StatusOK {
			os.Exit(1)
		}
		return
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		log.Println("no se pudo crear", root+":", err)
	}
	initIndex()
	log.Println("quizbox escuchando en", addr, "datos en", root, "edición:", writeToken() != "")
	server := &http.Server{
		Addr:              addr,
		Handler:           handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       20 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	log.Fatal(server.ListenAndServe())
}
