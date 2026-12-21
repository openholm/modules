package blocks

import (
	"reflect"
	"strings"
	"testing"
)

// sv builds a view of type typ with a marker id, for the grouping tests. A section gets a title: an empty one
// starts no group (see TestEmptySectionStartsNoGroup).
func sv(typ, id string) View {
	v := View{Type: typ, ID: id}
	if typ == "section" {
		v.Data = map[string]any{"title": id}
	}
	return v
}

// shape renders groups as "head[id,id]" with "-" for a missing head, so a table can compare them.
func shape(gs []SectionGroup) []string {
	out := []string{}
	for _, g := range gs {
		var ids []string
		for _, b := range g.Blocks {
			ids = append(ids, b.ID)
		}
		head := "-"
		if g.Head != nil {
			head = g.Head.ID
		}
		out = append(out, head+"["+strings.Join(ids, ",")+"]")
	}
	return out
}

func TestGroupSections(t *testing.T) {
	tests := []struct {
		name string
		in   []View
		want []string
	}{
		{"empty", nil, []string{}},
		{"blocks only", []View{sv("paragraph", "a"), sv("image", "b")}, []string{"-[a,b]"}},
		{"hero alone", []View{sv("hero", "h")}, []string{"-[h]"}},
		{"hero then headless story", []View{sv("hero", "h"), sv("paragraph", "p"), sv("image", "i")}, []string{"-[h]", "-[p,i]"}},
		{"section with nothing after it", []View{sv("section", "s")}, []string{"s[]"}},
		{"two heroes", []View{sv("hero", "h1"), sv("hero", "h2")}, []string{"-[h1]", "-[h2]"}},
		{"blocks before the first section", []View{sv("paragraph", "a"), sv("section", "s"), sv("cards", "c")}, []string{"-[a]", "s[c]"}},
		{"sections in a row", []View{sv("section", "s1"), sv("section", "s2"), sv("stats", "x")}, []string{"s1[]", "s2[x]"}},
		{"hero flushes a section", []View{sv("section", "s"), sv("paragraph", "p"), sv("hero", "h"), sv("paragraph", "q")},
			[]string{"s[p]", "-[h]", "-[q]"}},
		{"order preserved", []View{sv("hero", "h"), sv("paragraph", "a"), sv("section", "s1"), sv("cards", "b"), sv("stats", "c"),
			sv("section", "s2"), sv("hero", "h2"), sv("button", "d")},
			[]string{"-[h]", "-[a]", "s1[b,c]", "s2[]", "-[h2]", "-[d]"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := shape(GroupSections(tc.in)); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("groups = %v, want %v", got, tc.want)
			}
		})
	}
}

// The head is the section view itself, not a copy of another block, and the input is left as it was.
func TestGroupSectionsHeadIsTheView(t *testing.T) {
	in := []View{sv("section", "s"), sv("paragraph", "p")}
	gs := GroupSections(in)
	if len(gs) != 1 || gs[0].Head == nil || gs[0].Head.ID != "s" || len(gs[0].Blocks) != 1 || gs[0].Blocks[0].ID != "p" {
		t.Fatalf("groups = %+v", gs)
	}
	if in[0].ID != "s" || in[1].ID != "p" || len(in) != 2 {
		t.Errorf("input changed: %+v", in)
	}
}

// sectionGroups is a template func; a template ranges over the groups.
func TestSectionGroupsTemplateFunc(t *testing.T) {
	m := New()
	f, ok := m.textFuncs()["sectionGroups"]
	if !ok {
		t.Fatal("sectionGroups is not a template func")
	}
	fn, ok := f.(func([]View) []SectionGroup)
	if !ok {
		t.Fatalf("sectionGroups has type %T", f)
	}
	if got := shape(fn([]View{sv("section", "s"), sv("paragraph", "p")})); !reflect.DeepEqual(got, []string{"s[p]"}) {
		t.Errorf("groups = %v", got)
	}
}

// A listing card carries the entry's decoded fields, so a theme can show status or stack on it.
func TestListingCardsCarryFields(t *testing.T) {
	m := New()
	if err := m.Listable("pages.page"); err != nil {
		t.Fatal(err)
	}
	list := func(string, int) []ListItem {
		return []ListItem{{Title: "One", URL: "/one", Fields: map[string]any{"status": "live", "stack": []any{"go"}}}, {Title: "Two", URL: "/two"}}
	}
	vs, err := m.Views([]Block{blk("listing", "", `{"type":"pages.page"}`)}, ViewOptions{List: list})
	if err != nil {
		t.Fatal(err)
	}
	cards, _ := vs[0].Data["items"].([]ListCard)
	if len(cards) != 2 || cards[0].Fields["status"] != "live" || !reflect.DeepEqual(cards[0].Fields["stack"], []any{"go"}) || cards[1].Fields != nil {
		t.Errorf("cards = %+v", cards)
	}
}

// An empty section starts no group: the blocks around it stay together.
func TestEmptySectionStartsNoGroup(t *testing.T) {
	empty := View{Type: "section", ID: "e", Data: map[string]any{}}
	got := shape(GroupSections([]View{sv("paragraph", "a"), empty, sv("paragraph", "b")}))
	if want := []string{"-[a,b]"}; !reflect.DeepEqual(got, want) {
		t.Errorf("groups = %v, want %v", got, want)
	}
	// Blank strings and a link with blank label and href count as empty; any filled field does not.
	blank := View{Type: "section", ID: "b", Data: map[string]any{"eyebrow": "", "title": "", "lead": "", "link": map[string]any{"label": "", "href": ""}}}
	if !blank.EmptySection() {
		t.Error("blank section is not empty")
	}
	for _, d := range []map[string]any{{"eyebrow": "E"}, {"title": "T"}, {"lead": "L"}, {"link": map[string]any{"href": "/x"}}, {"link": map[string]any{"label": "Go"}}} {
		if (View{Type: "section", Data: d}).EmptySection() {
			t.Errorf("%v reported empty", d)
		}
	}
	if got := shape(GroupSections([]View{{Type: "section", ID: "s", Data: map[string]any{"title": "T"}}, sv("paragraph", "p")})); !reflect.DeepEqual(got, []string{"s[p]"}) {
		t.Errorf("filled section groups = %v", got)
	}
}
