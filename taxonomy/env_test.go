package taxonomy_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/go-chi/chi/v5"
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
	"openholm.com/modules/seo"
	"openholm.com/modules/taxonomy"
)

const (
	topics = "test_topics" // a tree vocabulary with term pages
	labels = "test_labels" // a flat vocabulary without term pages
)

// testModule uses taxonomy as a real module would: it declares its permissions, two vocabularies, a type
// "test.note" (Path /notes/<slug>) with a field of each, and a type "test.post" whose "cat" (topics) is shared by
// every language and whose "tags" (labels) are per language. The topics' address mode is mode (nil: flat).
type testModule struct {
	c    *content.Module
	tax  *taxonomy.Module
	mode *atomic.Value // taxonomy.PathMode of the topics
}

func (testModule) Info() module.Info {
	return module.Info{Name: "test", Version: "0.1.0", Requires: map[string]string{"content": ">=0.2.7", "taxonomy": ">=0.1.0"}}
}

var termPerms = module.CollectionPerms{
	Create: "test.terms.create", Edit: "test.terms.edit", Publish: "test.terms.publish", Delete: "test.terms.delete",
}

var noteSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["title"],
  "properties": {
    "title": {"type": "string", "minLength": 1, "maxLength": 200},
    "topics": ` + taxonomy.Field(taxonomy.FieldOpts{Vocabulary: topics, Title: "Topics"}) + `,
    "labels": ` + taxonomy.Field(taxonomy.FieldOpts{Vocabulary: labels, Max: 3, Create: true, Title: "Labels"}) + `
  }
}`

var postSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["title"],
  "properties": {
    "title": {"type": "string", "minLength": 1, "maxLength": 200},
    "cat": ` + strings.TrimSuffix(taxonomy.Field(taxonomy.FieldOpts{Vocabulary: topics, Max: 1, Title: "Category"}), "}") + `, "x-openholm-shared": true},
    "tags": ` + taxonomy.Field(taxonomy.FieldOpts{Vocabulary: labels, Title: "Tags"}) + `
  }
}`

func (m testModule) Register(r module.Registrar) error {
	for _, id := range []string{termPerms.Create, termPerms.Edit, termPerms.Publish, termPerms.Delete, "test.notes.edit"} {
		r.Permission(module.Permission{ID: id, Label: id, Group: "Test", Defaults: []string{"editor"}})
	}
	r.PanelGroup(module.PanelGroup{ID: "test", Label: "Test", Order: 20})
	if err := m.c.DefineType(content.TypeDef{
		Name: "test.note", Fields: []byte(noteSchema), Path: func(slug string) string { return "/notes/" + slug },
	}); err != nil {
		return err
	}
	r.Collection(module.CollectionDef{
		Type: "test.note", Label: "Notes", Section: module.SectionContent, Order: 20, TitleField: "title",
		Fields: json.RawMessage(noteSchema), Impl: m.c.Collection("test.note"),
		Perms: module.CollectionPerms{Create: "test.notes.edit", Edit: "test.notes.edit", Publish: "test.notes.edit", Delete: "test.notes.edit"},
	})
	if err := m.c.DefineType(content.TypeDef{
		Name: "test.post", Fields: []byte(postSchema), Path: func(slug string) string { return "/posts/" + slug },
	}); err != nil {
		return err
	}
	r.Collection(module.CollectionDef{
		Type: "test.post", Label: "Posts", Section: module.SectionContent, Order: 23, TitleField: "title",
		Fields: json.RawMessage(postSchema), Impl: m.c.Collection("test.post"),
		Perms: module.CollectionPerms{Create: "test.notes.edit", Edit: "test.notes.edit", Publish: "test.notes.edit", Delete: "test.notes.edit"},
	})
	if err := m.tax.DefineVocabulary(taxonomy.Vocabulary{
		Name: topics, Tree: true, Label: "Topics", Path: func(slug string) string { return "/blog/category/" + slug },
		Mode:  func(context.Context, int64) taxonomy.PathMode { return m.mode.Load().(taxonomy.PathMode) },
		Perms: termPerms, Group: "test", Order: 21,
		Preview: func(w http.ResponseWriter, _ *http.Request, e module.Entry) { fmt.Fprint(w, "preview of "+e.Slug) },
	}); err != nil {
		return err
	}
	if err := m.tax.DefineVocabulary(taxonomy.Vocabulary{
		Name: labels, Label: "Labels", Perms: termPerms, Group: "test", Icon: "tag", Order: 22,
	}); err != nil {
		return err
	}
	if err := m.tax.Attach("test.post", []byte(postSchema)); err != nil {
		return err
	}
	return m.tax.Attach("test.note", []byte(noteSchema))
}

// probe serves public pages that only call the taxonomy addresses and Related, so the tests can read what they tag in
// the render cache: each answer carries the count of renders, which a page served from the cache does not change.
type probe struct {
	tax     *taxonomy.Module
	r       module.Registrar
	renders atomic.Int64
}

func (*probe) Info() module.Info {
	return module.Info{Name: "probe", Version: "0.1.0", Requires: map[string]string{"taxonomy": ">=0.1.0"}}
}

func (p *probe) Register(r module.Registrar) error {
	p.r = r
	answer := func(w http.ResponseWriter, v ...any) {
		fmt.Fprintln(w, append([]any{p.renders.Add(1)}, v...)...)
	}
	r.PublicRoute(http.MethodGet, "/probe/termpath/{doc}", func(w http.ResponseWriter, req *http.Request) {
		s, _ := site.FromContext(req.Context())
		path, ok := p.tax.TermPath(req.Context(), s.ID, topics, chi.URLParam(req, "doc"), "en", taxonomy.Nested)
		answer(w, path, ok)
	})
	r.PublicRoute(http.MethodGet, "/probe/resolve/*", func(w http.ResponseWriter, req *http.Request) {
		s, _ := site.FromContext(req.Context())
		doc, canonical, err := p.tax.ResolvePath(req.Context(), s.ID, topics, "en", chi.URLParam(req, "*"), taxonomy.Nested)
		answer(w, doc, canonical, err)
	})
	r.PublicRoute(http.MethodGet, "/probe/related/{id}", func(w http.ResponseWriter, req *http.Request) {
		s, _ := site.FromContext(req.Context())
		ids, err := p.tax.Related(req.Context(), s.ID, chi.URLParam(req, "id"), 0)
		answer(w, ids, err)
	})
	return nil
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

// dropTag asks the render cache to drop the test site's pages tagged tag.
func (e env) dropTag(tag string) {
	e.probe.r.Publish(context.Background(), events.Event{Name: events.CacheDrop, SiteID: e.site.ID, Tag: tag})
}

// dbCapture hands the app's database to the test.
type dbCapture struct{ db **bun.DB }

func (dbCapture) Info() module.Info { return module.Info{Name: "dbcapture", Version: "0.1.0"} }
func (d dbCapture) Register(r module.Registrar) error {
	*d.db = r.DB()
	return nil
}

// drops records the cache.drop events of the app.
type drops struct {
	mu   sync.Mutex
	tags []string
}

func (*drops) Info() module.Info { return module.Info{Name: "dropcapture", Version: "0.1.0"} }
func (d *drops) Register(r module.Registrar) error {
	r.Subscribe(events.CacheDrop, 0, func(_ context.Context, e events.Event) {
		d.mu.Lock()
		d.tags = append(d.tags, e.Tag)
		d.mu.Unlock()
	})
	return nil
}

// take returns the tags dropped since the last take.
func (d *drops) take() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := d.tags
	d.tags = nil
	return out
}

type env struct {
	app   *app.App
	c     *content.Module
	mode  *atomic.Value // the topics' address mode (taxonomy.Flat unless a test sets it)
	db    *bun.DB
	site  site.Site
	tax   *taxonomy.Module
	api   caller
	drops *drops
	probe *probe
	dir   string // the data directory
}

type caller func(method, path string, body any) *httptest.ResponseRecorder

// newEnv builds a real app with blocks, content, seo, taxonomy and the test module, migrated, with one site "T"
// (languages en, the default, and uk), and an admin signed in to its API. Content goes through the admin API, so
// the content events reach taxonomy as they do in production.
func newEnv(t *testing.T) env {
	t.Helper()
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	e := openEnv(t, t.TempDir())
	ctx := context.Background()
	s, err := e.app.Sites().Create(ctx, site.CreateInput{Name: "T", Host: "t.localhost", DefaultLocale: "en", Theme: "plain"})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.app.AddLocale(ctx, s.ID, "uk"); err != nil {
		t.Fatal(err)
	}
	if e.site, err = e.app.Sites().ByID(ctx, s.ID); err != nil {
		t.Fatal(err)
	}
	e.api = e.adminAs(t)
	return e
}

// copyOf builds a second copy of Openholm on the database of e (its data directory: the same SQLite file, or the same
// Postgres schema under make test-pg), with modules of its own and e's site.
func copyOf(t *testing.T, e env) env {
	t.Helper()
	c := openEnv(t, e.dir)
	c.site = e.site
	return c
}

// openEnv builds and migrates the app of newEnv on the data directory dir, without a site.
func openEnv(t *testing.T, dir string) env {
	t.Helper()
	ctx := context.Background()
	b := blocks.New()
	c := content.New(b)
	tax := taxonomy.New(c)
	var db *bun.DB
	d := &drops{}
	p := &probe{tax: tax}
	cfg := config.Config{Addr: "127.0.0.1:0", DataDir: dir, AdminHost: "admin.localhost"}
	mode := &atomic.Value{}
	mode.Store(taxonomy.Flat)
	parts := []module.Module{b, c, seo.New(c), tax, testModule{c: c, tax: tax, mode: mode}, dbCapture{&db}, d, p,
		themekit.Dir(filepath.Join("testdata", "themes", "plain"))}
	a, err := app.New(ctx, cfg, parts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	if err := a.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	return env{app: a, c: c, mode: mode, db: db, tax: tax, drops: d, probe: p, dir: dir}
}

// adminAs signs in a new user with the site role admin and returns a caller of the admin API (paths under /api/v1).
func (e env) adminAs(t *testing.T) caller {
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
	ID      string `json:"id"`
	DocID   string `json:"docId"`
	Locale  string `json:"locale"`
	Slug    string `json:"slug"`
	Status  string `json:"status"`
	Version string `json:"version"`
}

func (e env) entries(vocab string) string {
	return fmt.Sprintf("/sites/%d/collections/taxonomy.%s/entries", e.site.ID, vocab)
}

// draft creates a term of vocab in the default language as a draft.
func (e env) draft(t *testing.T, vocab, slug, title string) entry {
	t.Helper()
	return decode[entry](t, e.api("POST", e.entries(vocab), map[string]any{
		"slug": slug, "fields": map[string]any{"title": title},
	}), 201)
}

// term creates and publishes a term of vocab in the default language.
func (e env) term(t *testing.T, vocab, slug, title string) entry {
	t.Helper()
	return e.publish(t, vocab, e.draft(t, vocab, slug, title))
}

func (e env) publish(t *testing.T, vocab string, x entry) entry {
	t.Helper()
	return decode[entry](t, e.api("POST", e.entries(vocab)+"/"+x.ID+"/publish", map[string]any{"version": x.Version}), 200)
}

// translate adds term x in locale with slug and title, published.
func (e env) translate(t *testing.T, vocab string, x entry, locale, slug, title string) entry {
	t.Helper()
	tr := decode[entry](t, e.api("POST", e.entries(vocab)+"/"+x.ID+"/translations", map[string]any{"locale": locale, "mode": "empty"}), 201)
	return e.publish(t, vocab, e.update(t, vocab, tr, slug, title))
}

// update replaces the draft of x with slug and title.
func (e env) update(t *testing.T, vocab string, x entry, slug, title string) entry {
	t.Helper()
	return decode[entry](t, e.api("PUT", e.entries(vocab)+"/"+x.ID, map[string]any{
		"slug": slug, "fields": map[string]any{"title": title}, "version": x.Version,
	}), 200)
}

// trash moves x to the trash, every language of its document when all; it returns the trash id.
func (e env) trash(t *testing.T, vocab string, x entry, all bool) string {
	t.Helper()
	out := decode[struct {
		TrashID string `json:"trashId"`
	}](t, e.api("DELETE", fmt.Sprintf("%s/%s?version=%s&all=%t", e.entries(vocab), x.ID, x.Version, all), nil), 200)
	return out.TrashID
}

type trashResults struct {
	Results []struct {
		TrashID string `json:"trashId"`
		OK      bool   `json:"ok"`
		Code    string `json:"code"`
	} `json:"results"`
}

func (e env) trashOp(t *testing.T, op, vocab, trashID string) {
	t.Helper()
	e.trashItem(t, op, "taxonomy."+vocab, trashID)
}

// trashItem runs op (restore, purge) on the trash row trashID of type typ.
func (e env) trashItem(t *testing.T, op, typ, trashID string) {
	t.Helper()
	out := decode[trashResults](t, e.api("POST", fmt.Sprintf("/sites/%d/trash/%s", e.site.ID, op), map[string]any{
		"items": []map[string]string{{"type": typ, "trashId": trashID}},
	}), 200)
	if len(out.Results) != 1 || !out.Results[0].OK {
		t.Fatalf("%s %s: %+v", op, trashID, out.Results)
	}
}

// row reads the stored tree row of doc: its parent ("" at the top level) and whether the row exists.
func (e env) row(t *testing.T, doc string) (parent string, ok bool) {
	t.Helper()
	var p sql.NullString
	err := e.db.QueryRowContext(context.Background(),
		`SELECT parent_doc FROM taxonomy_tree WHERE site_id = ? AND term_doc = ?`, e.site.ID, doc).Scan(&p)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false
	}
	if err != nil {
		t.Fatal(err)
	}
	return p.String, true
}

func (e env) move(t *testing.T, vocab, doc, parent string, pos int) {
	t.Helper()
	if err := e.tax.Move(context.Background(), e.site.ID, vocab, doc, parent, pos); err != nil {
		t.Fatalf("move %s under %q at %d: %v", doc, parent, pos, err)
	}
}

func (e env) ancestors(t *testing.T, vocab, doc string) []string {
	t.Helper()
	out, err := e.tax.Ancestors(context.Background(), e.site.ID, vocab, doc)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// children lists the docs under parent ("" = top level) in their order.
func (e env) children(t *testing.T, vocab, parent string) []string {
	t.Helper()
	nodes, err := e.tax.Children(context.Background(), e.site.ID, vocab, parent)
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, n := range nodes {
		out = append(out, n.Doc)
	}
	return out
}
