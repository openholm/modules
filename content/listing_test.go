package content

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

// Newest lists the live entries of a type in one language, newest publication first; a type with an address is
// one a listing block may show.
func TestNewestAndListable(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	clock := time.Date(2026, 11, 18, 10, 0, 0, 0, time.UTC)
	e.c.now = func() time.Time { return clock }
	put := func(slug, status, title string, at time.Duration) {
		t.Helper()
		clock = time.Date(2026, 11, 18, 10, 0, 0, 0, time.UTC).Add(at)
		in := e.input(slug, status)
		in.Fields = json.RawMessage(`{"title":"` + title + `"}`)
		if _, err := e.c.Put(ctx, in); err != nil {
			t.Fatal(err)
		}
	}
	put("a", "published", "A", 0)
	put("b", "draft", "B", time.Minute)
	put("c", "published", "C", 2*time.Hour)
	put("d", "published", "D", time.Hour)
	put("a", "published", "A again", 3*time.Hour) // a republish makes it the newest
	put("c", "draft", "C draft", 4*time.Hour)     // a draft edit changes nothing live
	got, err := e.c.Newest(ctx, e.site.ID, "test.doc", "en", 10)
	if err != nil {
		t.Fatal(err)
	}
	var titles []string
	for _, en := range got {
		title, _ := e.c.Describe(en)
		titles = append(titles, en.Slug+":"+title)
	}
	if want := []string{"a:A again", "c:C", "d:D"}; !equal(titles, want) {
		t.Errorf("newest = %v, want %v", titles, want)
	}
	if got, _ := e.c.Newest(ctx, e.site.ID, "test.doc", "en", 2); len(got) != 2 || got[1].Slug != "c" {
		t.Errorf("limit 2 = %v", got)
	}
	if got, _ := e.c.Newest(ctx, e.site.ID, "test.doc", "uk", 10); len(got) != 0 {
		t.Errorf("uk = %v", got)
	}
	if !e.c.Blocks().Known("listing") || !e.c.HasPath("test.doc") || e.c.HasPath("nope.doc") {
		t.Error("a type with an address is not listable")
	}
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// Describe reads the title and description fields a type names.
func TestDescribe(t *testing.T) {
	c := New(nil)
	if err := c.DefineType(TypeDef{Name: "x.card", Fields: []byte(`{"type":"object"}`), TitleField: "name", DescriptionField: "lead"}); err != nil {
		t.Fatal(err)
	}
	title, desc := c.Describe(Entry{Type: "x.card", Fields: json.RawMessage(`{"name":"N","lead":"L","title":"T"}`)})
	if title != "N" || desc != "L" {
		t.Errorf("Describe = %q %q", title, desc)
	}
	title, desc = c.Describe(Entry{Type: "x.card", Fields: json.RawMessage(`{"name":3}`)})
	if title != "" || desc != "" {
		t.Errorf("malformed = %q %q", title, desc)
	}
}

// Listed orders by the type's Sort when it has one, in one language, drafts left out, limit 0 = all.
func TestListedUsesTypeSort(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	rank := func(en Entry) int {
		var f struct{ Rank int }
		_ = json.Unmarshal(en.Fields, &f)
		return f.Rank
	}
	if err := e.c.DefineType(TypeDef{
		Name: "test.ranked", Fields: []byte(`{"type":"object"}`), Path: func(s string) string { return "/r/" + s },
		Sort: func(a, b Entry) int { return rank(a) - rank(b) },
	}); err != nil {
		t.Fatal(err)
	}
	put := func(slug, locale, status string, rank int) {
		t.Helper()
		in := e.input(slug, status)
		in.Type, in.Locale = "test.ranked", locale
		in.Fields = json.RawMessage(fmt.Sprintf(`{"title":%q,"rank":%d}`, slug, rank))
		if _, err := e.c.Put(ctx, in); err != nil {
			t.Fatal(err)
		}
	}
	put("c", "en", "published", 3)
	put("a", "en", "published", 1)
	put("hidden", "en", "draft", 0)
	put("b", "en", "published", 2)
	put("d", "en", "published", 4)
	put("uk-first", "uk", "published", 0)
	slugs := func(limit int, locale string) []string {
		t.Helper()
		got, err := e.c.Listed(ctx, e.site.ID, "test.ranked", locale, limit)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, en := range got {
			out = append(out, en.Slug)
		}
		return out
	}
	if got, want := slugs(0, "en"), []string{"a", "b", "c", "d"}; !equal(got, want) {
		t.Errorf("all = %v, want %v", got, want)
	}
	if got, want := slugs(2, "en"), []string{"a", "b"}; !equal(got, want) {
		t.Errorf("limit 2 = %v, want %v", got, want)
	}
	if got, want := slugs(-1, "en"), []string{"a", "b", "c", "d"}; !equal(got, want) {
		t.Errorf("limit -1 = %v, want %v", got, want)
	}
	if got, want := slugs(10, "uk"), []string{"uk-first"}; !equal(got, want) {
		t.Errorf("uk = %v, want %v", got, want)
	}
}

// Without a Sort, Listed is Newest: the newest publication first; limit 0 = all.
func TestListedDefaultNewest(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	clock := time.Date(2026, 11, 18, 10, 0, 0, 0, time.UTC)
	e.c.now = func() time.Time { return clock }
	for i, slug := range []string{"a", "b", "c"} {
		clock = time.Date(2026, 11, 18, 10+i, 0, 0, 0, time.UTC)
		if _, err := e.c.Put(ctx, e.input(slug, "published")); err != nil {
			t.Fatal(err)
		}
	}
	got, err := e.c.Listed(ctx, e.site.ID, "test.doc", "en", 0)
	if err != nil {
		t.Fatal(err)
	}
	var slugs []string
	for _, en := range got {
		slugs = append(slugs, en.Slug)
	}
	if want := []string{"c", "b", "a"}; !equal(slugs, want) {
		t.Errorf("listed = %v, want %v", slugs, want)
	}
	if got, _ := e.c.Listed(ctx, e.site.ID, "test.doc", "en", 2); len(got) != 2 || got[0].Slug != "c" || got[1].Slug != "b" {
		t.Errorf("limit 2 = %v", got)
	}
}
