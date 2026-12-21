package blog

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"openholm.com/core/rendercache"
	"openholm.com/core/site"
	"openholm.com/modules/content"
	"openholm.com/modules/seo"
	"openholm.com/modules/taxonomy"
)

// TermView is the data the tag and category templates receive (as .Data): page/blog.tag and page/blog.category,
// for a term's page and its pages.
type TermView struct {
	// Title and Description are the term's in the request language.
	Title, Description string
	// Kind is "tag" or "category".
	Kind string
	// Crumbs are the categories above a category, the top-level one first (empty at the top level and for a tag);
	// Children are the categories right under it with live posts of the request language on them or below them, in
	// tree order (empty for a tag).
	Crumbs   []TermLink
	Children []TermLink
	// Categories are the categories of the blog with live posts in the request language, in tree order with their
	// counts and addresses, as in FeedView.Categories, for a sidebar; nil for a tag.
	Categories []CategoryLink
	// Posts are the live posts of the request language with the term on this page (for a category, with it or a
	// category below it), newest first; empty for none.
	Posts []PostCard
	// Pager is where this page is among the term's pages.
	Pager Pager
	// Translations are the languages the term is live in (their first page, by the site's category address mode),
	// for the language switcher and hreflang.
	Translations []Translation
	SEO          seo.Head
}

// SEOHead implements seo.Provider.
func (v TermView) SEOHead() *seo.Head { return &v.SEO }

// The kinds of term pages: the segment of their addresses below the base and TermView.Kind.
const (
	kindTag      = "tag"
	kindCategory = "category"
)

// serveTag renders <base>/tag/{slug}.
func (m *Module) serveTag(w http.ResponseWriter, r *http.Request) {
	m.serveTerm(w, r, tagVocab, chi.URLParam(r, "slug"), 1, false)
}

// serveTagPage renders <base>/tag/{slug}/page/{n} (the paging rules of the feed).
func (m *Module) serveTagPage(w http.ResponseWriter, r *http.Request) {
	n, ok := pageNumber(chi.URLParam(r, "n"))
	if !ok {
		m.r.NotFound(w, r)
		return
	}
	m.serveTerm(w, r, tagVocab, chi.URLParam(r, "slug"), n, true)
}

// serveCategory renders <base>/category/<path>, flat or nested, and its pages <base>/category/<path>/page/{n}. A
// path ending in "page/<x>" where x is no page number is a category's path (a nested category slugged "page"); a
// page's address with a trailing slash answers 301 to the page's own.
func (m *Module) serveCategory(w http.ResponseWriter, r *http.Request) {
	rest := chi.URLParam(r, "*")
	segs := strings.Split(strings.TrimPrefix(rest, "/"), "/")
	slash := len(segs) > 1 && segs[len(segs)-1] == ""
	if slash {
		segs = segs[:len(segs)-1]
	}
	if k := len(segs); k >= 3 && segs[k-2] == "page" { // a category's page n; "page" alone may be a category's slug
		if n, ok := pageNumber(segs[k-1]); ok {
			m.serveTermAt(w, r, catVocab, strings.Join(segs[:k-2], "/"), n, true, slash)
			return
		}
	}
	m.serveTerm(w, r, catVocab, rest, 1, false)
}

// serveTerm renders page n of the term of vocab at rest (the path below <base>/tag or <base>/category) in the
// request language. An address other than the term's current one (an old slug, the other category address mode, a
// trailing slash) and /page/1 answer 301 to the current one; a term without a live row in the language 404.
func (m *Module) serveTerm(w http.ResponseWriter, r *http.Request, vocab, rest string, n int, paged bool) {
	m.serveTermAt(w, r, vocab, rest, n, paged, false)
}

// serveTermAt is serveTerm; moved says the request's address differs from the one rest and n make (a trailing slash
// after the page number), so it answers 301 to the canonical one too.
func (m *Module) serveTermAt(w http.ResponseWriter, r *http.Request, vocab, rest string, n int, paged, moved bool) {
	s, ok := requestSite(w, r)
	if !ok {
		return
	}
	r = r.WithContext(withMemo(r.Context()))
	ctx := r.Context()
	locale := requestLocale(r, s)
	kind, mode := kindTag, taxonomy.Flat
	if vocab == catVocab {
		kind, mode = kindCategory, m.categoryMode(ctx, s.ID)
	}
	doc, canonical, err := m.tax.ResolvePath(ctx, s.ID, vocab, locale, rest, mode)
	if errors.Is(err, taxonomy.ErrNotFound) {
		m.r.NotFound(w, r)
		return
	}
	if err != nil {
		slog.ErrorContext(ctx, "blog: resolve a term", "vocabulary", vocab, "path", rest, "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	base := m.base + "/" + kind + canonical
	if moved || canonical != "/"+rest || paged && n == 1 {
		content.RedirectTo(w, r, site.PublicURL(s, locale, pagePath(base, n), false))
		return
	}
	te, err := m.content.PublishedDoc(ctx, s.ID, taxonomy.Vocabulary{Name: vocab}.Type(), doc, locale)
	if err != nil { // ResolvePath found its live row: a failure here is not a missing term
		slog.ErrorContext(ctx, "blog: load a term", "vocabulary", vocab, "doc", doc, "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	m.renderTerm(w, r, s, te, vocab, base, n)
}

// renderTerm answers page n of the page of term te of vocab at base (its address in te's language, without the
// page): its live copy, or its draft in a preview. The posts are the live ones of te's language with the term (for a
// category, with it or a category below it); a page past the last is a 404.
func (m *Module) renderTerm(w http.ResponseWriter, r *http.Request, s site.Site, te content.Entry, vocab, base string, n int) {
	ctx := r.Context()
	locale, doc := te.Locale, te.DocID
	kind, mode := kindTag, taxonomy.Flat
	if vocab == catVocab {
		kind, mode = kindCategory, m.categoryMode(ctx, s.ID)
	}
	all, err := m.termPosts(ctx, s, vocab, doc, locale)
	if err != nil {
		slog.ErrorContext(ctx, "blog: posts of a term", "vocabulary", vocab, "doc", doc, "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	shown, pager, ok := m.paging(s, locale, base, all, n, m.perPage(ctx, s.ID))
	if !ok {
		m.r.NotFound(w, r)
		return
	}
	f := decodeFields(te.Fields)
	v := TermView{
		Title: f.str("title"), Description: f.str("description"), Kind: kind, Posts: m.cards(ctx, s, shown), Pager: pager,
		Translations: m.termTranslations(ctx, s, te, vocab, kind, mode),
	}
	if vocab == catVocab {
		tree, err := m.tax.Tree(ctx, s.ID, catVocab, locale, true)
		if err != nil {
			slog.ErrorContext(ctx, "blog: categories around a category", "doc", doc, "err", err)
			rendercache.NoStore(ctx)
		}
		v.Crumbs = m.crumbsIn(ctx, s, tree, doc, locale, mode)
		v.Categories = m.categoryLinks(ctx, s, tree, locale, mode)
		for _, t := range tree {
			if t.Parent == doc && t.Count > 0 { // Count: live posts of the language on it or below it
				v.Children = append(v.Children, m.categoryLink(ctx, s, t.Term, locale, mode))
			}
		}
	}
	var langs []seo.Alternate
	if n == 1 { // hreflang only between first pages, and only to the languages where the term has posts
		langs = seo.Alternates(m.withPosts(v.Translations, func(l string) bool {
			_, total, err := m.tax.EntriesOf(ctx, s.ID, vocab, doc, l, true, 1, 0)
			return err == nil && total > 0
		}))
	}
	fields := te.Fields
	if len(all) == 0 {
		fields = noindex(fields)
	}
	v.SEO = seo.NewHead(seo.Page{
		Site: s, Locale: locale, Path: pagePath(base, n), Fields: fields, Title: v.Title, Description: v.Description,
		Languages: langs, Media: m.content.MediaOf(ctx, s.ID),
		Setting: func(key string) any { return m.reg.Setting(ctx, s.ID, key) }, Feeds: m.feeds(ctx, s, locale),
		ModuleOn: m.moduleOn(ctx, s.ID),
	})
	m.r.RenderFirst(w, r, http.StatusOK, []string{"page/blog." + kind}, v)
}

// previewTerm is the Preview of the terms of vocab: the draft of term e as its first page, at its public address
// when it has one in e's language (by the site's category address mode), else at its flat one.
func (m *Module) previewTerm(vocab string) func(w http.ResponseWriter, r *http.Request, s site.Site, e content.Entry) {
	return func(w http.ResponseWriter, r *http.Request, s site.Site, e content.Entry) {
		r = r.WithContext(withMemo(r.Context()))
		ctx := r.Context()
		kind, mode := kindTag, taxonomy.Flat
		if vocab == catVocab {
			kind, mode = kindCategory, m.categoryMode(ctx, s.ID)
		}
		base := m.base + "/" + kind
		if p, ok := m.tax.TermPath(ctx, s.ID, vocab, e.DocID, e.Locale, mode); ok && mode == taxonomy.Nested {
			base += p[:strings.LastIndex(p, "/")+1] + e.Slug
		} else {
			base += "/" + e.Slug
		}
		m.renderTerm(w, r, s, e, vocab, base, 1)
	}
}

// termPosts are the cards of the live posts of locale linked to term doc of vocab or to a term below it (the set
// taxonomy.EntriesOf gives, which the sitemap's empty-term rule also counts), in feed order.
func (m *Module) termPosts(ctx context.Context, s site.Site, vocab, doc, locale string) ([]PostCard, error) {
	ids, _, err := m.tax.EntriesOf(ctx, s.ID, vocab, doc, locale, true, 0, 0)
	if err != nil {
		return nil, err
	}
	in := make(map[string]bool, len(ids))
	for _, id := range ids {
		in[id] = true
	}
	var out []PostCard
	for _, c := range m.posts(ctx, s, locale) {
		if in[c.entry.ID] {
			out = append(out, c)
		}
	}
	return out, nil
}

// termTranslations are the languages term te of vocab is live in, at the addresses of its pages there (kind's
// base, the category address mode).
func (m *Module) termTranslations(ctx context.Context, s site.Site, te content.Entry, vocab, kind string, mode taxonomy.PathMode) []Translation {
	ts := m.content.Languages(ctx, s, te, content.Reads{})
	out := ts[:0]
	for _, t := range ts {
		p, ok := m.tax.TermPath(ctx, s.ID, vocab, te.DocID, t.Locale, mode)
		if !ok {
			continue
		}
		path := m.base + "/" + kind + p
		t.URL, t.Permalink = site.PublicURL(s, t.Locale, path, false), site.PublicURL(s, t.Locale, path, true)
		out = append(out, t)
	}
	return out
}

// noindex is entry fields with seo.noindex set: the page of an empty list is not indexed; other fields stay.
// Malformed fields give only that flag.
func noindex(fields json.RawMessage) json.RawMessage {
	var f map[string]any
	if json.Unmarshal(fields, &f) != nil || f == nil {
		f = map[string]any{}
	}
	o, _ := f["seo"].(map[string]any)
	if o == nil {
		o = map[string]any{}
	}
	o["noindex"] = true
	f["seo"] = o
	out, err := json.Marshal(f)
	if err != nil {
		return json.RawMessage(`{"seo":{"noindex":true}}`)
	}
	return out
}
