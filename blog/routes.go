package blog

import (
	"cmp"
	"errors"
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"

	"openholm.com/core/rendercache"
	"openholm.com/core/site"
	"openholm.com/modules/content"
)

// requestSite is the site of r; without one it answers 500 and ok is false.
func requestSite(w http.ResponseWriter, r *http.Request) (s site.Site, ok bool) {
	if s, ok = site.FromContext(r.Context()); !ok {
		slog.ErrorContext(r.Context(), "blog: no site in request context")
		http.Error(w, "internal error", http.StatusInternalServerError)
	}
	return s, ok
}

// requestLocale is the language of the request, the site's default one when it carries none.
func requestLocale(r *http.Request, s site.Site) string {
	return cmp.Or(site.LocaleFrom(r.Context()), s.DefaultLocale)
}

// serveFeed renders <base>: the first page of the feed.
func (m *Module) serveFeed(w http.ResponseWriter, r *http.Request) {
	m.serveFeedAt(w, r, 1)
}

// serveFeedPage renders <base>/page/{n}, n ≥ 2 written plainly; /page/1 answers 301 to <base>, anything else (0, a
// leading zero, not a number, past the last page) 404.
func (m *Module) serveFeedPage(w http.ResponseWriter, r *http.Request) {
	n, ok := pageNumber(chi.URLParam(r, "n"))
	if !ok {
		m.r.NotFound(w, r)
		return
	}
	if n == 1 {
		s, ok := requestSite(w, r)
		if !ok {
			return
		}
		content.RedirectTo(w, r, site.PublicURL(s, requestLocale(r, s), m.base, false))
		return
	}
	m.serveFeedAt(w, r, n)
}

// serveFeedAt renders page n of the feed of the request language, headed by its pages entry "blog" when it is live.
func (m *Module) serveFeedAt(w http.ResponseWriter, r *http.Request, n int) {
	s, ok := requestSite(w, r)
	if !ok {
		return
	}
	r = r.WithContext(withMemo(r.Context()))
	ctx := r.Context()
	locale := requestLocale(r, s)
	all := m.posts(ctx, s, locale) // tags the page with the posts' type: any publish changes the feed
	head, err := m.blogPage(ctx, s, locale)
	if err != nil {
		slog.ErrorContext(ctx, "blog: load the blog page", "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	m.renderFeed(w, r, s, locale, n, head, all)
}

// servePost renders the page of the live post with the request's slug; a former slug of a live post answers 301 to
// its address.
func (m *Module) servePost(w http.ResponseWriter, r *http.Request) {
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
	e, err := m.content.Published(ctx, s.ID, postType, locale, slug)
	if errors.Is(err, content.ErrNotFound) {
		if target, ok := m.content.Redirect(ctx, s.ID, postType, locale, slug); ok {
			content.RedirectTo(w, r, site.PublicURL(s, locale, m.postPath(target), false))
			return
		}
		m.r.NotFound(w, r)
		return
	}
	if err != nil {
		slog.ErrorContext(ctx, "blog: load post", "slug", slug, "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	// The page shows its document and other posts (related ones): a publish of any post drops it.
	rendercache.Tag(ctx, "doc:"+e.DocID, "type:"+postType)
	m.renderPost(w, r, s, e, false)
}
