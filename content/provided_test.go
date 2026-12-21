package content

import (
	"testing"

	"openholm.com/core/module"
	"openholm.com/modules/blocks"
)

func TestProvidedTypes(t *testing.T) {
	m := New(blocks.New())
	if got := m.Provided(); len(got) != 0 {
		t.Fatalf("no types: %+v", got)
	}
	fields := `{"type":"object","properties":{"title":{"type":"string"}}}`
	if err := m.DefineType(TypeDef{Name: "pages.page", Fields: []byte(fields)}); err != nil {
		t.Fatal(err)
	}
	if err := m.DefineType(TypeDef{Name: "taxonomy.tag", Fields: []byte(fields)}); err != nil {
		t.Fatal(err)
	}

	var _ module.Provider = m
	got := m.Provided()
	if len(got) != 2 {
		t.Fatalf("got %d items: %+v", len(got), got)
	}
	p := got[0]
	if p.Kind != "content-type" || p.Name != "pages.page" || p.Owner != "pages" || p.Label != "pages.page" || string(p.Schema) != fields {
		t.Errorf("pages.page = %+v", p)
	}
	if got[1].Name != "taxonomy.tag" || got[1].Owner != "taxonomy" {
		t.Errorf("taxonomy.tag = %+v", got[1])
	}
}
