package globals_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/uptrace/bun"

	"openholm.com/core/app"
	"openholm.com/core/auth"
	"openholm.com/core/config"
	"openholm.com/core/module"
	"openholm.com/core/site"
	"openholm.com/core/themekit"
	"openholm.com/modules/blocks"
	"openholm.com/modules/content"
	"openholm.com/modules/globals"
	"openholm.com/modules/pages"
	"openholm.com/modules/seo"
)

// dbCapture hands the app's database to the test.
type dbCapture struct{ db **bun.DB }

func (dbCapture) Info() module.Info { return module.Info{Name: "dbcapture", Version: "0.1.0"} }
func (d dbCapture) Register(r module.Registrar) error {
	*d.db = r.DB()
	return nil
}

type env struct {
	app  *app.App
	c    *content.Module
	g    *globals.Module
	db   *bun.DB
	site site.Site
	api  caller // an admin of the site
}

type caller func(method, path string, body any) *httptest.ResponseRecorder

// newEnv builds a real app with blocks, content, seo, pages and globals, migrated, with one site "T" (languages en,
// the default, uk and de) on the test theme, and an admin signed in to its API. Content goes through the admin API,
// so the content events reach the module as they do in production.
func newEnv(t *testing.T) env {
	t.Helper()
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	ctx := context.Background()
	b := blocks.New()
	c := content.New(b)
	g := globals.New(c)
	var db *bun.DB
	cfg := config.Config{Addr: "127.0.0.1:0", DataDir: t.TempDir(), AdminHost: "admin.localhost"}
	parts := []module.Module{b, c, seo.New(c), pages.New(c), g, dbCapture{&db}, themekit.Dir(filepath.Join("testdata", "themes", "test"))}
	a, err := app.New(ctx, cfg, parts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	if err := a.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	e := env{app: a, c: c, g: g, db: db}
	s, err := a.Sites().Create(ctx, site.CreateInput{Name: "T", Host: "t.localhost", DefaultLocale: "en", Theme: "test"})
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range []string{"uk", "de"} {
		if err := a.AddLocale(ctx, s.ID, l); err != nil {
			t.Fatal(err)
		}
	}
	if e.site, err = a.Sites().ByID(ctx, s.ID); err != nil {
		t.Fatal(err)
	}
	e.api = e.userAs(t, "admin@example.test", "admin")
	return e
}

// userAs signs in a new user with the site role key and returns a caller of the admin API (paths under /api/v1).
func (e env) userAs(t *testing.T, email, key string) caller {
	t.Helper()
	ctx := context.Background()
	users := auth.NewStore(e.db)
	roles, err := users.ListRoles(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var role *int64
	for _, r := range roles {
		if r.Key == key {
			role = &r.ID
		}
	}
	if role == nil {
		t.Fatalf("no role %s", key)
	}
	u, err := users.CreateUser(ctx, email, "U "+key, "correct horse battery staple", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := users.SetSiteRole(ctx, u.ID, e.site.ID, role); err != nil {
		t.Fatal(err)
	}
	session, err := users.NewSession(ctx, u.ID, "test", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	return func(method, path string, body any) *httptest.ResponseRecorder {
		var rd io.Reader = http.NoBody
		if body != nil {
			raw, _ := json.Marshal(body)
			rd = strings.NewReader(string(raw))
		}
		req := httptest.NewRequest(method, "/api/v1"+path, rd)
		req.Host = "admin.localhost"
		req.Header.Set("X-Openholm", "1")
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(&http.Cookie{Name: "openholm_session", Value: session})
		rec := httptest.NewRecorder()
		e.app.Handler().ServeHTTP(rec, req)
		return rec
	}
}

func decode[T any](t *testing.T, rec *httptest.ResponseRecorder, status int) T {
	t.Helper()
	var v T
	if rec.Code != status {
		t.Fatalf("status = %d, want %d: %s", rec.Code, status, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode %s: %v", rec.Body, err)
	}
	return v
}

// entry is what the tests read of an entry of the admin API.
type entry struct {
	ID       string `json:"id"`
	DocID    string `json:"docId"`
	Locale   string `json:"locale"`
	Version  string `json:"version"`
	Status   string `json:"status"`
	Warnings []struct {
		Pointer string `json:"pointer"`
		Message string `json:"message"`
	} `json:"warnings"`
}

func (e env) coll(typ string) string {
	return fmt.Sprintf("/sites/%d/collections/%s/entries", e.site.ID, typ)
}

// create makes a draft of typ in locale ("" = default) with title, slug and blocks (raw JSON array).
func (e env) create(t *testing.T, typ, locale, slug, title, blocksJSON string) entry {
	t.Helper()
	path := e.coll(typ)
	if locale != "" {
		path += "?locale=" + locale
	}
	return decode[entry](t, e.api("POST", path, map[string]any{
		"slug": slug, "fields": map[string]any{"title": title}, "blocks": json.RawMessage(blocksJSON),
	}), http.StatusCreated)
}

// update replaces the draft of en with blocks.
func (e env) update(t *testing.T, typ string, en entry, slug, title, blocksJSON string) entry {
	t.Helper()
	return decode[entry](t, e.api("PUT", e.coll(typ)+"/"+en.ID, map[string]any{
		"version": en.Version, "slug": slug, "fields": map[string]any{"title": title}, "blocks": json.RawMessage(blocksJSON),
	}), http.StatusOK)
}

func (e env) publish(t *testing.T, typ string, en entry) entry {
	t.Helper()
	return decode[entry](t, e.api("POST", e.coll(typ)+"/"+en.ID+"/publish", map[string]any{"version": en.Version}), http.StatusOK)
}

// translate adds locale to the document of en as an empty draft, then fills it.
func (e env) translate(t *testing.T, typ string, en entry, locale, slug, title, blocksJSON string) entry {
	t.Helper()
	tr := decode[entry](t, e.api("POST", e.coll(typ)+"/"+en.ID+"/translations", map[string]any{"locale": locale, "mode": "empty"}), http.StatusCreated)
	return e.update(t, typ, tr, slug, title, blocksJSON)
}

// page answers a public GET of path on the test site.
func (e env) page(t *testing.T, path string) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Host = "t.localhost"
	rec := httptest.NewRecorder()
	e.app.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s = %d: %s", path, rec.Code, rec.Body)
	}
	return rec.Body.String()
}

// para is a paragraph block with text.
func para(text string) string {
	return `{"type":"paragraph","data":{"spans":[{"text":"` + text + `"}]}}`
}

// ref is a reference block to global block doc.
func ref(doc string) string { return `{"type":"global","data":{"doc":"` + doc + `"}}` }

func list(bs ...string) string { return "[" + strings.Join(bs, ",") + "]" }
