package pages

import (
	"openholm.com/core/module"
	"openholm.com/core/site"
	"openholm.com/modules/blocks"
	"openholm.com/modules/content"
	"openholm.com/modules/seo"
)

// PageView is the data the "page" template receives (as .Data).
type PageView struct {
	Entry       content.Entry
	Title       string
	Description string
	// Cover is the page's cover image, resolved for img; nil when the page has none (or its file is gone). It is
	// the page's main image (LCP) when set.
	Cover  *module.MediaRef
	Blocks []blocks.View
	// Translations are the published languages of the page's document, for the language
	// switcher and hreflang.
	Translations []Translation
	// SEO is the data of the seo/head templates.
	SEO seo.Head
}

// Translation is one published language of a page's document (content.Module.Languages).
type Translation = content.Translation

// SEOHead implements seo.Provider: the data of the seo/head templates.
func (v PageView) SEOHead() *seo.Head { return &v.SEO }

// DocID is the document of the page, shared by its languages.
func (v PageView) DocID() string { return v.Entry.DocID }

// newView builds the page data of e with the blocks' options o (content.Module.NewView): the cover is the page's
// main image; without one the first picture of the blocks is.
func (m *Module) newView(e content.Entry, o blocks.ViewOptions) (PageView, error) {
	v, err := m.content.NewView(e, o)
	if err != nil {
		return PageView{}, err
	}
	return PageView{Entry: e, Title: v.Title, Description: v.Description, Cover: v.Cover, Blocks: v.Blocks}, nil
}

// head builds the seo/head data of the page e shown as v (translations filled); mediaOf resolves its images,
// setting reads the site's settings and moduleOn tells which modules are on for the site.
func (m *Module) head(s site.Site, e content.Entry, v PageView, mediaOf module.MediaResolver, setting func(string) any, moduleOn func(string) bool) seo.Head {
	return seo.NewHead(seo.Page{
		Site: s, Locale: e.Locale, Path: pagePath(e.Slug), Fields: e.Fields, Title: v.Title,
		Description: v.Description, Summary: m.content.Blocks().Summary(v.Blocks, seo.SummaryLength),
		Languages: seo.Alternates(v.Translations), Media: mediaOf, Setting: setting, Cover: v.Cover,
		ModuleOn: moduleOn, NoIndex: blocks.HasActiveListing(v.Blocks),
	})
}
