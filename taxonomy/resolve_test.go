package taxonomy_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"openholm.com/modules/taxonomy"
)

func TestResolveExported(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	alpha := e.term(t, labels, "alpha", "Alpha")
	by := int64(1)

	// Dry run: nothing is written, the missing name is reported and gets a placeholder.
	dry, err := e.tax.Resolve(ctx, e.site, labels, "uk", []string{"alpha", "new"}, by, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(dry.Docs) != 2 || dry.Docs[0] != alpha.DocID || dry.Docs[1] != "(new #1)" || !slices.Equal(dry.Created, []string{"new"}) {
		t.Errorf("dry run = %+v", dry)
	}
	if n := len(e.treeAPI(t, e.api, labels, "").Terms); n != 1 {
		t.Errorf("%d terms after a dry run, want 1", n)
	}

	// For real: the existing term first, a new one second, live in the default language and in uk.
	got, err := e.tax.Resolve(ctx, e.site, labels, "uk", []string{"alpha", "new"}, by, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Docs) != 2 || got.Docs[0] != alpha.DocID || got.Docs[1] == alpha.DocID || !slices.Equal(got.Created, []string{"new"}) {
		t.Fatalf("resolve = %+v", got)
	}
	rows := e.stored(t, got.Docs[1])
	if len(rows) != 2 || rows["en"] != [2]string{"published", "new"} || rows["uk"] != [2]string{"published", "new"} {
		t.Errorf("rows of the new term = %v", rows)
	}

	// Again: both exist now, nothing is created.
	again, err := e.tax.Resolve(ctx, e.site, labels, "uk", []string{"alpha", "NEW"}, by, false)
	if err != nil || !slices.Equal(again.Docs, got.Docs) || len(again.Created) != 0 {
		t.Errorf("again = %+v, %v", again, err)
	}

	// A tree path creates its missing parents; a name twice keeps its place in Docs.
	tree, err := e.tax.Resolve(ctx, e.site, topics, "en", []string{"A/B", "A/B"}, by, false)
	if err != nil || len(tree.Docs) != 2 || tree.Docs[0] != tree.Docs[1] || !slices.Equal(tree.Created, []string{"A/B"}) {
		t.Errorf("tree = %+v, %v", tree, err)
	}

	// An unknown vocabulary, a language the site lacks and an invalid name are errors.
	if _, err := e.tax.Resolve(ctx, e.site, "nope", "en", []string{"x"}, by, false); !errors.Is(err, taxonomy.ErrNotFound) {
		t.Errorf("unknown vocabulary: %v", err)
	}
	if _, err := e.tax.Resolve(ctx, e.site, labels, "de", []string{"x"}, by, false); err == nil {
		t.Error("a language the site lacks: no error")
	}
	if _, err := e.tax.Resolve(ctx, e.site, labels, "en", []string{"  "}, by, false); err == nil {
		t.Error("an empty name: no error")
	}
}

func TestResolveExportedAmbiguous(t *testing.T) {
	e := newEnv(t)
	e.term(t, topics, "a", "A")
	e.term(t, topics, "b", "B")
	// The call would create A › Go and B › Go, so the plain "Go" is ambiguous: nothing is written.
	_, err := e.tax.Resolve(context.Background(), e.site, topics, "en", []string{"A/Go", "B/Go", "Go"}, 1, false)
	if err == nil {
		t.Fatal("no error for an ambiguous name")
	}
	if n := len(e.treeAPI(t, e.api, topics, "").Terms); n != 2 {
		t.Errorf("%d terms after an ambiguous resolve, want 2", n)
	}
}
