package seo

import (
	"cmp"
	"encoding/json"
	"fmt"
	"html/template"
	"strings"

	"openholm.com/core/media"
	"openholm.com/core/module"
	"openholm.com/core/site"
	"openholm.com/modules/content"
)

// SummaryLength is the length of the description generated from content.
const SummaryLength = 160

// Page describes one page of a type with SEO for NewHead.
type Page struct {
	Site   site.Site
	Locale string
	Path   string          // the page's address within its language, by its type's rule ("/", "/about")
	Fields json.RawMessage // the entry fields, the seo object included
	Title  string          // the entry title
	// Description is the type's description field; when empty, Summary (generated from the content,
	// blocks.Module.Summary … SummaryLength) is used.
	Description, Summary string
	// Languages are the published, indexable languages of the page's document in the site's order,
	// this one included when it is indexable (pages' Translations).
	Languages []Alternate
	// Media resolves media values for the request (module.MediaLookup.Resolve bound to its ctx and site); nil:
	// the head has no images.
	Media module.MediaResolver
	// Cover is the page's cover (a media value, or what Media resolved of it); nil for none.
	Cover any
	// Setting reads a setting of the request site ("seo.defaultImage", "general.logo"); nil reads none.
	Setting func(key string) any
	// Feeds are the RSS feeds the page links in its head (seo/meta); a feed without an URL is left out.
	Feeds []Feed
	// OGType is the Open Graph type ("article" for a post); empty: "website".
	OGType string
	// ModuleOn reports whether a module is on for the request site; the publisher contributors of a module that is
	// off add nothing. Nil: every contributor runs.
	ModuleOn func(name string) bool
	// NoIndex forces <meta name="robots" content="noindex"> (and leaves the page out of hreflang) in addition to the
	// entry's seo.noindex field, for dynamic query states such as a filtered or paged listing block.
	NoIndex bool
}

// Feed is an RSS feed linked from the head: <link rel="alternate" type="application/rss+xml">.
type Feed struct {
	Title string
	// URL is the feed's address: absolute, or a path from the root that NewHead puts on the site's primary host
	// as it is (the caller adds the language prefix, e.g. with site.PublicURL).
	URL string
}

// HeadImage is an image of the head, on the site's primary host or the public media host.
type HeadImage struct {
	URL           string // absolute
	Width, Height int
	Alt           string
}

// Presets of the head's images: the core's social preset (1200×630 fill) and its 512 px icon for the logo.
const (
	socialPreset = "social"
	logoPreset   = "icon-512"
)

// Alternate is one language of a page.
type Alternate struct {
	Locale   string
	OGLocale string // the Open Graph form ("uk_UA"); empty for a language without one
	URL      string // absolute
	Current  bool   // the language of the page shown
	// Fields are that language's entry fields (input to NewHead): a canonical URL naming another
	// address leaves the language out.
	Fields json.RawMessage
}

// ogLocales maps a site language to its Open Graph locale (language_TERRITORY); Open Graph readers
// ignore other forms, so a language missing here gets no og:locale tag.
var ogLocales = map[string]string{"en": "en_US", "uk": "uk_UA"}

// OGLocale is the Open Graph locale of a site language, "" when there is none.
func OGLocale(code string) string { return ogLocales[code] }

// Provider is page data that carries head data; the seo/head templates read it through seoHead, so data
// without it renders no page-specific tags.
type Provider interface{ SEOHead() *Head }

// seoHead is the head data of a page's .Data, nil when it carries none.
func seoHead(data any) *Head {
	if p, ok := data.(Provider); ok {
		return p.SEOHead()
	}
	return nil
}

// canonicalElsewhere reports whether fields set a canonical URL other than url: such a page sends no
// signal of its own (sitemap, hreflang).
func canonicalElsewhere(fields json.RawMessage, url string) bool {
	c := fieldsOf(fields, false).Canonical
	return strings.HasPrefix(c, "https://") && c != url
}

// Head is what the seo/head templates read (.Data.SEO).
type Head struct {
	// Title is seo.title, else the entry title; the templates apply the title pattern. On the home page it
	// is seo.title, else the site name, and <title> shows it without the pattern.
	Title             string
	Description       string // the description field, else generated from the content
	SocialTitle       string // seo.socialTitle, else Title
	SocialDescription string // seo.socialDescription, else Description
	URL               string // the page's absolute address
	Canonical         string // seo.canonical, else URL
	NoIndex           bool   // the page's own seo.noindex; the site visibility is applied by the templates
	Home              bool   // the site's home page
	Locale            string
	DefaultLocale     string // the site's default language, the fallback of the publisher name
	OGLocale          string // the Open Graph form of Locale; empty for a language without one
	// Alternates are the hreflang languages, this one included: empty unless the page is indexable and
	// at least one other language is. A language whose canonical URL names another address is left out,
	// this one included.
	Alternates []Alternate
	XDefault   string // the default language's address when it is among Alternates
	// Image is the social image (og:image, twitter:image, JSON-LD): the page's seo.image, else its cover, else the
	// site's default social image (setting seo.defaultImage), through the social preset; nil when there is none.
	Image *HeadImage
	// Logo is the site logo (setting general.logo) through the icon-512 preset, for the JSON-LD publisher of an organization; nil
	// when there is none.
	Logo     *HeadImage
	SiteName string
	SiteURL  string // the absolute address of the site's home in the default language
	Fields   Fields // the entry's seo fields as stored
	// Feeds are the RSS feeds of the page, with absolute URLs; seo/meta prints one link each.
	Feeds []Feed
	// OGType is the og:type of the page: "website" unless the page set another one ("article").
	OGType string
	// Publisher is what the publisher contributors (AddPublisher) add to the JSON-LD publisher, merged; nil for none.
	Publisher map[string]any
	// Nodes are more nodes of the JSON-LD @graph, after the WebSite and the WebPage; a page's view sets them (a
	// project's CreativeWork).
	Nodes []map[string]any
	// SiteNodes are the nodes of the site-wide contributors (AddNodes), after Nodes. NewHead fills them; a page's view
	// leaves them alone.
	SiteNodes []map[string]any
}

// PublisherID is the @id of the JSON-LD publisher, for nodes that point to it (author, creator).
func (h Head) PublisherID() string { return h.SiteURL + "#publisher" }

// PageID is the @id of the JSON-LD WebPage, for nodes that point to it (mainEntityOfPage).
func (h Head) PageID() string { return h.Canonical + "#webpage" }

// Alternates are the languages ts of a page (content.Module.Languages) as the Languages of its Page.
func Alternates(ts []content.Translation) []Alternate {
	out := make([]Alternate, len(ts))
	for i, t := range ts {
		out[i] = Alternate{Locale: t.Locale, URL: t.Permalink, Current: t.Current, Fields: t.Fields}
	}
	return out
}

// NewHead builds the head data of p.
func NewHead(p Page) Head {
	if r, ok := p.Cover.(*module.MediaRef); ok && r == nil {
		p.Cover = nil // a view's missing cover is no cover
	}
	noindex, _ := content.NoIndex(p.Fields) // malformed fields fail closed
	if p.NoIndex {
		noindex = true
	}
	f := fieldsOf(p.Fields, noindex)
	h := Head{
		Title:         cmp.Or(strings.TrimSpace(f.Title), p.Title),
		Description:   cmp.Or(strings.TrimSpace(p.Description), p.Summary),
		URL:           site.PublicURL(p.Site, p.Locale, p.Path, true),
		NoIndex:       noindex,
		Home:          p.Path == "/",
		Locale:        p.Locale,
		DefaultLocale: p.Site.DefaultLocale,
		OGLocale:      OGLocale(p.Locale),
		SiteName:      p.Site.Name,
		SiteURL:       site.PublicURL(p.Site, p.Site.DefaultLocale, "/", true),
		Fields:        f,
		OGType:        cmp.Or(strings.TrimSpace(p.OGType), "website"),
		Feeds:         feeds(p.Site, p.Feeds),
	}
	if h.Home {
		h.Title = cmp.Or(strings.TrimSpace(f.Title), p.Site.Name)
	}
	h.Image, h.Logo = images(p, f)
	kind := "Person"
	if p.Setting != nil && p.Setting("seo.publisher") == "organization" {
		kind = "Organization"
	}
	h.Publisher = contributions(p, kind)
	h.SiteNodes = siteNodes(p)
	h.SocialTitle = cmp.Or(strings.TrimSpace(f.SocialTitle), h.Title)
	h.SocialDescription = cmp.Or(strings.TrimSpace(f.SocialDescription), h.Description)
	h.Canonical = h.URL
	if strings.HasPrefix(f.Canonical, "https://") {
		h.Canonical = f.Canonical
	}
	var langs []Alternate
	current, others := false, 0
	for _, l := range p.Languages {
		if canonicalElsewhere(l.Fields, l.URL) {
			continue
		}
		l.OGLocale, l.Fields = OGLocale(l.Locale), nil
		langs = append(langs, l)
		if l.Current {
			current = true
		} else {
			others++
		}
	}
	if !noindex && current && others > 0 {
		h.Alternates = langs
		for _, l := range langs {
			if l.Locale == p.Site.DefaultLocale {
				h.XDefault = l.URL
			}
		}
	}
	return h
}

// feeds are fs with absolute URLs on the site's primary host; a feed without an URL is dropped.
func feeds(s site.Site, fs []Feed) []Feed {
	var out []Feed
	for _, f := range fs {
		u := strings.TrimSpace(f.URL)
		switch {
		case u == "":
			continue
		case strings.HasPrefix(u, "/"):
			u = site.Origin(cmp.Or(s.PrimaryHost, s.Host), "") + u
		}
		out = append(out, Feed{Title: f.Title, URL: u})
	}
	return out
}

// publisherName is the name of the JSON-LD publisher: names (the seo.publisherName setting, {locale: name}) in
// the page's language, else in the site's default language (as the core's tagline), else the site name.
func (h Head) publisherName(names any) string {
	m, _ := names.(map[string]any)
	for _, code := range []string{h.Locale, h.DefaultLocale} {
		if s, _ := m[code].(string); strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return h.SiteName
}

// Graph is the JSON-LD of the page for jsonld: the WebSite with its publisher (setting seo.publisher,
// "person" or "organization", @id PublisherID, named by publisherName, the seo.publisherName setting, sameAs =
// profiles, the contact.profiles setting, the properties of the publisher contributors, the logo of an
// organization), the WebPage, Nodes and SiteNodes. A person publisher sits inside the WebSite; an organization is a
// node of its own after the WebSite, which points to it by @id, and may take a contributor's more specific @type. It takes (publisher, publisherName, profiles) or the form before
// publisherName, (publisher, profiles), which names the publisher after the site; a theme's own seo/jsonld written
// for 0.1.0 keeps working.
func (h Head) Graph(publisher any, rest ...any) (map[string]any, error) {
	var publisherName, profiles any
	switch len(rest) {
	case 1:
		profiles = rest[0]
	case 2:
		publisherName, profiles = rest[0], rest[1]
	default:
		return nil, fmt.Errorf("seo: Graph takes (publisher, profiles) or (publisher, publisherName, profiles), got %d arguments", 1+len(rest))
	}
	kind := "Person"
	if publisher == "organization" {
		kind = "Organization"
	}
	pub := map[string]any{}
	for k, v := range h.Publisher {
		if !reserved[k] {
			pub[k] = v
		}
	}
	pub["@type"], pub["@id"] = kind, h.PublisherID()
	// An organization may be a more specific type (a contributor's, checked when merged); a person may not.
	if typ, _ := h.Publisher["@type"].(string); kind == "Organization" && orgType.MatchString(typ) {
		pub["@type"] = typ
	}
	pub["name"], pub["url"] = h.publisherName(publisherName), h.SiteURL
	if same := profileURLs(profiles); len(same) > 0 {
		pub["sameAs"] = same
	}
	page := map[string]any{
		"@type": "WebPage", "@id": h.PageID(), "url": h.Canonical, "name": h.Title,
		"inLanguage": h.Locale, "isPartOf": map[string]any{"@id": h.SiteURL + "#website"},
	}
	if h.Description != "" {
		page["description"] = h.Description
	}
	if h.Image != nil {
		page["image"] = h.Image.Object()
	}
	if h.Logo != nil && kind == "Organization" {
		pub["logo"] = h.Logo.Object()
	}
	// A person stays inside the WebSite; an organization is a node of its own, which search engines read best as a
	// (local) business, and the WebSite points to it.
	website := map[string]any{"@type": "WebSite", "@id": h.SiteURL + "#website", "url": h.SiteURL, "name": h.SiteName, "publisher": pub}
	graph := []any{website}
	if kind == "Organization" {
		website["publisher"] = map[string]any{"@id": h.PublisherID()}
		graph = append(graph, pub)
	}
	graph = append(graph, page)
	for _, n := range h.Nodes {
		graph = append(graph, n)
	}
	for _, n := range h.SiteNodes {
		graph = append(graph, n)
	}
	return map[string]any{"@context": "https://schema.org", "@graph": graph}, nil
}

// images are the social image (seo.image, else the cover, else the setting seo.defaultImage) and the logo
// (general.logo) of page p with seo fields f. Each value resolved tags the page with its file.
func images(p Page, f Fields) (image, logo *HeadImage) {
	if p.Media == nil {
		return nil, nil
	}
	setting := func(key string) any {
		if p.Setting == nil {
			return nil
		}
		return p.Setting(key)
	}
	for _, v := range []any{f.Image, p.Cover, setting("seo.defaultImage")} {
		// Social sites show no SVG: an SVG passes to the next one.
		if r := p.Media(v); r.Picture() && r.Kind != media.KindSVG {
			if image = headImage(p.Site, r, socialPreset); image != nil {
				break
			}
		}
	}
	if r := p.Media(setting("general.logo")); r.Picture() {
		logo = headImage(p.Site, r, logoPreset)
	}
	return image, logo
}

// Image is the media value through preset as a head image: nil when it is not a picture, the site has no such
// preset, or p has no Media. A contributor's photo goes through it.
func Image(p Page, value any, preset string) *HeadImage {
	if p.Media == nil {
		return nil
	}
	if r := p.Media(value); r.Picture() {
		return headImage(p.Site, r, preset)
	}
	return nil
}

// headImage is r through preset: an absolute address (the public media host) as it is, one of the core on the site's
// primary host; nil for a preset the site does not have.
func headImage(s site.Site, r *module.MediaRef, preset string) *HeadImage {
	v := r.Src(preset)
	if v.URL == "" {
		return nil
	}
	url := v.URL
	if !strings.HasPrefix(url, "https://") && !strings.HasPrefix(url, "http://") {
		url = site.Origin(cmp.Or(s.PrimaryHost, s.Host), "") + url
	}
	return &HeadImage{URL: url, Width: v.Width, Height: v.Height, Alt: r.Alt}
}

// Object is i as a schema.org ImageObject; nil for no image.
func (i *HeadImage) Object() map[string]any {
	if i == nil {
		return nil
	}
	o := map[string]any{"@type": "ImageObject", "url": i.URL}
	if i.Width > 0 && i.Height > 0 {
		o["width"], o["height"] = i.Width, i.Height
	}
	return o
}

// profileURLs are the url values of a contact.profiles setting ([{label, url}]).
func profileURLs(v any) []string {
	list, _ := v.([]any)
	var out []string
	for _, item := range list {
		if p, ok := item.(map[string]any); ok {
			if u, ok := p["url"].(string); ok && u != "" {
				out = append(out, u)
			}
		}
	}
	return out
}

// seoTitle is the <title> of a page: the page title alone on the home page (Head.Title: seo.title or the
// site name), else pattern with "{page}" and "{site}" replaced; the page title alone when the pattern is
// empty; the site name when there is no page title.
func seoTitle(pattern, page, siteName string, home bool) string {
	switch {
	case page == "":
		return siteName
	case home:
		return page
	case strings.TrimSpace(pattern) == "":
		return page
	}
	return strings.NewReplacer("{page}", page, "{site}", siteName).Replace(pattern)
}

// jsonld is v as JSON for a <script type="application/ld+json">: "<", ">" and "&" are escaped, so the
// text cannot close the script. A value that does not encode gives null.
func jsonld(v any) template.JS {
	b, err := json.Marshal(v)
	if err != nil {
		return "null"
	}
	return template.JS(b)
}
