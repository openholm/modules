package blocks

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"openholm.com/core/module"
)

func themed(typ, data string, themes map[string]map[string]string) Block {
	b := blk(typ, "", data)
	b.Themes = themes
	return b
}

func TestThemeTexts(t *testing.T) {
	m := withThemes(t)
	err := m.Define(Def{Type: GlobalType, Kind: module.BlockKindGlobal,
		Schema: []byte(`{"type":"object","properties":{"doc":{"type":"string","x-openholm-text":true}}}`)})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := m.ThemeTexts("hero"), []string{"eyebrow", "lead", "title"}; !slices.Equal(got, want) {
		t.Errorf("hero: %q, want %q", got, want)
	}
	if got := m.ThemeTexts("section"); !slices.Contains(got, "eyebrow") {
		t.Errorf("section: %q, want eyebrow among them", got)
	}
	if got := m.ThemeTexts("cards"); slices.Contains(got, "items") {
		t.Errorf("cards: %q, want no items", got)
	}
	for _, typ := range []string{"pricing", GlobalType, "nope"} {
		if got := m.ThemeTexts(typ); got != nil {
			t.Errorf("%s: %q, want nil", typ, got)
		}
	}
}

func TestCheckThemes(t *testing.T) {
	m := New()
	long := strings.Repeat("x", 81)
	common := m.Check(blk("hero", "", `{"title":"T","eyebrow":"`+long+`"}`))
	got := m.CheckThemes(themed("hero", `{"title":"T"}`, map[string]map[string]string{"console": {"eyebrow": long}}))
	if len(common) != 1 || len(got) != 1 {
		t.Fatalf("common %v, theme %v: want one error each", common, got)
	}
	if got[0].Pointer != "/themes/console/eyebrow" || got[0].Message != common[0].Message {
		t.Errorf("got %+v, want /themes/console/eyebrow %q", got[0], common[0].Message)
	}

	got = m.CheckThemes(themed("hero", `{"title":"T"}`, map[string]map[string]string{"a/b": {"items": "x"}}))
	want := []module.FieldError{{Pointer: "/themes/a~1b/items", Message: "takes no text for a theme"}}
	if !slices.Equal(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}

	if got := m.CheckThemes(themed("hero", `{"title":"T"}`, map[string]map[string]string{"gone": {"eyebrow": "ok"}})); got != nil {
		t.Errorf("unknown theme: %v, want none", got)
	}
	// The common data is Check's to report.
	broken := themed("hero", `{"eyebrow":"`+long+`"}`, map[string]map[string]string{"console": {"lead": "ok"}})
	if got := m.CheckThemes(broken); got != nil {
		t.Errorf("broken common value reported: %v", got)
	}
	if err := m.Validate("", []Block{themed("hero", `{"title":"T"}`, map[string]map[string]string{"console": {"eyebrow": long}})}); err == nil ||
		!strings.Contains(err.Error(), "/themes/console/eyebrow") {
		t.Errorf("Validate: %v, want the theme's text reported", err)
	}
}

func TestViewShowsTheThemesText(t *testing.T) {
	m := New()
	var prepared any
	err := m.Define(Def{Type: "say", Schema: []byte(`{"type":"object","properties":{"eyebrow":{"type":"string","x-openholm-text":true}}}`),
		Prepare: func(_ context.Context, d map[string]any) (map[string]any, error) {
			prepared = d["eyebrow"]
			return d, nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	b := themed("say", `{"eyebrow":"common"}`, map[string]map[string]string{"console": {"eyebrow": "$ whoami"}})
	view := func(b Block, o ViewOptions) View {
		t.Helper()
		vs, err := m.Views([]Block{b}, o)
		if err != nil || len(vs) != 1 {
			t.Fatalf("views %v, %v", vs, err)
		}
		return vs[0]
	}
	for theme, want := range map[string]string{"console": "$ whoami", "vantage": "common", "": "common"} {
		if got := view(b, ViewOptions{Theme: theme}).Data["eyebrow"]; got != want || prepared != want {
			t.Errorf("theme %q: data %q, prepared %q, want %q", theme, got, prepared, want)
		}
	}
	own := themed("say", `{}`, b.Themes)
	if got := view(own, ViewOptions{Theme: "console"}).Data["eyebrow"]; got != "$ whoami" {
		t.Errorf("without a common text: %q", got)
	}
	v := view(own, ViewOptions{Theme: "console", Preview: true})
	if attr := string(module.FieldAttr(v.Data, "eyebrow")); !strings.Contains(attr, `"/eyebrow"`) {
		t.Errorf("field mark %q, want /eyebrow", attr)
	}
	if string(b.Data) != `{"eyebrow":"common"}` || b.Themes["console"]["eyebrow"] != "$ whoami" {
		t.Errorf("stored block changed: %s %v", b.Data, b.Themes)
	}
}

func TestViewInsideAGlobalBlock(t *testing.T) {
	m := New()
	inner := themed("hero", `{"title":"common"}`, map[string]map[string]string{"console": {"title": "console"}})
	inner.ID = "innerblock"
	ref := blk(GlobalType, "", `{"doc":"d"}`)
	ref.ID = "reference1"
	vs, err := m.Views([]Block{ref}, ViewOptions{Theme: "console", Global: func(string) []Block { return []Block{inner} }})
	if err != nil || len(vs) != 1 || vs[0].Data["title"] != "console" {
		t.Fatalf("views %+v, %v", vs, err)
	}
}

func TestRenameInThemes(t *testing.T) {
	m := New()
	m.DeprecatedField("hero", "kicker", "eyebrow", "0.2.0")
	b := themed("hero", `{"title":"T"}`, map[string]map[string]string{"console": {"kicker": "k"}})
	stored := b.Themes
	if !m.Rewrite(1, &b) {
		t.Fatal("Rewrite reports no change")
	}
	if raw, _ := json.Marshal(b.Themes); string(raw) != `{"console":{"eyebrow":"k"}}` {
		t.Errorf("themes %s", raw)
	}
	if stored["console"]["kicker"] != "k" {
		t.Errorf("the given map was changed: %v", stored)
	}
}

func TestSummaryUnchangedByMark(t *testing.T) {
	if got := New().defs["section"].text; slices.Contains(got, "eyebrow") {
		t.Errorf("section text properties %q include eyebrow", got)
	}
}
