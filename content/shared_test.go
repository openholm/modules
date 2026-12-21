package content

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"testing"

	"openholm.com/core/module"
	"openholm.com/core/site"
)

const sharedType = "test.shared"

// sharedTypeDef is "test.shared": title, cat shared by every language, tags per language. The nested mark is not a
// top-level property and does not count.
var sharedTypeDef = TypeDef{
	Name: sharedType,
	Fields: []byte(`{"type":"object","properties":{
		"title":{"type":"string"},
		"cat":{"type":"string","x-openholm-shared":true},
		"tags":{"type":"array","items":{"type":"string"}},
		"box":{"type":"object","properties":{"inner":{"type":"string","x-openholm-shared":true}}}}}`),
	Path: func(slug string) string { return "/s/" + slug },
}

// sharedReqTypeDef is "test.sharedreq": title and a required shared cat.
var sharedReqTypeDef = TypeDef{
	Name: "test.sharedreq",
	Fields: []byte(`{"type":"object","properties":{
		"title":{"type":"string"},
		"cat":{"type":"string","x-openholm-shared":true}},"required":["cat"]}`),
	Path: func(slug string) string { return "/r/" + slug },
}

// newSharedEnv is newEnv on a second site whose default language is uk, with en as a translation language.
func newSharedEnv(t *testing.T) env {
	t.Helper()
	e := newEnv(t)
	s, err := e.app.Sites().Create(context.Background(),
		site.CreateInput{Name: "S", Host: "s.localhost", DefaultLocale: "uk", Theme: "t"})
	if err != nil {
		t.Fatal(err)
	}
	e.site, e.host = s, "s.localhost"
	e.addLocale(t, "en")
	return e
}

func (e env) sc() module.Collection { return e.c.Collection(sharedType) }

// sharedCreate creates the uk (default) row of a test.shared document with fields.
func (e env) sharedCreate(t *testing.T, slug, fields string) module.Entry {
	t.Helper()
	got, err := e.sc().Create(context.Background(), module.SaveInput{
		SiteID: e.site.ID, Locale: "uk", Slug: slug, By: 7, Fields: json.RawMessage(fields), Blocks: json.RawMessage(`[]`)})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func (e env) sharedUpdate(en module.Entry, fields string) (module.Entry, error) {
	return e.sc().Update(context.Background(), en.ID, module.SaveInput{
		SiteID: e.site.ID, Locale: en.Locale, Slug: en.Slug, By: 7, Version: en.Version,
		Fields: json.RawMessage(fields), Blocks: json.RawMessage(`[]`)})
}

func (e env) sharedPublish(t *testing.T, en module.Entry) module.Entry {
	t.Helper()
	got, err := e.sc().Publish(context.Background(), e.site.ID, en.ID, en.Version, "", 7)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func (e env) sharedTranslate(t *testing.T, src module.Entry, locale string) module.Entry {
	t.Helper()
	got, err := e.sc().Translate(context.Background(), e.site.ID, src.ID, locale, TranslateCopy, 7)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func (e env) sharedGet(t *testing.T, id string) module.Entry {
	t.Helper()
	got, err := e.sc().Get(context.Background(), e.site.ID, id)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// storeFields writes the stored draft and live fields of entry id directly, bypassing the shared rule.
func (e env) storeFields(t *testing.T, id, fields string) {
	t.Helper()
	if _, err := e.c.db.ExecContext(context.Background(),
		`UPDATE content_entries SET fields = ?, published_fields = CASE WHEN published_slug IS NULL THEN NULL ELSE ? END
		 WHERE id = ?`, fields, fields, id); err != nil {
		t.Fatal(err)
	}
}

// storedFields reads the stored draft fields of entry id.
func (e env) storedFields(t *testing.T, id string) map[string]any {
	t.Helper()
	var raw string
	if err := e.c.db.QueryRowContext(context.Background(), `SELECT fields FROM content_entries WHERE id = ?`, id).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	return fieldMap(t, json.RawMessage(raw))
}

func fieldMap(t *testing.T, raw json.RawMessage) map[string]any {
	t.Helper()
	var f map[string]any
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatalf("fields %s: %v", raw, err)
	}
	return f
}

// sharedPair makes a uk document live with cat A and its en translation live with tags [e]; the en row's stored
// fields then say cat Z, which must never be read.
func (e env) sharedPair(t *testing.T) (uk, en module.Entry) {
	t.Helper()
	uk = e.sharedPublish(t, e.sharedCreate(t, "post", `{"title":"Допис","cat":"A","tags":["u"]}`))
	en = e.sharedTranslate(t, uk, "en")
	en, err := e.sharedUpdate(en, `{"title":"Post","tags":["e"]}`)
	if err != nil {
		t.Fatal(err)
	}
	en = e.sharedPublish(t, en)
	e.storeFields(t, en.ID, `{"title":"Post","cat":"Z","tags":["e"]}`)
	return uk, e.sharedGet(t, en.ID)
}

func TestSharedFields(t *testing.T) {
	e := newEnv(t)
	if got := e.c.SharedFields(sharedType); !slices.Equal(got, []string{"cat"}) {
		t.Errorf("SharedFields = %v, want [cat]", got)
	}
	if got := e.c.SharedFields("test.doc"); len(got) != 0 {
		t.Errorf("SharedFields(test.doc) = %v, want none", got)
	}
}

func TestSharedLiveOverlay(t *testing.T) {
	e := newSharedEnv(t)
	ctx := context.Background()
	_, en := e.sharedPair(t)

	got, err := e.c.Published(ctx, e.site.ID, sharedType, "en", "post")
	if err != nil {
		t.Fatal(err)
	}
	f := fieldMap(t, got.Fields)
	if f["cat"] != "A" || !reflect.DeepEqual(f["tags"], []any{"e"}) || f["title"] != "Post" {
		t.Errorf("Published(en) fields = %v, want cat A from uk, tags and title of en", f)
	}
	ukLive, err := e.c.Published(ctx, e.site.ID, sharedType, "uk", "post")
	if err != nil {
		t.Fatal(err)
	}
	if f := fieldMap(t, ukLive.Fields); f["cat"] != "A" || !reflect.DeepEqual(f["tags"], []any{"u"}) {
		t.Errorf("Published(uk) fields = %v, want its own", f)
	}

	// Every other live read gives the same.
	reads := map[string]func() ([]Entry, error){
		"Translations": func() ([]Entry, error) { return e.c.Translations(ctx, e.site.ID, sharedType, en.DocID) },
		"Live":         func() ([]Entry, error) { return e.c.Live(ctx, e.site.ID, sharedType) },
		"Newest":       func() ([]Entry, error) { return e.c.Newest(ctx, e.site.ID, sharedType, "en", 10) },
		"Listed":       func() ([]Entry, error) { return e.c.Listed(ctx, e.site.ID, sharedType, "en", 0) },
		"PublishedDoc": func() ([]Entry, error) {
			d, err := e.c.PublishedDoc(ctx, e.site.ID, sharedType, en.DocID, "en")
			return []Entry{d}, err
		},
	}
	for name, read := range reads {
		rows, err := read()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		n := 0
		for _, r := range rows {
			if r.Locale != "en" {
				continue
			}
			n++
			if f := fieldMap(t, r.Fields); f["cat"] != "A" || !reflect.DeepEqual(f["tags"], []any{"e"}) {
				t.Errorf("%s en fields = %v, want cat A, tags [e]", name, f)
			}
		}
		if n != 1 {
			t.Errorf("%s: %d en rows, want 1", name, n)
		}
	}
}

func TestSharedDraftOverlay(t *testing.T) {
	e := newSharedEnv(t)
	ctx := context.Background()
	uk, en := e.sharedPair(t)
	if _, err := e.sharedUpdate(uk, `{"title":"Допис","cat":"B","tags":["u"]}`); err != nil {
		t.Fatal(err)
	}

	got := e.sharedGet(t, en.ID)
	if f := fieldMap(t, got.Fields); f["cat"] != "B" || !reflect.DeepEqual(f["tags"], []any{"e"}) {
		t.Errorf("Get(en) draft fields = %v, want cat B (uk draft)", f)
	}
	if got.Live == nil {
		t.Fatal("Get(en) has no live copy")
	}
	if f := fieldMap(t, got.Live.Fields); f["cat"] != "A" {
		t.Errorf("Get(en) live fields = %v, want cat A (uk live)", f)
	}

	list, err := e.sc().List(ctx, e.site.ID, "en")
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Live == nil {
		t.Fatalf("List(en) = %+v", list)
	}
	if f := fieldMap(t, list[0].Fields); f["cat"] != "B" {
		t.Errorf("List(en) draft fields = %v, want cat B", f)
	}
	if f := fieldMap(t, list[0].Live.Fields); f["cat"] != "A" {
		t.Errorf("List(en) live fields = %v, want cat A", f)
	}

	// The preview renders what the admin hands it: Get's entry.
	d, err := Draft(sharedType, got)
	if err != nil {
		t.Fatal(err)
	}
	if f := fieldMap(t, d.Fields); f["cat"] != "B" {
		t.Errorf("Draft(en) fields = %v, want cat B", f)
	}

	// Default-language rows are never touched.
	if f := fieldMap(t, e.sharedGet(t, uk.ID).Fields); f["cat"] != "B" || !reflect.DeepEqual(f["tags"], []any{"u"}) {
		t.Errorf("Get(uk) fields = %v", f)
	}
}

// RF1: a default-language row that is not live (unpublished, or trashed) leaves the shared fields of the other
// languages' live copies empty, never its draft.
func TestSharedSourceUnpublished(t *testing.T) {
	cases := map[string]func(e env, uk module.Entry) error{
		"unpublished": func(e env, uk module.Entry) error {
			_, err := e.sc().Unpublish(context.Background(), e.site.ID, uk.ID, uk.Version, 7)
			return err
		},
		"trashed": func(e env, uk module.Entry) error {
			_, err := e.sc().Delete(context.Background(), e.site.ID, uk.ID, uk.Version, 7)
			return err
		},
	}
	for name, gone := range cases {
		t.Run(name, func(t *testing.T) {
			e := newSharedEnv(t)
			ctx := context.Background()
			uk, en := e.sharedPair(t)
			if err := gone(e, e.sharedGet(t, uk.ID)); err != nil {
				t.Fatal(err)
			}
			got, err := e.c.Published(ctx, e.site.ID, sharedType, "en", "post")
			if err != nil {
				t.Fatal(err)
			}
			f := fieldMap(t, got.Fields)
			if _, has := f["cat"]; has || f["title"] != "Post" {
				t.Errorf("Published(en) fields = %v, want no cat", f)
			}
			live, err := e.c.Live(ctx, e.site.ID, sharedType)
			if err != nil {
				t.Fatal(err)
			}
			for _, r := range live {
				if _, has := fieldMap(t, r.Fields)["cat"]; has {
					t.Errorf("Live %s fields = %s, want no cat", r.Locale, r.Fields)
				}
			}
			g := e.sharedGet(t, en.ID)
			if _, has := fieldMap(t, g.Live.Fields)["cat"]; has {
				t.Errorf("Get(en) live fields = %s, want no cat", g.Live.Fields)
			}
			// The draft follows the uk draft while the row exists; a trashed row has none.
			_, has := fieldMap(t, g.Fields)["cat"]
			if want := name == "unpublished"; has != want {
				t.Errorf("Get(en) draft fields = %s, cat present %v, want %v", g.Fields, has, want)
			}
		})
	}
}

// RF2: a whole-entry resend of a translation (shared values as read) passes and stores no shared value; a changed
// shared value is refused naming the default language, and nothing is stored.
func TestSharedUpdateRule(t *testing.T) {
	e := newSharedEnv(t)
	uk := e.sharedCreate(t, "post", `{"title":"Допис","cat":"A","tags":["u"]}`)
	en := e.sharedTranslate(t, uk, "en")
	en = e.sharedGet(t, en.ID)
	if f := fieldMap(t, en.Fields); f["cat"] != "A" {
		t.Fatalf("Get(en) fields = %v, want cat A", f)
	}

	// Same value, other key order and spacing.
	got, err := e.sharedUpdate(en, `{ "tags":["e"], "cat" : "A", "title":"Post"}`)
	if err != nil {
		t.Fatalf("resend with the shared value: %v", err)
	}
	if f := e.storedFields(t, en.ID); f["title"] != "Post" || f["cat"] != nil {
		t.Errorf("stored en fields = %v, want title Post and no cat", f)
	}
	if f := fieldMap(t, got.Fields); f["cat"] != "A" {
		t.Errorf("returned en fields = %v, want cat A", f)
	}

	before := e.storedFields(t, en.ID)
	_, err = e.sharedUpdate(got, `{"title":"Other","cat":"X","tags":["e"]}`)
	p := pointers(t, err)
	if p["/fields/cat"] != "edited in uk" || len(p) != 1 {
		t.Errorf("errors = %v, want /fields/cat: edited in uk", p)
	}
	if after := e.sharedGet(t, en.ID); after.Version != got.Version {
		t.Errorf("en version moved: %s → %s", got.Version, after.Version)
	}
	if after := e.storedFields(t, en.ID); !reflect.DeepEqual(after, before) {
		t.Errorf("stored en fields = %v, want unchanged %v", after, before)
	}

	// The default language writes its shared fields as any other.
	if _, err := e.sharedUpdate(e.sharedGet(t, uk.ID), `{"title":"Допис","cat":"X"}`); err != nil {
		t.Fatalf("uk update: %v", err)
	}
	if f := e.storedFields(t, uk.ID); f["cat"] != "X" {
		t.Errorf("stored uk fields = %v, want cat X", f)
	}
}

func TestTranslateStripsShared(t *testing.T) {
	e := newSharedEnv(t)
	uk := e.sharedPublish(t, e.sharedCreate(t, "post", `{"title":"Допис","cat":"A","tags":["u"]}`))
	en := e.sharedTranslate(t, uk, "en")
	f := e.storedFields(t, en.ID)
	if _, has := f["cat"]; has || f["title"] != "Допис" || !reflect.DeepEqual(f["tags"], []any{"u"}) {
		t.Errorf("stored copy = %v, want title and tags, no cat", f)
	}
	if f := fieldMap(t, en.Fields); f["cat"] != "A" {
		t.Errorf("translated entry fields = %v, want cat A read from uk", f)
	}
}

func TestPublishedDoc(t *testing.T) {
	e := newSharedEnv(t)
	ctx := context.Background()
	uk := e.sharedPublish(t, e.sharedCreate(t, "post", `{"title":"Допис","cat":"A"}`))
	got, err := e.c.PublishedDoc(ctx, e.site.ID, sharedType, uk.DocID, "uk")
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != uk.ID || got.Slug != "post" || got.Locale != "uk" || fieldMap(t, got.Fields)["cat"] != "A" {
		t.Errorf("PublishedDoc(uk) = %+v", got)
	}
	en := e.sharedTranslate(t, uk, "en") // a draft: not live
	if _, err := e.c.PublishedDoc(ctx, e.site.ID, sharedType, uk.DocID, "en"); !errors.Is(err, ErrNotFound) {
		t.Errorf("PublishedDoc(en draft) err = %v, want ErrNotFound", err)
	}
	if _, err := e.c.PublishedDoc(ctx, e.site.ID, sharedType, "no-such-doc", "uk"); !errors.Is(err, ErrNotFound) {
		t.Errorf("PublishedDoc(missing doc) err = %v, want ErrNotFound", err)
	}
	e.sharedPublish(t, en)
	got, err = e.c.PublishedDoc(ctx, e.site.ID, sharedType, uk.DocID, "en")
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != en.ID || got.Locale != "en" || fieldMap(t, got.Fields)["cat"] != "A" {
		t.Errorf("PublishedDoc(en) = %+v", got)
	}
}

func TestSitemapPathDefault(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	if p, ok := e.c.SitemapPath(ctx, e.site.ID, "test.doc", Entry{Slug: "about"}); p != "/about" || !ok {
		t.Errorf("SitemapPath = %q, %v, want /about, true", p, ok)
	}
	m := New(nil)
	if err := m.DefineType(TypeDef{
		Name: "test.hooked", Fields: []byte(`{"type":"object"}`), Path: func(slug string) string { return "/h/" + slug },
		SitemapPath: func(_ context.Context, siteID int64, en Entry) (string, bool) {
			return "/nested/" + en.Slug, en.Slug != "hidden"
		},
	}); err != nil {
		t.Fatal(err)
	}
	if p, ok := m.SitemapPath(ctx, 1, "test.hooked", Entry{Slug: "x"}); p != "/nested/x" || !ok {
		t.Errorf("hooked SitemapPath = %q, %v", p, ok)
	}
	if _, ok := m.SitemapPath(ctx, 1, "test.hooked", Entry{Slug: "hidden"}); ok {
		t.Error("hooked SitemapPath(hidden) ok, want false")
	}
}

func TestRefFieldSchema(t *testing.T) {
	one := RefField(RefOpts{Types: []string{"blog.author"}, Max: 1})
	if want := `{"type":"string","maxLength":64,"x-openholm-widget":"ref","x-openholm-ref":{"types":["blog.author"],"max":1}}`; one != want {
		t.Errorf("one = %s\nwant  %s", one, want)
	}
	many := RefField(RefOpts{Types: []string{"blog.post", "pages.page"}, Max: 3, Title: "Related"})
	if want := `{"type":"array","title":"Related","maxItems":3,"items":{"type":"string","maxLength":64},"uniqueItems":true,` +
		`"x-openholm-widget":"ref","x-openholm-ref":{"types":["blog.post","pages.page"],"max":3}}`; many != want {
		t.Errorf("many = %s\nwant   %s", many, want)
	}
	m := New(nil)
	if err := m.DefineType(TypeDef{Name: "test.refs",
		Fields: []byte(`{"type":"object","properties":{"author":` + one + `,"related":` + many + `}}`)}); err != nil {
		t.Fatal(err)
	}
	s, _ := m.schema("test.refs")
	long := "0193a5b2-7c1d-7e2f-8a3b-4c5d6e7f8091-0193a5b2-7c1d-7e2f-8a3b-4c5d6e7f8091"
	for doc, ok := range map[string]bool{
		`{"author":"0193a5b2-7c1d-7e2f-8a3b-4c5d6e7f8091"}`: true,
		`{"author":12}`:                 false,
		`{"author":"` + long + `"}`:     false,
		`{"related":["a","b","c"]}`:     true,
		`{"related":["a","b","c","d"]}`: false,
		`{"related":["a","a"]}`:         false,
		`{"related":"a"}`:               false,
		`{"author":"a","related":["0193a5b2-7c1d-7e2f-8a3b-4c5d6e7f8091"]}`: true,
	} {
		var v any
		if err := json.Unmarshal([]byte(doc), &v); err != nil {
			t.Fatal(err)
		}
		if err := s.Validate(v); (err == nil) != ok {
			t.Errorf("validate %s: err = %v, want ok %v", doc, err, ok)
		}
	}
}

// Q2: the schema check of a translation (Get's issues, publish) sees the default-language draft's shared values,
// so a required shared field blocks it only while the default language lacks it.
func TestSharedRequiredChecksDefaultDraft(t *testing.T) {
	e := newSharedEnv(t)
	ctx := context.Background()
	coll := e.c.Collection(sharedReqTypeDef.Name)
	create := func(slug, fields string) module.Entry {
		t.Helper()
		got, err := coll.Create(ctx, module.SaveInput{SiteID: e.site.ID, Locale: "uk", Slug: slug, By: 7,
			Fields: json.RawMessage(fields), Blocks: json.RawMessage(`[]`)})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	translate := func(src module.Entry) module.Entry {
		t.Helper()
		got, err := coll.Translate(ctx, e.site.ID, src.ID, "en", TranslateCopy, 7)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}

	// uk has the value: the en translation stores none, has no issues and publishes.
	uk := create("with", `{"title":"Т","cat":"A"}`)
	en := translate(uk)
	if f := e.storedFields(t, en.ID); f["cat"] != nil {
		t.Fatalf("stored en fields = %v, want no cat", f)
	}
	if len(en.Issues) != 0 {
		t.Errorf("en issues = %+v, want none", en.Issues)
	}
	pub, err := coll.Publish(ctx, e.site.ID, en.ID, en.Version, "", 7)
	if err != nil {
		t.Fatalf("publish en: %v", err)
	}
	if pub.Live == nil {
		t.Error("en not live")
	}

	// uk lacks it: the translation shows the same issue as uk and its publish is refused with it.
	uk2 := create("without", `{"title":"Т"}`)
	en2 := translate(uk2)
	if len(uk2.Issues) == 0 || !reflect.DeepEqual(en2.Issues, uk2.Issues) {
		t.Errorf("en issues = %+v, want uk's %+v", en2.Issues, uk2.Issues)
	}
	_, err = coll.Publish(ctx, e.site.ID, en2.ID, en2.Version, "", 7)
	if p := pointers(t, err); p["/fields"] != "Cat: required" || len(p) != 1 {
		t.Errorf("publish en errors = %v, want /fields: Cat: required", p)
	}

	// Once uk's draft has it, the translation publishes, even before uk does.
	if _, err := coll.Update(ctx, uk2.ID, module.SaveInput{SiteID: e.site.ID, Locale: "uk", Slug: "without", By: 7,
		Version: uk2.Version, Fields: json.RawMessage(`{"title":"Т","cat":"B"}`), Blocks: json.RawMessage(`[]`)}); err != nil {
		t.Fatal(err)
	}
	en2, err = coll.Get(ctx, e.site.ID, en2.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(en2.Issues) != 0 {
		t.Errorf("en issues after uk edit = %+v, want none", en2.Issues)
	}
	if _, err := coll.Publish(ctx, e.site.ID, en2.ID, en2.Version, "", 7); err != nil {
		t.Errorf("publish en after uk edit: %v", err)
	}
}
