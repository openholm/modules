package content

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"openholm.com/core/module"
)

// TestCollectionAddresses: the collection is a module.Addresser. Each entry's address is its type's Path by its draft
// slug, or what AdminPaths gives; a missing row has none; AddressBase is Path("").
func TestCollectionAddresses(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	var asked []string // the slugs AdminPaths was given, in one call
	if err := e.c.DefineType(TypeDef{
		Name: "test.nested", Fields: []byte(`{"type":"object","properties":{"title":{"type":"string"}}}`),
		Path: func(slug string) string { return "/n/" + slug },
		AdminPaths: func(_ context.Context, _ int64, es []Entry) []string {
			out := make([]string, len(es))
			for i, x := range es {
				asked = append(asked, x.Slug)
				if x.Slug == "deep" {
					out[i] = "/n/top/deep"
				}
			}
			return out
		},
	}); err != nil {
		t.Fatal(err)
	}

	doc, ok := e.coll().(module.Addresser)
	if !ok {
		t.Fatal("the collection is not a module.Addresser")
	}
	got := doc.Addresses(ctx, e.site.ID, []module.Entry{
		{ID: "a", Locale: "en", Slug: "home"}, {ID: "b", Locale: "uk", Slug: "about"}, {ID: "", Locale: "en", Status: "missing"},
	})
	if want := []string{"/", "/about", ""}; !slices.Equal(got, want) {
		t.Errorf("test.doc addresses = %q, want %q", got, want)
	}
	if b := doc.AddressBase(); b != "/" {
		t.Errorf("test.doc base = %q, want /", b)
	}

	nested := e.c.Collection("test.nested").(module.Addresser)
	got = nested.Addresses(ctx, e.site.ID, []module.Entry{{ID: "x", Locale: "en", Slug: "deep"}, {ID: "y", Locale: "en", Slug: "flat"}})
	if want := []string{"/n/top/deep", "/n/flat"}; !slices.Equal(got, want) {
		t.Errorf("test.nested addresses = %q, want %q", got, want)
	}
	if strings.Join(asked, ",") != "deep,flat" {
		t.Errorf("AdminPaths asked %q, want one call with both rows", asked)
	}
	if b := nested.AddressBase(); b != "/n/" {
		t.Errorf("test.nested base = %q, want /n/", b)
	}
}

// TestTypeCheck: a type's Check refuses a create and an update (422, nothing stored) with the errors it gives; it
// gets the entry's document ("" on create) and the fields as stored.
func TestTypeCheck(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	var docs []string
	if err := e.c.DefineType(TypeDef{
		Name: "test.checked", Fields: []byte(`{"type":"object","properties":{"title":{"type":"string"}}}`),
		Check: func(_ context.Context, siteID int64, doc string, fields json.RawMessage) []module.FieldError {
			docs = append(docs, doc)
			if siteID == e.site.ID && strings.Contains(string(fields), `"Taken"`) {
				return []module.FieldError{{Pointer: "/fields/title", Message: "taken by another"}}
			}
			return nil
		},
	}); err != nil {
		t.Fatal(err)
	}
	coll := e.c.Collection("test.checked")
	in := module.SaveInput{SiteID: e.site.ID, Locale: "en", Slug: "one", By: 7, Fields: json.RawMessage(`{"title":"Taken"}`)}
	if _, err := coll.Create(ctx, in); pointers(t, err)["/fields/title"] != "taken by another" {
		t.Errorf("create = %v, want the check's error", err)
	}
	in.Fields = json.RawMessage(`{"title":"Free"}`)
	made, err := coll.Create(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	in.Fields, in.Version = json.RawMessage(`{"title":"Taken"}`), made.Version
	if _, err := coll.Update(ctx, made.ID, in); pointers(t, err)["/fields/title"] != "taken by another" {
		t.Errorf("update = %v, want the check's error", err)
	}
	if got, _ := coll.Get(ctx, e.site.ID, made.ID); got.Version != made.Version || got.Title != "Free" {
		t.Errorf("after a refused update = %+v, want it unchanged", got)
	}
	if want := []string{"", "", made.DocID}; !slices.Equal(docs, want) {
		t.Errorf("Check got documents %q, want %q", docs, want)
	}
}
