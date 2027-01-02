package portfolio

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"openholm.com/core/module"
	"openholm.com/core/rendercache"
	"openholm.com/core/site"
	"openholm.com/modules/blocks"
	"openholm.com/modules/content"
	"openholm.com/modules/seo"
)

// ListingView is the data the listing templates receive (as .Data): page/portfolio.project/index, else
// page/portfolio.index.
type ListingView struct {
	// Title is the title of the projects page, else the public string "portfolio.projects".
	Title string
	// Page is the pages entry "projects" of the request language that heads the listing, viewed as the pages module
	// views it (content.Module.NewView: Title, Description, Cover, Blocks, Fields); nil when none is live.
	Page *content.View
	// Projects are the live projects of the request language, in listing order.
	Projects []ProjectCard
	// Translations are the languages of the listing, for the language switcher and hreflang.
	Translations []Translation
	// SEO is the data of the seo/head templates: the projects page's seo fields, if any.
	SEO seo.Head
}

// ProjectView is the data the case templates receive (as .Data): page/portfolio.project/<slug>, else
// page/portfolio.project, else page.
type ProjectView struct {
	Entry   content.Entry
	Title   string
	Summary string
	// Status is the stored status (released, soon, in_development); StatusLabel is its public string
	// ("portfolio.status.<status>") in the request language.
	Status, StatusLabel string
	Role                string
	Platforms, Stack    []string
	Categories          []string
	// Cover is the project's cover, resolved for img (its main image); nil when it has none.
	Cover                  *module.MediaRef
	DownloadURL, SourceURL string
	Blocks                 []blocks.View
	// Translations are the published languages of the project's document, for the language switcher and hreflang.
	Translations []Translation
	SEO          seo.Head
	// Next is the project after this one in listing order among the live projects of its language, the first after
	// the last; nil when there are fewer than two.
	Next *ProjectCard
}

// ProjectCard is a project in a list (the listing, the feature block, the next project).
type ProjectCard struct {
	Title, Summary      string
	Status, StatusLabel string
	URL                 string // public path with the language prefix
	Platforms, Stack    []string
	Cover               *module.MediaRef // nil when the project has none
}

// Translation is one published language of a page (content.Translation).
type Translation = content.Translation

// SEOHead implements seo.Provider.
func (v ListingView) SEOHead() *seo.Head { return &v.SEO }

// SEOHead implements seo.Provider.
func (v ProjectView) SEOHead() *seo.Head { return &v.SEO }

// DocID is the document of the project, shared by its languages.
func (v ProjectView) DocID() string { return v.Entry.DocID }

// reads are the content reads of the module's pages (its tests replace them).
func (m *Module) reads() content.Reads { return content.Reads{Listed: m.listed} }

// renderListing answers the listing in locale, headed by page when it is not nil.
func (m *Module) renderListing(w http.ResponseWriter, r *http.Request, s site.Site, locale string, page *content.Entry) {
	ctx := r.Context()
	v := ListingView{Title: module.Text(ctx, "portfolio.projects")}
	fields, description, summary := json.RawMessage(`{}`), "", ""
	if page != nil {
		pv, err := m.content.NewView(*page, m.content.ViewOptions(ctx, s, *page, false, m.reads()))
		if err != nil {
			slog.ErrorContext(ctx, "portfolio: build the projects page view", "err", err)
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		v.Page = &pv
		v.Title = cmp.Or(pv.Title, v.Title)
		fields, description = page.Fields, pv.Description
		summary = m.content.Blocks().Summary(pv.Blocks, seo.SummaryLength)
	}
	live, err := m.listed(ctx, s.ID, typeName, locale, 0)
	if err != nil {
		slog.ErrorContext(ctx, "portfolio: list projects", "err", err)
		rendercache.NoStore(ctx) // a listing without its projects must not be kept
	}
	v.Projects = m.cards(ctx, s, locale, live)
	v.Translations = m.listingTranslations(ctx, s, locale)
	var cover *module.MediaRef
	var pageBlocks []blocks.View
	if v.Page != nil {
		cover = v.Page.Cover
		pageBlocks = v.Page.Blocks
	}
	v.SEO = seo.NewHead(seo.Page{
		Site: s, Locale: locale, Path: listingPath, Fields: fields, Title: v.Title, Description: description,
		Summary: summary, Languages: seo.Alternates(v.Translations), Media: m.content.MediaOf(ctx, s.ID), Cover: cover,
		Setting:  func(key string) any { return m.reg.Setting(ctx, s.ID, key) },
		ModuleOn: m.moduleOn(ctx, s.ID), NoIndex: blocks.HasActiveListing(pageBlocks),
	})
	m.r.RenderFirst(w, r, http.StatusOK, []string{"page/" + typeName + "/index", "page/portfolio.index"}, v)
}

// renderCase answers the case page of project e.
func (m *Module) renderCase(w http.ResponseWriter, r *http.Request, s site.Site, e content.Entry, preview bool) {
	ctx := r.Context()
	v, err := m.newProjectView(ctx, e, m.content.ViewOptions(ctx, s, e, preview, m.reads()))
	if err != nil {
		slog.ErrorContext(ctx, "portfolio: build view", "slug", e.Slug, "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	v.Translations = m.content.Languages(ctx, s, e, m.reads())
	v.Next = m.next(ctx, s, e)
	v.SEO = seo.NewHead(seo.Page{
		Site: s, Locale: e.Locale, Path: projectPath(e.Slug), Fields: e.Fields, Title: v.Title, Description: v.Summary,
		Summary: m.content.Blocks().Summary(v.Blocks, seo.SummaryLength), Languages: seo.Alternates(v.Translations),
		Media: m.content.MediaOf(ctx, s.ID), Cover: v.Cover, Setting: func(key string) any { return m.reg.Setting(ctx, s.ID, key) },
		ModuleOn: m.moduleOn(ctx, s.ID), NoIndex: blocks.HasActiveListing(v.Blocks),
	})
	v.SEO.Nodes = []map[string]any{projectNode(v.SEO, decodeFields(e.Fields), v.Title)}
	names := []string{"page/" + typeName, "page"}
	if e.Slug != "index" { // page/portfolio.project/index is the listing's
		names = append([]string{"page/" + typeName + "/" + e.Slug}, names...)
	}
	m.r.RenderFirst(w, r, http.StatusOK, names, v)
}

// newProjectView builds the case data of e with the blocks' options o (content.Module.NewView: title, summary,
// cover as the main image, blocks). Malformed fields fail.
func (m *Module) newProjectView(ctx context.Context, e content.Entry, o blocks.ViewOptions) (ProjectView, error) {
	cv, err := m.content.NewView(e, o)
	if err != nil {
		return ProjectView{}, err
	}
	f := fieldMap(cv.Fields)
	status := f.str("status")
	return ProjectView{
		Entry: e, Title: cv.Title, Summary: cv.Description, Status: status, StatusLabel: statusLabel(ctx, status),
		Role: f.str("role"), Platforms: f.strs("platforms"), Stack: f.strs("stack"), Categories: f.strs("categories"),
		Cover: cv.Cover, DownloadURL: f.str("download_url"), SourceURL: f.str("source_url"), Blocks: cv.Blocks,
	}, nil
}

// statusLabel is the public string of a status in the request language; "" for none.
func statusLabel(ctx context.Context, status string) string {
	if status == "" {
		return ""
	}
	return module.Text(ctx, "portfolio.status."+status)
}

// cards are the projects es of locale as cards, their covers resolved; an empty list for none.
func (m *Module) cards(ctx context.Context, s site.Site, locale string, es []content.Entry) []ProjectCard {
	out := make([]ProjectCard, 0, len(es))
	for _, e := range es {
		out = append(out, m.card(ctx, s, locale, e))
	}
	return out
}

// card is project e of locale as a card.
func (m *Module) card(ctx context.Context, s site.Site, locale string, e content.Entry) ProjectCard {
	f := decodeFields(e.Fields)
	status := f.str("status")
	c := ProjectCard{
		Title: f.str("title"), Summary: f.str("summary"), Status: status, StatusLabel: statusLabel(ctx, status),
		URL: site.PublicURL(s, locale, projectPath(e.Slug), false), Platforms: f.strs("platforms"), Stack: f.strs("stack"),
	}
	if v := f["cover"]; v != nil {
		if r := m.content.MediaOf(ctx, s.ID)(v); r.Picture() {
			c.Cover = r
		}
	}
	return c
}

// next is the card of the project after e in listing order among the live projects of its language, wrapping; nil
// with fewer than two, or when e is not live (a draft's preview).
func (m *Module) next(ctx context.Context, s site.Site, e content.Entry) *ProjectCard {
	live, err := m.listed(ctx, s.ID, typeName, e.Locale, 0)
	if err != nil {
		slog.ErrorContext(ctx, "portfolio: next project", "err", err)
		rendercache.NoStore(ctx)
		return nil
	}
	if len(live) < 2 {
		return nil
	}
	for i, l := range live {
		if l.DocID == e.DocID {
			c := m.card(ctx, s, e.Locale, live[(i+1)%len(live)])
			return &c
		}
	}
	return nil
}

// listingTranslations lists the languages of the listing, which every visible language has, in the site's order: a
// language whose projects page is hidden from search engines is left out. The page is tagged with the projects page
// of each language, or with the pages type where there is none.
func (m *Module) listingTranslations(ctx context.Context, s site.Site, locale string) []Translation {
	var out []Translation
	for _, l := range s.Locales {
		if l.Hidden {
			continue
		}
		t := Translation{
			Locale: l.Code, URL: site.PublicURL(s, l.Code, listingPath, false),
			Permalink: site.PublicURL(s, l.Code, listingPath, true), Current: l.Code == locale,
		}
		page, err := m.published(ctx, s.ID, pagesType, l.Code, listingSlug)
		switch {
		case err == nil:
			rendercache.Tag(ctx, "doc:"+page.DocID)
			if m.content.HiddenFromSearch(ctx, page) {
				continue
			}
			t.Title, t.Fields = decodeFields(page.Fields).str("title"), page.Fields
		case errors.Is(err, content.ErrNotFound):
			rendercache.Tag(ctx, "type:"+pagesType)
		default:
			slog.ErrorContext(ctx, "portfolio: listing translations", "locale", l.Code, "err", err)
			rendercache.NoStore(ctx)
			continue
		}
		out = append(out, t)
	}
	return out
}
