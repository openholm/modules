// Package portfolio serves projects stored as "portfolio.project" content entries: the /projects listing headed by
// the pages entry "projects", a case page per project at /projects/<slug>, short addresses (/<slug> answers 301 to
// the case) and the feature block, which lists the projects of a category.
package portfolio

import (
	"context"
	"embed"
	"encoding/json"
	"io/fs"
	"net/http"

	"openholm.com/core/module"
	"openholm.com/core/site"
	"openholm.com/modules/content"
)

//go:embed templates/*.html
var templateFiles embed.FS

//go:embed strings/en.json
var stringFiles embed.FS

//go:embed i18n/*.json
var publicFiles embed.FS

// Permission ids guarding the portfolio.project collection.
const (
	permCreate  = "portfolio.create"
	permEdit    = "portfolio.edit"
	permEditOwn = "portfolio.edit.own"
	permPublish = "portfolio.publish"
	permDelete  = "portfolio.delete"
)

// Module is the portfolio module.
type Module struct {
	content   *content.Module
	published func(ctx context.Context, siteID int64, typ, locale, slug string) (content.Entry, error)
	redirect  func(ctx context.Context, siteID int64, typ, locale, slug string) (string, bool)
	listed    func(ctx context.Context, siteID int64, typ, locale string, limit int) ([]content.Entry, error)
	r         module.Renderer
	reg       module.Registrar // settings while serving
}

// New returns the portfolio module reading entries from c. The listing's head is a "pages.page" entry read through
// c too, so the pages module must be in the build (Info.Requires).
func New(c *content.Module) *Module {
	return &Module{content: c, published: c.Published, redirect: c.Redirect, listed: c.Listed}
}

// Info implements module.Module. Bump Version by hand with a public change: below 1.0 an additive change is a patch
// (0.2.0 → 0.2.1) and a minor bump is breaking, since themes require "^0.Y" (= <0.(Y+1).0).
func (m *Module) Info() module.Info {
	return module.Info{
		Name:        "portfolio",
		Version:     "0.1.10",
		Description: "Projects: the projects listing, case pages and the feature block",
		Requires:    map[string]string{"content": ">=0.2.8", "blocks": ">=0.2.11", "pages": ">=0.1.2", "seo": ">=0.1.5"},
	}
}

// Register implements module.Module.
func (m *Module) Register(r module.Registrar) error {
	if err := m.content.DefineType(content.TypeDef{
		Name: typeName, Label: typeLabel, Fields: []byte(fieldsSchema), TitleField: "title", Path: projectPath,
		DescriptionField: "summary", SEO: true, Sort: compareProjects,
	}); err != nil {
		return err
	}
	for _, p := range []module.Permission{
		{ID: permCreate, Label: "Create projects", Group: "Projects", Defaults: []string{"editor", "author", "site_owner"}},
		{ID: permEdit, Label: "Edit projects", Group: "Projects", Defaults: []string{"editor", "site_owner"}},
		{ID: permEditOwn, Label: "Edit own projects", Group: "Projects", Defaults: []string{"author", "site_owner"}},
		{ID: permPublish, Label: "Publish projects", Group: "Projects", Defaults: []string{"editor", "site_owner"}},
		{ID: permDelete, Label: "Delete projects", Group: "Projects", Defaults: []string{"editor", "site_owner"}},
	} {
		r.Permission(p)
	}
	r.Collection(module.CollectionDef{
		Type: typeName, Label: typeLabel, Section: module.SectionContent, Order: 20, Icon: "package",
		TitleField: "title", DescriptionField: "summary",
		Fields: json.RawMessage(fieldsSchema), Blocks: m.content.BlockSchemas,
		Perms: module.CollectionPerms{
			Create: permCreate, Edit: permEdit, EditOwn: permEditOwn, Publish: permPublish, Delete: permDelete,
		},
		Impl: m.content.Collection(typeName),
		Preview: content.Preview(typeName, func(w http.ResponseWriter, r *http.Request, s site.Site, e content.Entry) {
			m.renderCase(w, r, s, e, true)
		}),
		Labels: module.CollectionLabels{
			Singular: "portfolio.singular", Plural: "portfolio.plural", New: "portfolio.new", Empty: "portfolio.empty",
			EmptyBody: "portfolio.empty.body",
		},
	})
	strs, err := fs.Sub(stringFiles, "strings")
	if err != nil {
		return err
	}
	r.Strings(strs)
	pub, err := fs.Sub(publicFiles, "i18n")
	if err != nil {
		return err
	}
	r.PublicStrings(pub)
	sub, err := fs.Sub(templateFiles, "templates")
	if err != nil {
		return err
	}
	r.Templates(sub)
	m.r = r.Renderer()
	m.reg = r
	if err := m.defineFeature(m.content.Blocks()); err != nil {
		return err
	}
	// After the pages' slug history (10), before the seo redirects (20).
	r.Fallback(15, m.shortURL)
	r.PublicRoute(http.MethodGet, listingPath, m.serveListing)
	r.PublicRoute(http.MethodGet, listingPath+"/{slug}", m.serveCase)
	return nil
}

// moduleOn reports whether a module is on for site siteID, for seo.Page.ModuleOn: a failed read counts as off.
func (m *Module) moduleOn(ctx context.Context, siteID int64) func(string) bool {
	return func(name string) bool {
		on, err := m.reg.Sites().ModuleOn(ctx, siteID, name)
		return err == nil && on
	}
}
