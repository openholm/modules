package seo_test

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/uptrace/bun"

	"openholm.com/core/app"
	"openholm.com/core/auth"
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
	seo  *seo.Module
	db   *bun.DB
	c    *content.Module
	site site.Site
	host string
	log  *eventLog
}

// eventLog records every event on the core's bus.
type eventLog struct {
	mu  sync.Mutex
	got []events.Event
	pub func(context.Context, events.Event) // the bus, as the admin API publishes on it
}

func (l *eventLog) take() []events.Event {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := l.got
	l.got = nil
	return out
}

// spyMod subscribes the log to every event.
type spyMod struct{ log *eventLog }

func (spyMod) Info() module.Info { return module.Info{Name: "spy", Version: "0.1.0"} }
func (s spyMod) Register(r module.Registrar) error {
	s.log.pub = r.Publish
	r.Subscribe("*", 0, func(_ context.Context, e events.Event) {
		s.log.mu.Lock()
		s.log.got = append(s.log.got, e)
		s.log.mu.Unlock()
	})
	return nil
}

// dbCapture hands the app's database to the test.
type dbCapture struct{ db **bun.DB }

func (dbCapture) Info() module.Info { return module.Info{Name: "dbcapture", Version: "0.1.0"} }
func (d dbCapture) Register(r module.Registrar) error {
	*d.db = r.DB()
	return nil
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

// newEnv builds a real app with blocks, content, pages and seo, migrated, with one site "P" on theme.
func newEnv(t *testing.T, theme string, extra ...module.Module) env {
	t.Helper()
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	ctx := context.Background()
	b := blocks.New()
	c := content.New(b)
	sm := seo.New(c)
	var db *bun.DB
	cfg := config.Config{Addr: "127.0.0.1:0", DataDir: t.TempDir(), AdminHost: "admin.localhost"}
	log := &eventLog{}
	parts := append([]module.Module{b, c, pages.New(c), sm, dbCapture{&db}, otherData{}, spyMod{log}}, append(extra, testThemes(t)...)...)
	a, err := app.New(ctx, cfg, parts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	if err := a.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	s, err := a.Sites().Create(ctx, site.CreateInput{Name: "P", Host: "p.localhost", DefaultLocale: "en", Theme: theme})
	if err != nil {
		t.Fatal(err)
	}
	return env{app: a, seo: sm, db: db, c: c, site: s, host: "p.localhost", log: log}
}

// otherData serves /other-data with page data that has no SEO (a future module's type).
type otherData struct{}

func (otherData) Info() module.Info { return module.Info{Name: "otherdata", Version: "0.1.0"} }
func (otherData) Register(r module.Registrar) error {
	rd := r.Renderer()
	r.PublicRoute(http.MethodGet, "/other-data", func(w http.ResponseWriter, req *http.Request) {
		rd.Render(w, req, http.StatusOK, "other", struct{ Name string }{"no seo here"})
	})
	return nil
}

func (e env) get(path string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Host = e.host
	rec := httptest.NewRecorder()
	e.app.Handler().ServeHTTP(rec, req)
	return rec
}

// announce publishes what the admin API sends after a write of en, so the render cache drops it.
func (e env) announce(name string, en module.Entry) {
	e.log.pub(context.Background(), events.Event{Name: name, SiteID: e.site.ID, Type: "pages.page", Doc: en.DocID, Entry: en.ID, Locale: en.Locale})
}

// page stores a published page in locale with fields and blocks.
func (e env) page(t *testing.T, locale, slug, fields string, bs ...blocks.Block) {
	t.Helper()
	en, err := e.c.Put(context.Background(), content.PutInput{
		SiteID: e.site.ID, Type: "pages.page", Locale: locale, Slug: slug, Status: "published",
		Fields: json.RawMessage(fields), Blocks: bs,
	})
	if err != nil {
		t.Fatal(err)
	}
	e.log.pub(context.Background(), events.Event{Name: events.ContentPublished, SiteID: e.site.ID, Type: en.Type, Doc: en.DocID, Locale: en.Locale})
}

// setting saves the value of a settings group of the site.
func (e env) setting(t *testing.T, grp, value string) {
	t.Helper()
	_, err := e.db.ExecContext(context.Background(),
		`INSERT INTO core_settings (site_id, grp, value, updated_at) VALUES (?, ?, ?, '2026-11-17T10:00:00Z')
		 ON CONFLICT (site_id, grp) DO UPDATE SET value = excluded.value`, e.site.ID, grp, value)
	if err != nil {
		t.Fatal(err)
	}
	e.log.pub(context.Background(), events.Event{Name: events.SettingsChanged, SiteID: e.site.ID, Group: grp})
}

func (e env) addLocale(t *testing.T, code string) {
	t.Helper()
	if err := e.app.AddLocale(context.Background(), e.site.ID, code); err != nil {
		t.Fatal(err)
	}
	e.log.pub(context.Background(), events.Event{Name: events.SiteChanged, SiteID: e.site.ID})
}

// entry is the pages entry of slug in locale.
func (e env) entry(t *testing.T, locale, slug string) module.Entry {
	t.Helper()
	ctx := context.Background()
	coll := e.c.Collection("pages.page")
	list, err := coll.List(ctx, e.site.ID, locale)
	if err != nil {
		t.Fatal(err)
	}
	for _, en := range list {
		if en.Slug == slug && en.Locale == locale {
			full, err := coll.Get(ctx, e.site.ID, en.ID)
			if err != nil {
				t.Fatal(err)
			}
			return full
		}
	}
	t.Fatalf("no %s page %q", locale, slug)
	return module.Entry{}
}

// translate publishes the en page slug in locale at newSlug with fields.
func (e env) translate(t *testing.T, slug, locale, newSlug, fields string) module.Entry {
	t.Helper()
	ctx := context.Background()
	coll := e.c.Collection("pages.page")
	tr, err := coll.Translate(ctx, e.site.ID, e.entry(t, "en", slug).ID, locale, "copy", 7)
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
	e.announce(events.ContentPublished, pub)
	return pub
}

func (e env) unpublish(t *testing.T, locale, slug string) {
	t.Helper()
	en := e.entry(t, locale, slug)
	un, err := e.c.Collection("pages.page").Unpublish(context.Background(), e.site.ID, en.ID, en.Version, 7)
	if err != nil {
		t.Fatal(err)
	}
	e.announce(events.ContentUnpublished, un)
}

func body(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	if rec.Code != 200 {
		t.Fatalf("status = %d:\n%s", rec.Code, rec.Body)
	}
	return rec.Body.String()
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

func TestHeadMeta(t *testing.T) {
	e := newEnv(t, "head")
	e.page(t, "en", "home", `{"title":"Welcome"}`)
	e.page(t, "en", "about", `{"title":"About","description":"All <about> it"}`)
	e.page(t, "en", "moved", `{"title":"Moved","seo":{"title":"Custom title","canonical":"https://elsewhere.example/x"}}`)

	home := body(t, e.get("/"))
	wantIn(t, home, "<title>P</title>", `<link rel="canonical" href="http://p.localhost/">`)

	about := body(t, e.get("/about"))
	wantIn(t, about, "<title>About — P</title>", `<meta name="description" content="All &lt;about&gt; it">`,
		`<link rel="canonical" href="http://p.localhost/about">`, `<meta property="og:title" content="About">`,
		`<meta property="og:url" content="http://p.localhost/about">`, `<meta property="og:site_name" content="P">`,
		`<meta property="og:locale" content="en_US">`, `<meta name="twitter:card" content="summary">`)

	moved := body(t, e.get("/moved"))
	wantIn(t, moved, "<title>Custom title — P</title>", `<link rel="canonical" href="https://elsewhere.example/x">`)

	e.setting(t, "seo", `{"titlePattern":"{site} | {page}"}`)
	wantIn(t, body(t, e.get("/about")), "<title>P | About</title>")
	wantIn(t, body(t, e.get("/")), "<title>P</title>")
}

// The home page's title is seo.title, else the site name — in <title> (no pattern), Open Graph, Twitter and JSON-LD.
func TestHomeTitle(t *testing.T) {
	e := newEnv(t, "head")
	e.page(t, "en", "home", `{"title":"Home"}`)
	home := body(t, e.get("/"))
	wantIn(t, home, "<title>P</title>", `<meta property="og:title" content="P">`, `<meta name="twitter:title" content="P">`)
	wantNotIn(t, home, `content="Home"`, `"name":"Home"`)

	e.setting(t, "seo", `{"titlePattern":"{page} — {site}"}`)
	e.page(t, "en", "home", `{"title":"Home","seo":{"title":"Welcome to P"}}`)
	home = body(t, e.get("/"))
	wantIn(t, home, "<title>Welcome to P</title>", `<meta property="og:title" content="Welcome to P">`,
		`<meta name="twitter:title" content="Welcome to P">`, `"name":"Welcome to P"`)
}

func TestDescriptionFallsBackToSummary(t *testing.T) {
	e := newEnv(t, "head")
	long := strings.Repeat("Lorem ipsum dolor sit amet. ", 12)
	e.page(t, "en", "about", `{"title":"About"}`,
		blocks.Block{Type: "hero", Data: json.RawMessage(`{"title":"Big title","action":{"label":"Go","href":"/go"}}`)},
		blocks.Block{Type: "paragraph", Data: json.RawMessage(`{"spans":[{"text":"` + long + `"}]}`)})
	m := regexp.MustCompile(`<meta name="description" content="([^"]*)">`).FindStringSubmatch(body(t, e.get("/about")))
	if m == nil {
		t.Fatal("no description")
	}
	desc := m[1]
	if !strings.HasPrefix(desc, "Big title. Lorem ipsum") || !strings.HasSuffix(desc, "…") || utf8.RuneCountInString(desc) > 160 {
		t.Errorf("description = %q (%d chars), want the summary of the content", desc, utf8.RuneCountInString(desc))
	}
	words := strings.Fields(strings.TrimSuffix(desc, "…"))
	if last := words[len(words)-1]; !strings.Contains(long, " "+last+" ") && last != "amet" {
		t.Errorf("last word %q is cut", last)
	}
	// The social description follows it.
	wantIn(t, body(t, e.get("/about")), `<meta property="og:description" content="`+desc+`">`)
}

func TestHreflangOnlyWithTranslations(t *testing.T) {
	e := newEnv(t, "head")
	e.addLocale(t, "uk")
	e.addLocale(t, "de")
	e.page(t, "en", "about", `{"title":"About"}`)
	wantNotIn(t, body(t, e.get("/about")), "hreflang", "og:locale:alternate")

	e.translate(t, "about", "uk", "pro-mene", `{"title":"Pro"}`)
	links := []string{
		`<link rel="alternate" hreflang="en" href="http://p.localhost/about">`,
		`<link rel="alternate" hreflang="uk" href="http://p.localhost/uk/pro-mene">`,
		`<link rel="alternate" hreflang="x-default" href="http://p.localhost/about">`,
	}
	en := body(t, e.get("/about"))
	wantIn(t, en, links...)
	wantIn(t, en, `<meta property="og:locale:alternate" content="uk_UA">`)
	uk := body(t, e.get("/uk/pro-mene"))
	wantIn(t, uk, links...)
	wantIn(t, uk, `<meta property="og:locale" content="uk_UA">`, `<meta property="og:locale:alternate" content="en_US">`)

	// x-default only while the default language is live.
	e.translate(t, "about", "de", "ueber", `{"title":"Über"}`)
	e.unpublish(t, "en", "about")
	de := body(t, e.get("/de/ueber"))
	wantIn(t, de, `hreflang="uk"`, `hreflang="de"`)
	wantNotIn(t, de, "x-default", `hreflang="en"`)
	// de has no Open Graph locale: no og:locale tag, while uk keeps its alternate.
	wantNotIn(t, de, `property="og:locale"`)
	wantIn(t, de, `<meta property="og:locale:alternate" content="uk_UA">`)
	wantNotIn(t, body(t, e.get("/uk/pro-mene")), `og:locale:alternate" content="de`)
}

func TestNoindexExcluded(t *testing.T) {
	e := newEnv(t, "head")
	e.addLocale(t, "uk")
	e.setting(t, "seo", `{"visible":true}`)
	e.page(t, "en", "about", `{"title":"About"}`)
	e.translate(t, "about", "uk", "pro-mene", `{"title":"Pro","seo":{"noindex":true}}`)
	e.page(t, "en", "secret", `{"title":"Secret","seo":{"noindex":true}}`)

	en := body(t, e.get("/about"))
	wantNotIn(t, en, "hreflang", `name="robots"`)
	uk := body(t, e.get("/uk/pro-mene"))
	wantIn(t, uk, `<meta name="robots" content="noindex">`)
	wantNotIn(t, uk, "hreflang")
	wantIn(t, body(t, e.get("/secret")), `<meta name="robots" content="noindex">`)

	sm := body(t, e.get("/sitemap.xml"))
	wantIn(t, sm, "<loc>http://p.localhost/about</loc>")
	wantNotIn(t, sm, "pro-mene", "secret", "xhtml:link rel")

	// Malformed seo fields fail closed everywhere.
	if _, err := e.db.ExecContext(context.Background(),
		`UPDATE content_entries SET published_fields = '{"title":"Pro","seo":{"noindex":"no"}}' WHERE locale = 'uk'`); err != nil {
		t.Fatal(err)
	}
	wantNotIn(t, body(t, e.get("/sitemap.xml")), "pro-mene")
	wantNotIn(t, body(t, e.get("/about")), "hreflang")
	wantIn(t, body(t, e.get("/uk/pro-mene")), `<meta name="robots" content="noindex">`)
}

type sitemapDoc struct {
	URLs []struct {
		Loc     string `xml:"loc"`
		LastMod string `xml:"lastmod"`
		Links   []struct {
			Rel      string `xml:"rel,attr"`
			Hreflang string `xml:"hreflang,attr"`
			Href     string `xml:"href,attr"`
		} `xml:"http://www.w3.org/1999/xhtml link"`
	} `xml:"url"`
}

func TestSitemapAlternatesAndLastmod(t *testing.T) {
	e := newEnv(t, "head")
	e.addLocale(t, "uk")
	e.addLocale(t, "de")
	e.page(t, "en", "home", `{"title":"Home"}`)
	e.page(t, "en", "about", `{"title":"About"}`)
	e.translate(t, "about", "uk", "pro-mene", `{"title":"Pro"}`)
	e.translate(t, "about", "de", "ueber", `{"title":"Über"}`)
	if err := e.app.Sites().SetLocaleHidden(context.Background(), e.site.ID, "de", true); err != nil {
		t.Fatal(err)
	}
	if _, err := e.c.Put(context.Background(), content.PutInput{
		SiteID: e.site.ID, Type: "pages.page", Locale: "en", Slug: "draft", Status: "draft", Fields: json.RawMessage(`{"title":"Draft"}`),
	}); err != nil {
		t.Fatal(err)
	}

	rec := e.get("/sitemap.xml")
	raw := body(t, rec)
	if ct := rec.Header().Get("Content-Type"); ct != "application/xml; charset=utf-8" {
		t.Errorf("content type = %q", ct)
	}
	if !strings.HasPrefix(raw, `<?xml version="1.0" encoding="UTF-8"?>`) {
		t.Errorf("no XML declaration:\n%s", raw)
	}
	wantIn(t, raw, `xmlns="http://www.sitemaps.org/schemas/sitemap/0.9"`, `xmlns:xhtml="http://www.w3.org/1999/xhtml"`)
	var doc sitemapDoc
	if err := xml.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("sitemap is not XML: %v\n%s", err, raw)
	}
	live, err := e.c.Live(context.Background(), e.site.ID, "pages.page")
	if err != nil {
		t.Fatal(err)
	}
	lastmod := map[string]string{}
	for _, l := range live {
		lastmod[l.Locale+"/"+l.Slug] = l.LastPublishedAt.UTC().Format(time.RFC3339)
	}
	want := map[string]string{ // loc -> lastmod; de is hidden, the draft is not live
		"http://p.localhost/about":       lastmod["en/about"],
		"http://p.localhost/":            lastmod["en/home"],
		"http://p.localhost/uk/pro-mene": lastmod["uk/pro-mene"],
	}
	if len(doc.URLs) != len(want) {
		t.Fatalf("urls = %+v, want %v", doc.URLs, want)
	}
	for _, u := range doc.URLs {
		if lm, ok := want[u.Loc]; !ok || u.LastMod != lm || lm == "" {
			t.Errorf("url %s lastmod %q, want %q", u.Loc, u.LastMod, lm)
		}
		var alts []string
		for _, l := range u.Links {
			alts = append(alts, l.Rel+" "+l.Hreflang+" "+l.Href)
		}
		got := strings.Join(alts, ", ")
		switch u.Loc {
		case "http://p.localhost/":
			if got != "" {
				t.Errorf("home alternates = %s, want none", got)
			}
		default:
			if wantAlts := "alternate en http://p.localhost/about, alternate uk http://p.localhost/uk/pro-mene, alternate x-default http://p.localhost/about"; got != wantAlts {
				t.Errorf("%s alternates = %s, want %s", u.Loc, got, wantAlts)
			}
		}
	}

	// No language copies of the sitemap.
	if rec := e.get("/uk/sitemap.xml"); rec.Code != 404 {
		t.Errorf("/uk/sitemap.xml = %d, want 404", rec.Code)
	}
}

func TestRobotsVisibility(t *testing.T) {
	e := newEnv(t, "head")
	rec := e.get("/robots.txt")
	if got := body(t, rec); got != "User-agent: *\nDisallow: /\n" {
		t.Errorf("hidden robots = %q", got)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/plain; charset=utf-8" {
		t.Errorf("content type = %q", ct)
	}
	e.setting(t, "seo", `{"visible":true}`)
	if got := body(t, e.get("/robots.txt")); got != "User-agent: *\nAllow: /\nSitemap: http://p.localhost/sitemap.xml\n" {
		t.Errorf("visible robots = %q", got)
	}
	e.addLocale(t, "uk")
	if rec := e.get("/uk/robots.txt"); rec.Code != 404 {
		t.Errorf("/uk/robots.txt = %d, want 404", rec.Code)
	}
}

// A site hidden from search engines keeps its sitemap, hreflang and language switcher; only the robots
// answers and the noindex meta differ.
func TestHiddenSiteStillListsSitemap(t *testing.T) {
	e := newEnv(t, "head")
	e.addLocale(t, "uk")
	e.page(t, "en", "about", `{"title":"About"}`)
	e.translate(t, "about", "uk", "pro-mene", `{"title":"Pro"}`)

	hidden := body(t, e.get("/about"))
	wantIn(t, hidden, `<meta name="robots" content="noindex">`, `hreflang="uk"`, `hreflang="x-default"`)
	sm := body(t, e.get("/sitemap.xml"))
	wantIn(t, sm, "<loc>http://p.localhost/about</loc>", "<loc>http://p.localhost/uk/pro-mene</loc>", `hreflang="uk"`)

	e.setting(t, "seo", `{"visible":true}`)
	visible := body(t, e.get("/about"))
	wantNotIn(t, visible, `name="robots"`)
	if strip := func(s string) string {
		return strings.Replace(s, "<meta name=\"robots\" content=\"noindex\">\n", "", 1)
	}; strip(hidden) != visible {
		t.Errorf("visibility changed more than the robots meta:\n%s\n---\n%s", hidden, visible)
	}
	if got := body(t, e.get("/sitemap.xml")); got != sm {
		t.Errorf("sitemap changed with visibility:\n%s\n---\n%s", sm, got)
	}
}

func TestOverrideOpenGraphOnly(t *testing.T) {
	head, og := newEnv(t, "head"), newEnv(t, "og")
	for _, e := range []env{head, og} {
		e.page(t, "en", "about", `{"title":"About","description":"Desc"}`)
	}
	a, b := body(t, head.get("/about")), body(t, og.get("/about"))
	wantIn(t, b, `<meta property="og:title" content="theme's own">`)
	dropOG := func(s string) string {
		var keep []string
		for _, line := range strings.Split(s, "\n") {
			if !strings.Contains(line, `property="og:`) {
				keep = append(keep, line)
			}
		}
		return strings.Join(keep, "\n")
	}
	if dropOG(a) != dropOG(b) {
		t.Errorf("the override changed more than Open Graph:\n%s\n---\n%s", a, b)
	}
	wantIn(t, a, `<meta property="og:description" content="Desc">`)
	wantNotIn(t, b, `og:description`)
}

func TestJSONLDPublisher(t *testing.T) {
	e := newEnv(t, "head")
	e.page(t, "en", "about", `{"title":"About","description":"Desc </script>"}`)
	e.setting(t, "contact", `{"profiles":[{"label":"GitHub","url":"https://github.com/someone"}]}`)
	ld := func() map[string]any {
		t.Helper()
		page := body(t, e.get("/about"))
		m := regexp.MustCompile(`(?s)<script type="application/ld\+json">(.*?)</script>`).FindStringSubmatch(page)
		if m == nil {
			t.Fatalf("no JSON-LD in:\n%s", page)
		}
		var v map[string]any
		if err := json.Unmarshal([]byte(m[1]), &v); err != nil {
			t.Fatalf("JSON-LD %s: %v", m[1], err)
		}
		return v
	}
	graph := func(v map[string]any) (website, webpage map[string]any) {
		for _, n := range v["@graph"].([]any) {
			node := n.(map[string]any)
			switch node["@type"] {
			case "WebSite":
				website = node
			case "WebPage":
				webpage = node
			}
		}
		return
	}
	ws, page := graph(ld())
	pub, _ := ws["publisher"].(map[string]any)
	if ws["url"] != "http://p.localhost/" || ws["name"] != "P" || pub["@type"] != "Person" || pub["name"] != "P" {
		t.Errorf("website = %v", ws)
	}
	if same, _ := pub["sameAs"].([]any); len(same) != 1 || same[0] != "https://github.com/someone" {
		t.Errorf("sameAs = %v", pub["sameAs"])
	}
	if page["url"] != "http://p.localhost/about" || page["name"] != "About" || page["description"] != "Desc </script>" || page["inLanguage"] != "en" {
		t.Errorf("webpage = %v", page)
	}

	e.setting(t, "seo", `{"publisher":"organization"}`)
	ws, _ = graph(ld())
	if ref, _ := ws["publisher"].(map[string]any); len(ref) != 1 || ref["@id"] != "http://p.localhost/#publisher" {
		t.Errorf("WebSite.publisher of an organization = %v, want only the @id", ws["publisher"])
	}
	var nodes []map[string]any
	for _, n := range ld()["@graph"].([]any) {
		nodes = append(nodes, n.(map[string]any))
	}
	if pub := pubOf(nodes); pub["@type"] != "Organization" || pub["name"] != "P" {
		t.Errorf("publisher = %v", pub)
	}
}

// The JSON-LD publisher is named by seo.publisherName in the page's language, else the default language's
// name, else the site name.
func TestJSONLDPublisherNamePerLanguage(t *testing.T) {
	e := newEnv(t, "head")
	e.addLocale(t, "uk")
	e.page(t, "en", "about", `{"title":"About"}`)
	e.translate(t, "about", "uk", "pro-mene", `{"title":"Pro"}`)
	publisherName := func(path string) any {
		t.Helper()
		page := body(t, e.get(path))
		m := regexp.MustCompile(`(?s)<script type="application/ld\+json">(.*?)</script>`).FindStringSubmatch(page)
		if m == nil {
			t.Fatalf("no JSON-LD in:\n%s", page)
		}
		var v struct {
			Graph []map[string]any `json:"@graph"`
		}
		if err := json.Unmarshal([]byte(m[1]), &v); err != nil {
			t.Fatalf("JSON-LD %s: %v", m[1], err)
		}
		for _, n := range v.Graph {
			if n["@type"] == "WebSite" {
				pub, _ := n["publisher"].(map[string]any)
				return pub["name"]
			}
		}
		t.Fatalf("no WebSite in %s", m[1])
		return nil
	}
	check := func(label, names, wantEN, wantUK string) {
		t.Helper()
		e.setting(t, "seo", names)
		if got := publisherName("/about"); got != wantEN {
			t.Errorf("%s: en publisher = %v, want %q", label, got, wantEN)
		}
		if got := publisherName("/uk/pro-mene"); got != wantUK {
			t.Errorf("%s: uk publisher = %v, want %q", label, got, wantUK)
		}
	}

	check("unset", `{"publisher":"person"}`, "P", "P")
	check("empty object", `{"publisherName":{}}`, "P", "P")
	check("both", `{"publisherName":{"en":"Alex Doe","uk":"Алекс Доу"}}`, "Alex Doe", "Алекс Доу")
	check("only default language", `{"publisherName":{"en":"Alex Doe"}}`, "Alex Doe", "Alex Doe")
	check("only other language", `{"publisherName":{"uk":"Алекс Доу"}}`, "P", "Алекс Доу")
	check("whitespace is empty", `{"publisherName":{"en":"Alex Doe","uk":"   "}}`, "Alex Doe", "Alex Doe")
	check("trimmed", `{"publisherName":{"en":"  Alex Doe "}}`, "Alex Doe", "Alex Doe")
	check("all blank", `{"publisherName":{"en":" ","uk":""}}`, "P", "P")
}

// A theme's own seo/jsonld with the call of seo 0.1.0, .Graph publisher profiles, still renders: the same graph as
// the three-argument call, the publisher named after the site.
func TestJSONLDTwoArgumentGraph(t *testing.T) {
	three, two := newEnv(t, "head"), newEnv(t, "jsonld2")
	publisher := func(e env) map[string]any {
		t.Helper()
		page := body(t, e.get("/about"))
		m := regexp.MustCompile(`(?s)<script type="application/ld\+json">(.*?)</script>`).FindStringSubmatch(page)
		if m == nil {
			t.Fatalf("no JSON-LD in:\n%s", page)
		}
		var v struct {
			Graph []map[string]any `json:"@graph"`
		}
		if err := json.Unmarshal([]byte(m[1]), &v); err != nil {
			t.Fatalf("JSON-LD %s: %v", m[1], err)
		}
		if pub := pubOf(v.Graph); pub != nil {
			return pub
		}
		t.Fatalf("no WebSite in %s", m[1])
		return nil
	}
	for _, e := range []env{three, two} {
		e.page(t, "en", "about", `{"title":"About","description":"Desc"}`)
		e.setting(t, "contact", `{"profiles":[{"label":"GitHub","url":"https://github.com/someone"}]}`)
		e.setting(t, "seo", `{"publisher":"organization"}`)
	}
	if a, b := body(t, three.get("/about")), body(t, two.get("/about")); a != b {
		t.Errorf("two-argument Graph renders differently:\n%s\n---\n%s", b, a)
	}
	pub := publisher(two)
	if same, _ := pub["sameAs"].([]any); pub["@type"] != "Organization" || pub["name"] != "P" || len(same) != 1 || same[0] != "https://github.com/someone" {
		t.Errorf("two-argument publisher = %v", pub)
	}

	// publisherName is only read by the three-argument call.
	for _, e := range []env{three, two} {
		e.setting(t, "seo", `{"publisher":"organization","publisherName":{"en":"Named"}}`)
	}
	if got := publisher(three)["name"]; got != "Named" {
		t.Errorf("three-argument publisher name = %v, want Named", got)
	}
	if got := publisher(two)["name"]; got != "P" {
		t.Errorf("two-argument publisher name = %v, want the site name", got)
	}
}

// Graph takes two or three arguments; any other count is an error, not a guess.
func TestGraphArgumentCount(t *testing.T) {
	h := seo.Head{SiteName: "P", SiteURL: "https://p.example/"}
	if _, err := h.Graph("person"); err == nil {
		t.Error("Graph(publisher): no error")
	}
	if _, err := h.Graph("person", nil, nil, nil); err == nil {
		t.Error("Graph with four arguments: no error")
	}
	for _, args := range [][]any{{nil}, {nil, nil}} {
		if g, err := h.Graph("person", args...); err != nil || g["@context"] != "https://schema.org" {
			t.Errorf("Graph(person, %d more) = %v, %v", len(args), g, err)
		}
	}
}

// Settings saved with publisherName validate against the schema; those saved before it keep validating.
func TestPublisherNameSchema(t *testing.T) {
	e := newEnv(t, "head")
	ctx := context.Background()
	users := auth.NewStore(e.db)
	u, err := users.CreateUser(ctx, "owner@example.test", "Owner", "correct horse battery staple", true)
	if err != nil {
		t.Fatal(err)
	}
	token, err := users.NewSession(ctx, u.ID, "test", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	put := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPut, fmt.Sprintf("/api/v1/sites/%d/settings/seo", e.site.ID), strings.NewReader(body))
		req.Host = "admin.localhost"
		req.Header.Set("X-Openholm", "1")
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(&http.Cookie{Name: "openholm_session", Value: token})
		rec := httptest.NewRecorder()
		e.app.Handler().ServeHTTP(rec, req)
		return rec
	}
	base := `"publisher":"person","titlePattern":"{page} — {site}","visible":false`
	for name, body := range map[string]string{
		"without publisherName": `{` + base + `}`,
		"with publisherName":    `{` + base + `,"publisherName":{"en":"Alex Doe","uk":"Алекс Доу"}}`,
	} {
		if rec := put(body); rec.Code != http.StatusOK {
			t.Errorf("%s = %d %s, want 200", name, rec.Code, rec.Body)
		}
	}
	long := `{` + base + `,"publisherName":{"en":"` + strings.Repeat("x", 201) + `"}}`
	if rec := put(long); rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("201-char name = %d %s, want 422", rec.Code, rec.Body)
	}
}

// A page whose canonical URL names another address sends no other signal: it is left out of the
// sitemap and of the hreflang of its languages, and its own head shows only the canonical.
func TestCanonicalElsewhereLeftOut(t *testing.T) {
	e := newEnv(t, "head")
	e.addLocale(t, "uk")
	e.page(t, "en", "about", `{"title":"About"}`)
	e.translate(t, "about", "uk", "pro-mene", `{"title":"Pro","seo":{"canonical":"https://elsewhere.example/pro"}}`)
	e.page(t, "en", "copy", `{"title":"Copy","seo":{"canonical":"https://elsewhere.example/copy"}}`)
	e.page(t, "en", "self", `{"title":"Self"}`)

	sm := body(t, e.get("/sitemap.xml"))
	wantIn(t, sm, "<loc>http://p.localhost/about</loc>", "<loc>http://p.localhost/self</loc>")
	wantNotIn(t, sm, "pro-mene", "/copy", "xhtml:link rel")

	wantNotIn(t, body(t, e.get("/about")), "hreflang", "og:locale:alternate")
	uk := body(t, e.get("/uk/pro-mene"))
	wantIn(t, uk, `<link rel="canonical" href="https://elsewhere.example/pro">`)
	wantNotIn(t, uk, "hreflang", "og:locale:alternate")
	wantIn(t, body(t, e.get("/copy")), `<link rel="canonical" href="https://elsewhere.example/copy">`)
}

// The seo/head parts render nothing page-specific, and never fail, for data without SEO.
func TestHeadWithoutSEOData(t *testing.T) {
	e := newEnv(t, "head")
	got := body(t, e.get("/other-data"))
	wantIn(t, got, "<title>P</title>", `<meta name="robots" content="noindex">`, "no seo here")
	wantNotIn(t, got, "og:", "twitter:", "hreflang", "ld+json", "canonical")
	e.setting(t, "seo", `{"visible":true}`)
	wantNotIn(t, body(t, e.get("/other-data")), `name="robots"`)
}

func TestNewSiteHiddenFromSearchEngines(t *testing.T) {
	e := newEnv(t, "head")
	_, err := e.app.CreateSite(context.Background(), site.CreateInput{Name: "N", Host: "n.localhost", DefaultLocale: "en", Theme: "head"})
	if err != nil {
		t.Fatal(err)
	}
	// Nothing turns visibility on: robots.txt keeps search engines away.
	n := env{app: e.app, host: "n.localhost"}
	if got := body(t, n.get("/robots.txt")); !strings.Contains(got, "Disallow: /") {
		t.Errorf("robots.txt = %q", got)
	}
}
