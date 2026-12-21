package taxonomy_test

import (
	"context"
	"fmt"
	"io"
	"slices"
	"testing"

	"openholm.com/modules/taxonomy"
)

func (e env) notes() string { return fmt.Sprintf("/sites/%d/collections/test.note/entries", e.site.ID) }

// note creates a draft note in the default language with fields.
func (e env) note(t *testing.T, slug string, fields map[string]any) entry {
	t.Helper()
	return decode[entry](t, e.api("POST", e.notes(), map[string]any{"slug": slug, "fields": fields}), 201)
}

// editNote replaces the draft of note x with fields, its slug kept.
func (e env) editNote(t *testing.T, x entry, fields map[string]any) entry {
	t.Helper()
	return decode[entry](t, e.api("PUT", e.notes()+"/"+x.ID, map[string]any{
		"slug": x.Slug, "fields": fields, "version": x.Version,
	}), 200)
}

func (e env) publishNote(t *testing.T, x entry) entry {
	t.Helper()
	return decode[entry](t, e.api("POST", e.notes()+"/"+x.ID+"/publish", map[string]any{"version": x.Version}), 200)
}

func (e env) unpublishNote(t *testing.T, x entry) entry {
	t.Helper()
	return decode[entry](t, e.api("POST", e.notes()+"/"+x.ID+"/unpublish", map[string]any{"version": x.Version}), 200)
}

// liveNote creates and publishes a note with fields.
func (e env) liveNote(t *testing.T, slug string, fields map[string]any) entry {
	t.Helper()
	return e.publishNote(t, e.note(t, slug, fields))
}

// translateNote adds note x in locale with slug and fields, published.
func (e env) translateNote(t *testing.T, x entry, locale, slug string, fields map[string]any) entry {
	t.Helper()
	tr := decode[entry](t, e.api("POST", e.notes()+"/"+x.ID+"/translations", map[string]any{"locale": locale, "mode": "empty"}), 201)
	tr.Slug = slug
	return e.publishNote(t, e.editNote(t, tr, fields))
}

// trashNote moves every language of note x to the trash and returns the trash id.
func (e env) trashNote(t *testing.T, x entry) string {
	t.Helper()
	out := decode[struct {
		TrashID string `json:"trashId"`
	}](t, e.api("DELETE", fmt.Sprintf("%s/%s?version=%s&all=true", e.notes(), x.ID, x.Version), nil), 200)
	return out.TrashID
}

// links lists the stored links of entry id from its draft (live false) or its live copy, as "field:term doc" in
// field and position order.
func (e env) links(t *testing.T, id string, live bool) []string {
	t.Helper()
	rows, err := e.db.QueryContext(context.Background(),
		`SELECT field, term_doc FROM taxonomy_links WHERE entry_id = ? AND live = ? ORDER BY field, pos`, id, live)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var f, d string
		if err := rows.Scan(&f, &d); err != nil {
			t.Fatal(err)
		}
		out = append(out, f+":"+d)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// linksTo counts the stored links to term doc.
func (e env) linksTo(t *testing.T, doc string) int {
	t.Helper()
	var n int
	if err := e.db.QueryRowContext(context.Background(),
		`SELECT count(*) FROM taxonomy_links WHERE term_doc = ?`, doc).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func want(t *testing.T, what string, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s = %v, want %v", what, got, want)
	}
}

func TestIndexDraftAndLive(t *testing.T) {
	e := newEnv(t)
	a := e.term(t, labels, "a", "A")
	b := e.term(t, labels, "b", "B")
	n := e.note(t, "n", map[string]any{"title": "N", "labels": []string{a.DocID, b.DocID}})
	want(t, "draft links", e.links(t, n.ID, false), []string{"labels:" + a.DocID, "labels:" + b.DocID})
	want(t, "live links", e.links(t, n.ID, true), []string{})

	n = e.publishNote(t, n)
	want(t, "live links after publish", e.links(t, n.ID, true), []string{"labels:" + a.DocID, "labels:" + b.DocID})

	n = e.editNote(t, n, map[string]any{"title": "N", "labels": []string{b.DocID}})
	want(t, "draft links after edit", e.links(t, n.ID, false), []string{"labels:" + b.DocID})
	want(t, "live links after edit", e.links(t, n.ID, true), []string{"labels:" + a.DocID, "labels:" + b.DocID})

	e.unpublishNote(t, n)
	want(t, "live links after unpublish", e.links(t, n.ID, true), []string{})
	want(t, "draft links after unpublish", e.links(t, n.ID, false), []string{"labels:" + b.DocID})
}

func TestIndexKeepsOrderAndSkipsForeignIDs(t *testing.T) {
	e := newEnv(t)
	a := e.term(t, topics, "a", "A")
	b := e.term(t, topics, "b", "B")
	l := e.term(t, labels, "l", "L")
	// A label's id in the topics field and an unknown id are not terms of that vocabulary.
	n := e.note(t, "n", map[string]any{"title": "N", "topics": []string{b.DocID, l.DocID, "nope", a.DocID}})
	want(t, "draft links", e.links(t, n.ID, false), []string{"topics:" + b.DocID, "topics:" + a.DocID})
}

func TestTrashedEntryNotCounted(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	a := e.term(t, labels, "a", "A")
	n := e.liveNote(t, "n", map[string]any{"title": "N", "labels": []string{a.DocID}})
	count := func(live bool) int {
		t.Helper()
		tree, err := e.tax.Tree(ctx, e.site.ID, labels, "en", live)
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range tree {
			if x.Doc == a.DocID {
				return x.Count
			}
		}
		t.Fatalf("term %s not in the tree", a.DocID)
		return 0
	}
	if c := count(true); c != 1 {
		t.Fatalf("live count = %d, want 1", c)
	}
	trashID := e.trashNote(t, n)
	if c := count(true); c != 0 {
		t.Errorf("live count in the trash = %d, want 0", c)
	}
	if c := count(false); c != 0 {
		t.Errorf("draft count in the trash = %d, want 0", c)
	}
	want(t, "draft links kept in the trash", e.links(t, n.ID, false), []string{"labels:" + a.DocID})

	e.trashItem(t, "restore", "test.note", trashID)
	if c := count(false); c != 1 {
		t.Errorf("draft count after restore = %d, want 1", c)
	}
	if c := count(true); c != 0 {
		t.Errorf("live count after restore (a draft) = %d, want 0", c)
	}

	restored := decode[entry](t, e.api("GET", e.notes()+"/"+n.ID, nil), 200)
	trashID = e.trashNote(t, restored)
	e.trashItem(t, "purge", "test.note", trashID)
	if got := e.linksTo(t, a.DocID); got != 0 {
		t.Errorf("links after purge = %d, want 0", got)
	}
}

func TestPurgedTermDropsLinks(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	a := e.term(t, labels, "a", "A")
	b := e.term(t, labels, "b", "B")
	n := e.liveNote(t, "n", map[string]any{"title": "N", "labels": []string{a.DocID, b.DocID}})

	trashID := e.trash(t, labels, a, true)
	if _, _, err := e.tax.EntriesOf(ctx, e.site.ID, labels, a.DocID, "en", true, 0, 0); err == nil {
		t.Error("EntriesOf a trashed term: no error")
	}
	if got := e.linksTo(t, a.DocID); got != 2 {
		t.Errorf("links of a trashed term = %d, want 2 (kept for a restore)", got)
	}

	e.trashOp(t, "purge", labels, trashID)
	if got := e.linksTo(t, a.DocID); got != 0 {
		t.Errorf("links of a purged term = %d, want 0", got)
	}
	want(t, "live links", e.links(t, n.ID, true), []string{"labels:" + b.DocID})

	// The draft still names the purged id; a save does not bring its link back.
	e.editNote(t, n, map[string]any{"title": "N2", "labels": []string{a.DocID, b.DocID}})
	want(t, "draft links after save", e.links(t, n.ID, false), []string{"labels:" + b.DocID})
}

func TestTermEventsDropCache(t *testing.T) {
	e := newEnv(t)
	tag := "taxonomy:" + topics
	a := e.term(t, topics, "a", "A")
	b := e.term(t, topics, "b", "B")

	e.drops.take()
	e.move(t, topics, b.DocID, a.DocID, 0)
	if got := e.drops.take(); !slices.Contains(got, tag) {
		t.Errorf("move dropped %v, want %s", got, tag)
	}

	c := e.draft(t, topics, "c", "C")
	if got := e.drops.take(); !slices.Contains(got, tag) {
		t.Errorf("a new draft term dropped %v, want %s", got, tag)
	}
	e.publish(t, topics, c)
	if got := e.drops.take(); !slices.Contains(got, tag) {
		t.Errorf("publishing a term dropped %v, want %s", got, tag)
	}
	a = e.update(t, topics, a, "a", "A2")
	if got := e.drops.take(); !slices.Contains(got, tag) {
		t.Errorf("saving a term dropped %v, want %s", got, tag)
	}
	e.trash(t, topics, a, true)
	if got := e.drops.take(); !slices.Contains(got, tag) {
		t.Errorf("trashing a term dropped %v, want %s", got, tag)
	}
}

func TestTermsFieldsWalk(t *testing.T) {
	field := func(vocab string) string { return taxonomy.Field(taxonomy.FieldOpts{Vocabulary: vocab}) }
	schema := `{
  "$defs": {"tags": ` + field("x_tags") + `, "meta": {"type": "object", "properties": {"cats": ` + field("x_cats") + `}}},
  "type": "object",
  "properties": {
    "title": {"type": "string"},
    "tags": {"$ref": "#/$defs/tags"},
    "meta": {"$ref": "#/$defs/meta"},
    "self": {"$ref": "#"},
    "list": {"type": "array", "items": {"type": "object", "properties": {"inner": ` + field("x_inner") + `}}}
  },
  "allOf": [{"properties": {"extra": ` + field("x_extra") + `}}]
}`
	want(t, "terms fields", taxonomy.TermsFieldNames(schema), []string{"extra=x_extra", "meta.cats=x_cats", "tags=x_tags"})
}

func (e env) posts() string { return fmt.Sprintf("/sites/%d/collections/test.post/entries", e.site.ID) }

// post creates a draft post in the default language with fields.
func (e env) post(t *testing.T, slug string, fields map[string]any) entry {
	t.Helper()
	return decode[entry](t, e.api("POST", e.posts(), map[string]any{"slug": slug, "fields": fields}), 201)
}

// editPost replaces the draft of post x with fields, its slug kept.
func (e env) editPost(t *testing.T, x entry, fields map[string]any) entry {
	t.Helper()
	return decode[entry](t, e.api("PUT", e.posts()+"/"+x.ID, map[string]any{
		"slug": x.Slug, "fields": fields, "version": x.Version,
	}), 200)
}

// postOp runs op (publish, unpublish) on post x.
func (e env) postOp(t *testing.T, op string, x entry) entry {
	t.Helper()
	return decode[entry](t, e.api("POST", e.posts()+"/"+x.ID+"/"+op, map[string]any{"version": x.Version}), 200)
}

// translatePost adds post x in locale with slug and fields, published.
func (e env) translatePost(t *testing.T, x entry, locale, slug string, fields map[string]any) entry {
	t.Helper()
	tr := decode[entry](t, e.api("POST", e.posts()+"/"+x.ID+"/translations", map[string]any{"locale": locale, "mode": "empty"}), 201)
	tr.Slug = slug
	return e.postOp(t, "publish", e.editPost(t, tr, fields))
}

// entriesOf lists the entries in locale linked to term doc of vocab (or below it), live or draft.
func (e env) entriesOf(t *testing.T, vocab, doc, locale string, live bool) []string {
	t.Helper()
	ids, _, err := e.tax.EntriesOf(context.Background(), e.site.ID, vocab, doc, locale, live, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	return ids
}

// A shared terms field has one value per document, owned by the default language (en here): every language row of
// the document is linked by it, and follows the default row's draft, live copy, unpublish, trash and restore. A
// per-language terms field stays each row's own.
func TestSharedFieldIndexedForEveryLanguage(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	taxonomy.SetStdout(e.tax, io.Discard)
	a := e.term(t, topics, "a", "A")
	b := e.term(t, topics, "b", "B")
	x := e.term(t, labels, "x", "X")
	y := e.term(t, labels, "y", "Y")
	en := e.postOp(t, "publish", e.post(t, "p", map[string]any{"title": "P", "cat": []string{a.DocID}, "tags": []string{x.DocID}}))
	uk := e.translatePost(t, en, "uk", "p-uk", map[string]any{"title": "П", "tags": []string{y.DocID}})

	want(t, "A uk live", e.entriesOf(t, topics, a.DocID, "uk", true), []string{uk.ID})
	want(t, "A uk draft", e.entriesOf(t, topics, a.DocID, "uk", false), []string{uk.ID})
	want(t, "A en live", e.entriesOf(t, topics, a.DocID, "en", true), []string{en.ID})
	want(t, "X uk live", e.entriesOf(t, labels, x.DocID, "uk", true), []string{})
	want(t, "Y uk live", e.entriesOf(t, labels, y.DocID, "uk", true), []string{uk.ID})
	want(t, "Y en live", e.entriesOf(t, labels, y.DocID, "en", true), []string{})

	// A draft of the default row moves the drafts of every row; the live copies stay.
	en = e.editPost(t, en, map[string]any{"title": "P", "cat": []string{b.DocID}, "tags": []string{x.DocID}})
	want(t, "B uk draft", e.entriesOf(t, topics, b.DocID, "uk", false), []string{uk.ID})
	want(t, "A uk live after the draft", e.entriesOf(t, topics, a.DocID, "uk", true), []string{uk.ID})

	en = e.postOp(t, "publish", en)
	want(t, "A uk live after publish", e.entriesOf(t, topics, a.DocID, "uk", true), []string{})
	want(t, "B uk live after publish", e.entriesOf(t, topics, b.DocID, "uk", true), []string{uk.ID})
	want(t, "Y uk live after publish", e.entriesOf(t, labels, y.DocID, "uk", true), []string{uk.ID})
	want(t, "X uk live after publish", e.entriesOf(t, labels, x.DocID, "uk", true), []string{})

	// The default row not live: the live translation has no category.
	en = e.postOp(t, "unpublish", en)
	want(t, "B uk live after unpublish", e.entriesOf(t, topics, b.DocID, "uk", true), []string{})
	want(t, "B uk draft after unpublish", e.entriesOf(t, topics, b.DocID, "uk", false), []string{uk.ID})
	en = e.postOp(t, "publish", en)
	want(t, "B uk live after republish", e.entriesOf(t, topics, b.DocID, "uk", true), []string{uk.ID})

	// The default row in the trash: the translation has no category until it comes back.
	trashID := decode[struct {
		TrashID string `json:"trashId"`
	}](t, e.api("DELETE", fmt.Sprintf("%s/%s?version=%s", e.posts(), en.ID, en.Version), nil), 200).TrashID
	want(t, "B uk live with the default row trashed", e.entriesOf(t, topics, b.DocID, "uk", true), []string{})
	want(t, "B uk draft with the default row trashed", e.entriesOf(t, topics, b.DocID, "uk", false), []string{})
	want(t, "Y uk live with the default row trashed", e.entriesOf(t, labels, y.DocID, "uk", true), []string{uk.ID})
	// A restore brings the default row back as a draft: the translation's draft has the category again, its live
	// copy once the default row is published.
	e.trashItem(t, "restore", "test.post", trashID)
	want(t, "B uk draft after restore", e.entriesOf(t, topics, b.DocID, "uk", false), []string{uk.ID})
	want(t, "B uk live after restore", e.entriesOf(t, topics, b.DocID, "uk", true), []string{})
	en = e.postOp(t, "publish", decode[entry](t, e.api("GET", e.posts()+"/"+en.ID, nil), 200))
	want(t, "B uk live after restore and publish", e.entriesOf(t, topics, b.DocID, "uk", true), []string{uk.ID})

	// The reindex reads every row with the shared values of its default row.
	before := e.snapshot(t)
	if _, err := e.db.ExecContext(ctx, `DELETE FROM taxonomy_links`); err != nil {
		t.Fatal(err)
	}
	if err := e.app.RunCommand(ctx, []string{"taxonomy", "reindex"}); err != nil {
		t.Fatal(err)
	}
	want(t, "links after reindex", e.snapshot(t), before)
	want(t, "B uk live after reindex", e.entriesOf(t, topics, b.DocID, "uk", true), []string{uk.ID})
}
