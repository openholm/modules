package content

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"openholm.com/core/module"
	"openholm.com/modules/blocks"
)

func TestPublishedReadsLiveCopy(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	put, err := e.c.Put(ctx, e.input("about", "published"))
	if err != nil {
		t.Fatal(err)
	}
	// Change only the draft columns, as an API draft write does.
	_, err = e.c.db.ExecContext(ctx, `UPDATE content_entries SET slug = 'about-new',
		fields = '{"title":"Draft title"}', blocks = '[]', draft_changed = TRUE WHERE id = ?`, put.ID)
	if err != nil {
		t.Fatal(err)
	}
	got, err := e.c.Published(ctx, e.site.ID, "test.doc", "en", "about")
	if err != nil {
		t.Fatal(err)
	}
	if got.Slug != "about" || string(got.Fields) != `{"title":"Hello"}` || len(got.Blocks) != 1 {
		t.Errorf("Published = slug %q fields %s blocks %d, want the live copy", got.Slug, got.Fields, len(got.Blocks))
	}
	if got.DocID != put.ID || got.PublishedVersion != 1 || got.LastPublishedAt == nil || got.PublishedAt == nil {
		t.Errorf("entry = %+v", got)
	}
	// The draft slug is not an address.
	if _, err := e.c.Published(ctx, e.site.ID, "test.doc", "en", "about-new"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Published(draft slug) err = %v, want ErrNotFound", err)
	}
}

// edit writes the draft of en as user by with the given slug and title; blocks stay.
func (e env) edit(t *testing.T, en module.Entry, by int64, slug, title string) module.Entry {
	t.Helper()
	in := e.save(slug, string(en.Blocks))
	in.Version, in.By = en.Version, by
	in.Fields = json.RawMessage(`{"title":"` + title + `"}`)
	got, err := e.coll().Update(context.Background(), en.ID, in)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func (e env) publish(t *testing.T, en module.Entry, by int64, note string) module.Entry {
	t.Helper()
	got, err := e.coll().Publish(context.Background(), e.site.ID, en.ID, en.Version, note, by)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// history returns the revisions of entry id, newest first, with their content.
func (e env) history(t *testing.T, id string) []module.Revision {
	t.Helper()
	ctx := context.Background()
	list, err := e.coll().History(ctx, e.site.ID, id)
	if err != nil {
		t.Fatal(err)
	}
	for i, r := range list {
		if r.Fields != nil || r.Blocks != nil {
			t.Errorf("History row %d carries content", i)
		}
		full, err := e.coll().Revision(ctx, e.site.ID, id, r.ID)
		if err != nil {
			t.Fatal(err)
		}
		list[i] = full
	}
	return list
}

func checkpoints(rs []module.Revision) []module.Revision {
	var out []module.Revision
	for _, r := range rs {
		if r.Kind == "checkpoint" {
			out = append(out, r)
		}
	}
	return out
}

func TestDraftWriteNeverTouchesLive(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	pub := e.publish(t, e.create(t, "about"), 7, "")
	in := e.save("about-new", `[{"type":"paragraph","data":{"spans":[{"text":"new"}]}}]`)
	in.Version = pub.Version
	in.Fields = json.RawMessage(`{"title":"Edited"}`)
	got, err := e.coll().Update(ctx, pub.ID, in)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "published" || !got.Changed || got.PublishedVersion != 1 || got.Live == nil {
		t.Fatalf("after draft write = %+v", got)
	}
	if got.Live.Slug != "about" || string(got.Live.Fields) != `{"title":"Hello"}` || string(got.Live.Blocks) != string(pub.Blocks) {
		t.Errorf("Live = %+v, want the published copy", got.Live)
	}
	if got.Slug != "about-new" || string(got.Fields) != `{"title":"Edited"}` {
		t.Errorf("draft = %s %s", got.Slug, got.Fields)
	}
	live, err := e.c.Published(ctx, e.site.ID, "test.doc", "en", "about")
	if err != nil || string(live.Fields) != `{"title":"Hello"}` {
		t.Fatalf("live = %s, %v; want the old copy", live.Fields, err)
	}
	// Public reads date the live copy by its publication, not by the newer draft.
	if live.LastPublishedAt == nil || !live.UpdatedAt.Equal(*live.LastPublishedAt) {
		t.Errorf("live UpdatedAt = %v, want last published %v", live.UpdatedAt, live.LastPublishedAt)
	}
	if all, err := e.c.Live(ctx, e.site.ID, "test.doc"); err != nil || len(all) != 1 || !all[0].UpdatedAt.Equal(*live.LastPublishedAt) {
		t.Errorf("Live = %+v, %v; want UpdatedAt = last published", all, err)
	}
	if _, err := e.c.Published(ctx, e.site.ID, "test.doc", "en", "about-new"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Published(draft slug) err = %v", err)
	}
	// Writing the live content back clears Changed.
	in = e.save("about", string(pub.Blocks))
	in.Version = got.Version
	back, err := e.coll().Update(ctx, pub.ID, in)
	if err != nil || back.Changed {
		t.Errorf("draft equal to live: Changed %v, %v", back.Changed, err)
	}
}

func TestIssuesStoredPublishRefused(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	in := e.save("about", `[{"type":"hero","data":{}}]`)
	in.Fields = json.RawMessage(`{"title":""}`)
	made, err := e.coll().Create(ctx, in)
	if err != nil {
		t.Fatalf("draft with schema problems refused: %v", err)
	}
	ptrs := func(fs []module.FieldError) map[string]bool {
		out := map[string]bool{}
		for _, f := range fs {
			out[f.Pointer] = true
		}
		return out
	}
	if got := ptrs(made.Issues); !got["/fields/title"] || !got["/blocks/0/data"] || len(got) != 2 {
		t.Errorf("Create issues = %+v", made.Issues)
	}
	got, err := e.coll().Get(ctx, e.site.ID, made.ID)
	if err != nil || string(got.Fields) != `{"title":""}` || len(got.Issues) != len(made.Issues) {
		t.Errorf("Get = %s issues %+v, %v", got.Fields, got.Issues, err)
	}
	_, err = e.coll().Publish(ctx, e.site.ID, made.ID, made.Version, "", 7)
	if p := pointers(t, err); len(p) != 2 || p["/fields/title"] == "" || p["/blocks/0/data"] == "" {
		t.Errorf("publish with issues pointers = %v", p)
	}
	if _, err := e.c.Published(ctx, e.site.ID, "test.doc", "en", "about"); !errors.Is(err, ErrNotFound) {
		t.Errorf("refused publish went live: %v", err)
	}
	// Fixed, it publishes.
	in = e.save("about", "["+heroOK+"]")
	in.Version = made.Version
	fixed, err := e.coll().Update(ctx, made.ID, in)
	if err != nil || len(fixed.Issues) != 0 {
		t.Fatalf("fixed = %+v, %v", fixed.Issues, err)
	}
	if pub := e.publish(t, fixed, 7, ""); pub.Status != "published" {
		t.Errorf("published = %+v", pub)
	}
}

func TestStructuralErrorsRefused(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	made := e.create(t, "about")
	cases := map[string]struct {
		fields, blocks, ptr string
	}{
		"blocks object":   {`{"title":"x"}`, `{}`, "/blocks"},
		"block a string":  {`{"title":"x"}`, `["x"]`, "/blocks/0"},
		"block no data":   {`{"title":"x"}`, `[{"type":"paragraph"}]`, "/blocks/0/data"},
		"fields an array": {`[]`, `[]`, "/fields"},
		"fields null":     {`null`, `[]`, "/fields"},
	}
	for name, tc := range cases {
		in := e.save("about", tc.blocks)
		in.Version = made.Version
		in.Fields = json.RawMessage(tc.fields)
		_, err := e.coll().Update(ctx, made.ID, in)
		if got := pointers(t, err); got[tc.ptr] == "" {
			t.Errorf("%s: pointers = %v, want %s", name, got, tc.ptr)
		}
	}

	// A live slug of another entry is taken, as is its draft slug.
	a := e.publish(t, e.create(t, "old"), 7, "")
	e.edit(t, a, 7, "renamed", "Hello")
	for _, slug := range []string{"old", "renamed"} {
		_, err := e.coll().Create(ctx, e.save(slug, "[]"))
		if got := pointers(t, err); got["/slug"] != "address taken" {
			t.Errorf("Create %q pointers = %v, want address taken", slug, got)
		}
		in := e.save(slug, "[]")
		in.Version = made.Version
		_, err = e.coll().Update(ctx, made.ID, in)
		if got := pointers(t, err); got["/slug"] != "address taken" {
			t.Errorf("Update to %q pointers = %v, want address taken", slug, got)
		}
	}
}

func TestPublishTakenSlug(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	a := e.publish(t, e.create(t, "x"), 7, "")
	e.edit(t, a, 7, "y", "Hello")
	b := e.create(t, "z")
	// A draft that took a live slug behind the checks (old data) cannot publish it.
	if _, err := e.c.db.ExecContext(ctx, `UPDATE content_entries SET slug = 'x' WHERE id = ?`, b.ID); err != nil {
		t.Fatal(err)
	}
	_, err := e.coll().Publish(ctx, e.site.ID, b.ID, b.Version, "", 7)
	if got := pointers(t, err); got["/slug"] != "address taken" {
		t.Errorf("publish onto a live slug pointers = %v", got)
	}
}

func TestCheckpointOnAuthorChange(t *testing.T) {
	e := newEnv(t)
	a := e.create(t, "about") // by 7, "Hello"
	a = e.edit(t, a, 7, "about", "Mine")
	if cps := checkpoints(e.history(t, a.ID)); len(cps) != 0 {
		t.Fatalf("same author, fresh: checkpoints = %+v", cps)
	}
	e.edit(t, a, 8, "about", "Theirs")
	cps := checkpoints(e.history(t, a.ID))
	if len(cps) != 1 {
		t.Fatalf("checkpoints = %d, want 1", len(cps))
	}
	cp := cps[0]
	if string(cp.Fields) != `{"title":"Mine"}` || cp.CreatedBy == nil || *cp.CreatedBy != 7 || cp.N != 0 || cp.Slug != "about" {
		t.Errorf("checkpoint = %+v (fields %s)", cp, cp.Fields)
	}
}

func TestKeepMineAfterConflict(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	v1 := e.create(t, "about")
	b := e.edit(t, v1, 8, "about", "B text")

	in := e.save("about", string(v1.Blocks))
	in.Version, in.By = v1.Version, 7
	in.Fields = json.RawMessage(`{"title":"A text"}`)
	_, err := e.coll().Update(ctx, v1.ID, in)
	var ce module.ConflictError
	if !errors.As(err, &ce) || ce.UpdatedBy == nil || *ce.UpdatedBy != 8 || !ce.UpdatedAt.Equal(b.UpdatedAt) {
		t.Fatalf("stale write err = %#v, want ConflictError by 8", err)
	}
	// Keep mine: A re-sends with the fresh version.
	in.Version = b.Version
	if _, err := e.coll().Update(ctx, v1.ID, in); err != nil {
		t.Fatal(err)
	}
	cps := checkpoints(e.history(t, v1.ID))
	if len(cps) == 0 || string(cps[0].Fields) != `{"title":"B text"}` || *cps[0].CreatedBy != 8 {
		t.Errorf("newest checkpoint = %+v, want B's text", cps)
	}
}

func TestCheckpointAfterTenMinutes(t *testing.T) {
	e := newEnv(t)
	clock := time.Date(2026, 11, 16, 9, 0, 0, 0, time.UTC)
	e.c.now = func() time.Time { return clock }
	en := e.create(t, "about")
	clock = clock.Add(time.Minute)
	en = e.edit(t, en, 7, "about", "One")
	clock = clock.Add(11 * time.Minute)
	en = e.edit(t, en, 7, "about", "Two")
	clock = clock.Add(time.Minute)
	e.edit(t, en, 7, "about", "Three")
	cps := checkpoints(e.history(t, en.ID))
	if len(cps) != 1 || string(cps[0].Fields) != `{"title":"One"}` {
		t.Fatalf("checkpoints = %+v, want one holding One", cps)
	}
	if !cps[0].CreatedAt.Equal(time.Date(2026, 11, 16, 9, 12, 0, 0, time.UTC)) {
		t.Errorf("checkpoint at %v", cps[0].CreatedAt)
	}
}

func TestPruneKeepsVersions(t *testing.T) {
	e := newEnv(t)
	clock := time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC)
	e.c.now = func() time.Time { return clock }
	en := e.create(t, "about")
	en = e.edit(t, en, 8, "about", "B") // checkpoint of "Hello"
	en = e.publish(t, en, 8, "")        // version 1
	en = e.edit(t, en, 8, "about", "B2")
	if got := len(e.history(t, en.ID)); got != 2 {
		t.Fatalf("revisions = %d, want 2", got)
	}
	clock = clock.AddDate(0, 0, 31)
	e.edit(t, en, 7, "about", "A")
	h := e.history(t, en.ID)
	if len(h) != 2 || h[0].Kind != "checkpoint" || string(h[0].Fields) != `{"title":"B2"}` || h[1].Kind != "version" || h[1].N != 1 {
		t.Errorf("history = %+v, want the new checkpoint and version 1", h)
	}
}

func TestPublishWritesVersion(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	made := e.create(t, "about")
	pub := e.publish(t, made, 7, "")
	if pub.Version == made.Version || pub.PublishedVersion != 1 || pub.Changed || pub.Status != "published" ||
		pub.Live == nil || pub.Live.Slug != "about" || string(pub.Live.Fields) != string(pub.Fields) ||
		string(pub.Live.Blocks) != string(pub.Blocks) || pub.LastPublishedAt == nil || pub.PublishedAt == nil {
		t.Fatalf("published = %+v", pub)
	}
	// Nothing changed: no new version.
	same := e.publish(t, pub, 7, "")
	if same.Version != pub.Version || len(e.history(t, made.ID)) != 1 {
		t.Errorf("republishing an unchanged entry wrote: version %q -> %q", pub.Version, same.Version)
	}
	ed := e.edit(t, pub, 7, "about", "Second")
	if !ed.Changed {
		t.Error("Changed false after a draft write")
	}
	_, err := e.coll().Publish(ctx, e.site.ID, ed.ID, ed.Version, strings.Repeat("é", 201), 8)
	if got := pointers(t, err); got["/note"] == "" {
		t.Errorf("long note pointers = %v", got)
	}
	two := e.publish(t, ed, 8, strings.Repeat("é", 200))
	if two.PublishedVersion != 2 || two.Changed || string(two.Live.Fields) != `{"title":"Second"}` || *two.UpdatedBy != 7 {
		t.Errorf("second publish = %+v", two)
	}
	if !two.PublishedAt.Equal(*pub.PublishedAt) || !two.LastPublishedAt.After(*pub.LastPublishedAt) {
		t.Errorf("published_at %v last %v", two.PublishedAt, two.LastPublishedAt)
	}
	h := e.history(t, made.ID)
	if len(h) != 2 || h[0].Kind != "version" || h[0].N != 2 || h[0].Note != strings.Repeat("é", 200) ||
		*h[0].CreatedBy != 8 || string(h[0].Fields) != `{"title":"Second"}` || h[1].N != 1 {
		t.Errorf("history = %+v", h)
	}
	if _, err := e.coll().Revision(ctx, e.site.ID, e.create(t, "other").ID, h[0].ID); !errors.Is(err, module.ErrEntryNotFound) {
		t.Errorf("revision of another entry err = %v", err)
	}
}

func TestPublishRecordsOldSlug(t *testing.T) {
	e := newEnv(t)
	slugs := func() map[string]string {
		rows, err := e.c.db.Query(`SELECT slug, entry_id FROM content_slugs`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		out := map[string]string{}
		for rows.Next() {
			var s, id string
			rows.Scan(&s, &id)
			out[s] = id
		}
		return out
	}
	en := e.publish(t, e.create(t, "a"), 7, "")
	en = e.publish(t, e.edit(t, en, 7, "b", "Hello"), 7, "")
	en = e.publish(t, e.edit(t, en, 7, "c", "Hello"), 7, "")
	if got := slugs(); len(got) != 2 || got["a"] != en.ID || got["b"] != en.ID {
		t.Fatalf("content_slugs = %v, want a and b", got)
	}
	// Back to an old address: the live page wins over its redirect.
	e.publish(t, e.edit(t, en, 7, "a", "Hello"), 7, "")
	if got := slugs(); len(got) != 2 || got["b"] != en.ID || got["c"] != en.ID {
		t.Errorf("content_slugs = %v, want b and c", got)
	}
}

func TestUnpublishKeepsDraftAndVersions(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	en := e.publish(t, e.create(t, "about"), 7, "")
	en = e.publish(t, e.edit(t, en, 7, "about-2", "Two"), 7, "")
	en = e.edit(t, en, 7, "about-3", "Three")
	down, err := e.coll().Unpublish(ctx, e.site.ID, en.ID, en.Version, 7)
	if err != nil {
		t.Fatal(err)
	}
	if down.Status != "draft" || down.Live != nil || down.Changed || down.PublishedVersion != 0 || down.PublishedAt == nil ||
		down.Slug != "about-3" || string(down.Fields) != `{"title":"Three"}` {
		t.Errorf("unpublished = %+v", down)
	}
	if _, err := e.c.Published(ctx, e.site.ID, "test.doc", "en", "about-2"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Published after unpublish err = %v", err)
	}
	var n int
	e.c.db.QueryRow(`SELECT count(*) FROM content_slugs WHERE entry_id = ?`, en.ID).Scan(&n)
	if n != 1 {
		t.Errorf("content_slugs rows = %d, want the old address kept", n)
	}
	if h := e.history(t, en.ID); len(h) != 2 {
		t.Errorf("history = %d rows, want both versions", len(h))
	}
	// Unpublishing a draft changes nothing.
	again, err := e.coll().Unpublish(ctx, e.site.ID, en.ID, down.Version, 7)
	if err != nil || again.Version != down.Version {
		t.Errorf("unpublish of a draft = %q, %v", again.Version, err)
	}
	// Republishing continues the numbering.
	if up := e.publish(t, down, 7, ""); up.PublishedVersion != 3 {
		t.Errorf("published_version = %d, want 3", up.PublishedVersion)
	}
}

func TestDiscardAndRestoreCheckpointFirst(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	draft := e.create(t, "never")
	_, err := e.coll().Discard(ctx, e.site.ID, draft.ID, draft.Version, 7)
	if !errors.Is(err, module.ErrNotPublished) { // a never-published entry has nothing to discard to
		t.Errorf("discard of a draft err = %v, want ErrNotPublished", err)
	}

	en := e.publish(t, e.create(t, "about"), 7, "")
	en = e.edit(t, en, 7, "about-x", "Edited")
	if _, err := e.coll().Discard(ctx, e.site.ID, en.ID, "stale", 7); !errors.Is(err, module.ErrConflict) {
		t.Errorf("stale discard err = %v", err)
	}
	disc, err := e.coll().Discard(ctx, e.site.ID, en.ID, en.Version, 8)
	if err != nil {
		t.Fatal(err)
	}
	if disc.Changed || disc.Slug != "about" || string(disc.Fields) != `{"title":"Hello"}` || disc.Version == en.Version {
		t.Errorf("discarded = %+v", disc)
	}
	cps := checkpoints(e.history(t, en.ID))
	if len(cps) != 1 || string(cps[0].Fields) != `{"title":"Edited"}` || cps[0].Slug != "about-x" || *cps[0].CreatedBy != 7 {
		t.Fatalf("checkpoints after discard = %+v", cps)
	}
	edited := cps[0]

	cur := e.edit(t, disc, 8, "about", "Again")
	rest, err := e.coll().Restore(ctx, e.site.ID, en.ID, edited.ID, cur.Version, 8)
	if err != nil {
		t.Fatal(err)
	}
	if rest.Slug != "about-x" || string(rest.Fields) != `{"title":"Edited"}` || !rest.Changed ||
		string(rest.Live.Fields) != `{"title":"Hello"}` {
		t.Errorf("restored = %+v", rest)
	}
	cps = checkpoints(e.history(t, en.ID))
	if len(cps) != 2 || string(cps[0].Fields) != `{"title":"Again"}` {
		t.Errorf("checkpoints after restore = %+v", cps)
	}
	if _, err := e.coll().Restore(ctx, e.site.ID, draft.ID, edited.ID, draft.Version, 8); !errors.Is(err, module.ErrEntryNotFound) {
		t.Errorf("restore of another entry's revision err = %v", err)
	}
}

func TestRestoredFromRecorded(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	en := e.publish(t, e.create(t, "about"), 7, "")
	en = e.publish(t, e.edit(t, en, 7, "about", "Two"), 7, "")
	h := e.history(t, en.ID)
	v2, v1 := h[0], h[1]
	if len(h) != 2 || v1.N != 1 || v2.N != 2 {
		t.Fatalf("history = %+v", h)
	}
	rest, err := e.coll().Restore(ctx, e.site.ID, en.ID, v1.ID, en.Version, 7)
	if err != nil {
		t.Fatal(err)
	}
	three := e.publish(t, rest, 7, "")
	if top := e.history(t, en.ID)[0]; three.PublishedVersion != 3 || top.N != 3 || top.RestoredFrom != 1 ||
		string(top.Fields) != `{"title":"Hello"}` {
		t.Errorf("version 3 = %+v", top)
	}
	// Restored, then edited: not a plain restore any more.
	rest, err = e.coll().Restore(ctx, e.site.ID, en.ID, v2.ID, three.Version, 7)
	if err != nil {
		t.Fatal(err)
	}
	e.publish(t, e.edit(t, rest, 7, "about", "Four"), 7, "")
	if top := e.history(t, en.ID)[0]; top.N != 4 || top.RestoredFrom != 0 {
		t.Errorf("version 4 = %+v", top)
	}
}

func TestRestoreBlock(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	// Create and publish v1 with three blocks: a, b, c.
	en, err := e.coll().Create(ctx, module.SaveInput{
		SiteID: e.site.ID, Locale: "en", Slug: "about",
		Fields: json.RawMessage(`{"title":"V1"}`),
		Blocks: json.RawMessage(`[{"id":"a00000001","type":"paragraph","data":{"spans":[{"text":"A1"}]}},{"id":"b00000002","type":"paragraph","data":{"spans":[{"text":"B1"}]}},{"id":"c00000003","type":"paragraph","data":{"spans":[{"text":"C1"}]}}]`),
		By:     7,
	})
	if err != nil {
		t.Fatal(err)
	}
	en = e.publish(t, en, 7, "v1")
	v1 := e.history(t, en.ID)[0]

	// Edit draft: change title, change b, delete a and c, add d after b.
	en, err = e.coll().Update(ctx, en.ID, module.SaveInput{
		SiteID: e.site.ID, Slug: "about-new", Version: en.Version,
		Fields: json.RawMessage(`{"title":"Draft"}`),
		Blocks: json.RawMessage(`[{"id":"b00000002","type":"paragraph","data":{"spans":[{"text":"B2"}]}},{"id":"d00000004","type":"paragraph","data":{"spans":[{"text":"D2"}]}}]`),
		By:     7,
	})
	if err != nil {
		t.Fatal(err)
	}

	br := e.coll().(module.BlockRestorer)

	// 1. Replace existing block "b" in place; slug, fields, and block "d" stay untouched; old draft becomes a checkpoint.
	en, err = br.RestoreBlock(ctx, e.site.ID, en.ID, v1.ID, "b00000002", -1, en.Version, 8)
	if err != nil {
		t.Fatal(err)
	}
	if en.Slug != "about-new" || string(en.Fields) != `{"title":"Draft"}` {
		t.Fatalf("slug/fields changed: %s %s", en.Slug, en.Fields)
	}
	var got []struct {
		ID   string `json:"id"`
		Data struct {
			Spans []struct {
				Text string `json:"text"`
			} `json:"spans"`
		} `json:"data"`
	}
	if err := json.Unmarshal(en.Blocks, &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != "b00000002" || got[0].Data.Spans[0].Text != "B1" || got[1].ID != "d00000004" || got[1].Data.Spans[0].Text != "D2" {
		t.Fatalf("blocks after in-place restore = %s", en.Blocks)
	}
	if cps := checkpoints(e.history(t, en.ID)); len(cps) != 1 {
		t.Fatalf("checkpoints = %d, want 1", len(cps))
	}

	// 2. Deleted-since block "c" returns right after its nearest surviving predecessor ("b"), before "d".
	en, err = br.RestoreBlock(ctx, e.site.ID, en.ID, v1.ID, "c00000003", -1, en.Version, 8)
	if err != nil {
		t.Fatal(err)
	}
	got = nil
	if err := json.Unmarshal(en.Blocks, &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].ID != "b00000002" || got[1].ID != "c00000003" || got[1].Data.Spans[0].Text != "C1" || got[2].ID != "d00000004" {
		t.Fatalf("blocks after restoring deleted c = %s", en.Blocks)
	}

	// 3. Deleted-since top block "a" (no surviving predecessor above it) returns at index 0.
	en, err = br.RestoreBlock(ctx, e.site.ID, en.ID, v1.ID, "a00000001", -1, en.Version, 8)
	if err != nil {
		t.Fatal(err)
	}
	got = nil
	if err := json.Unmarshal(en.Blocks, &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 4 || got[0].ID != "a00000001" || got[0].Data.Spans[0].Text != "A1" || got[1].ID != "b00000002" || got[2].ID != "c00000003" || got[3].ID != "d00000004" {
		t.Fatalf("blocks after restoring deleted top block a = %s", en.Blocks)
	}

	// 4. Stale version -> ErrConflict; missing block or revision -> ErrEntryNotFound.
	if _, err := br.RestoreBlock(ctx, e.site.ID, en.ID, v1.ID, "a00000001", -1, "stale", 8); !errors.Is(err, module.ErrConflict) {
		t.Errorf("stale version err = %v, want ErrConflict", err)
	}
	if _, err := br.RestoreBlock(ctx, e.site.ID, en.ID, v1.ID, "missing", -1, en.Version, 8); !errors.Is(err, module.ErrEntryNotFound) {
		t.Errorf("missing block err = %v, want ErrEntryNotFound", err)
	}
	if _, err := br.RestoreBlock(ctx, e.site.ID, en.ID, 99999, "a00000001", -1, en.Version, 8); !errors.Is(err, module.ErrEntryNotFound) {
		t.Errorf("missing revision err = %v, want ErrEntryNotFound", err)
	}
}

// Delete moves the entry to the trash: its history stays stored (a restore brings it back) but cannot be read.
func TestDeleteKeepsHistory(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	en := e.publish(t, e.create(t, "a"), 7, "")
	en = e.publish(t, e.edit(t, en, 8, "b", "Hello"), 7, "")
	if _, err := e.coll().Delete(ctx, e.site.ID, en.ID, en.Version, 8); err != nil {
		t.Fatal(err)
	}
	var revs, slugs int
	e.c.db.QueryRow(`SELECT count(*) FROM content_revisions WHERE entry_id = ?`, en.ID).Scan(&revs)
	e.c.db.QueryRow(`SELECT count(*) FROM content_slugs WHERE entry_id = ?`, en.ID).Scan(&slugs)
	if revs != 2 || slugs != 1 {
		t.Errorf("after delete: %d revisions, %d slugs; want 2 and 1", revs, slugs)
	}
	if _, err := e.coll().History(ctx, e.site.ID, en.ID); !errors.Is(err, module.ErrEntryNotFound) {
		t.Errorf("History of a deleted entry err = %v", err)
	}
}

func TestPutDraftKeepsLive(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	if _, err := e.c.Put(ctx, e.input("about", "published")); err != nil {
		t.Fatal(err)
	}
	in := e.input("about", "draft")
	in.Fields = json.RawMessage(`{"title":"Draft"}`)
	got, err := e.c.Put(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	live, err := e.c.Published(ctx, e.site.ID, "test.doc", "en", "about")
	if err != nil || string(live.Fields) != `{"title":"Hello"}` {
		t.Fatalf("live = %s, %v; want the published copy", live.Fields, err)
	}
	c, err := e.coll().Get(ctx, e.site.ID, got.ID)
	if err != nil || c.Status != "published" || !c.Changed || string(c.Fields) != `{"title":"Draft"}` {
		t.Errorf("entry = %+v, %v", c, err)
	}
}

func TestPutMatchesLiveSlug(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	first, err := e.c.Put(ctx, e.input("about", "published"))
	if err != nil {
		t.Fatal(err)
	}
	cur, _ := e.coll().Get(ctx, e.site.ID, first.ID)
	e.edit(t, cur, 7, "about-new", "Renamed")

	in := e.input("about", "draft")
	in.CreateOnly = true
	if _, err := e.c.Put(ctx, in); !errors.Is(err, ErrExists) {
		t.Errorf("create-only put on a live slug err = %v, want ErrExists", err)
	}
	in.CreateOnly = false
	got, err := e.c.Put(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	var n int
	e.c.db.QueryRow(`SELECT count(*) FROM content_entries`).Scan(&n)
	if got.ID != first.ID || n != 1 || got.Slug != "about" {
		t.Errorf("put matched %q (slug %q), %d entries; want %q", got.ID, got.Slug, n, first.ID)
	}
}

func TestPutPublishWritesVersion(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	first, err := e.c.Put(ctx, e.input("about", "published"))
	if err != nil {
		t.Fatal(err)
	}
	// The same file again changes nothing: no new version, no new entry version.
	again, err := e.c.Put(ctx, e.input("about", "published"))
	if err != nil {
		t.Fatal(err)
	}
	if again.PublishedVersion != 1 || !again.UpdatedAt.Equal(first.UpdatedAt) || len(e.history(t, first.ID)) != 1 {
		t.Errorf("unchanged put: version %d updated %v (was %v)", again.PublishedVersion, again.UpdatedAt, first.UpdatedAt)
	}
	in := e.input("about", "published")
	in.Fields = json.RawMessage(`{"title":"Second"}`)
	got, err := e.c.Put(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if got.PublishedVersion != 2 || got.DocID != got.ID {
		t.Errorf("entry = version %d doc %q", got.PublishedVersion, got.DocID)
	}
	live, err := e.c.Published(ctx, e.site.ID, "test.doc", "en", "about")
	if err != nil || string(live.Fields) != `{"title":"Second"}` {
		t.Errorf("live = %s, %v", live.Fields, err)
	}
	h := e.history(t, got.ID)
	if h[0].N != 2 || h[0].CreatedBy != nil {
		t.Errorf("version by CLI = %+v, want n 2 by nobody", h[0])
	}
}

func TestDuplicateBlockIDRefused(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	dup := `[{"id":"aaaaaa1111","type":"paragraph","data":{"spans":[{"text":"a"}]}},
		{"id":"aaaaaa1111","type":"paragraph","data":{"spans":[{"text":"b"}]}}]`
	_, err := e.coll().Create(ctx, e.save("dup", dup))
	if got := pointers(t, err); got["/blocks/1/id"] == "" || len(got) != 1 {
		t.Errorf("Create pointers = %v, want only /blocks/1/id", got)
	}
	made := e.create(t, "ok")
	in := e.save("ok", dup)
	in.Version = made.Version
	_, err = e.coll().Update(ctx, made.ID, in)
	if got := pointers(t, err); got["/blocks/1/id"] == "" {
		t.Errorf("Update pointers = %v", got)
	}
	bad := e.save("bad", `[{"id":"BAD!","type":"paragraph","data":{"spans":[{"text":"a"}]}}]`)
	if _, err := e.coll().Create(ctx, bad); pointers(t, err)["/blocks/0/id"] == "" {
		t.Errorf("malformed id accepted: %v", err)
	}

	in2 := e.input("dup", "draft")
	b := blocks.Block{ID: "aaaaaa1111", Type: "paragraph", Data: json.RawMessage(`{"spans":[{"text":"a"}]}`)}
	in2.Blocks = []blocks.Block{b, b}
	if _, err := e.c.Put(ctx, in2); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Errorf("Put err = %v, want duplicate block id", err)
	}
}

func TestMissingBlockIDsAssigned(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	made := e.create(t, "ids") // paraJSON has no id
	var bs []blocks.Block
	if err := json.Unmarshal(made.Blocks, &bs); err != nil || len(bs) != 1 || !hex10.MatchString(bs[0].ID) {
		t.Fatalf("blocks = %s, want a generated id", made.Blocks)
	}
	// A given id is kept as sent.
	keep := e.save("keep", `[{"id":"mine1234","type":"paragraph","data":{"spans":[{"text":"a"}]}}]`)
	got, err := e.coll().Create(ctx, keep)
	if err != nil {
		t.Fatal(err)
	}
	if string(got.Blocks) != string(keep.Blocks) {
		t.Errorf("blocks = %s, want unchanged %s", got.Blocks, keep.Blocks)
	}
	// Put assigns ids too, and a forced put of the same id-less blocks keeps them.
	p, err := e.c.Put(ctx, e.input("viaput", "published"))
	if err != nil || len(p.Blocks) != 1 || !hex10.MatchString(p.Blocks[0].ID) {
		t.Fatalf("Put blocks = %+v, %v", p.Blocks, err)
	}
	in := e.input("viaput", "published")
	in.Blocks = append(in.Blocks, blocks.Block{Type: "paragraph", Data: json.RawMessage(`{"spans":[{"text":"two"}]}`)})
	p2, err := e.c.Put(ctx, in)
	if err != nil || len(p2.Blocks) != 2 || p2.Blocks[0].ID != p.Blocks[0].ID || !hex10.MatchString(p2.Blocks[1].ID) {
		t.Errorf("forced Put blocks = %+v (was %+v), %v", p2.Blocks, p.Blocks, err)
	}
}

// Publish and unpublish never take over the draft's author: a write by the person who
// wrote the text must not look like a write over someone else's draft.
func TestPublishAndUnpublishKeepDraftAuthor(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	clock := time.Date(2026, 11, 16, 9, 0, 0, 0, time.UTC)
	e.c.now = func() time.Time { return clock }
	tick := func(d time.Duration) { clock = clock.Add(d) }
	en := e.create(t, "about") // by 7
	tick(time.Minute)
	en = e.edit(t, en, 7, "about", "A1")
	tick(time.Minute)
	pub := e.publish(t, en, 8, "")
	if pub.UpdatedBy == nil || *pub.UpdatedBy != 7 || pub.Version == en.Version {
		t.Errorf("after publish by 8: updatedBy = %v, version %q (was %q); want 7 and a new version", pub.UpdatedBy, pub.Version, en.Version)
	}
	tick(time.Minute)
	en = e.edit(t, pub, 7, "about", "A2")
	tick(time.Minute)
	down, err := e.coll().Unpublish(ctx, e.site.ID, en.ID, en.Version, 8)
	if err != nil {
		t.Fatal(err)
	}
	if down.UpdatedBy == nil || *down.UpdatedBy != 7 || down.Version == en.Version {
		t.Errorf("after unpublish by 8: updatedBy = %v, version %q; want 7 and a new version", down.UpdatedBy, down.Version)
	}
	// A writes again soon: the draft is still A's, so nothing is kept.
	tick(time.Minute)
	en = e.edit(t, down, 7, "about", "A3")
	if cps := checkpoints(e.history(t, en.ID)); len(cps) != 0 {
		t.Fatalf("checkpoints = %+v, want none: B only unpublished A's draft", cps)
	}
	// Much later the age rule keeps A's text, by A.
	tick(11 * time.Minute)
	e.edit(t, en, 7, "about", "A4")
	cps := checkpoints(e.history(t, en.ID))
	if len(cps) != 1 || string(cps[0].Fields) != `{"title":"A3"}` || cps[0].CreatedBy == nil || *cps[0].CreatedBy != 7 {
		t.Errorf("checkpoints = %+v, want one of A3 by 7", cps)
	}
}

// tokenCols reads the token columns of entry id.
func (e env) tokenCols(t *testing.T, id string) (created, updated *int64) {
	t.Helper()
	var c, u sql.NullInt64
	if err := e.c.db.QueryRowContext(context.Background(),
		`SELECT created_by_token, updated_by_token FROM content_entries WHERE id = ?`, id).Scan(&c, &u); err != nil {
		t.Fatal(err)
	}
	return int64Ptr(c), int64Ptr(u)
}

func TestTokenWritesAttribution(t *testing.T) {
	e := newEnv(t)
	tokCtx := module.WithActor(context.Background(), module.Actor{UserID: 1, TokenID: 7})
	userCtx := module.WithActor(context.Background(), module.Actor{UserID: 1})
	save := func(ctx context.Context, en module.Entry, title string) module.Entry {
		t.Helper()
		in := e.save("about", string(en.Blocks))
		in.Version, in.By = en.Version, 1
		in.Fields = json.RawMessage(`{"title":"` + title + `"}`)
		got, err := e.coll().Update(ctx, en.ID, in)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	in := e.save("about", "["+paraJSON+"]")
	in.By = 1
	en, err := e.coll().Create(tokCtx, in)
	if err != nil {
		t.Fatal(err)
	}
	if c, u := e.tokenCols(t, en.ID); c == nil || *c != 7 || u == nil || *u != 7 {
		t.Fatalf("after create: tokens = %v %v, want 7 7", c, u)
	}
	if got := e.get(t, en.ID); got.UpdatedByToken == nil || *got.UpdatedByToken != 7 {
		t.Errorf("Entry.UpdatedByToken after create = %v, want 7", got.UpdatedByToken)
	}
	// The same user and token again: no checkpoint.
	en = save(tokCtx, en, "T1")
	en = save(tokCtx, en, "T2")
	if cps := checkpoints(e.history(t, en.ID)); len(cps) != 0 {
		t.Fatalf("same user and token: checkpoints = %+v, want none", cps)
	}
	// The same user without the token is another author: the token's text is kept.
	en = save(userCtx, en, "U1")
	cps := checkpoints(e.history(t, en.ID))
	if len(cps) != 1 || string(cps[0].Fields) != `{"title":"T2"}` || cps[0].CreatedByToken == nil || *cps[0].CreatedByToken != 7 {
		t.Fatalf("checkpoints = %+v, want one of T2 by token 7", cps)
	}
	if _, u := e.tokenCols(t, en.ID); u != nil {
		t.Errorf("updated_by_token = %v after a write without token, want NULL", *u)
	}
	if got := e.get(t, en.ID); got.UpdatedByToken != nil {
		t.Errorf("Entry.UpdatedByToken = %v after a write without token, want nil", *got.UpdatedByToken)
	}
	// Two writes without a token: nothing more is kept.
	save(userCtx, en, "U2")
	if cps := checkpoints(e.history(t, en.ID)); len(cps) != 1 {
		t.Errorf("checkpoints = %d after two plain writes, want 1", len(cps))
	}

	// Publish and translate through the token.
	en = e.get(t, en.ID)
	pub, err := e.coll().Publish(tokCtx, e.site.ID, en.ID, en.Version, "", 1)
	if err != nil {
		t.Fatal(err)
	}
	var version *module.Revision
	for _, r := range e.history(t, pub.ID) {
		if r.Kind == "version" {
			r := r
			version = &r
		}
	}
	if version == nil || version.CreatedByToken == nil || *version.CreatedByToken != 7 {
		t.Errorf("version revision = %+v, want created_by_token 7", version)
	}
	e.addLocale(t, "uk")
	tr, err := e.coll().Translate(tokCtx, e.site.ID, pub.ID, "uk", "copy", 1)
	if err != nil {
		t.Fatal(err)
	}
	if c, u := e.tokenCols(t, tr.ID); c == nil || *c != 7 || u == nil || *u != 7 {
		t.Errorf("translation tokens = %v %v, want 7 7", c, u)
	}
}
