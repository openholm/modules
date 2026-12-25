// Package pages serves public pages stored as "pages.page" content entries.
package pages

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"

	"openholm.com/core/media"
	"openholm.com/core/module"
	"openholm.com/core/rendercache"
	"openholm.com/core/site"
	"openholm.com/modules/blocks"
	"openholm.com/modules/content"
	"openholm.com/modules/seo"
)

//go:embed templates/*.html
var templateFiles embed.FS

//go:embed strings/en.json
var stringFiles embed.FS

const typeName = "pages.page"

// typeLabel names the type for people: the admin collection and the seo module's llms.txt.
const typeLabel = "Pages"

// Permission ids guarding the pages.page collection.
const (
	permCreate  = "pages.create"
	permEdit    = "pages.edit"
	permEditOwn = "pages.edit.own"
	permPublish = "pages.publish"
	permDelete  = "pages.delete"
)

// fieldsSchema: cover is the page's cover image ("Cover image" in the editor), the main image of the page and
// its social image unless seo.image is set.
var fieldsSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["title"],
  "properties": {
    "title": {"type": "string", "title": "Title", "x-openholm-label": "pages.field.title", "minLength": 1, "maxLength": 200},
    "description": {"type": "string", "title": "Description", "x-openholm-label": "pages.field.description", "maxLength": 300, "x-openholm-always": true},
    "cover": ` + module.AlwaysUsed(media.Field(media.FieldOpts{Types: []string{media.KindImage}, Title: "Cover image"})) + `,
    ` + seo.FieldsProperty + `
  }
}`

// Module is the pages module.
type Module struct {
	content   *content.Module
	published func(ctx context.Context, siteID int64, typ, locale, slug string) (content.Entry, error)
	redirect  func(ctx context.Context, siteID int64, typ, locale, slug string) (string, bool)
	urlOf     func(ctx context.Context, siteID int64, typ, doc, locale string) (string, bool)
	live      func(ctx context.Context, siteID int64, typ, doc string) ([]content.Entry, error)
	listed    func(ctx context.Context, siteID int64, typ, locale string, limit int) ([]content.Entry, error)
	r         module.Renderer
	reg       module.Registrar // settings while serving
}

// New returns the pages module reading entries from c.
func New(c *content.Module) *Module {
	return &Module{content: c, published: c.Published, redirect: c.Redirect, urlOf: c.URLOf, live: c.Translations,
		listed: c.Listed}
}

// Info implements module.Module. Bump Version by hand with a public change: below 1.0 an additive change is a patch
// (0.2.0 → 0.2.1) and a minor bump is breaking, since themes require "^0.Y" (= <0.(Y+1).0).
func (m *Module) Info() module.Info {
	return module.Info{
		Name:        "pages",
		Version:     "0.1.5",
		Description: "Pages and the page builder",
		Requires:    map[string]string{"content": ">=0.2.6", "blocks": ">=0.2.0"},
	}
}

// Register implements module.Module.
func (m *Module) Register(r module.Registrar) error {
	if err := m.content.DefineType(content.TypeDef{
		Name: typeName, Label: typeLabel, Fields: []byte(fieldsSchema), TitleField: "title", Path: pagePath,
		DescriptionField: "description", SEO: true,
	}); err != nil {
		return err
	}
	for _, p := range []module.Permission{
		{ID: permCreate, Label: "Create pages", Group: "Pages", Defaults: []string{"editor", "author", "site_owner"}},
		{ID: permEdit, Label: "Edit pages", Group: "Pages", Defaults: []string{"editor", "site_owner"}},
		{ID: permEditOwn, Label: "Edit own pages", Group: "Pages", Defaults: []string{"author", "site_owner"}},
		{ID: permPublish, Label: "Publish pages", Group: "Pages", Defaults: []string{"editor", "site_owner"}},
		{ID: permDelete, Label: "Delete pages", Group: "Pages", Defaults: []string{"editor", "site_owner"}},
	} {
		r.Permission(p)
	}
	r.Collection(module.CollectionDef{
		Type: typeName, Label: typeLabel, Section: module.SectionContent, Order: 10, Icon: "file",
		TitleField: "title", FixedSlugs: []string{"home"}, DescriptionField: "description",
		Fields: json.RawMessage(fieldsSchema), Blocks: m.content.BlockSchemas,
		Perms: module.CollectionPerms{
			Create: permCreate, Edit: permEdit, EditOwn: permEditOwn, Publish: permPublish, Delete: permDelete,
		},
		Impl: m.content.Collection(typeName),
		Preview: content.Preview(typeName, func(w http.ResponseWriter, r *http.Request, s site.Site, e content.Entry) {
			m.render(w, r, s, e, true)
		}),
		Labels: module.CollectionLabels{
			Singular: "pages.singular", Plural: "pages.plural", New: "pages.new", Empty: "pages.empty", EmptyBody: "pages.empty.body",
		},
	})
	strs, err := fs.Sub(stringFiles, "strings")
	if err != nil {
		return err
	}
	r.Strings(strs)
	sub, err := fs.Sub(templateFiles, "templates")
	if err != nil {
		return err
	}
	r.Templates(sub)
	m.r = r.Renderer()
	m.reg = r
	// The default page template's cover preset, with the default theme's spec.
	r.Preset("cover", "fill 1200x630 webp q80")
	r.Fallback(10, m.redirectOldAddress)
	r.PublicRoute(http.MethodGet, "/", m.serve("home"))
	r.PublicRoute(http.MethodGet, "/home", redirectHome)
	r.PublicRoute(http.MethodGet, "/{slug}", func(w http.ResponseWriter, req *http.Request) {
		m.serve(chi.URLParam(req, "slug"))(w, req)
	})
	return nil
}

// pagePath is the pages address rule: the fixed "home" slug is the language root, any other "/<slug>".
func pagePath(slug string) string {
	if slug == "home" {
		return "/"
	}
	return "/" + slug
}

// redirectHome sends "/home" to "/", and "/uk/home" to "/uk/".
func redirectHome(w http.ResponseWriter, r *http.Request) {
	s, _ := site.FromContext(r.Context())
	content.RedirectTo(w, r, site.PublicURL(s, site.LocaleFrom(r.Context()), "/", false))
}

// redirectOldAddress is the pages fallback: a request for /slug where slug is a former
// address of a live page in the request language answers 301 to the page's current address
// (home is the language root).
func (m *Module) redirectOldAddress(w http.ResponseWriter, r *http.Request) bool {
	slug, ok := content.FallbackSlug(r) // nested paths and bad slugs are rejected before any database query
	if !ok {
		return false
	}
	s, ok := site.FromContext(r.Context())
	if !ok {
		return false
	}
	locale := site.LocaleFrom(r.Context())
	target, ok := m.redirect(r.Context(), s.ID, typeName, locale, slug)
	if !ok {
		return false
	}
	content.RedirectTo(w, r, site.PublicURL(s, locale, pagePath(target), false))
	return true
}

// serve returns a handler rendering the published page with the given slug.
func (m *Module) serve(slug string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !content.ValidSlug(slug) { // reject before any database query
			m.r.NotFound(w, r)
			return
		}
		s, ok := site.FromContext(r.Context())
		if !ok {
			slog.ErrorContext(r.Context(), "pages: no site in request context")
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		r = r.WithContext(content.WithURLMemo(r.Context())) // one address lookup per linked page
		e, err := m.published(r.Context(), s.ID, typeName, site.LocaleFrom(r.Context()), slug)
		if errors.Is(err, content.ErrNotFound) {
			m.r.NotFound(w, r)
			return
		}
		if err != nil {
			slog.ErrorContext(r.Context(), "pages: load entry", "slug", slug, "err", err)
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		// The page shows this document; its links, menus and translations add their own tags. No type tag:
		// publishing another page must not drop this one (that tag is for lists of pages).
		rendercache.Tag(r.Context(), "doc:"+e.DocID)
		m.render(w, r, s, e, false)
	}
}

// render answers the page view of e with the most specific page template the theme defines.
func (m *Module) render(w http.ResponseWriter, r *http.Request, s site.Site, e content.Entry, preview bool) {
	ctx := r.Context()
	view, err := m.newView(e, m.content.ViewOptions(ctx, s, e, preview, m.reads()))
	if err != nil {
		slog.ErrorContext(r.Context(), "pages: build view", "slug", e.Slug, "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	view.Translations = m.content.Languages(ctx, s, e, m.reads())
	view.SEO = m.head(s, e, view, m.content.MediaOf(ctx, s.ID), func(key string) any { return m.reg.Setting(ctx, s.ID, key) },
		func(name string) bool {
			on, err := m.reg.Sites().ModuleOn(ctx, s.ID, name)
			return err == nil && on
		})
	m.r.RenderFirst(w, r, http.StatusOK, []string{"page/" + typeName + "/" + e.Slug, "page/" + typeName, "page"}, view)
}

// reads are the content reads of the module's pages (its tests replace them).
func (m *Module) reads() content.Reads {
	return content.Reads{URLOf: m.urlOf, Live: m.live, Listed: m.listed}
}

// list gives the listing blocks of page e the live entries of a type (content.Module.List) with the module's reads.
func (m *Module) list(ctx context.Context, s site.Site, e content.Entry) func(typ string, limit int) []blocks.ListItem {
	return m.content.List(ctx, s, e, m.reads())
}
