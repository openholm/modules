package blocks

import (
	"encoding/json"
	"testing"

	"openholm.com/core/module"
)

func TestProvidedBlocks(t *testing.T) {
	m := New()
	if err := m.Define(Def{Type: "form", Label: "Form", Schema: []byte(`{"type":"object"}`), Owner: "forms"}); err != nil {
		t.Fatal(err)
	}
	if err := m.DefineThemes(themeSets()); err != nil {
		t.Fatal(err)
	}

	var _ module.Provider = m
	got := map[string]module.Provided{}
	for _, p := range m.Provided() {
		if p.Kind != "block" {
			t.Errorf("%s: kind %q, want block", p.Name, p.Kind)
		}
		got[p.Name] = p
	}
	for _, theme := range []string{"pricing", "faq"} {
		if _, ok := got[theme]; ok {
			t.Errorf("theme block %q is provided", theme)
		}
	}
	if p, ok := got["form"]; !ok || p.Owner != "forms" || p.Label != "Form" || string(p.Schema) != `{"type":"object"}` {
		t.Errorf("form = %+v", p)
	}
	for _, typ := range []string{"paragraph", "heading"} {
		p, ok := got[typ]
		if !ok || p.Owner != "blocks" {
			t.Errorf("%s = %+v, want owner blocks", typ, p)
		}
	}
	for _, p := range got {
		if !json.Valid(p.Schema) {
			t.Errorf("%s: schema is not JSON", p.Name)
		}
	}
	if len(got) < 3 {
		t.Errorf("got %d blocks", len(got))
	}
}
