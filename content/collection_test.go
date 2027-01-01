package content

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"openholm.com/core/module"
	"openholm.com/core/site"
	"openholm.com/modules/blocks"
)

const (
	paraJSON = `{"type":"paragraph","data":{"spans":[{"text":"hi"}]}}`
	heroOK   = `{"type":"hero","data":{"title":"Big"}}`
)

func (e env) coll() module.Collection { return e.c.Collection("test.doc") }

func (e env) save(slug, blocks string) module.SaveInput {
	return module.SaveInput{
		SiteID: e.site.ID, Locale: "en", Slug: slug, By: 7,
		Fields: json.RawMessage(`{"title":"Hello"}`),
		Blocks: json.RawMessage(blocks),
	}
}

func (e env) create(t *testing.T, slug string) module.Entry {
	t.Helper()
	got, err := e.coll().Create(context.Background(), e.save(slug, "["+paraJSON+"]"))
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func pointers(t *testing.T, err error) map[string]string {
	t.Helper()
	var ve module.ValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("err = %v, want ValidationError", err)
	}
	out := map[string]string{}
	for _, f := range ve.Errors {
		out[f.Pointer] = f.Message
	}
	return out
}

func TestCollectionCreateGetList(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	made := e.create(t, "about")
	if made.Status != "draft" || made.Version == "" || made.Title != "Hello" {
		t.Errorf("created = %+v", made)
	}
	got, err := e.coll().Get(ctx, e.site.ID, made.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != made.ID || got.Version != made.Version || string(got.Fields) != `{"title":"Hello"}` ||
		got.Slug != "about" || got.Locale != "en" {
		t.Errorf("got = %+v", got)
	}
	var stored []blocks.Block
	if err := json.Unmarshal(got.Blocks, &stored); err != nil || len(stored) != 1 || stored[0].Type != "paragraph" || !hex10.MatchString(stored[0].ID) {
		t.Errorf("blocks = %s, want one paragraph with a generated id", got.Blocks)
	}
	if got.CreatedBy == nil || *got.CreatedBy != 7 || got.UpdatedBy == nil || *got.UpdatedBy != 7 {
		t.Errorf("authors = %v / %v, want 7", got.CreatedBy, got.UpdatedBy)
	}
	list, err := e.coll().List(ctx, e.site.ID, "en")
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Title != "Hello" || list[0].Slug != "about" || list[0].CreatedBy == nil {
		t.Errorf("list = %+v", list)
	}
	if other, _ := e.coll().List(ctx, e.site.ID, "de"); len(other) != 0 {
		t.Errorf("list de = %+v, want none", other)
	}
	if _, err := e.coll().Get(ctx, e.site.ID+1, made.ID); !errors.Is(err, module.ErrEntryNotFound) {
		t.Errorf("Get on another site err = %v, want ErrEntryNotFound", err)
	}
}

func TestUpdateStaleVersion(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	v1 := e.create(t, "about")
	in := e.save("about", "["+paraJSON+"]")
	in.Version = v1.Version
	v2, err := e.coll().Update(ctx, v1.ID, in)
	if err != nil {
		t.Fatal(err)
	}
	if v2.Version == v1.Version {
		t.Fatal("update kept the version")
	}
	if _, err := e.coll().Update(ctx, v1.ID, in); !errors.Is(err, module.ErrConflict) {
		t.Errorf("update with the old version err = %v, want ErrConflict", err)
	}
	in.SiteID++
	in.Version = v2.Version
	if _, err := e.coll().Update(ctx, v1.ID, in); !errors.Is(err, module.ErrEntryNotFound) {
		t.Errorf("update on another site err = %v, want ErrEntryNotFound", err)
	}
}

func TestUpdateStaleVersionAfterPublish(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	v1 := e.create(t, "about")
	pub, err := e.coll().Publish(ctx, e.site.ID, v1.ID, v1.Version, "", 8)
	if err != nil {
		t.Fatal(err)
	}
	if pub.Version == v1.Version || pub.Status != "published" || pub.PublishedAt == nil || *pub.UpdatedBy != 7 { // still the draft author
		t.Errorf("published = %+v", pub)
	}
	in := e.save("about", "["+paraJSON+"]")
	in.Version = v1.Version
	_, err = e.coll().Update(ctx, v1.ID, in)
	var ce module.ConflictError
	if !errors.Is(err, module.ErrConflict) || !errors.As(err, &ce) || ce.UpdatedBy == nil || *ce.UpdatedBy != 7 ||
		!ce.UpdatedAt.Equal(pub.UpdatedAt) {
		t.Errorf("update with the pre-publish version err = %#v, want ConflictError by 7 at %v", err, pub.UpdatedAt)
	}
	if _, err := e.coll().Unpublish(ctx, e.site.ID, v1.ID, v1.Version, 8); !errors.Is(err, module.ErrConflict) {
		t.Errorf("unpublish with a stale version err = %v, want ErrConflict", err)
	}
	if _, err := e.coll().Publish(ctx, e.site.ID, v1.ID, v1.Version, "", 8); !errors.Is(err, module.ErrConflict) {
		t.Errorf("publish with a stale version err = %v, want ErrConflict", err)
	}
	if _, err := e.coll().Unpublish(ctx, e.site.ID+1, v1.ID, pub.Version, 8); !errors.Is(err, module.ErrEntryNotFound) {
		t.Errorf("unpublish on another site err = %v, want ErrEntryNotFound", err)
	}
	down, err := e.coll().Unpublish(ctx, e.site.ID, v1.ID, pub.Version, 8)
	if err != nil {
		t.Fatal(err)
	}
	if down.Version == pub.Version || down.Status != "draft" || down.PublishedAt == nil {
		t.Errorf("unpublished = %+v", down)
	}
}

func TestVersionChangesOnFrozenClock(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	frozen := time.Date(2026, 11, 14, 10, 0, 0, 5, time.UTC)
	e.c.now = func() time.Time { return frozen }
	cur := e.create(t, "about")
	seen := map[string]bool{cur.Version: true}
	for i := 0; i < 3; i++ {
		in := e.save("about", "["+paraJSON+"]")
		in.Version = cur.Version
		next, err := e.coll().Update(ctx, cur.ID, in)
		if err != nil {
			t.Fatal(err)
		}
		if seen[next.Version] {
			t.Fatalf("version %q repeated", next.Version)
		}
		seen[next.Version] = true
		cur = next
	}
	if want := "2026-11-14T10:00:00.000000005Z"; cur.Version == "" || len(cur.Version) != len(want) {
		t.Errorf("version = %q, want nanosecond text like %q", cur.Version, want)
	}
	next, err := e.coll().Publish(ctx, e.site.ID, cur.ID, cur.Version, "", 1)
	if err != nil {
		t.Fatal(err)
	}
	if seen[next.Version] {
		t.Errorf("publish kept the version %q", next.Version)
	}
}

func TestOldSecondsVersionStillWorks(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	made := e.create(t, "about")
	if _, err := e.c.db.ExecContext(ctx, `UPDATE content_entries SET updated_at = '2026-01-02T03:04:05Z' WHERE id = ?`, made.ID); err != nil {
		t.Fatal(err)
	}
	got, err := e.coll().Get(ctx, e.site.ID, made.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Version != "2026-01-02T03:04:05Z" || !got.UpdatedAt.Equal(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)) {
		t.Fatalf("old row = %+v", got)
	}
	in := e.save("about", "["+paraJSON+"]")
	in.Version = got.Version
	next, err := e.coll().Update(ctx, made.ID, in)
	if err != nil {
		t.Fatal(err)
	}
	if next.Version == got.Version || !next.UpdatedAt.After(got.UpdatedAt) {
		t.Errorf("next = %+v", next)
	}
}

func TestUpdateKeepsUnknownBlocks(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	made := e.create(t, "about")
	unknown := `{"type":"gone", "id":"keep0001", "data":{"x":1,  "y":[1,2]}}`
	stored := "[" + unknown + "," + paraJSON + "]"
	if _, err := e.c.db.ExecContext(ctx, `UPDATE content_entries SET blocks = ? WHERE id = ?`, stored, made.ID); err != nil {
		t.Fatal(err)
	}
	cur, err := e.coll().Get(ctx, e.site.ID, made.ID)
	if err != nil {
		t.Fatal(err)
	}
	in := e.save("about", string(cur.Blocks))
	in.Version = cur.Version
	if _, err := e.coll().Update(ctx, made.ID, in); err != nil {
		t.Fatal(err)
	}
	after, err := e.coll().Get(ctx, e.site.ID, made.ID)
	if err != nil {
		t.Fatal(err)
	}
	var items []json.RawMessage
	if err := json.Unmarshal(after.Blocks, &items); err != nil || len(items) != 2 {
		t.Fatalf("blocks = %s (err %v)", after.Blocks, err)
	}
	if !bytes.Equal(items[0], []byte(unknown)) {
		t.Errorf("unknown block = %s, want %s", items[0], unknown)
	}
}

func TestValidationPointers(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	// Schema problems are stored and reported as issues.
	in := e.save("ok", "["+paraJSON+`,{"type":"hero","data":{}},{"type":"heading","data":{"level":9,"spans":[{"text":"x"}]}}]`)
	in.Fields = json.RawMessage(`{"title":5}`)
	made, err := e.coll().Create(ctx, in)
	if err != nil {
		t.Fatalf("schema problems refused: %v", err)
	}
	got := map[string]bool{}
	for _, f := range made.Issues {
		got[f.Pointer] = true
	}
	for _, want := range []string{"/fields/title", "/blocks/1/data", "/blocks/2/data/level"} {
		if !got[want] {
			t.Errorf("missing issue %s in %v", want, made.Issues)
		}
	}
	if len(got) != 3 {
		t.Errorf("issues = %v, want exactly 3", made.Issues)
	}

	// A bad slug is structural.
	in.Slug = "Bad"
	if got := pointers(t, func() error { _, err := e.coll().Create(ctx, in); return err }()); len(got) != 1 || got["/slug"] == "" {
		t.Errorf("bad slug pointers = %v, want only /slug", got)
	}

	// a missing required title is an issue on /fields
	in = e.save("untitled", "[]")
	in.Fields = json.RawMessage(`{}`)
	if made, err := e.coll().Create(ctx, in); err != nil || len(made.Issues) != 1 || made.Issues[0].Pointer != "/fields" {
		t.Errorf("missing required title: %+v, %v", made.Issues, err)
	}

	// an unknown block type is not an error
	in = e.save("fine", `[{"type":"gone","data":{"x":1}}]`)
	if _, err := e.coll().Create(ctx, in); err != nil {
		t.Errorf("unknown block type refused: %v", err)
	}
	// but a block without a type is
	in = e.save("typeless", `[{"data":{}}]`)
	_, err = e.coll().Create(ctx, in)
	if _, ok := pointers(t, err)["/blocks/0/type"]; !ok {
		t.Errorf("typeless block: %v", err)
	}
	// reserved slug
	_, err = e.coll().Create(ctx, e.save("admin", "[]"))
	if got := pointers(t, err); got["/slug"] != "reserved" {
		t.Errorf("slug admin = %v", got)
	}
}

func TestSlugTaken(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	a := e.create(t, "a")
	b := e.create(t, "b")
	if _, err := e.coll().Create(ctx, e.save("a", "[]")); pointers(t, err)["/slug"] != "address taken" {
		t.Errorf("create duplicate err = %v", err)
	}
	in := e.save("a", "[]")
	in.Version = b.Version
	_, err := e.coll().Update(ctx, b.ID, in)
	if pointers(t, err)["/slug"] != "address taken" {
		t.Errorf("rename to a taken slug err = %v", err)
	}
	in.Slug = "c"
	if _, err := e.coll().Update(ctx, b.ID, in); err != nil {
		t.Errorf("rename to a free slug: %v", err)
	}
	_ = a
}

func TestDeleteVersioned(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	v1 := e.create(t, "about")
	in := e.save("about", "[]")
	in.Version = v1.Version
	v2, err := e.coll().Update(ctx, v1.ID, in)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.coll().Delete(ctx, e.site.ID, v1.ID, v1.Version, 8); !errors.Is(err, module.ErrConflict) {
		t.Errorf("delete with a stale version err = %v, want ErrConflict", err)
	}
	if _, err := e.coll().Delete(ctx, e.site.ID+1, v1.ID, v2.Version, 8); !errors.Is(err, module.ErrEntryNotFound) {
		t.Errorf("delete on another site err = %v, want ErrEntryNotFound", err)
	}
	if _, err := e.coll().Delete(ctx, e.site.ID, v1.ID, v2.Version, 8); err != nil {
		t.Fatal(err)
	}
	if _, err := e.coll().Get(ctx, e.site.ID, v1.ID); !errors.Is(err, module.ErrEntryNotFound) {
		t.Errorf("Get after delete err = %v", err)
	}
	if _, err := e.coll().Delete(ctx, e.site.ID, v1.ID, v2.Version, 8); !errors.Is(err, module.ErrEntryNotFound) {
		t.Errorf("second delete err = %v, want ErrEntryNotFound", err)
	}
}

func TestCollectionUndefinedTypePanics(t *testing.T) {
	e := newEnv(t)
	defer func() {
		if recover() == nil {
			t.Error("Collection of an undefined type did not panic")
		}
	}()
	e.c.Collection("nope.nothing")
}

func TestBlocksNullRefused(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	made := e.create(t, "about")
	for _, raw := range []string{`null`, `{}`, `"x"`, `5`} {
		_, err := e.coll().Create(ctx, e.save("fresh", raw))
		if got := pointers(t, err)["/blocks"]; got != "must be an array of blocks" {
			t.Errorf("create blocks %s: pointers = %v", raw, pointers(t, err))
		}
		in := e.save("about", raw)
		in.Version = made.Version
		_, err = e.coll().Update(ctx, made.ID, in)
		if got := pointers(t, err)["/blocks"]; got != "must be an array of blocks" {
			t.Errorf("update blocks %s: pointers = %v", raw, pointers(t, err))
		}
	}
	// An empty array and an absent value stay fine.
	if _, err := e.coll().Create(ctx, e.save("empty", "[]")); err != nil {
		t.Errorf("empty array refused: %v", err)
	}
	in := e.save("absent", "")
	in.Blocks = nil
	if _, err := e.coll().Create(ctx, in); err != nil {
		t.Errorf("absent blocks refused: %v", err)
	}
}

// A required field hidden by its condition does not stop a publish; its stored value is kept.
func TestPublishHiddenRequired(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	if err := e.c.DefineType(TypeDef{Name: "test.clip", Fields: []byte(`{"type":"object","required":["title","url"],"properties":{
		"title":{"type":"string"},"kind":{"type":"string","enum":["image","video"],"default":"image"},
		"url":{"type":"string","minLength":3,"x-openholm-visible-when":{"field":"kind","equals":"video"}}}}`)}); err != nil {
		t.Fatal(err)
	}
	coll := e.c.Collection("test.clip")
	in := e.save("clip", "[]")
	in.Fields = json.RawMessage(`{"title":"T"}`)
	cur, err := coll.Create(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if cur, err = coll.Publish(ctx, e.site.ID, cur.ID, cur.Version, "", 1); err != nil {
		t.Fatalf("publish with the field hidden: %v", err)
	}
	put := func(fields string) {
		t.Helper()
		in.Fields, in.Version = json.RawMessage(fields), cur.Version
		if cur, err = coll.Update(ctx, cur.ID, in); err != nil {
			t.Fatal(err)
		}
	}
	put(`{"title":"T","kind":"video"}`)
	_, err = coll.Publish(ctx, e.site.ID, cur.ID, cur.Version, "", 1)
	if got := pointers(t, err); len(got) != 1 || got["/fields"] != "Url: required" {
		t.Errorf("publish with the field visible = %v", got)
	}
	put(`{"title":"T","kind":"image","url":"x"}`)
	pub, err := coll.Publish(ctx, e.site.ID, cur.ID, cur.Version, "", 1)
	if err != nil {
		t.Fatalf("publish with a short hidden value: %v", err)
	}
	var f map[string]any
	if json.Unmarshal(pub.Fields, &f); f["url"] != "x" {
		t.Errorf("fields = %s, want url kept", pub.Fields)
	}
}

// Warnings of other modules join the entry's own as advice, on every answer with the full entry; they never stop a
// publish and are left out of lists.
func TestAddWarnings(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.c.AddWarnings(func(_ context.Context, s site.Site, typ string, en module.Entry) []module.FieldError {
		if s.ID != e.site.ID || typ != "test.doc" || en.Title != "Hello" {
			t.Errorf("hook got site %d, type %q, title %q", s.ID, typ, en.Title)
		}
		return []module.FieldError{{Pointer: "/fields/title", Message: "short"}}
	})
	want := module.FieldError{Pointer: "/fields/title", Message: "short", Advice: true}
	check := func(name string, en module.Entry, err error) module.Entry {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(en.Warnings) != 1 || en.Warnings[0] != want || len(en.Issues) != 0 {
			t.Errorf("%s: warnings %+v, issues %+v", name, en.Warnings, en.Issues)
		}
		return en
	}
	cur := e.create(t, "a")
	got, err := e.coll().Get(ctx, e.site.ID, cur.ID)
	cur = check("get", got, err)
	in := e.save("b", "[]")
	in.Version = cur.Version
	got, err = e.coll().Update(ctx, cur.ID, in)
	cur = check("update", got, err)
	got, err = e.coll().Publish(ctx, e.site.ID, cur.ID, cur.Version, "", 1)
	check("publish", got, err)
	list, err := e.coll().List(ctx, e.site.ID, "en")
	if err != nil || len(list) != 1 || len(list[0].Warnings) != 0 {
		t.Errorf("list = %+v (%v), want one row without warnings", list, err)
	}
}

func TestCheckLive(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.c.AddWarnings(func(_ context.Context, _ site.Site, _ string, en module.Entry) []module.FieldError {
		if en.Title == "Live Old" {
			return []module.FieldError{{Pointer: "/fields/title", Message: "old live title", Kind: module.KindSEO}}
		}
		return nil
	})
	lc := e.coll().(module.LiveChecker)

	// Unpublished draft: ok is false.
	cur := e.create(t, "a")
	if _, _, ok, err := lc.CheckLive(ctx, e.site.ID, cur.ID); err != nil || ok {
		t.Fatalf("draft CheckLive = ok %v, err %v", ok, err)
	}

	// Update title to "Live Old", publish, then fix draft title to "Draft Fixed".
	in := e.save("a", "[]")
	in.Fields = json.RawMessage(`{"title":"Live Old"}`)
	in.Version = cur.Version
	cur, err := e.coll().Update(ctx, cur.ID, in)
	if err != nil {
		t.Fatal(err)
	}
	cur, err = e.coll().Publish(ctx, e.site.ID, cur.ID, cur.Version, "", 1)
	if err != nil {
		t.Fatal(err)
	}
	in.Fields = json.RawMessage(`{"title":"Draft Fixed"}`)
	in.Version = cur.Version
	cur, err = e.coll().Update(ctx, cur.ID, in)
	if err != nil {
		t.Fatal(err)
	}
	if len(cur.Warnings) != 0 {
		t.Fatalf("draft warnings = %+v, want none", cur.Warnings)
	}

	issues, warnings, ok, err := lc.CheckLive(ctx, e.site.ID, cur.ID)
	want := module.FieldError{Pointer: "/fields/title", Message: "old live title", Advice: true, Kind: module.KindSEO}
	if err != nil || !ok || len(issues) != 0 || len(warnings) != 1 || warnings[0] != want {
		t.Errorf("CheckLive = issues %+v, warnings %+v, ok %v, err %v", issues, warnings, ok, err)
	}

	// Missing entry -> ErrEntryNotFound.
	if _, _, _, err := lc.CheckLive(ctx, e.site.ID, "no-such-id"); !errors.Is(err, module.ErrEntryNotFound) {
		t.Errorf("missing CheckLive err = %v, want ErrEntryNotFound", err)
	}
}
