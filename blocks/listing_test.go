package blocks

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"openholm.com/core/module"
	"openholm.com/core/site"
	"openholm.com/core/theme"
)

func siteRequestCtx(t *testing.T, rawURL string, s *site.Site, locale string) context.Context {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, rawURL, nil)
	ctx := req.Context()
	if s != nil {
		ctx = site.WithLocale(site.WithSite(ctx, *s), locale)
		req = req.WithContext(ctx)
	}
	req = module.WithSiteRequest(req, func(_ context.Context, key string, _ ...int) string {
		switch key {
		case "blocks.listing.search":
			return "Search"
		case "blocks.listing.searchPlaceholder":
			return "Search…"
		case "blocks.listing.searchSubmit":
			return "Find"
		case "blocks.listing.all":
			return "All"
		case "blocks.listing.reset":
			return "Reset filters"
		case "blocks.listing.empty":
			return "Nothing matches your filters."
		case "blocks.listing.emptyList":
			return "Nothing here yet."
		case "blocks.listing.prev":
			return "Previous"
		case "blocks.listing.next":
			return "Next"
		case "blocks.listing.pages":
			return "Pagination"
		case "blocks.listing.filters":
			return "Filters"
		}
		return key
	})
	return req.Context()
}

func TestListingSchemaOptions(t *testing.T) {
	m := New()
	if err := m.Listable("blog.post"); err != nil {
		t.Fatal(err)
	}
	if errs := m.Check(blk("listing", "", `{"type":"blog.post","limit":6,"search":true,"categories":true,"tags":true,"paging":true,"empty":"No posts found."}`)); len(errs) != 0 {
		t.Fatalf("valid listing options failed: %+v", errs)
	}
	if errs := m.Check(blk("listing", "", `{"type":"blog.post","empty":"`+strings.Repeat("a", 201)+`"}`)); len(errs) == 0 {
		t.Error("empty > 200 chars must fail validation")
	}
	if errs := m.Check(blk("listing", "", `{"type":"blog.post","unknown":true}`)); len(errs) == 0 {
		t.Error("unknown field must fail validation")
	}
	// empty is theme-overridable text (x-openholm-theme-text) but excluded from page Summary/Plain.
	if got := m.ThemeTexts("listing"); len(got) != 1 || got[0] != "empty" {
		t.Errorf("ThemeTexts(listing) = %v, want [empty]", got)
	}
	vs, err := m.Views([]Block{blk("listing", "", `{"type":"blog.post","empty":"No matches"}`)}, ViewOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got := m.Plain(vs); got != "" {
		t.Errorf("Plain(listing with empty) = %q, want empty", got)
	}
}

func TestListingInteractiveParamsAndMultiBlock(t *testing.T) {
	m := New()
	if err := m.Listable("blog.post"); err != nil {
		t.Fatal(err)
	}
	if err := m.Listable("pages.page"); err != nil {
		t.Fatal(err)
	}
	s := site.Site{ID: 1, Host: "demo.test", DefaultLocale: "en", URLMode: site.URLUnprefixed}
	longQ := strings.Repeat("а", 120)
	ctx := siteRequestCtx(t, "/articles?q="+longQ+"&category=news&page=2&projects_q=cli&l3_page=3&utm_source=x", &s, "en")

	var queries []ListQuery
	listPage := func(q ListQuery) ListResult {
		queries = append(queries, q)
		switch q.Type {
		case "pages.page":
			return ListResult{Items: []ListItem{{Title: "Static", URL: "/static"}}, Total: 1}
		default:
			var filters []ListFilter
			if q.Categories {
				filters = append(filters, ListFilter{
					Field: "category", Param: "category", Label: "Categories", Tree: true,
					Selected: q.RawFilters["category"],
					Options: []ListFilterOption{
						{Slug: "news", Title: "News", Count: 3},
						{Slug: "guides", Title: "Guides", Count: 2},
					},
				})
			}
			return ListResult{
				Items:   []ListItem{{Title: "One", URL: "/blog/one"}},
				Total:   10,
				Filters: filters,
			}
		}
	}

	bs := []Block{
		// Static listing first: must NOT consume interactive slot #1.
		blk("listing", "", `{"type":"pages.page","limit":3}`),
		// Interactive #1: unprefixed params (q, category, page).
		blk("listing", "", `{"type":"blog.post","limit":2,"search":true,"categories":true,"paging":true}`),
		// Interactive #2 with anchor: projects_q, projects_page.
		blk("listing", "projects", `{"type":"blog.post","limit":4,"search":true,"paging":true}`),
		// Interactive #3 without anchor: l3_page.
		blk("listing", "", `{"type":"blog.post","limit":2,"paging":true}`),
	}

	vs, err := m.Views(bs, ViewOptions{Ctx: ctx, ListPage: listPage})
	if err != nil {
		t.Fatal(err)
	}
	if len(queries) != 4 {
		t.Fatalf("queries = %d, want 4", len(queries))
	}
	// Static listing has no ListingView.
	if vs[0].Data["listing"] != nil {
		t.Errorf("static listing should have nil ListingView, got %+v", vs[0].Data["listing"])
	}
	// Interactive #1: q capped at 100 runes, category=news, page=2.
	if len([]rune(queries[1].Query)) != maxListingQuery {
		t.Errorf("query rune len = %d, want %d", len([]rune(queries[1].Query)), maxListingQuery)
	}
	if queries[1].RawFilters["category"] != "news" || queries[1].Page != 2 {
		t.Errorf("listing #1 query = %+v", queries[1])
	}
	lv1, _ := vs[1].Data["listing"].(*ListingView)
	if lv1 == nil || !lv1.Active || lv1.ID != "listing-1" || lv1.QueryParam != "q" || lv1.Pager == nil || lv1.Pager.Page != 2 || lv1.Pager.Pages != 5 {
		t.Fatalf("lv1 = %+v", lv1)
	}
	// Listing #1's reset link keeps listing #2, #3 and utm_source, but drops q, category, page.
	if strings.Contains(lv1.ResetURL, "category=") || strings.Contains(lv1.ResetURL, "page=2") || !strings.Contains(lv1.ResetURL, "projects_q=cli") || !strings.Contains(lv1.ResetURL, "l3_page=3") {
		t.Errorf("lv1.ResetURL = %q", lv1.ResetURL)
	}
	// Listing #1's prev link drops page=1 for clean page 1 URL, preserves sibling params.
	if strings.Contains(lv1.Pager.Prev, "page=") || !strings.Contains(lv1.Pager.Prev, "projects_q=cli") {
		t.Errorf("lv1.Pager.Prev = %q", lv1.Pager.Prev)
	}
	// Listing #2: anchored prefix projects_.
	if queries[2].Query != "cli" || queries[2].Page != 1 {
		t.Errorf("listing #2 query = %+v", queries[2])
	}
	lv2, _ := vs[2].Data["listing"].(*ListingView)
	if lv2 == nil || !lv2.Active || lv2.ID != "projects" || lv2.QueryParam != "projects_q" {
		t.Fatalf("lv2 = %+v", lv2)
	}
	// Listing #3: l3_ prefix.
	if queries[3].Page != 3 {
		t.Errorf("listing #3 page = %d, want 3", queries[3].Page)
	}
	lv3, _ := vs[3].Data["listing"].(*ListingView)
	if lv3 == nil || !lv3.Active || lv3.ID != "listing-3" {
		t.Fatalf("lv3 = %+v", lv3)
	}
	if !HasActiveListing(vs) {
		t.Error("HasActiveListing = false, want true")
	}
}

func TestListingUnrelatedQueryNotActive(t *testing.T) {
	m := New()
	if err := m.Listable("blog.post"); err != nil {
		t.Fatal(err)
	}
	ctx := siteRequestCtx(t, "/articles?utm_source=twitter&page=1", nil, "en")
	vs, err := m.Views([]Block{blk("listing", "", `{"type":"blog.post","limit":2,"search":true,"paging":true}`)}, ViewOptions{
		Ctx: ctx,
		ListPage: func(q ListQuery) ListResult {
			return ListResult{Items: []ListItem{{Title: "A", URL: "/a"}}, Total: 1}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if HasActiveListing(vs) {
		t.Error("unrelated query or page=1 must not mark listing active")
	}
}

func TestListingSupportsHidesUnusedOptions(t *testing.T) {
	m := New()
	if err := m.Listable("blog.post"); err != nil {
		t.Fatal(err)
	}
	m.supports = map[string]*theme.Supports{
		"minimal": {Blocks: map[string]theme.FieldList{"listing": {Names: []string{"type", "limit"}}}},
	}
	ctx := siteRequestCtx(t, "/articles?q=hello&page=2", nil, "en")
	var gotQ ListQuery
	vs, err := m.Views([]Block{blk("listing", "", `{"type":"blog.post","limit":5,"search":true,"paging":true,"empty":"Nothing"}`)}, ViewOptions{
		Ctx:   ctx,
		Theme: "minimal",
		ListPage: func(q ListQuery) ListResult {
			gotQ = q
			return ListResult{}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if gotQ.Search || gotQ.Paging || gotQ.Query != "" || gotQ.Page != 1 {
		t.Errorf("unsupported options leaked to query: %+v", gotQ)
	}
	if vs[0].Data["listing"] != nil {
		t.Errorf("unsupported options produced ListingView: %+v", vs[0].Data["listing"])
	}
}

func TestListingDefaultTemplateInteractive(t *testing.T) {
	m := New()
	if err := m.Listable("blog.post"); err != nil {
		t.Fatal(err)
	}
	th := loadTheme(t, nil)
	ctx := siteRequestCtx(t, "/articles?q=go&category=news&page=2", nil, "en")
	vs, err := m.Views([]Block{blk("listing", "", `{"type":"blog.post","limit":1,"search":true,"categories":true,"paging":true,"empty":"No articles."}`)}, ViewOptions{
		Ctx: ctx,
		ListPage: func(q ListQuery) ListResult {
			return ListResult{
				Items: nil,
				Total: 0,
				Filters: []ListFilter{{
					Field: "category", Param: "category", Label: "Categories", Tree: true, Selected: "news",
					Options: []ListFilterOption{{Slug: "news", Title: "News", Count: 2}},
				}},
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	html := run(t, th, "block/listing", vs[0])
	for _, want := range []string{
		`<div class="listing-block" id="listing-1">`,
		`<form class="listing-search" method="get" action="/articles#listing-1">`,
		`<input type="hidden" name="category" value="news">`,
		`<input type="search" name="q" value="go"`,
		`<nav class="listing-filter listing-filter-category" aria-label="Categories">`,
		`aria-current="true">News <span class="listing-count">2</span></a>`,
		`<a class="listing-reset" href="/articles#listing-1">Reset filters</a>`,
		`<p class="listing-empty">No articles.</p>`,
		`<nav class="pager listing-pager" aria-label="Pagination">`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("missing %q in:\n%s", want, html)
		}
	}
}
