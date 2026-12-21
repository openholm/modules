package content_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"openholm.com/modules/content"
)

func TestFallbackSlug(t *testing.T) {
	for _, c := range []struct {
		method, path, slug string
		ok                 bool
	}{
		{http.MethodGet, "/nimbus", "nimbus", true},
		{http.MethodHead, "/my-trip", "my-trip", true},
		{http.MethodPost, "/nimbus", "", false},
		{http.MethodGet, "/a/b", "", false},
		{http.MethodGet, "/", "", false},
		{http.MethodGet, "/About", "", false},
	} {
		slug, ok := content.FallbackSlug(httptest.NewRequest(c.method, c.path, nil))
		if ok != c.ok || (ok && slug != c.slug) {
			t.Errorf("%s %s = %q, %v; want %q, %v", c.method, c.path, slug, ok, c.slug, c.ok)
		}
	}
}

func TestRedirectToKeepsQuery(t *testing.T) {
	for target, want := range map[string]string{"/x?a=1": "/to?a=1", "/x": "/to"} {
		rec := httptest.NewRecorder()
		content.RedirectTo(rec, httptest.NewRequest(http.MethodGet, target, nil), "/to")
		if rec.Code != http.StatusMovedPermanently || rec.Header().Get("Location") != want {
			t.Errorf("%s: %d %q, want 301 %q", target, rec.Code, rec.Header().Get("Location"), want)
		}
	}
}
