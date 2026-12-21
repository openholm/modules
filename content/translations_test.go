package content

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"openholm.com/core/db"
	"openholm.com/core/module"
	"openholm.com/modules/blocks"
)

func (e env) addLocale(t *testing.T, code string) {
	t.Helper()
	if err := e.app.AddLocale(context.Background(), e.site.ID, code); err != nil {
		t.Fatal(err)
	}
}

func (e env) translate(t *testing.T, en module.Entry, locale, mode string) module.Entry {
	t.Helper()
	got, err := e.coll().Translate(context.Background(), e.site.ID, en.ID, locale, mode, 9)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func (e env) get(t *testing.T, id string) module.Entry {
	t.Helper()
	got, err := e.coll().Get(context.Background(), e.site.ID, id)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func typedBlocks(t *testing.T, raw json.RawMessage) []blocks.Block {
	t.Helper()
	var bs []blocks.Block
	if err := json.Unmarshal(raw, &bs); err != nil {
		t.Fatalf("blocks %s: %v", raw, err)
	}
	return bs
}

func TestCreateOnlyDefaultLocale(t *testing.T) {
	e := newEnv(t)
	e.addLocale(t, "uk")
	in := e.save("pro-mene", "[]")
	in.Locale = "uk"
	_, err := e.coll().Create(context.Background(), in)
	if p := pointers(t, err); p["/locale"] == "" {
		t.Errorf("errors = %v, want /locale", p)
	}
	if list, _ := e.coll().List(context.Background(), e.site.ID, "uk"); len(list) != 0 {
		t.Errorf("uk list = %+v, want nothing stored", list)
	}
	if en := e.create(t, "about"); en.Locale != "en" || en.SourceLocale != "" {
		t.Errorf("en entry = %+v", en)
	}
}

func TestTranslateCopyAndEmpty(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.addLocale(t, "uk")
	e.addLocale(t, "de")
	en := e.publish(t, e.create(t, "about"), 7, "")
	en = e.edit(t, en, 7, "about-draft", "Draft title") // the copy takes the live copy, not this

	uk := e.translate(t, en, "uk", "copy")
	if uk.Locale != "uk" || uk.DocID != en.DocID || uk.ID == en.ID || uk.Status != "draft" || uk.Live != nil {
		t.Errorf("uk = %+v", uk)
	}
	if uk.Slug != "about" || string(uk.Fields) != `{"title":"Hello"}` || uk.SourceLocale != "en" || uk.SourceVersion != 1 {
		t.Errorf("uk copy = slug %q fields %s source %q v%d", uk.Slug, uk.Fields, uk.SourceLocale, uk.SourceVersion)
	}
	if uk.CreatedBy == nil || *uk.CreatedBy != 9 || uk.UpdatedBy == nil || *uk.UpdatedBy != 9 {
		t.Errorf("uk authors = %v / %v, want 9", uk.CreatedBy, uk.UpdatedBy)
	}
	src, got := typedBlocks(t, en.Live.Blocks), typedBlocks(t, uk.Blocks)
	if len(got) != len(src) || got[0].Type != src[0].Type || string(got[0].Data) != string(src[0].Data) {
		t.Fatalf("uk blocks = %s, want a copy of %s", uk.Blocks, en.Live.Blocks)
	}
	if got[0].ID == src[0].ID || !hex10.MatchString(got[0].ID) {
		t.Errorf("block id %q kept or malformed, want a new one", got[0].ID)
	}

	de := e.translate(t, en, "de", "empty")
	if de.Slug != "about" || string(de.Fields) != `{}` || string(de.Blocks) != `[]` || de.SourceLocale != "en" || de.SourceVersion != 1 {
		t.Errorf("de empty = slug %q fields %s blocks %s source %q v%d", de.Slug, de.Fields, de.Blocks, de.SourceLocale, de.SourceVersion)
	}
	if len(de.Issues) == 0 {
		t.Error("an empty translation has no issues (title is required)")
	}

	// A translation of a translation names its own source.
	e.addLocale(t, "fr")
	if fr := e.translate(t, uk, "fr", "copy"); fr.SourceLocale != "uk" || fr.SourceVersion != 0 || fr.Slug != "about" {
		t.Errorf("fr from a never-published uk = %+v", fr)
	}

	// A never-published source gives its draft and no source version.
	wip := e.create(t, "wip")
	wip = e.edit(t, wip, 7, "wip", "Work")
	if w := e.translate(t, wip, "uk", "copy"); string(w.Fields) != `{"title":"Work"}` || w.SourceVersion != 0 || w.Slug != "wip" {
		t.Errorf("uk of a draft = %+v", w)
	}

	for _, c := range []struct{ name, id, locale, mode, ptr string }{
		{"existing language", en.ID, "uk", "copy", "/locale"},
		{"own language", en.ID, "en", "copy", "/locale"},
		{"not a site language", en.ID, "pl", "copy", "/locale"},
		{"bad mode", en.ID, "pl", "paste", "/mode"},
	} {
		_, err := e.coll().Translate(ctx, e.site.ID, c.id, c.locale, c.mode, 9)
		if p := pointers(t, err); p[c.ptr] == "" {
			t.Errorf("%s: errors = %v, want %s", c.name, p, c.ptr)
		}
	}
	if _, err := e.coll().Translate(ctx, e.site.ID+1, en.ID, "uk", "copy", 9); !errors.Is(err, module.ErrEntryNotFound) {
		t.Errorf("another site err = %v, want ErrEntryNotFound", err)
	}
}

// A slug taken in the target language gets a suffix.
func TestTranslateTakenSlug(t *testing.T) {
	e := newEnv(t)
	e.addLocale(t, "uk")
	a := e.publish(t, e.create(t, "about"), 7, "")
	b := e.create(t, "team")
	ukB := e.translate(t, b, "uk", "copy")
	e.publish(t, e.edit(t, ukB, 7, "about", "Hello"), 7, "") // uk "about" now belongs to b
	if uk := e.translate(t, a, "uk", "copy"); uk.Slug != "about-2" {
		t.Errorf("uk slug = %q, want about-2", uk.Slug)
	}
}

func TestOutdatedOnlyAfterSourcePublish(t *testing.T) {
	e := newEnv(t)
	e.addLocale(t, "uk")
	en := e.publish(t, e.create(t, "about"), 7, "")
	uk := e.translate(t, en, "uk", "copy")
	if uk.Outdated {
		t.Fatal("a fresh translation is outdated")
	}
	en = e.edit(t, en, 7, "about", "Changed")
	if e.get(t, uk.ID).Outdated {
		t.Error("a draft edit of the source marked the translation outdated")
	}
	e.publish(t, en, 7, "")
	got := e.get(t, uk.ID)
	if !got.Outdated || got.SourceVersion != 1 {
		t.Errorf("after the source's v2: outdated %v source v%d, want outdated at v1", got.Outdated, got.SourceVersion)
	}
	langs := e.get(t, en.ID).Languages
	if len(langs) != 2 || langs[0].Locale != "en" || langs[0].Outdated || langs[1].Locale != "uk" || !langs[1].Outdated || langs[1].ID != uk.ID {
		t.Errorf("languages = %+v", langs)
	}
}

func TestFirstSourcePublishAdoptsDraftTranslation(t *testing.T) {
	e := newEnv(t)
	e.addLocale(t, "uk")
	en := e.create(t, "about") // never published
	uk := e.translate(t, en, "uk", "copy")
	if uk.SourceVersion != 0 {
		t.Fatalf("translation of a draft source has source v%d, want none", uk.SourceVersion)
	}
	e.publish(t, en, 7, "")
	got := e.get(t, uk.ID)
	if got.Outdated || got.SourceVersion != 1 {
		t.Errorf("after the source's first publish: outdated %v source v%d, want up to date at v1", got.Outdated, got.SourceVersion)
	}
	if got.Version != uk.Version {
		t.Error("adopting the source version bumped the translation's version stamp")
	}
}

func TestFirstSourcePublishKeepsOutdatedAfterSourceEdit(t *testing.T) {
	e := newEnv(t)
	e.addLocale(t, "uk")
	// A frozen clock makes the equal-timestamp case deterministic: the edit's stamp is one
	// nanosecond past the previous one, the translation's creation time stays put.
	frozen := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	e.c.now = func() time.Time { return frozen }
	en := e.create(t, "about")
	uk := e.translate(t, en, "uk", "copy")
	en = e.edit(t, en, 7, "about", "Changed")
	e.publish(t, en, 7, "")
	got := e.get(t, uk.ID)
	if !got.Outdated || got.SourceVersion != 0 {
		t.Errorf("after an edited source's first publish: outdated %v source v%d, want outdated, no source version", got.Outdated, got.SourceVersion)
	}
}

func TestPublishTranslationClearsOutdated(t *testing.T) {
	e := newEnv(t)
	e.addLocale(t, "uk")
	en := e.publish(t, e.create(t, "about"), 7, "")
	uk := e.publish(t, e.translate(t, en, "uk", "copy"), 9, "")
	en = e.publish(t, e.edit(t, en, 7, "about", "V2"), 7, "")
	en = e.publish(t, e.edit(t, en, 7, "about", "V3"), 7, "")
	uk = e.get(t, uk.ID)
	if !uk.Outdated {
		t.Fatal("not outdated after the source's v3")
	}
	uk = e.publish(t, e.edit(t, uk, 9, "about", "Pro"), 9, "")
	if uk.Outdated || uk.SourceVersion != 3 {
		t.Errorf("after publishing uk: outdated %v source v%d, want v3", uk.Outdated, uk.SourceVersion)
	}
}

func TestMarkUpToDate(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.addLocale(t, "uk")
	en := e.publish(t, e.create(t, "about"), 7, "")
	uk := e.translate(t, en, "uk", "copy")
	e.publish(t, e.edit(t, en, 7, "about", "V2"), 7, "")
	uk = e.get(t, uk.ID)
	revs := len(e.history(t, uk.ID))

	// Reviewed against v1 while v2 is live: refused, nothing recorded.
	if _, err := e.coll().MarkUpToDate(ctx, e.site.ID, uk.ID, uk.Version, 1, 7); !errors.Is(err, module.ErrSourceChanged) {
		t.Fatalf("reviewed v1 err = %v, want ErrSourceChanged", err)
	}
	got, err := e.coll().MarkUpToDate(ctx, e.site.ID, uk.ID, uk.Version, 2, 7)
	if err != nil {
		t.Fatal(err)
	}
	if got.Outdated || got.SourceVersion != 2 || got.Version == uk.Version || got.Status != "draft" {
		t.Errorf("marked = %+v", got)
	}
	if got.UpdatedBy == nil || *got.UpdatedBy != 9 || string(got.Fields) != string(uk.Fields) {
		t.Errorf("mark changed the draft or its author: %+v", got)
	}
	if n := len(e.history(t, uk.ID)); n != revs {
		t.Errorf("revisions %d → %d, want no new one", revs, n)
	}
	if _, err := e.coll().MarkUpToDate(ctx, e.site.ID, uk.ID, uk.Version, 2, 7); !errors.Is(err, module.ErrConflict) {
		t.Errorf("stale version err = %v, want ErrConflict", err)
	}
	// The original has no source: nothing to record.
	if o, err := e.coll().MarkUpToDate(ctx, e.site.ID, en.ID, e.get(t, en.ID).Version, 2, 7); err != nil || o.SourceLocale != "" {
		t.Errorf("mark the original = %+v, %v", o, err)
	}
	// A source that is no longer live cannot be the version reviewed.
	src := e.get(t, en.ID)
	if _, err := e.coll().Unpublish(ctx, e.site.ID, en.ID, src.Version, 7); err != nil {
		t.Fatal(err)
	}
	if _, err := e.coll().MarkUpToDate(ctx, e.site.ID, uk.ID, got.Version, 2, 7); !errors.Is(err, module.ErrSourceChanged) {
		t.Errorf("source not live err = %v, want ErrSourceChanged", err)
	}
}

// Deleting the source alone is allowed: the languages translated from it stand on their own (no source, never
// Outdated); the others of the document stay.
func TestDeleteSourceFreesTranslations(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.addLocale(t, "uk")
	en := e.publish(t, e.create(t, "about"), 7, "")
	uk := e.translate(t, en, "uk", "copy")
	if got := e.get(t, uk.ID); got.SourceLocale != "en" {
		t.Fatalf("uk source = %q, want en", got.SourceLocale)
	}
	if _, err := e.coll().Delete(ctx, e.site.ID, en.ID, "stale", 8); !errors.Is(err, module.ErrConflict) {
		t.Fatalf("stale delete err = %v, want ErrConflict", err)
	}
	if _, err := e.coll().Delete(ctx, e.site.ID, en.ID, e.get(t, en.ID).Version, 8); err != nil {
		t.Fatalf("delete the source: %v", err)
	}
	got := e.get(t, uk.ID)
	if got.SourceLocale != "" || got.SourceVersion != 0 || got.Outdated {
		t.Errorf("uk after its source went = source %q v%d outdated %v", got.SourceLocale, got.SourceVersion, got.Outdated)
	}
	if _, err := e.coll().Get(ctx, e.site.ID, en.ID); !errors.Is(err, module.ErrEntryNotFound) {
		t.Errorf("en still there: %v", err)
	}
}

// DeleteDocument removes every language at once and returns them; a stale version of the entry asked for deletes
// nothing.
func TestDeleteDocument(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.addLocale(t, "uk")
	en := e.publish(t, e.create(t, "about"), 7, "")
	uk := e.translate(t, en, "uk", "copy")
	other := e.create(t, "team")

	if _, _, err := e.coll().DeleteDocument(ctx, e.site.ID, uk.ID, "stale", 8); !errors.Is(err, module.ErrConflict) {
		t.Fatalf("stale err = %v, want ErrConflict", err)
	}
	e.get(t, en.ID) // still there

	_, gone, err := e.coll().DeleteDocument(ctx, e.site.ID, uk.ID, e.get(t, uk.ID).Version, 8)
	if err != nil {
		t.Fatal(err)
	}
	if len(gone) != 2 || gone[0].Locale != "en" || gone[1].Locale != "uk" || gone[0].DocID != en.DocID {
		t.Errorf("gone = %+v, want en and uk of the document", gone)
	}
	for _, id := range []string{en.ID, uk.ID} {
		if _, err := e.coll().Get(ctx, e.site.ID, id); !errors.Is(err, module.ErrEntryNotFound) {
			t.Errorf("%s still there: %v", id, err)
		}
	}
	e.get(t, other.ID) // another document stays
}

func TestListMissingLanguages(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.addLocale(t, "uk")
	a := e.publish(t, e.create(t, "about"), 7, "")
	b := e.create(t, "team")
	b = e.edit(t, b, 7, "team", "Team")
	ukA := e.translate(t, a, "uk", "copy")

	uk, err := e.coll().List(ctx, e.site.ID, "uk")
	if err != nil {
		t.Fatal(err)
	}
	if len(uk) != 2 {
		t.Fatalf("uk list = %+v, want two documents", uk)
	}
	byDoc := map[string]module.Entry{}
	for _, r := range uk {
		byDoc[r.DocID] = r
	}
	if r := byDoc[a.DocID]; r.ID != ukA.ID || r.Status != "draft" || r.SourceLocale != "en" || len(r.Languages) != 2 {
		t.Errorf("uk row of about = %+v", r)
	}
	if r := byDoc[b.DocID]; r.ID != "" || r.Status != "missing" || r.Locale != "uk" || r.Title != "Team" || r.Version != "" {
		t.Errorf("uk row of team = %+v, want missing with the default-language title", r)
	}

	en, err := e.coll().List(ctx, e.site.ID, "en")
	if err != nil || len(en) != 2 {
		t.Fatalf("en list = %+v, %v", en, err)
	}
	for _, r := range en {
		if len(r.Languages) != 2 || r.Languages[0].Locale != "en" || r.Languages[1].Locale != "uk" {
			t.Errorf("languages of %s = %+v", r.Slug, r.Languages)
		}
		if r.DocID == b.DocID && (r.Languages[1].Status != "missing" || r.Languages[1].ID != "") {
			t.Errorf("team uk chip = %+v, want missing", r.Languages[1])
		}
		if r.DocID == a.DocID && (r.Languages[0].Status != "published" || r.Languages[1].Status != "draft") {
			t.Errorf("about chips = %+v", r.Languages)
		}
	}
	// A language the site does not have lists only what is stored there.
	if de, _ := e.coll().List(ctx, e.site.ID, "de"); len(de) != 0 {
		t.Errorf("de list = %+v, want none", de)
	}
}

// A default-language page cannot take an address that is a language code of the site (B1 carry):
// "/uk" opens the language, "/en" redirects to "/".
func TestPageSlugEqualToLocaleRefused(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.addLocale(t, "uk")
	for _, slug := range []string{"uk", "en"} {
		_, err := e.coll().Create(ctx, e.save(slug, "[]"))
		if p := pointers(t, err); p["/slug"] == "" {
			t.Errorf("create %q: errors = %v, want /slug", slug, p)
		}
	}
	about := e.create(t, "about")
	in := e.save("uk", "[]")
	in.Version = about.Version
	_, err := e.coll().Update(ctx, about.ID, in)
	if p := pointers(t, err); p["/slug"] == "" {
		t.Errorf("rename to uk: errors = %v, want /slug", p)
	}
	// In another language the address is "/uk/en": allowed.
	uk := e.translate(t, about, "uk", "copy")
	in = e.save("en", "[]")
	in.Version = uk.Version
	if _, err := e.coll().Update(ctx, uk.ID, in); err != nil {
		t.Errorf("uk page at /uk/en: %v", err)
	}
}

func TestNoIndex(t *testing.T) {
	for fields, want := range map[string]struct{ noindex, err bool }{
		`{"title":"A"}`:                  {false, false},
		`{"seo":{}}`:                     {false, false},
		`{"seo":{"noindex":false}}`:      {false, false},
		`{"seo":{"noindex":true}}`:       {true, false},
		`{"seo":{"noindex":"yes"}}`:      {true, true},
		`{"seo":"off"}`:                  {true, true},
		`{"seo":null}`:                   {false, false},
		`not json`:                       {true, true},
		`{"seo":{"noindex":null,"x":1}}`: {false, false},
	} {
		got, err := NoIndex(json.RawMessage(fields))
		if got != want.noindex || (err != nil) != want.err {
			t.Errorf("NoIndex(%s) = %v, %v; want %v, error %v", fields, got, err, want.noindex, want.err)
		}
	}
}

// Translate and restore tell a second entry of a document in one language (errHasLanguage) from a taken address
// (errSlugTaken) by db.IsUnique(err, "doc_id"): the unique index content_entries_doc_locale is recognised by its doc_id
// column on both dialects, and a slug clash is not taken for it.
func TestDocLocaleUniqueRecognised(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(ctx, db.Options{Path: filepath.Join(t.TempDir(), "openholm.db")}) // a fresh schema under test-pg
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	// Of the core's tables content needs only core_sites, for its foreign key.
	if _, err := d.ExecContext(ctx, `CREATE TABLE core_sites (id BIGINT PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.ExecContext(ctx, `INSERT INTO core_sites (id) VALUES (1)`); err != nil {
		t.Fatal(err)
	}
	migrateAll(t, d)
	insert := `INSERT INTO content_entries (id, doc_id, site_id, type, locale, slug, status, fields, blocks, created_at, updated_at)
		VALUES (?, ?, 1, 'test.doc', 'en', ?, 'draft', '{}', '[]', 'a', 'a')`
	if _, err := d.ExecContext(ctx, insert, "e1", "doc", "one"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.ExecContext(ctx, insert, "e2", "doc", "two"); !db.IsUnique(err, "doc_id") {
		t.Errorf("same document and language: err = %v, want IsUnique(err, \"doc_id\")", err)
	}
	_, err = d.ExecContext(ctx, insert, "e3", "other", "one")
	if !db.IsUnique(err, "") || db.IsUnique(err, "doc_id") {
		t.Errorf("same address: err = %v, want a unique violation not on doc_id", err)
	}
}
