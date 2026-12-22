package blocks

import (
	"bytes"
	"context"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"openholm.com/core/module"
	"openholm.com/core/theme"
)

// warnCount counts slog records.
type warnCount struct{ n atomic.Int32 }

func (h *warnCount) Enabled(context.Context, slog.Level) bool { return true }
func (h *warnCount) Handle(context.Context, slog.Record) error {
	h.n.Add(1)
	return nil
}
func (h *warnCount) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *warnCount) WithGroup(string) slog.Handler      { return h }

// loadTheme loads a theme "t" with the blocks module defaults and the extra templates (path → body).
func loadTheme(t *testing.T, extra map[string]string) *theme.Theme {
	t.Helper()
	r := &capture{}
	if err := New().Register(r); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "t")
	files := map[string]string{"theme.json": `{"id":"t","name":"T","version":"0.1.0"}`}
	for k, v := range extra {
		files[k] = v
	}
	for name, body := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// The core's img is not here: a stub prints what the templates pass it.
	funcs := maps.Clone(r.funcs)
	funcs["field"] = module.FieldAttr // the core's too
	th, err := theme.Load(dir, nil, []fs.FS{r.fsys}, funcs, append(r.bound, stubImg))
	if err != nil {
		t.Fatal(err)
	}
	return th
}

func run(t *testing.T, th *theme.Theme, name string, data any) string {
	t.Helper()
	var buf bytes.Buffer
	if err := th.Execute(&buf, name, data); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return buf.String()
}

func fixtureViews(t *testing.T, o ViewOptions) []View {
	t.Helper()
	vs, err := Views([]Block{
		blk("hero", "top", `{"eyebrow":"E","title":"T","lead":"L","action":{"label":"Go","href":"/x"}}`),
		blk("heading", "", `{"level":2,"spans":[{"text":"Hi"}]}`),
		blk("paragraph", "", `{"spans":[{"text":"a <b>","marks":["strong"]}]}`),
		blk("heading", "sec", `{"level":4,"spans":[{"text":"Deep"}]}`),
	}, o)
	if err != nil {
		t.Fatal(err)
	}
	return vs
}

const loopTemplates = `{{ define "old" }}{{ range . }}{{ include (printf "block/%s" .Type) . }}
{{ end }}{{ end }}{{ define "new" }}{{ with . }}{{ renderBlocks . }}
{{ end }}{{ end }}`

func TestRenderBlocksMatchesInclude(t *testing.T) {
	th := loadTheme(t, map[string]string{"templates/loop.html": loopTemplates})
	vs := fixtureViews(t, ViewOptions{})
	old, got := run(t, th, "old", vs), run(t, th, "new", vs)
	if got != old || got == "" {
		t.Fatalf("renderBlocks differs from the include loop:\nold %q\nnew %q", old, got)
	}
	if got, old := run(t, th, "new", []View{}), run(t, th, "old", []View{}); got != old {
		t.Errorf("empty list: new %q, old %q", got, old)
	}
}

func TestRenderBlockOneBlock(t *testing.T) {
	th := loadTheme(t, map[string]string{"templates/one.html": `{{ define "one" }}{{ renderBlock . }}{{ end }}`})
	vs := fixtureViews(t, ViewOptions{})
	if got := run(t, th, "one", vs[1]); got != "<h2>Hi</h2>" {
		t.Errorf("got %q", got)
	}
}

func TestRenderBlockUsesThemeOverride(t *testing.T) {
	th := loadTheme(t, map[string]string{"blocks/paragraph.html": `{{ define "block/paragraph" }}<p class="x">{{ inline .Data.spans }}</p>{{ end }}`,
		"templates/one.html": `{{ define "one" }}{{ renderBlock . }}{{ end }}`})
	vs := fixtureViews(t, ViewOptions{})
	if got := run(t, th, "one", vs[2]); !strings.HasPrefix(got, `<p class="x">`) {
		t.Errorf("got %q", got)
	}
}

func TestRenderBlockMissingWarnsOnce(t *testing.T) {
	c := &warnCount{}
	old := slog.Default()
	slog.SetDefault(slog.New(c))
	t.Cleanup(func() { slog.SetDefault(old) })
	th := loadTheme(t, map[string]string{"templates/loop.html": loopTemplates})
	vs, err := Views([]Block{blk("ghost", "", `{}`), blk("ghost", "", `{}`)}, ViewOptions{Preview: true})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if got := run(t, th, "new", vs); got != "\n\n" && got != "\n" {
			t.Fatalf("missing blocks rendered %q, want only separators", got)
		}
	}
	if n := c.n.Load(); n != 1 {
		t.Fatalf("warnings = %d, want 1", n)
	}
}

func TestEmptySectionRendersNothing(t *testing.T) {
	th := loadTheme(t, map[string]string{"templates/one.html": `{{ define "one" }}{{ renderBlock . }}{{ end }}`})
	vs, err := Views([]Block{
		blk("section", "anchor", `{}`),
		blk("section", "", `{"eyebrow":"","title":"","lead":"","link":{"label":"","href":""}}`),
		blk("section", "", `{"title":"Why"}`),
	}, ViewOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if got := run(t, th, "one", vs[i]); got != "" {
			t.Errorf("empty section %d rendered %q", i, got)
		}
	}
	if got := run(t, th, "one", vs[2]); got != `<header class="block-section"><h2>Why</h2></header>` {
		t.Errorf("filled section rendered %q", got)
	}
}

func TestPreviewWrapper(t *testing.T) {
	th := loadTheme(t, map[string]string{"templates/one.html": `{{ define "one" }}{{ renderBlock . }}{{ end }}`})
	vs := fixtureViews(t, ViewOptions{})
	plain := run(t, th, "one", vs[1])
	vs[1].ID, vs[1].Preview = `b"1`, true
	wrapped := run(t, th, "one", vs[1])
	want := `<div data-openholm-block="b&#34;1" style="display:contents">` + plain + `</div>`
	if wrapped != want {
		t.Errorf("preview = %q, want %q", wrapped, want)
	}
	if strings.Contains(plain, "data-openholm-block") {
		t.Errorf("non-preview output has the wrapper: %q", plain)
	}
}

func TestViewsPreviewOption(t *testing.T) {
	for _, preview := range []bool{false, true} {
		for _, v := range fixtureViews(t, ViewOptions{Preview: preview}) {
			if v.Preview != preview {
				t.Errorf("Views(Preview: %v) gave a view with Preview %v", preview, v.Preview)
			}
		}
	}
}

func TestListRenders(t *testing.T) {
	th := loadTheme(t, nil)
	vs, err := Views([]Block{
		blk("list", "", `{"style":"bullet","items":[
			{"spans":[{"text":"a <b>","marks":["strong"]},{"text":" and "},{"text":"site","href":"/x"}]},
			{"spans":[{"text":"doc","docref":{"type":"pages.page","doc":"d1"}}]}]}`),
		blk("list", "steps", `{"style":"number","start":3,"items":[{"spans":[{"text":"one"}]}]}`),
		blk("list", "", `{"style":"number","items":[{"spans":[{"text":"one"}]}]}`),
	}, ViewOptions{Resolve: func(r DocRef) (string, bool) { return "/live-" + r.Doc, true }})
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{
		`<ul class="block-list"><li><strong>a &lt;b&gt;</strong> and <a href="/x">site</a></li><li><a href="/live-d1">doc</a></li></ul>`,
		`<ol class="block-list" id="steps" start="3"><li>one</li></ol>`,
		`<ol class="block-list"><li>one</li></ol>`,
	} {
		if got := run(t, th, "block/list", vs[i]); got != want {
			t.Errorf("list %d =\n%q\nwant\n%q", i, got, want)
		}
	}
}
