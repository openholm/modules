package sections

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/uptrace/bun"

	"openholm.com/core/app"
	"openholm.com/core/auth"
	"openholm.com/core/catalog"
	"openholm.com/core/config"
	"openholm.com/core/events"
	"openholm.com/core/module"
	"openholm.com/core/site"
	"openholm.com/core/themekit"
	"openholm.com/modules/blocks"
	"openholm.com/modules/content"
	"openholm.com/modules/forms"
	"openholm.com/modules/pages"
	"openholm.com/modules/portfolio"
	"openholm.com/modules/seo"
)

var _ module.Described = (*Module)(nil)

// TestAIDoc checks that the module's ai.md is embedded and follows the catalog format.
func TestAIDoc(t *testing.T) {
	src := New(nil, nil, nil).AIDoc()
	if len(src) == 0 {
		t.Fatal("AIDoc is empty")
	}
	if _, problems := catalog.Parse(src, catalog.KindModule); len(problems) > 0 {
		t.Errorf("ai.md problems:\n%v", problems)
	}
}

type env struct {
	app   *app.App
	pub   func(context.Context, events.Event)
	db    *bun.DB
	c     *content.Module
	forms *forms.Module
	site  site.Site
}

// capture hands the app's event bus and database to the test.
type capture struct {
	pub *func(context.Context, events.Event)
	db  **bun.DB
}

func (capture) Info() module.Info { return module.Info{Name: "capture", Version: "0.1.0"} }
func (c capture) Register(r module.Registrar) error {
	*c.pub, *c.db = r.Publish, r.DB()
	return nil
}

// newEnv builds a real app with the module and what it requires, migrated, with one site (en, uk) on a theme that
// overrides nothing.
func newEnv(t *testing.T) env {
	t.Helper()
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil))) // silence theme warnings
	t.Cleanup(func() { slog.SetDefault(prev) })
	ctx := context.Background()
	b := blocks.New()
	c := content.New(b)
	p, f := portfolio.New(c), forms.New(c)
	var pub func(context.Context, events.Event)
	var db *bun.DB
	cfg := config.Config{Addr: "127.0.0.1:0", DataDir: t.TempDir(), AdminHost: "admin.localhost"}
	a, err := app.New(ctx, cfg, b, c, pages.New(c), seo.New(c), p, f, New(c, p, f), capture{&pub, &db},
		themekit.Dir("testdata/themes/plain"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	if err := a.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	s, err := a.Sites().Create(ctx, site.CreateInput{Name: "P", Host: "p.localhost", DefaultLocale: "en", Theme: "plain"})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.AddLocale(ctx, s.ID, "uk"); err != nil {
		t.Fatal(err)
	}
	pub(ctx, events.Event{Name: events.SiteChanged, SiteID: s.ID})
	return env{app: a, pub: pub, db: db, c: c, forms: f, site: s}
}

// put stores a published entry and announces it, as the admin API does.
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

// page stores a page whose body is one block of typ with data, at /<typ> of locale.
func (e env) page(t *testing.T, locale, typ, data string) {
	t.Helper()
	e.put(t, "pages.page", locale, typ, `{"title":"Page"}`, blocks.Block{Type: typ, Data: json.RawMessage(data)})
}

func (e env) body(t *testing.T, path string) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Host = e.site.Host
	rec := httptest.NewRecorder()
	e.app.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s = %d:\n%s", path, rec.Code, rec.Body)
	}
	return rec.Body.String()
}

func wantIn(t *testing.T, body string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(body, p) {
			t.Errorf("body lacks %q:\n%s", p, body)
		}
	}
}

// full has a value of every field of every type but the portrait and the form (their own tests); minimal has the
// required fields only.
var full = map[string]string{
	"showcase": `{"file":"index.page","eyebrow":"Eyebrow","title":"Title","lead":"Lead","link":{"label":"More","href":"/more"},
		"action":{"label":"Go","href":"/go"},"secondary":{"label":"Else","href":"/else"},"limit":2}`,
	"intro": `{"file":"about.page","title":"Title","lead":"Lead","story":[{"spans":[{"text":"First "},{"text":"bold","marks":["strong"]}]},{"spans":[{"text":"Second"}]}],
		"jumps":[{"label":"To saas","anchor":"saas"}]}`,
	"offers":   `{"file":"services.toml","title":"Title","lead":"Lead","link":{"label":"More","href":"/more"},"layout":"list","items":[{"label":"01","title":"Card","text":"Card text"}]}`,
	"projects": `{"title":"Title","lead":"Lead","link":{"label":"More","href":"/more"},"limit":1}`,
	"experience": `{"file":"experience.log","title":"Title","lead":"Lead","link":{"label":"More","href":"/more"},"stats":[{"value":"10+","label":"years"}],
		"areas":[{"title":"Area","text":"Area text"}]}`,
	"reviews": `{"file":"reviews.md","title":"Title","lead":"Lead","link":{"label":"More","href":"/more"},"items":[{"text":"Great work","author":"Ann"}]}`,
	"career": `{"file":"career.md","title":"Title","lead":"Lead","link":{"label":"More","href":"/more"},"rows":[{"when":"2015","text":"Row","detail":"Detail",
		"cases":[{"task":"The task","work":"The work","result":"The result"}]}]}`,
	"fact-sheet":   `{"file":"facts.md","title":"Title","lead":"Lead","link":{"label":"More","href":"/more"},"items":[{"label":"City","value":"Kyiv"}]}`,
	"text-section": `{"file":"case.md","title":"Title","lead":"Lead","link":{"label":"More","href":"/more"},"body":[{"spans":[{"text":"Body text"}]}],"button":{"label":"Press","href":"/press"}}`,
	"cta":          `{"file":"contact.eml","title":"Title","lead":"Lead","link":{"label":"More","href":"/more"},"button":{"label":"Press","href":"/press"}}`,
}

var minimal = map[string]string{
	"showcase": `{"title":"T"}`, "intro": `{"title":"T"}`, "offers": `{"items":[{"title":"C"}]}`, "projects": `{}`,
	"experience": `{"stats":[{"value":"1","label":"l"}]}`, "reviews": `{"items":[{"text":"q"}]}`,
	"career": `{"rows":[{"when":"2015","text":"r"}]}`, "fact-sheet": `{"items":[{"label":"l","value":"v"}]}`,
	"text-section": `{"body":[{"spans":[{"text":"b"}]}]}`, "cta": `{"title":"T","button":{"label":"B","href":"/b"}}`,
}

func TestSchemas(t *testing.T) {
	e := newEnv(t)
	check := func(typ, data string) []module.FieldError {
		return e.c.Blocks().Check(blocks.Block{Type: typ, Data: json.RawMessage(data)})
	}
	if len(full) != 10 || len(minimal) != 10 {
		t.Fatal("want ten types")
	}
	without := func(data string, key string) string {
		var m map[string]any
		if err := json.Unmarshal([]byte(data), &m); err != nil {
			t.Fatal(err)
		}
		delete(m, key)
		out, _ := json.Marshal(m)
		return string(out)
	}
	with := func(data, add string) string {
		return strings.Replace(strings.Replace(data, "{", "{"+add+",", 1), ",}", "}", 1)
	}
	for typ := range full {
		if !IsSection(typ) {
			t.Errorf("IsSection(%q) = false", typ)
		}
		if !e.c.Blocks().Known(typ) {
			t.Errorf("%s: not defined", typ)
			continue
		}
		for name, data := range map[string]string{"full": full[typ], "minimal": minimal[typ]} {
			if errs := check(typ, data); len(errs) != 0 {
				t.Errorf("%s %s: %v", typ, name, errs)
			}
		}
		if errs := check(typ, with(minimal[typ], `"color":"red"`)); len(errs) == 0 {
			t.Errorf("%s: an extra field is accepted", typ)
		}
		var m map[string]any
		_ = json.Unmarshal([]byte(minimal[typ]), &m)
		for key := range m {
			if errs := check(typ, without(minimal[typ], key)); len(errs) == 0 {
				t.Errorf("%s: accepted without %s", typ, key)
			}
		}
		if typ == "projects" {
			if errs := check(typ, `{"file":"projects.md"}`); len(errs) == 0 {
				t.Error("projects takes a file")
			}
			continue
		}
		for _, file := range []string{"Services.toml", "a", "../x.md", "a.markdown", ".md", "послуги.md"} {
			if errs := check(typ, with(minimal[typ], fmt.Sprintf(`"file":%q`, file))); len(errs) == 0 {
				t.Errorf("%s: file %q accepted", typ, file)
			}
		}
	}
	if IsSection("section") || IsSection("hero") || IsSection("feature") {
		t.Error("IsSection is true for a block of another module")
	}
	if errs := check("intro", `{"title":"T","link":{"label":"L","href":"/l"}}`); len(errs) == 0 {
		t.Error("intro takes a link")
	}
}

// Every type has what the editor shows: a label, a title on each property.
func TestEditorTexts(t *testing.T) {
	e := newEnv(t)
	var walk func(typ, path string, s map[string]any)
	walk = func(typ, path string, s map[string]any) {
		props, _ := s["properties"].(map[string]any)
		for k, v := range props {
			p := v.(map[string]any)
			at := path + "/" + k
			if k != "spans" && p["title"] == nil && p["x-openholm-media"] == nil && !isAction(path) {
				t.Errorf("%s%s: no title", typ, at)
			}
			if p["x-openholm-widget"] == "media" || k == "spans" {
				continue
			}
			walk(typ, at, p)
			if items, ok := p["items"].(map[string]any); ok {
				walk(typ, at, items)
			}
		}
	}
	for _, p := range e.c.Blocks().Provided() {
		if !IsSection(p.Name) {
			continue
		}
		if p.Owner != "sections" || p.Label == "" || p.Label == p.Name {
			t.Errorf("%s: owner %q, label %q", p.Name, p.Owner, p.Label)
		}
		var s map[string]any
		if err := json.Unmarshal(p.Schema, &s); err != nil {
			t.Fatal(err)
		}
		walk(p.Name, "", s)
	}
}

// texts are the strings of a full value a template prints: all but the rich-text marks.
func texts(v any, key string) []string {
	switch v := v.(type) {
	case string:
		if key == "marks" {
			return nil
		}
		return []string{html.EscapeString(v)}
	case []any:
		var out []string
		for _, x := range v {
			out = append(out, texts(x, key)...)
		}
		return out
	case map[string]any:
		var out []string
		for k, x := range v {
			out = append(out, texts(x, k)...)
		}
		return out
	}
	return nil
}

func TestDefaultTemplates(t *testing.T) {
	e := newEnv(t)
	e.put(t, "portfolio.project", "en", "nimbus", `{"title":"Nimbus","status":"released","summary":"A vault"}`)
	for typ, data := range full {
		e.page(t, "en", typ, data)
		body := strings.ReplaceAll(e.body(t, "/"+typ), "&#43;", "+")
		var v any
		_ = json.Unmarshal([]byte(data), &v)
		for _, want := range texts(v, "") {
			if !strings.Contains(body, want) {
				t.Errorf("%s: body lacks %q:\n%s", typ, want, body)
			}
		}
		e.page(t, "uk", typ, minimal[typ])
		min := e.body(t, "/uk/"+typ)
		for _, empty := range []string{"<p></p>", "<h2></h2>", "<ul></ul>", "<a href=\"\"", "></a>", "<no value>"} {
			if strings.Contains(min, empty) {
				t.Errorf("%s minimal: %s in\n%s", typ, empty, min)
			}
		}
	}
}

func TestProjectsEmpty(t *testing.T) {
	e := newEnv(t)
	e.put(t, "pages.page", "en", "showroom", `{"title":"Page"}`, blocks.Block{Type: "projects", Data: json.RawMessage(`{"title":"Our projects","lead":"Lead"}`)})
	if body := e.body(t, "/showroom"); strings.Contains(body, "Lead") {
		t.Errorf("no project: the section is printed:\n%s", body)
	}
}

func TestShowcaseProjects(t *testing.T) {
	e := newEnv(t)
	for _, n := range []string{"alpha", "beta", "gamma"} {
		e.put(t, "portfolio.project", "en", n, `{"title":"`+strings.ToUpper(n)+`","status":"released"}`)
	}
	e.put(t, "portfolio.project", "uk", "nimbus", `{"title":"Німбус","status":"released"}`)
	e.page(t, "en", "showcase", `{"title":"T","limit":2}`)
	e.page(t, "uk", "showcase", `{"title":"T"}`)
	body := e.body(t, "/showcase")
	wantIn(t, body, "ALPHA", "BETA", `href="/projects/alpha"`)
	if strings.Contains(body, "GAMMA") {
		t.Error("limit 2 shows a third project")
	}
	uk := e.body(t, "/uk/showcase")
	wantIn(t, uk, "Німбус", `href="/uk/projects/nimbus"`)
	if strings.Contains(uk, "ALPHA") {
		t.Error("uk shows an en project")
	}
	// The sections module needs the portfolio, so it goes off first; its blocks stay.
	for _, mod := range []string{"sections", "portfolio"} {
		if err := e.app.SetModule(context.Background(), e.site.ID, mod, false, 0); err != nil {
			t.Fatal(err)
		}
	}
	if body := e.body(t, "/showcase"); strings.Contains(body, "ALPHA") || strings.Contains(body, "<ul") {
		t.Errorf("portfolio off: the projects are still there:\n%s", body)
	}
}

// Without a limit a block shows three projects, the schema's default.
func TestDefaultLimit(t *testing.T) {
	e := newEnv(t)
	for _, n := range []string{"alpha", "beta", "delta", "gamma"} {
		e.put(t, "portfolio.project", "en", n, `{"title":"`+strings.ToUpper(n)+`","status":"released"}`)
	}
	e.page(t, "en", "showcase", `{"title":"T"}`)
	body := e.body(t, "/showcase")
	wantIn(t, body, "DELTA")
	if strings.Contains(body, "GAMMA") {
		t.Error("a fourth project without a limit")
	}
}

func TestIntroForm(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	u, err := auth.NewStore(e.db).CreateUser(ctx, "ed@example.test", "Ed", "correct horse battery staple", false)
	if err != nil {
		t.Fatal(err)
	}
	f, err := forms.NewStore(e.db).Create(ctx, forms.Form{
		SiteID: e.site.ID, Name: "Contact",
		Fields: []forms.Field{{Key: "message", Type: forms.TypeTextarea, Required: true, Texts: map[string]forms.FieldText{"en": {Label: "Message"}}}},
		Texts:  map[string]forms.FormText{"en": {Button: "Send it", Success: "Thanks, got it."}},
	}, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	e.page(t, "en", "intro", fmt.Sprintf(`{"title":"T","form":%d}`, f.ID))
	wantIn(t, e.body(t, "/intro"), fmt.Sprintf(`id="form-%d"`, f.ID), "Send it", `name="_page" value="/intro"`)
	sent := e.body(t, fmt.Sprintf("/intro?sent=%d", f.ID))
	wantIn(t, sent, "Thanks, got it.")
	if strings.Contains(sent, "Send it") {
		t.Error("the form is still there after a send")
	}
	// A form that is gone prints nothing.
	e.page(t, "uk", "intro", `{"title":"T","form":999}`)
	if body := e.body(t, "/uk/intro"); strings.Contains(body, "<form") || strings.Contains(body, "deleted") {
		t.Errorf("a deleted form is printed:\n%s", body)
	}
}

// The text helpers read the sections: a summary of a page holds its cards' texts.
func TestSummary(t *testing.T) {
	e := newEnv(t)
	b := e.c.Blocks()
	vs, err := b.Views([]blocks.Block{{Type: "offers", Data: json.RawMessage(`{"title":"Services","items":[{"label":"01","title":"Backend","text":"APIs that stay up"}]}`)}}, blocks.ViewOptions{})
	if err != nil {
		t.Fatal(err)
	}
	wantIn(t, b.Summary(vs, 200), "Services", "Backend", "APIs that stay up")
}

// isAction reports whether path is an action's (blocks.ActionSchema): its label and href name themselves in the admin.
func isAction(path string) bool {
	for _, k := range []string{"/link", "/action", "/secondary", "/button"} {
		if strings.HasSuffix(path, k) {
			return true
		}
	}
	return false
}
