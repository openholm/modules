package blog

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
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
	"openholm.com/modules/pages"
	"openholm.com/modules/seo"
	"openholm.com/modules/taxonomy"
)

// env is a real app with blocks, content, pages, seo, taxonomy and blog, migrated, with one site "B" (languages uk,
// the default, and en) and an admin signed in to its API. Content goes through the admin API, so the content events
// carry the entry ids and reach taxonomy as they do in production.
type env struct {
	app  *app.App
	c    *content.Module
	tax  *taxonomy.Module
	db   *bun.DB
	site site.Site
	api  caller
	user int64 // the signed-in admin
	host string
}

type caller func(method, path string, body any) *httptest.ResponseRecorder

// dbCapture hands the app's database to the test.
type dbCapture struct{ db **bun.DB }

func (dbCapture) Info() module.Info { return module.Info{Name: "dbcapture", Version: "0.1.0"} }
func (d dbCapture) Register(r module.Registrar) error {
	*d.db = r.DB()
	return nil
}

// build makes the app with blog options opts; the error is app.New's.
func build(t *testing.T, opts ...Option) (*app.App, *content.Module, *taxonomy.Module, *bun.DB, error) {
	t.Helper()
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil))) // silence theme warnings
	t.Cleanup(func() { slog.SetDefault(prev) })
	b := blocks.New()
	c := content.New(b)
	tax := taxonomy.New(c)
	var db *bun.DB
	cfg := config.Config{Addr: "127.0.0.1:0", DataDir: t.TempDir(), AdminHost: "admin.localhost"}
	parts := append([]module.Module{b, c, pages.New(c), seo.New(c), tax, New(c, tax, opts...), dbCapture{&db}}, testThemes(t)...)
	a, err := app.New(context.Background(), cfg, parts...)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	t.Cleanup(func() { a.Close() })
	return a, c, tax, db, nil
}

// newEnv builds the app on theme with blog options opts.
func newEnv(t *testing.T, theme string, opts ...Option) env {
	t.Helper()
	ctx := context.Background()
	a, c, tax, db, err := build(t, opts...)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	host := "b.localhost"
	s, err := a.Sites().Create(ctx, site.CreateInput{Name: "B", Host: host, DefaultLocale: "uk", Theme: theme})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.AddLocale(ctx, s.ID, "en"); err != nil {
		t.Fatal(err)
	}
	if s, err = a.Sites().ByID(ctx, s.ID); err != nil {
		t.Fatal(err)
	}
	e := env{app: a, c: c, tax: tax, db: db, site: s, host: host}
	e.api, e.user = e.adminAs(t)
	return e
}

// testThemes are the fixture themes in testdata/themes, as parts of the build.
func testThemes(t *testing.T) []module.Module {
	t.Helper()
	dirs, err := os.ReadDir("testdata/themes")
	if err != nil {
		t.Fatal(err)
	}
	var out []module.Module
	for _, d := range dirs {
		if d.IsDir() {
			out = append(out, themekit.Dir(filepath.Join("testdata/themes", d.Name())))
		}
	}
	return out
}

// adminAs signs in a new user with the site role admin and returns a caller of the admin API (paths under /api/v1)
// and the user's id.
func (e env) adminAs(t *testing.T) (caller, int64) {
	t.Helper()
	ctx := context.Background()
	users := auth.NewStore(e.db)
	roles, err := users.ListRoles(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var role *int64
	for _, r := range roles {
		if r.Key == "admin" {
			role = &r.ID
		}
	}
	if role == nil {
		t.Fatal("no role admin")
	}
	u, err := users.CreateUser(ctx, "admin@example.test", "Ed Admin", "correct horse battery staple", false)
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
	}, u.ID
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
	ID      string         `json:"id"`
	DocID   string         `json:"docId"`
	Locale  string         `json:"locale"`
	Slug    string         `json:"slug"`
	Status  string         `json:"status"`
	Version string         `json:"version"`
	Fields  map[string]any `json:"fields"`
}

func (e env) entries(typ string) string {
	return fmt.Sprintf("/sites/%d/collections/%s/entries", e.site.ID, typ)
}

// fields is a fields object of a post or another entry.
type fields map[string]any

// draft creates an entry of typ in the default language as a draft.
func (e env) draft(t *testing.T, typ, slug string, f fields, bs ...any) entry {
	t.Helper()
	body := map[string]any{"slug": slug, "fields": f}
	if len(bs) > 0 {
		body["blocks"] = bs
	}
	return decode[entry](t, e.api("POST", e.entries(typ), body), 201)
}

// publish makes x of typ live.
func (e env) publish(t *testing.T, typ string, x entry) entry {
	t.Helper()
	return decode[entry](t, e.api("POST", e.entries(typ)+"/"+x.ID+"/publish", map[string]any{"version": x.Version}), 200)
}

// unpublish takes x of typ off the site.
func (e env) unpublish(t *testing.T, typ string, x entry) entry {
	t.Helper()
	return decode[entry](t, e.api("POST", e.entries(typ)+"/"+x.ID+"/unpublish", map[string]any{"version": x.Version}), 200)
}

// update replaces the draft of x of typ with slug, f and blocks bs.
func (e env) update(t *testing.T, typ string, x entry, slug string, f fields, bs ...any) entry {
	t.Helper()
	body := map[string]any{"slug": slug, "fields": f, "version": x.Version}
	if len(bs) > 0 {
		body["blocks"] = bs
	}
	return decode[entry](t, e.api("PUT", e.entries(typ)+"/"+x.ID, body), 200)
}

// live creates and publishes an entry of typ in the default language.
func (e env) live(t *testing.T, typ, slug string, f fields, bs ...any) entry {
	t.Helper()
	return e.publish(t, typ, e.draft(t, typ, slug, f, bs...))
}

// translate adds x of typ in locale with slug, f and blocks bs, published.
func (e env) translate(t *testing.T, typ string, x entry, locale, slug string, f fields, bs ...any) entry {
	t.Helper()
	tr := decode[entry](t, e.api("POST", e.entries(typ)+"/"+x.ID+"/translations", map[string]any{"locale": locale, "mode": "empty"}), 201)
	return e.publish(t, typ, e.update(t, typ, tr, slug, f, bs...))
}

// term creates and publishes a term of vocab in the default language.
func (e env) term(t *testing.T, vocab, slug, title string) entry {
	t.Helper()
	return e.live(t, "taxonomy."+vocab, slug, fields{"title": title})
}

// setting saves the settings group grp of the site.
func (e env) setting(t *testing.T, grp string, value any) {
	t.Helper()
	rec := e.api("PUT", fmt.Sprintf("/sites/%d/settings/%s", e.site.ID, grp), value)
	if rec.Code != http.StatusOK {
		t.Fatalf("save settings %s = %d: %s", grp, rec.Code, rec.Body)
	}
}

// file stores a w×h PNG file row of the site and returns its media value with alt.
func (e env) file(t *testing.T, pid string, w, h int, alt string) map[string]any {
	t.Helper()
	if _, err := e.db.ExecContext(context.Background(), `INSERT INTO core_media (pid, site_id, kind, mime, name, size, sha256, storage_key,
		width, height, created_at, updated_at) VALUES (?, ?, 'image', 'image/png', 'f.png', 1, ?, 'k', ?, ?, '2026-11-18T00:00:00Z', '2026-11-18T00:00:00Z')`,
		pid, e.site.ID, "sha-"+pid, w, h); err != nil {
		t.Fatal(err)
	}
	return map[string]any{"id": pid, "alt": alt}
}

// para is a paragraph block of text.
func para(text string) map[string]any {
	return map[string]any{"type": "paragraph", "data": map[string]any{"spans": []any{map[string]any{"text": text}}}}
}

// words is n words of text.
func words(n int) string { return strings.TrimSpace(strings.Repeat("word ", n)) }

func (e env) get(path string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Host = e.host
	rec := httptest.NewRecorder()
	e.app.Handler().ServeHTTP(rec, req)
	return rec
}

// body is the body of a 200 answer to GET path.
func (e env) body(t *testing.T, path string) string {
	t.Helper()
	rec := e.get(path)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s = %d:\n%s", path, rec.Code, rec.Body)
	}
	return rec.Body.String()
}

func (e env) wantStatus(t *testing.T, path string, status int) {
	t.Helper()
	if rec := e.get(path); rec.Code != status {
		t.Errorf("GET %s = %d, want %d:\n%s", path, rec.Code, status, rec.Body)
	}
}

func wantRedirect(t *testing.T, rec *httptest.ResponseRecorder, to string) {
	t.Helper()
	if rec.Code != http.StatusMovedPermanently || rec.Header().Get("Location") != to {
		t.Errorf("got %d Location %q, want 301 %q", rec.Code, rec.Header().Get("Location"), to)
	}
}

func wantIn(t *testing.T, s string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(s, w) {
			t.Errorf("want %q in:\n%s", w, s)
		}
	}
}

func wantNotIn(t *testing.T, s string, bad ...string) {
	t.Helper()
	for _, b := range bad {
		if strings.Contains(s, b) {
			t.Errorf("unwanted %q in:\n%s", b, s)
		}
	}
}

// wantOrder checks that the parts appear in s in this order.
func wantOrder(t *testing.T, s string, parts ...string) {
	t.Helper()
	at := 0
	for _, p := range parts {
		i := strings.Index(s[at:], p)
		if i < 0 {
			t.Errorf("want %q after offset %d (order %q) in:\n%s", p, at, parts, s)
			return
		}
		at += i + len(p)
	}
}
