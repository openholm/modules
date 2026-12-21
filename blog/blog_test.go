package blog

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"strings"
	"testing"

	"openholm.com/core/site"
)

const (
	categories = "taxonomy.blog_categories"
	tags       = "taxonomy.blog_tags"
)

// A post page shows the post with its date, reading time, cover, tag and category links and author card, in each
// language at that language's addresses; a renamed slug answers 301, an unknown or draft-only one 404.
func TestPostPage(t *testing.T) {
	e := newEnv(t, "plain")
	goCat := e.term(t, "blog_categories", "go", "Го")
	e.translate(t, categories, goCat, "en", "go", fields{"title": "Go"})
	tag := e.term(t, "blog_tags", "generiky", "Дженерики")
	e.translate(t, tags, tag, "en", "generics", fields{"title": "Generics"})
	photo := e.file(t, "0a0a0a0a0a0a", 400, 400, "Іван")
	author := e.live(t, authorType, "ivan", fields{"title": "Іван", "role": "Розробник", "photo": photo})
	e.translate(t, authorType, author, "en", "ivan", fields{"title": "Ivan", "role": "Developer"})
	cover := e.file(t, "0b0b0b0b0b0b", 1600, 1000, "Обкладинка")
	ukFields := fields{"title": "Привіт", "summary": "Перший допис", "date": "2026-03-04T10:00:00Z",
		"category": []string{goCat.DocID}, "tags": []string{tag.DocID}, "author": author.DocID, "cover": cover}
	p := e.live(t, postType, "pryvit", ukFields, para(words(450)))
	e.translate(t, postType, p, "en", "hello", fields{"title": "Hello", "date": "2026-03-04T10:00:00Z", "tags": []string{tag.DocID}},
		para(words(150)))

	uk := e.body(t, "/blog/pryvit")
	wantIn(t, uk, `<h1>Привіт</h1>`, `<p class="post-summary">Перший допис</p>`, `datetime="2026-03-04T10:00:00Z">2026-03-04</time>`,
		"3 хв читання", `href="/blog/category/go">Го</a>`, `href="/blog/tag/generiky">Дженерики</a>`,
		`class="author-card"`, `href="/blog/author/ivan">Іван</a>`, "Розробник", "/_media/0a0a0a0a0a0a/", "/_media/0b0b0b0b0b0b/",
		`<meta property="og:type" content="article">`,
		`<link rel="alternate" type="application/rss+xml" title="B — Блог" href="http://b.localhost/blog/rss.xml">`,
		`href="/en/blog/hello"`, "word word")
	en := e.body(t, "/en/blog/hello")
	wantIn(t, en, `<h1>Hello</h1>`, `2026-03-04</time>`, "1 min read", `href="/en/blog/category/go">Go</a>`,
		`href="/en/blog/tag/generics">Generics</a>`, `href="/en/blog/author/ivan">Ivan</a>`, "Developer",
		`href="http://b.localhost/en/blog/rss.xml"`, `href="/blog/pryvit"`)
	wantNotIn(t, en, "/_media/0b0b0b0b0b0b/") // the cover is per language

	p = e.update(t, postType, p, "pryvit-svite", ukFields, para(words(450)))
	e.publish(t, postType, p)
	wantRedirect(t, e.get("/blog/pryvit"), "/blog/pryvit-svite")
	e.body(t, "/blog/pryvit-svite")
	e.wantStatus(t, "/blog/nope", 404)
	e.wantStatus(t, "/blog/Bad_Slug", 404)
	e.draft(t, postType, "chernetka", fields{"title": "Чернетка"})
	e.wantStatus(t, "/blog/chernetka", 404)
}

// The effective date of a post is its date field, else its first publication: a backdated post published after a
// newer one is listed after it.
func TestBackdate(t *testing.T) {
	e := newEnv(t, "plain")
	e.live(t, postType, "nove", fields{"title": "Нове"})
	e.live(t, postType, "stare", fields{"title": "Старе", "date": "2020-01-02T10:00:00Z"})
	feed := e.body(t, "/blog")
	wantOrder(t, feed, "Нове", "Старе")
	wantIn(t, feed, `datetime="2020-01-02T10:00:00Z">2020-01-02</time>`)
	wantIn(t, e.body(t, "/blog/stare"), ">2020-01-02</time>")
}

// RF3: the feed pages by the perPage setting; /page/1 is the feed itself, pages out of range are 404, and an empty
// feed is a page with an empty state.
func TestFeedPaging(t *testing.T) {
	e := newEnv(t, "plain")
	e.wantStatus(t, "/blog", 200)
	wantIn(t, e.body(t, "/blog"), `class="blog-empty"`, "<h1>Блог</h1>")
	wantIn(t, e.body(t, "/en/blog"), `class="blog-empty"`, "<h1>Blog</h1>")
	e.wantStatus(t, "/blog/page/2", 404)

	e.setting(t, "blog", map[string]any{"perPage": 2})
	for i := 1; i <= 5; i++ {
		e.live(t, postType, fmt.Sprintf("p%d", i), fields{"title": fmt.Sprintf("P%d", i), "date": fmt.Sprintf("2026-01-0%dT10:00:00Z", i)})
	}
	cards := func(s string) int { return strings.Count(s, `class="post-card"`) }
	first := e.body(t, "/blog")
	if n := cards(first); n != 2 {
		t.Errorf("/blog cards = %d, want 2", n)
	}
	wantOrder(t, first, "P5", "P4")
	wantIn(t, first, `rel="next" href="/blog/page/2"`, `<h2 class="post-card-title"><a href="/blog/p5">P5</a></h2>`)
	wantNotIn(t, first, `rel="prev"`, "blog-empty")
	second := e.body(t, "/blog/page/2")
	wantOrder(t, second, "P3", "P2")
	wantIn(t, second, `rel="prev" href="/blog"`, `rel="next" href="/blog/page/3"`)
	last := e.body(t, "/blog/page/3")
	if n := cards(last); n != 1 {
		t.Errorf("/blog/page/3 cards = %d, want 1", n)
	}
	wantIn(t, last, "P1", `rel="prev" href="/blog/page/2"`)
	wantNotIn(t, last, `rel="next"`)
	wantRedirect(t, e.get("/blog/page/1"), "/blog")
	for _, p := range []string{"/blog/page/0", "/blog/page/x", "/blog/page/4", "/blog/page/02", "/blog/page/-1"} {
		e.wantStatus(t, p, 404)
	}
	// The en feed has no posts: an empty first page.
	wantIn(t, e.body(t, "/en/blog"), `class="blog-empty"`)
	e.wantStatus(t, "/en/blog/page/2", 404)
	wantRedirect(t, e.get("/en/blog/page/1"), "/en/blog")
}

// The live pages entry "blog" of a language heads its feed (title, blocks); without one the feed has the public
// string title.
func TestFeedHeadPage(t *testing.T) {
	e := newEnv(t, "plain")
	e.live(t, postType, "pershyi", fields{"title": "Перший"})
	wantIn(t, e.body(t, "/blog"), "<h1>Блог</h1>", "Перший")
	head := e.live(t, "pages.page", "blog", fields{"title": "Наш блог"}, para("Вступ до блогу"))
	feed := e.body(t, "/blog")
	wantIn(t, feed, "<h1>Наш блог</h1>", "Вступ до блогу", "Перший")
	wantNotIn(t, feed, "<h1>Блог</h1>")
	wantIn(t, e.body(t, "/en/blog"), "<h1>Blog</h1>")

	// A blog page that starts with a hero: the hero is the h1 of page 1, the title the h1 of the pages after it.
	hero := map[string]any{"type": "hero", "data": map[string]any{"title": "Герой блогу"}}
	e.publish(t, "pages.page", e.update(t, "pages.page", head, "blog", fields{"title": "Наш блог"}, hero, para("Вступ до блогу")))
	e.setting(t, "blog", map[string]any{"perPage": 1})
	e.live(t, postType, "druhyi", fields{"title": "Другий"})
	first := e.body(t, "/blog")
	if n := strings.Count(first, "<h1"); n != 1 {
		t.Errorf("/blog: %d h1, want 1:\n%s", n, first)
	}
	wantIn(t, first, `<h1 class="hero-title">Герой блогу</h1>`)
	second := e.body(t, "/blog/page/2")
	if n := strings.Count(second, "<h1"); n != 1 {
		t.Errorf("/blog/page/2: %d h1, want 1:\n%s", n, second)
	}
	wantIn(t, second, "<h1>Наш блог</h1>", "Перший")
	wantNotIn(t, second, `class="hero"`, "<p>Вступ до блогу</p>")
}

// The date field takes an RFC 3339 date-time (or nothing); another value is refused at /fields/date.
func TestDateFieldFormat(t *testing.T) {
	e := newEnv(t, "plain")
	for _, ok := range []string{"2026-03-04T10:00:00Z", "2026-03-04T10:00:00.123Z", "2026-03-04T10:00:00+02:00", ""} {
		e.live(t, postType, fmt.Sprintf("ok-%d", len(ok)), fields{"title": "Добре", "date": ok})
	}
	for i, bad := range []string{"2026-03-04", "2026-03-04 10:00", "04.03.2026", "2026-03-04T10:00Z", "tomorrow"} {
		x := e.draft(t, postType, fmt.Sprintf("bad-%d", i), fields{"title": "Погане", "date": bad})
		rec := e.api("POST", e.entries(postType)+"/"+x.ID+"/publish", map[string]any{"version": x.Version})
		if rec.Code != 422 || !strings.Contains(rec.Body.String(), `"/fields/date"`) {
			t.Errorf("publish date %q = %d: %s", bad, rec.Code, rec.Body)
		}
	}
	// A draft keeps what was written with an issue at /fields/date (content stores invalid drafts), and does not
	// publish.
	x := e.draft(t, postType, "update", fields{"title": "Оновлення"})
	rec := e.api("PUT", e.entries(postType)+"/"+x.ID, map[string]any{"slug": "update", "fields": fields{"title": "Оновлення", "date": "2026-03-04"}, "version": x.Version})
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"issues":[{"pointer":"/fields/date"`) {
		t.Errorf("update = %d: %s", rec.Code, rec.Body)
	}
	x = decode[entry](t, rec, 200)
	if rec := e.api("POST", e.entries(postType)+"/"+x.ID+"/publish", map[string]any{"version": x.Version}); rec.Code != 422 ||
		!strings.Contains(rec.Body.String(), `"/fields/date"`) {
		t.Errorf("publish = %d: %s", rec.Code, rec.Body)
	}
}

// shared marks a property schema shared and keeps the rest of it as it was.
func TestSharedSchema(t *testing.T) {
	got := shared(`{"type": "string", "title": "A <b>", "items": {"z": 1, "a": 2}}`)
	var m map[string]any
	if err := json.Unmarshal([]byte(got), &m); err != nil {
		t.Fatalf("shared = %s: %v", got, err)
	}
	if m["x-openholm-shared"] != true || m["title"] != "A <b>" || m["type"] != "string" {
		t.Errorf("shared = %s", got)
	}
	wantIn(t, got, `{"z":1,"a":2}`, "A <b>") // nested values and characters as written
}

type rssRead struct {
	XMLName xml.Name `xml:"rss"`
	Version string   `xml:"version,attr"`
	Channel struct {
		Title string `xml:"title"`
		// The channel's link, then atom:link (self), which carries no text: both match "link".
		Links       []string `xml:"link"`
		Description string   `xml:"description"`
		Language    string   `xml:"language"`
		Items       []struct {
			Title       string `xml:"title"`
			Link        string `xml:"link"`
			GUID        string `xml:"guid"`
			PubDate     string `xml:"pubDate"`
			Description string `xml:"description"`
			Category    string `xml:"category"`
			Creator     string `xml:"http://purl.org/dc/elements/1.1/ creator"`
			Enclosure   *struct {
				URL    string `xml:"url,attr"`
				Type   string `xml:"type,attr"`
				Length string `xml:"length,attr"`
			} `xml:"enclosure"`
		} `xml:"item"`
	} `xml:"channel"`
}

func (e env) rss(t *testing.T, path string) rssRead {
	t.Helper()
	rec := e.get(path)
	if rec.Code != 200 {
		t.Fatalf("GET %s = %d: %s", path, rec.Code, rec.Body)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/rss+xml; charset=utf-8" {
		t.Errorf("Content-Type = %q", ct)
	}
	var doc rssRead
	if err := xml.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatalf("decode %s: %v\n%s", path, err, rec.Body)
	}
	return doc
}

// The RSS feed of a language holds its 20 newest posts with absolute links, and every blog page links it.
func TestRSS(t *testing.T) {
	e := newEnv(t, "plain")
	cat := e.term(t, "blog_categories", "notatky", "Нотатки")
	author := e.live(t, authorType, "ivan", fields{"title": "Іван"})
	cover := e.file(t, "0b0b0b0b0b0b", 1600, 1000, "Обкладинка")
	var newest entry
	for i := 1; i <= 21; i++ {
		f := fields{"title": fmt.Sprintf("Допис %d & <ко>", i), "summary": fmt.Sprintf("Про %d", i), "date": fmt.Sprintf("2026-01-%02dT10:00:00Z", i)}
		if i == 21 {
			f["cover"], f["category"], f["author"] = cover, []string{cat.DocID}, author.DocID
		}
		newest = e.live(t, postType, fmt.Sprintf("dopys-%d", i), f)
	}
	e.translate(t, postType, newest, "en", "post-21", fields{"title": "Post 21", "summary": "About 21", "date": "2026-01-21T10:00:00Z"})

	uk := e.rss(t, "/blog/rss.xml")
	if uk.Version != "2.0" || len(uk.Channel.Links) == 0 || uk.Channel.Links[0] != "http://b.localhost/blog" || uk.Channel.Language != "uk" || uk.Channel.Title != "B — Блог" {
		t.Errorf("channel = %q %q %q %q", uk.Version, uk.Channel.Links, uk.Channel.Language, uk.Channel.Title)
	}
	if len(uk.Channel.Items) != 20 {
		t.Fatalf("uk items = %d, want 20", len(uk.Channel.Items))
	}
	top := uk.Channel.Items[0]
	if top.Title != "Допис 21 & <ко>" || top.Link != "http://b.localhost/blog/dopys-21" || top.GUID != top.Link ||
		top.Description != "Про 21" || top.Category != "Нотатки" || top.Creator != "Іван" || top.PubDate != "Wed, 21 Jan 2026 10:00:00 +0000" {
		t.Errorf("top item = %+v", top)
	}
	if top.Enclosure == nil || !strings.HasPrefix(top.Enclosure.URL, "http://b.localhost/_media/0b0b0b0b0b0b/") ||
		top.Enclosure.Type != "image/png" || top.Enclosure.Length != "0" {
		t.Errorf("enclosure = %+v", top.Enclosure)
	}
	if last := uk.Channel.Items[19]; last.Title != "Допис 2 & <ко>" || last.Enclosure != nil {
		t.Errorf("last item = %+v", last)
	}

	en := e.rss(t, "/en/blog/rss.xml")
	if len(en.Channel.Items) != 1 || en.Channel.Items[0].Link != "http://b.localhost/en/blog/post-21" || en.Channel.Items[0].Title != "Post 21" {
		t.Errorf("en items = %+v", en.Channel.Items)
	}
	wantIn(t, e.body(t, "/blog"), `<link rel="alternate" type="application/rss+xml" title="B — Блог" href="http://b.localhost/blog/rss.xml">`)
	wantIn(t, e.body(t, "/en/blog"), `<link rel="alternate" type="application/rss+xml" title="B — Blog" href="http://b.localhost/en/blog/rss.xml">`)
	wantIn(t, e.body(t, "/en/blog/post-21"), `href="http://b.localhost/en/blog/rss.xml"`)
}

// RF5: the blog's default pages (feed, post, tag, category, author) sit inside the theme's frame when it defines
// both parts, and are bare documents otherwise (no frame, or only frame/start).
func TestFrameFallback(t *testing.T) {
	for _, tc := range []struct {
		theme  string
		framed bool
	}{{"framed", true}, {"plain", false}, {"half", false}} {
		t.Run(tc.theme, func(t *testing.T) {
			e := newEnv(t, tc.theme)
			tag := e.term(t, "blog_tags", "go", "Го")
			cat := e.term(t, "blog_categories", "notatky", "Нотатки")
			author := e.live(t, authorType, "ivan", fields{"title": "Іван"})
			e.live(t, postType, "pryvit", fields{"title": "Привіт", "tags": []string{tag.DocID}, "category": []string{cat.DocID},
				"author": author.DocID})
			for _, path := range []string{"/blog", "/blog/pryvit", "/blog/tag/go", "/blog/category/notatky", "/blog/author/ivan"} {
				page := e.body(t, path)
				if n := strings.Count(strings.ToLower(page), "<!doctype html>"); n != 1 {
					t.Errorf("%s: %d doctypes:\n%s", path, n, page)
				}
				if strings.Count(page, "<main") != 1 || strings.Count(page, "</main>") != 1 {
					t.Errorf("%s: want one main:\n%s", path, page)
				}
				if tc.framed {
					wantIn(t, page, "FRAME-START", "FRAME-END")
					wantOrder(t, page, "FRAME-START", "Привіт", "FRAME-END")
				} else {
					wantNotIn(t, page, "FRAME-START", "FRAME-END", "HALF-START")
					wantIn(t, page, "<title>", "</html>")
				}
			}
		})
	}
}

// RF1: a translation whose default-language row is not live shows no shared values (category, author, the chosen
// related posts), never the default language's draft, and still renders.
func TestPostSharedFromDefault(t *testing.T) {
	e := newEnv(t, "plain")
	cat := e.term(t, "blog_categories", "go", "Го")
	e.translate(t, categories, cat, "en", "go", fields{"title": "Go"})
	author := e.live(t, authorType, "ivan", fields{"title": "Іван"})
	e.translate(t, authorType, author, "en", "ivan", fields{"title": "Ivan"})
	q := e.live(t, postType, "inshyi", fields{"title": "Інший"})
	e.translate(t, postType, q, "en", "other", fields{"title": "Other"})
	p := e.live(t, postType, "pryvit", fields{"title": "Привіт", "category": []string{cat.DocID}, "author": author.DocID,
		"related": []string{q.DocID}})
	e.translate(t, postType, p, "en", "hello", fields{"title": "Hello"})
	wantIn(t, e.body(t, "/en/blog/hello"), `class="author-card"`, `href="/en/blog/category/go"`, `class="post-related"`, "Other")

	e.unpublish(t, postType, p)
	en := e.body(t, "/en/blog/hello")
	wantIn(t, en, "<h1>Hello</h1>")
	wantNotIn(t, en, "author-card", "post-category", "/blog/category/", "Ivan", "Іван", "post-related", "Other")
	wantNotIn(t, e.body(t, "/en/blog"), "post-category", "/blog/category/")
}

// A new post starts with the author linked to the signed-in user; an author in the request wins.
func TestAuthorPrefill(t *testing.T) {
	e := newEnv(t, "plain")
	e.live(t, authorType, "inshyi", fields{"title": "Інший", "user": e.user + 100})
	mine := e.live(t, authorType, "ya", fields{"title": "Я", "user": e.user})
	other := e.live(t, authorType, "she-odyn", fields{"title": "Ще один"})

	got := e.draft(t, postType, "bez-avtora", fields{"title": "Без автора"})
	if got.Fields["author"] != mine.DocID {
		t.Errorf("author = %v, want %s", got.Fields["author"], mine.DocID)
	}
	got = e.draft(t, postType, "z-avtorom", fields{"title": "З автором", "author": other.DocID})
	if got.Fields["author"] != other.DocID {
		t.Errorf("posted author = %v, want %s", got.Fields["author"], other.DocID)
	}
}

// The base path is a module option: the blog moves there whole; a malformed one fails the start.
func TestBasePathOption(t *testing.T) {
	e := newEnv(t, "plain", WithBasePath("/news"))
	e.live(t, postType, "pryvit", fields{"title": "Привіт"})
	wantIn(t, e.body(t, "/news/pryvit"), "<h1>Привіт</h1>", `href="http://b.localhost/news/rss.xml"`)
	wantIn(t, e.body(t, "/news"), `href="/news/pryvit"`)
	e.wantStatus(t, "/news/rss.xml", 200)
	e.wantStatus(t, "/blog/pryvit", 404)
	e.wantStatus(t, "/blog", 404)

	for _, bad := range []string{"news/", "/news/", "/", "", "/News", "/news//x"} {
		if _, _, _, _, err := build(t, WithBasePath(bad)); err == nil {
			t.Errorf("WithBasePath(%q): no error", bad)
		}
	}
}

// A tag, category or author without a live row in the page's language shows its default-language title without a
// link: there is no page of it in that language.
func TestUntranslatedNoLinks(t *testing.T) {
	e := newEnv(t, "plain")
	cat := e.term(t, "blog_categories", "notatky", "Нотатки")
	tag := e.term(t, "blog_tags", "dumky", "Думки")
	author := e.live(t, authorType, "ivan", fields{"title": "Іван"})
	p := e.live(t, postType, "pryvit", fields{"title": "Привіт", "category": []string{cat.DocID}, "author": author.DocID,
		"tags": []string{tag.DocID}})
	e.translate(t, postType, p, "en", "hello", fields{"title": "Hello", "tags": []string{tag.DocID}})

	wantIn(t, e.body(t, "/blog/pryvit"), `href="/blog/category/notatky">Нотатки</a>`, `href="/blog/tag/dumky">Думки</a>`,
		`href="/blog/author/ivan">Іван</a>`)
	en := e.body(t, "/en/blog/hello")
	wantIn(t, en, `<span class="post-category">Нотатки</span>`, "<li>Думки</li>", `<p class="author-name">Іван</p>`)
	wantNotIn(t, en, "/blog/category/", "/blog/tag/", "/blog/author/")
	feed := e.body(t, "/en/blog")
	wantIn(t, feed, `<span class="post-category">Нотатки</span>`)
	wantNotIn(t, feed, "/blog/category/")
}

// The feed's category tree carries each category's address in the site's address mode, none for a category without
// a live row in the language.
func TestFeedCategoryTree(t *testing.T) {
	e := newEnv(t, "probe")
	top := e.term(t, "blog_categories", "posibnyky", "Посібники")
	e.translate(t, categories, top, "en", "tutorials", fields{"title": "Tutorials"})
	sub := e.term(t, "blog_categories", "go", "Го")
	if err := e.tax.Move(t.Context(), e.site.ID, catVocab, sub.DocID, top.DocID, 0); err != nil {
		t.Fatal(err)
	}
	p := e.live(t, postType, "pryvit", fields{"title": "Привіт", "category": []string{sub.DocID}})
	e.translate(t, postType, p, "en", "hello", fields{"title": "Hello"})

	wantIn(t, e.body(t, "/blog"), "[Посібники|0|1|/blog/category/posibnyky][Го|1|1|/blog/category/go]")
	wantIn(t, e.body(t, "/en/blog"), "[Tutorials|0|1|/en/blog/category/tutorials][Го|1|1|]")
	e.setting(t, "blog", map[string]any{"categoryPaths": "nested"})
	wantIn(t, e.body(t, "/blog"), "[Посібники|0|1|/blog/category/posibnyky][Го|1|1|/blog/category/posibnyky/go]")
}

// A category page carries the same category tree as the feed (tree order, counts, addresses in the site's address
// mode, none for a category without a live row in the language); a tag page has none.
func TestCategoryPageTree(t *testing.T) {
	e := newEnv(t, "probe")
	top := e.term(t, "blog_categories", "posibnyky", "Посібники")
	e.translate(t, categories, top, "en", "tutorials", fields{"title": "Tutorials"})
	sub := e.term(t, "blog_categories", "go", "Го")
	if err := e.tax.Move(t.Context(), e.site.ID, catVocab, sub.DocID, top.DocID, 0); err != nil {
		t.Fatal(err)
	}
	tag := e.term(t, "blog_tags", "dumky", "Думки")
	p := e.live(t, postType, "pryvit", fields{"title": "Привіт", "category": []string{sub.DocID}, "tags": []string{tag.DocID}})
	e.translate(t, postType, p, "en", "hello", fields{"title": "Hello"})

	// The tree is the whole tree, as in the feed, seen from any category page.
	wantIn(t, e.body(t, "/blog/category/posibnyky"), "CATEGORY [Посібники|0|1|/blog/category/posibnyky][Го|1|1|/blog/category/go]")
	wantIn(t, e.body(t, "/blog/category/go"), "CATEGORY [Посібники|0|1|/blog/category/posibnyky][Го|1|1|/blog/category/go]")
	wantIn(t, e.body(t, "/en/blog/category/tutorials"), "CATEGORY [Tutorials|0|1|/en/blog/category/tutorials][Го|1|1|]")
	e.setting(t, "blog", map[string]any{"categoryPaths": "nested"})
	wantIn(t, e.body(t, "/blog/category/posibnyky/go"), "CATEGORY [Посібники|0|1|/blog/category/posibnyky][Го|1|1|/blog/category/posibnyky/go]")
	wantIn(t, e.body(t, "/blog/tag/dumky"), "TAG 0")
}

// On a site with every language prefixed the feed address stays unprefixed: the request answers 200 without a
// redirect, and the language copy at /en/blog/rss.xml is no such page.
func TestRSSPrefixedSiteKeepsAddress(t *testing.T) {
	e := newEnv(t, "plain")
	e.live(t, postType, "pryvit", fields{"title": "Привіт", "date": "2026-03-04T10:00:00Z"})
	if err := e.app.Sites().SetURLMode(context.Background(), e.site.ID, site.URLPrefixed); err != nil {
		t.Fatal(err)
	}

	rec := e.get("/blog/rss.xml")
	if rec.Code != 200 || rec.Header().Get("Location") != "" {
		t.Errorf("/blog/rss.xml = %d Location %q, want 200 without one", rec.Code, rec.Header().Get("Location"))
	}
}
