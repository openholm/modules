package blog

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"openholm.com/core/preview"
	"openholm.com/core/themetest"
)

// previewOf answers the editor's preview of entry id of type typ.
func (e env) previewOf(t *testing.T, typ, id string) string {
	t.Helper()
	raw, err := preview.NewStore(e.db, time.Now).Create(context.Background(), e.site.ID, typ, id, preview.KindPanel, time.Hour, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	rec := e.get("/_preview/" + raw)
	if rec.Code != http.StatusOK {
		t.Fatalf("preview of %s %s = %d:\n%s", typ, id, rec.Code, rec.Body)
	}
	return rec.Body.String()
}

// The drafts of an author, a tag and a category preview like their pages, with the live posts their pages list; the
// manifest says each has a preview.
func TestPreviewAuthorAndTerms(t *testing.T) {
	e := newEnv(t, "plain")
	ivan := e.live(t, authorType, "ivan", fields{"title": "Іван"})
	goTag := e.term(t, "blog_tags", "go", "Го")
	cat := e.term(t, "blog_categories", "notatky", "Нотатки")
	fresh := e.draft(t, categories, "chernetka", fields{"title": "Чернетка категорії"}) // never published
	e.live(t, postType, "pryvit", fields{"title": "Привіт", "author": ivan.DocID, "tags": []string{goTag.DocID},
		"category": []string{cat.DocID}})

	ivan = e.update(t, authorType, ivan, "ivan", fields{"title": "Іван Новий", "bio": "Чернетка біографії"})
	page := themetest.StripMarks(e.previewOf(t, authorType, ivan.ID))
	wantIn(t, page, `<h1 class="author-name">Іван Новий</h1>`, "Чернетка біографії", "Привіт")

	goTag = e.update(t, tags, goTag, "go", fields{"title": "Го (чернетка)"})
	page = themetest.StripMarks(e.previewOf(t, tags, goTag.ID))
	wantIn(t, page, "<h1>Го (чернетка)</h1>", `class="blog-term blog-tag"`, "Привіт")

	cat = e.update(t, categories, cat, "notatky", fields{"title": "Нотатки (чернетка)"})
	wantIn(t, themetest.StripMarks(e.previewOf(t, categories, cat.ID)), "<h1>Нотатки (чернетка)</h1>", `class="blog-term blog-category"`, "Привіт")
	page = themetest.StripMarks(e.previewOf(t, categories, fresh.ID))
	wantIn(t, page, "<h1>Чернетка категорії</h1>", `class="blog-empty"`)

	m := decode[struct {
		Collections map[string]struct {
			Preview     bool   `json:"preview"`
			HasBlocks   bool   `json:"hasBlocks"`
			AddressBase string `json:"addressBase"`
		}
	}](t, e.api("GET", fmt.Sprintf("/sites/%d/manifest", e.site.ID), nil), 200)
	for typ, want := range map[string]string{postType: "true true /blog/", authorType: "true false /blog/author/",
		tags: "true false /blog/tag/", categories: "true false /blog/category/"} {
		c := m.Collections[typ]
		if got := fmt.Sprintf("%v %v %s", c.Preview, c.HasBlocks, c.AddressBase); got != want {
			t.Errorf("manifest %s = %s, want %s", typ, got, want)
		}
	}
}

// The admin shows each blog entry's public address: posts and authors under the base, categories by the site's
// address mode.
func TestAdminAddresses(t *testing.T) {
	e := newEnv(t, "plain")
	e.setting(t, "blog", map[string]any{"categoryPaths": "nested"})
	top := e.term(t, "blog_categories", "tutorialy", "Туторіали")
	sub := e.draft(t, categories, "go", fields{"title": "Го"})
	if err := e.tax.Move(t.Context(), e.site.ID, catVocab, sub.DocID, top.DocID, 0); err != nil {
		t.Fatal(err)
	}
	post := e.draft(t, postType, "pryvit", fields{"title": "Привіт"})
	author := e.live(t, authorType, "ivan", fields{"title": "Іван"})
	authorEN := e.translate(t, authorType, author, "en", "ivan-en", fields{"title": "Ivan"})
	address := func(typ, id string) string {
		t.Helper()
		return decode[struct{ Address string }](t, e.api("GET", e.entries(typ)+"/"+id, nil), 200).Address
	}
	for _, c := range []struct{ typ, id, want string }{
		{postType, post.ID, "/blog/pryvit"}, {authorType, author.ID, "/blog/author/ivan"},
		{authorType, authorEN.ID, "/en/blog/author/ivan-en"}, {categories, sub.ID, "/blog/category/tutorialy/go"},
		{categories, top.ID, "/blog/category/tutorialy"},
	} {
		if got := address(c.typ, c.id); got != c.want {
			t.Errorf("address of %s %s = %q, want %q", c.typ, c.id, got, c.want)
		}
	}
	e.setting(t, "blog", map[string]any{"categoryPaths": "flat"})
	if got := address(categories, sub.ID); got != "/blog/category/go" {
		t.Errorf("flat category address = %q, want /blog/category/go", got)
	}
}

// The sidebar category tree of the feed and of a category page leaves out the categories with no live posts in the
// language, on them or below them; a parent with posts only below it stays.
func TestCategoryTreeLeavesOutEmpty(t *testing.T) {
	e := newEnv(t, "probe")
	top := e.term(t, "blog_categories", "posibnyky", "Посібники")
	sub := e.term(t, "blog_categories", "go", "Го")
	empty := e.term(t, "blog_categories", "porozhnia", "Порожня")
	lonely := e.term(t, "blog_categories", "samotnia", "Самотня")
	ctx := t.Context()
	for _, mv := range [][2]string{{sub.DocID, top.DocID}, {empty.DocID, top.DocID}} {
		if err := e.tax.Move(ctx, e.site.ID, catVocab, mv[0], mv[1], 0); err != nil {
			t.Fatal(err)
		}
	}
	e.live(t, postType, "pryvit", fields{"title": "Привіт", "category": []string{sub.DocID}})
	e.draft(t, postType, "chernetka", fields{"title": "Чернетка", "category": []string{lonely.DocID}})

	for _, path := range []string{"/blog", "/blog/category/posibnyky"} {
		page := e.body(t, path)
		wantIn(t, page, "[Посібники|0|1|/blog/category/posibnyky][Го|1|1|/blog/category/go]")
		wantNotIn(t, page, "Порожня", "Самотня")
	}
	wantNotIn(t, e.body(t, "/en/blog"), "[") // no live posts in en: no category at all
}

// A category's page n with a trailing slash answers 301 to its address; a nested category slugged "page" is a
// category, not a page number, while the RF3 bounds stay 404.
func TestCategoryPagePaths(t *testing.T) {
	e := newEnv(t, "plain")
	e.setting(t, "blog", map[string]any{"perPage": 1})
	goCat := e.term(t, "blog_categories", "go", "Го")
	for i := 1; i <= 2; i++ {
		e.live(t, postType, fmt.Sprintf("p%d", i), fields{"title": fmt.Sprintf("Допис %d", i), "category": []string{goCat.DocID},
			"date": fmt.Sprintf("2026-01-0%dT10:00:00Z", i)})
	}
	wantRedirect(t, e.get("/blog/category/go/page/2/"), "/blog/category/go/page/2")
	wantCards(t, "page 2", e.body(t, "/blog/category/go/page/2"), "Допис 1")

	e.setting(t, "blog", map[string]any{"categoryPaths": "nested", "perPage": 10})
	top := e.term(t, "blog_categories", "tutorialy", "Туторіали")
	page := e.term(t, "blog_categories", "page", "Сторінка")
	leaf := e.term(t, "blog_categories", "golang", "Голанг")
	ctx := t.Context()
	for _, mv := range [][2]string{{page.DocID, top.DocID}, {leaf.DocID, page.DocID}} {
		if err := e.tax.Move(ctx, e.site.ID, catVocab, mv[0], mv[1], 0); err != nil {
			t.Fatal(err)
		}
	}
	e.live(t, postType, "pro-golang", fields{"title": "Про голанг", "category": []string{leaf.DocID}})
	wantIn(t, e.body(t, "/blog/category/tutorialy/page/golang"), "<h1>Голанг</h1>", "Про голанг")
	wantIn(t, e.body(t, "/blog/category/tutorialy/page"), "<h1>Сторінка</h1>", "Про голанг")
	for _, p := range []string{"x", "0", "02"} {
		e.wantStatus(t, "/blog/category/go/page/"+p, 404)
	}
}

// The structured data: an author page's ProfilePage is the page's WebPage node (one @id); the feed's Blog is the
// feed root on every page of it.
func TestJSONLDIDs(t *testing.T) {
	e := newEnv(t, "plain")
	e.setting(t, "seo", map[string]any{"visible": true})
	e.setting(t, "blog", map[string]any{"perPage": 1})
	ivan := e.live(t, authorType, "ivan", fields{"title": "Іван"})
	for i := 1; i <= 2; i++ {
		e.live(t, postType, fmt.Sprintf("p%d", i), fields{"title": fmt.Sprintf("Допис %d", i), "author": ivan.DocID})
	}
	if ld := ldNode(t, e.body(t, "/blog/author/ivan/page/2"), "ProfilePage"); ld["@id"] != "http://b.localhost/blog/author/ivan/page/2#webpage" {
		t.Errorf("ProfilePage @id = %v, want the page's WebPage", ld["@id"])
	}
	ld := ldNode(t, e.body(t, "/blog/page/2"), "Blog")
	main, _ := ld["mainEntityOfPage"].(map[string]any)
	if ld["@id"] != "http://b.localhost/blog#blog" || ld["url"] != "http://b.localhost/blog" ||
		main["@id"] != "http://b.localhost/blog/page/2#webpage" {
		t.Errorf("Blog on page 2 = %v", ld)
	}
}

// A card's reading time is the public string as the post page prints it: a theme's plural form for the count.
func TestCardReadingTextPlural(t *testing.T) {
	e := newEnv(t, "plural")
	e.live(t, postType, "pryvit", fields{"title": "Привіт"}, para(words(250)))
	wantIn(t, e.body(t, "/blog/pryvit"), `<span class="reading-time">2 хвилини</span>`)
	wantIn(t, e.body(t, "/blog"), `<span class="reading-time">2 хвилини</span>`)
}

// The feed's hreflang links name only the languages whose feed has posts; the language switcher keeps every one.
func TestFeedHreflangWithPosts(t *testing.T) {
	e := newEnv(t, "plain")
	e.setting(t, "seo", map[string]any{"visible": true})
	e.live(t, postType, "pryvit", fields{"title": "Привіт"})
	uk := e.body(t, "/blog")
	wantNotIn(t, uk, `<link rel="alternate" hreflang="en"`)
	wantIn(t, uk, `href="/en/blog"`) // the language switcher
	p := e.live(t, postType, "druhyi", fields{"title": "Другий"})
	e.translate(t, postType, p, "en", "second", fields{"title": "Second"})
	wantIn(t, e.body(t, "/blog"), `<link rel="alternate" hreflang="en" href="http://b.localhost/en/blog"`)
}

// An admin user is the author of at most one author on a site: a second author with the same user is refused at
// /fields/user, naming the other author.
func TestAuthorUserOnce(t *testing.T) {
	e := newEnv(t, "plain")
	mine := e.live(t, authorType, "ya", fields{"title": "Я", "user": e.user})
	rec := e.api("POST", e.entries(authorType), map[string]any{"slug": "druhyi", "fields": fields{"title": "Другий", "user": e.user}})
	if rec.Code != 422 || !strings.Contains(rec.Body.String(), `/fields/user`) || !strings.Contains(rec.Body.String(), `the author \"Я\"`) {
		t.Errorf("a second author of the user = %d %s", rec.Code, rec.Body)
	}
	other := e.live(t, authorType, "inshyi", fields{"title": "Інший"})
	rec = e.api("PUT", e.entries(authorType)+"/"+other.ID, map[string]any{"slug": "inshyi", "version": other.Version,
		"fields": fields{"title": "Інший", "user": e.user}})
	if rec.Code != 422 || !strings.Contains(rec.Body.String(), `/fields/user`) {
		t.Errorf("linking another author to the user = %d %s", rec.Code, rec.Body)
	}
	// The author itself saves again with its user; another user is free.
	e.update(t, authorType, mine, "ya", fields{"title": "Я сам", "user": e.user})
	e.update(t, authorType, other, "inshyi", fields{"title": "Інший", "user": e.user + 1})
}

// The blog's types and vocabularies share the Blog group of the Content panel, one level.
func TestManifestBlogGroup(t *testing.T) {
	e := newEnv(t, "plain")
	m := decode[struct {
		Sections []struct {
			ID     string
			Groups []struct{ ID, Label string }
			Items  []struct{ ID, Group, Icon string }
		}
	}](t, e.api("GET", fmt.Sprintf("/sites/%d/manifest", e.site.ID), nil), 200)
	var content, icons []string
	for _, s := range m.Sections {
		if s.ID != "content" {
			continue
		}
		if fmt.Sprint(s.Groups) != "[{blog Blog}]" {
			t.Errorf("groups = %v, want [{blog Blog}]", s.Groups)
		}
		for _, it := range s.Items {
			if it.Group == "blog" {
				content, icons = append(content, it.ID), append(icons, it.Icon)
			}
		}
	}
	if got, want := strings.Join(content, ","), "blog.post,taxonomy.blog_categories,taxonomy.blog_tags,blog.author"; got != want {
		t.Errorf("blog group items = %s, want %s", got, want)
	}
	if got, want := strings.Join(icons, ","), "newspaper,folder-tree,tag,user"; got != want {
		t.Errorf("blog icons = %s, want %s", got, want)
	}
}

// Blog off, taxonomy on: no Blog group; the blog's vocabularies (taxonomy's collections) show in types.
func TestManifestBlogOffNoGroup(t *testing.T) {
	e := newEnv(t, "plain")
	if rec := e.api("PUT", fmt.Sprintf("/sites/%d/modules/blog", e.site.ID), map[string]bool{"enabled": false}); rec.Code != 200 {
		t.Fatalf("blog off: %d %s", rec.Code, rec.Body)
	}
	m := decode[struct {
		Sections []struct {
			ID     string
			Groups []struct{ ID, Label string }
			Items  []struct{ ID, Group string }
		}
	}](t, e.api("GET", fmt.Sprintf("/sites/%d/manifest", e.site.ID), nil), 200)
	for _, s := range m.Sections {
		if len(s.Groups) != 0 {
			t.Errorf("section %s groups = %v, want none", s.ID, s.Groups)
		}
		for _, it := range s.Items {
			if it.Group == "blog" {
				t.Errorf("item %s still in the blog group", it.ID)
			}
		}
	}
}
