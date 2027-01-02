package content

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"

	"openholm.com/core/rendercache"
	"openholm.com/core/site"
)

// urlMemoKey is the context key of a request's URLMemo.
type urlMemoKey struct{}

// urlMemo remembers the answers of PageLink and listing loads for the life of one request.
type urlMemo struct {
	mu      sync.Mutex
	m       map[linkKey]linkAnswer
	listed  map[listCacheKey][]Entry
	filters map[listCacheKey][]ListingFilterGroup
}

func (u *urlMemo) getListed(k listCacheKey) ([]Entry, bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	v, ok := u.listed[k]
	return v, ok
}

func (u *urlMemo) putListed(k listCacheKey, v []Entry) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.listed == nil {
		u.listed = map[listCacheKey][]Entry{}
	}
	u.listed[k] = v
}

func (u *urlMemo) getFilters(k listCacheKey) ([]ListingFilterGroup, bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	v, ok := u.filters[k]
	return v, ok
}

func (u *urlMemo) putFilters(k listCacheKey, v []ListingFilterGroup) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.filters == nil {
		u.filters = map[listCacheKey][]ListingFilterGroup{}
	}
	u.filters[k] = v
}

type linkKey struct {
	siteID           int64
	typ, doc, locale string
}

type linkAnswer struct {
	href, title string
	ok          bool
}

// WithURLMemo returns ctx with a memo of document addresses: within it, URLOf and PageLink ask the
// database once per (site, type, document, language), a miss included, so a page with many links to one
// document costs one query. Call it once per request; without it they behave as before and each call
// reads. A memo is never shared between requests, so it cannot outlive a rename.
func WithURLMemo(ctx context.Context) context.Context {
	if _, ok := ctx.Value(urlMemoKey{}).(*urlMemo); ok {
		return ctx
	}
	return context.WithValue(ctx, urlMemoKey{}, &urlMemo{m: map[linkKey]linkAnswer{}})
}

// URLOf returns the public path of the live copy of a document in one locale, so a stored
// document link follows renames: the type's path rule, prefixed for a language other than the
// default by site.PublicURL ("/about", "/uk/", "/uk/pro-mene"). A document with no live entry
// in that site, type and locale (never published, unpublished, or missing), a type without a
// path rule, and any read error (logged), is ok == false.
func (m *Module) URLOf(ctx context.Context, siteID int64, typ, doc, locale string) (href string, ok bool) {
	href, _, ok = m.PageLink(ctx, siteID, typ, doc, locale)
	return href, ok
}

// PageLink is URLOf with the title of the live copy; it is the core's module.PageResolver, so
// the page items of the site menus follow renames and languages. It tags the render with the document,
// a miss and a memo hit too, so a rename, a publish or an unpublish of it drops the linking page.
func (m *Module) PageLink(ctx context.Context, siteID int64, typ, doc, locale string) (href, title string, ok bool) {
	rendercache.Tag(ctx, "doc:"+doc)
	memo, _ := ctx.Value(urlMemoKey{}).(*urlMemo)
	if memo == nil {
		return m.pageLink(ctx, siteID, typ, doc, locale)
	}
	key := linkKey{siteID, typ, doc, locale}
	memo.mu.Lock()
	a, seen := memo.m[key]
	memo.mu.Unlock()
	if seen {
		return a.href, a.title, a.ok
	}
	href, title, ok = m.pageLink(ctx, siteID, typ, doc, locale)
	memo.mu.Lock()
	memo.m[key] = linkAnswer{href, title, ok}
	memo.mu.Unlock()
	return href, title, ok
}

func (m *Module) pageLink(ctx context.Context, siteID int64, typ, doc, locale string) (href, title string, ok bool) {
	if m.db == nil {
		return "", "", false
	}
	var slug string
	var fields []byte
	err := m.db.QueryRowContext(ctx,
		`SELECT published_slug, COALESCE(published_fields, '{}') FROM content_entries
		 WHERE site_id = ? AND type = ? AND locale = ? AND doc_id = ?
		   AND status = 'published' AND published_slug IS NOT NULL AND trashed_at IS NULL`,
		siteID, typ, locale, doc).Scan(&slug, &fields)
	switch {
	case err == nil:
	case errors.Is(err, sql.ErrNoRows):
		return "", "", false
	default:
		slog.ErrorContext(ctx, "content: document address lookup", "doc", doc, "err", err)
		rendercache.NoStore(ctx) // a page with the link left out must not be kept
		return "", "", false
	}
	path := m.Path(typ, slug)
	if path == "" {
		return "", "", false
	}
	s, err := m.site(ctx, siteID)
	if err != nil {
		slog.ErrorContext(ctx, "content: document address site", "site", siteID, "err", err)
		rendercache.NoStore(ctx)
		return "", "", false
	}
	return site.PublicURL(s, locale, path, false), titleOf(fields, m.titleField(typ)), true
}

// site returns the request's site when it is siteID, else reads it.
func (m *Module) site(ctx context.Context, siteID int64) (site.Site, error) {
	if s, ok := site.FromContext(ctx); ok && s.ID == siteID {
		return s, nil
	}
	if m.sites == nil {
		return site.Site{}, errors.New("content: not registered")
	}
	return m.sites.ByID(ctx, siteID)
}

// localeGuard refuses (site.Refused) a new language whose code is the address of a default-language
// entry, live or in a draft, or a former address of one (slug history, it redirects): "/<code>" would
// open the language instead (M4b Review Focus 5). A read failure is returned as is.
func (m *Module) localeGuard(ctx context.Context, siteID int64, code string) error {
	s, err := m.site(ctx, siteID)
	if err != nil {
		return err
	}
	typ, fields, ok, err := m.entryAt(ctx, code,
		`SELECT type, fields FROM content_entries
		 WHERE site_id = ? AND locale = ? AND (slug = ? OR published_slug = ?) AND trashed_at IS NULL
		 ORDER BY type, created_at`, siteID, s.DefaultLocale, code, code)
	if err != nil {
		return err
	}
	if ok {
		return site.Refused(fmt.Errorf("the page %q is at /%s: change its address before adding the language %q",
			titleOf(fields, m.titleField(typ)), code, code))
	}
	typ, fields, ok, err = m.entryAt(ctx, code,
		`SELECT e.type, e.fields FROM content_slugs s JOIN content_entries e ON e.id = s.entry_id
		 WHERE s.site_id = ? AND s.locale = ? AND s.slug = ? AND e.trashed_at IS NULL
		 ORDER BY e.type, e.created_at`, siteID, s.DefaultLocale, code)
	if err != nil || !ok {
		return err
	}
	return site.Refused(fmt.Errorf("/%s is a former address of the page %q and redirects to it: the language %q would take it over",
		code, titleOf(fields, m.titleField(typ)), code))
}

// entryAt runs query (rows of type, fields) and returns the first row whose type puts slug code at
// "/<code>" (a type under its own path, "/projects/<slug>", does not clash).
func (m *Module) entryAt(ctx context.Context, code, query string, args ...any) (typ string, fields []byte, ok bool, err error) {
	rows, err := m.db.QueryContext(ctx, query, args...)
	if err != nil {
		return "", nil, false, fmt.Errorf("content: check language %q: %w", code, err)
	}
	defer rows.Close()
	for rows.Next() {
		if err := rows.Scan(&typ, &fields); err != nil {
			return "", nil, false, fmt.Errorf("content: check language %q: %w", code, err)
		}
		if m.Path(typ, code) == "/"+code {
			return typ, fields, true, nil
		}
	}
	return "", nil, false, rows.Err()
}

// LiveAt finds the live entry served at addr, a public path with its language prefix ("/about",
// "/uk/", "/uk/pro-mene"; a trailing slash does not matter), among the types with an address rule.
// ok is false when no live entry is there; title is the entry's title.
func (m *Module) LiveAt(ctx context.Context, s site.Site, addr string) (title string, ok bool, err error) {
	m.mu.RLock()
	types := slices.Sorted(maps.Keys(m.paths))
	m.mu.RUnlock()
	addr = trimSlash(addr)
	for _, typ := range types {
		live, err := m.Live(ctx, s.ID, typ)
		if err != nil {
			return "", false, err
		}
		for _, e := range live {
			if trimSlash(site.PublicURL(s, e.Locale, m.Path(typ, e.Slug), false)) == addr {
				return titleOf(e.Fields, m.titleField(typ)), true, nil
			}
		}
	}
	return "", false, nil
}

// trimSlash drops trailing slashes; the root stays "/".
func trimSlash(p string) string {
	if p = strings.TrimRight(p, "/"); p == "" {
		return "/"
	}
	return p
}
