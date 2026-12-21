package blocks

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

const scriptBody = "console.log('widget');\n"

// scriptRouter serves s the way a module registers it.
func scriptRouter(s Script) http.Handler {
	r := chi.NewRouter()
	pattern, h := s.Route()
	r.Get(pattern, h)
	return r
}

func get(h http.Handler, path string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
	return w
}

func TestScriptServesCurrentHashOnly(t *testing.T) {
	cur := NewScript("widget", "widget", []byte(scriptBody))
	h := scriptRouter(cur)
	if w := get(h, cur.Path()); w.Code != 200 || w.Body.String() != scriptBody {
		t.Fatalf("current: %d %q", w.Code, w.Body.String())
	}
	old := NewScript("widget", "widget", []byte("old();"))
	if w := get(h, old.Path()); w.Code != 404 {
		t.Errorf("old hash: %d, want 404", w.Code)
	}
	if w := get(h, "/_m/widget/widget.js"); w.Code != 404 {
		t.Errorf("no hash: %d, want 404", w.Code)
	}
}

func TestScriptHeaders(t *testing.T) {
	s := NewScript("widget", "widget", []byte(scriptBody))
	w := get(scriptRouter(s), s.Path())
	for k, want := range map[string]string{
		"Content-Type":  "text/javascript; charset=utf-8",
		"Cache-Control": "public, max-age=31536000, immutable",
		"ETag":          `"` + s.hash + `"`,
	} {
		if got := w.Header().Get(k); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
	// A repeat visit with the ETag is answered without a body.
	req := httptest.NewRequest("GET", s.Path(), nil)
	req.Header.Set("If-None-Match", w.Header().Get("ETag"))
	w2 := httptest.NewRecorder()
	scriptRouter(s).ServeHTTP(w2, req)
	if w2.Code != 304 {
		t.Errorf("If-None-Match: %d, want 304", w2.Code)
	}
}

func TestScriptTag(t *testing.T) {
	s := NewScript("widget", "widget", []byte(scriptBody))
	sum := sha256.Sum256([]byte(scriptBody))
	hash := hex.EncodeToString(sum[:])[:10]
	if want := "/_m/widget/widget." + hash + ".js"; s.Path() != want {
		t.Errorf("Path = %q, want %q", s.Path(), want)
	}
	if !regexp.MustCompile(`^/_m/widget/widget\.[0-9a-f]{10}\.js$`).MatchString(s.Path()) {
		t.Errorf("Path shape: %q", s.Path())
	}
	tag := string(s.Tag())
	if tag != `<script src="`+s.Path()+`" defer></script>` || !strings.Contains(tag, " defer>") {
		t.Errorf("Tag = %q", tag)
	}
	if pattern, _ := s.Route(); pattern != "/_m/widget/widget.{hash}.js" {
		t.Errorf("pattern = %q", pattern)
	}
	// A changed body is a new address.
	if o := NewScript("widget", "widget", []byte("x")); o.Path() == s.Path() {
		t.Error("different body, same path")
	}
}
