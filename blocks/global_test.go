package blocks

import (
	"encoding/json"
	"testing"

	"openholm.com/core/module"
	"openholm.com/core/theme"
)

// globalModule is New with the reference block defined as the globals module defines it.
func globalModule(t *testing.T) *Module {
	t.Helper()
	m := New()
	if err := m.Define(Def{Type: GlobalType, Label: "Global block", Owner: "globals", Kind: module.BlockKindGlobal, Icon: "box",
		Schema: []byte(`{"type":"object","required":["doc"],"properties":{"doc":{"type":"string"}}}`)}); err != nil {
		t.Fatal(err)
	}
	return m
}

// ref is a reference block with id and anchor to global doc.
func ref(id, anchor, doc string) Block {
	return Block{ID: id, Type: GlobalType, Anchor: anchor, Data: json.RawMessage(`{"doc":"` + doc + `"}`)}
}

// globals answers ViewOptions.Global from a map of document ids.
func globals(by map[string][]Block) func(string) []Block {
	return func(doc string) []Block { return by[doc] }
}

func para(id, text string) Block {
	return Block{ID: id, Type: "paragraph", Data: json.RawMessage(`{"spans":[{"text":"` + text + `"}]}`)}
}

func TestGlobalExpands(t *testing.T) {
	m := globalModule(t)
	g := []Block{{ID: "gh0001", Type: "heading", Data: json.RawMessage(`{"level":2,"spans":[{"text":"H"}]}`)}, para("gp0001", "in")}
	bs := []Block{para("p00001", "a"), ref("r00001", "", "g"), para("p00002", "b")}
	vs, err := m.Views(bs, ViewOptions{Global: globals(map[string][]Block{"g": g})})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, v := range vs {
		got = append(got, v.ID+":"+v.Type)
	}
	want := "[p00001:paragraph r00001-gh0001:heading r00001-gp0001:paragraph p00002:paragraph]"
	if s := jsonish(got); s != want {
		t.Errorf("views = %s, want %s", s, want)
	}
}

func TestGlobalTwiceOnOnePage(t *testing.T) {
	m := globalModule(t)
	by := map[string][]Block{"g": {para("gp0001", "in")}}
	vs, err := m.Views([]Block{ref("r00001", "", "g"), ref("r00002", "", "g")}, ViewOptions{Global: globals(by)})
	if err != nil || len(vs) != 2 || vs[0].ID != "r00001-gp0001" || vs[1].ID != "r00002-gp0001" {
		t.Fatalf("views = %+v (%v), want one per reference with its own id", vs, err)
	}
}

// Ids stay unique on the page: two blocks of one type inside a global block (templates build DOM ids from .ID), and
// a block stored without an id gets its place.
func TestGlobalInnerIDsUnique(t *testing.T) {
	m := globalModule(t)
	by := map[string][]Block{"g": {para("gp0001", "a"), para("gp0002", "b"), {Type: "paragraph", Data: json.RawMessage(`{"spans":[]}`)}}}
	vs, err := m.Views([]Block{ref("r00001", "", "g")}, ViewOptions{Global: globals(by)})
	if err != nil || len(vs) != 3 || vs[0].ID != "r00001-gp0001" || vs[1].ID != "r00001-gp0002" || vs[2].ID != "r00001-2" {
		t.Fatalf("views = %+v (%v), want r00001-gp0001, r00001-gp0002, r00001-2", vs, err)
	}
}

func TestGlobalAnchor(t *testing.T) {
	m := globalModule(t)
	plain := []Block{para("gp0001", "a"), para("gp0002", "b")}
	own := []Block{{ID: "gp0001", Type: "paragraph", Anchor: "x", Data: json.RawMessage(`{"spans":[]}`)}, para("gp0002", "b")}
	vs, err := m.Views([]Block{ref("r00001", "offer", "plain")}, ViewOptions{Global: globals(map[string][]Block{"plain": plain})})
	if err != nil || len(vs) != 2 || vs[0].Anchor != "offer" || vs[1].Anchor != "" {
		t.Errorf("plain: views = %+v (%v), want the anchor on the first only", vs, err)
	}
	vs, err = m.Views([]Block{ref("r00001", "offer", "own")}, ViewOptions{Global: globals(map[string][]Block{"own": own})})
	if err != nil || len(vs) != 2 || vs[0].Anchor != "x" || vs[1].Anchor != "" {
		t.Errorf("own: views = %+v (%v), want the block's own anchor kept and no other", vs, err)
	}
}

func TestGlobalNested(t *testing.T) {
	m := globalModule(t)
	by := map[string][]Block{"g": {ref("gr0001", "", "h"), para("gp0001", "in")}, "h": {para("hp0001", "deep")}}
	vs, err := m.Views([]Block{ref("r00001", "", "g")}, ViewOptions{Global: globals(by)})
	if err != nil || len(vs) != 1 || vs[0].Type != "paragraph" || vs[0].ID != "r00001-gp0001" {
		t.Errorf("views = %+v (%v), want the nested reference left out", vs, err)
	}
}

func TestGlobalMissing(t *testing.T) {
	m := globalModule(t)
	bs := []Block{ref("r00001", "", "g"), para("p00001", "a")}
	for name, o := range map[string]ViewOptions{"no option": {}, "no blocks": {Global: globals(nil)}} {
		vs, err := m.Views(bs, o)
		if err != nil || len(vs) != 1 || vs[0].ID != "p00001" {
			t.Errorf("%s: views = %+v (%v), want the page block only", name, vs, err)
		}
	}
	bad := Block{ID: "r00001", Type: GlobalType, Data: json.RawMessage(`{"doc":1}`)}
	if vs, err := m.Views([]Block{bad}, ViewOptions{Global: globals(nil)}); err != nil || len(vs) != 0 {
		t.Errorf("bad data: views = %+v (%v), want none and no error", vs, err)
	}
}

// Inside a global block the page's rules hold: a block of another theme or one the theme does not render is left
// out, media resolve and the first picture is the page's main image in place.
func TestGlobalRules(t *testing.T) {
	m := globalModule(t)
	if err := m.DefineThemes([]module.ThemeBlockSet{{Theme: "other", Blocks: []module.ThemeBlockDef{{Type: "other-box", Label: "Box", Schema: []byte(`{"type":"object"}`)}}}}); err != nil {
		t.Fatal(err)
	}
	m.supports = map[string]*theme.Supports{"s": {Blocks: map[string]theme.FieldList{"paragraph": {All: true}, "image": {All: true}}}}
	f := &fakeMedia{}
	g := []Block{
		{ID: "gb0001", Type: "other-box", Data: json.RawMessage(`{}`)},
		{ID: "gh0001", Type: "hero", Data: json.RawMessage(`{"title":"T"}`)},
		blk("image", "", `{"image":`+mv("0b0b0b0b0b0b", "Img")+`}`),
		para("gp0001", "in"),
	}
	vs, err := m.Views([]Block{ref("r00001", "", "g")}, ViewOptions{Theme: "s", Media: f.resolve, LCP: true, Global: globals(map[string][]Block{"g": g})})
	if err != nil || len(vs) != 2 || vs[0].Type != "image" || vs[1].Type != "paragraph" {
		t.Fatalf("views = %+v (%v), want image and paragraph", vs, err)
	}
	if r, _ := vs[0].Data["image"].(*module.MediaRef); r == nil || !r.LCP {
		t.Errorf("image = %#v, want resolved and the page's main image", vs[0].Data["image"])
	}
}

// In a preview the blocks of a global block are wrapped (they carry the reference's id) but their data has no field
// marks: their fields are edited in the global block, not on the page.
func TestGlobalPreviewNoMarks(t *testing.T) {
	m := globalModule(t)
	g := []Block{{ID: "gh0001", Type: "hero", Data: json.RawMessage(`{"title":"T","action":{"label":"Go","href":"/x"}}`)}}
	bs := []Block{{ID: "h00001", Type: "hero", Data: json.RawMessage(`{"title":"P","action":{"label":"Go","href":"/x"}}`)}, ref("r00001", "", "g")}
	vs, err := m.Views(bs, ViewOptions{Preview: true, Global: globals(map[string][]Block{"g": g})})
	if err != nil || len(vs) != 2 {
		t.Fatalf("views = %+v (%v)", vs, err)
	}
	if !vs[1].Preview || vs[1].ID != "r00001-gh0001" {
		t.Errorf("inner = %+v, want a preview view with the reference's id", vs[1])
	}
	if _, ok := vs[1].Data["action"].(map[string]any)["openholm:path"]; ok {
		t.Errorf("inner data marked: %v", vs[1].Data)
	}
	if _, ok := vs[0].Data["action"].(map[string]any)["openholm:path"]; !ok {
		t.Errorf("page data not marked: %v", vs[0].Data)
	}
}

func TestGlobalNeverUnsupported(t *testing.T) {
	m := globalModule(t)
	m.supports = onlyParagraph()
	if m.Unsupported("s", ref("r00001", "", "g")) {
		t.Error("the reference block is unsupported")
	}
	if s := m.SchemasFor("s")[GlobalType]; s.Kind != module.BlockKindGlobal {
		t.Errorf("schema kind = %q, want global", s.Kind)
	}
}

func jsonish(v any) string {
	out := "["
	for i, s := range v.([]string) {
		if i > 0 {
			out += " "
		}
		out += s
	}
	return out + "]"
}
