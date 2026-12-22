package portfolio

import (
	"context"
	"encoding/json"
	"errors"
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
	"openholm.com/core/config"
	"openholm.com/core/events"
	"openholm.com/core/module"
	"openholm.com/core/site"
	"openholm.com/core/themekit"
	"openholm.com/modules/blocks"
	"openholm.com/modules/content"
	"openholm.com/modules/pages"
	"openholm.com/modules/seo"
)

type env struct {
	app  *app.App
	pub  func(context.Context, events.Event) // the app's bus, as the admin API publishes on it
	c    *content.Module
	p    *Module
	site site.Site
	host string
	db   *bun.DB
}

// newEnv builds a real app with blocks, content, pages, seo and portfolio, migrated, with one site on theme.
func newEnv(t *testing.T, theme string) env {
	t.Helper()
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil))) // silence theme warnings
	t.Cleanup(func() { slog.SetDefault(prev) })
	ctx := context.Background()
	b := blocks.New()
	c := content.New(b)
	var pub func(context.Context, events.Event)
	var db *bun.DB
	cfg := config.Config{Addr: "127.0.0.1:0", DataDir: t.TempDir(), AdminHost: "admin.localhost"}
	p := New(c)
	parts := append([]module.Module{b, c, pages.New(c), seo.New(c), p, busCapture{&pub, &db}}, testThemes(t)...)
	a, err := app.New(ctx, cfg, parts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	if err := a.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	host := "p.localhost"
	s, err := a.Sites().Create(ctx, site.CreateInput{Name: "P", Host: host, DefaultLocale: "en", Theme: theme})
	if err != nil {
		t.Fatal(err)
	}
	return env{app: a, pub: pub, c: c, p: p, site: s, host: host, db: db}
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

// busCapture hands the app's event bus to the test.
type busCapture struct {
	pub *func(context.Context, events.Event)
	db  **bun.DB
}

func (busCapture) Info() module.Info { return module.Info{Name: "buscapture", Version: "0.1.0"} }
func (b busCapture) Register(r module.Registrar) error {
	*b.pub, *b.db = r.Publish, r.DB()
	return nil
}

func (e env) addLocale(t *testing.T, code string) {
	t.Helper()
	if err := e.app.AddLocale(context.Background(), e.site.ID, code); err != nil {
		t.Fatal(err)
	}
	e.pub(context.Background(), events.Event{Name: events.SiteChanged, SiteID: e.site.ID})
}

// put stores a published entry of typ in locale and announces it, as the admin API does.
func (e env) put(t *testing.T, typ, locale, slug, fields string, bs ...blocks.Block) {
	t.Helper()
	en, err := e.c.Put(context.Background(), content.PutInput{
		SiteID: e.site.ID, Type: typ, Locale: locale, Slug: slug, Status: "published", Fields: json.RawMessage(fields), Blocks: bs,
	})
	if err != nil {
		t.Fatal(err)
	}
	e.pub(context.Background(), events.Event{Name: events.ContentPublished, SiteID: e.site.ID, Type: en.Type, Doc: en.DocID, Locale: en.Locale})
}

// project stores a published en project.
func (e env) project(t *testing.T, slug, fields string, bs ...blocks.Block) {
	t.Helper()
	e.put(t, typeName, "en", slug, fields, bs...)
}

// entry is the entry of typ with slug in locale.
func (e env) entry(t *testing.T, typ, locale, slug string) module.Entry {
	t.Helper()
	coll := e.c.Collection(typ)
	list, err := coll.List(context.Background(), e.site.ID, locale)
	if err != nil {
		t.Fatal(err)
	}
	for _, en := range list {
		if en.Slug == slug && en.Locale == locale {
			full, err := coll.Get(context.Background(), e.site.ID, en.ID)
			if err != nil {
				t.Fatal(err)
			}
			return full
		}
	}
	t.Fatalf("no %s %s entry %q", typ, locale, slug)
	return module.Entry{}
}

// translate publishes the en project slug in locale at newSlug with fields (one document).
func (e env) translate(t *testing.T, slug, locale, newSlug, fields string) {
	t.Helper()
	ctx := context.Background()
	coll := e.c.Collection(typeName)
	tr, err := coll.Translate(ctx, e.site.ID, e.entry(t, typeName, "en", slug).ID, locale, "copy", 7)
	if err != nil {
		t.Fatal(err)
	}
	upd, err := coll.Update(ctx, tr.ID, module.SaveInput{
		SiteID: e.site.ID, Slug: newSlug, Version: tr.Version, By: 7, Fields: json.RawMessage(fields), Blocks: tr.Blocks,
	})
	if err != nil {
		t.Fatal(err)
	}
	pub, err := coll.Publish(ctx, e.site.ID, tr.ID, upd.Version, "", 7)
	if err != nil {
		t.Fatal(err)
	}
	e.pub(ctx, events.Event{Name: events.ContentPublished, SiteID: e.site.ID, Type: typeName, Doc: pub.DocID, Locale: pub.Locale})
}

// rename publishes the live en project oldSlug under newSlug.
func (e env) rename(t *testing.T, oldSlug, newSlug string) {
	t.Helper()
	ctx := context.Background()
	coll := e.c.Collection(typeName)
	en := e.entry(t, typeName, "en", oldSlug)
	upd, err := coll.Update(ctx, en.ID, module.SaveInput{
		SiteID: e.site.ID, Locale: "en", Slug: newSlug, Version: en.Version, By: 7, Fields: en.Fields, Blocks: json.RawMessage(`[]`),
	})
	if err != nil {
		t.Fatal(err)
	}
	pub, err := coll.Publish(ctx, e.site.ID, en.ID, upd.Version, "", 7)
	if err != nil {
		t.Fatal(err)
	}
	e.pub(ctx, events.Event{Name: events.ContentPublished, SiteID: e.site.ID, Type: typeName, Doc: pub.DocID, Locale: pub.Locale})
}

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

func fields(title, status string) string {
	return `{"title":"` + title + `","status":"` + status + `"}`
}

func TestProjectSchema(t *testing.T) {
	e := newEnv(t, "plain")
	put := func(slug, f string) error {
		_, err := e.c.Put(context.Background(), content.PutInput{
			SiteID: e.site.ID, Type: typeName, Locale: "en", Slug: slug, Status: "draft", Fields: json.RawMessage(f),
		})
		return err
	}
	full := `{"title":"Nimbus","summary":"A note app","status":"released","platforms":["iOS","macOS"],
	  "stack":["Swift","Go"],"categories":["saas","mobile-apps"],"role":"Everything","cover":{"id":"0123456789ab","alt":"Nimbus","dark":{"id":"0123456789ac"}},
	  "download_url":"https://apps.apple.com/nimbus","source_url":"https://github.com/x/nimbus","seo":{"title":"Nimbus app","noindex":false}}`
	if err := put("nimbus", full); err != nil {
		t.Errorf("full project: %v", err)
	}
	for name, f := range map[string]string{
		"missing status":   `{"title":"X"}`,
		"bad status":       `{"title":"X","status":"done"}`,
		"missing title":    `{"status":"soon"}`,
		"http URL":         `{"title":"X","status":"soon","download_url":"http://example.com"}`,
		"http source":      `{"title":"X","status":"soon","source_url":"http://example.com"}`,
		"category space":   `{"title":"X","status":"soon","categories":["mobile apps"]}`,
		"long platform":    `{"title":"X","status":"soon","platforms":["` + strings.Repeat("a", 41) + `"]}`,
		"too many stack":   `{"title":"X","status":"soon","stack":[` + strings.TrimSuffix(strings.Repeat(`"a",`, 21), ",") + `]}`,
		"unknown property": `{"title":"X","status":"soon","year":2024}`,
	} {
		if err := put("bad", f); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestListingOrder(t *testing.T) {
	e := newEnv(t, "plain")
	e.project(t, "tracker", fields("Tracker", "in_development"))
	e.project(t, "tonic", fields("Tonic", "released"))
	e.project(t, "nimbus", fields("nimbus", "released"))
	e.project(t, "beta", fields("Beta", "soon"))
	body := e.body(t, "/projects")
	wantOrder(t, body, `href="/projects/nimbus"`, `href="/projects/tonic"`, `href="/projects/beta"`, `href="/projects/tracker"`)
}

func TestListingUsesProjectsPage(t *testing.T) {
	e := newEnv(t, "plain")
	e.project(t, "nimbus", fields("Nimbus", "released"))
	body := e.body(t, "/projects")
	wantIn(t, body, "<h1>Projects</h1>", `href="/projects/nimbus"`)

	hero := blocks.Block{Type: "hero", Data: json.RawMessage(`{"title":"Selected work"}`)}
	e.put(t, "pages.page", "en", "projects", `{"title":"Work","seo":{"title":"All my work"}}`, hero)
	body = e.body(t, "/projects")
	wantIn(t, body, "Selected work", "All my work", `href="/projects/nimbus"`)
	wantNotIn(t, body, "<h1>Projects</h1>")
}

func TestListingLocaleGap(t *testing.T) {
	e := newEnv(t, "probe")
	e.addLocale(t, "uk")
	e.project(t, "nimbus", fields("Nimbus", "released"))
	e.project(t, "beta", fields("Beta", "soon"))
	e.translate(t, "nimbus", "uk", "nimbus", fields("Німбус", "released"))
	en := e.body(t, "/projects")
	wantIn(t, en, "[Nimbus /projects/nimbus][Beta /projects/beta]")
	uk := e.body(t, "/uk/projects")
	wantIn(t, uk, "[Німбус /uk/projects/nimbus]")
	wantNotIn(t, uk, "Beta")
}

func TestCaseRenders(t *testing.T) {
	e := newEnv(t, "plain")
	e.addLocale(t, "uk")
	e.project(t, "nimbus", `{"title":"Nimbus","summary":"Notes","status":"released","platforms":["iOS","macOS"],"role":"Solo"}`,
		blocks.Block{Type: "paragraph", Data: json.RawMessage(`{"spans":[{"text":"Case body","marks":["strong"]}]}`)})
	e.project(t, "beta", fields("Beta", "soon"))
	e.translate(t, "nimbus", "uk", "nimbus", `{"title":"Німбус","status":"released","platforms":["iOS"]}`)
	body := e.body(t, "/projects/nimbus")
	wantIn(t, body, `<html lang="en">`, "<h1>Nimbus</h1>", "Released", "iOS", "macOS", "Solo", "<strong>Case body</strong>",
		`href="/projects/beta"`, "Beta", `hreflang="uk"`)
	uk := e.body(t, "/uk/projects/nimbus")
	wantIn(t, uk, `<html lang="uk">`, "<h1>Німбус</h1>", "Випущено")
	wantNotIn(t, uk, "Released")
}

func TestDefaultThemeShowsProjects(t *testing.T) {
	e := newEnv(t, "default")
	e.project(t, "nimbus", fields("Nimbus", "released"))
	wantIn(t, e.body(t, "/projects"), `href="/projects/nimbus"`)
	wantIn(t, e.body(t, "/projects/nimbus"), "<h1>Nimbus</h1>")
}

func TestCaseSparse(t *testing.T) {
	e := newEnv(t, "probe")
	e.project(t, "nimbus", fields("Nimbus", "soon"))
	body := e.body(t, "/projects/nimbus")
	wantIn(t, body, "CASE title=Nimbus status=soon label=Soon platforms= stack= cover=none summary= download= source= ", "next=none")
}

func TestNextWraps(t *testing.T) {
	e := newEnv(t, "probe")
	e.project(t, "tracker", fields("Tracker", "in_development"))
	e.project(t, "nimbus", fields("Nimbus", "released"))
	e.project(t, "beta", fields("Beta", "soon"))
	wantIn(t, e.body(t, "/projects/nimbus"), "next=Beta /projects/beta")
	wantIn(t, e.body(t, "/projects/beta"), "next=Tracker /projects/tracker")
	wantIn(t, e.body(t, "/projects/tracker"), "next=Nimbus /projects/nimbus")
}

func TestShortURLRedirect(t *testing.T) {
	e := newEnv(t, "plain")
	e.addLocale(t, "uk")
	e.project(t, "nimbus", fields("Nimbus", "released"))
	e.project(t, "beta", fields("Beta", "soon"))
	e.translate(t, "nimbus", "uk", "nimbus", fields("Німбус", "released"))
	wantRedirect(t, e.get("/nimbus?x=1"), "/projects/nimbus?x=1")
	wantRedirect(t, e.get("/nimbus"), "/projects/nimbus")
	wantRedirect(t, e.get("/uk/nimbus"), "/uk/projects/nimbus")
	for _, path := range []string{"/nosuch", "/uk/beta", "/projects/nosuch", "/a/nimbus"} {
		if rec := e.get(path); rec.Code != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", path, rec.Code)
		}
	}
	// A page with the same address wins.
	e.put(t, "pages.page", "en", "beta", `{"title":"Beta page"}`)
	if body := e.body(t, "/beta"); !strings.Contains(body, "Beta page") {
		t.Errorf("/beta is not the page:\n%s", body)
	}
}

// A read that fails in the short-address fallback leaves a 404 that is not kept in the render cache: the next
// request, with a working read, redirects.
func TestShortURLFailedReadNotCached(t *testing.T) {
	e := newEnv(t, "plain")
	e.project(t, "nimbus", fields("Nimbus", "released"))
	inner := e.p.published
	e.p.published = func(ctx context.Context, siteID int64, typ, locale, slug string) (content.Entry, error) {
		return content.Entry{}, errors.New("database is locked")
	}
	if rec := e.get("/nimbus"); rec.Code != http.StatusNotFound {
		t.Errorf("/nimbus with a failing read = %d, want 404", rec.Code)
	}
	e.p.published = inner
	wantRedirect(t, e.get("/nimbus"), "/projects/nimbus")
}

func TestCaseSlugHistory(t *testing.T) {
	e := newEnv(t, "plain")
	e.project(t, "nimbus", fields("Nimbus", "released"))
	e.rename(t, "nimbus", "coconut")
	wantRedirect(t, e.get("/projects/nimbus?x=1"), "/projects/coconut?x=1")
	if rec := e.get("/projects/coconut"); rec.Code != http.StatusOK {
		t.Errorf("/projects/coconut = %d", rec.Code)
	}
}

func TestDraftProjectIs404(t *testing.T) {
	e := newEnv(t, "plain")
	if _, err := e.c.Put(context.Background(), content.PutInput{
		SiteID: e.site.ID, Type: typeName, Locale: "en", Slug: "secret", Status: "draft", Fields: json.RawMessage(fields("Secret", "soon")),
	}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/projects/secret", "/secret"} {
		if rec := e.get(path); rec.Code != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", path, rec.Code)
		}
	}
	wantNotIn(t, e.body(t, "/projects"), "Secret")
}

func TestSitemapListsProjects(t *testing.T) {
	e := newEnv(t, "plain")
	e.addLocale(t, "uk")
	e.project(t, "nimbus", fields("Nimbus", "released"))
	e.translate(t, "nimbus", "uk", "nimbus", fields("Німбус", "released"))
	raw := e.body(t, "/sitemap.xml")
	wantIn(t, raw, "<loc>http://p.localhost/projects/nimbus</loc>", "<loc>http://p.localhost/uk/projects/nimbus</loc>",
		`hreflang="uk" href="http://p.localhost/uk/projects/nimbus"`, `hreflang="en" href="http://p.localhost/projects/nimbus"`)
}

func TestListingBlockListsProjects(t *testing.T) {
	e := newEnv(t, "probe")
	e.project(t, "tracker", fields("Tracker", "in_development"))
	e.project(t, "tonic", fields("Tonic", "released"))
	e.project(t, "nimbus", fields("Nimbus", "released"))
	e.project(t, "beta", fields("Beta", "soon"))
	e.put(t, "pages.page", "en", "home", `{"title":"Home"}`,
		blocks.Block{Type: "listing", Data: json.RawMessage(`{"type":"portfolio.project","limit":3}`)})
	wantIn(t, e.body(t, "/"), "LISTING [Nimbus|released][Tonic|released][Beta|soon]")
}

func TestPortfolioRegistersCollection(t *testing.T) {
	e := newEnv(t, "plain")
	if e.c.Collection(typeName) == nil {
		t.Fatal("no collection")
	}
	if got := e.c.Path(typeName, "nimbus"); got != "/projects/nimbus" {
		t.Errorf("path = %q", got)
	}
}
