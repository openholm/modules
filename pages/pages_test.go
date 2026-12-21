package pages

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
	"sync/atomic"
	"testing"
	"time"

	"github.com/uptrace/bun"

	"openholm.com/core/app"
	"openholm.com/core/auth"
	"openholm.com/core/config"
	"openholm.com/core/events"
	"openholm.com/core/menus"
	"openholm.com/core/module"
	"openholm.com/core/preview"
	"openholm.com/core/site"
	"openholm.com/core/themekit"
	"openholm.com/modules/blocks"
	"openholm.com/modules/content"
)

type env struct {
	app  *app.App
	db   *bun.DB
	pub  func(context.Context, events.Event) // the app's bus, as the admin API publishes on it
	b    *blocks.Module
	c    *content.Module
	p    *Module
	site site.Site
	host string
}

// newEnv builds a real app with blocks, content and pages, migrated, with one site on theme.
func newEnv(t *testing.T, theme string) env {
	t.Helper()
	return newEnvWith(t, theme, nil)
}

// newEnvWith is newEnv with setup run on the blocks module before the start and extra parts (themes) in the build.
func newEnvWith(t *testing.T, theme string, setup func(*blocks.Module), extra ...module.Module) env {
	t.Helper()
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil))) // silence theme warnings
	t.Cleanup(func() { slog.SetDefault(prev) })
	ctx := context.Background()
	b := blocks.New()
	if setup != nil {
		setup(b)
	}
	c := content.New(b)
	p := New(c)
	var db *bun.DB
	var pub func(context.Context, events.Event)
	cfg := config.Config{Addr: "127.0.0.1:0", DataDir: t.TempDir(), AdminHost: "admin.localhost"}
	parts := append([]module.Module{b, c, p, dbCapture{&db}, busCapture{&pub}}, testThemes(t)...)
	a, err := app.New(ctx, cfg, append(parts, extra...)...)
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
	return env{app: a, db: db, pub: pub, b: b, c: c, p: p, site: s, host: host}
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
}

func (busCapture) Info() module.Info { return module.Info{Name: "buscapture", Version: "0.1.0"} }
func (b busCapture) Register(r module.Registrar) error {
	*b.pub = r.Publish
	return nil
}

// announce publishes the event the admin API sends after a write of entry e (content.published, ...).
func (e env) announce(name string, en module.Entry) {
	e.pub(context.Background(), events.Event{Name: name, SiteID: e.site.ID, Type: "pages.page", Doc: en.DocID, Entry: en.ID, Locale: en.Locale})
}

// changed announces a change the tests make behind the stores' back (a direct UPDATE, a language
// setting): the whole site is dropped from the render cache, as a settings change does.
func (e env) changed() {
	e.pub(context.Background(), events.Event{Name: events.SettingsChanged, SiteID: e.site.ID})
}

func (e env) put(t *testing.T, slug, status string, bs ...blocks.Block) {
	t.Helper()
	en, err := e.c.Put(context.Background(), content.PutInput{
		SiteID: e.site.ID, Type: "pages.page", Locale: "en", Slug: slug, Status: status,
		Fields: json.RawMessage(`{"title":"Hello","description":"About <this> page"}`),
		Blocks: bs,
	})
	if err != nil {
		t.Fatal(err)
	}
	if status == "published" {
		e.pub(context.Background(), events.Event{Name: events.ContentPublished, SiteID: e.site.ID, Type: en.Type, Doc: en.DocID, Locale: en.Locale})
	}
}

func (e env) get(path string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Host = e.host
	rec := httptest.NewRecorder()
	e.app.Handler().ServeHTTP(rec, req)
	return rec
}

func heroBlock() blocks.Block {
	return blocks.Block{Type: "hero", Data: json.RawMessage(`{"title":"Big title"}`)}
}

func paragraphBlock() blocks.Block {
	return blocks.Block{Type: "paragraph", Data: json.RawMessage(`{"spans":[{"text":"bold","marks":["strong"]}]}`)}
}

func TestHomePage(t *testing.T) {
	e := newEnv(t, "test")
	e.put(t, "home", "published", heroBlock(), paragraphBlock())
	rec := e.get("/")
	if rec.Code != 200 {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{"Hello", "Big title", "<strong>bold</strong>"} {
		if !strings.Contains(body, want) {
			t.Errorf("body lacks %q:\n%s", want, body)
		}
	}
}

func TestDefaultPageTemplate(t *testing.T) {
	e := newEnv(t, "plain")
	e.put(t, "home", "published", paragraphBlock())
	rec := e.get("/")
	if rec.Code != 200 {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{"<title>Hello</title>", `<meta name="description" content="About &lt;this&gt; page">`, "<strong>bold</strong>"} {
		if !strings.Contains(body, want) {
			t.Errorf("body lacks %q:\n%s", want, body)
		}
	}
}

func TestSlugPage(t *testing.T) {
	e := newEnv(t, "test")
	e.put(t, "about", "published", paragraphBlock())
	if rec := e.get("/about"); rec.Code != 200 {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
}

func TestHomeSlugRedirects(t *testing.T) {
	e := newEnv(t, "test")
	e.put(t, "home", "published")
	rec := e.get("/home")
	if rec.Code != http.StatusMovedPermanently {
		t.Fatalf("status = %d, want 301", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "/" {
		t.Errorf("Location = %q, want /", loc)
	}
	rec = e.get("/home?utm=x")
	if loc := rec.Header().Get("Location"); loc != "/?utm=x" {
		t.Errorf("Location with query = %q, want /?utm=x", loc)
	}
}

func TestDraftPageIs404(t *testing.T) {
	e := newEnv(t, "test")
	e.put(t, "secret", "draft")
	rec := e.get("/secret")
	if rec.Code != 404 {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "Page not found") {
		t.Errorf("body lacks default 404 text:\n%s", rec.Body.String())
	}
}

func TestPageSkipsBlockWithoutTemplate(t *testing.T) {
	e := newEnv(t, "test")
	if err := e.b.Define(blocks.Def{Type: "ghost", Schema: []byte(`{"type":"object"}`)}); err != nil {
		t.Fatal(err)
	}
	ghost := blocks.Block{Type: "ghost", Data: json.RawMessage(`{}`)}
	e.put(t, "home", "published", ghost, paragraphBlock())
	rec := e.get("/")
	if rec.Code != 200 {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "<strong>bold</strong>") {
		t.Errorf("other blocks not rendered:\n%s", rec.Body.String())
	}
}

func TestPageOddPaths(t *testing.T) {
	e := newEnv(t, "test")
	e.put(t, "home", "published")
	var lookups []string
	e.p.published = func(ctx context.Context, siteID int64, typ, locale, slug string) (content.Entry, error) {
		lookups = append(lookups, slug)
		return e.c.Published(ctx, siteID, typ, locale, slug)
	}
	for _, path := range []string{"/About", "/a/b", "/../etc", "/..%2Fetc", "/%D0%B0", "/a_b", "/-a", "/a%00b"} {
		rec := e.get(path)
		if rec.Code != 404 {
			t.Errorf("GET %s = %d, want 404", path, rec.Code)
		}
	}
	if len(lookups) != 0 {
		t.Errorf("invalid slugs reached the database: %q", lookups)
	}
	// A valid slug does reach the lookup, so the counter works.
	if rec := e.get("/missing"); rec.Code != 404 || len(lookups) != 1 {
		t.Errorf("GET /missing = %d with %d lookups, want 404 with 1", rec.Code, len(lookups))
	}
}

func TestThemeOverridesPageTemplate(t *testing.T) {
	e := newEnv(t, "test")
	e.put(t, "home", "published")
	rec := e.get("/")
	if !strings.Contains(rec.Body.String(), "THEME-PAGE-MARKER") {
		t.Errorf("body lacks theme marker:\n%s", rec.Body.String())
	}
}

// dbCapture hands the app's database to the test.
type dbCapture struct{ db **bun.DB }

func (dbCapture) Info() module.Info { return module.Info{Name: "dbcapture", Version: "0.1.0"} }
func (d dbCapture) Register(r module.Registrar) error {
	*d.db = r.DB()
	return nil
}

func TestPagesRegistersCollection(t *testing.T) {
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	ctx := context.Background()
	var db *bun.DB
	b := blocks.New()
	c := content.New(b)
	cfg := config.Config{Addr: "127.0.0.1:0", DataDir: t.TempDir(), AdminHost: "admin.localhost"}
	a, err := app.New(ctx, cfg, append([]module.Module{b, c, New(c), dbCapture{&db}}, testThemes(t)...)...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	if err := a.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	s, err := a.Sites().Create(ctx, site.CreateInput{Name: "P", Host: "p.localhost", DefaultLocale: "en", Theme: "test"})
	if err != nil {
		t.Fatal(err)
	}

	// An editor on the site, signed in by a session token.
	users := auth.NewStore(db)
	roles, err := users.ListRoles(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var editor *auth.Role
	for i := range roles {
		if roles[i].Key == "editor" {
			editor = &roles[i]
		}
	}
	if editor == nil {
		t.Fatal("no editor role")
	}
	u, err := users.CreateUser(ctx, "ed@example.test", "Ed", "correct horse battery staple", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := users.SetSiteRole(ctx, u.ID, s.ID, &editor.ID); err != nil {
		t.Fatal(err)
	}
	token, err := users.NewSession(ctx, u.ID, "test", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	do := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body))
		req.Host = "admin.localhost"
		req.Header.Set("X-Openholm", "1")
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(&http.Cookie{Name: "openholm_session", Value: token})
		rec := httptest.NewRecorder()
		a.Handler().ServeHTTP(rec, req)
		return rec
	}

	rec := do(http.MethodGet, fmt.Sprintf("/sites/%d/manifest", s.ID), "")
	if rec.Code != http.StatusOK {
		t.Fatalf("manifest = %d %s", rec.Code, rec.Body)
	}
	var m struct {
		Collections map[string]struct {
			Label            string
			TitleField       string
			DescriptionField string
			FixedSlugs       []string
			Blocks           map[string]struct{ Label string }
			Perms            struct{ Create, Edit, EditOwn, Publish, Delete bool }
			Labels           map[string]string
		}
		Strings map[string]string
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	pg, ok := m.Collections["pages.page"]
	if !ok {
		t.Fatalf("manifest has no pages.page: %s", rec.Body)
	}
	if pg.Label != "Pages" || pg.TitleField != "title" || pg.DescriptionField != "description" || len(pg.FixedSlugs) != 1 || pg.FixedSlugs[0] != "home" {
		t.Errorf("pages.page = %+v", pg)
	}
	if len(pg.Blocks) != 17 || pg.Blocks["paragraph"].Label != "Paragraph" || pg.Blocks["heading"].Label != "Heading" || pg.Blocks["hero"].Label != "Hero" ||
		pg.Blocks["quote"].Label != "Quote" || pg.Blocks["code"].Label != "Code" || pg.Blocks["divider"].Label != "Divider" ||
		pg.Blocks["image"].Label != "Image" || pg.Blocks["gallery"].Label != "Gallery" || pg.Blocks["video"].Label != "Video" ||
		pg.Blocks["listing"].Label != "Listing" || pg.Blocks["section"].Label != "Section" || pg.Blocks["cards"].Label != "Cards" ||
		pg.Blocks["stats"].Label != "Stats" || pg.Blocks["timeline"].Label != "Timeline" || pg.Blocks["facts"].Label != "Facts" ||
		pg.Blocks["button"].Label != "Button" || pg.Blocks["list"].Label != "List" {
		t.Errorf("blocks = %+v", pg.Blocks)
	}
	if !pg.Perms.Create || !pg.Perms.Edit || pg.Perms.EditOwn || !pg.Perms.Publish || !pg.Perms.Delete {
		t.Errorf("editor perms = %+v", pg.Perms)
	}
	// The generic screens name the type through pages' own strings.
	for k, key := range map[string]string{"singular": "pages.singular", "plural": "pages.plural", "new": "pages.new", "empty": "pages.empty", "emptyBody": "pages.empty.body"} {
		if pg.Labels[k] != key {
			t.Errorf("labels[%s] = %q, want %q", k, pg.Labels[k], key)
		}
	}
	if m.Strings["pages.new"] != "New page" || m.Strings["pages.empty"] != "No pages yet" || m.Strings["pages.field.description"] != "Description" {
		t.Errorf("strings = %v", m.Strings)
	}

	base := fmt.Sprintf("/sites/%d/collections/pages.page/entries", s.ID)
	rec = do(http.MethodPost, base, `{"slug":"admin","fields":{"title":"X"},"blocks":[]}`)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), `"/slug"`) || !strings.Contains(rec.Body.String(), "reserved") {
		t.Errorf("slug admin = %d %s", rec.Code, rec.Body)
	}
	rec = do(http.MethodPost, base, `{"slug":"about","fields":{"title":"About"},"blocks":[]}`)
	if rec.Code != http.StatusCreated && rec.Code != http.StatusOK {
		t.Errorf("create about = %d %s", rec.Code, rec.Body)
	}
}

func TestFirstPicksMostSpecific(t *testing.T) {
	e := newEnv(t, "chain")
	e.put(t, "home", "published", paragraphBlock())
	e.put(t, "about", "published", paragraphBlock())
	if body := e.get("/").Body.String(); !strings.Contains(body, "HOME-LAYOUT Hello") || strings.Contains(body, "<strong>") {
		t.Errorf("/ did not use page/pages.page/home:\n%s", body)
	}
	// No page/pages.page/about, so the middle link of the chain wins over the generic "page".
	about := e.get("/about").Body.String()
	if !strings.Contains(about, "TYPED-LAYOUT Hello") || strings.Contains(about, "<strong>") || strings.Contains(about, "<title>") {
		t.Errorf("/about did not use page/pages.page:\n%s", about)
	}
}

// rename publishes the live page oldSlug under newSlug through the collection.
func (e env) rename(t *testing.T, oldSlug, newSlug string) {
	t.Helper()
	ctx := context.Background()
	coll := e.c.Collection("pages.page")
	list, err := coll.List(ctx, e.site.ID, "en")
	if err != nil {
		t.Fatal(err)
	}
	for _, en := range list {
		if en.Slug != oldSlug {
			continue
		}
		upd, err := coll.Update(ctx, en.ID, module.SaveInput{
			SiteID: e.site.ID, Locale: "en", Slug: newSlug, Version: en.Version, By: 7,
			Fields: en.Fields, Blocks: json.RawMessage(`[]`),
		})
		if err != nil {
			t.Fatal(err)
		}
		pub, err := coll.Publish(ctx, e.site.ID, en.ID, upd.Version, "", 7)
		if err != nil {
			t.Fatal(err)
		}
		e.announce(events.ContentPublished, pub)
		return
	}
	t.Fatalf("no page %q", oldSlug)
}

func wantRedirect(t *testing.T, rec *httptest.ResponseRecorder, to string) {
	t.Helper()
	if rec.Code != http.StatusMovedPermanently || rec.Header().Get("Location") != to {
		t.Errorf("got %d Location %q, want 301 %q", rec.Code, rec.Header().Get("Location"), to)
	}
}

func TestSlugHistory301(t *testing.T) {
	e := newEnv(t, "test")
	e.put(t, "about", "published")
	e.rename(t, "about", "me")
	wantRedirect(t, e.get("/about?x=1"), "/me?x=1")
	wantRedirect(t, e.get("/about"), "/me")
	if rec := e.get("/me"); rec.Code != 200 {
		t.Errorf("/me = %d", rec.Code)
	}
	if rec := e.get("/nope"); rec.Code != 404 {
		t.Errorf("/nope = %d, want 404", rec.Code)
	}
}

// On a site with every language prefixed the module redirects are one hop to a prefixed address: the "home" slug to the
// language root, and a former slug to the current one. Neither goes through the generic 302 to the prefix first.
func TestPrefixedModuleRedirectsOneHop(t *testing.T) {
	e := newEnv(t, "test")
	if err := e.app.Sites().SetURLMode(context.Background(), e.site.ID, site.URLPrefixed); err != nil {
		t.Fatal(err)
	}
	e.put(t, "home", "published")
	e.put(t, "old", "published")
	e.rename(t, "old", "new")

	wantRedirect(t, e.get("/en/home"), "/en/")
	wantRedirect(t, e.get("/en/home?utm=x"), "/en/?utm=x")
	wantRedirect(t, e.get("/en/old"), "/en/new")
	if rec := e.get("/en/new"); rec.Code != 200 {
		t.Errorf("/en/new = %d, want 200", rec.Code)
	}
}

func TestSlugChainCollapses(t *testing.T) {
	e := newEnv(t, "test")
	e.put(t, "a", "published")
	e.rename(t, "a", "b")
	e.rename(t, "b", "c")
	wantRedirect(t, e.get("/a"), "/c")
	wantRedirect(t, e.get("/b"), "/c")
}

func TestSlugRenameBack(t *testing.T) {
	e := newEnv(t, "test")
	e.put(t, "a", "published")
	e.rename(t, "a", "b")
	e.rename(t, "b", "a")
	if rec := e.get("/a"); rec.Code != 200 {
		t.Errorf("/a = %d, want the live page", rec.Code)
	}
	wantRedirect(t, e.get("/b"), "/a")
}

func TestRenamedToHomeRedirectsToRoot(t *testing.T) {
	e := newEnv(t, "test")
	e.put(t, "start", "published")
	e.rename(t, "start", "home")
	wantRedirect(t, e.get("/start"), "/")
	wantRedirect(t, e.get("/start?utm=x"), "/?utm=x")
}

func TestUnpublishedEntryOldSlug404(t *testing.T) {
	e := newEnv(t, "test")
	e.put(t, "about", "published")
	e.rename(t, "about", "me")
	coll := e.c.Collection("pages.page")
	list, _ := coll.List(context.Background(), e.site.ID, "en")
	if _, err := coll.Unpublish(context.Background(), e.site.ID, list[0].ID, list[0].Version, 7); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/about", "/me"} {
		if rec := e.get(path); rec.Code != 404 {
			t.Errorf("%s = %d, want 404", path, rec.Code)
		}
	}
}

// A theme without its own 404 gets the default template; a miss is never a 500.
func TestMissAnswers404OnAThemeWithoutOwn404(t *testing.T) {
	e := newEnv(t, "chain")
	if rec := e.get("/missing"); rec.Code != 404 {
		t.Errorf("/missing = %d, want 404", rec.Code)
	}
	if rec := e.get("/a/b"); rec.Code != 404 {
		t.Errorf("/a/b = %d, want 404", rec.Code)
	}
}

// entry returns the stored page with slug.
func (e env) entry(t *testing.T, slug string) module.Entry {
	t.Helper()
	ctx := context.Background()
	coll := e.c.Collection("pages.page")
	list, err := coll.List(ctx, e.site.ID, "en")
	if err != nil {
		t.Fatal(err)
	}
	for _, en := range list {
		if en.Slug == slug {
			full, err := coll.Get(ctx, e.site.ID, en.ID)
			if err != nil {
				t.Fatal(err)
			}
			return full
		}
	}
	t.Fatalf("no page %q", slug)
	return module.Entry{}
}

func (e env) previewToken(t *testing.T, entryID string) string {
	t.Helper()
	raw, err := preview.NewStore(e.db, time.Now).Create(context.Background(), e.site.ID, "pages.page", entryID, preview.KindPanel, time.Hour, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestPreviewShowsDraftWithBlockMarks(t *testing.T) {
	e := newEnv(t, "plain")
	e.put(t, "about", "published", paragraphBlock())
	about := e.entry(t, "about")
	_, err := e.c.Collection("pages.page").Update(context.Background(), about.ID, module.SaveInput{
		SiteID: e.site.ID, Locale: "en", Slug: "about", Version: about.Version, By: 7,
		Fields: json.RawMessage(`{"title":"Draft title"}`),
		Blocks: json.RawMessage(`[{"id":"blk001","type":"paragraph","data":{"spans":[{"text":"draft text"}]}}]`),
	})
	if err != nil {
		t.Fatal(err)
	}
	rec := e.get("/_preview/" + e.previewToken(t, about.ID))
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("preview = %d %s", rec.Code, body)
	}
	for _, want := range []string{"<title>Draft title</title>", `<div data-openholm-block="blk001" style="display:contents">`,
		"draft text", `<meta name="robots" content="noindex">`, `data-admin-origin="http://admin.localhost"`} {
		if !strings.Contains(body, want) {
			t.Errorf("preview lacks %q:\n%s", want, body)
		}
	}
	// The public page still shows the live copy, unmarked.
	pub := e.get("/about").Body.String()
	if !strings.Contains(pub, "<title>Hello</title>") || strings.Contains(pub, "Draft title") || strings.Contains(pub, "data-openholm-block") {
		t.Errorf("public page:\n%s", pub)
	}
}

func TestPreviewOfUnpublishedPage(t *testing.T) {
	e := newEnv(t, "plain")
	e.put(t, "soon", "draft", paragraphBlock())
	if rec := e.get("/soon"); rec.Code != http.StatusNotFound {
		t.Errorf("public draft = %d, want 404", rec.Code)
	}
	rec := e.get("/_preview/" + e.previewToken(t, e.entry(t, "soon").ID))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "<strong>bold</strong>") {
		t.Errorf("preview = %d %s", rec.Code, rec.Body)
	}
}

// docrefParagraph links the word "target" to the document doc.
func docrefParagraph(doc string) blocks.Block {
	return blocks.Block{Type: "paragraph", Data: json.RawMessage(
		`{"spans":[{"text":"see "},{"text":"target","docref":{"type":"pages.page","doc":"` + doc + `"}}]}`)}
}

func TestDocrefFollowsRename(t *testing.T) {
	e := newEnv(t, "links")
	e.put(t, "target", "published")
	doc := e.entry(t, "target").DocID
	e.put(t, "source", "published", docrefParagraph(doc))
	want := func(href string) {
		t.Helper()
		body := e.get("/source").Body.String()
		w := `see <a href="` + href + `" data-doc="` + doc + `" data-locale="en">target</a>`
		if !strings.Contains(body, w) {
			t.Errorf("want %q in:\n%s", w, body)
		}
	}
	want("/target")
	e.rename(t, "target", "renamed")
	want("/renamed")
	// The home page resolves to the root.
	e.rename(t, "renamed", "home")
	want("/")
}

func TestDocrefUnpublishedIsText(t *testing.T) {
	e := newEnv(t, "links")
	e.put(t, "target", "draft")
	doc := e.entry(t, "target").DocID
	e.put(t, "source", "published", docrefParagraph(doc))
	body := e.get("/source").Body.String()
	if !strings.Contains(body, "see target") || strings.Contains(body, "<a ") {
		t.Errorf("draft target should give plain text:\n%s", body)
	}
	// Unknown document and a type this module does not serve: plain text as well.
	e.put(t, "other", "published",
		docrefParagraph("nope"),
		blocks.Block{Type: "paragraph", Data: json.RawMessage(`{"spans":[{"text":"x","docref":{"type":"portfolio.case","doc":"` + doc + `"}}]}`)})
	if body := e.get("/other").Body.String(); strings.Contains(body, "<a ") {
		t.Errorf("unresolvable docrefs rendered a link:\n%s", body)
	}
}

// The preview resolves a docref to the live address of its target, like the public page.
func TestDocrefInPreview(t *testing.T) {
	e := newEnv(t, "links")
	e.put(t, "target", "published")
	doc := e.entry(t, "target").DocID
	e.put(t, "source", "draft", docrefParagraph(doc))
	rec := e.get("/_preview/" + e.previewToken(t, e.entry(t, "source").ID))
	if !strings.Contains(rec.Body.String(), `<a href="/target"`) {
		t.Errorf("preview:\n%s", rec.Body)
	}
}

// putIn stores a published page in locale with the given title.
func (e env) putIn(t *testing.T, locale, slug, title string) {
	t.Helper()
	en, err := e.c.Put(context.Background(), content.PutInput{
		SiteID: e.site.ID, Type: "pages.page", Locale: locale, Slug: slug, Status: "published",
		Fields: json.RawMessage(`{"title":"` + title + `"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	e.pub(context.Background(), events.Event{Name: events.ContentPublished, SiteID: e.site.ID, Type: en.Type, Doc: en.DocID, Locale: en.Locale})
}

func (e env) addLocale(t *testing.T, code string) {
	t.Helper()
	if err := e.app.AddLocale(context.Background(), e.site.ID, code); err != nil {
		t.Fatal(err)
	}
}

func TestPagesPerLanguage(t *testing.T) {
	e := newEnv(t, "plain")
	e.addLocale(t, "uk")
	e.putIn(t, "en", "home", "Home EN")
	e.putIn(t, "en", "about", "About EN")
	e.putIn(t, "uk", "home", "Home UK")
	e.putIn(t, "uk", "pro-mene", "About UK")
	for path, want := range map[string]string{
		"/": "<title>Home EN</title>", "/about": "<title>About EN</title>",
		"/uk/": "<title>Home UK</title>", "/uk/pro-mene": "<title>About UK</title>",
	} {
		rec := e.get(path)
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), want) {
			t.Errorf("%s = %d, want 200 with %q:\n%s", path, rec.Code, want, rec.Body)
		}
	}
	if body := e.get("/uk/pro-mene").Body.String(); !strings.Contains(body, `<html lang="uk">`) {
		t.Errorf("uk page lang:\n%s", body)
	}
	// A page exists only in its own language.
	for _, path := range []string{"/uk/about", "/pro-mene"} {
		if rec := e.get(path); rec.Code != 404 {
			t.Errorf("%s = %d, want 404", path, rec.Code)
		}
	}
	wantRedirect(t, e.get("/en/about?x=1"), "/about?x=1")
}

func TestUkHomeRedirect(t *testing.T) {
	e := newEnv(t, "test")
	e.addLocale(t, "uk")
	e.putIn(t, "uk", "home", "Home UK")
	wantRedirect(t, e.get("/uk/home"), "/uk/")
	wantRedirect(t, e.get("/uk/home?a=1"), "/uk/?a=1")
	wantRedirect(t, e.get("/home"), "/")
}

func TestSlugHistoryPerLanguage(t *testing.T) {
	e := newEnv(t, "test")
	e.addLocale(t, "uk")
	e.putIn(t, "uk", "start", "Start")
	coll := e.c.Collection("pages.page")
	ctx := context.Background()
	list, err := coll.List(ctx, e.site.ID, "uk")
	if err != nil || len(list) != 1 {
		t.Fatalf("uk list = %v, %v", list, err)
	}
	en := list[0]
	upd, err := coll.Update(ctx, en.ID, module.SaveInput{
		SiteID: e.site.ID, Locale: "uk", Slug: "pochatok", Version: en.Version, By: 7,
		Fields: en.Fields, Blocks: json.RawMessage(`[]`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := coll.Publish(ctx, e.site.ID, en.ID, upd.Version, "", 7); err != nil {
		t.Fatal(err)
	}
	wantRedirect(t, e.get("/uk/start"), "/uk/pochatok")
	if rec := e.get("/start"); rec.Code != 404 {
		t.Errorf("/start = %d, want 404 (the old address is uk's)", rec.Code)
	}
}

// Review Focus 5: a language code equal to a page address is refused, naming the page.
func TestAddLocaleClashesWithSlug(t *testing.T) {
	e := newEnv(t, "test")
	e.putIn(t, "en", "uk", "Ukraine trip")
	err := e.app.AddLocale(context.Background(), e.site.ID, "uk")
	if err == nil || !strings.Contains(err.Error(), "Ukraine trip") {
		t.Fatalf("err = %v, want a refusal naming the page", err)
	}
	s, _ := e.app.Sites().ByID(context.Background(), e.site.ID)
	if s.HasLocale("uk") {
		t.Error("uk was added")
	}
	if rec := e.get("/uk"); rec.Code != 200 {
		t.Errorf("/uk = %d, want the page", rec.Code)
	}
	// Through the CLI too.
	if err := e.app.RunCommand(context.Background(), []string{"site", "locale", "add", "--site", "1", "--locale", "uk"}); err == nil || !strings.Contains(err.Error(), "Ukraine trip") {
		t.Errorf("CLI err = %v", err)
	}
}

// translate adds the en page slug in locale, published at newSlug with title, through the collection.
func (e env) translate(t *testing.T, slug, locale, newSlug, title string) module.Entry {
	t.Helper()
	ctx := context.Background()
	coll := e.c.Collection("pages.page")
	tr, err := coll.Translate(ctx, e.site.ID, e.entry(t, slug).ID, locale, "copy", 7)
	if err != nil {
		t.Fatal(err)
	}
	upd, err := coll.Update(ctx, tr.ID, module.SaveInput{
		SiteID: e.site.ID, Slug: newSlug, Version: tr.Version, By: 7,
		Fields: json.RawMessage(`{"title":"` + title + `"}`), Blocks: tr.Blocks,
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

func TestTranslationsHelper(t *testing.T) {
	e := newEnv(t, "langs")
	e.addLocale(t, "uk")
	e.putIn(t, "en", "about", "About EN")
	doc := e.entry(t, "about").DocID
	uk := e.translate(t, "about", "uk", "pro-mene", "Pro UK")
	both := func(path, want string) {
		t.Helper()
		body := e.get(path).Body.String()
		if !strings.Contains(body, "<ul>"+want+"</ul>") || !strings.Contains(body, "doc="+doc) {
			t.Errorf("%s: want translations %q and doc %s in:\n%s", path, want, doc, body)
		}
	}
	both("/about", "[en /about About EN true][uk /uk/pro-mene Pro UK false]")
	both("/uk/pro-mene", "[en /about About EN false][uk /uk/pro-mene Pro UK true]")

	// Unpublished uk: en only.
	coll := e.c.Collection("pages.page")
	ctx := context.Background()
	un, err := coll.Unpublish(ctx, e.site.ID, uk.ID, uk.Version, 7)
	if err != nil {
		t.Fatal(err)
	}
	e.announce(events.ContentUnpublished, un)
	both("/about", "[en /about About EN true]")

	// uk live but hidden from search engines: en only. The seo fields arrive with the seo module
	// (B5), so the live copy is written directly.
	if _, err := coll.Publish(ctx, e.site.ID, uk.ID, un.Version, "", 7); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.ExecContext(ctx, `UPDATE content_entries SET published_fields = '{"title":"Pro UK","seo":{"noindex":true}}' WHERE id = ?`, uk.ID); err != nil {
		t.Fatal(err)
	}
	e.changed()
	both("/about", "[en /about About EN true]")

	// Malformed seo fields fail closed: the language is left out.
	if _, err := e.db.ExecContext(ctx, `UPDATE content_entries SET published_fields = '{"title":"Pro UK","seo":{"noindex":"yes"}}' WHERE id = ?`, uk.ID); err != nil {
		t.Fatal(err)
	}
	e.changed()
	both("/about", "[en /about About EN true]")

	// A hidden language is not offered either.
	if _, err := e.db.ExecContext(ctx, `UPDATE content_entries SET published_fields = '{"title":"Pro UK"}' WHERE id = ?`, uk.ID); err != nil {
		t.Fatal(err)
	}
	e.changed()
	both("/about", "[en /about About EN true][uk /uk/pro-mene Pro UK false]")
	if err := e.app.Sites().SetLocaleHidden(ctx, e.site.ID, "uk", true); err != nil {
		t.Fatal(err)
	}
	e.changed()
	both("/about", "[en /about About EN true]")
}

// A docref resolves in the request language, else to the default language's live entry, else to text.
func TestDocrefLanguageFallback(t *testing.T) {
	e := newEnv(t, "langs")
	e.addLocale(t, "uk")
	e.put(t, "target", "published")
	doc := e.entry(t, "target").DocID
	e.put(t, "source", "published", docrefParagraph(doc))
	e.translate(t, "source", "uk", "dzherelo", "Dzherelo")
	link := func(want string) {
		t.Helper()
		body := e.get("/uk/dzherelo").Body.String()
		if !strings.Contains(body, want) {
			t.Errorf("want %q in:\n%s", want, body)
		}
	}
	link(`see <a href="/target">target</a>`) // no uk target: the en page
	ukTarget := e.translate(t, "target", "uk", "tsil", "Tsil")
	link(`see <a href="/uk/tsil">target</a>`)

	// No live entry in any language: plain text.
	coll := e.c.Collection("pages.page")
	ctx := context.Background()
	un, err := coll.Unpublish(ctx, e.site.ID, ukTarget.ID, ukTarget.Version, 7)
	if err != nil {
		t.Fatal(err)
	}
	e.announce(events.ContentUnpublished, un)
	en := e.entry(t, "target")
	if un, err = coll.Unpublish(ctx, e.site.ID, en.ID, en.Version, 7); err != nil {
		t.Fatal(err)
	}
	e.announce(events.ContentUnpublished, un)
	link(`see target`)
}

func TestMenuFollowsRename(t *testing.T) {
	e := newEnv(t, "menus")
	e.put(t, "home", "published")
	e.put(t, "about", "published")
	about := e.entry(t, "about")
	items := []menus.Item{{Kind: menus.KindPage, Type: "pages.page", Doc: about.DocID, Labels: map[string]string{}}}
	if err := e.app.Menus().Save(context.Background(), e.site.ID, "header", items, 0); err != nil {
		t.Fatal(err)
	}
	nav := func(path string) string {
		t.Helper()
		body := e.get(path).Body.String()
		i, j := strings.Index(body, "<nav>"), strings.Index(body, "</nav>")
		if i < 0 || j < 0 {
			t.Fatalf("%s: no nav in\n%s", path, body)
		}
		return body[i+len("<nav>") : j]
	}
	if got := nav("/about"); got != "[Hello /about A]" {
		t.Errorf("/about nav = %s", got)
	}
	if got := nav("/"); got != "[Hello /about]" {
		t.Errorf("home nav = %s", got)
	}
	e.rename(t, "about", "me")
	if got := nav("/me"); got != "[Hello /me A]" {
		t.Errorf("after rename nav = %s, want the new address, still active", got)
	}
	// The page has no uk entry: the uk home's menu leaves it out.
	e.addLocale(t, "uk")
	e.putIn(t, "uk", "home", "Головна")
	if got := nav("/uk/"); got != "" {
		t.Errorf("uk nav = %s, want empty", got)
	}
}

// liveLookups counts the queries that read one document's live address.
type liveLookups struct {
	doc string
	n   atomic.Int32
}

func (*liveLookups) BeforeQuery(ctx context.Context, _ *bun.QueryEvent) context.Context { return ctx }
func (l *liveLookups) AfterQuery(_ context.Context, ev *bun.QueryEvent) {
	if strings.Contains(ev.Query, "published_slug IS NOT NULL") && strings.Contains(ev.Query, l.doc) {
		l.n.Add(1)
	}
}

// Five links to one page cost one address lookup, on the public page and in the preview alike.
func TestDocrefLookupsOncePerRequest(t *testing.T) {
	e := newEnv(t, "links")
	e.put(t, "target", "published")
	doc := e.entry(t, "target").DocID
	e.put(t, "source", "published", docrefParagraph(doc), docrefParagraph(doc), docrefParagraph(doc), docrefParagraph(doc), docrefParagraph(doc))
	lookups := &liveLookups{doc: doc}
	e.db.AddQueryHook(lookups)

	body := e.get("/source").Body.String()
	if n := strings.Count(body, `<a href="/target"`); n != 5 {
		t.Fatalf("links in the page = %d, want 5:\n%s", n, body)
	}
	if n := lookups.n.Load(); n != 1 {
		t.Errorf("public page ran %d address lookups, want 1", n)
	}

	lookups.n.Store(0)
	e.put(t, "draft", "draft", docrefParagraph(doc), docrefParagraph(doc), docrefParagraph(doc))
	body = e.get("/_preview/" + e.previewToken(t, e.entry(t, "draft").ID)).Body.String()
	if n := strings.Count(body, `<a href="/target"`); n != 3 {
		t.Fatalf("links in the preview = %d, want 3:\n%s", n, body)
	}
	if n := lookups.n.Load(); n != 1 {
		t.Errorf("preview ran %d address lookups, want 1", n)
	}
}

// retitle publishes the live page slug under a new title, through the collection, and announces it.
func (e env) retitle(t *testing.T, slug, title string) {
	t.Helper()
	ctx := context.Background()
	coll := e.c.Collection("pages.page")
	en := e.entry(t, slug)
	upd, err := coll.Update(ctx, en.ID, module.SaveInput{
		SiteID: e.site.ID, Locale: "en", Slug: slug, Version: en.Version, By: 7,
		Fields: json.RawMessage(`{"title":"` + title + `"}`), Blocks: en.Blocks,
	})
	if err != nil {
		t.Fatal(err)
	}
	pub, err := coll.Publish(ctx, e.site.ID, en.ID, upd.Version, "", 7)
	if err != nil {
		t.Fatal(err)
	}
	e.announce(events.ContentPublished, pub)
}

// countRenders counts the page lookups (one per render) by slug.
func (e env) countRenders() map[string]int {
	n := map[string]int{}
	inner := e.p.published
	e.p.published = func(ctx context.Context, siteID int64, typ, locale, slug string) (content.Entry, error) {
		n[slug]++
		return inner(ctx, siteID, typ, locale, slug)
	}
	return n
}

func TestPublishDropsTaggedOnly(t *testing.T) {
	e := newEnv(t, "test")
	e.put(t, "home", "published", paragraphBlock())
	e.put(t, "about", "published", paragraphBlock())
	renders := e.countRenders()
	for range 2 {
		e.get("/")
		e.get("/about")
	}
	if renders["home"] != 1 || renders["about"] != 1 {
		t.Fatalf("renders = %v, want one each (the second from the cache)", renders)
	}
	e.retitle(t, "about", "About v2")
	if body := e.get("/about").Body.String(); !strings.Contains(body, "<h1>About v2</h1>") {
		t.Errorf("/about after publish:\n%s", body)
	}
	e.get("/")
	if renders["about"] != 2 || renders["home"] != 1 {
		t.Errorf("renders = %v, want about re-rendered and home (no link to about) still cached", renders)
	}
}

func TestDocrefLinkDropped(t *testing.T) {
	e := newEnv(t, "links")
	e.put(t, "about", "published")
	doc := e.entry(t, "about").DocID
	e.put(t, "home", "published", docrefParagraph(doc))
	renders := e.countRenders()
	if body := e.get("/").Body.String(); !strings.Contains(body, `<a href="/about"`) {
		t.Fatalf("home:\n%s", body)
	}
	e.put(t, "other", "published") // a page home does not link: home stays cached
	e.get("/")
	if renders["home"] != 1 {
		t.Fatalf("home renders = %d after an unrelated publish, want 1", renders["home"])
	}
	e.rename(t, "about", "about-us")
	if body := e.get("/").Body.String(); !strings.Contains(body, `<a href="/about-us"`) {
		t.Errorf("home after the rename still links the old address:\n%s", body)
	}
	if renders["home"] != 2 {
		t.Errorf("home renders = %d, want 2", renders["home"])
	}
}

// newMenuEnv is newEnv on the "menus" theme with a header menu linking home: its 404 page shows the menu,
// so a 404 render collects tags like a real theme's.
func newMenuEnv(t *testing.T) env {
	t.Helper()
	e := newEnv(t, "menus")
	e.put(t, "home", "published")
	items := []menus.Item{{Kind: menus.KindPage, Type: "pages.page", Doc: e.entry(t, "home").DocID, Labels: map[string]string{}}}
	if err := e.app.Menus().Save(context.Background(), e.site.ID, "header", items, 0); err != nil {
		t.Fatal(err)
	}
	return e
}

func wantCode(t *testing.T, e env, path string, code int) {
	t.Helper()
	if rec := e.get(path); rec.Code != code {
		t.Errorf("GET %s = %d, want %d:\n%s", path, rec.Code, code, rec.Body)
	}
}

// A cached 404 (with the layout's menu) gives way at once to a page published at its path.
func TestPublishAtCached404(t *testing.T) {
	e := newMenuEnv(t)
	if body := e.get("/new").Body.String(); !strings.Contains(body, "[Hello /]") {
		t.Fatalf("the 404 does not show the menu:\n%s", body)
	}
	wantCode(t, e, "/new", 404)
	e.put(t, "new", "published")
	wantCode(t, e, "/new", 200)
}

func TestRepublishAfterUnpublish(t *testing.T) {
	e := newMenuEnv(t)
	e.put(t, "about", "published")
	wantCode(t, e, "/about", 200)
	coll := e.c.Collection("pages.page")
	ctx := context.Background()
	en := e.entry(t, "about")
	un, err := coll.Unpublish(ctx, e.site.ID, en.ID, en.Version, 7)
	if err != nil {
		t.Fatal(err)
	}
	e.announce(events.ContentUnpublished, un)
	wantCode(t, e, "/about", 404)
	wantCode(t, e, "/about", 404) // now cached
	pub, err := coll.Publish(ctx, e.site.ID, en.ID, un.Version, "", 7)
	if err != nil {
		t.Fatal(err)
	}
	e.announce(events.ContentPublished, pub)
	wantCode(t, e, "/about", 200)
}

// A rename onto a path cached as a 404 shows the page there; the old path's 301 is never stored.
func TestRenameOntoCached404(t *testing.T) {
	e := newMenuEnv(t)
	e.put(t, "a", "published")
	wantCode(t, e, "/b", 404)
	wantCode(t, e, "/b", 404)
	e.rename(t, "a", "b")
	wantCode(t, e, "/b", 200)
	redirects := 0
	inner := e.p.redirect
	e.p.redirect = func(ctx context.Context, siteID int64, typ, locale, slug string) (string, bool) {
		redirects++
		return inner(ctx, siteID, typ, locale, slug)
	}
	wantRedirect(t, e.get("/a"), "/b")
	wantRedirect(t, e.get("/a"), "/b")
	if redirects != 2 {
		t.Errorf("old address answered %d times by the module, want 2 (a 301 is never stored)", redirects)
	}
}

// A translation published at a language path visited before shows at once.
func TestTranslationAtCached404(t *testing.T) {
	e := newMenuEnv(t)
	e.addLocale(t, "uk")
	e.putIn(t, "en", "about", "About")
	wantCode(t, e, "/uk/pro-mene", 404)
	wantCode(t, e, "/uk/pro-mene", 404)
	e.translate(t, "about", "uk", "pro-mene", "Pro")
	wantCode(t, e, "/uk/pro-mene", 200)
}

// A docref to a document of another type with an address resolves to its live page; an unpublished one is text.
func TestDocrefToOtherTypeResolves(t *testing.T) {
	e := newEnv(t, "links")
	if err := e.c.DefineType(content.TypeDef{
		Name: "test.case", Fields: []byte(`{"type":"object"}`), Path: func(slug string) string { return "/cases/" + slug },
	}); err != nil {
		t.Fatal(err)
	}
	putCase := func(slug, status string) content.Entry {
		t.Helper()
		en, err := e.c.Put(context.Background(), content.PutInput{
			SiteID: e.site.ID, Type: "test.case", Locale: "en", Slug: slug, Status: status, Fields: json.RawMessage(`{"title":"Case"}`),
		})
		if err != nil {
			t.Fatal(err)
		}
		return en
	}
	live, draft := putCase("alpha", "published"), putCase("beta", "draft")
	ref := func(doc string) blocks.Block {
		return blocks.Block{Type: "paragraph", Data: json.RawMessage(
			`{"spans":[{"text":"see "},{"text":"target","docref":{"type":"test.case","doc":"` + doc + `"}}]}`)}
	}
	e.put(t, "source", "published", ref(live.DocID))
	want := `see <a href="/cases/alpha" data-doc="` + live.DocID + `" data-locale="en">target</a>`
	if body := e.get("/source").Body.String(); !strings.Contains(body, want) {
		t.Errorf("want %q in:\n%s", want, body)
	}
	e.put(t, "plain", "published", ref(draft.DocID))
	if body := e.get("/plain").Body.String(); !strings.Contains(body, "see target") || strings.Contains(body, "<a ") {
		t.Errorf("draft target should give plain text:\n%s", body)
	}
}

// A listing of a type with a Sort shows its entries in that order, each card with the entry's decoded fields.
func TestListingUsesTypeSortAndFields(t *testing.T) {
	e := newEnv(t, "plain")
	rank := func(en content.Entry) int {
		var f struct{ Rank int }
		_ = json.Unmarshal(en.Fields, &f)
		return f.Rank
	}
	if err := e.c.DefineType(content.TypeDef{
		Name: "test.case", Fields: []byte(`{"type":"object"}`), Path: func(slug string) string { return "/cases/" + slug },
		Sort: func(a, b content.Entry) int { return rank(a) - rank(b) },
	}); err != nil {
		t.Fatal(err)
	}
	for slug, r := range map[string]int{"c": 3, "a": 1, "b": 2} {
		if _, err := e.c.Put(context.Background(), content.PutInput{
			SiteID: e.site.ID, Type: "test.case", Locale: "en", Slug: slug, Status: "published",
			Fields: json.RawMessage(fmt.Sprintf(`{"title":%q,"rank":%d,"status":"live"}`, slug, r)),
		}); err != nil {
			t.Fatal(err)
		}
	}
	e.put(t, "list", "published")
	page, err := e.c.Published(context.Background(), e.site.ID, "pages.page", "en", "list")
	if err != nil {
		t.Fatal(err)
	}
	items := e.p.list(context.Background(), e.site, page)("test.case", 2)
	if len(items) != 2 || items[0].Title != "a" || items[1].Title != "b" {
		t.Fatalf("items = %+v, want a then b", items)
	}
	if items[0].Fields["status"] != "live" || items[0].Fields["rank"] != float64(1) {
		t.Errorf("fields = %v", items[0].Fields)
	}
}
