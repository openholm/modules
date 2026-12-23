package content_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"openholm.com/core/site"
	"openholm.com/modules/blocks"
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

// The view options of a page hand a global block's document to the hook with the page's site and language; without a
// hook there is no Global.
func TestViewOptionsGlobals(t *testing.T) {
	m := content.New(blocks.New())
	s := site.Site{ID: 7, Host: "one.test", DefaultLocale: "en"}
	e := content.Entry{Locale: "uk", DocID: "page"}
	if o := m.ViewOptions(context.Background(), s, e, false, content.Reads{}); o.Global != nil {
		t.Error("Global set without a hook")
	}
	var got string
	m.SetGlobals(func(_ context.Context, s site.Site, locale, doc string) []blocks.Block {
		got = fmt.Sprint(s.ID, " ", locale, " ", doc)
		return []blocks.Block{{ID: "p00001", Type: "paragraph"}}
	})
	o := m.ViewOptions(context.Background(), s, e, false, content.Reads{})
	if bs := o.Global("g1"); len(bs) != 1 || got != "7 uk g1" {
		t.Errorf("Global = %+v, hook got %q", bs, got)
	}
}
