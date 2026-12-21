package blog

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"

	"openholm.com/core/module"
	"openholm.com/core/rendercache"
	"openholm.com/core/site"
	"openholm.com/modules/content"
	"openholm.com/modules/seo"
)

// AuthorView is the data the author template receives (as .Data): page/blog.author, for an author's page and its
// pages.
type AuthorView struct {
	// Name, Role and Bio are the author's in the request language.
	Name, Role, Bio string
	// Photo is the author's photo (shared by the languages), resolved for img; nil when there is none.
	Photo *module.MediaRef
	// Links are the author's links (shared by the languages), in their order.
	Links []Link
	// Posts are the author's live posts of the request language on this page, newest first; empty for none.
	Posts []PostCard
	// Pager is where this page is among the author's pages.
	Pager Pager
	// Translations are the languages the author is live in (their first page), for the language switcher and
	// hreflang.
	Translations []Translation
	SEO          seo.Head
	// JSONLD is the page's structured data (a schema.org ProfilePage about a Person), printed with jsonld in a
	// script of its own.
	JSONLD any
}

// Link is one of an author's links.
type Link struct {
	Label, URL string
}

// SEOHead implements seo.Provider.
func (v AuthorView) SEOHead() *seo.Head { return &v.SEO }

// authorPath is the address of the author with slug within a language: "<base>/author/<slug>".
func (m *Module) authorPath(slug string) string { return m.base + "/author/" + slug }

// authorLinks are the links of an author's fields; an item without an http(s) URL is left out.
func authorLinks(f fieldMap) []Link {
	list, _ := f["links"].([]any)
	var out []Link
	for _, item := range list {
		o, _ := item.(map[string]any)
		l := Link{Label: fieldMap(o).str("label"), URL: fieldMap(o).str("url")}
		if l.URL != "" {
			out = append(out, l)
		}
	}
	return out
}

// linkURLs are the URLs of ls.
func linkURLs(ls []Link) []string {
	var out []string
	for _, l := range ls {
		out = append(out, l.URL)
	}
	return out
}

// photo is the photo of an author's fields f resolved for img; nil for none.
func (m *Module) photo(ctx context.Context, s site.Site, f fieldMap) *module.MediaRef {
	if v := f["photo"]; v != nil {
		if r := m.content.MediaOf(ctx, s.ID)(v); r.Picture() {
			return r
		}
	}
	return nil
}

// byAuthor are the cards of all whose post's author is document doc.
func byAuthor(all []PostCard, doc string) []PostCard {
	var out []PostCard
	for _, c := range all {
		if decodeFields(c.entry.Fields).str("author") == doc {
			out = append(out, c)
		}
	}
	return out
}

// serveAuthor renders <base>/author/{slug}: the first page of an author.
func (m *Module) serveAuthor(w http.ResponseWriter, r *http.Request) {
	m.serveAuthorAt(w, r, 1, false)
}

// serveAuthorPage renders <base>/author/{slug}/page/{n} (the paging rules of the feed).
func (m *Module) serveAuthorPage(w http.ResponseWriter, r *http.Request) {
	n, ok := pageNumber(chi.URLParam(r, "n"))
	if !ok {
		m.r.NotFound(w, r)
		return
	}
	m.serveAuthorAt(w, r, n, true)
}

// serveAuthorAt renders page n of the live author with the request's slug in the request language; a former slug
// answers 301 to the current address (and /page/1 to the first page), an author without a live row in the
// language 404.
func (m *Module) serveAuthorAt(w http.ResponseWriter, r *http.Request, n int, paged bool) {
	slug := chi.URLParam(r, "slug")
	if !content.ValidSlug(slug) { // reject before any database query
		m.r.NotFound(w, r)
		return
	}
	s, ok := requestSite(w, r)
	if !ok {
		return
	}
	r = r.WithContext(withMemo(r.Context()))
	ctx := r.Context()
	locale := requestLocale(r, s)
	a, err := m.content.Published(ctx, s.ID, authorType, locale, slug)
	if errors.Is(err, content.ErrNotFound) {
		if target, ok := m.content.Redirect(ctx, s.ID, authorType, locale, slug); ok {
			content.RedirectTo(w, r, site.PublicURL(s, locale, pagePath(m.authorPath(target), n), false))
			return
		}
		m.r.NotFound(w, r)
		return
	}
	if err != nil {
		slog.ErrorContext(ctx, "blog: load author", "slug", slug, "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	if paged && n == 1 {
		content.RedirectTo(w, r, site.PublicURL(s, locale, m.authorPath(slug), false))
		return
	}
	rendercache.Tag(ctx, "doc:"+a.DocID)
	m.renderAuthor(w, r, s, a, n)
}

// renderAuthor answers page n of the page of author a in a's language: its live copy, or its draft in a preview
// (always the first page). The posts are the author's live ones either way; a page past the last is a 404.
func (m *Module) renderAuthor(w http.ResponseWriter, r *http.Request, s site.Site, a content.Entry, n int) {
	ctx := r.Context()
	locale := a.Locale
	base := m.authorPath(a.Slug)
	all := byAuthor(m.posts(ctx, s, locale), a.DocID)
	shown, pager, ok := m.paging(s, locale, base, all, n, m.perPage(ctx, s.ID))
	if !ok {
		m.r.NotFound(w, r)
		return
	}
	f := decodeFields(a.Fields)
	v := AuthorView{
		Name: f.str("title"), Role: f.str("role"), Bio: f.str("bio"), Photo: m.photo(ctx, s, f), Links: authorLinks(f),
		Posts: m.cards(ctx, s, shown), Pager: pager, Translations: m.content.Languages(ctx, s, a, content.Reads{}),
	}
	var langs []seo.Alternate
	if n == 1 { // hreflang only between first pages, and only to the languages where the author has posts
		langs = seo.Alternates(m.withPosts(v.Translations, func(l string) bool {
			return len(byAuthor(m.posts(ctx, s, l), a.DocID)) > 0
		}))
	}
	fields := a.Fields
	if len(all) == 0 {
		fields = noindex(fields)
	}
	v.SEO = seo.NewHead(seo.Page{
		Site: s, Locale: locale, Path: pagePath(base, n), Fields: fields, Title: v.Name, Description: v.Bio,
		Languages: langs, Media: m.content.MediaOf(ctx, s.ID), Cover: v.Photo,
		Setting: func(key string) any { return m.reg.Setting(ctx, s.ID, key) }, Feeds: m.feeds(ctx, s, locale),
		ModuleOn: m.moduleOn(ctx, s.ID),
	})
	v.JSONLD = authorJSONLD(s, v, site.PublicURL(s, locale, base, true))
	m.r.RenderFirst(w, r, http.StatusOK, []string{"page/blog.author"}, v)
}

// previewAuthor is the Authors collection's Preview: the draft of author e as its first page, with its live posts.
func (m *Module) previewAuthor(w http.ResponseWriter, r *http.Request, s site.Site, e content.Entry) {
	m.renderAuthor(w, r.WithContext(withMemo(r.Context())), s, e, 1)
}

// withPosts keeps of ts the current language and the others for which has reports posts: a list page hreflang
// links only to the languages where it is not empty.
func (m *Module) withPosts(ts []Translation, has func(locale string) bool) []Translation {
	var out []Translation
	for _, t := range ts {
		if t.Current || has(t.Locale) {
			out = append(out, t)
		}
	}
	return out
}

// authorSitemapPath is the sitemap address of a live author (content TypeDef.SitemapPath): its page, left out in a
// language where the author has no live posts (the page would be empty and is not indexed).
func (m *Module) authorSitemapPath(ctx context.Context, siteID int64, e content.Entry) (string, bool) {
	s, err := m.reg.Sites().ByID(ctx, siteID)
	if err != nil {
		slog.ErrorContext(ctx, "blog: site of the sitemap", "site", siteID, "err", err)
		return "", false
	}
	if len(byAuthor(m.posts(withMemo(ctx), s, e.Locale), e.DocID)) == 0 {
		return "", false
	}
	return m.authorPath(e.Slug), true
}
