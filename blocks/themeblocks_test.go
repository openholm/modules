package blocks

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"

	"openholm.com/core/module"
)

const pricingSchema = `{"type":"object","additionalProperties":false,"required":["plans"],
	"properties":{"plans":{"type":"array","items":{"type":"string"}}}}`

// themeSets are theme "a" (named "Alpha") with a pricing block (its prepare counts the plans into cols) and theme
// "b" (no name) with faq.
func themeSets() []module.ThemeBlockSet {
	prep := func(_ context.Context, d map[string]any) (map[string]any, error) {
		plans, _ := d["plans"].([]any)
		d["cols"] = len(plans)
		return d, nil
	}
	return []module.ThemeBlockSet{
		{Theme: "a", Name: "Alpha", Blocks: []module.ThemeBlockDef{{Type: "pricing", Label: "Pricing", Schema: json.RawMessage(pricingSchema), Prepare: prep}}},
		{Theme: "b", Blocks: []module.ThemeBlockDef{{Type: "faq", Label: "FAQ", Schema: json.RawMessage(`{"type":"object"}`)}}},
	}
}

func withThemes(t *testing.T) *Module {
	t.Helper()
	m := New()
	if err := m.DefineThemes(themeSets()); err != nil {
		t.Fatal(err)
	}
	return m
}

// msgLog records slog messages.
type msgLog struct {
	mu   sync.Mutex
	msgs []string
}

func (h *msgLog) Enabled(context.Context, slog.Level) bool { return true }
func (h *msgLog) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.msgs = append(h.msgs, r.Message)
	return nil
}
func (h *msgLog) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *msgLog) WithGroup(string) slog.Handler      { return h }

func (h *msgLog) count(sub string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for _, m := range h.msgs {
		if strings.Contains(m, sub) {
			n++
		}
	}
	return n
}

func captureMsgs(t *testing.T) *msgLog {
	t.Helper()
	h := &msgLog{}
	prev := slog.Default()
	slog.SetDefault(slog.New(h))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return h
}

func TestThemeBlockAvailablePerTheme(t *testing.T) {
	m := withThemes(t)
	a := m.SchemasFor("a")
	if a["pricing"].Label != "Pricing" || len(a["pricing"].Schema) == 0 || a["hero"].Label != "Hero" {
		t.Errorf("SchemasFor(a) = %v", a)
	}
	if _, ok := a["faq"]; ok {
		t.Error("SchemasFor(a) has theme b's faq")
	}
	d := m.SchemasFor("default")
	if _, ok := d["pricing"]; ok || d["hero"].Label != "Hero" {
		t.Errorf("SchemasFor(default) = %v", d)
	}
	if _, ok := m.Schemas()["pricing"]; ok {
		t.Error("Schemas lists the module blocks only")
	}

	pricing := Block{ID: "p00001", Type: "pricing", Data: json.RawMessage(`{"plans":["a","b"]}`)}
	hero := Block{ID: "h00001", Type: "hero", Data: json.RawMessage(`{"title":"T"}`)}
	faq := Block{ID: "f00001", Type: "faq", Data: json.RawMessage(`{}`)}
	// Another theme's block is kept and checked against its own schema.
	if err := m.Validate("default", []Block{hero, pricing}); err != nil {
		t.Errorf("Validate on default = %v", err)
	}
	if err := m.Validate("default", []Block{{Type: "pricing", Data: json.RawMessage(`{}`)}}); err == nil {
		t.Error("an invalid pricing block passed")
	}
	if err := m.Validate("a", []Block{{Type: "nope", Data: json.RawMessage(`{}`)}}); err == nil || !strings.Contains(err.Error(), "unknown block type") {
		t.Errorf("unknown type: %v", err)
	}
	if errs := m.Check(Block{Type: "pricing", Data: json.RawMessage(`{"plans":[1]}`)}); len(errs) == 0 || errs[0].Pointer != "/data/plans/0" {
		t.Errorf("Check = %+v", errs)
	}

	all := []Block{hero, pricing, faq, {ID: "n00001", Type: "nope", Data: json.RawMessage(`{}`)}}
	if got := m.Unavailable("default", all); !slices.Equal(got, []string{"p00001", "f00001"}) {
		t.Errorf("Unavailable(default) = %v", got)
	}
	if got := m.Unavailable("a", all); !slices.Equal(got, []string{"f00001"}) {
		t.Errorf("Unavailable(a) = %v", got)
	}
	// The name of the theme a block comes from, for the editor's warning; the id when the theme has no name.
	for _, c := range []struct {
		theme string
		b     Block
		want  string
	}{{"default", pricing, "Alpha"}, {"default", faq, "b"}, {"a", pricing, ""}, {"a", hero, ""}, {"a", all[3], ""}} {
		if got := m.UnavailableFrom(c.theme, c.b); got != c.want {
			t.Errorf("UnavailableFrom(%s, %s) = %q, want %q", c.theme, c.b.Type, got, c.want)
		}
	}
}

func TestThemeBlockNameCollision(t *testing.T) {
	m := New()
	err := m.DefineThemes([]module.ThemeBlockSet{{Theme: "a", Blocks: []module.ThemeBlockDef{{Type: "hero", Schema: json.RawMessage(`{}`)}}}})
	if err == nil || err.Error() != `block type "hero" defined by theme "a" and module "blocks"` {
		t.Errorf("module collision: %v", err)
	}
	m = New()
	err = m.DefineThemes([]module.ThemeBlockSet{
		{Theme: "a", Name: "Alpha", Blocks: []module.ThemeBlockDef{{Type: "faq", Schema: json.RawMessage(`{}`)}}},
		{Theme: "b", Blocks: []module.ThemeBlockDef{{Type: "faq", Schema: json.RawMessage(`{}`)}}},
	})
	if err == nil || err.Error() != `block type "faq" defined by theme "a" and theme "b"` {
		t.Errorf("theme collision: %v", err)
	}
	m = New()
	err = m.DefineThemes([]module.ThemeBlockSet{{Theme: "a", Blocks: []module.ThemeBlockDef{{Type: "x", Schema: json.RawMessage(`{"type":1}`)}}}})
	if err == nil || !strings.Contains(err.Error(), `theme "a": blocks: schema for "x"`) {
		t.Errorf("bad schema: %v", err)
	}
}

// Ready defines the themes' blocks the core lists.
func TestReadyDefinesThemeBlocks(t *testing.T) {
	r := &capture{sets: themeSets()}
	m := New()
	if err := m.Register(r); err != nil {
		t.Fatal(err)
	}
	if len(r.ready) != 1 {
		t.Fatalf("Ready funcs = %d", len(r.ready))
	}
	if err := r.ready[0](); err != nil {
		t.Fatal(err)
	}
	if _, ok := m.SchemasFor("a")["pricing"]; !ok {
		t.Error("pricing not defined")
	}
}

func TestThemeBlockPrepareInViews(t *testing.T) {
	m := withThemes(t)
	bs := []Block{{ID: "p00001", Type: "pricing", Data: json.RawMessage(`{"plans":["a","b","c"]}`)}}
	vs, err := m.Views(bs, ViewOptions{Theme: "a"})
	if err != nil || len(vs) != 1 || vs[0].Data["cols"] != 3 {
		t.Fatalf("views = %+v (%v)", vs, err)
	}
	fail := []module.ThemeBlockSet{{Theme: "c", Blocks: []module.ThemeBlockDef{{Type: "bad", Schema: json.RawMessage(`{}`),
		Prepare: func(context.Context, map[string]any) (map[string]any, error) { return nil, errors.New("boom") }}}}}
	if err := m.DefineThemes(fail); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Views([]Block{{Type: "bad", Data: json.RawMessage(`{}`)}}, ViewOptions{Theme: "c"}); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Errorf("prepare error = %v", err)
	}
}

func TestViewsSkipUnavailable(t *testing.T) {
	logs := captureMsgs(t)
	m := withThemes(t)
	bs := []Block{
		{ID: "h00001", Type: "hero", Data: json.RawMessage(`{"title":"T"}`)},
		{ID: "p00001", Type: "pricing", Data: json.RawMessage(`{"plans":[]}`)},
	}
	for range 2 {
		vs, err := m.Views(bs, ViewOptions{Theme: "default"})
		if err != nil || len(vs) != 1 || vs[0].Type != "hero" {
			t.Fatalf("views = %+v (%v)", vs, err)
		}
	}
	if n := logs.count("not available"); n != 1 {
		t.Errorf("warnings = %d (%v), want 1", n, logs.msgs)
	}
	if vs, _ := m.Views(bs, ViewOptions{Theme: "b"}); len(vs) != 1 || logs.count("not available") != 2 {
		t.Errorf("theme b: %+v, warnings %d (once per theme)", vs, logs.count("not available"))
	}
}

func TestDeprecatedBlockType(t *testing.T) {
	logs := captureMsgs(t)
	m := New()
	m.DeprecatedType("banner", "hero", "0.2.0")
	if err := m.checkDeprecations(); err != nil {
		t.Fatal(err)
	}
	b := Block{ID: "b00001", Type: "banner", Data: json.RawMessage(`{"title":"Big"}`)}
	if err := m.Validate("default", []Block{b}); err != nil {
		t.Errorf("Validate = %v", err)
	}
	if errs := m.Check(b); len(errs) != 0 {
		t.Errorf("Check = %v", errs)
	}
	for range 2 {
		vs, err := m.Views([]Block{b}, ViewOptions{SiteID: 1})
		if err != nil || len(vs) != 1 || vs[0].Type != "hero" || vs[0].Data["title"] != "Big" {
			t.Fatalf("views = %+v (%v)", vs, err)
		}
	}
	saved := b
	if !m.Rewrite(1, &saved) || saved.Type != "hero" || saved.ID != "b00001" {
		t.Errorf("Rewrite = %+v", saved)
	}
	const msg = `block type "banner" is deprecated since 0.2.0, use "hero"`
	if n := logs.count(msg); n != 1 {
		t.Errorf("logged %d times on site 1 (%v), want once", n, logs.msgs)
	}
	m.Rewrite(2, &Block{Type: "banner", Data: json.RawMessage(`{}`)})
	if n := logs.count(msg); n != 2 {
		t.Errorf("logged %d times, want once per site", n)
	}
	h := Block{Type: "hero", Data: json.RawMessage(`{"title":"x"}`)}
	if m.Rewrite(1, &h) {
		t.Error("a current block was rewritten")
	}
}

func TestDeprecatedBlockField(t *testing.T) {
	logs := captureMsgs(t)
	m := New()
	m.DeprecatedField("hero", "heading", "title", "0.2.0")
	if err := m.checkDeprecations(); err != nil {
		t.Fatal(err)
	}
	b := Block{Type: "hero", Data: json.RawMessage(`{"heading":"Big","lead":"L"}`)}
	if err := m.Validate("default", []Block{b}); err != nil {
		t.Errorf("Validate = %v", err)
	}
	vs, err := m.Views([]Block{b}, ViewOptions{SiteID: 1})
	if err != nil || vs[0].Data["title"] != "Big" || vs[0].Data["heading"] != nil {
		t.Fatalf("views = %+v (%v)", vs, err)
	}
	if !m.Rewrite(1, &b) || string(b.Data) != `{"lead":"L","title":"Big"}` {
		t.Errorf("Rewrite = %s", b.Data)
	}
	if n := logs.count(`block field "heading" of "hero" is deprecated since 0.2.0, use "title"`); n != 1 {
		t.Errorf("logged %d times (%v)", n, logs.msgs)
	}
}

func TestDeprecationMisuse(t *testing.T) {
	for name, c := range map[string]struct {
		set  func(m *Module)
		want string
	}{
		"old still defined":   {func(m *Module) { m.DeprecatedType("hero", "paragraph", "0.2.0") }, `deprecated block type "hero" is still defined`},
		"unknown replacement": {func(m *Module) { m.DeprecatedType("banner", "nope", "0.2.0") }, `deprecated block type "banner": replacement "nope" is not defined`},
		"twice": {func(m *Module) {
			m.DeprecatedType("banner", "hero", "0.2.0")
			m.DeprecatedType("banner", "hero", "0.2.0")
		}, `block type "banner" deprecated twice`},
		"no since":              {func(m *Module) { m.DeprecatedType("banner", "hero", "") }, `deprecated block type "banner": since is required`},
		"field of unknown type": {func(m *Module) { m.DeprecatedField("nope", "a", "b", "0.2.0") }, `deprecated field "a" of block type "nope": the type is not defined`},
		"field same name":       {func(m *Module) { m.DeprecatedField("hero", "title", "title", "0.2.0") }, `deprecated field "title" of block type "hero": replacement is the same name`},
	} {
		m := New()
		c.set(m)
		if err := m.checkDeprecations(); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want %q", name, err, c.want)
		}
	}
}

// SchemasFor marks the types whose template gets data a prepare step reshaped: theme check does not check their
// field reads.
func TestSchemasForPrepared(t *testing.T) {
	m := New()
	prep := func(_ context.Context, d map[string]any) (map[string]any, error) { return d, nil }
	obj := []byte(`{"type":"object"}`)
	for _, d := range []Def{{Type: "plain", Schema: obj}, {Type: "prep", Schema: obj, Prepare: prep}} {
		if err := m.Define(d); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.Listable("pages.page"); err != nil {
		t.Fatal(err)
	}
	if err := m.DefineThemes([]module.ThemeBlockSet{{Theme: "th", Blocks: []module.ThemeBlockDef{
		{Type: "own", Schema: obj, Prepare: prep}, {Type: "ownplain", Schema: obj}}}}); err != nil {
		t.Fatal(err)
	}
	got := m.SchemasFor("th")
	for typ, want := range map[string]bool{"plain": false, "prep": true, "listing": true, "own": true, "ownplain": false} {
		if got[typ].Prepared != want {
			t.Errorf("%s: Prepared = %v, want %v", typ, got[typ].Prepared, want)
		}
	}
}
