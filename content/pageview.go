package content

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"openholm.com/core/module"
	"openholm.com/core/rendercache"
	"openholm.com/core/site"
	"openholm.com/modules/blocks"
)

// The helpers below build the public pages of content types with an address (Path): the pages module's pages and
// the portfolio's projects read and render their entries through them alike.

// ValidSlug reports whether s is a content slug ("about", "my-trip"); check it before any database query.
func ValidSlug(s string) bool { return slugRe.MatchString(s) }

// FallbackSlug is the slug a fallback (Registrar.Fallback) looks up for r: the single path segment of a GET or HEAD
// of "/<slug>" (the language prefix already stripped); ok is false for anything else, nested paths included.
func FallbackSlug(r *http.Request) (slug string, ok bool) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return "", false
	}
	slug = strings.TrimPrefix(r.URL.Path, "/")
	return slug, ValidSlug(slug)
}

// RedirectTo answers 301 to target, keeping the request's query string.
func RedirectTo(w http.ResponseWriter, r *http.Request, target string) {
	if r.URL.RawQuery != "" {
		target += "?" + r.URL.RawQuery
	}
	http.Redirect(w, r, target, http.StatusMovedPermanently)
}

// Reads are the content reads a page is built with. A nil one is the module's own (URLOf, Translations, Listed); a
// module may hand its own replacements (its tests make them fail).
type Reads struct {
	URLOf  func(ctx context.Context, siteID int64, typ, doc, locale string) (string, bool)
	Live   func(ctx context.Context, siteID int64, typ, doc string) ([]Entry, error)
	Listed func(ctx context.Context, siteID int64, typ, locale string, limit int) ([]Entry, error)
}

// or fills the nil reads of rd with the module's own.
func (rd Reads) or(m *Module) Reads {
	if rd.URLOf == nil {
		rd.URLOf = m.URLOf
	}
	if rd.Live == nil {
		rd.Live = m.Translations
	}
	if rd.Listed == nil {
		rd.Listed = m.Listed
	}
	return rd
}

// MediaOf resolves media values for the request in ctx on site siteID (module.MediaLookup.Resolve): the page is
// tagged with each file. Before Register it resolves none.
func (m *Module) MediaOf(ctx context.Context, siteID int64) module.MediaResolver {
	return func(v any) *module.MediaRef {
		if m.media == nil {
			return nil
		}
		return m.media.Resolve(ctx, siteID, v)
	}
}

// Hosts lists the hosts of site s; the host of the request alone when the list cannot be read (the page is then not
// cached).
func (m *Module) Hosts(ctx context.Context, s site.Site) []string {
	if m.sites != nil {
		hs, err := m.sites.Hosts(ctx, s.ID)
		if err == nil {
			return hs
		}
		slog.WarnContext(ctx, "content: list site hosts", "site", s.ID, "err", err)
		rendercache.NoStore(ctx)
	}
	return []string{s.Host}
}

// ViewOptions are the options the blocks of page e on site s are built with (blocks.Module.Views): its hosts, links
// to documents resolved in its language (a target not live there links to its default-language page), media
// resolved for the request, listings filled (List), global blocks read through SetGlobals' source, the request's
// context, theme and site.
func (m *Module) ViewOptions(ctx context.Context, s site.Site, e Entry, preview bool, rd Reads) blocks.ViewOptions {
	rd = rd.or(m)
	resolve := func(ref blocks.DocRef) (string, bool) {
		if href, ok := rd.URLOf(ctx, s.ID, ref.Type, ref.Doc, e.Locale); ok || e.Locale == s.DefaultLocale {
			return href, ok
		}
		return rd.URLOf(ctx, s.ID, ref.Type, ref.Doc, s.DefaultLocale)
	}
	o := blocks.ViewOptions{Hosts: m.Hosts(ctx, s), Preview: preview, Resolve: resolve, Locale: e.Locale,
		Media: m.MediaOf(ctx, s.ID), List: m.List(ctx, s, e, rd), ListPage: m.ListPage(ctx, s, e, rd),
		Ctx: ctx, Theme: s.Theme, SiteID: s.ID}
	m.mu.RLock()
	globals := m.globals
	m.mu.RUnlock()
	if globals != nil {
		o.Global = func(doc string) []blocks.Block { return globals(ctx, s, e.Locale, doc) }
	}
	return o
}

// List gives the listing blocks of page e (ViewOptions.List) the live entries of a type with an address (in the type's
// order, newest first unless it sorts), in the page's language, the page itself and the home page (address "/") left
// out. The page is tagged "type:<type>" (a publish of that type drops it) and "doc:<id>" per card. A read error gives
// none; the page is then not cached.
func (m *Module) List(ctx context.Context, s site.Site, e Entry, rd Reads) func(typ string, limit int) []blocks.ListItem {
	listed := rd.or(m).Listed
	return func(typ string, limit int) []blocks.ListItem {
		if !m.HasPath(typ) {
			return nil
		}
		rendercache.Tag(ctx, "type:"+typ)
		live, err := listed(ctx, s.ID, typ, e.Locale, limit+2) // the page and the home page may be skipped
		if err != nil {
			slog.ErrorContext(ctx, "content: listing", "type", typ, "err", err)
			rendercache.NoStore(ctx) // a page without its listing must not be kept
			return nil
		}
		var out []blocks.ListItem
		for _, l := range live {
			path := m.Path(typ, l.Slug)
			if l.DocID == e.DocID || path == "/" || len(out) == limit {
				continue
			}
			rendercache.Tag(ctx, "doc:"+l.DocID)
			title, desc := m.Describe(l)
			var fields map[string]any
			_ = json.Unmarshal(l.Fields, &fields) // malformed fields: no cover, no fields
			cover, _ := fields["cover"].(map[string]any)
			out = append(out, blocks.ListItem{Title: title, Description: desc, Cover: cover, Fields: fields,
				URL: site.PublicURL(s, e.Locale, path, false)})
		}
		return out
	}
}

// View is an entry as a page shows it: its title and description by the fields its type names, its cover and its
// blocks.
type View struct {
	Entry       Entry
	Title       string
	Description string
	// Cover is the "cover" field resolved for img, the page's main image (LCP); nil when there is none (or its file
	// is gone, or it is no picture).
	Cover  *module.MediaRef
	Blocks []blocks.View
	// Fields are the entry's decoded fields; a value of the wrong type (possible in a draft) is the template's to
	// skip.
	Fields map[string]any
}

// NewView builds the view of e with the blocks' options o (o.Media resolves the cover too). The cover is the page's
// main image; without one the first picture of the blocks is. Malformed fields fail; a title or description of the
// wrong type reads as empty.
func (m *Module) NewView(e Entry, o blocks.ViewOptions) (View, error) {
	var f map[string]any
	if err := json.Unmarshal(e.Fields, &f); err != nil {
		return View{}, err
	}
	m.mu.RLock()
	tf, df := m.titles[e.Type], m.descs[e.Type]
	m.mu.RUnlock()
	title, _ := f[tf].(string)
	var description string
	if df != "" {
		description, _ = f[df].(string)
	}
	var cover *module.MediaRef
	if o.Media != nil && f["cover"] != nil {
		if cover = o.Media(f["cover"]); cover.Picture() {
			cover.LCP = true
			cover.Page.MarkLCP()
		} else {
			cover = nil
		}
	}
	o.LCP = cover == nil
	bs, err := m.blocks.Views(e.Blocks, o)
	if err != nil {
		return View{}, err
	}
	return View{Entry: e, Title: title, Description: description, Cover: cover, Blocks: bs, Fields: f}, nil
}

// Translation is one published language of a page's document.
type Translation struct {
	Locale string
	URL    string // public path with the language prefix ("/about", "/uk/pro-mene")
	// Permalink is URL on the site's primary host ("https://site.test/uk/pro-mene").
	Permalink string
	Title     string
	Current   bool // the language of the page shown
	// Fields are its live fields, for seo (a canonical URL naming another address leaves it out of hreflang).
	Fields json.RawMessage
}

// Languages lists the languages page e's document is live in, in the site's language order, for the language
// switcher and hreflang: hidden languages and copies hidden from search engines (seo.noindex) are left out;
// addresses by e's type's Path. A read error is logged and gives none; the page is then not cached.
func (m *Module) Languages(ctx context.Context, s site.Site, e Entry, rd Reads) []Translation {
	rd = rd.or(m)
	live, err := rd.Live(ctx, s.ID, e.Type, e.DocID)
	if err != nil {
		slog.ErrorContext(ctx, "content: translations", "doc", e.DocID, "err", err)
		rendercache.NoStore(ctx)
		return nil
	}
	var out []Translation
	for _, l := range s.Locales {
		if l.Hidden {
			continue
		}
		for _, t := range live {
			if t.Locale != l.Code || m.HiddenFromSearch(ctx, t) {
				continue
			}
			path := m.Path(e.Type, t.Slug)
			title, _ := m.Describe(t)
			out = append(out, Translation{
				Locale: l.Code, URL: site.PublicURL(s, l.Code, path, false), Permalink: site.PublicURL(s, l.Code, path, true),
				Title: title, Current: l.Code == e.Locale, Fields: t.Fields,
			})
		}
	}
	return out
}

// HiddenFromSearch reports whether live entry t is hidden from search engines (NoIndex); malformed fields are, and
// are logged once per entry and publication.
func (m *Module) HiddenFromSearch(ctx context.Context, t Entry) bool {
	noindex, err := NoIndex(t.Fields)
	if err != nil {
		if _, seen := m.warned.LoadOrStore(fmt.Sprintf("%s/%d", t.ID, t.PublishedVersion), true); !seen {
			slog.WarnContext(ctx, "content: language left out: malformed live fields", "entry", t.ID, "err", err)
		}
	}
	return noindex
}

// Draft is the draft of e, an entry of type typ as the admin hands it to a preview, as an Entry. The admin hands
// the collection's Get, so shared fields are already the default language's draft ones.
func Draft(typ string, e module.Entry) (Entry, error) {
	var bs []blocks.Block
	if len(e.Blocks) > 0 {
		if err := json.Unmarshal(e.Blocks, &bs); err != nil {
			return Entry{}, err
		}
	}
	return Entry{
		ID: e.ID, SiteID: e.SiteID, Type: typ, Locale: e.Locale, Slug: e.Slug, Status: e.Status,
		Fields: e.Fields, Blocks: bs, CreatedAt: e.CreatedAt, UpdatedAt: e.UpdatedAt, PublishedAt: e.PublishedAt,
		DocID: e.DocID, PublishedVersion: e.PublishedVersion, LastPublishedAt: e.LastPublishedAt,
	}, nil
}

// Preview is a CollectionDef.Preview of type typ: it renders the draft with render, like the public page, in the
// request's site with one address lookup per linked page.
func Preview(typ string, render func(w http.ResponseWriter, r *http.Request, s site.Site, e Entry)) func(http.ResponseWriter, *http.Request, module.Entry) {
	return func(w http.ResponseWriter, r *http.Request, e module.Entry) {
		s, ok := site.FromContext(r.Context())
		if !ok {
			slog.ErrorContext(r.Context(), "content: preview: no site in request context", "type", typ)
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		r = r.WithContext(WithURLMemo(r.Context()))
		draft, err := Draft(typ, e)
		if err != nil {
			slog.ErrorContext(r.Context(), "content: preview blocks", "entry", e.ID, "err", err)
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		render(w, r, s, draft)
	}
}
