package taxonomy_test

import (
	"context"
	"encoding/json"
	"testing"

	"openholm.com/modules/taxonomy"
)

func TestMemoLoadsOnce(t *testing.T) {
	e := newEnv(t)
	a := e.term(t, topics, "a", "A")
	b := e.term(t, topics, "b", "B")
	fields, _ := json.Marshal(map[string]any{"topics": []string{a.DocID, b.DocID}})
	terms := func(ctx context.Context) {
		t.Helper()
		got, err := e.tax.TermsOf(ctx, e.site.ID, "test.note", "topics", "en", fields, true)
		if err != nil || len(got) != 2 {
			t.Fatalf("TermsOf = %v, %v", got, err)
		}
	}

	// Without a memo every call loads the vocabulary.
	n := taxonomy.Loads(e.tax)
	for range 3 {
		terms(context.Background())
	}
	if got := taxonomy.Loads(e.tax) - n; got != 3 {
		t.Errorf("loads without a memo = %d, want 3", got)
	}

	// Within one memo the vocabulary loads once, whatever reads it; a second WithMemo keeps the first memo.
	ctx := taxonomy.WithMemo(context.Background())
	n = taxonomy.Loads(e.tax)
	for range 3 {
		terms(ctx)
	}
	terms(taxonomy.WithMemo(ctx))
	if _, err := e.tax.Tree(ctx, e.site.ID, topics, "en", true); err != nil {
		t.Fatal(err)
	}
	if p, ok := e.tax.TermPath(ctx, e.site.ID, topics, a.DocID, "en", taxonomy.Nested); !ok || p != "/a" {
		t.Errorf("TermPath = %q, %v", p, ok)
	}
	if got := taxonomy.Loads(e.tax) - n; got != 1 {
		t.Errorf("loads within a memo = %d, want 1", got)
	}

	// Another memo (another request) reads again and sees what changed.
	e.move(t, topics, b.DocID, a.DocID, 0)
	ctx = taxonomy.WithMemo(context.Background())
	if p, ok := e.tax.TermPath(ctx, e.site.ID, topics, b.DocID, "en", taxonomy.Nested); !ok || p != "/a/b" {
		t.Errorf("TermPath in a new memo = %q, %v", p, ok)
	}
}
