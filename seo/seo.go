// Package seo is the SEO module: the seo fields of content types, the seo/head templates,
// sitemap.xml, robots.txt, llms.txt and the site's SEO settings.
package seo

import (
	"embed"
	"encoding/json"
	"html/template"
	"io/fs"
	"net/http"

	"github.com/uptrace/bun"

	"openholm.com/core/media"
	"openholm.com/core/module"
	"openholm.com/core/site"
	"openholm.com/modules/content"
	"openholm.com/modules/seo/migrations"
)

//go:embed templates/*.html
var templateFiles embed.FS

// permSettings is the core permission of the site settings; the SEO defaults are one of its groups.
const permSettings = "site.settings"

// settingsSchema is the "seo" settings group: publisher, title pattern, visibility, llms.txt and the default social image.
var settingsSchema = `{
  "type": "object", "title": "SEO defaults",
  "description": "used when a page doesn't set its own",
  "additionalProperties": false,
  "properties": {
    "publisher": {"type": "string", "title": "Who publishes this site", "enum": ["person", "organization"], "default": "person",
      "x-openholm-widget": "segmented",
      "x-openholm-enum-labels": {"person": "A person", "organization": "An organization"},
      "description": "Search engines use it to describe the site. A personal blog is a person; a business is an organization."},
    "publisherName": {"type": "object", "title": "Publisher name · per language", "x-openholm-locales": true,
      "additionalProperties": {"type": "string", "maxLength": 200}, "default": {},
      "description": "The person or organization search engines show as the site's publisher. Empty: the default language's name, else the site name."},
    "titlePattern": {"type": "string", "title": "Page title pattern", "default": "{page} — {site}", "minLength": 1, "maxLength": 200,
      "description": "How browser tabs and search results name a page. Example: “Каталог — Demo Studio”."},
    "visible": {"type": "boolean", "title": "Visible to search engines", "default": false,
      "description": "Off: robots.txt asks search engines to stay away and every page carries noindex."},
    "llms": {"type": "boolean", "title": "Serve llms.txt for AI assistants", "default": true,
      "description": "A Markdown list of the site's pages at /llms.txt for AI search and assistants. Only while the site is visible to search engines."},
    "llmsIntro": {"type": "string", "title": "llms.txt intro", "default": "", "maxLength": 2000,
      "description": "A few sentences on the site, in the default language, shown at the top of llms.txt. Markdown."},
    "defaultImage": ` + media.Field(media.FieldOpts{Types: []string{media.KindImage}, Title: "Default social image",
	Label: "1200 × 630 · used when a page has no social image"}) + `
  }
}`

// Module is the seo module.
type Module struct {
	content *content.Module
	r       module.Registrar
	db      *bun.DB
	sites   *site.Store
}

// New returns the seo module for the types of c declared with SEO.
func New(c *content.Module) *Module { return &Module{content: c} }

// Info implements module.Module. Bump Version by hand with a public change: below 1.0 an additive change is a patch
// (0.2.0 → 0.2.1) and a minor bump is breaking, since themes require "^0.Y" (= <0.(Y+1).0).
func (m *Module) Info() module.Info {
	return module.Info{Name: "seo", Version: "0.1.16", Description: "Search engine tags, sitemap, robots, llms.txt and redirects", Requires: map[string]string{"content": ">=0.2.13", "admin-sdk": "^0.1.2"}}
}

// Register implements module.Module.
func (m *Module) Register(r module.Registrar) error {
	m.r, m.db, m.sites = r, r.DB(), r.Sites()
	r.Migrations(migrations.FS)
	r.Permission(module.Permission{ID: permRedirects, Label: "Manage redirects", Group: "Site", Defaults: []string{"editor", "site_owner"}})
	// In the Site search section, after the SEO defaults (25).
	r.AdminMenu(module.MenuItem{Section: module.SectionSiteSearch, ID: "redirects", Label: "Redirects", Route: "/x/seo/redirects", Screen: "redirects", Perm: permRedirects, Order: 27})
	dist, err := adminFiles()
	if err != nil {
		return err
	}
	r.AdminExtension(dist, "src/index.tsx")
	strs, err := fs.Sub(stringFiles, "strings")
	if err != nil {
		return err
	}
	r.Strings(strs)
	// After the former page addresses (pages, order 10): a live page and slug history win.
	r.Fallback(20, m.redirectFallback)
	r.LocaleGuard(m.localeGuard)
	m.content.AddWarnings(m.warnings)
	r.API(m.registerAPI)
	registerTools(r)
	r.Settings(module.SettingsGroup{
		ID: "seo", Label: "SEO defaults", Perm: permSettings, Order: 25, Section: module.SectionSiteSearch, Schema: json.RawMessage(settingsSchema),
	})
	r.TemplateFuncs(template.FuncMap{"seoTitle": seoTitle, "jsonld": jsonld, "seoHead": seoHead})
	sub, err := fs.Sub(templateFiles, "templates")
	if err != nil {
		return err
	}
	r.Templates(sub)
	r.PublicRoute(http.MethodGet, "/sitemap.xml", m.sitemap)
	r.PublicRoute(http.MethodGet, "/robots.txt", m.robots)
	r.PublicRoute(http.MethodGet, "/llms.txt", m.llms)
	return nil
}
