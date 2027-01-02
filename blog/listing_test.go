package blog

import (
	"net/http"
	"testing"
)

func TestListingBlockFiltersSearchPagingAndSEO(t *testing.T) {
	e := newEnv(t, "default")
	e.setting(t, "seo", map[string]any{"visible": true})

	catTech := e.term(t, catVocab, "tech", "Tech")
	catLife := e.term(t, catVocab, "life", "Life")
	tagGo := e.term(t, tagVocab, "go", "Go")
	tagSQL := e.term(t, tagVocab, "sql", "SQL")

	e.live(t, postType, "go-basics", fields{
		"title": "Go Basics", "summary": "Intro to Go", "date": "2026-11-01T10:00:00Z",
		"category": []string{catTech.DocID}, "tags": []string{tagGo.DocID},
	})
	e.live(t, postType, "go-sqlite", fields{
		"title": "Go with SQLite", "summary": "Database tips", "date": "2026-11-02T10:00:00Z",
		"category": []string{catTech.DocID}, "tags": []string{tagGo.DocID, tagSQL.DocID},
	})
	e.live(t, postType, "coffee", fields{
		"title": "Morning Coffee", "summary": "Brew notes", "date": "2026-11-03T10:00:00Z",
		"category": []string{catLife.DocID},
	})

	// Single interactive listing page.
	e.live(t, pagesType, "catalogue", fields{"title": "Catalogue"},
		map[string]any{"type": "listing", "data": map[string]any{
			"type": postType, "limit": 1, "search": true, "categories": true, "tags": true, "paging": true,
			"empty": "No posts match.",
		}},
	)

	// Two interactive listings on one page: first unprefixed, second anchored ("second_").
	e.live(t, pagesType, "two-lists", fields{"title": "Two Lists"},
		map[string]any{"type": "listing", "data": map[string]any{
			"type": postType, "limit": 1, "paging": true,
		}},
		map[string]any{"type": "listing", "anchor": "second", "data": map[string]any{
			"type": postType, "limit": 2, "search": true, "paging": true,
		}},
	)

	// 1. Clean unfiltered page: indexable, canonical on clean URL, page 1 of listing, controls visible.
	clean := e.body(t, "/catalogue")
	wantIn(t, clean,
		`<link rel="canonical" href="http://b.localhost/catalogue">`,
		`class="listing-block" id="listing-1"`,
		`class="listing-search"`,
		`class="listing-filter listing-filter-category"`,
		`class="listing-filter listing-filter-tags"`,
		`Morning Coffee`,
		`1 / 3`,
	)
	wantNotIn(t, clean, `<meta name="robots" content="noindex">`, `class="listing-reset"`, `Go with SQLite`)

	// 2. Unrelated query parameter (?utm_source=x) does NOT trigger noindex.
	utm := e.body(t, "/catalogue?utm_source=newsletter")
	wantNotIn(t, utm, `<meta name="robots" content="noindex">`)

	// 3. Category + tag filter: narrows listing, emits noindex + clean canonical, shows reset link.
	filtered := e.body(t, "/catalogue?category=tech&tag=sql")
	wantIn(t, filtered,
		`<link rel="canonical" href="http://b.localhost/catalogue">`,
		`<meta name="robots" content="noindex">`,
		`Go with SQLite`,
		`class="listing-reset"`,
	)
	wantNotIn(t, filtered, `Morning Coffee`, `Go Basics`)

	// 4. Text search + empty state.
	empty := e.body(t, "/catalogue?q=nonexistent")
	wantIn(t, empty,
		`<meta name="robots" content="noindex">`,
		`<p class="listing-empty">No posts match.</p>`,
		`class="listing-reset"`,
	)

	// 5. Paging on listing #1 and independent search on listing #2.
	both := e.body(t, "/two-lists?page=2&second_q=coffee")
	wantIn(t, both,
		`<link rel="canonical" href="http://b.localhost/two-lists">`,
		`<meta name="robots" content="noindex">`,
		`2 / 3`,
		`Go with SQLite`,
		`id="second"`,
		`name="second_q" value="coffee"`,
		`Morning Coffee`,
	)
	wantNotIn(t, both, `Go Basics`)

	// 6. Filtered requests never pollute the cached unfiltered page.
	again := e.get("/catalogue")
	if again.Code != http.StatusOK {
		t.Fatalf("GET /catalogue = %d", again.Code)
	}
	wantIn(t, again.Body.String(), `Morning Coffee`, `1 / 3`)
	wantNotIn(t, again.Body.String(), `<meta name="robots" content="noindex">`, `class="listing-reset"`)
}
