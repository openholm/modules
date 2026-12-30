package blocks

import (
	"encoding/json"
	"slices"
	"testing"

	"openholm.com/core/theme"
)

// onlyParagraph is a theme "s" that renders paragraph and image (its image field only) of the module blocks.
func onlyParagraph() map[string]*theme.Supports {
	return map[string]*theme.Supports{"s": {Blocks: map[string]theme.FieldList{
		"paragraph": {All: true},
		"image":     {Names: []string{"image"}},
	}}}
}

func TestViewsSkipUnsupported(t *testing.T) {
	logs := captureMsgs(t)
	m := New()
	m.supports = onlyParagraph()
	bs := []Block{
		{ID: "h00001", Type: "hero", Data: json.RawMessage(`{"title":"T"}`)},
		{ID: "p00001", Type: "paragraph", Data: json.RawMessage(`{"spans":[{"text":"hi"}]}`)},
	}
	for range 2 {
		vs, err := m.Views(bs, ViewOptions{Theme: "s"})
		if err != nil || len(vs) != 1 || vs[0].Type != "paragraph" {
			t.Fatalf("views = %+v (%v), want the paragraph only", vs, err)
		}
	}
	if n := logs.count("not rendered by the theme"); n != 1 {
		t.Errorf("warnings = %d (%v), want 1", n, logs.msgs)
	}
}

func TestRenderWithoutSupports(t *testing.T) {
	m := New()
	m.supports = onlyParagraph()
	bs := []Block{
		{ID: "h00001", Type: "hero", Data: json.RawMessage(`{"title":"T"}`)},
		{ID: "p00001", Type: "paragraph", Data: json.RawMessage(`{"spans":[{"text":"hi"}]}`)},
	}
	for _, th := range []string{"", "other"} {
		if vs, err := m.Views(bs, ViewOptions{Theme: th}); err != nil || len(vs) != 2 {
			t.Errorf("theme %q: views = %+v (%v), want both", th, vs, err)
		}
	}
}

func TestUnsupportedAndUnusedFields(t *testing.T) {
	m := withThemes(t)
	m.supports = onlyParagraph()
	m.supports["a"] = &theme.Supports{Blocks: map[string]theme.FieldList{"paragraph": {All: true}}}
	cases := []struct {
		theme, typ string
		want       bool
	}{
		{"s", "hero", true}, {"s", "paragraph", false}, {"other", "hero", false},
		{"a", "pricing", false}, // the theme's own block
		{"s", "nope", false},    // an unknown type is not this rule's
	}
	for _, c := range cases {
		if got := m.Unsupported(c.theme, Block{Type: c.typ}); got != c.want {
			t.Errorf("Unsupported(%s, %s) = %v, want %v", c.theme, c.typ, got, c.want)
		}
	}
	if got := m.UnusedFields("s", Block{Type: "image"}); !slices.Equal(got, []string{"caption", "link"}) {
		t.Errorf("unused image fields = %v, want [caption link]", got)
	}
	if got := m.UnusedFields("s", Block{Type: "paragraph"}); got != nil {
		t.Errorf("unused paragraph fields = %v, want none", got)
	}
}

func TestReadyStoresSupports(t *testing.T) {
	r := &capture{supports: onlyParagraph()}
	m := New()
	if err := m.Register(r); err != nil {
		t.Fatal(err)
	}
	for _, f := range r.ready {
		if err := f(); err != nil {
			t.Fatal(err)
		}
	}
	if !m.Unsupported("s", Block{Type: "hero"}) {
		t.Error("supports not read in Ready")
	}
}

// "s" renders paragraph and image (its image field), "q" image (its caption) and quote; "a" declares pricing.
func TestInAll(t *testing.T) {
	m := withThemes(t)
	m.supports = onlyParagraph()
	m.supports["q"] = &theme.Supports{Blocks: map[string]theme.FieldList{
		"image": {Names: []string{"image", "caption"}},
		"quote": {All: true},
	}}
	cases := []struct {
		themes      []string
		typ         string
		unused      []string
		unsupported bool
		unavailable string
	}{
		{[]string{"s"}, "image", []string{"caption", "link"}, false, ""},
		{[]string{"s"}, "quote", nil, true, ""},
		{[]string{"s"}, "pricing", nil, false, "Alpha"},
		{[]string{"s", "q"}, "image", []string{"link"}, false, ""},
		{[]string{"s", "q"}, "quote", nil, false, ""},
		{[]string{"s", "q"}, "hero", nil, true, ""},
		{[]string{"s", "a"}, "pricing", nil, false, ""},
		{[]string{"s", "q"}, "pricing", nil, false, "Alpha"},
		{[]string{"s", "q"}, "nope", nil, false, ""},
		// Only "q" renders quote and only "s" paragraph: the other one is not asked about their fields.
		{[]string{"q", "s"}, "paragraph", nil, false, ""},
	}
	for _, c := range cases {
		b := Block{Type: c.typ}
		if got := m.UnusedInAll(c.themes, b); !slices.Equal(got, c.unused) {
			t.Errorf("UnusedInAll(%v, %s) = %v, want %v", c.themes, c.typ, got, c.unused)
		}
		if got := m.UnsupportedInAll(c.themes, b); got != c.unsupported {
			t.Errorf("UnsupportedInAll(%v, %s) = %v, want %v", c.themes, c.typ, got, c.unsupported)
		}
		if got := m.UnavailableInAll(c.themes, b); got != c.unavailable {
			t.Errorf("UnavailableInAll(%v, %s) = %q, want %q", c.themes, c.typ, got, c.unavailable)
		}
	}
}
