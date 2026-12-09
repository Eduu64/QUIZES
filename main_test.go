package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateAnswers(t *testing.T) {
	for _, tc := range []struct {
		answer string
		valid  bool
	}{{"0", true}, {"[0,1]", true}, {"null", false}, {"[null]", false}, {"[1,null]", false}, {"[0,0]", false}, {"2", false}, {"[]", false}, {"", false}} {
		q := Quiz{Title: "Test", Questions: []Question{{Q: "Pregunta", Options: []string{"A", "B"}, Answer: json.RawMessage(tc.answer)}}}
		if (validate(&q) == "") != tc.valid {
			t.Errorf("answer %q: %s", tc.answer, validate(&q))
		}
	}
}

func TestClean(t *testing.T) {
	ok := map[string]string{"": "", "a/b.json": "a/b.json", "/a//b/../c.json": "a/c.json", "../../etc/passwd": "etc/passwd", `a\b.json`: "a/b.json"}
	for in, want := range ok {
		got, err := clean(in)
		if err != nil || filepath.ToSlash(got) != want {
			t.Errorf("clean(%q) = %q, %v; quiero %q", in, got, err, want)
		}
	}
	for _, bad := range []string{".git/config", "a/.quiz-123", "a/\x00b.json", "x/\nb", strings.Repeat("a", 300)} {
		if _, err := clean(bad); err == nil {
			t.Errorf("clean(%q) debería fallar", bad)
		}
	}
}

func setup(t *testing.T, token string) (http.Handler, string) {
	t.Helper()
	dir := t.TempDir()
	root = dir
	cache = map[string]meta{}
	t.Setenv("QUIZES_WRITE_TOKEN", token)
	writeToken = func() string { return token }
	initIndex()
	os.MkdirAll(filepath.Join(dir, "tema"), 0o755)
	os.WriteFile(filepath.Join(dir, "tema", "a.json"), []byte(`{"title":"A","questions":[{"q":"1","options":["x","y"],"answer":0},{"q":"2","options":["x","y"],"answer":[0,1]}]}`), 0o644)
	os.WriteFile(filepath.Join(dir, "roto.json"), []byte(`{`), 0o644)
	os.MkdirAll(filepath.Join(dir, ".oculto"), 0o755)
	return handler(), dir
}

func do(h http.Handler, method, url, token, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, url, strings.NewReader(body))
	if token != "" {
		req.Header.Set("X-Quiz-Write-Token", token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestTreeHidesDotfiles(t *testing.T) {
	h, _ := setup(t, "")
	rec := do(h, "GET", "/api/tree", "", "")
	var out []Entry
	json.Unmarshal(rec.Body.Bytes(), &out)
	for _, e := range out {
		if strings.Contains(e.Path, ".oculto") {
			t.Fatal("el árbol muestra carpetas ocultas")
		}
		if e.Path == "tema/a.json" && (e.Title != "A" || e.N != 2) {
			t.Fatalf("metadatos incorrectos: %+v", e)
		}
	}
	if len(out) != 3 {
		t.Fatalf("esperaba 3 entradas, hay %d: %+v", len(out), out)
	}
}

func TestReadOnlyAndToken(t *testing.T) {
	h, _ := setup(t, "")
	if rec := do(h, "PUT", "/api/quiz?path=b.json", "", `{}`); rec.Code != 403 {
		t.Fatalf("sin clave debería ser solo lectura, código %d", rec.Code)
	}
	h, dir := setup(t, "secreto")
	if rec := do(h, "DELETE", "/api/quiz?path=tema/a.json", "mal", ""); rec.Code != 401 {
		t.Fatalf("clave incorrecta aceptada: %d", rec.Code)
	}
	body := `{"title":"B","questions":[{"q":"?","options":["a","b"],"answer":1}]}`
	if rec := do(h, "PUT", "/api/quiz?path=b.json", "secreto", body); rec.Code != 204 {
		t.Fatalf("PUT: %d %s", rec.Code, rec.Body)
	}
	if _, err := os.Stat(filepath.Join(dir, "b.json")); err != nil {
		t.Fatal("no se guardó el test")
	}
	if rec := do(h, "PUT", "/api/quiz?path=.git/x.json", "secreto", body); rec.Code != 400 {
		t.Fatalf("ruta oculta aceptada: %d", rec.Code)
	}
}

func TestMoveKeepsExtension(t *testing.T) {
	h, _ := setup(t, "k")
	if rec := do(h, "POST", "/api/move?from=tema/a.json&to=tema/a.txt", "k", ""); rec.Code != 400 {
		t.Fatalf("permitió quitar .json: %d", rec.Code)
	}
	if rec := do(h, "POST", "/api/move?from=tema&to=tema.json", "k", ""); rec.Code != 400 {
		t.Fatalf("permitió carpeta .json: %d", rec.Code)
	}
	if rec := do(h, "POST", "/api/move?from=tema&to=otro/tema", "k", ""); rec.Code != 204 {
		t.Fatalf("no movió la carpeta: %d %s", rec.Code, rec.Body)
	}
}

func TestMix(t *testing.T) {
	h, _ := setup(t, "")
	rec := do(h, "GET", "/api/mix?dir=&n=5", "", "")
	var out struct{ Questions []mixQuestion }
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &out) != nil || len(out.Questions) != 2 {
		t.Fatalf("mix: %d %s", rec.Code, rec.Body)
	}
	if out.Questions[0].Src != "tema/a.json" {
		t.Fatalf("origen incorrecto: %+v", out.Questions[0])
	}
	if rec := do(h, "GET", "/api/mix?dir=nada&n=5", "", ""); rec.Code != 404 {
		t.Fatalf("carpeta inexistente: %d", rec.Code)
	}
	if rec := do(h, "GET", "/api/mix?n=999", "", ""); rec.Code != 400 {
		t.Fatalf("n fuera de rango: %d", rec.Code)
	}
}

func TestCSPHashesScript(t *testing.T) {
	h, _ := setup(t, "")
	rec := do(h, "GET", "/", "", "")
	c := rec.Header().Get("Content-Security-Policy")
	if !strings.Contains(c, "'sha256-") || strings.Contains(c, "script-src 'unsafe-inline'") {
		t.Fatalf("CSP sin hash: %s", c)
	}
}
