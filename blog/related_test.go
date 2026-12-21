package blog

import (
	"fmt"
	"strings"
	"testing"
)

// relatedTitles are the titles of the cards in the related section of a post page.
func relatedTitles(t *testing.T, page string) []string {
	t.Helper()
	i := strings.Index(page, `<section class="post-related">`)
	if i < 0 {
		return nil
	}
	sec := page[i:]
	return cardTitles(sec[:strings.Index(sec, "</section>")])
}

// Related posts: the chosen ones in their order, then the posts sharing most tags and categories, newest first; at
// most 3, never the post itself or one twice, only posts live in the page's language.
func TestRelated(t *testing.T) {
	e := newEnv(t, "plain")
	t1 := e.term(t, "blog_tags", "odyn", "Один")
	t2 := e.term(t, "blog_tags", "dva", "Два")
	both := []string{t1.DocID, t2.DocID}
	p2 := e.live(t, postType, "p2", fields{"title": "Два спільні", "tags": both})
	e.translate(t, postType, p2, "en", "p2", fields{"title": "Two shared", "tags": both})
	p3 := e.live(t, postType, "p3", fields{"title": "Обраний"}) // no en row
	p4 := e.live(t, postType, "p4", fields{"title": "Один спільний, старший", "tags": []string{t1.DocID}})
	e.translate(t, postType, p4, "en", "p4", fields{"title": "One shared", "tags": []string{t1.DocID}})
	e.live(t, postType, "p5", fields{"title": "Один спільний, новіший", "tags": []string{t1.DocID}})
	e.live(t, postType, "p6", fields{"title": "Без спільних"})
	p1 := e.draft(t, postType, "p1", fields{"title": "Сам", "tags": both})
	// Chosen: itself (skipped), p3, then p2 (taken here, not again from the shared terms).
	p1 = e.publish(t, postType, e.update(t, postType, p1, "p1", fields{"title": "Сам", "tags": both,
		"related": []string{p1.DocID, p3.DocID, p2.DocID}}))
	e.translate(t, postType, p1, "en", "p1", fields{"title": "Self", "tags": both})

	uk := e.body(t, "/blog/p1")
	if got := relatedTitles(t, uk); fmt.Sprint(got) != "[Обраний Два спільні Один спільний, новіший]" {
		t.Errorf("uk related = %q", got)
	}
	wantIn(t, uk, "<h2>Схожі дописи</h2>", `<h3 class="post-card-title"><a href="/blog/p3">Обраний</a></h3>`)
	wantNotIn(t, uk[strings.Index(uk, `<section class="post-related">`):], `<h2 class="post-card-title">`)
	if got := relatedTitles(t, e.body(t, "/en/blog/p1")); fmt.Sprint(got) != "[Two shared One shared]" {
		t.Errorf("en related = %q", got)
	}
	// A post with nothing related has no section.
	wantNotIn(t, e.body(t, "/blog/p6"), "post-related")
}

// A post page carries its BlogPosting and breadcrumbs as JSON-LD of its own, next to the seo head's graph.
func TestPostJSONLD(t *testing.T) {
	e := newEnv(t, "plain")
	e.setting(t, "blog", map[string]any{"categoryPaths": "nested"})
	top := e.term(t, "blog_categories", "posibnyky", "Посібники")
	sub := e.term(t, "blog_categories", "go", "Го")
	if err := e.tax.Move(t.Context(), e.site.ID, catVocab, sub.DocID, top.DocID, 0); err != nil {
		t.Fatal(err)
	}
	t1 := e.term(t, "blog_tags", "dzheneryky", "Дженерики")
	t2 := e.term(t, "blog_tags", "typy", "Типи")
	photo := e.file(t, "0a0a0a0a0a0a", 400, 400, "Іван")
	author := e.live(t, authorType, "ivan", fields{"title": "Іван", "photo": photo,
		"links": []any{map[string]any{"label": "GitHub", "url": "https://github.com/ivan"}, map[string]any{"label": "Сайт", "url": "https://ivan.example"}}})
	cover := e.file(t, "0b0b0b0b0b0b", 1600, 1000, "Обкладинка")
	e.live(t, postType, "pryvit", fields{"title": "Привіт", "summary": "Перший допис", "date": "2026-03-04T10:00:00Z",
		"category": []string{sub.DocID}, "tags": []string{t1.DocID, t2.DocID}, "author": author.DocID, "cover": cover})

	page := e.body(t, "/blog/pryvit")
	wantIn(t, page, `"@type":"WebSite"`) // the seo head's graph is still there, and not repeated
	if n := strings.Count(page, `"@type":"WebSite"`); n != 1 {
		t.Errorf("WebSite nodes = %d, want 1", n)
	}
	post := ldNode(t, page, "BlogPosting")
	img, _ := post["image"].(map[string]any)
	who, _ := post["author"].(map[string]any)
	main, _ := post["mainEntityOfPage"].(map[string]any)
	if post["headline"] != "Привіт" || post["description"] != "Перший допис" || post["datePublished"] != "2026-03-04T10:00:00Z" ||
		post["dateModified"] == nil || post["dateModified"] == "" || post["articleSection"] != "Го" ||
		fmt.Sprint(post["keywords"]) != "[Дженерики Типи]" || post["inLanguage"] != "uk" ||
		post["url"] != "http://b.localhost/blog/pryvit" || main["@id"] != "http://b.localhost/blog/pryvit#webpage" ||
		!strings.HasPrefix(fmt.Sprint(img["url"]), "http://b.localhost/_media/0b0b0b0b0b0b/") {
		t.Errorf("BlogPosting = %v", post)
	}
	if who["@type"] != "Person" || who["name"] != "Іван" || who["url"] != "http://b.localhost/blog/author/ivan" ||
		fmt.Sprint(who["sameAs"]) != "[https://github.com/ivan https://ivan.example]" ||
		!strings.HasPrefix(fmt.Sprint(who["image"]), "http://b.localhost/_media/0a0a0a0a0a0a/") {
		t.Errorf("author = %v", who)
	}
	// The publisher is the site's publisher by @id, the one the seo graph's WebSite names on the same page.
	const pub = "http://b.localhost/#publisher"
	if got, _ := post["publisher"].(map[string]any); len(got) != 1 || got["@id"] != pub {
		t.Errorf("publisher = %v, want {@id: %s}", post["publisher"], pub)
	}
	site, _ := ldNode(t, page, "WebSite")["publisher"].(map[string]any)
	if site["@id"] != pub {
		t.Errorf("WebSite publisher = %v, want @id %s", site, pub)
	}
	crumbs := ldNode(t, page, "BreadcrumbList")
	var got []string
	items, _ := crumbs["itemListElement"].([]any)
	for i, it := range items {
		o, _ := it.(map[string]any)
		if o["@type"] != "ListItem" || o["position"] != float64(i+1) {
			t.Errorf("item %d = %v", i, o)
		}
		got = append(got, fmt.Sprintf("%v=%v", o["name"], o["item"]))
	}
	want := "[Блог=http://b.localhost/blog Посібники=http://b.localhost/blog/category/posibnyky " +
		"Го=http://b.localhost/blog/category/posibnyky/go Привіт=http://b.localhost/blog/pryvit]"
	if fmt.Sprint(got) != want {
		t.Errorf("breadcrumbs = %v\nwant %v", got, want)
	}

	// The feed is a Blog.
	blog := ldNode(t, e.body(t, "/blog"), "Blog")
	if blog["url"] != "http://b.localhost/blog" || blog["name"] != "Блог" || blog["inLanguage"] != "uk" {
		t.Errorf("Blog = %v", blog)
	}
}
