package content

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"openholm.com/modules/blocks"
)

func TestListPageSearchFilterAndPaging(t *testing.T) {
	e := newEnv(t)
	ctx := WithURLMemo(context.Background())
	clock := time.Date(2026, 11, 18, 10, 0, 0, 0, time.UTC)
	e.c.now = func() time.Time { return clock }

	put := func(slug, title, desc string, at time.Duration) Entry {
		t.Helper()
		clock = time.Date(2026, 11, 18, 10, 0, 0, 0, time.UTC).Add(at)
		in := e.input(slug, StatusPublished)
		in.Fields = json.RawMessage(`{"title":` + mustJSON(title) + `,"description":` + mustJSON(desc) + `}`)
		en, err := e.c.Put(ctx, in)
		if err != nil {
			t.Fatal(err)
		}
		return en
	}
	// Make test.doc carry a description field too.
	e.c.mu.Lock()
	e.c.descs["test.doc"] = "description"
	e.c.mu.Unlock()

	e1 := put("go-guide", "Go Guide", "Learn Go modules", 1*time.Minute)
	e2 := put("rust-intro", "Rust Intro", "Systems programming", 2*time.Minute)
	e3 := put("go-cms", "Openholm CMS", "Fast Go server", 3*time.Minute)
	hostPage := put("catalogue", "Catalogue", "Listing host", 4*time.Minute)

	// Wire synthetic taxonomy filter groups (tree categories + flat tags).
	e.c.SetTaxonomyListing(func(_ context.Context, _ int64, typ, _ string) ([]ListingFilterGroup, error) {
		if typ != "test.doc" {
			return nil, nil
		}
		return []ListingFilterGroup{
			{
				Field: "category", Vocab: "test_categories", Label: "Categories", Tree: true,
				Terms: []ListingFilterTerm{
					{Doc: "cat-dev", Slug: "dev", Title: "Dev", EntryIDs: map[string]struct{}{e1.ID: {}, e2.ID: {}, e3.ID: {}}},
					{Doc: "cat-web", Slug: "web", Title: "Web", Depth: 1, EntryIDs: map[string]struct{}{e3.ID: {}}},
				},
			},
			{
				Field: "tags", Vocab: "test_tags", Label: "Tags", Tree: false,
				Terms: []ListingFilterTerm{
					{Doc: "tag-go", Slug: "go", Title: "Go", EntryIDs: map[string]struct{}{e1.ID: {}, e3.ID: {}}},
				},
			},
		}, nil
	})

	lp := e.c.ListPage(ctx, e.site, hostPage, Reads{})

	// Multi-token case-insensitive search matches title + description, skips host page.
	res := lp(blocks.ListQuery{Type: "test.doc", Limit: 10, Page: 1, Search: true, Query: "fast GO"})
	if res.Total != 1 || len(res.Items) != 1 || res.Items[0].Title != "Openholm CMS" {
		t.Fatalf("search result = %+v, want [Openholm CMS]", res)
	}

	// Taxonomy filter: category=dev AND tag=go (singularized from field "tags") -> 2 items, paged 1 per page.
	res = lp(blocks.ListQuery{
		Type: "test.doc", Limit: 1, Page: 2, Categories: true, Tags: true, Paging: true,
		RawFilters: map[string]string{"category": "dev", "tag": "go"},
	})
	if res.Total != 2 || len(res.Items) != 1 || res.Items[0].Title != "Go Guide" {
		t.Fatalf("filtered page 2 = %+v, want [Go Guide] total 2", res)
	}
	if len(res.Filters) != 2 || res.Filters[0].Param != "category" || res.Filters[1].Param != "tag" {
		t.Fatalf("filters = %+v", res.Filters)
	}

	// Unknown filter slug yields 0 items while preserving Selected so Reset shows.
	res = lp(blocks.ListQuery{
		Type: "test.doc", Limit: 10, Page: 1, Categories: true,
		RawFilters: map[string]string{"category": "missing"},
	})
	if res.Total != 0 || len(res.Items) != 0 || len(res.Filters) != 1 || res.Filters[0].Selected != "missing" {
		t.Fatalf("unknown category result = %+v", res)
	}

	// List cache invalidates when a new entry is published.
	put("go-new", "Go New", "Fresh post", 5*time.Minute)
	freshCtx := WithURLMemo(context.Background())
	res = e.c.ListPage(freshCtx, e.site, hostPage, Reads{})(blocks.ListQuery{
		Type: "test.doc", Limit: 10, Page: 1, Search: true, Query: "fresh",
	})
	if res.Total != 1 || len(res.Items) != 1 || res.Items[0].Title != "Go New" {
		t.Fatalf("after publish cache invalidation = %+v, want [Go New]", res)
	}
}

func mustJSON(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
