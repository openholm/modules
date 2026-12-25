// Package blog serves a blog stored as "blog.post" and "blog.author" content entries, with tags and categories of
// the taxonomy module: the feed at <base> with its pages, a post page at <base>/<slug>, the pages of a tag, a
// category and an author, an RSS feed per language at <base>/rss.xml (<base> is "/blog" unless WithBasePath sets
// another) and the latest-posts block for other pages.
package blog

import (
	"cmp"
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"

	"openholm.com/core/module"
	"openholm.com/core/site"
	"openholm.com/modules/content"
	"openholm.com/modules/taxonomy"
)

//go:embed templates/*.html
var templateFiles embed.FS

//go:embed strings/en.json
var stringFiles embed.FS

//go:embed i18n/*.json
var publicFiles embed.FS

// Permission ids of the blog's collections and vocabularies.
const (
	permCreate        = "blog.create"
	permEdit          = "blog.edit"
	permEditOwn       = "blog.edit.own"
	permPublish       = "blog.publish"
	permDelete        = "blog.delete"
	permTermsCreate   = "blog.terms.create"
	permTermsEdit     = "blog.terms.edit"
	permTermsPublish  = "blog.terms.publish"
	permTermsDelete   = "blog.terms.delete"
	permAuthorsCreate = "blog.authors.create"
	permAuthorsEdit   = "blog.authors.edit"
	permAuthorsPub    = "blog.authors.publish"
	permAuthorsDelete = "blog.authors.delete"
	permSettings      = "site.settings" // the core permission of the site settings
)

// settingsSchema is the "blog" settings group of a site.
const settingsSchema = `{
  "type": "object", "title": "Blog",
  "additionalProperties": false,
  "properties": {
    "perPage": {"type": "integer", "title": "Posts per page", "minimum": 1, "maximum": 50, "default": 10,
      "description": "How many posts a page of the feed, a tag, a category or an author lists."},
    "categoryPaths": {"type": "string", "title": "Category addresses", "enum": ["flat", "nested"], "default": "flat",
      "x-openholm-widget": "segmented", "x-openholm-enum-labels": {"flat": "Flat", "nested": "Nested"},
      "description": "Flat: …/category/generics. Nested: …/category/tutorials/go/generics. Old addresses answer with a redirect to the current ones."}
  }
}`

// Module is the blog module.
type Module struct {
	content *content.Module
	tax     *taxonomy.Module
	base    string // the blog's address within a language, "/blog"
	r       module.Renderer
	reg     module.Registrar // settings while serving
}

// New returns the blog module: its posts and authors are entries of c, its tags and categories vocabularies of tax.
// The feed's head is a "pages.page" entry read through c, so the pages module must be in the build (Info.Requires).
func New(c *content.Module, tax *taxonomy.Module, opts ...Option) *Module {
	m := &Module{content: c, tax: tax, base: defaultBase}
	for _, o := range opts {
		o(m)
	}
	return m
}

// Info implements module.Module. Bump Version by hand with a public change: below 1.0 an additive change is a patch
// (0.1.0 → 0.1.1) and a minor bump is breaking, since themes require "^0.Y" (= <0.(Y+1).0).
func (m *Module) Info() module.Info {
	return module.Info{
		Name:        "blog",
		Version:     "0.1.6",
		Description: "Blog: posts, authors, tags and categories, the feed, post, tag, category and author pages, RSS and the latest-posts block",
		Requires: map[string]string{
			"content": ">=0.2.8", "blocks": ">=0.2.6", "pages": ">=0.1.2", "seo": ">=0.1.5", "taxonomy": ">=0.2.0",
		},
	}
}

// postPath is the address of a post within its language: "<base>/<slug>".
func (m *Module) postPath(slug string) string { return m.base + "/" + slug }

// Register implements module.Module.
func (m *Module) Register(r module.Registrar) error {
	if err := checkBase(m.base); err != nil {
		return err
	}
	m.r = r.Renderer()
	m.reg = r
	// Types grouped by module: posts, categories, tags and authors share one group of the Content panel.
	r.PanelGroup(module.PanelGroup{ID: "blog", Label: "Blog", Order: 15})
	if err := m.content.DefineType(content.TypeDef{
		Name: postType, Label: postLabel, Fields: []byte(postSchema), TitleField: "title", Path: m.postPath,
		DescriptionField: "summary", SEO: true, Sort: comparePosts,
	}); err != nil {
		return err
	}
	if err := m.content.DefineType(content.TypeDef{
		Name: authorType, Label: authorLabel, Fields: []byte(authorSchema), TitleField: "title",
		Path: m.authorPath, DescriptionField: "bio", SEO: true, SitemapPath: m.authorSitemapPath, Check: m.checkAuthor,
	}); err != nil {
		return err
	}
	if err := m.defineLatest(m.content.Blocks()); err != nil {
		return err
	}
	for _, p := range []module.Permission{
		{ID: permCreate, Label: "Create posts", Group: "Blog", Defaults: []string{"editor", "author", "site_owner"}},
		{ID: permEdit, Label: "Edit posts", Group: "Blog", Defaults: []string{"editor", "site_owner"}},
		{ID: permEditOwn, Label: "Edit own posts", Group: "Blog", Defaults: []string{"author", "site_owner"}},
		{ID: permPublish, Label: "Publish posts", Group: "Blog", Defaults: []string{"editor", "site_owner"}},
		{ID: permDelete, Label: "Delete posts", Group: "Blog", Defaults: []string{"editor", "site_owner"}},
		{ID: permTermsCreate, Label: "Create tags and categories", Group: "Blog", Defaults: []string{"editor", "author", "site_owner"}},
		{ID: permTermsEdit, Label: "Edit tags and categories", Group: "Blog", Defaults: []string{"editor", "site_owner"}},
		{ID: permTermsPublish, Label: "Publish tags and categories", Group: "Blog", Defaults: []string{"editor", "site_owner"}},
		{ID: permTermsDelete, Label: "Delete tags and categories", Group: "Blog", Defaults: []string{"editor", "site_owner"}},
		{ID: permAuthorsCreate, Label: "Create authors", Group: "Blog", Defaults: []string{"editor", "site_owner"}},
		{ID: permAuthorsEdit, Label: "Edit authors", Group: "Blog", Defaults: []string{"editor", "site_owner"}},
		{ID: permAuthorsPub, Label: "Publish authors", Group: "Blog", Defaults: []string{"editor", "site_owner"}},
		{ID: permAuthorsDelete, Label: "Delete authors", Group: "Blog", Defaults: []string{"editor", "site_owner"}},
	} {
		r.Permission(p)
	}
	r.Collection(module.CollectionDef{
		Type: postType, Label: postLabel, Section: module.SectionContent, Order: 15, Group: "blog", Icon: "newspaper",
		TitleField: "title", DescriptionField: "summary",
		Fields: json.RawMessage(postSchema), Blocks: m.content.BlockSchemas,
		Perms: module.CollectionPerms{
			Create: permCreate, Edit: permEdit, EditOwn: permEditOwn, Publish: permPublish, Delete: permDelete,
		},
		Impl: m.content.Collection(postType),
		Preview: content.Preview(postType, func(w http.ResponseWriter, r *http.Request, s site.Site, e content.Entry) {
			m.renderPost(w, r, s, e, true)
		}),
		Labels: module.CollectionLabels{
			Singular: "blog.post.singular", Plural: "blog.post.plural", New: "blog.post.new", Empty: "blog.post.empty",
			EmptyBody: "blog.post.empty.body",
		},
		Prefill:    m.prefill,
		ListFields: []string{"tags", "author"},
	})
	terms := module.CollectionPerms{
		Create: permTermsCreate, Edit: permTermsEdit, Publish: permTermsPublish, Delete: permTermsDelete,
	}
	if err := m.tax.DefineVocabulary(taxonomy.Vocabulary{
		Name: catVocab, Tree: true, Label: "Categories",
		Labels: module.CollectionLabels{Singular: "blog.category.singular", Plural: "blog.category.plural", New: "blog.category.new"},
		Path:   func(slug string) string { return m.base + "/category/" + slug },
		Mode:   m.categoryMode, Perms: terms, Group: "blog", Icon: "folder-tree", Order: 16,
		Preview: content.Preview(taxonomy.Vocabulary{Name: catVocab}.Type(), m.previewTerm(catVocab)),
	}); err != nil {
		return err
	}
	if err := m.tax.DefineVocabulary(taxonomy.Vocabulary{
		Name: tagVocab, Label: "Tags",
		Labels: module.CollectionLabels{Singular: "blog.tag.singular", Plural: "blog.tag.plural", New: "blog.tag.new"},
		Path:   func(slug string) string { return m.base + "/tag/" + slug },
		Perms:  terms, Group: "blog", Icon: "tag", Order: 17,
		Preview: content.Preview(taxonomy.Vocabulary{Name: tagVocab}.Type(), m.previewTerm(tagVocab)),
	}); err != nil {
		return err
	}
	if err := m.tax.Attach(postType, []byte(postSchema)); err != nil {
		return err
	}
	r.Collection(module.CollectionDef{
		Type: authorType, Label: authorLabel, Section: module.SectionContent, Order: 18, Group: "blog", Icon: "user",
		TitleField: "title", DescriptionField: "bio",
		Fields: json.RawMessage(authorSchema),
		Perms: module.CollectionPerms{
			Create: permAuthorsCreate, Edit: permAuthorsEdit, Publish: permAuthorsPub, Delete: permAuthorsDelete,
		},
		Impl:    m.content.Collection(authorType),
		Preview: content.Preview(authorType, m.previewAuthor),
		Labels: module.CollectionLabels{
			Singular: "blog.author.singular", Plural: "blog.author.plural", New: "blog.author.new", Empty: "blog.author.empty",
			EmptyBody: "blog.author.empty.body",
		},
	})
	r.Settings(module.SettingsGroup{ID: "blog", Label: "Blog", Perm: permSettings, Order: 40, Schema: json.RawMessage(settingsSchema)})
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
	r.PublicRoute(http.MethodGet, m.base, m.serveFeed)
	r.PublicRoute(http.MethodGet, m.base+"/page/{n}", m.serveFeedPage)
	r.PublicRoute(http.MethodGet, m.base+"/rss.xml", m.serveRSS)
	r.PublicRoute(http.MethodGet, m.base+"/{slug}", m.servePost)
	r.PublicRoute(http.MethodGet, m.base+"/tag/{slug}", m.serveTag)
	r.PublicRoute(http.MethodGet, m.base+"/tag/{slug}/page/{n}", m.serveTagPage)
	r.PublicRoute(http.MethodGet, m.base+"/category/*", m.serveCategory)
	r.PublicRoute(http.MethodGet, m.base+"/author/{slug}", m.serveAuthor)
	r.PublicRoute(http.MethodGet, m.base+"/author/{slug}/page/{n}", m.serveAuthorPage)
	return nil
}

// categoryMode is the address mode of the categories on a site (setting blog.categoryPaths); Flat unless set to
// nested.
func (m *Module) categoryMode(ctx context.Context, siteID int64) taxonomy.PathMode {
	if v, _ := m.reg.Setting(ctx, siteID, "blog.categoryPaths").(string); v == string(taxonomy.Nested) {
		return taxonomy.Nested
	}
	return taxonomy.Flat
}

// perPage is the number of posts a page of a list shows on a site (setting blog.perPage, 1–50; 10 unless set).
func (m *Module) perPage(ctx context.Context, siteID int64) int {
	n := 10
	switch v := m.reg.Setting(ctx, siteID, "blog.perPage").(type) {
	case float64:
		n = int(v)
	case int:
		n = v
	case int64:
		n = int(v)
	case json.Number:
		if i, err := v.Int64(); err == nil {
			n = int(i)
		}
	}
	return min(max(n, 1), 50)
}

// prefill is the Posts collection's Prefill: a new post's author is the author whose user is userID on the site,
// when there is one (the first by address when several are: checkAuthor keeps new ones from being more).
func (m *Module) prefill(ctx context.Context, siteID, userID int64) map[string]any {
	st, err := m.reg.Sites().ByID(ctx, siteID)
	if err != nil {
		slog.ErrorContext(ctx, "blog: site for the prefill", "err", err)
		return nil
	}
	// user is shared: every row reads the default-language one, so the rows of that language are enough.
	authors, err := m.content.Collection(authorType).List(ctx, siteID, st.DefaultLocale)
	if err != nil {
		slog.ErrorContext(ctx, "blog: authors for the prefill", "err", err)
		return nil
	}
	for _, a := range authors {
		if a.ID == "" {
			continue
		}
		if u, ok := decodeFields(a.Fields)["user"].(float64); ok && int64(u) == userID {
			return map[string]any{"author": a.DocID}
		}
	}
	return nil
}

// checkAuthor is the authors' content Check (an admin user is at most one author per site): a save of author doc
// whose user is already another author's on the site is refused at /fields/user, naming that author. The user is
// shared, so the default-language rows (drafts included) are the ones to compare with.
func (m *Module) checkAuthor(ctx context.Context, siteID int64, doc string, fields json.RawMessage) []module.FieldError {
	user, ok := decodeFields(fields)["user"].(float64)
	if !ok {
		return nil
	}
	st, err := m.reg.Sites().ByID(ctx, siteID)
	if err != nil {
		slog.ErrorContext(ctx, "blog: site for the author check", "err", err)
		return nil
	}
	authors, err := m.content.Collection(authorType).List(ctx, siteID, st.DefaultLocale)
	if err != nil {
		slog.ErrorContext(ctx, "blog: authors for the author check", "err", err)
		return nil
	}
	for _, a := range authors {
		if a.ID == "" || a.DocID == doc {
			continue
		}
		if u, ok := decodeFields(a.Fields)["user"].(float64); ok && u == user {
			return []module.FieldError{{Pointer: "/fields/user", Message: fmt.Sprintf("this user is already the author %q", cmp.Or(a.Title, decodeFields(a.Fields).str("title")))}}
		}
	}
	return nil
}

// moduleOn reports whether a module is on for site siteID, for seo.Page.ModuleOn: a failed read counts as off.
func (m *Module) moduleOn(ctx context.Context, siteID int64) func(string) bool {
	return func(name string) bool {
		on, err := m.reg.Sites().ModuleOn(ctx, siteID, name)
		return err == nil && on
	}
}
