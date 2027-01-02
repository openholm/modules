// Package taxonomy is the taxonomy module: vocabularies of terms (flat tags or a tree of categories) that any content
// type picks with a terms field. A vocabulary is declared in a module's code and is a content type of its own,
// "taxonomy.<module>_<name>", whose entries are the terms; the tree (parent, position) lives in taxonomy_tree and
// changes live at once.
package taxonomy

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/uptrace/bun"

	"openholm.com/core/events"
	"openholm.com/core/module"
	"openholm.com/core/site"
	"openholm.com/modules/content"
	"openholm.com/modules/seo"
	"openholm.com/modules/taxonomy/migrations"
)

//go:embed strings/*.json
var stringFiles embed.FS

// typePrefix starts the content type of every vocabulary.
const typePrefix = "taxonomy."

// vocabularyName is "<module>_<name>": the type "taxonomy."+Name passes content's type-name rule.
var vocabularyName = regexp.MustCompile(`^[a-z][a-z0-9]*_[a-z][a-z0-9_]*$`)

var (
	// ErrNotFound: no such vocabulary, or no such term in it outside the trash, or no term at that address.
	ErrNotFound = errors.New("taxonomy: not found")
	// ErrCycle: the move would put a term under itself or under one of its descendants.
	ErrCycle = errors.New("taxonomy: a term cannot go under itself or its descendants")
	// ErrFlat: a term of a flat vocabulary cannot have a parent.
	ErrFlat = errors.New("taxonomy: a flat vocabulary has no parents")
)

// Vocabulary declares a set of terms. A module declares its vocabularies (and the permissions Perms names) before or
// during its own Register.
type Vocabulary struct {
	Name   string // "<module>_<name>", e.g. "blog_categories"; the terms' type is "taxonomy." + Name
	Tree   bool   // terms nest (categories); false: a flat list (tags)
	Label  string // the admin menu item, "Categories"
	Labels module.CollectionLabels
	// Path is the flat address of a term page within its language ("/blog/category/" + slug), the terms' content
	// TypeDef Path; nil: terms have no page and no SEO fields.
	Path func(slug string) string
	// Mode is the address mode the using module serves the term pages in on a site (a setting of its own); nil:
	// Flat. With Mode, Path(slug) must be "<base>/<slug>", base = strings.TrimSuffix(Path(""), "/"): in Nested mode
	// the sitemap address of a term is base + TermPath(…, Nested).
	Mode  func(ctx context.Context, siteID int64) PathMode
	Perms module.CollectionPerms // ids declared by the using module; Publish ends in ".publish"
	Group string                 // the Content panel group of the vocabulary's item (a PanelGroup id, e.g. "blog"); empty: types
	Icon  string                 // the panel icon of the vocabulary's item (module.ItemIcons, e.g. "tag"); empty: the group's
	Order int
	// Preview renders the draft of a term (its Slug and Fields) like its public page: the terms' collection Preview
	// (module.CollectionDef.Preview), served by the using module, which serves the term pages
	// (content.Preview(v.Type(), render) gives one). Nil: the terms have no preview, and the admin offers none.
	Preview func(w http.ResponseWriter, r *http.Request, e module.Entry)
}

// Type is the content type of the vocabulary's terms.
func (v Vocabulary) Type() string { return typePrefix + v.Name }

// Module is the taxonomy module.
type Module struct {
	content *content.Module
	r       module.Registrar // set by Register: collections of later vocabularies, events
	db      *bun.DB
	sites   *site.Store

	mu       sync.RWMutex
	vocabs   map[string]Vocabulary   // by Name
	byType   map[string]string       // term type -> vocabulary Name
	pending  []Vocabulary            // declared before Register, registered as collections by it
	attached map[string][]termsField // type -> the terms fields of a type using them, read once from its schema
	started  bool                    // every module registered (Ready ran): no more vocabularies

	tree  sync.Mutex   // serializes tree writes (Move and the upkeep on content events)
	index sync.Mutex   // serializes link index writes (content events and the reindex command)
	loads atomic.Int64 // vocabulary loads of the reads (open), for the memo's tests

	stdout io.Writer // what commands print
}

// New returns the taxonomy module; its terms are entries of c.
func New(c *content.Module) *Module {
	return &Module{content: c, vocabs: map[string]Vocabulary{}, byType: map[string]string{}, attached: map[string][]termsField{}, stdout: os.Stdout}
}

// Info implements module.Module. Bump Version by hand with a public change: below 1.0 an additive change is a patch
// and a minor bump is breaking.
func (m *Module) Info() module.Info {
	return module.Info{
		Name: "taxonomy", Version: "0.2.1", Description: "Categories, tags and other vocabularies of terms",
		Requires: map[string]string{"content": ">=0.2.8", "seo": ">=0.1.0"},
	}
}

// Register implements module.Module.
func (m *Module) Register(r module.Registrar) error {
	r.Migrations(migrations.FS)
	strs, err := fs.Sub(stringFiles, "strings")
	if err != nil {
		return err
	}
	r.Strings(strs)
	r.Subscribe("content.*", 0, m.onContent)
	r.Command("taxonomy reindex", "[--host H]  rebuild taxonomy_links from content", m.reindexCommand)
	r.API(m.registerAPI)
	r.Ready(m.ready)
	m.registerTools(r)
	m.content.SetTaxonomyListing(m.listingFilters)
	m.mu.Lock()
	m.r, m.db, m.sites = r, r.DB(), r.Sites()
	pending := m.pending
	m.pending = nil
	m.mu.Unlock()
	for _, v := range pending {
		m.collection(r, v)
	}
	return nil
}

// ready runs once every module registered: from now on no vocabulary is defined, so every terms field attached so far
// must name a defined one (the check a field attached before its vocabulary was defined waited for).
func (m *Module) ready() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.started = true
	for _, typ := range slices.Sorted(maps.Keys(m.attached)) {
		if err := m.checkFields(typ, m.attached[typ]); err != nil {
			return err
		}
	}
	return nil
}

// checkFields refuses a terms field of type typ that names an undefined vocabulary. Callers hold m.mu.
func (m *Module) checkFields(typ string, fields []termsField) error {
	for _, f := range fields {
		if _, ok := m.vocabs[f.vocabulary]; !ok {
			return fmt.Errorf("taxonomy: attach %q: field %q names vocabulary %q, which no module defines", typ, f.name, f.vocabulary)
		}
	}
	return nil
}

// DefineVocabulary declares v: its content type and its admin collection. Call it before or during the using
// module's Register (a module using taxonomy requires it, so it registers after it); after the start it is an error.
func (m *Module) DefineVocabulary(v Vocabulary) error {
	switch {
	case !vocabularyName.MatchString(v.Name):
		return fmt.Errorf("taxonomy: vocabulary name %q is not <module>_<name> in lower case", v.Name)
	case v.Label == "":
		return fmt.Errorf("taxonomy: vocabulary %q has no label", v.Name)
	case !strings.HasSuffix(v.Perms.Publish, ".publish"):
		// API tokens are narrowed by this suffix (adminapi.Can): a publish permission named otherwise would let a
		// token that may not publish make terms live.
		return fmt.Errorf("taxonomy: vocabulary %q: publish permission %q does not end in .publish", v.Name, v.Perms.Publish)
	case v.Mode != nil && v.Path == nil:
		return fmt.Errorf("taxonomy: vocabulary %q has a Mode but no Path", v.Name)
	case v.Mode != nil && v.Path("x") != pathBase(v)+"/x":
		// The sitemap's nested address puts TermPath right below the base, so the flat one must be base + "/" + slug.
		return fmt.Errorf("taxonomy: vocabulary %q with a Mode: Path(slug) %q is not <base>/<slug>", v.Name, v.Path("x"))
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.started {
		return fmt.Errorf("taxonomy: vocabulary %q defined after the start: define it during Register", v.Name)
	}
	if _, dup := m.vocabs[v.Name]; dup {
		return fmt.Errorf("taxonomy: vocabulary %q already defined", v.Name)
	}
	def := content.TypeDef{
		Name: v.Type(), Label: v.Label, Fields: []byte(termSchema(v)), TitleField: "title", Path: v.Path,
		DescriptionField: "description", SEO: v.Path != nil,
	}
	if v.Path != nil {
		def.SitemapPath = m.sitemapPath(v)
	}
	if v.Mode != nil {
		def.AdminPaths = m.adminPaths(v)
	}
	if err := m.content.DefineType(def); err != nil {
		return fmt.Errorf("taxonomy: vocabulary %q: %w", v.Name, err)
	}
	m.vocabs[v.Name] = v
	m.byType[v.Type()] = v.Name
	if m.r == nil {
		m.pending = append(m.pending, v)
		return nil
	}
	m.collection(m.r, v)
	return nil
}

// collection registers the admin collection of v.
func (m *Module) collection(r module.Registrar, v Vocabulary) {
	r.Collection(module.CollectionDef{
		Type: v.Type(), Label: v.Label, Section: module.SectionContent, Order: v.Order,
		Route: "/t/" + v.Type(), Group: v.Group, Icon: v.Icon, Kind: "taxonomy",
		TitleField: "title", DescriptionField: "description",
		Fields: json.RawMessage(termSchema(v)), Impl: m.content.Collection(v.Type()),
		Perms: v.Perms, Labels: v.Labels, Preview: v.Preview,
	})
}

// termSchema is the fields schema of the terms of v: a title, a plain description and, with term pages, the SEO
// fields. Parent and position are not fields: they live in taxonomy_tree.
func termSchema(v Vocabulary) string {
	seoProp := ""
	if v.Path != nil {
		seoProp = ",\n    " + seo.FieldsProperty
	}
	return `{
  "type": "object",
  "additionalProperties": false,
  "required": ["title"],
  "properties": {
    "title": {"type": "string", "title": "Title", "x-openholm-label": "taxonomy.field.title", "minLength": 1, "maxLength": 200},
    "description": {"type": "string", "title": "Description", "x-openholm-label": "taxonomy.field.description", "maxLength": 2000, "x-openholm-always": true}` + seoProp + `
  }
}`
}

// Attach declares that entries of typ have terms fields (Field) in their fields schema; the link index reads them.
// typ must be a content type (its entries are read through content's collection of it). A field must name a defined
// vocabulary: one defined later in the start is checked once every module registered (the start fails then), and
// after the start the check is at once.
func (m *Module) Attach(typ string, schema []byte) error {
	if !json.Valid(schema) {
		return fmt.Errorf("taxonomy: attach %q: the schema is not JSON", typ)
	}
	fields := termsFields(schema)
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, dup := m.attached[typ]; dup {
		return fmt.Errorf("taxonomy: type %q already attached", typ)
	}
	if m.started {
		if err := m.checkFields(typ, fields); err != nil {
			return err
		}
	}
	m.attached[typ] = fields
	return nil
}

// fieldsOf returns the terms fields of attached type typ.
func (m *Module) fieldsOf(typ string) ([]termsField, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	f, ok := m.attached[typ]
	return f, ok
}

// attachedTypes returns the attached types, sorted, with a field of vocabulary vocab ("" = any).
func (m *Module) attachedTypes(vocab string) []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []string
	for typ, fields := range m.attached {
		if vocab == "" || slices.ContainsFunc(fields, func(f termsField) bool { return f.vocabulary == vocab }) {
			out = append(out, typ)
		}
	}
	slices.Sort(out)
	return out
}

// vocabulary returns the vocabulary named name.
func (m *Module) vocabulary(name string) (Vocabulary, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	v, ok := m.vocabs[name]
	return v, ok
}

// vocabularyOf returns the vocabulary whose terms are entries of type typ.
func (m *Module) vocabularyOf(typ string) (Vocabulary, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	name, ok := m.byType[typ]
	if !ok {
		return Vocabulary{}, false
	}
	return m.vocabs[name], true
}

// dropCache asks the render cache to drop the pages that show the tree of vocab.
func (m *Module) dropCache(ctx context.Context, siteID int64, vocab string) {
	m.content.DropListCache(siteID)
	if m.r != nil {
		m.r.Publish(ctx, events.Event{Name: events.CacheDrop, SiteID: siteID, Tag: "taxonomy:" + vocab})
	}
}
