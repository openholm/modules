package blog

import (
	"cmp"
	"context"
	"log/slog"
	"strings"
	"time"

	"openholm.com/core/module"
	"openholm.com/core/rendercache"
	"openholm.com/core/site"
	"openholm.com/modules/seo"
)

// The blog's structured data. Each page prints its own node in a script of its own, next to the seo head's
// graph (WebSite, WebPage), which it never repeats: a node points at the page's WebPage by its @id
// (<canonical>#webpage), as seo.Head.Graph names it.

const schemaContext = "https://schema.org"

// photoPreset is the preset of a person's image in the JSON-LD: the one the default templates show it through.
const photoPreset = "thumb"

// absolute is path (a public path, with the language prefix) on the site's primary host; an absolute URL stays.
func absolute(s site.Site, path string) string {
	if path == "" || strings.HasPrefix(path, "https://") || strings.HasPrefix(path, "http://") {
		return path
	}
	return site.Origin(cmp.Or(s.PrimaryHost, s.Host), "") + path
}

// imageObject is a head image as a schema.org ImageObject; nil for none.
func imageObject(i *seo.HeadImage) map[string]any {
	if i == nil {
		return nil
	}
	o := map[string]any{"@type": "ImageObject", "url": i.URL}
	if i.Width > 0 && i.Height > 0 {
		o["width"], o["height"] = i.Width, i.Height
	}
	return o
}

// photoURL is the absolute address of a person's photo through photoPreset; "" for none.
func photoURL(s site.Site, r *module.MediaRef) string {
	return absolute(s, r.Src(photoPreset).URL)
}

// person is a schema.org Person: the name, the page's absolute address, the photo and the links.
func person(s site.Site, name, url string, photo *module.MediaRef, sameAs []string) map[string]any {
	p := map[string]any{"@type": "Person", "name": name}
	if url != "" {
		p["url"] = url
	}
	if img := photoURL(s, photo); img != "" {
		p["image"] = img
	}
	if len(sameAs) > 0 {
		p["sameAs"] = sameAs
	}
	return p
}

// dateTime is t in RFC 3339, UTC; "" for the zero time.
func dateTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// blogJSONLD is the structured data of a page of the feed: the Blog, which is the feed at root (the absolute address
// of its first page) on every page of it; the page's own WebPage is its mainEntityOfPage.
func blogJSONLD(v FeedView, root string) map[string]any {
	b := map[string]any{
		"@context": schemaContext, "@type": "Blog", "@id": root + "#blog", "url": root,
		"name": v.Title, "inLanguage": v.SEO.Locale, "mainEntityOfPage": map[string]any{"@id": v.SEO.Canonical + "#webpage"},
	}
	if v.SEO.Description != "" {
		b["description"] = v.SEO.Description
	}
	return b
}

// postJSONLD is the structured data of post page v: its BlogPosting and the BreadcrumbList Blog › the categories
// above its category › its category › the post (a category without a page in the language is left out).
func (m *Module) postJSONLD(ctx context.Context, s site.Site, v PostView) map[string]any {
	locale := v.Entry.Locale
	post := map[string]any{
		"@type": "BlogPosting", "@id": v.SEO.Canonical + "#post", "url": v.SEO.Canonical, "headline": v.Title,
		"inLanguage": locale, "mainEntityOfPage": map[string]any{"@id": v.SEO.Canonical + "#webpage"},
	}
	if v.SEO.Description != "" {
		post["description"] = v.SEO.Description
	}
	if img := imageObject(v.SEO.Image); img != nil {
		post["image"] = img
	}
	if d := dateTime(v.Date); d != "" {
		post["datePublished"] = d
	}
	if v.Entry.LastPublishedAt != nil {
		post["dateModified"] = dateTime(*v.Entry.LastPublishedAt)
	}
	if a := v.Author; a != nil {
		post["author"] = person(s, a.Name, a.permalink, a.Photo, a.sameAs)
	}
	post["publisher"] = map[string]any{"@id": v.SEO.PublisherID()}
	if v.Category != nil {
		post["articleSection"] = v.Category.Title
	}
	if len(v.Tags) > 0 {
		kw := make([]string, len(v.Tags))
		for i, t := range v.Tags {
			kw[i] = t.Title
		}
		post["keywords"] = kw
	}

	title := module.Text(ctx, "blog.title")
	page, err := m.blogPage(ctx, s, locale)
	if err != nil {
		slog.ErrorContext(ctx, "blog: the blog page of the breadcrumbs", "err", err)
		rendercache.NoStore(ctx)
	}
	if page != nil {
		title = cmp.Or(decodeFields(page.Fields).str("title"), title)
	}
	var items []any
	item := func(name, url string) {
		items = append(items, map[string]any{"@type": "ListItem", "position": len(items) + 1, "name": name, "item": url})
	}
	item(title, site.PublicURL(s, locale, m.base, true))
	if v.Category != nil {
		for _, c := range append(append([]TermLink{}, v.Crumbs...), *v.Category) {
			if c.URL != "" {
				item(c.Title, absolute(s, c.URL))
			}
		}
	}
	item(v.Title, v.SEO.Canonical)
	crumbs := map[string]any{"@type": "BreadcrumbList", "@id": v.SEO.Canonical + "#breadcrumbs", "itemListElement": items}
	return map[string]any{"@context": schemaContext, "@graph": []any{post, crumbs}}
}

// authorJSONLD is the structured data of author page v, whose first page's absolute address is url: a ProfilePage
// whose main entity is the author, a Person at url. The ProfilePage is the page's WebPage node of the seo head's graph
// (the same @id, <canonical>#webpage): one page node, typed both ways.
func authorJSONLD(s site.Site, v AuthorView, url string) map[string]any {
	p := person(s, v.Name, url, v.Photo, linkURLs(v.Links))
	if v.Role != "" {
		p["jobTitle"] = v.Role
	}
	if v.Bio != "" {
		p["description"] = v.Bio
	}
	return map[string]any{
		"@context": schemaContext, "@type": "ProfilePage", "@id": v.SEO.Canonical + "#webpage", "url": v.SEO.Canonical,
		"inLanguage": v.SEO.Locale,
		"mainEntity": p,
	}
}
