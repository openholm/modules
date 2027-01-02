package blocks

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"reflect"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"openholm.com/core/module"
	"openholm.com/core/theme"
)

func blk(typ, anchor, data string) Block {
	return Block{Type: typ, Anchor: anchor, Data: json.RawMessage(data)}
}

const spans = `[{"text":"hi"}]`

func TestValidateAcceptsM1Blocks(t *testing.T) {
	m := New()
	err := m.Validate("default", []Block{
		blk("paragraph", "", `{"spans":`+spans+`}`),
		blk("heading", "intro", `{"level":2,"spans":`+spans+`}`),
		blk("hero", "top", `{"title":"T","action":{"label":"Go","href":"/about"}}`),
	})
	if err != nil {
		t.Fatalf("Validate = %v, want nil", err)
	}
}

func TestValidateReportsAll(t *testing.T) {
	m := New()
	err := m.Validate("default", []Block{
		blk("x", "", `{}`),
		blk("heading", "", `{"level":7,"spans":`+spans+`}`),
		blk("hero", "", `{"lead":"no title"}`),
	})
	if err == nil {
		t.Fatal("want error")
	}
	for _, want := range []string{"block 0 (x)", "block 1 (heading)", "block 2 (hero)"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q missing %q", err, want)
		}
	}
}

func TestValidateBadAnchor(t *testing.T) {
	m := New()
	err := m.Validate("default", []Block{blk("paragraph", "Bad Anchor", `{"spans":`+spans+`}`)})
	if err == nil || !strings.Contains(err.Error(), "block 0 (paragraph)") {
		t.Fatalf("Validate = %v, want anchor error", err)
	}
}

func TestValidateHeroActionHref(t *testing.T) {
	m := New()
	hero := func(href string) []Block {
		data, _ := json.Marshal(map[string]any{"title": "T", "action": map[string]string{"label": "x", "href": href}})
		return []Block{blk("hero", "", string(data))}
	}
	for _, href := range []string{"javascript:alert(1)", "//evil.com", `/\evil.com`, "http://x.dev", ""} {
		if err := m.Validate("default", hero(href)); err == nil {
			t.Errorf("href %q: want error", href)
		}
	}
	for _, href := range []string{"/about", "/", "https://x.dev"} {
		if err := m.Validate("default", hero(href)); err != nil {
			t.Errorf("href %q: %v", href, err)
		}
	}
}

func TestDefineDuplicate(t *testing.T) {
	m := New()
	if err := m.Define(Def{Type: "hero", Schema: []byte(`{}`)}); err == nil {
		t.Fatal("want duplicate error")
	}
	if err := m.Define(Def{Type: "Bad", Schema: []byte(`{}`)}); err == nil {
		t.Fatal("want bad type name error")
	}
}

func TestViews(t *testing.T) {
	vs, err := Views([]Block{blk("heading", "a", `{"level":3,"spans":`+spans+`}`)}, ViewOptions{})
	if err != nil || len(vs) != 1 {
		t.Fatalf("Views = %v, %v", vs, err)
	}
	if vs[0].Type != "heading" || vs[0].Anchor != "a" || vs[0].Data["level"] != float64(3) {
		t.Fatalf("bad view %+v", vs[0])
	}
}

// capture is a module.Registrar recording template funcs and the template FS.
type capture struct {
	module.Registrar
	funcs    template.FuncMap
	bound    []func(theme.Handle) template.FuncMap
	fsys     fs.FS
	presets  map[string]string
	ready    []func() error
	sets     []module.ThemeBlockSet     // what ThemeBlocks answers
	supports map[string]*theme.Supports // what ThemeSupports answers
}

func (c *capture) Ready(f func() error)                      { c.ready = append(c.ready, f) }
func (c *capture) ThemeBlocks() []module.ThemeBlockSet       { return c.sets }
func (c *capture) ThemeSupports() map[string]*theme.Supports { return c.supports }

func (c *capture) Preset(name, spec string) {
	if c.presets == nil {
		c.presets = map[string]string{}
	}
	c.presets[name] = spec
}

func (c *capture) TemplateFuncs(fm template.FuncMap)                { c.funcs = fm }
func (c *capture) ThemeFuncs(f func(theme.Handle) template.FuncMap) { c.bound = append(c.bound, f) }
func (c *capture) Templates(f fs.FS)                                { c.fsys = f }
func (c *capture) PublicStrings(fs.FS)                              {}

func TestDefaultTemplatesRender(t *testing.T) {
	r := &capture{}
	if err := New().Register(r); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.funcs["inline"]; ok {
		t.Fatal("inline must be theme-bound, not a plain func")
	}
	if len(r.bound) != 1 {
		t.Fatalf("theme funcs registered = %d, want 1", len(r.bound))
	}
	names := r.bound[0](nil)
	for _, n := range []string{"renderBlock", "renderBlocks", "inline"} {
		if _, ok := names[n]; !ok {
			t.Fatalf("%s not registered", n)
		}
	}
	th := loadTheme(t, nil)
	render := func(name string, v View) string {
		var b bytes.Buffer
		if err := th.Execute(&b, name, v); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return b.String()
	}
	vs, err := Views([]Block{
		blk("heading", "", `{"level":2,"spans":[{"text":"Hi"}]}`),
		blk("heading", "sec", `{"level":4,"spans":[{"text":"Deep"}]}`),
		blk("paragraph", "", `{"spans":[{"text":"a <b>"}]}`),
		blk("hero", "", `{"eyebrow":"E","title":"T","lead":"L","action":{"label":"Go","href":"/x"}}`),
	}, ViewOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if out := render("block/heading", vs[0]); out != "<h2>Hi</h2>" {
		t.Errorf("heading = %q", out)
	}
	if out := render("block/heading", vs[1]); out != `<h4 id="sec">Deep</h4>` {
		t.Errorf("heading anchor = %q", out)
	}
	if out := render("block/paragraph", vs[2]); out != "<p>a &lt;b&gt;</p>" {
		t.Errorf("paragraph = %q", out)
	}
	hero := render("block/hero", vs[3])
	for _, want := range []string{`<section class="hero">`, "E", "<h1", "T", "L", `<a href="/x">Go</a>`} {
		if !strings.Contains(hero, want) {
			t.Errorf("hero %q missing %q", hero, want)
		}
	}
}

func TestSpansHrefPattern(t *testing.T) {
	m := New()
	href := func(h string) error {
		data, err := json.Marshal(map[string]any{"spans": []map[string]any{{"text": "t", "href": h}}})
		if err != nil {
			t.Fatal(err)
		}
		return m.Validate("default", []Block{blk("paragraph", "", string(data))})
	}
	for _, ok := range []string{"/about", "/", "https://x", "mailto:a@b"} {
		if err := href(ok); err != nil {
			t.Errorf("href %q refused: %v", ok, err)
		}
	}
	for _, bad := range []string{"//evil", "/\\evil", "/\tx", "/\nx", "javascript:x", "http://x", ""} {
		if err := href(bad); err == nil {
			t.Errorf("href %q accepted", bad)
		}
	}
}

func TestSchemasHaveLabels(t *testing.T) {
	got := New().Schemas()
	for typ, label := range map[string]string{"paragraph": "Paragraph", "heading": "Heading", "hero": "Hero"} {
		if got[typ].Label != label || len(got[typ].Schema) == 0 {
			t.Errorf("Schemas()[%q] = %+v, want label %q and a schema", typ, got[typ], label)
		}
	}
}

func TestCheckPointers(t *testing.T) {
	m := New()
	errs := m.Check(blk("hero", "Bad Anchor", `{}`))
	got := map[string]bool{}
	for _, e := range errs {
		got[e.Pointer] = true
	}
	if !got["/anchor"] || !got["/data"] || len(got) != 2 {
		t.Errorf("Check pointers = %v", errs)
	}
	if errs := m.Check(blk("gone", "", `{}`)); errs != nil {
		t.Errorf("unknown type: %v, want none", errs)
	}
}

// A violation behind a $ref (the spans of a heading) names what failed, not the library's "validation failed".
func TestCheckNamesViolationBehindRef(t *testing.T) {
	m := New()
	errs := m.Check(blk("heading", "", `{"level": 9, "spans": []}`))
	want := map[string]string{"/data/level": "Level: at most 4", "/data/spans": "Text: add at least one"}
	got := map[string]string{}
	for _, e := range errs {
		if e.Message == "validation failed" {
			t.Errorf("vague message at %s", e.Pointer)
		}
		got[e.Pointer] = e.Message
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Check = %v, want %v", got, want)
	}
}

// The messages a person reads (a publish sheet, a failure e-mail, an agent): the field's title, then what to do.
func TestPointerErrorsWords(t *testing.T) {
	c := jsonschema.NewCompiler()
	doc, err := jsonschema.UnmarshalJSON(strings.NewReader(`{
	  "type": "object",
	  "required": ["title", "summary"],
	  "properties": {
	    "title": {"type": "string", "title": "Title", "minLength": 1, "maxLength": 5},
	    "summary": {"type": "string", "title": "Summary"},
	    "tags": {"type": "array", "title": "Tags", "minItems": 1, "maxItems": 2, "items": {"type": "string"}},
	    "rating": {"type": "integer", "title": "Rating", "minimum": 1, "maximum": 5},
	    "slug": {"type": "string", "pattern": "^[a-z]+$"},
	    "kind": {"type": "string", "title": "Kind", "enum": ["a", "b"]},
	    "faq": {"type": "array", "title": "FAQ", "items": {"$ref": "#/$defs/qa"}}
	  },
	  "$defs": {"qa": {"type": "object", "required": ["q"], "properties": {"q": {"type": "string", "title": "Question", "minLength": 3}}}}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := c.AddResource("t.json", doc); err != nil {
		t.Fatal(err)
	}
	s, err := c.Compile("t.json")
	if err != nil {
		t.Fatal(err)
	}
	check := func(value string, want map[string]string) {
		t.Helper()
		v, err := jsonschema.UnmarshalJSON(strings.NewReader(value))
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]string{}
		for _, e := range PointerErrors(s.Validate(v), s, "/fields") {
			got[e.Pointer] = e.Message
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s:\n got %v\nwant %v", value, got, want)
		}
	}
	check(`{"title": "", "tags": [], "rating": 0}`, map[string]string{
		"/fields":        "Summary: required",
		"/fields/title":  "Title: required",
		"/fields/tags":   "Tags: add at least one",
		"/fields/rating": "Rating: at least 1",
	})
	check(`{"title": "Too long", "summary": "s", "tags": ["a", "b", "c"], "rating": 9, "slug": "A b", "kind": "c"}`, map[string]string{
		"/fields/title":  "Title: at most 5 characters",
		"/fields/tags":   "Tags: at most 2",
		"/fields/rating": "Rating: at most 5",
		"/fields/slug":   "Slug: wrong format",
		"/fields/kind":   "Kind: not one of the allowed values",
	})
	// Inside an array item behind a $ref: the item's own field title.
	check(`{"title": "T", "summary": "s", "faq": [{"q": "ok?"}, {"q": "x"}, {}]}`, map[string]string{
		"/fields/faq/1/q": "Question: at least 3 characters",
		"/fields/faq/2":   "Question: required",
	})
	// No schema at hand: the property's key names it.
	got := PointerErrors(s.Validate(map[string]any{"title": "T"}), nil, "")
	if len(got) != 1 || got[0].Message != "Summary: required" {
		t.Errorf("without a schema = %v", got)
	}
}

// Names without a title read as the admin's form labels them; a gallery's pictures are Images.
func TestLabelsLikeTheAdmin(t *testing.T) {
	for in, want := range map[string]string{"href": "Link", "createdAt": "Created at", "og_image": "Og image", "items": "Items", "spans": "Text", "0": ""} {
		if got := labelOf(nil, in); got != want {
			t.Errorf("labelOf(%q) = %q, want %q", in, got, want)
		}
	}
	errs := New().Check(blk("gallery", "", `{"items": []}`))
	if len(errs) != 1 || errs[0].Message != "Images: add at least one" {
		t.Errorf("empty gallery = %v", errs)
	}
}

func TestNewID(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 200; i++ {
		id := NewID()
		if len(id) != 10 || !idRe.MatchString(id) || id != strings.ToLower(id) {
			t.Fatalf("NewID = %q, want 10 lowercase hex chars", id)
		}
		if seen[id] {
			t.Fatalf("NewID repeated %q", id)
		}
		seen[id] = true
	}
}

func TestCheckBlockID(t *testing.T) {
	m := New()
	good := Block{ID: "a1b2c3d4e5", Type: "paragraph", Data: json.RawMessage(`{"spans":` + spans + `}`)}
	if errs := m.Check(good); errs != nil {
		t.Errorf("good id refused: %v", errs)
	}
	for _, id := range []string{"abc", "ABCDEF1234", "a1b2c3d4e5-x", strings.Repeat("a", 33), "a b c d e f"} {
		b := good
		b.ID = id
		errs := m.Check(b)
		if len(errs) != 1 || errs[0].Pointer != "/id" {
			t.Errorf("Check(id %q) = %v, want one /id error", id, errs)
		}
		if err := m.Validate("default", []Block{b}); err == nil {
			t.Errorf("Validate(id %q) succeeded, want error", id)
		}
	}
	// A block of an unknown type still has its id checked.
	if errs := m.Check(Block{ID: "x", Type: "gone", Data: json.RawMessage(`{}`)}); len(errs) != 1 || errs[0].Pointer != "/id" {
		t.Errorf("unknown type bad id = %v", errs)
	}
}

func TestViewsCopiesID(t *testing.T) {
	vs, err := Views([]Block{
		{ID: "a1b2c3d4e5", Type: "heading", Data: json.RawMessage(`{"level":2,"spans":` + spans + `}`)},
		{Type: "paragraph", Data: json.RawMessage(`{"spans":` + spans + `}`)},
	}, ViewOptions{Preview: true})
	if err != nil || len(vs) != 2 {
		t.Fatalf("Views = %v, %v", vs, err)
	}
	if vs[0].ID != "a1b2c3d4e5" || vs[1].ID != "" {
		t.Errorf("view ids = %q, %q", vs[0].ID, vs[1].ID)
	}
	th := loadTheme(t, map[string]string{"templates/one.html": `{{ define "one" }}{{ renderBlock . }}{{ end }}`})
	if got := run(t, th, "one", vs[0]); !strings.HasPrefix(got, `<div data-openholm-block="a1b2c3d4e5" style="display:contents">`) {
		t.Errorf("preview wrapper = %q", got)
	}
}

func TestNewBlockSchemas(t *testing.T) {
	m := New()
	long := func(n int) string { return strings.Repeat("a", n) }
	for _, tc := range []struct {
		name  string
		block Block
		ok    bool
	}{
		{"quote", blk("quote", "", `{"spans":`+spans+`}`), true},
		{"quote attribution", blk("quote", "", `{"spans":`+spans+`,"attribution":"Ada"}`), true},
		{"quote attribution 200", blk("quote", "", `{"spans":`+spans+`,"attribution":"`+long(200)+`"}`), true},
		{"quote attribution 201", blk("quote", "", `{"spans":`+spans+`,"attribution":"`+long(201)+`"}`), false},
		{"quote no spans", blk("quote", "", `{"attribution":"Ada"}`), false},
		{"quote extra", blk("quote", "", `{"spans":`+spans+`,"cite":"x"}`), false},
		{"code", blk("code", "", `{"text":"x := 1"}`), true},
		{"code language", blk("code", "", `{"text":"x := 1","language":"go"}`), true},
		{"code 20000", blk("code", "", `{"text":"`+long(20000)+`"}`), true},
		{"code 20001", blk("code", "", `{"text":"`+long(20001)+`"}`), false},
		{"code language 41", blk("code", "", `{"text":"x","language":"`+long(41)+`"}`), false},
		{"code no text", blk("code", "", `{"language":"go"}`), false},
		{"code extra", blk("code", "", `{"text":"x","lines":true}`), false},
		{"divider", blk("divider", "", `{}`), true},
		{"divider extra", blk("divider", "", `{"x":1}`), false},
	} {
		if err := m.Validate("default", []Block{tc.block}); (err == nil) != tc.ok {
			t.Errorf("%s: Validate = %v, want ok=%v", tc.name, err, tc.ok)
		}
	}
	for typ, label := range map[string]string{"quote": "Quote", "code": "Code", "divider": "Divider"} {
		if got := m.Schemas()[typ]; got.Label != label || len(got.Schema) == 0 {
			t.Errorf("Schemas()[%q] = %+v, want label %q", typ, got, label)
		}
	}
}

func TestNewSectionBlockSchemas(t *testing.T) {
	m := New()
	long := func(n int) string { return strings.Repeat("a", n) }
	items := func(n int, item string) string {
		return `{"items":[` + strings.TrimSuffix(strings.Repeat(item+",", n), ",") + `]}`
	}
	for _, tc := range []struct {
		name  string
		block Block
		ok    bool
	}{
		{"section", blk("section", "", `{"eyebrow":"E","title":"T","lead":"L","link":{"label":"All","href":"/all"}}`), true},
		{"section empty", blk("section", "", `{}`), true},
		{"section title 200", blk("section", "", `{"title":"`+long(200)+`"}`), true},
		{"section title 201", blk("section", "", `{"title":"`+long(201)+`"}`), false},
		{"section lead 301", blk("section", "", `{"lead":"`+long(301)+`"}`), false},
		{"section eyebrow 61", blk("section", "", `{"eyebrow":"`+long(61)+`"}`), false},
		{"section link https", blk("section", "", `{"link":{"label":"x","href":"https://a.example/"}}`), true},
		{"section link no label", blk("section", "", `{"link":{"href":"/x"}}`), false},
		{"section link //evil", blk("section", "", `{"link":{"label":"x","href":"//evil"}}`), false},
		{"section link javascript", blk("section", "", `{"link":{"label":"x","href":"javascript:x"}}`), false},
		{"section extra", blk("section", "", `{"level":2}`), false},

		{"cards", blk("cards", "", items(2, `{"eyebrow":"E","title":"T","text":"x"}`)), true},
		{"cards title only", blk("cards", "", items(1, `{"title":"T"}`)), true},
		{"cards 12", blk("cards", "", items(12, `{"title":"T"}`)), true},
		{"cards 13", blk("cards", "", items(13, `{"title":"T"}`)), false},
		{"cards none", blk("cards", "", `{"items":[]}`), false},
		{"cards no items", blk("cards", "", `{}`), false},
		{"cards no title", blk("cards", "", items(1, `{"text":"x"}`)), false},
		{"cards title 121", blk("cards", "", items(1, `{"title":"`+long(121)+`"}`)), false},
		{"cards text 401", blk("cards", "", items(1, `{"title":"T","text":"`+long(401)+`"}`)), false},
		{"cards item extra", blk("cards", "", items(1, `{"title":"T","href":"/x"}`)), false},

		{"stats", blk("stats", "", items(6, `{"value":"10+","label":"years"}`)), true},
		{"stats 7", blk("stats", "", items(7, `{"value":"10+","label":"years"}`)), false},
		{"stats no label", blk("stats", "", items(1, `{"value":"10+"}`)), false},
		{"stats no value", blk("stats", "", items(1, `{"label":"years"}`)), false},
		{"stats value 41", blk("stats", "", items(1, `{"value":"`+long(41)+`","label":"l"}`)), false},
		{"stats label 161", blk("stats", "", items(1, `{"value":"1","label":"`+long(161)+`"}`)), false},

		{"timeline", blk("timeline", "", `{"caption":"C","items":[{"when":"2020","text":"x","detail":"d"}]}`), true},
		{"timeline no caption", blk("timeline", "", items(1, `{"when":"2020","text":"x"}`)), true},
		{"timeline 30", blk("timeline", "", items(30, `{"when":"2020","text":"x"}`)), true},
		{"timeline 31", blk("timeline", "", items(31, `{"when":"2020","text":"x"}`)), false},
		{"timeline no when", blk("timeline", "", items(1, `{"text":"x"}`)), false},
		{"timeline no text", blk("timeline", "", items(1, `{"when":"2020"}`)), false},
		{"timeline caption 121", blk("timeline", "", `{"caption":"`+long(121)+`","items":[{"when":"w","text":"x"}]}`), false},
		{"timeline detail 201", blk("timeline", "", items(1, `{"when":"w","text":"x","detail":"`+long(201)+`"}`)), false},

		{"facts", blk("facts", "", items(20, `{"label":"Stack","value":"Go"}`)), true},
		{"facts 21", blk("facts", "", items(21, `{"label":"Stack","value":"Go"}`)), false},
		{"facts no value", blk("facts", "", items(1, `{"label":"Stack"}`)), false},
		{"facts no label", blk("facts", "", items(1, `{"value":"Go"}`)), false},
		{"facts value 301", blk("facts", "", items(1, `{"label":"l","value":"`+long(301)+`"}`)), false},

		{"button", blk("button", "", `{"label":"Go","href":"/go"}`), true},
		{"button secondary", blk("button", "", `{"label":"Go","href":"https://a.example/","style":"secondary"}`), true},
		{"button style bad", blk("button", "", `{"label":"Go","href":"/go","style":"big"}`), false},
		{"button no href", blk("button", "", `{"label":"Go"}`), false},
		{"button no label", blk("button", "", `{"href":"/go"}`), false},
		{"button label 61", blk("button", "", `{"label":"`+long(61)+`","href":"/go"}`), false},
		{"button //evil", blk("button", "", `{"label":"Go","href":"//evil"}`), false},
		{"button javascript", blk("button", "", `{"label":"Go","href":"javascript:alert(1)"}`), false},
		{"button extra", blk("button", "", `{"label":"Go","href":"/go","target":"_blank"}`), false},
	} {
		if err := m.Validate("default", []Block{tc.block}); (err == nil) != tc.ok {
			t.Errorf("%s: Validate = %v, want ok=%v", tc.name, err, tc.ok)
		}
	}
}

func TestBlockLabels(t *testing.T) {
	got := New().Schemas()
	for typ, label := range map[string]string{"section": "Section", "cards": "Cards", "stats": "Stats", "timeline": "Timeline", "facts": "Facts", "button": "Button"} {
		if got[typ].Label != label || len(got[typ].Schema) == 0 {
			t.Errorf("Schemas()[%q] = %q, want label %q and a schema", typ, got[typ].Label, label)
		}
	}
}

func TestValidateHeroSecondary(t *testing.T) {
	m := New()
	for name, tc := range map[string]struct {
		data string
		ok   bool
	}{
		"both":           {`{"title":"T","action":{"label":"A","href":"/a"},"secondary":{"label":"B","href":"https://b.example/"}}`, true},
		"secondary only": {`{"title":"T","secondary":{"label":"B","href":"/b"}}`, true},
		"no label":       {`{"title":"T","secondary":{"href":"/b"}}`, false},
		"no href":        {`{"title":"T","secondary":{"label":"B"}}`, false},
		"//evil":         {`{"title":"T","secondary":{"label":"B","href":"//evil"}}`, false},
		"javascript":     {`{"title":"T","secondary":{"label":"B","href":"javascript:x"}}`, false},
		"label 61":       {`{"title":"T","secondary":{"label":"` + strings.Repeat("a", 61) + `","href":"/b"}}`, false},
		"extra":          {`{"title":"T","secondary":{"label":"B","href":"/b","x":1}}`, false},
		"string":         {`{"title":"T","secondary":"/b"}`, false},
	} {
		if err := m.Validate("default", []Block{blk("hero", "", tc.data)}); (err == nil) != tc.ok {
			t.Errorf("%s: Validate = %v, want ok=%v", name, err, tc.ok)
		}
	}
}

func TestDefaultHeroSecondary(t *testing.T) {
	th := loadTheme(t, nil)
	vs, err := Views([]Block{
		blk("hero", "", `{"title":"T","action":{"label":"A","href":"/a"},"secondary":{"label":"B","href":"/b"}}`),
		blk("hero", "", `{"title":"T","secondary":{"label":"B","href":"/b"}}`),
		blk("hero", "", `{"title":"T","action":{"label":"A","href":"/a"}}`),
	}, ViewOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{
		"<section class=\"hero\">\n<h1 class=\"hero-title\">T</h1>\n<p class=\"hero-action\"><a href=\"/a\">A</a></p>\n<p class=\"hero-secondary\"><a href=\"/b\">B</a></p>\n</section>",
		"<section class=\"hero\">\n<h1 class=\"hero-title\">T</h1>\n<p class=\"hero-secondary\"><a href=\"/b\">B</a></p>\n</section>",
		"<section class=\"hero\">\n<h1 class=\"hero-title\">T</h1>\n<p class=\"hero-action\"><a href=\"/a\">A</a></p>\n</section>",
	} {
		if got := run(t, th, "block/hero", vs[i]); got != want {
			t.Errorf("hero %d = %q, want %q", i, got, want)
		}
	}
}

func TestDefaultTemplates(t *testing.T) {
	th := loadTheme(t, nil)
	vs, err := Views([]Block{
		blk("quote", "", `{"spans":[{"text":"a <b>"}],"attribution":"Ada & Bob"}`),
		blk("quote", "", `{"spans":[{"text":"plain","marks":["em"]}]}`),
		blk("code", "", `{"text":"if a < b {\n}","language":"go"}`),
		blk("code", "", `{"text":"x"}`),
		blk("divider", "", `{}`),
		blk("section", "s1", `{"eyebrow":"E","title":"A & B","lead":"Lead","link":{"label":"All","href":"/all"}}`),
		blk("section", "", `{"title":"Only"}`),
		blk("cards", "c1", `{"items":[{"eyebrow":"Go","title":"One","text":"<x>"},{"title":"Two"}]}`),
		blk("stats", "", `{"items":[{"value":"10+","label":"years"},{"value":"3","label":"teams"}]}`),
		blk("timeline", "", `{"caption":"Path","items":[{"when":"2020","text":"Joined","detail":"Remote"},{"when":"2022","text":"Left"}]}`),
		blk("timeline", "t1", `{"items":[{"when":"now","text":"Here"}]}`),
		blk("facts", "", `{"items":[{"label":"Stack","value":"Go, SQL"},{"label":"City","value":"Kyiv"}]}`),
		blk("button", "b1", `{"label":"Write","href":"/contact"}`),
		blk("button", "", `{"label":"More","href":"https://a.example/","style":"secondary"}`),
	}, ViewOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{
		"<blockquote><p>a &lt;b&gt;</p><footer>Ada &amp; Bob</footer></blockquote>",
		"<blockquote><p><em>plain</em></p></blockquote>",
		"<pre><code data-lang=\"go\">if a &lt; b {\n}</code></pre>",
		"<pre><code>x</code></pre>",
		"<hr>",
		`<header class="block-section" id="s1"><p class="eyebrow">E</p><h2>A &amp; B</h2><p>Lead</p><a href="/all">All</a></header>`,
		`<header class="block-section"><h2>Only</h2></header>`,
		`<ul class="block-cards" id="c1"><li><p class="eyebrow">Go</p><h3>One</h3><p>&lt;x&gt;</p></li><li><h3>Two</h3></li></ul>`,
		`<dl class="block-stats"><div><dt>10&#43;</dt><dd>years</dd></div><div><dt>3</dt><dd>teams</dd></div></dl>`,
		`<div class="block-timeline"><p class="caption">Path</p><ol><li><span class="when">2020</span><p>Joined</p><p class="detail">Remote</p></li><li><span class="when">2022</span><p>Left</p></li></ol></div>`,
		`<div class="block-timeline" id="t1"><ol><li><span class="when">now</span><p>Here</p></li></ol></div>`,
		`<dl class="block-facts"><div><dt>Stack</dt><dd>Go, SQL</dd></div><div><dt>City</dt><dd>Kyiv</dd></div></dl>`,
		`<p class="block-button" id="b1"><a class="button button-primary" href="/contact">Write</a></p>`,
		`<p class="block-button"><a class="button button-secondary" href="https://a.example/">More</a></p>`,
	} {
		if got := run(t, th, "block/"+vs[i].Type, vs[i]); got != want {
			t.Errorf("%s %d = %q, want %q", vs[i].Type, i, got, want)
		}
	}
}

func TestDocrefAndHrefExclusive(t *testing.T) {
	m := New()
	span := func(extra string) []Block {
		return []Block{blk("paragraph", "", `{"spans":[{"text":"t"`+extra+`}]}`)}
	}
	for extra, ok := range map[string]bool{
		`,"docref":{"type":"pages.page","doc":"d1"}`: true,
		`,"href":"/x"`: true,
		`,"href":"/x","docref":{"type":"pages.page","doc":"d1"}`: false,
		`,"docref":{"type":"pages.page"}`:                        false,
		`,"docref":{"doc":"d1"}`:                                 false,
		`,"docref":{"type":"pages.page","doc":"d1","extra":"x"}`: false,
		`,"docref":{"type":"pages.page","doc":""}`:               false,
		`,"docref":"d1"`: false,
	} {
		if err := m.Validate("default", span(extra)); (err == nil) != ok {
			t.Errorf("span%s: Validate = %v, want ok=%v", extra, err, ok)
		}
	}
	// The other block types sharing the spans schema accept docref too.
	if err := m.Validate("default", []Block{blk("quote", "", `{"spans":[{"text":"t","docref":{"type":"pages.page","doc":"d"}}]}`)}); err != nil {
		t.Errorf("quote docref: %v", err)
	}
}

type prepareKey struct{}

// A module block's prepare step turns the stored data into what its template sees, with the request's context.
func TestModuleBlockPrepare(t *testing.T) {
	m := New()
	err := m.Define(Def{Type: "greeting", Schema: []byte(`{"type":"object","properties":{"name":{"type":"string"}}}`),
		Prepare: func(ctx context.Context, data map[string]any) (map[string]any, error) {
			if data["name"] == "boom" {
				return nil, errors.New("boom")
			}
			return map[string]any{"text": fmt.Sprintf("Hello, %v (%v)", data["name"], ctx.Value(prepareKey{}))}, nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.WithValue(context.Background(), prepareKey{}, "req")
	vs, err := m.Views([]Block{blk("greeting", "", `{"name":"Ann"}`)}, ViewOptions{Ctx: ctx})
	if err != nil || len(vs) != 1 {
		t.Fatalf("Views = %+v, %v", vs, err)
	}
	th := loadTheme(t, map[string]string{"templates/greeting.html": `{{define "block/greeting"}}<p>{{.Data.text}}</p>{{end}}`})
	if out := run(t, th, "block/greeting", vs[0]); out != "<p>Hello, Ann (req)</p>" {
		t.Errorf("greeting = %q", out)
	}
	if _, err := m.Views([]Block{blk("greeting", "", `{"name":"boom"}`)}, ViewOptions{}); err == nil || !strings.Contains(err.Error(), "prepare: boom") {
		t.Errorf("prepare error = %v", err)
	}
}

func TestListValidates(t *testing.T) {
	m := New()
	item := `{"spans":` + spans + `}`
	items := func(n int) string { return "[" + strings.TrimSuffix(strings.Repeat(item+",", n), ",") + "]" }
	for _, tc := range []struct {
		name string
		data string
		ok   bool
	}{
		{"bullet two items", `{"style":"bullet","items":[` + item + `,` + item + `]}`, true},
		{"number start 3", `{"style":"number","start":3,"items":` + items(1) + `}`, true},
		{"items 200", `{"style":"bullet","items":` + items(200) + `}`, true},
		{"empty items", `{"style":"bullet","items":[]}`, false},
		{"items 201", `{"style":"bullet","items":` + items(201) + `}`, false},
		{"style dash", `{"style":"dash","items":` + items(1) + `}`, false},
		{"no style", `{"items":` + items(1) + `}`, false},
		{"start 0", `{"style":"number","start":0,"items":` + items(1) + `}`, false},
		{"start fraction", `{"style":"number","start":1.5,"items":` + items(1) + `}`, false},
		{"nested items", `{"style":"bullet","items":[{"spans":` + spans + `,"items":[` + item + `]}]}`, false},
		{"item without spans", `{"style":"bullet","items":[{}]}`, false},
		{"item empty spans", `{"style":"bullet","items":[{"spans":[]}]}`, false},
		{"item span bad link", `{"style":"bullet","items":[{"spans":[{"text":"a","href":"/x","docref":{"type":"pages.page","doc":"d"}}]}]}`, false},
		{"extra", `{"style":"bullet","items":` + items(1) + `,"title":"x"}`, false},
	} {
		if errs := m.Check(blk("list", "", tc.data)); (len(errs) == 0) != tc.ok {
			t.Errorf("%s: ok = %v, errors %v", tc.name, tc.ok, errs)
		}
	}
	if got := New().Schemas()["list"]; got.Label != "List" || len(got.Schema) == 0 {
		t.Errorf("Schemas()[list] = %q, want label List and a schema", got.Label)
	}
}

// clipSchema: url is required and shows for a video only.
const clipSchema = `{"type":"object","additionalProperties":false,"required":["title","url"],"properties":{
	"kind":{"type":"string","enum":["image","video"],"default":"image"},
	"url":{"type":"string","title":"Address","maxLength":5,"x-openholm-visible-when":{"field":"kind","equals":"video"}},
	"title":{"type":"string"}}}`

func TestCheckHiddenField(t *testing.T) {
	m := New()
	if err := m.Define(Def{Type: "clip", Schema: []byte(clipSchema)}); err != nil {
		t.Fatal(err)
	}
	for data, want := range map[string]string{
		`{"title":"t"}`: "",
		`{"title":"t","kind":"image","url":"too long"}`: "",
		`{"title":"t","kind":"video"}`:                  "/data Address: required",
		`{"title":"t","kind":"video","url":"too long"}`: "/data/url Address: at most 5 characters",
	} {
		got := ""
		for _, e := range m.Check(blk("clip", "", data)) {
			got += e.Pointer + " " + e.Message
		}
		if got != want {
			t.Errorf("Check %s = %q, want %q", data, got, want)
		}
		if err := m.Validate("", []Block{blk("clip", "", data)}); (err != nil) != (want != "") {
			t.Errorf("Validate %s: %v", data, err)
		}
	}
}

func TestDefineRefusesCondition(t *testing.T) {
	err := New().Define(Def{Type: "clip", Schema: []byte(`{"type":"object","properties":{"url":{"x-openholm-visible-when":{"field":"nope"}}}}`)})
	if err == nil || !strings.Contains(err.Error(), `"clip"`) || !strings.Contains(err.Error(), `unknown field "nope"`) {
		t.Errorf("err = %v", err)
	}
}
