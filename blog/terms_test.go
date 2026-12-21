package blog

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"testing"
)

const noindexMeta = `<meta name="robots" content="noindex">`

// cardTitles are the titles of the post cards of page, in order.
func cardTitles(page string) []string {
	var out []string
	for _, m := range regexp.MustCompile(`<h([23]) class="post-card-title"><a href="[^"]*">([^<]*)</a></h[23]>`).FindAllStringSubmatch(page, -1) {
		out = append(out, m[2])
	}
	return out
}

func wantCards(t *testing.T, path, page string, want ...string) {
	t.Helper()
	if got := cardTitles(page); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("%s cards = %q, want %q", path, got, want)
	}
}

// RF3 for a list page at base: /page/1 answers 301 to base, 0, x, a leading zero and past the last page 404.
func wantPagingBounds(t *testing.T, e env, base string, last int) {
	t.Helper()
	wantRedirect(t, e.get(base+"/page/1"), base)
	for _, p := range []string{"0", "x", "02", "-1", fmt.Sprint(last + 1), "999"} {
		e.wantStatus(t, base+"/page/"+p, 404)
	}
}

// A tag page lists the live posts of its language with that tag; a tag without a live row in the language is a
// 404, a live tag without posts there a page with an empty state that search engines do not index.
func TestTagPage(t *testing.T) {
	e := newEnv(t, "plain")
	e.setting(t, "seo", map[string]any{"visible": true})
	goTag := e.term(t, "blog_tags", "go", "Го")
	e.translate(t, tags, goTag, "en", "golang", fields{"title": "Go", "description": "All about Go"})
	rust := e.term(t, "blog_tags", "rust", "Раст")
	e.translate(t, tags, rust, "en", "rust", fields{"title": "Rust"})
	onlyUk := e.term(t, "blog_tags", "dumky", "Думки")

	p1 := e.live(t, postType, "pershyi", fields{"title": "Перший", "date": "2026-01-01T10:00:00Z", "tags": []string{goTag.DocID, onlyUk.DocID}})
	e.translate(t, postType, p1, "en", "first", fields{"title": "First", "date": "2026-01-01T10:00:00Z", "tags": []string{goTag.DocID}})
	p2 := e.live(t, postType, "druhyi", fields{"title": "Другий", "date": "2026-01-02T10:00:00Z"})
	e.translate(t, postType, p2, "en", "second", fields{"title": "Second", "date": "2026-01-02T10:00:00Z", "tags": []string{goTag.DocID, rust.DocID}})
	e.draft(t, postType, "chernetka", fields{"title": "Чернетка", "tags": []string{goTag.DocID}})

	en := e.body(t, "/en/blog/tag/golang")
	wantCards(t, "/en/blog/tag/golang", en, "Second", "First")
	wantIn(t, en, "<h1>Go</h1>", `<p class="term-description">All about Go</p>`, `class="blog-term blog-tag"`,
		`hreflang="uk" href="http://b.localhost/blog/tag/go"`, `<link rel="alternate" type="application/rss+xml"`)
	wantNotIn(t, en, noindexMeta)
	uk := e.body(t, "/blog/tag/go")
	wantCards(t, "/blog/tag/go", uk, "Перший")
	wantIn(t, uk, "<h1>Го</h1>", `href="/en/blog/tag/golang"`)
	wantIn(t, e.body(t, "/blog/tag/dumky"), "<h1>Думки</h1>", "Перший")

	e.wantStatus(t, "/blog/tag/nope", 404)
	e.wantStatus(t, "/blog/tag/Bad_Slug", 404)
	e.wantStatus(t, "/en/blog/tag/dumky", 404) // no en row: no page in en
	e.wantStatus(t, "/en/blog/tag/go", 404)    // the uk slug is not an en address

	// A live tag with no posts in the language: an empty page, noindex, no hreflang to it from the other language.
	empty := e.body(t, "/blog/tag/rust")
	wantIn(t, empty, `class="blog-empty"`, "<h1>Раст</h1>", noindexMeta)
	wantNotIn(t, empty, "post-card")
	wantNotIn(t, e.body(t, "/en/blog/tag/rust"), noindexMeta, `<link rel="alternate" hreflang="uk"`)

	// RF3 paging bounds and pages of a tag.
	wantPagingBounds(t, e, "/blog/tag/go", 1)
	wantPagingBounds(t, e, "/blog/tag/rust", 1) // empty: one page, the first
	e.setting(t, "blog", map[string]any{"perPage": 1})
	page := e.body(t, "/en/blog/tag/golang")
	wantCards(t, "page 1", page, "Second")
	wantIn(t, page, `rel="next" href="/en/blog/tag/golang/page/2"`)
	page = e.body(t, "/en/blog/tag/golang/page/2")
	wantCards(t, "page 2", page, "First")
	wantIn(t, page, `rel="prev" href="/en/blog/tag/golang"`)
	wantNotIn(t, page, `<link rel="alternate" hreflang=`) // no hreflang on /page/n
	wantPagingBounds(t, e, "/en/blog/tag/golang", 2)

	// A renamed tag answers 301 from its old address.
	e.publish(t, tags, e.update(t, tags, goTag, "go-lang", fields{"title": "Го"}))
	wantRedirect(t, e.get("/blog/tag/go"), "/blog/tag/go-lang")
}

// RF4: categories in nested mode answer at nested addresses with the posts of the category and the categories below
// it; a flat or outdated address answers 301 to the current one, both ways when the mode switches; hreflang links
// carry the nested addresses of each language.
func TestCategoryNestedMode(t *testing.T) {
	e := newEnv(t, "plain")
	e.setting(t, "blog", map[string]any{"categoryPaths": "nested"})
	top := e.term(t, "blog_categories", "tutorials", "Посібники")
	e.translate(t, categories, top, "en", "guides", fields{"title": "Guides"})
	mid := e.term(t, "blog_categories", "go", "Го")
	e.translate(t, categories, mid, "en", "go", fields{"title": "Go"})
	leaf := e.term(t, "blog_categories", "generics", "Дженерики")
	e.translate(t, categories, leaf, "en", "generics", fields{"title": "Generics"})
	ctx := t.Context()
	if err := e.tax.Move(ctx, e.site.ID, catVocab, mid.DocID, top.DocID, 0); err != nil {
		t.Fatal(err)
	}
	if err := e.tax.Move(ctx, e.site.ID, catVocab, leaf.DocID, mid.DocID, 0); err != nil {
		t.Fatal(err)
	}
	// Children without live posts in the language (on them or below them) are not listed.
	empty := e.term(t, "blog_categories", "porozhnia", "Порожня")
	if err := e.tax.Move(ctx, e.site.ID, catVocab, empty.DocID, mid.DocID, 1); err != nil {
		t.Fatal(err)
	}
	pg := e.live(t, postType, "dzheneryky", fields{"title": "Про дженерики", "date": "2026-02-02T10:00:00Z", "category": []string{leaf.DocID}})
	e.translate(t, postType, pg, "en", "about-generics", fields{"title": "About generics", "date": "2026-02-02T10:00:00Z"})
	e.live(t, postType, "pro-go", fields{"title": "Про Го", "date": "2026-02-01T10:00:00Z", "category": []string{mid.DocID}})

	leafPage := e.body(t, "/blog/category/tutorials/go/generics")
	wantCards(t, "generics", leafPage, "Про дженерики")
	wantIn(t, leafPage, "<h1>Дженерики</h1>", `class="blog-term blog-category"`,
		`<a href="/blog/category/tutorials">Посібники</a> › <a href="/blog/category/tutorials/go">Го</a> › </nav>`,
		`hreflang="en" href="http://b.localhost/en/blog/category/guides/go/generics"`,
		`hreflang="uk" href="http://b.localhost/blog/category/tutorials/go/generics"`)
	wantRedirect(t, e.get("/blog/category/generics"), "/blog/category/tutorials/go/generics")
	wantRedirect(t, e.get("/blog/category/go/generics"), "/blog/category/tutorials/go/generics")
	wantRedirect(t, e.get("/blog/category/generics/page/1"), "/blog/category/tutorials/go/generics")
	midPage := e.body(t, "/blog/category/tutorials/go")
	wantCards(t, "go", midPage, "Про дженерики", "Про Го")
	wantIn(t, midPage, `<ul class="term-children"`, `<li><a href="/blog/category/tutorials/go/generics">Дженерики</a></li>`)
	wantNotIn(t, midPage, "Порожня")
	wantIn(t, e.body(t, "/blog/category/tutorials"), `<li><a href="/blog/category/tutorials/go">Го</a></li>`) // posts below it
	wantNotIn(t, e.body(t, "/blog/category/tutorials/go/generics"), "term-children")
	wantCards(t, "empty child", e.body(t, "/blog/category/tutorials/go/porozhnia")) // its own page: empty, still 200
	wantRedirect(t, e.get("/blog/category/go"), "/blog/category/tutorials/go")
	wantPagingBounds(t, e, "/blog/category/tutorials/go", 1)
	en := e.body(t, "/en/blog/category/guides/go")
	wantCards(t, "en go", en, "About generics")
	wantIn(t, en, `hreflang="uk" href="http://b.localhost/blog/category/tutorials/go"`)
	e.wantStatus(t, "/blog/category/nope", 404)
	e.wantStatus(t, "/blog/category/", 404)
	e.wantStatus(t, "/en/blog/category/tutorials", 404) // the uk slug is not an en address

	// Flat mode: the nested address answers 301 to the flat one.
	e.setting(t, "blog", map[string]any{"categoryPaths": "flat"})
	wantRedirect(t, e.get("/blog/category/tutorials/go/generics"), "/blog/category/generics")
	wantRedirect(t, e.get("/en/blog/category/guides/go/generics/page/1"), "/en/blog/category/generics")
	flat := e.body(t, "/blog/category/generics")
	wantCards(t, "flat generics", flat, "Про дженерики")
	wantIn(t, flat, `<a href="/blog/category/tutorials">Посібники</a> › <a href="/blog/category/go">Го</a> › </nav>`,
		`hreflang="en" href="http://b.localhost/en/blog/category/generics"`)
}

// An author page shows the author's name, role, photo, bio and links and lists their live posts in the language,
// paged like the feed; an author with no posts in a language is an empty page that search engines do not index.
func TestAuthorPage(t *testing.T) {
	e := newEnv(t, "plain")
	e.setting(t, "seo", map[string]any{"visible": true})
	photo := e.file(t, "0a0a0a0a0a0a", 400, 400, "Іван")
	ivan := e.live(t, authorType, "ivan", fields{"title": "Іван", "role": "Розробник", "bio": "Пишу про Го.", "photo": photo,
		"links": []any{map[string]any{"label": "GitHub", "url": "https://github.com/ivan"}}})
	e.translate(t, authorType, ivan, "en", "ivan", fields{"title": "Ivan", "role": "Developer", "bio": "I write about Go."})
	olena := e.live(t, authorType, "olena", fields{"title": "Олена"})
	e.translate(t, authorType, olena, "en", "olena", fields{"title": "Olena"})
	e.live(t, authorType, "petro", fields{"title": "Петро"}) // uk only

	for i := 1; i <= 3; i++ {
		p := e.live(t, postType, fmt.Sprintf("p%d", i), fields{"title": fmt.Sprintf("Допис %d", i), "author": ivan.DocID,
			"date": fmt.Sprintf("2026-01-0%dT10:00:00Z", i)})
		if i == 2 {
			e.translate(t, postType, p, "en", "post-2", fields{"title": "Post 2"})
		}
	}
	e.live(t, postType, "inshyi", fields{"title": "Інший", "author": olena.DocID})
	e.draft(t, postType, "chernetka", fields{"title": "Чернетка", "author": ivan.DocID})

	uk := e.body(t, "/blog/author/ivan")
	wantCards(t, "uk", uk, "Допис 3", "Допис 2", "Допис 1")
	wantIn(t, uk, `class="blog-author"`, `<h1 class="author-name">Іван</h1>`, `<p class="author-role">Розробник</p>`,
		`<p class="author-bio">Пишу про Го.</p>`, "/_media/0a0a0a0a0a0a/", `<a href="https://github.com/ivan" rel="me">GitHub</a>`,
		`hreflang="en" href="http://b.localhost/en/blog/author/ivan"`)
	wantNotIn(t, uk, noindexMeta, "Інший", "Чернетка")
	en := e.body(t, "/en/blog/author/ivan")
	wantCards(t, "en", en, "Post 2")
	wantIn(t, en, `<h1 class="author-name">Ivan</h1>`, "Developer", "I write about Go.", "/_media/0a0a0a0a0a0a/", "https://github.com/ivan")

	// The author's JSON-LD: a ProfilePage about a Person.
	ld := ldNode(t, uk, "ProfilePage")
	person, _ := ld["mainEntity"].(map[string]any)
	if ld["url"] != "http://b.localhost/blog/author/ivan" || person["@type"] != "Person" || person["name"] != "Іван" ||
		person["jobTitle"] != "Розробник" || person["description"] != "Пишу про Го." ||
		person["url"] != "http://b.localhost/blog/author/ivan" || fmt.Sprint(person["sameAs"]) != "[https://github.com/ivan]" ||
		!strings.HasPrefix(fmt.Sprint(person["image"]), "http://b.localhost/_media/0a0a0a0a0a0a/") {
		t.Errorf("ProfilePage = %v", ld)
	}

	// Paging like the feed.
	e.setting(t, "blog", map[string]any{"perPage": 2})
	first := e.body(t, "/blog/author/ivan")
	wantCards(t, "page 1", first, "Допис 3", "Допис 2")
	wantIn(t, first, `rel="next" href="/blog/author/ivan/page/2"`)
	second := e.body(t, "/blog/author/ivan/page/2")
	wantCards(t, "page 2", second, "Допис 1")
	wantIn(t, second, `rel="prev" href="/blog/author/ivan"`)
	wantPagingBounds(t, e, "/blog/author/ivan", 2)

	// No posts in en: an empty page, noindex, and no hreflang to it from uk.
	empty := e.body(t, "/en/blog/author/olena")
	wantIn(t, empty, `class="blog-empty"`, noindexMeta)
	wantPagingBounds(t, e, "/en/blog/author/olena", 1)
	wantNotIn(t, e.body(t, "/blog/author/olena"), `<link rel="alternate" hreflang="en"`)
	e.wantStatus(t, "/en/blog/author/petro", 404) // no en row
	e.wantStatus(t, "/blog/author/nope", 404)
	e.wantStatus(t, "/blog/author/Bad_Slug", 404)

	// A renamed author answers 301 from the old address.
	cur := decode[entry](t, e.api("GET", e.entries(authorType)+"/"+olena.ID, nil), 200)
	e.publish(t, authorType, e.update(t, authorType, cur, "olena-k", fields{"title": "Олена"}))
	wantRedirect(t, e.get("/blog/author/olena"), "/blog/author/olena-k")

	// The sitemap leaves out an author's page in a language without their posts.
	sm := e.body(t, "/sitemap.xml")
	wantIn(t, sm, "http://b.localhost/blog/author/ivan", "http://b.localhost/en/blog/author/ivan", "http://b.localhost/blog/author/olena-k")
	wantNotIn(t, sm, "http://b.localhost/en/blog/author/olena", "/blog/author/petro")
}

// ldNode is the node of @type typ in the ld+json scripts of page (a top-level object or an item of its @graph).
func ldNode(t *testing.T, page, typ string) map[string]any {
	t.Helper()
	for _, m := range regexp.MustCompile(`(?s)<script type="application/ld\+json">(.*?)</script>`).FindAllStringSubmatch(page, -1) {
		var doc map[string]any
		if err := json.Unmarshal([]byte(m[1]), &doc); err != nil {
			t.Fatalf("ld+json: %v\n%s", err, m[1])
		}
		nodes := []any{doc}
		if g, ok := doc["@graph"].([]any); ok {
			nodes = g
		}
		for _, n := range nodes {
			if o, _ := n.(map[string]any); o["@type"] == typ {
				return o
			}
		}
	}
	t.Fatalf("no %s in the ld+json of:\n%s", typ, page)
	return nil
}
