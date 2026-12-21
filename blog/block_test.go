package blog

import (
	"fmt"
	"strings"
	"testing"
)

// latest is a latest-posts block with data.
func latest(data map[string]any) map[string]any {
	return map[string]any{"type": "latest-posts", "data": data}
}

// blockPart is the latest-posts section of page, from its start to its end.
func blockPart(t *testing.T, page string) string {
	t.Helper()
	i := strings.Index(page, `<section class="latest-posts">`)
	if i < 0 {
		t.Fatalf("no latest-posts block in:\n%s", page)
	}
	return page[i : i+strings.Index(page[i:], "</section>")]
}

// The latest-posts block lists the newest live posts of the page's language, of one category (with the ones below
// it) or one tag when filtered, with a link to all of them; a post published later drops the cached page.
func TestLatestPostsBlock(t *testing.T) {
	e := newEnv(t, "plain")
	top := e.term(t, "blog_categories", "posibnyky", "Посібники")
	e.translate(t, categories, top, "en", "guides", fields{"title": "Guides"})
	sub := e.term(t, "blog_categories", "go", "Го")
	if err := e.tax.Move(t.Context(), e.site.ID, catVocab, sub.DocID, top.DocID, 0); err != nil {
		t.Fatal(err)
	}
	other := e.term(t, "blog_categories", "inshe", "Інше")
	tag := e.term(t, "blog_tags", "dumky", "Думки")
	post := func(slug, title, date string, f fields) entry {
		f["title"], f["date"] = title, date
		return e.live(t, postType, slug, f)
	}
	post("a", "Старий посібник", "2026-01-01T10:00:00Z", fields{"category": []string{top.DocID}})
	b := post("b", "Про Го", "2026-01-03T10:00:00Z", fields{"category": []string{sub.DocID}, "tags": []string{tag.DocID}})
	e.translate(t, postType, b, "en", "about-go", fields{"title": "About Go"})
	post("c", "Інше новіше", "2026-01-05T10:00:00Z", fields{"category": []string{other.DocID}})
	post("d", "Новий посібник", "2026-01-04T10:00:00Z", fields{"category": []string{top.DocID}})

	home := e.live(t, "pages.page", "home", fields{"title": "Головна"},
		latest(map[string]any{"title": "Посібники", "count": 2, "category": []string{top.DocID}}))
	e.translate(t, "pages.page", home, "en", "home", fields{"title": "Home"},
		latest(map[string]any{"count": 2, "category": []string{top.DocID}}))
	part := blockPart(t, e.body(t, "/"))
	wantCards(t, "home", part, "Новий посібник", "Про Го")
	wantIn(t, part, `<h2 class="latest-posts-title">Посібники</h2>`, `<a href="/blog/category/posibnyky">Усі дописи</a>`,
		`<span class="post-category"><a href="/blog/category/go">Го</a></span>`)
	en := blockPart(t, e.body(t, "/en/"))
	wantCards(t, "en home", en, "About Go")
	wantIn(t, en, `<a href="/en/blog/category/guides">All posts</a>`, `<span class="post-category">Го</span>`)

	// A post published later shows at once: the page left the render cache.
	post("e", "Найновіший", "2026-01-06T10:00:00Z", fields{"category": []string{sub.DocID}})
	wantCards(t, "home after publish", blockPart(t, e.body(t, "/")), "Найновіший", "Новий посібник")

	// Without a filter: 3 newest by default, "All posts" to the feed; a tag filter links the tag's page.
	e.live(t, "pages.page", "ostanni", fields{"title": "Останні"}, latest(map[string]any{}))
	part = blockPart(t, e.body(t, "/ostanni"))
	wantCards(t, "unfiltered", part, "Найновіший", "Інше новіше", "Новий посібник")
	wantIn(t, part, `<a href="/blog">Усі дописи</a>`)
	wantNotIn(t, part, "latest-posts-title")
	e.live(t, "pages.page", "dumky", fields{"title": "Думки"}, latest(map[string]any{"count": 12, "tag": []string{tag.DocID}}))
	part = blockPart(t, e.body(t, "/dumky"))
	wantCards(t, "tag", part, "Про Го")
	wantIn(t, part, `<a href="/blog/tag/dumky">Усі дописи</a>`, `<h3 class="post-card-title"><a href="/blog/b">Про Го</a></h3>`)
	wantNotIn(t, part, `<h2 class="post-card-title">`)

	// No posts to show: the block prints nothing at all.
	none := e.term(t, "blog_tags", "nichoho", "Нічого")
	e.live(t, "pages.page", "pusto", fields{"title": "Пусто"}, latest(map[string]any{"title": "Нічого нового", "tag": []string{none.DocID}}))
	wantNotIn(t, e.body(t, "/pusto"), "latest-posts", "Нічого нового", "blog-empty", "Усі дописи")

	// One filter at most, count 1–12.
	for i, bad := range []map[string]any{
		{"category": []string{top.DocID}, "tag": []string{tag.DocID}},
		{"count": 0}, {"count": 13}, {"title": strings.Repeat("т", 121)},
	} {
		x := e.draft(t, "pages.page", fmt.Sprintf("pohanyi-%d", i), fields{"title": "Поганий"}, latest(bad))
		rec := e.api("POST", e.entries("pages.page")+"/"+x.ID+"/publish", map[string]any{"version": x.Version})
		if rec.Code != 422 || !strings.Contains(rec.Body.String(), "/blocks/0/data") {
			t.Errorf("publish %v = %d: %s", bad, rec.Code, rec.Body)
		}
	}
}
