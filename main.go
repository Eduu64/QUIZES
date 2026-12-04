package main

import (
        "bytes"
        "compress/gzip"
        _ "embed"
        "encoding/json"
        "hash/fnv"
        "io"
        "log"
        "net/http"
        "os"
        "path/filepath"
        "crypto/rand"
        "crypto/subtle"
        "encoding/hex"
        "io/fs"
        "strconv"
        "strings"
        "sync"
        "time"
)

//go:embed index.html
var indexHTML []byte

var (
        root = env("DATA_DIR", "/data")
        gz   []byte
        etag string
)

func env(k, d string) string {
        if v := os.Getenv(k); v != "" {
                return v
        }
        return d
}

// Ruta del cliente -> ruta segura dentro de root (imposible salir con "..").
func safe(p string) string { return filepath.Clean(string(filepath.Separator) + p)[1:] }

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
                if x.Q == "" || len(x.Options) < 2 {
                        return "pregunta " + n + ": falta 'q' o hay menos de 2 'options'"
                }
                var one int
                var many []*int
                if string(bytes.TrimSpace(x.Answer)) == "null" {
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
                        if seen[a] { return "pregunta " + n + ": respuesta duplicada" }; seen[a] = true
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

func tree(w http.ResponseWriter, _ *http.Request) {
        data, err := os.OpenRoot(root)
        if err != nil {
                http.Error(w, "biblioteca no disponible", 503)
                return
        }
        defer data.Close()
        mu.Lock()
        defer mu.Unlock()
        out := []Entry{}
        seen := map[string]meta{}
        fs.WalkDir(data.FS(), ".", func(p string, d os.DirEntry, err error) error {
                if err != nil || p == "." {
                        return nil
                }
                rel := p
                if d.Type()&os.ModeSymlink != 0 { return nil }
                if d.IsDir() {
                        out = append(out, Entry{Path: rel, Dir: true})
                        return nil
                }
                if !strings.HasSuffix(rel, ".json") {
                        return nil
                }
                fi, err := d.Info()
                if err != nil {
                        return nil
                }
                m, ok := cache[rel]
                if !ok || m.mod != fi.ModTime().UnixNano() || m.size != fi.Size() {
                        m = meta{mod: fi.ModTime().UnixNano(), size: fi.Size()}
                        if b, err := data.ReadFile(p); err == nil {
                                var q struct {
                                        Title     string
                                        Questions []struct{}
                                }
                                if json.Unmarshal(b, &q) == nil {
                                        m.title, m.n = q.Title, len(q.Questions)
                                }
                        }
                }
                seen[rel] = m
                out = append(out, Entry{Path: rel, Title: m.title, N: m.n})
                return nil
        })
        cache = seen
        w.Header().Set("Content-Type", "application/json")
        json.NewEncoder(w).Encode(out)
}

func quiz(w http.ResponseWriter, r *http.Request) {
        data, err := os.OpenRoot(root)
        if err != nil {
                http.Error(w, "biblioteca no disponible", 503)
                return
        }
        defer data.Close()
        p := r.URL.Query().Get("path")
        if !strings.HasSuffix(p, ".json") {
                http.Error(w, "la ruta debe acabar en .json", 400)
                return
        }
        f := safe(p)
        switch r.Method {
        case "GET":
                file, err := data.Open(f)
                if err != nil {
                        http.NotFound(w, r)
                        return
                }
                defer file.Close()
                if info, err := file.Stat(); err == nil && info.Mode().IsRegular() {
                        http.ServeContent(w, r, f, info.ModTime(), file)
                } else {
                        http.NotFound(w, r)
                }
        case "PUT":
                body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4<<20))
                if err != nil {
                        http.Error(w, "archivo demasiado grande (máx. 4 MB)", 413)
                        return
                }
                var q Quiz
                if err := json.Unmarshal(body, &q); err != nil {
                        http.Error(w, "JSON inválido: "+err.Error(), 400)
                        return
                }
                if msg := validate(&q); msg != "" {
                        http.Error(w, msg, 400)
                        return
                }
                if err := saveQuiz(data, f, body); err != nil {
                        http.Error(w, "no se pudo guardar", 500)
                        return
                }
                w.WriteHeader(204)
        case "DELETE":
                if err := data.Remove(f); err != nil && !os.IsNotExist(err) {
                        http.Error(w, "no se pudo borrar: "+err.Error(), 500)
                        return
                }
                w.WriteHeader(204)
        default:
                http.Error(w, "método no permitido", 405)
        }
}

func saveQuiz(data *os.Root, name string, body []byte) error {
        dir := filepath.Dir(name)
        if err := data.MkdirAll(dir, 0o755); err != nil { return err }
        var suffix [16]byte
        if _, err := rand.Read(suffix[:]); err != nil { return err }
        temp := filepath.Join(dir, ".quiz-" + hex.EncodeToString(suffix[:]))
        file, err := data.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
        if err != nil { return err }
        defer data.Remove(temp)
        _, err = file.Write(body)
        closeErr := file.Close()
        if err != nil { return err }
        if closeErr != nil { return closeErr }
        return data.Rename(temp, name)
}

func folder(w http.ResponseWriter, r *http.Request) {
        data, err := os.OpenRoot(root)
        if err != nil {
                http.Error(w, "biblioteca no disponible", 503)
                return
        }
        defer data.Close()
        f := safe(r.URL.Query().Get("path"))
        if f == "" {
                http.Error(w, "ruta inválida", 400)
                return
        }
        switch r.Method {
        case "POST":
                if err := data.MkdirAll(f, 0o755); err != nil {
                        http.Error(w, "no se pudo crear la carpeta: "+err.Error(), 500)
                        return
                }
        case "DELETE":
                if err := data.RemoveAll(f); err != nil {
                        http.Error(w, "no se pudo borrar la carpeta: "+err.Error(), 500)
                        return
                }
        }
        w.WriteHeader(204)
}

func move(w http.ResponseWriter, r *http.Request) {
        data, err := os.OpenRoot(root)
        if err != nil {
                http.Error(w, "biblioteca no disponible", 503)
                return
        }
        defer data.Close()
        if r.Method != http.MethodPost { http.Error(w, "método no permitido", 405); return }
        from, to := safe(r.URL.Query().Get("from")), safe(r.URL.Query().Get("to"))
        if from == "" || to == "" || strings.HasPrefix(to, from+string(filepath.Separator)) {
                http.Error(w, "movimiento no válido", 400)
                return
        }
        mu.Lock()
        defer mu.Unlock()
        if _, err := data.Lstat(to); err == nil {
                http.Error(w, "ya existe algo con ese nombre en el destino", 409)
                return
        }
        if err := data.MkdirAll(filepath.Dir(to), 0o755); err != nil {
                http.Error(w, "no se pudo crear el directorio", 500)
                return
        }
        if err := data.Rename(from, to); err != nil {
                http.Error(w, "no se pudo mover: "+err.Error(), 500)
                return
        }
        w.WriteHeader(204)
}

// La interfaz se comprime una sola vez al arrancar y se sirve desde memoria.
func initIndex() {
        var b bytes.Buffer
        z, _ := gzip.NewWriterLevel(&b, gzip.BestCompression)
        z.Write(indexHTML)
        z.Close()
        gz = b.Bytes()
        h := fnv.New64a()
        h.Write(indexHTML)
        etag = `"` + strconv.FormatUint(h.Sum64(), 36) + `"`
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
                w.WriteHeader(304)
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
                h.Set("Content-Security-Policy", "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
                if strings.HasPrefix(r.URL.Path, "/api/") {
                        h.Set("Cache-Control", "no-cache")
                }
                if strings.HasPrefix(r.URL.Path, "/api/") &&
                        (r.Method == "POST" || r.Method == "PUT" || r.Method == "DELETE") {
                        token := os.Getenv("QUIZES_WRITE_TOKEN")
                        if token == "" {
                                http.Error(w, "biblioteca en modo solo lectura", http.StatusForbidden)
                                return
                        }
                        if subtle.ConstantTimeCompare([]byte(token), []byte(r.Header.Get("X-Quiz-Write-Token"))) != 1 {
                                http.Error(w, "clave de edición incorrecta", http.StatusUnauthorized)
                                return
                        }
                }
                next.ServeHTTP(w, r)
        })
}

func main() {
        os.MkdirAll(root, 0o755)
        initIndex()
        mux := http.NewServeMux()
        mux.HandleFunc("/", index)
        mux.HandleFunc("/api/tree", tree)
        mux.HandleFunc("/api/quiz", quiz)
        mux.HandleFunc("/api/folder", folder)
        mux.HandleFunc("/api/move", move)
        addr := env("ADDR", ":8080")
        log.Println("quizbox escuchando en", addr, "datos en", root)
        server := &http.Server{
                Addr: addr,
                Handler: wrap(mux),
                ReadHeaderTimeout: 5 * time.Second,
                ReadTimeout: 20 * time.Second,
                WriteTimeout: 30 * time.Second,
                IdleTimeout: 30 * time.Second,
        }
        log.Fatal(server.ListenAndServe())
}
