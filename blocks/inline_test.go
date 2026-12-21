package blocks

import (
	"errors"
	"html/template"
	"reflect"
	"strings"
	"testing"

	"openholm.com/core/module"
	"openholm.com/core/theme"
)

// inlineTheme loads a theme whose "i" template renders its data with inline.
func inlineTheme(t *testing.T, extra map[string]string) *theme.Theme {
	t.Helper()
	files := map[string]string{"templates/i.html": `{{ define "i" }}{{ inline . }}{{ end }}`}
	for k, v := range extra {
		files[k] = v
	}
	return loadTheme(t, files)
}

func TestInlineMarks(t *testing.T) {
	th := inlineTheme(t, nil)
	if got := run(t, th, "i", []Span{{Text: "a", Marks: []string{"em", "strong"}}}); got != "<strong><em>a</em></strong>" {
		t.Errorf("got %q", got)
	}
	got := run(t, th, "i", []Span{{Text: "a", Marks: []string{"code", "em", "bogus"}, Href: "/x"}})
	if got != `<a href="/x"><em><code>a</code></em></a>` {
		t.Errorf("got %q", got)
	}
}

func TestInlineFromJSONValue(t *testing.T) {
	th := inlineTheme(t, nil)
	v := []any{map[string]any{"text": "a", "marks": []any{"strong"}}}
	if got := run(t, th, "i", v); got != "<strong>a</strong>" {
		t.Errorf("got %q", got)
	}
}

func TestInlineEscapes(t *testing.T) {
	th := inlineTheme(t, nil)
	got := run(t, th, "i", []Span{{Text: "<script>x</script>"}})
	if !strings.Contains(got, "&lt;script&gt;") || strings.Contains(got, "<script>") {
		t.Errorf("got %q", got)
	}
}

func TestInlineDropsUnsafeHref(t *testing.T) {
	th := inlineTheme(t, nil)
	for _, h := range []string{"javascript:x", "JavaScript:x", "//evil.com", "data:text/html,x", "/\\evil.com", " javascript:x", "http://x.com"} {
		got := run(t, th, "i", []Span{{Text: "t", Href: h}})
		if strings.Contains(got, "<a") || got != "t" {
			t.Errorf("href %q: got %q", h, got)
		}
	}
	if got := run(t, th, "i", []Span{{Text: "t", Href: "/about"}}); !strings.Contains(got, `<a href="/about">`) {
		t.Errorf("got %q", got)
	}
	for _, h := range []string{"https://a.b/c", "mailto:a@b.c"} {
		if got := run(t, th, "i", []Span{{Text: "t", Href: h}}); !strings.Contains(got, `<a href="`+h+`">`) {
			t.Errorf("href %q: got %q", h, got)
		}
	}
	if got := run(t, th, "i", []Span{{Text: "t", Href: `/a"onclick="x`}}); strings.Contains(got, `"onclick`) {
		t.Errorf("attribute not escaped: %q", got)
	}
}

func TestInlineFallsBackToEscapedText(t *testing.T) {
	// The fallback never touches the theme, so a nil Handle is enough.
	inline := inlineFunc(nil)
	if got := inline("<b>x"); got != "&lt;b&gt;x" {
		t.Errorf("string: got %q", got)
	}
	// "marks" is a string, so decoding fails; valid text is still rendered, escaped.
	bad := []any{
		map[string]any{"text": "a<"},
		map[string]any{"text": "b", "marks": "strong"},
		map[string]any{"text": 5},
	}
	if got := inline(bad); got != "a&lt;b" {
		t.Errorf("list: got %q", got)
	}
	if got := inline(42); got != "" {
		t.Errorf("other: got %q", got)
	}
}

// m1Fixtures are spans in the shapes M1 rendered, with their M1 output.
var m1Fixtures = []struct {
	name  string
	spans []Span
	want  string
}{
	{"plain", []Span{{Text: "a <b> & c"}}, "a &lt;b&gt; &amp; c"},
	{"marks", []Span{{Text: "x", Marks: []string{"strong", "em", "code"}}}, "<strong><em><code>x</code></em></strong>"},
	{"code escapes", []Span{{Text: "a<b>&c", Marks: []string{"code"}}}, "<code>a&lt;b&gt;&amp;c</code>"},
	{"relative link", []Span{{Text: "go", Href: "/about"}}, `<a href="/about">go</a>`},
	{"https link", []Span{{Text: "go", Href: "https://a.b/c?x=1&y=2"}}, `<a href="https://a.b/c?x=1&amp;y=2">go</a>`},
	{"mailto link", []Span{{Text: "me", Href: "mailto:a@b.c"}}, `<a href="mailto:a@b.c">me</a>`},
	{"marked link", []Span{{Text: "go", Marks: []string{"strong", "code"}, Href: "/x"}}, `<a href="/x"><strong><code>go</code></strong></a>`},
	{"mixed", []Span{{Text: "a "}, {Text: "b", Marks: []string{"em"}}, {Text: " c", Href: "/c"}}, `a <em>b</em><a href="/c"> c</a>`},
}

func TestInlineHooksDefaultByteIdentical(t *testing.T) {
	th := inlineTheme(t, nil)
	for _, f := range m1Fixtures {
		if got := run(t, th, "i", f.spans); got != f.want {
			t.Errorf("%s: got %q, want %q", f.name, got, f.want)
		}
	}
}

const relHook = `{{ define "render/link" }}<a href="{{ .Href }}"{{ if .External }} rel="noopener"{{ end }}>{{ .Text }}</a>{{ end }}`

func TestLinkHookExternalOnly(t *testing.T) {
	th := inlineTheme(t, map[string]string{"templates/hooks.html": relHook})
	vs, err := Views([]Block{blk("paragraph", "", `{"spans":[
		{"text":"own","href":"https://Site.Test:8443/a"},
		{"text":"other","href":"https://other.test/b"},
		{"text":"rel","href":"/c"},
		{"text":"mail","href":"mailto:a@b.c"}]}`)}, ViewOptions{Hosts: []string{"site.test", "www.site.test"}})
	if err != nil {
		t.Fatal(err)
	}
	want := `<a href="https://Site.Test:8443/a">own</a>` +
		`<a href="https://other.test/b" rel="noopener">other</a>` +
		`<a href="/c">rel</a><a href="mailto:a@b.c">mail</a>`
	if got := run(t, th, "i", vs[0].Data["spans"]); got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	// Spans that never went through Views carry no mark: every https link is external.
	got := run(t, th, "i", []Span{{Text: "x", Href: "https://site.test/"}, {Text: "y", Href: "/y"}})
	if got != `<a href="https://site.test/" rel="noopener">x</a><a href="/y">y</a>` {
		t.Errorf("unmarked: got %q", got)
	}
}

func TestViewsMarksExternalSpansOnly(t *testing.T) {
	vs, err := Views([]Block{
		blk("hero", "", `{"title":"T","action":{"label":"Go","href":"https://x.test/"}}`),
		blk("paragraph", "", `{"spans":[{"text":"a","href":"https://x.test/"},{"text":"b","href":"/b"}]}`),
	}, ViewOptions{Hosts: []string{"x.test"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := vs[0].Data["action"].(map[string]any)["external"]; ok {
		t.Error("a non-span link got the external mark")
	}
	spans := vs[1].Data["spans"].([]any)
	if got := spans[0].(map[string]any)["external"]; got != false {
		t.Errorf("own https link: external = %v, want false", got)
	}
	if _, ok := spans[1].(map[string]any)["external"]; ok {
		t.Error("a relative link got the external mark")
	}
}

func TestUnsafeHrefNeverReachesHook(t *testing.T) {
	th := inlineTheme(t, map[string]string{"templates/hooks.html": `{{ define "render/link" }}[HOOK {{ .Href }}]{{ end }}`})
	for _, h := range []string{"javascript:alert(1)", "//evil.test", "data:text/html,x", "http://x.test"} {
		if got := run(t, th, "i", []Span{{Text: "t", Href: h}}); got != "t" {
			t.Errorf("href %q: got %q, want plain text", h, got)
		}
	}
	if got := run(t, th, "i", []Span{{Text: "t", Href: "/ok"}}); got != "[HOOK /ok]" {
		t.Errorf("safe href: got %q", got)
	}
}

func TestHookOutputEscaped(t *testing.T) {
	th := inlineTheme(t, map[string]string{"templates/hooks.html": `{{ define "render/link" }}<a class="x" href="{{ .Href }}">{{ .Text }}</a>{{ end }}` +
		`{{ define "render/code" }}<kbd>{{ .Text }}</kbd>{{ end }}`})
	got := run(t, th, "i", []Span{
		{Text: "<script>alert(1)</script>", Href: "/x"},
		{Text: "<b>", Marks: []string{"code"}},
	})
	if strings.Contains(got, "<script>") || strings.Contains(got, "<b>") {
		t.Fatalf("unescaped markup in %q", got)
	}
	want := `<a class="x" href="/x">&lt;script&gt;alert(1)&lt;/script&gt;</a><kbd>&lt;b&gt;</kbd>`
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// failHandle is a theme.Handle whose Execute always fails; it records the warnings.
type failHandle struct{ warned map[string]string }

func (failHandle) Has(string) bool                            { return false }
func (failHandle) First(...string) (string, bool)             { return "", false }
func (failHandle) Execute(string, any) (template.HTML, error) { return "", errors.New("boom") }
func (f failHandle) Warn(key, msg string)                     { f.warned[key] = msg }

func TestInlineHookErrorWarnsAndFallsBackToText(t *testing.T) {
	// Real theme: the fallback is escaped plain text.
	th := inlineTheme(t, map[string]string{"templates/hooks.html": `{{ define "render/code" }}{{ .Missing.Field }}{{ end }}`})
	if got := run(t, th, "i", []Span{{Text: "a<", Marks: []string{"code"}}}); got != "a&lt;" {
		t.Errorf("got %q", got)
	}
	// Stub handle: the failure is reported under the hook's name.
	for key, sp := range map[string]Span{
		"render/code": {Text: "a<", Marks: []string{"code"}},
		"render/link": {Text: "a<", Href: "/x"},
	} {
		h := failHandle{warned: map[string]string{}}
		if got := inlineFunc(h)([]Span{sp}); got != "a&lt;" {
			t.Errorf("%s: got %q", key, got)
		}
		if msg := h.warned[key]; !strings.Contains(msg, "boom") {
			t.Errorf("%s: warning = %q, want it to carry the error", key, msg)
		}
	}
}

// docHook shows the whole hook data so tests can see what a theme gets for a document link.
const docHook = `{{ define "render/link" }}[{{ .Href }}|{{ if .DocRef }}{{ .DocRef.Type }}/{{ .DocRef.Doc }}/{{ .DocRef.URL }}/{{ .DocRef.Locale }}{{ else }}-{{ end }}|{{ .Text }}]{{ end }}`

func TestViewsResolveDocrefs(t *testing.T) {
	th := inlineTheme(t, map[string]string{"templates/hooks.html": docHook})
	var asked []DocRef
	o := ViewOptions{Locale: "uk", Resolve: func(r DocRef) (string, bool) {
		asked = append(asked, r)
		if r.Doc == "gone" {
			return "", false
		}
		return "/live-" + r.Doc, true
	}}
	vs, err := Views([]Block{blk("paragraph", "", `{"spans":[
		{"text":"a","docref":{"type":"pages.page","doc":"d1"}},
		{"text":"b","docref":{"type":"pages.page","doc":"gone"},"marks":["strong"]},
		{"text":"c","href":"/plain"}]}`)}, o)
	if err != nil {
		t.Fatal(err)
	}
	want := `[/live-d1|pages.page/d1//live-d1/uk|a]<strong>b</strong>[/plain|-|c]`
	if got := run(t, th, "i", vs[0].Data["spans"]); got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	if len(asked) != 2 || asked[0] != (DocRef{Type: "pages.page", Doc: "d1"}) {
		t.Errorf("Resolve asked %v", asked)
	}
}

func TestDocrefWithoutResolverIsText(t *testing.T) {
	th := inlineTheme(t, map[string]string{"templates/hooks.html": docHook})
	vs, err := Views([]Block{blk("paragraph", "", `{"spans":[{"text":"a","docref":{"type":"pages.page","doc":"d1"}}]}`)}, ViewOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got := run(t, th, "i", vs[0].Data["spans"]); got != "a" {
		t.Errorf("got %q, want plain text", got)
	}
	// A span that never went through Views has no resolved address either.
	if got := run(t, th, "i", []Span{{Text: "a", DocRef: &DocRef{Type: "pages.page", Doc: "d1"}}}); got != "a" {
		t.Errorf("unresolved Span: got %q, want plain text", got)
	}
}

func TestDocrefDropsStoredHref(t *testing.T) {
	// A draft with both fields (an issue the editor shows) never lets the stored href through.
	th := inlineTheme(t, map[string]string{"templates/hooks.html": docHook})
	vs, err := Views([]Block{blk("paragraph", "", `{"spans":[{"text":"a","href":"https://evil.test/","docref":{"type":"pages.page","doc":"d1"}}]}`)},
		ViewOptions{Resolve: func(DocRef) (string, bool) { return "", false }})
	if err != nil {
		t.Fatal(err)
	}
	if got := run(t, th, "i", vs[0].Data["spans"]); got != "a" {
		t.Errorf("got %q, want plain text", got)
	}
}

// fileHook shows the whole hook data so tests can see what a theme gets for a link to a file.
const fileHook = `{{ define "render/link" }}[{{ .Href }}|{{ with .Media }}{{ .PID }}/{{ .URL }}/{{ .Name }}/{{ .Kind }}{{ else }}-{{ end }}|{{ .Text }}]{{ end }}`

// fileResolver resolves pids to PDFs with an odd name; "dead00000000" (a trashed or purged file) to nil. It records
// what it was asked.
func fileResolver(asked *[]any) module.MediaResolver {
	return func(v any) *module.MediaRef {
		*asked = append(*asked, v)
		m, _ := v.(map[string]any)
		id, _ := m["id"].(string)
		if id == "dead00000000" {
			return nil
		}
		return &module.MediaRef{MediaInfo: module.MediaInfo{PID: id, Kind: "pdf", Name: `CV "2026" <a&b>.pdf`,
			URL: "/_media/" + id + "/CV-2026-a&b.pdf"}}
	}
}

// A mediaref span links to the file's address through the request's media resolver (which tags the page
// "media:<pid>"); the hook gets the file as Media. A stored href or "media" never survives next to it.
func TestMediarefRendersLink(t *testing.T) {
	var asked []any
	vs, err := Views([]Block{blk("paragraph", "", `{"spans":[
		{"text":"see "},
		{"text":"my CV","marks":["strong"],"mediaref":{"id":"0a0a0a0a0a0a"},"href":"https://evil.test/","media":{"url":"https://evil.test/"}}]}`)},
		ViewOptions{Media: fileResolver(&asked)})
	if err != nil {
		t.Fatal(err)
	}
	if want := []any{map[string]any{"id": "0a0a0a0a0a0a"}}; !reflect.DeepEqual(asked, want) {
		t.Errorf("resolver asked %v, want %v", asked, want)
	}
	th := inlineTheme(t, map[string]string{"templates/hooks.html": fileHook})
	want := `see [/_media/0a0a0a0a0a0a/CV-2026-a&amp;b.pdf|0a0a0a0a0a0a//_media/0a0a0a0a0a0a/CV-2026-a&amp;b.pdf/CV &#34;2026&#34; &lt;a&amp;b&gt;.pdf/pdf|<strong>my CV</strong>]`
	if got := run(t, th, "i", vs[0].Data["spans"]); got != want {
		t.Errorf("hook:\ngot  %q\nwant %q", got, want)
	}
	// The default hook: a plain link, the address escaped.
	if got := run(t, inlineTheme(t, nil), "i", vs[0].Data["spans"]); got != `see <a href="/_media/0a0a0a0a0a0a/CV-2026-a&amp;b.pdf"><strong>my CV</strong></a>` {
		t.Errorf("default: got %q", got)
	}
}

// A file on the public media host is still a file of the site: its link is not external, and an http host (a local
// bucket) links too.
func TestMediarefPublicHost(t *testing.T) {
	hook := inlineTheme(t, map[string]string{"templates/hooks.html": `{{ define "render/link" }}[{{ .Href }}|{{ .External }}|{{ with .Media }}{{ .URL }}{{ end }}]{{ end }}`})
	for _, addr := range []string{"https://media.example/openholm/1/cv.pdf", "http://localhost:8333/openholm/1/cv.pdf", "/_media/0a0a0a0a0a0a/cv.pdf"} {
		media := func(any) *module.MediaRef {
			return &module.MediaRef{MediaInfo: module.MediaInfo{PID: "0a0a0a0a0a0a", Kind: "pdf", Name: "cv.pdf", URL: addr}}
		}
		vs, err := Views([]Block{blk("paragraph", "", `{"spans":[{"text":"CV","mediaref":{"id":"0a0a0a0a0a0a"}}]}`)},
			ViewOptions{Media: media, Hosts: []string{"p.example"}})
		if err != nil {
			t.Fatal(err)
		}
		if got, want := run(t, hook, "i", vs[0].Data["spans"]), "["+addr+"|false|"+addr+"]"; got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
	// Nothing else may link over http, also one that names a file of another address.
	own := false
	for _, s := range []Span{
		{Text: "a", Href: "http://evil.test/"},
		{Text: "a", Href: "http://evil.test/", External: &own, MediaRef: &FileRef{ID: "0a0a0a0a0a0a"}},
		{Text: "a", Href: "http://evil.test/", MediaRef: &FileRef{ID: "0a0a0a0a0a0a"}, Media: &MediaRefView{URL: "/x"}},
	} {
		if got := run(t, hook, "i", []Span{s}); got != "a" {
			t.Errorf("%+v: got %q, want plain text", s, got)
		}
	}
}

// A file in the trash (or purged) resolves to nil: the span renders its text without a link. So does a span that
// never went through Views, and a stored "media" member reaches no hook.
func TestMediarefTrashedIsText(t *testing.T) {
	th := inlineTheme(t, map[string]string{"templates/hooks.html": fileHook})
	var asked []any
	for _, o := range []ViewOptions{{Media: fileResolver(&asked)}, {}} {
		vs, err := Views([]Block{blk("paragraph", "", `{"spans":[
			{"text":"a","mediaref":{"id":"dead00000000"},"href":"/stored"},
			{"text":"b","media":{"pid":"0a0a0a0a0a0a","url":"/x"}}]}`)}, o)
		if err != nil {
			t.Fatal(err)
		}
		if got := run(t, th, "i", vs[0].Data["spans"]); got != "ab" {
			t.Errorf("got %q, want plain text", got)
		}
	}
	if len(asked) != 1 {
		t.Errorf("resolver asked %v", asked)
	}
	if got := run(t, th, "i", []Span{{Text: "a", MediaRef: &FileRef{ID: "0a0a0a0a0a0a"}}}); got != "a" {
		t.Errorf("unresolved Span: got %q, want plain text", got)
	}
}

// A span links to one target: href, docref and mediaref are exclusive (the core answers 422 on save).
func TestSpanLinkExclusive(t *testing.T) {
	m := New()
	const doc = `"docref":{"type":"pages.page","doc":"d1"}`
	const file = `"mediaref":{"id":"0a0a0a0a0a0a"}`
	for _, typ := range []string{"paragraph", "heading", "quote"} {
		wrap := func(span string) Block {
			if typ == "heading" {
				return blk(typ, "", `{"level":2,"spans":[`+span+`]}`)
			}
			return blk(typ, "", `{"spans":[`+span+`]}`)
		}
		for _, span := range []string{`{"text":"a",` + file + `}`, `{"text":"a",` + doc + `}`, `{"text":"a","href":"/x"}`} {
			if errs := m.Check(wrap(span)); len(errs) != 0 {
				t.Errorf("%s %s: %v", typ, span, errs)
			}
		}
		for _, span := range []string{
			`{"text":"a","href":"/x",` + file + `}`,
			`{"text":"a",` + doc + `,` + file + `}`,
			`{"text":"a","href":"/x",` + doc + `}`,
			`{"text":"a","mediaref":{"id":"not-a-pid"}}`,
			`{"text":"a","mediaref":{"id":"0a0a0a0a0a0a","alt":"x"}}`,
			`{"text":"a","mediaref":{}}`,
		} {
			if errs := m.Check(wrap(span)); len(errs) == 0 {
				t.Errorf("%s %s accepted", typ, span)
			}
		}
	}
}
