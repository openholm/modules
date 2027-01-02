package blog

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"openholm.com/core/module"
	"openholm.com/core/rendercache"
	"openholm.com/core/site"
	"openholm.com/modules/blocks"
	"openholm.com/modules/content"
	"openholm.com/modules/seo"
	"openholm.com/modules/taxonomy"
)

// FeedView is the data the feed templates receive (as .Data): page/blog.index, for the feed and its pages.
type FeedView struct {
	// Title is the title of the pages entry "blog" of the request language, else the public string "blog.title".
	Title string
	// Page is the pages entry "blog" of the request language that heads the feed, viewed as the pages module views
	// it (content.Module.NewView: Title, Description, Cover, Blocks, Fields); nil when none is live. Every page of
	// the feed has it.
	Page *content.View
	// Posts are the posts of this page of the feed, newest first; empty when the language has none.
	Posts []PostCard
	// Pager is where this page is among the feed's pages.
	Pager Pager
	// Categories are the categories of the blog with live posts in the request language (on them or below them) in
	// tree order (each term, then the terms below it, .Depth deep), with their counts of those posts
	// (taxonomy.Module.Tree) and their addresses, for a sidebar.
	Categories []CategoryLink
	// Translations are the languages of the feed (their first page), for the language switcher and hreflang.
	Translations []Translation
	// SEO is the data of the seo/head templates.
	SEO seo.Head
	// JSONLD is the feed's structured data (a schema.org Blog), printed with jsonld in a script of its own.
	JSONLD any
}

// PostView is the data the post templates receive (as .Data): page/blog.post/<slug>, else page/blog.post.
type PostView struct {
	Entry   content.Entry
	Title   string
	Summary string
	// Date is the post's effective date: its date field, else its first publication; DateText is it as
	// YYYY-MM-DD in the site's time zone.
	Date     time.Time
	DateText string
	// ReadingTime is the minutes its blocks take to read (200 words a minute, at least 1).
	ReadingTime int
	// Cover is the post's cover, resolved for img (its main image); nil when it has none.
	Cover  *module.MediaRef
	Blocks []blocks.View
	// Category is the post's category (shared by its languages); nil without one. Crumbs are the categories above
	// it, the top-level one first (empty for a top-level category or none).
	Category *TermLink
	Crumbs   []TermLink
	// Tags are the post's tags in this language, in their order.
	Tags []TermLink
	// Author is the post's author (shared by its languages); nil without one.
	Author *AuthorCard
	// Related are the posts shown under it (at most 3): the chosen ones in their order, then the posts sharing most
	// tags and categories with it, newest first; only posts live in its language, never itself; empty for none.
	Related []PostCard
	// Translations are the published languages of the post's document, for the language switcher and hreflang.
	Translations []Translation
	SEO          seo.Head
	// JSONLD is the post's structured data (a schema.org BlogPosting and its BreadcrumbList), printed with jsonld
	// in a script of its own.
	JSONLD any
}

// PostCard is a post in a list (the feed, a tag, category or author page, related posts, the latest-posts block,
// RSS).
type PostCard struct {
	Title, Summary string
	URL            string // public path with the language prefix
	// Date is the effective date (as PostView.Date); DateText is it as YYYY-MM-DD in the site's time zone.
	Date        time.Time
	DateText    string
	ReadingTime int
	// ReadingText is ReadingTime as the public string blog.minutes of the page's language ("3 min read"); empty
	// when ReadingTime is 0.
	ReadingText string
	Cover       *module.MediaRef // nil when the post has none
	Category    *TermLink        // nil without one

	entry content.Entry // the live copy listed (fields, no blocks)
}

// TermLink is a tag or a category: its title in the page's language (else the default language's) and the address
// of its page in the page's language; empty when it has none there (no live row in that language), and the title
// is then printed without a link.
type TermLink struct {
	Title, URL string
}

// CategoryLink is a category in the feed's tree: the taxonomy.TreeTerm (.Doc, .Title, .Slug, .Path, .Parent,
// .Depth, .Count, .Children) and the address of its page in the page's language, by the site's category address
// mode; URL is empty when the category has no live row in that language (it is shown by its default-language title).
type CategoryLink struct {
	taxonomy.TreeTerm
	URL string
}

// categoryLinks are the categories of tree with live posts of the language on them or below them (Count, as for
// TermView.Children; a parent with posts only below it stays), with their addresses in the site's address mode, in
// tree order; .Children counts the ones kept.
func (m *Module) categoryLinks(ctx context.Context, s site.Site, tree []taxonomy.TreeTerm, locale string, mode taxonomy.PathMode) []CategoryLink {
	out := make([]CategoryLink, 0, len(tree))
	kids := map[string]int{}
	for _, c := range tree {
		if c.Count == 0 { // the categories below it have none either
			continue
		}
		kids[c.Parent]++
		out = append(out, CategoryLink{TreeTerm: c, URL: m.categoryLink(ctx, s, c.Term, locale, mode).URL})
	}
	for i := range out {
		out[i].Children = kids[out[i].Doc]
	}
	return out
}

// AuthorCard is a post's author.
type AuthorCard struct {
	Name, Role string
	URL        string           // the author's page, with the language prefix; empty without a live row in the page's language
	Photo      *module.MediaRef // nil when the author has none

	permalink string   // URL on the primary host; empty when URL is
	sameAs    []string // the addresses of the author's links
}

// Pager is the place of a page in a paged list.
type Pager struct {
	Page, Pages int    // 1-based; Pages is at least 1
	Prev, Next  string // the addresses of the page before and after; empty on the first and the last
}

// Translation is one published language of a page (content.Translation).
type Translation = content.Translation

// SEOHead implements seo.Provider.
func (v FeedView) SEOHead() *seo.Head { return &v.SEO }

// SEOHead implements seo.Provider.
func (v PostView) SEOHead() *seo.Head { return &v.SEO }

// DocID is the document of the post, shared by its languages.
func (v PostView) DocID() string { return v.Entry.DocID }

// The pages entry heading the feed: its blocks, title and seo fields.
const (
	pagesType = "pages.page"
	feedSlug  = "blog"
)

// feedPath is the address of page n of the feed within a language.
func (m *Module) feedPath(n int) string { return pagePath(m.base, n) }

// pagePath is the address of page n of the list at base: base itself for the first page, base/page/n after it.
func pagePath(base string, n int) string {
	if n <= 1 {
		return base
	}
	return base + "/page/" + strconv.Itoa(n)
}

// pageNumber reads the n of a …/page/{n} address: a number from 1 written plainly ("02", "0", "-1", "x" are not).
func pageNumber(raw string) (int, bool) {
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || strconv.Itoa(n) != raw {
		return 0, false
	}
	return n, true
}

// blogPage is the live pages entry "blog" of locale that heads the feed; nil when there is none. The render is
// tagged with it, or with the pages type while there is none (one published later changes the page).
func (m *Module) blogPage(ctx context.Context, s site.Site, locale string) (*content.Entry, error) {
	page, err := m.content.Published(ctx, s.ID, pagesType, locale, feedSlug)
	switch {
	case err == nil:
		rendercache.Tag(ctx, "doc:"+page.DocID)
		return &page, nil
	case errors.Is(err, content.ErrNotFound):
		rendercache.Tag(ctx, "type:"+pagesType)
		return nil, nil
	default:
		return nil, err
	}
}

// feeds is the RSS feed of locale, for the head of every blog page.
func (m *Module) feeds(ctx context.Context, s site.Site, locale string) []seo.Feed {
	return []seo.Feed{{Title: m.feedTitle(ctx, s), URL: site.PublicURL(s, locale, m.base+"/rss.xml", false)}}
}

// feedTitle is the title of the request language's feed: "<site> — <blog.title>".
func (m *Module) feedTitle(ctx context.Context, s site.Site) string {
	return s.Name + " — " + module.Text(ctx, "blog.title")
}

// paging cuts all into pages of per posts: the posts of page n (1-based) and its pager, whose links are the pages
// of the list at base (pagePath) in locale; ok is false for a page past the last (the first page always exists,
// empty for no posts).
func (m *Module) paging(s site.Site, locale, base string, all []PostCard, n, per int) ([]PostCard, Pager, bool) {
	pages := max(1, (len(all)+per-1)/per)
	if n < 1 || n > pages {
		return nil, Pager{}, false
	}
	p := Pager{Page: n, Pages: pages}
	if n > 1 {
		p.Prev = site.PublicURL(s, locale, pagePath(base, n-1), false)
	}
	if n < pages {
		p.Next = site.PublicURL(s, locale, pagePath(base, n+1), false)
	}
	from := (n - 1) * per
	return all[from:min(from+per, len(all))], p, true
}

// renderFeed answers page n of the feed in locale with the posts all, headed by page when it is not nil; a page
// past the last is a 404.
func (m *Module) renderFeed(w http.ResponseWriter, r *http.Request, s site.Site, locale string, n int, page *content.Entry, all []PostCard) {
	ctx := r.Context()
	shown, pager, ok := m.paging(s, locale, m.base, all, n, m.perPage(ctx, s.ID))
	if !ok {
		m.r.NotFound(w, r)
		return
	}
	v := FeedView{Title: module.Text(ctx, "blog.title"), Pager: pager, Posts: m.cards(ctx, s, shown)}
	fields, description, summary := json.RawMessage(`{}`), "", ""
	if page != nil {
		pv, err := m.content.NewView(*page, m.content.ViewOptions(ctx, s, *page, false, content.Reads{}))
		if err != nil {
			slog.ErrorContext(ctx, "blog: build the blog page view", "err", err)
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		v.Page = &pv
		v.Title = cmp.Or(pv.Title, v.Title)
		fields, description = page.Fields, pv.Description
		summary = m.content.Blocks().Summary(pv.Blocks, seo.SummaryLength)
	}
	cats, err := m.tax.Tree(ctx, s.ID, catVocab, locale, true)
	if err != nil {
		slog.ErrorContext(ctx, "blog: categories", "err", err)
		rendercache.NoStore(ctx)
	}
	mode := m.categoryMode(ctx, s.ID)
	v.Categories = m.categoryLinks(ctx, s, cats, locale, mode)
	v.Translations = m.feedTranslations(ctx, s, locale)
	var langs []seo.Alternate
	if n == 1 { // hreflang only between first pages, and only to the languages whose feed has posts
		langs = seo.Alternates(m.withPosts(v.Translations, func(l string) bool { return len(m.posts(ctx, s, l)) > 0 }))
	}
	var cover *module.MediaRef
	var pageBlocks []blocks.View
	if v.Page != nil {
		cover = v.Page.Cover
		pageBlocks = v.Page.Blocks
	}
	v.SEO = seo.NewHead(seo.Page{
		Site: s, Locale: locale, Path: m.feedPath(n), Fields: fields, Title: v.Title, Description: description,
		Summary: summary, Languages: langs, Media: m.content.MediaOf(ctx, s.ID), Cover: cover,
		Setting: func(key string) any { return m.reg.Setting(ctx, s.ID, key) }, Feeds: m.feeds(ctx, s, locale),
		ModuleOn: m.moduleOn(ctx, s.ID), NoIndex: blocks.HasActiveListing(pageBlocks),
	})
	v.JSONLD = blogJSONLD(v, site.PublicURL(s, locale, m.base, true))
	m.r.RenderFirst(w, r, http.StatusOK, []string{"page/blog.index"}, v)
}

// feedTranslations lists the languages of the feed, which every visible language has, in the site's order: a
// language whose blog page is hidden from search engines is left out. The page is tagged with the blog page of each
// language, or with the pages type where there is none.
func (m *Module) feedTranslations(ctx context.Context, s site.Site, locale string) []Translation {
	var out []Translation
	for _, l := range s.Locales {
		if l.Hidden {
			continue
		}
		t := Translation{
			Locale: l.Code, URL: site.PublicURL(s, l.Code, m.base, false),
			Permalink: site.PublicURL(s, l.Code, m.base, true), Current: l.Code == locale,
		}
		page, err := m.blogPage(ctx, s, l.Code)
		if err != nil {
			slog.ErrorContext(ctx, "blog: feed translations", "locale", l.Code, "err", err)
			rendercache.NoStore(ctx)
			continue
		}
		if page != nil {
			if m.content.HiddenFromSearch(ctx, *page) {
				continue
			}
			t.Title, t.Fields = decodeFields(page.Fields).str("title"), page.Fields
		}
		out = append(out, t)
	}
	return out
}

// renderPost answers the page of post e: its live copy, or its draft in a preview.
func (m *Module) renderPost(w http.ResponseWriter, r *http.Request, s site.Site, e content.Entry, preview bool) {
	ctx := r.Context()
	cv, err := m.content.NewView(e, m.content.ViewOptions(ctx, s, e, preview, content.Reads{}))
	if err != nil {
		slog.ErrorContext(ctx, "blog: build the post view", "slug", e.Slug, "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	f := fieldMap(cv.Fields)
	date := effectiveDate(e, f)
	v := PostView{
		Entry: e, Title: cv.Title, Summary: cv.Description, Date: date, DateText: dateText(date, m.location(ctx, s.ID)),
		ReadingTime: m.content.Blocks().ReadingTime(cv.Blocks), Cover: cv.Cover, Blocks: cv.Blocks,
		Author: m.authorCard(ctx, s, e.Locale, f.str("author")),
	}
	live := !preview // a preview shows the terms' drafts too
	for _, t := range m.termsOf(ctx, s, e, "tags", live) {
		v.Tags = append(v.Tags, m.tagLink(s, t, e.Locale))
	}
	if cats := m.termsOf(ctx, s, e, "category", live); len(cats) > 0 {
		mode := m.categoryMode(ctx, s.ID)
		l := m.categoryLink(ctx, s, cats[0], e.Locale, mode)
		v.Category = &l
		if cats[0].Path != "" { // it has ancestors
			v.Crumbs = m.crumbs(ctx, s, e.Locale, cats[0].Doc, live, mode)
		}
	}
	v.Translations = m.content.Languages(ctx, s, e, content.Reads{})
	v.SEO = seo.NewHead(seo.Page{
		Site: s, Locale: e.Locale, Path: m.postPath(e.Slug), Fields: e.Fields, Title: v.Title, Description: v.Summary,
		Summary: m.content.Blocks().Summary(v.Blocks, seo.SummaryLength), Languages: seo.Alternates(v.Translations),
		Media: m.content.MediaOf(ctx, s.ID), Cover: v.Cover, Setting: func(key string) any { return m.reg.Setting(ctx, s.ID, key) },
		Feeds: m.feeds(ctx, s, e.Locale), OGType: "article", ModuleOn: m.moduleOn(ctx, s.ID),
		NoIndex: blocks.HasActiveListing(v.Blocks),
	})
	v.Related = m.related(ctx, s, e, relatedCount)
	v.JSONLD = m.postJSONLD(ctx, s, v)
	m.r.RenderFirst(w, r, http.StatusOK, []string{"page/" + postType + "/" + e.Slug, "page/" + postType}, v)
}

// crumbs are the categories above category doc as locale shows them (live ones only when live), the top-level one
// first, as links.
func (m *Module) crumbs(ctx context.Context, s site.Site, locale, doc string, live bool, mode taxonomy.PathMode) []TermLink {
	tree, err := m.tax.Tree(ctx, s.ID, catVocab, locale, live)
	if err != nil {
		slog.ErrorContext(ctx, "blog: categories above a post's", "err", err)
		rendercache.NoStore(ctx)
		return nil
	}
	return m.crumbsIn(ctx, s, tree, doc, locale, mode)
}

// crumbsIn are the categories above category doc in tree (taxonomy.Module.Tree in locale), the top-level one first,
// as links.
func (m *Module) crumbsIn(ctx context.Context, s site.Site, tree []taxonomy.TreeTerm, doc, locale string, mode taxonomy.PathMode) []TermLink {
	byDoc := make(map[string]taxonomy.TreeTerm, len(tree))
	for _, t := range tree {
		byDoc[t.Doc] = t
	}
	var out []TermLink
	for p := byDoc[doc].Parent; p != ""; p = byDoc[p].Parent {
		out = append([]TermLink{m.categoryLink(ctx, s, byDoc[p].Term, locale, mode)}, out...)
	}
	return out
}
