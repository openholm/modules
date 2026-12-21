package taxonomy_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"testing"

	"openholm.com/modules/taxonomy"
)

func TestTermsOfFallsBackToDefault(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	x := e.term(t, labels, "x", "X") // en only
	y := e.term(t, labels, "y", "Y")
	e.translate(t, labels, y, "uk", "y-uk", "Ю")
	z := e.draft(t, labels, "z", "Z") // never published
	n := e.liveNote(t, "n", map[string]any{"title": "N"})
	fields := map[string]any{"title": "Н", "labels": []string{x.DocID, y.DocID, z.DocID}}
	e.translateNote(t, n, "uk", "n-uk", fields)
	raw, _ := json.Marshal(fields)

	got, err := e.tax.TermsOf(ctx, e.site.ID, "test.note", "labels", "uk", raw, true)
	if err != nil {
		t.Fatal(err)
	}
	wantTerms := []taxonomy.Term{
		{Doc: x.DocID, Title: "X", Slug: "x", Locale: "en", Live: true},
		{Doc: y.DocID, Title: "Ю", Slug: "y-uk", Locale: "uk", Live: true},
	}
	if !slices.Equal(got, wantTerms) {
		t.Errorf("live TermsOf uk = %+v, want %+v", got, wantTerms)
	}

	got, err = e.tax.TermsOf(ctx, e.site.ID, "test.note", "labels", "uk", raw, false)
	if err != nil {
		t.Fatal(err)
	}
	wantTerms = append(wantTerms, taxonomy.Term{Doc: z.DocID, Title: "Z", Slug: "z", Locale: "en"})
	if !slices.Equal(got, wantTerms) {
		t.Errorf("draft TermsOf uk = %+v, want %+v", got, wantTerms)
	}

	// The uk entry counts for the en-only term in the uk tree.
	tree, err := e.tax.Tree(ctx, e.site.ID, labels, "uk", true)
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	for _, tt := range tree {
		counts[tt.Doc] = tt.Count
	}
	if counts[x.DocID] != 1 || counts[y.DocID] != 1 {
		t.Errorf("uk counts = %v, want 1 for x and y", counts)
	}
	if _, ok := counts[z.DocID]; ok {
		t.Errorf("live tree lists the draft term z")
	}

	if _, err := e.tax.TermsOf(ctx, e.site.ID, "test.note", "nope", "uk", raw, true); !errors.Is(err, taxonomy.ErrNotFound) {
		t.Errorf("unknown field: err = %v, want ErrNotFound", err)
	}
}

func TestTermsOfPath(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	a := e.term(t, topics, "a", "A")
	b := e.term(t, topics, "b", "B")
	c := e.term(t, topics, "c", "C")
	e.move(t, topics, b.DocID, a.DocID, 0)
	e.move(t, topics, c.DocID, b.DocID, 0)
	raw, _ := json.Marshal(map[string]any{"title": "N", "topics": []string{c.DocID, a.DocID}})
	got, err := e.tax.TermsOf(ctx, e.site.ID, "test.note", "topics", "en", raw, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Path != "A › B" || got[1].Path != "" {
		t.Errorf("paths = %+v, want [A › B, \"\"]", got)
	}
}

// tree reads the tree of vocab in locale as "doc parent depth count children" lines in tree order.
func (e env) tree(t *testing.T, vocab, locale string, live bool) []string {
	t.Helper()
	tree, err := e.tax.Tree(context.Background(), e.site.ID, vocab, locale, live)
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, x := range tree {
		out = append(out, fmt.Sprintf("%s %s %d %d %d", x.Title, x.Parent, x.Depth, x.Count, x.Children))
	}
	return out
}

func TestTreeCountsIncludeDescendants(t *testing.T) {
	e := newEnv(t)
	a := e.term(t, topics, "a", "A")
	b := e.term(t, topics, "b", "B")
	e.term(t, topics, "c", "C")
	e.move(t, topics, b.DocID, a.DocID, 0)
	n1 := e.liveNote(t, "n1", map[string]any{"title": "N1", "topics": []string{b.DocID}})
	e.liveNote(t, "n2", map[string]any{"title": "N2", "topics": []string{a.DocID, b.DocID}})
	e.translateNote(t, n1, "uk", "n1-uk", map[string]any{"title": "Н1", "topics": []string{a.DocID}})
	e.note(t, "n3", map[string]any{"title": "N3", "topics": []string{b.DocID}}) // a draft

	want(t, "en live tree", e.tree(t, topics, "en", true), []string{
		"A  0 2 1",
		"B " + a.DocID + " 1 2 0",
		"C  0 0 0",
	})
	want(t, "en draft tree", e.tree(t, topics, "en", false), []string{
		"A  0 3 1",
		"B " + a.DocID + " 1 3 0",
		"C  0 0 0",
	})
	want(t, "uk live tree", e.tree(t, topics, "uk", true), []string{
		"A  0 1 1",
		"B " + a.DocID + " 1 0 0",
		"C  0 0 0",
	})
}

func TestEntriesOfIncludesDescendants(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	a := e.term(t, topics, "a", "A")
	b := e.term(t, topics, "b", "B")
	e.move(t, topics, b.DocID, a.DocID, 0)
	n1 := e.liveNote(t, "n1", map[string]any{"title": "N1", "topics": []string{a.DocID}})
	n2 := e.liveNote(t, "n2", map[string]any{"title": "N2", "topics": []string{b.DocID}})
	n3 := e.liveNote(t, "n3", map[string]any{"title": "N3", "topics": []string{a.DocID, b.DocID}})
	e.liveNote(t, "n4", map[string]any{"title": "N4"})
	e.note(t, "n5", map[string]any{"title": "N5", "topics": []string{b.DocID}}) // a draft

	page := func(doc string, live bool, limit, offset int) ([]string, int) {
		t.Helper()
		ids, total, err := e.tax.EntriesOf(ctx, e.site.ID, topics, doc, "en", live, limit, offset)
		if err != nil {
			t.Fatal(err)
		}
		return ids, total
	}
	ids, total := page(a.DocID, true, 2, 0)
	want(t, "A first page", ids, []string{n3.ID, n2.ID})
	if total != 3 {
		t.Errorf("A total = %d, want 3", total)
	}
	ids, _ = page(a.DocID, true, 2, 2)
	want(t, "A second page", ids, []string{n1.ID})
	// No limit, from an offset (no LIMIT in the query: the rows before the offset are skipped in Go).
	ids, total = page(a.DocID, true, 0, 1)
	want(t, "A from 1, no limit", ids, []string{n2.ID, n1.ID})
	if total != 3 {
		t.Errorf("A total from 1 = %d, want 3", total)
	}
	ids, _ = page(a.DocID, true, 0, 5)
	want(t, "A past the end", ids, []string{})
	ids, total = page(b.DocID, true, 0, 0)
	want(t, "B", ids, []string{n3.ID, n2.ID})
	if total != 2 {
		t.Errorf("B total = %d, want 2", total)
	}
	if _, total = page(b.DocID, false, 0, 0); total != 3 {
		t.Errorf("B draft total = %d, want 3", total)
	}
	if _, _, err := e.tax.EntriesOf(ctx, e.site.ID, topics, "nope", "en", true, 10, 0); !errors.Is(err, taxonomy.ErrNotFound) {
		t.Errorf("unknown term: err = %v, want ErrNotFound", err)
	}
}

func TestRelatedBySharedTerms(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	a := e.term(t, labels, "a", "A")
	b := e.term(t, labels, "b", "B")
	c := e.term(t, labels, "c", "C")
	n0 := e.liveNote(t, "n0", map[string]any{"title": "N0", "labels": []string{a.DocID, b.DocID, c.DocID}})
	n1 := e.liveNote(t, "n1", map[string]any{"title": "N1", "labels": []string{a.DocID}})
	n2 := e.liveNote(t, "n2", map[string]any{"title": "N2", "labels": []string{a.DocID, b.DocID}})
	n3 := e.liveNote(t, "n3", map[string]any{"title": "N3", "labels": []string{b.DocID, a.DocID}})
	e.note(t, "n4", map[string]any{"title": "N4", "labels": []string{c.DocID}}) // a draft
	e.liveNote(t, "n5", map[string]any{"title": "N5"})

	related := func(limit int) []string {
		t.Helper()
		ids, err := e.tax.Related(ctx, e.site.ID, n0.ID, limit)
		if err != nil {
			t.Fatal(err)
		}
		return ids
	}
	want(t, "related", related(10), []string{n3.ID, n2.ID, n1.ID})
	want(t, "related, limit 2", related(2), []string{n3.ID, n2.ID})
	e.trashNote(t, n3)
	want(t, "related, n3 in the trash", related(10), []string{n2.ID, n1.ID})
}

// snapshot reads every stored link as a line, sorted.
func (e env) snapshot(t *testing.T) []string {
	t.Helper()
	rows, err := e.db.QueryContext(context.Background(),
		`SELECT site_id, entry_id, doc_id, type, locale, vocabulary, field, term_doc, pos, live FROM taxonomy_links`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var site, pos int
		var live bool
		var entry, doc, typ, locale, vocab, field, term string
		if err := rows.Scan(&site, &entry, &doc, &typ, &locale, &vocab, &field, &term, &pos, &live); err != nil {
			t.Fatal(err)
		}
		out = append(out, fmt.Sprintf("%d %s %s %s %s %s %s %s %d %t", site, entry, doc, typ, locale, vocab, field, term, pos, live))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	slices.Sort(out)
	return out
}

func TestReindexMatchesEvents(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	taxonomy.SetStdout(e.tax, io.Discard)
	a := e.term(t, topics, "a", "A")
	b := e.term(t, topics, "b", "B")
	l := e.term(t, labels, "l", "L")
	live := e.liveNote(t, "live", map[string]any{"title": "Live", "topics": []string{a.DocID}, "labels": []string{l.DocID}})
	e.translateNote(t, live, "uk", "live-uk", map[string]any{"title": "Живий", "topics": []string{b.DocID}})
	changed := e.liveNote(t, "changed", map[string]any{"title": "Changed", "topics": []string{a.DocID, b.DocID}})
	e.editNote(t, changed, map[string]any{"title": "Changed", "topics": []string{b.DocID}, "labels": []string{l.DocID}})
	e.note(t, "draft", map[string]any{"title": "Draft", "labels": []string{l.DocID}})
	trashed := e.liveNote(t, "trashed", map[string]any{"title": "Trashed", "topics": []string{b.DocID}})
	e.trashNote(t, trashed)

	before := e.snapshot(t)
	if len(before) == 0 {
		t.Fatal("no links indexed")
	}
	// Drop every row the reindex rebuilds (the trashed entry's are kept: it cannot read them back) and leave a stale one.
	if _, err := e.db.ExecContext(ctx, `DELETE FROM taxonomy_links WHERE entry_id <> ?`, trashed.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.ExecContext(ctx,
		`INSERT INTO taxonomy_links (site_id, entry_id, doc_id, type, locale, vocabulary, field, term_doc, pos, live)
		 VALUES (?, ?, ?, 'test.note', 'en', ?, 'topics', 'stale', 0, TRUE)`, e.site.ID, live.ID, live.DocID, topics); err != nil {
		t.Fatal(err)
	}
	if err := e.app.RunCommand(ctx, []string{"taxonomy", "reindex", "--host", "t.localhost"}); err != nil {
		t.Fatal(err)
	}
	want(t, "links after reindex", e.snapshot(t), before)

	if err := e.app.RunCommand(ctx, []string{"taxonomy", "reindex"}); err != nil {
		t.Fatal(err)
	}
	want(t, "links after a reindex of every site", e.snapshot(t), before)
}
