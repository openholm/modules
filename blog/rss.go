package blog

import (
	"bytes"
	"cmp"
	"encoding/xml"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"openholm.com/core/site"
)

// rssItems is the number of the newest posts an RSS feed holds.
const rssItems = 20

// RSS 2.0, with the Atom self link and Dublin Core's creator for the author's name (RSS's own author element
// wants an e-mail address).
type rssDoc struct {
	XMLName xml.Name   `xml:"rss"`
	Version string     `xml:"version,attr"`
	Atom    string     `xml:"xmlns:atom,attr"`
	DC      string     `xml:"xmlns:dc,attr"`
	Channel rssChannel `xml:"channel"`
}

type rssChannel struct {
	Title       string    `xml:"title"`
	Link        string    `xml:"link"`
	Description string    `xml:"description"`
	Language    string    `xml:"language"`
	Self        rssLink   `xml:"atom:link"`
	Items       []rssItem `xml:"item"`
}

type rssLink struct {
	Href string `xml:"href,attr"`
	Rel  string `xml:"rel,attr"`
	Type string `xml:"type,attr"`
}

type rssItem struct {
	Title       string        `xml:"title"`
	Link        string        `xml:"link"`
	GUID        rssGUID       `xml:"guid"`
	PubDate     string        `xml:"pubDate,omitempty"`
	Creator     string        `xml:"dc:creator,omitempty"`
	Category    string        `xml:"category,omitempty"`
	Description string        `xml:"description,omitempty"`
	Enclosure   *rssEnclosure `xml:"enclosure"`
}

type rssGUID struct {
	Value     string `xml:",chardata"`
	Permalink bool   `xml:"isPermaLink,attr"`
}

type rssEnclosure struct {
	URL    string `xml:"url,attr"`
	Type   string `xml:"type,attr"`
	Length int    `xml:"length,attr"` // unknown: 0, as RSS 2.0 allows
}

// serveRSS answers <base>/rss.xml: the newest posts of the request language as RSS 2.0, with absolute addresses on
// the site's primary host. Cached like a page; any publish of a post drops it.
func (m *Module) serveRSS(w http.ResponseWriter, r *http.Request) {
	s, ok := requestSite(w, r)
	if !ok {
		return
	}
	r = r.WithContext(withMemo(r.Context()))
	ctx := r.Context()
	locale := requestLocale(r, s)
	all := m.posts(ctx, s, locale)
	if len(all) > rssItems {
		all = all[:rssItems]
	}
	title := m.feedTitle(ctx, s)
	doc := rssDoc{
		Version: "2.0", Atom: "http://www.w3.org/2005/Atom", DC: "http://purl.org/dc/elements/1.1/",
		Channel: rssChannel{
			Title: title, Link: site.PublicURL(s, locale, m.base, true), Description: cmp.Or(m.tagline(r, s, locale), title),
			Language: locale,
			Self:     rssLink{Href: site.PublicURL(s, locale, m.base+"/rss.xml", true), Rel: "self", Type: "application/rss+xml"},
		},
	}
	origin := site.Origin(cmp.Or(s.PrimaryHost, s.Host), "")
	media := m.content.MediaOf(ctx, s.ID)
	mode := m.categoryMode(ctx, s.ID)
	authors := map[string]string{} // author document -> name
	for _, c := range all {
		f := decodeFields(c.entry.Fields)
		link := origin + c.URL
		it := rssItem{Title: c.Title, Link: link, GUID: rssGUID{Value: link, Permalink: true}, Description: c.Summary}
		if !c.Date.IsZero() {
			it.PubDate = c.Date.UTC().Format(time.RFC1123Z)
		}
		if ad := f.str("author"); ad != "" {
			name, seen := authors[ad]
			if !seen {
				if a := m.authorCard(ctx, s, locale, ad); a != nil {
					name = a.Name
				}
				authors[ad] = name
			}
			it.Creator = name
		}
		if cat := m.category(ctx, s, c.entry, mode); cat != nil {
			it.Category = cat.Title
		}
		if v := f["cover"]; v != nil {
			if ref := media(v); ref.Picture() && ref.URL != "" {
				u := ref.URL
				if !strings.HasPrefix(u, "https://") && !strings.HasPrefix(u, "http://") {
					u = origin + u
				}
				it.Enclosure = &rssEnclosure{URL: u, Type: ref.MIME}
			}
		}
		doc.Channel.Items = append(doc.Channel.Items, it)
	}
	var buf bytes.Buffer
	buf.WriteString(xml.Header)
	enc := xml.NewEncoder(&buf)
	enc.Indent("", "  ")
	if err := enc.Encode(doc); err != nil {
		slog.ErrorContext(ctx, "blog: encode RSS", "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/rss+xml; charset=utf-8")
	_, _ = w.Write(buf.Bytes())
}

// tagline is the site's tagline in locale, else in the default language; "" when it has none.
func (m *Module) tagline(r *http.Request, s site.Site, locale string) string {
	for _, code := range []string{locale, s.DefaultLocale} {
		if t, _ := m.reg.Setting(r.Context(), s.ID, "general.tagline."+code).(string); strings.TrimSpace(t) != "" {
			return strings.TrimSpace(t)
		}
	}
	return ""
}
