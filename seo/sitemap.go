package seo

import (
	"cmp"
	"context"
	"encoding/xml"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"openholm.com/core/rendercache"
	"openholm.com/core/site"
	"openholm.com/modules/content"
)

type urlset struct {
	XMLName xml.Name     `xml:"urlset"`
	NS      string       `xml:"xmlns,attr"`
	XHTML   string       `xml:"xmlns:xhtml,attr"`
	URLs    []sitemapURL `xml:"url"`
}

type sitemapURL struct {
	Loc     string      `xml:"loc"`
	LastMod string      `xml:"lastmod,omitempty"`
	Links   []xhtmlLink `xml:"xhtml:link"`
}

type xhtmlLink struct {
	Rel      string `xml:"rel,attr"`
	Hreflang string `xml:"hreflang,attr"`
	Href     string `xml:"href,attr"`
}

// siteOf is the request site when the request is in its default language; else it answers 404 (the
// sitemap and robots.txt have no language copies) and ok is false. On a site with every language prefixed
// these addresses stay unprefixed, so a prefixed request (/en/sitemap.xml) is no such page either.
func (m *Module) siteOf(w http.ResponseWriter, r *http.Request) (site.Site, bool) {
	s, ok := site.FromContext(r.Context())
	if !ok {
		slog.ErrorContext(r.Context(), "seo: no site in request context")
		http.Error(w, "internal error", http.StatusInternalServerError)
		return site.Site{}, false
	}
	if site.LocaleFrom(r.Context()) != s.DefaultLocale || (s.URLMode == site.URLPrefixed && !site.Unprefixed(r.Context())) {
		m.r.Renderer().NotFound(w, r)
		return site.Site{}, false
	}
	return s, true
}

// sitemap answers /sitemap.xml: every live, indexable entry of every type with SEO in a shown language,
// with its last publication and, when the document has another indexable language, the alternates of
// all of them. The site visibility setting does not change it.
func (m *Module) sitemap(w http.ResponseWriter, r *http.Request) {
	s, ok := m.siteOf(w, r)
	if !ok {
		return
	}
	set := urlset{NS: "http://www.sitemaps.org/schemas/sitemap/0.9", XHTML: "http://www.w3.org/1999/xhtml"}
	for _, t := range m.content.SEOTypes() {
		// Tagged with each type it lists, as llms.txt: a SitemapPath hook may tag the render.
		rendercache.Tag(r.Context(), "type:"+t.Name)
		live, err := m.content.Live(r.Context(), s.ID, t.Name)
		if err != nil {
			slog.ErrorContext(r.Context(), "seo: sitemap", "type", t.Name, "err", err)
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		set.URLs = append(set.URLs, typeURLs(r.Context(), m.content, s, t, live)...)
	}
	out, err := xml.MarshalIndent(set, "", "  ")
	if err != nil {
		slog.ErrorContext(r.Context(), "seo: sitemap encode", "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.Write([]byte(xml.Header))
	w.Write(out)
	w.Write([]byte("\n"))
}

// listed is a live entry of a type with SEO at its absolute address, as the sitemap and llms.txt list it.
type listed struct {
	e   content.Entry
	url string
}

// listedEntries are the live entries of type t that the sitemap and llms.txt list: in the site's language order,
// then by address, and the same entries by document. The address is the type's SitemapPath (else its Path).
// Hidden languages, noindex entries (malformed fields included), entries whose canonical URL names another
// address and entries without an address (SitemapPath not ok) are left out.
func listedEntries(ctx context.Context, c *content.Module, s site.Site, t content.TypeDef, live []content.Entry) (order []listed, byDoc map[string][]listed) {
	byDoc = map[string][]listed{}
	for _, l := range s.Locales {
		if l.Hidden {
			continue
		}
		for _, e := range live {
			if e.Locale != l.Code {
				continue
			}
			if noindex, _ := content.NoIndex(e.Fields); noindex {
				continue
			}
			path, ok := c.SitemapPath(ctx, s.ID, t.Name, e)
			if !ok || path == "" {
				continue
			}
			p := listed{e: e, url: site.PublicURL(s, e.Locale, path, true)}
			if canonicalElsewhere(e.Fields, p.url) {
				continue
			}
			byDoc[e.DocID] = append(byDoc[e.DocID], p)
			order = append(order, p)
		}
	}
	return order, byDoc
}

// typeURLs lists the sitemap entries of live entries of type t (listedEntries); alternates end with x-default
// (the default language) when it is among them, as in the head. The alternates carry the same addresses.
func typeURLs(ctx context.Context, c *content.Module, s site.Site, t content.TypeDef, live []content.Entry) []sitemapURL {
	order, byDoc := listedEntries(ctx, c, s, t, live)
	out := make([]sitemapURL, 0, len(order))
	for _, p := range order {
		u := sitemapURL{Loc: p.url}
		if p.e.LastPublishedAt != nil {
			u.LastMod = p.e.LastPublishedAt.UTC().Format(time.RFC3339)
		}
		if langs := byDoc[p.e.DocID]; len(langs) > 1 {
			var xDefault string
			for _, l := range langs {
				u.Links = append(u.Links, xhtmlLink{Rel: "alternate", Hreflang: l.e.Locale, Href: l.url})
				if l.e.Locale == s.DefaultLocale {
					xDefault = l.url
				}
			}
			if xDefault != "" {
				u.Links = append(u.Links, xhtmlLink{Rel: "alternate", Hreflang: "x-default", Href: xDefault})
			}
		}
		out = append(out, u)
	}
	return out
}

// robots answers /robots.txt by the site visibility setting: visible lets every crawler in and names
// the sitemap; hidden disallows everything.
func (m *Module) robots(w http.ResponseWriter, r *http.Request) {
	s, ok := m.siteOf(w, r)
	if !ok {
		return
	}
	var b strings.Builder
	b.WriteString("User-agent: *\n")
	if visible, _ := m.r.Setting(r.Context(), s.ID, "seo.visible").(bool); visible {
		// The sitemap is not a page: its address has no language prefix, whatever the URL mode.
		b.WriteString("Allow: /\nSitemap: " + site.Origin(cmp.Or(s.PrimaryHost, s.Host), "") + "/sitemap.xml\n")
	} else {
		b.WriteString("Disallow: /\n")
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Write([]byte(b.String()))
}
