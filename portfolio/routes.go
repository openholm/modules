package portfolio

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

// The pages entry heading the listing: its blocks, title and seo fields.
const (
	pagesType   = "pages.page"
	listingSlug = "projects"
)

// requestSite is the site of r; without one it answers 500 and ok is false.
func requestSite(w http.ResponseWriter, r *http.Request) (s site.Site, ok bool) {
	if s, ok = site.FromContext(r.Context()); !ok {
		slog.ErrorContext(r.Context(), "portfolio: no site in request context")
		http.Error(w, "internal error", http.StatusInternalServerError)
	}
	return s, ok
}

// requestLocale is the language of the request, the site's default one when it carries none.
func requestLocale(r *http.Request, s site.Site) string {
	return cmp.Or(site.LocaleFrom(r.Context()), s.DefaultLocale)
}

// serveListing renders /projects: the live projects of the request language in listing order, headed by the pages
// entry "projects" of that language when it is live.
func (m *Module) serveListing(w http.ResponseWriter, r *http.Request) {
	s, ok := requestSite(w, r)
	if !ok {
		return
	}
	r = r.WithContext(content.WithURLMemo(r.Context()))
	ctx := r.Context()
	locale := requestLocale(r, s)
	// Any publish of a project changes the list.
	rendercache.Tag(ctx, "type:"+typeName)
	page, err := m.published(ctx, s.ID, pagesType, locale, listingSlug)
	var head *content.Entry
	switch {
	case err == nil:
		rendercache.Tag(ctx, "doc:"+page.DocID)
		head = &page
	case errors.Is(err, content.ErrNotFound):
		rendercache.Tag(ctx, "type:"+pagesType) // a "projects" page published later heads the listing
	default:
		slog.ErrorContext(ctx, "portfolio: load the projects page", "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	m.renderListing(w, r, s, locale, head)
}

// serveCase renders the case page of the live project with the request's slug; a former slug of a live project
// answers 301 to its address.
func (m *Module) serveCase(w http.ResponseWriter, r *http.Request) {
	slug := chi.URLParam(r, "slug")
	if !content.ValidSlug(slug) { // reject before any database query
		m.r.NotFound(w, r)
		return
	}
	s, ok := requestSite(w, r)
	if !ok {
		return
	}
	r = r.WithContext(content.WithURLMemo(r.Context()))
	ctx := r.Context()
	locale := requestLocale(r, s)
	e, err := m.published(ctx, s.ID, typeName, locale, slug)
	if errors.Is(err, content.ErrNotFound) {
		if target, ok := m.redirect(ctx, s.ID, typeName, locale, slug); ok {
			content.RedirectTo(w, r, site.PublicURL(s, locale, projectPath(target), false))
			return
		}
		m.r.NotFound(w, r)
		return
	}
	if err != nil {
		slog.ErrorContext(ctx, "portfolio: load project", "slug", slug, "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	// The case shows its document and, as its next project, any other: a publish of any project drops it.
	rendercache.Tag(ctx, "doc:"+e.DocID, "type:"+typeName)
	m.renderCase(w, r, s, e, false)
}

// shortURL is the portfolio fallback: /<slug>, where slug is a live project in the request language and no page
// answered, redirects 301 to the project's case page.
func (m *Module) shortURL(w http.ResponseWriter, r *http.Request) bool {
	slug, ok := content.FallbackSlug(r) // nested paths and bad slugs are rejected before any database query
	if !ok {
		return false
	}
	s, ok := site.FromContext(r.Context())
	if !ok {
		return false
	}
	locale := requestLocale(r, s)
	e, err := m.published(r.Context(), s.ID, typeName, locale, slug)
	if err != nil {
		if !errors.Is(err, content.ErrNotFound) {
			slog.ErrorContext(r.Context(), "portfolio: short address", "slug", slug, "err", err)
			rendercache.NoStore(r.Context()) // the 404 that follows must not be kept: the address may be a project's
		}
		return false
	}
	content.RedirectTo(w, r, site.PublicURL(s, locale, projectPath(e.Slug), false))
	return true
}
