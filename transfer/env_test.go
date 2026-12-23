package transfer_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/uptrace/bun"

	"openholm.com/core/app"
	"openholm.com/core/config"
	"openholm.com/core/events"
	"openholm.com/core/media"
	"openholm.com/core/module"
	"openholm.com/core/site"
	"openholm.com/core/themekit"
	"openholm.com/modules/blocks"
	"openholm.com/modules/content"
	"openholm.com/modules/globals"
	"openholm.com/modules/seo"
	"openholm.com/modules/taxonomy"
	"openholm.com/modules/transfer"
)

// The test types mirror the blog: a post with a summary, a date, tags, a cover and a shared author, an author, and a
// page. The fixture's blog.post, blog.author and pages.page are renamed to them when it is read (fixture).
const (
	postType   = "test.post"
	authorType = "test.author"
	pageType   = "test.page"
	tagsVocab  = "test_tags"
)

// refused is the summary the post type's Check refuses, so a test can make a save fail after the entry exists.
const refused = "refuse me"

var postSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["title"],
  "properties": {
    "title": {"type": "string", "minLength": 1, "maxLength": 200},
    "summary": {"type": "string", "maxLength": 500},
    "date": {"type": "string"},
    "tags": ` + taxonomy.Field(taxonomy.FieldOpts{Vocabulary: tagsVocab, Create: true, Title: "Tags"}) + `,
    "cover": ` + media.Field(media.FieldOpts{Types: []string{media.KindImage}, Title: "Cover"}) + `,
    "author": ` + strings.TrimSuffix(content.RefField(content.RefOpts{Types: []string{authorType}, Max: 1, Title: "Author"}), "}") + `, "x-openholm-shared": true},
    ` + seo.FieldsProperty + `
  }
}`

var authorSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["title"],
  "properties": {"title": {"type": "string", "minLength": 1, "maxLength": 200}}
}`

var pageSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["title"],
  "properties": {"title": {"type": "string", "minLength": 1, "maxLength": 200}}
}`

// testModule declares the test types, the tags vocabulary and the permissions they need.
type testModule struct {
	c   *content.Module
	tax *taxonomy.Module
}

func (testModule) Info() module.Info {
	return module.Info{Name: "test", Version: "0.1.0", Requires: map[string]string{"content": ">=0.2.7", "taxonomy": ">=0.1.0"}}
}

var (
	perms     = module.CollectionPerms{Create: "test.edit", Edit: "test.edit", Publish: "test.edit", Delete: "test.edit"}
	termPerms = module.CollectionPerms{Create: "test.edit", Edit: "test.edit", Publish: "test.terms.publish", Delete: "test.edit"}
)

func (m testModule) Register(r module.Registrar) error {
	for _, id := range []string{"test.edit", "test.terms.publish"} {
		r.Permission(module.Permission{ID: id, Label: id, Group: "Test", Defaults: []string{"editor"}})
	}
	check := func(_ context.Context, _ int64, _ string, fields json.RawMessage) []module.FieldError {
		var f struct {
			Summary string `json:"summary"`
		}
		_ = json.Unmarshal(fields, &f)
		if f.Summary == refused {
			return []module.FieldError{{Pointer: "/fields/summary", Message: "refused by the test"}}
		}
		return nil
	}
	defs := []struct {
		def   content.TypeDef
		order int
	}{
		{content.TypeDef{Name: postType, Fields: []byte(postSchema), Path: func(s string) string { return "/posts/" + s }, Check: check}, 20},
		{content.TypeDef{Name: authorType, Fields: []byte(authorSchema)}, 21},
		{content.TypeDef{Name: pageType, Fields: []byte(pageSchema), Path: func(s string) string { return "/" + s }}, 22},
	}
	for _, d := range defs {
		if err := m.c.DefineType(d.def); err != nil {
			return err
		}
		r.Collection(module.CollectionDef{
			Type: d.def.Name, Label: d.def.Name, Section: module.SectionContent, Order: d.order, TitleField: "title",
			Fields: json.RawMessage(d.def.Fields), Blocks: m.c.BlockSchemas, Impl: m.c.Collection(d.def.Name), Perms: perms,
		})
	}
	if err := m.tax.DefineVocabulary(taxonomy.Vocabulary{Name: tagsVocab, Label: "Tags", Perms: termPerms, Order: 23}); err != nil {
		return err
	}
	return m.tax.Attach(postType, []byte(postSchema))
}

// recorder hands the app's database to the test and records the content.saved events.
type recorder struct {
	db **bun.DB
	r  module.Registrar // publishes the events the admin API would

	mu    sync.Mutex
	saved []string // entry ids
	// redirectChanges counts the settings.changed events of the redirects: each empties the render cache of the site.
	redirectChanges int
	// onSaved, when set, is called with the entry id of every content.saved event, after it is recorded.
	onSaved func(id string)
}

func (*recorder) Info() module.Info { return module.Info{Name: "recorder", Version: "0.1.0"} }
func (rec *recorder) Register(r module.Registrar) error {
	*rec.db, rec.r = r.DB(), r
	r.Subscribe(events.ContentSaved, 0, func(_ context.Context, e events.Event) {
		rec.mu.Lock()
		rec.saved = append(rec.saved, e.Entry)
		hook := rec.onSaved
		rec.mu.Unlock()
		if hook != nil {
			hook(e.Entry)
		}
	})
	r.Subscribe(events.SettingsChanged, 0, func(_ context.Context, e events.Event) {
		if e.Group == "redirects" {
			rec.mu.Lock()
			rec.redirectChanges++
			rec.mu.Unlock()
		}
	})
	return nil
}

func (rec *recorder) redirectWrites() int {
	rec.mu.Lock()
	defer rec.mu.Unlock()
	return rec.redirectChanges
}

func (rec *recorder) savedEntries() []string {
	rec.mu.Lock()
	defer rec.mu.Unlock()
	return append([]string(nil), rec.saved...)
}

type env struct {
	app  *app.App
	c    *content.Module
	seo  *seo.Module
	tr   *transfer.Module
	db   *bun.DB
	site site.Site
	rec  *recorder
	out  *bytes.Buffer // what the transfer commands print
	dir  string        // the app's data folder: the library's originals are stored under it
}

// newEnv builds a real app with blocks, content, seo, taxonomy, transfer and the test module, migrated, with one site
// "T" (languages uk, the default, and en). withTax false gives transfer no taxonomy (it is still in the build, for
// the tags field of the post type).
func newEnv(t *testing.T, withTax bool) env {
	t.Helper()
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	ctx := context.Background()
	b := blocks.New()
	c := content.New(b)
	tax := taxonomy.New(c)
	s := seo.New(c)
	var trTax *taxonomy.Module
	if withTax {
		trTax = tax
	}
	tr := transfer.New(c, s, trTax)
	out := &bytes.Buffer{}
	transfer.SetStdout(tr, out)
	var db *bun.DB
	rec := &recorder{db: &db}
	dir := t.TempDir()
	cfg := config.Config{Addr: "127.0.0.1:0", DataDir: dir, AdminHost: "admin.localhost"}
	parts := []module.Module{b, c, s, tax, globals.New(c), tr, testModule{c: c, tax: tax}, rec,
		themekit.Dir(filepath.Join("testdata", "themes", "plain"))}
	a, err := app.New(ctx, cfg, parts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	if err := a.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	st, err := a.Sites().Create(ctx, site.CreateInput{Name: "T", Host: "t.localhost", DefaultLocale: "uk", Theme: "plain"})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.AddLocale(ctx, st.ID, "en"); err != nil {
		t.Fatal(err)
	}
	if st, err = a.Sites().ByID(ctx, st.ID); err != nil {
		t.Fatal(err)
	}
	return env{app: a, c: c, seo: s, tr: tr, db: db, site: st, rec: rec, out: out, dir: dir}
}

// typeNames renames the fixture's types to the test types.
var typeNames = strings.NewReplacer(`"blog.post"`, `"`+postType+`"`, `"blog.author"`, `"`+authorType+`"`, `"pages.page"`, `"`+pageType+`"`)

// fixtureFS is testdata/wp-small with the test types; edit, when given, changes the lines of entries.jsonl.
func fixtureFS(t *testing.T, edit func(lines []string) []string) fstest.MapFS {
	t.Helper()
	out := fstest.MapFS{}
	root := filepath.Join("testdata", "wp-small")
	err := fs.WalkDir(os.DirFS(root), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(filepath.Join(root, p))
		if err != nil {
			return err
		}
		if p == "entries.jsonl" {
			lines := strings.Split(strings.TrimSpace(typeNames.Replace(string(data))), "\n")
			if edit != nil {
				lines = edit(lines)
			}
			data = []byte(strings.Join(lines, "\n") + "\n")
		}
		out[p] = &fstest.MapFile{Data: data}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// fixture reads the bundle of fixtureFS.
func fixture(t *testing.T, edit func(lines []string) []string) transfer.Bundle {
	t.Helper()
	return readBundle(t, fixtureFS(t, edit))
}

func readBundle(t *testing.T, fsys fs.FS) transfer.Bundle {
	t.Helper()
	b, problems, err := transfer.ReadBundle(fsys)
	if err != nil {
		t.Fatal(err)
	}
	if len(problems) > 0 {
		t.Fatalf("bundle problems: %+v", problems)
	}
	return b
}

// writeDir writes fsys into a new directory and returns its path.
func writeDir(t *testing.T, fsys fstest.MapFS) string {
	t.Helper()
	dir := t.TempDir()
	for name, f := range fsys {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, f.Data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// importBundle runs an import on the test site and fails the test on an error.
func (e env) importBundle(t *testing.T, b transfer.Bundle, o transfer.ImportOptions) transfer.Report {
	t.Helper()
	o.SiteID = e.site.ID
	rep, err := e.tr.Import(context.Background(), b, o)
	if err != nil {
		t.Fatal(err)
	}
	return rep
}

// item is the report line of key.
func item(t *testing.T, rep transfer.Report, key string) transfer.ItemReport {
	t.Helper()
	for _, it := range rep.Items {
		if it.Key == key {
			return it
		}
	}
	t.Fatalf("no report item %q in %+v", key, rep.Items)
	return transfer.ItemReport{}
}

func hasCode(ps []transfer.Problem, code string) bool {
	for _, p := range ps {
		if p.Code == code {
			return true
		}
	}
	return false
}

// count runs a SELECT count(*) query.
func (e env) count(t *testing.T, query string, args ...any) int {
	t.Helper()
	var n int
	if err := e.db.QueryRowContext(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// row is the transfer_items row of key: its doc and entry ids, "" when there is none.
func (e env) row(t *testing.T, key string) (doc, entry string) {
	t.Helper()
	rows, err := e.db.QueryContext(context.Background(),
		`SELECT doc_id, entry_id FROM transfer_items WHERE site_id = ? AND key = ?`, e.site.ID, key)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	if rows.Next() {
		if err := rows.Scan(&doc, &entry); err != nil {
			t.Fatal(err)
		}
	}
	return doc, entry
}

// entry reads the entry key was imported as.
func (e env) entry(t *testing.T, typ, key string) module.Entry {
	t.Helper()
	_, id := e.row(t, key)
	if id == "" {
		t.Fatalf("%s was not imported", key)
	}
	got, err := e.c.Collection(typ).Get(context.Background(), e.site.ID, id)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// fields decodes the fields of x.
func fields(t *testing.T, x module.Entry) map[string]any {
	t.Helper()
	var f map[string]any
	if err := json.Unmarshal(x.Fields, &f); err != nil {
		t.Fatal(err)
	}
	return f
}
