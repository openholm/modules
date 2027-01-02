// Package content stores typed content entries (fields plus blocks) per site and locale.
package content

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/uptrace/bun"

	"openholm.com/core/events"
	"openholm.com/core/formschema"
	"openholm.com/core/module"
	"openholm.com/core/site"
	"openholm.com/core/theme"
	"openholm.com/modules/blocks"
	"openholm.com/modules/content/migrations"
)

// Stored times are UTC text with nanoseconds, so every write gets a distinct value that
// doubles as the entry version. Rows written before nanoseconds use timeFormatSecs.
const (
	timeFormat     = "2006-01-02T15:04:05.000000000Z"
	timeFormatSecs = "2006-01-02T15:04:05Z"
)

var typeNameRe = regexp.MustCompile(`^[a-z][a-z0-9_]*\.[a-z][a-z0-9_]*$`)

// TypeDef declares a content type.
type TypeDef struct {
	Name string // "<module>.<type>", e.g. "pages.page"
	// Label is the type's name for people, plural ("Pages"), as its admin collection names it; empty: Name.
	Label      string
	Fields     []byte // JSON Schema (draft 2020-12) for the fields object
	TitleField string // field holding the entry title; "title" when empty
	// Path is the type's address rule: the public path of an entry with slug within its language
	// ("/about"); the core adds the language prefix (site.PublicURL). Nil: entries have no address.
	Path func(slug string) string
	// DescriptionField is the field holding the meta description ("description" for pages); with
	// SEO it is what the seo module reads.
	DescriptionField string
	// SEO marks a public type for the seo module: its fields include seo.FieldsFragment and its live,
	// indexable entries are listed in the sitemap. It needs Path.
	SEO bool
	// Sort orders the type's entries in a listing (Module.Listed): negative when a goes before b. Nil: newest
	// publication first.
	Sort func(a, b Entry) int
	// SitemapPath is the address of live entry e in the sitemap, within its language, when it differs from Path
	// (a nested address that needs a lookup); ok false leaves the entry out. Nil: Path(e.Slug).
	SitemapPath func(ctx context.Context, siteID int64, e Entry) (path string, ok bool)
	// AdminPaths are the addresses of entries es (each by its draft Slug, Locale and DocID) within their languages as
	// the admin shows them, in order, where they differ from Path(e.Slug) (a nested address that needs a lookup); ""
	// keeps Path(e.Slug). Called once per admin list, so one lookup serves every row. Nil: Path(e.Slug) for each.
	AdminPaths func(ctx context.Context, siteID int64, es []Entry) []string
	// Check refuses a draft save (Create, Update) of an entry of document doc ("" for a new one) with fields as they
	// would be stored: errors make the save a module.ValidationError (422 invalid_entry), and nothing is stored. It
	// runs after the structural checks (slug, fields an object, blocks). Nil: no check.
	Check func(ctx context.Context, siteID int64, doc string, fields json.RawMessage) []module.FieldError
}

// sitemapPath is the type of TypeDef.SitemapPath.
type sitemapPath = func(ctx context.Context, siteID int64, e Entry) (path string, ok bool)

// adminPaths is the type of TypeDef.AdminPaths.
type adminPaths = func(ctx context.Context, siteID int64, es []Entry) []string

// saveCheck is the type of TypeDef.Check.
type saveCheck = func(ctx context.Context, siteID int64, doc string, fields json.RawMessage) []module.FieldError

// Module is the content module.
type Module struct {
	blocks *blocks.Module
	db     *bun.DB
	stdin  io.Reader
	stdout io.Writer
	now    func() time.Time // clock; tests may replace it

	mu      sync.RWMutex
	types   map[string]*formschema.Schema
	fields  map[string][]byte                   // type -> fields schema as declared (Provided)
	titles  map[string]string                   // type -> title field
	descs   map[string]string                   // type -> description field
	paths   map[string]func(slug string) string // type -> address rule
	sorts   map[string]func(a, b Entry) int     // type -> listing order
	shared  map[string][]string                 // type -> shared fields (x-openholm-shared), sorted
	smaps   map[string]sitemapPath              // type -> TypeDef.SitemapPath
	admins  map[string]adminPaths               // type -> TypeDef.AdminPaths
	checks  map[string]saveCheck                // type -> TypeDef.Check
	advice     []WarningsFunc                      // AddWarnings, in order
	globals    GlobalsFunc                         // SetGlobals; nil: references to global blocks render nothing
	taxListing TaxonomyListingFunc                 // SetTaxonomyListing; nil: no taxonomy filters on listings
	listCache  *listCache                          // bounded in-memory snapshot cache for listing blocks
	seo        []TypeDef                           // types declared with SEO, by name
	sites   *site.Store
	media   module.MediaLookup // resolves media values for pages (MediaOf)
	warned  sync.Map           // entry/version keys of malformed live fields already logged (HiddenFromSearch)
	// supports are the compiled themes' theme.json supports by theme id (Registrar.ThemeSupports, set in Ready):
	// supports.go keeps and warns about what a site's theme does not use.
	supports map[string]*theme.Supports
}

// New returns the content module validating blocks with b.
func New(b *blocks.Module) *Module {
	return &Module{
		blocks: b,
		stdin:  os.Stdin,
		stdout: os.Stdout,
		now:    func() time.Time { return time.Now().UTC() },
		types:  map[string]*formschema.Schema{},
		fields: map[string][]byte{},
		titles: map[string]string{},
		descs:  map[string]string{},
		paths:  map[string]func(string) string{},
		sorts:  map[string]func(a, b Entry) int{},
		shared: map[string][]string{},
		smaps:  map[string]sitemapPath{},
		admins:    map[string]adminPaths{},
		checks:    map[string]saveCheck{},
		listCache: newListCache(),
	}
}

// Info implements module.Module. Bump Version by hand with a public change: below 1.0 an additive change is a patch
// (0.2.0 → 0.2.1) and a minor bump is breaking, since themes require "^0.Y" (= <0.(Y+1).0).
func (m *Module) Info() module.Info {
	return module.Info{Name: "content", Version: "0.2.17", Description: "Documents, drafts, history and translations",
		Requires: map[string]string{"blocks": ">=0.2.16"}}
}

// Register implements module.Module.
func (m *Module) Register(r module.Registrar) error {
	m.db = r.DB()
	m.sites = r.Sites()
	m.media = r.Media()
	r.Migrations(migrations.FS)
	r.LocaleGuard(m.localeGuard)
	r.PageResolver(m.PageLink)
	r.Command("content put", "--host H --file F|- [--force]  create an entry from a JSON file; --force overwrites an existing one", m.putCommand(r))
	m.subscribeListCache(r)
	r.Ready(func() error {
		m.supports = r.ThemeSupports()
		return nil
	})
	return nil
}

// subscribeListCache keeps listCache in step across writes and across copies of Openholm (SubscribeEverywhere when the
// registrar supports it). Priority 900 runs after taxonomy's link indexer (priority 0) and before render cache drops
// (priority 1000).
func (m *Module) subscribeListCache(r module.Registrar) {
	sub := r.Subscribe
	if es, ok := r.(module.EverywhereSubscriber); ok {
		sub = es.SubscribeEverywhere
	}
	const listCachePriority = 900
	dropContent := func(_ context.Context, e events.Event) {
		m.dropListCacheType(e.SiteID, e.Type)
	}
	for _, name := range []string{events.ContentPublished, events.ContentUnpublished, events.ContentTrashed, events.ContentDeleted} {
		sub(name, listCachePriority, dropContent)
	}
	sub(events.CacheDrop, listCachePriority, func(_ context.Context, e events.Event) {
		if strings.HasPrefix(e.Tag, "taxonomy:") || strings.HasPrefix(e.Tag, "type:") {
			m.DropListCache(e.SiteID)
		}
	})
	for _, name := range []string{events.SiteChanged, events.ModuleEnabled, events.ModuleDisabled} {
		sub(name, listCachePriority, func(_ context.Context, e events.Event) {
			m.DropListCache(e.SiteID)
		})
	}
}

// DefineType compiles and registers a content type. Safe to call before or during Register.
func (m *Module) DefineType(d TypeDef) error {
	if !typeNameRe.MatchString(d.Name) {
		return fmt.Errorf("content: invalid type name %q", d.Name)
	}
	s, err := formschema.Compile(d.Name, d.Fields)
	if err != nil {
		return fmt.Errorf("content: schema for %q: %w", d.Name, err)
	}
	shared, err := sharedMarks(d.Fields)
	if err != nil {
		return fmt.Errorf("content: schema for %q: %w", d.Name, err)
	}
	if d.SEO && d.Path == nil {
		return fmt.Errorf("content: type %q: SEO needs a Path", d.Name)
	}
	// A type with an address can be listed by a listing block.
	if d.Path != nil && m.blocks != nil {
		if err := m.blocks.Listable(d.Name); err != nil {
			return fmt.Errorf("content: type %q: %w", d.Name, err)
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if _, dup := m.types[d.Name]; dup {
		return fmt.Errorf("content: type %q already defined", d.Name)
	}
	m.types[d.Name] = s
	m.fields[d.Name] = slices.Clone(d.Fields)
	m.titles[d.Name] = cmp.Or(d.TitleField, "title")
	m.descs[d.Name] = d.DescriptionField
	if d.Path != nil {
		m.paths[d.Name] = d.Path
	}
	if d.Sort != nil {
		m.sorts[d.Name] = d.Sort
	}
	if len(shared) > 0 {
		m.shared[d.Name] = shared
	}
	if d.SitemapPath != nil {
		m.smaps[d.Name] = d.SitemapPath
	}
	if d.AdminPaths != nil {
		m.admins[d.Name] = d.AdminPaths
	}
	if d.Check != nil {
		m.checks[d.Name] = d.Check
	}
	if d.SEO {
		m.seo = append(m.seo, d)
		slices.SortFunc(m.seo, func(a, b TypeDef) int { return cmp.Compare(a.Name, b.Name) })
	}
	return nil
}

// GlobalsFunc gives the blocks global block doc shows on a page in locale on site s: its live blocks in that language
// (else in the default language), nil for none. It tags the render with the document, so a publish of it drops the
// cached pages.
type GlobalsFunc func(ctx context.Context, s site.Site, locale, doc string) []blocks.Block

// SetGlobals sets the source of global blocks the pages' views read (blocks.ViewOptions.Global). One module (globals)
// sets it, before or during Register; a second call panics, as a programming error.
func (m *Module) SetGlobals(f GlobalsFunc) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.globals != nil {
		panic("content: SetGlobals called twice")
	}
	m.globals = f
}

// WarningsFunc gives what the publish checklist should suggest about the draft of entry e of type typ on site s: advice,
// which never stops a publish. The shared fields of e are the default language's.
type WarningsFunc func(ctx context.Context, s site.Site, typ string, e module.Entry) []module.FieldError

// AddWarnings adds f to what an entry read with its blocks (Get, and the answer of every write) warns about; each
// warning is marked as advice. Safe to call before or during Register.
func (m *Module) AddWarnings(f WarningsFunc) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.advice = append(m.advice, f)
}

// adviceOn is what the functions of AddWarnings give for e.
func (m *Module) adviceOn(ctx context.Context, s site.Site, typ string, e module.Entry) []module.FieldError {
	m.mu.RLock()
	fs := slices.Clone(m.advice)
	m.mu.RUnlock()
	var out []module.FieldError
	for _, f := range fs {
		for _, w := range f(ctx, s, typ, e) {
			w.Advice = true
			out = append(out, w)
		}
	}
	return out
}

// HasField reports whether the fields schema of type typ has the top-level property name.
func (m *Module) HasField(typ, name string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s := m.types[typ]
	return s != nil && s.Properties[name] != nil
}

// Provided implements module.Provider: the defined content types by name, each owned by the module named before the
// first "." of the type, with its fields schema.
func (m *Module) Provided() []module.Provided {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []module.Provided
	for _, name := range slices.Sorted(maps.Keys(m.fields)) {
		owner, _, _ := strings.Cut(name, ".")
		out = append(out, module.Provided{Kind: "content-type", Name: name, Label: name, Owner: owner, Schema: json.RawMessage(m.fields[name])})
	}
	return out
}

// SEOTypes lists the types declared with SEO, by name.
func (m *Module) SEOTypes() []TypeDef {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return slices.Clone(m.seo)
}

// Blocks is the blocks module the entries are validated with (its text helpers summarize them).
func (m *Module) Blocks() *blocks.Module { return m.blocks }

// HasPath reports whether type typ is defined with an address rule (Path).
func (m *Module) HasPath(typ string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.paths[typ] != nil
}

// Path is the public path of an entry of type typ with slug, within its language, by the type's rule
// ("/" for the pages home, "/about"); "" for a type without one.
func (m *Module) Path(typ, slug string) string {
	m.mu.RLock()
	f := m.paths[typ]
	m.mu.RUnlock()
	if f == nil {
		return ""
	}
	return f(slug)
}

// SitemapPath is the address of live entry e of type typ in the sitemap, within its language: the type's
// TypeDef.SitemapPath, or Path(e.Slug) without one; ok is false for an entry left out or a type without an address.
func (m *Module) SitemapPath(ctx context.Context, siteID int64, typ string, e Entry) (path string, ok bool) {
	m.mu.RLock()
	hook, rule := m.smaps[typ], m.paths[typ]
	m.mu.RUnlock()
	if hook != nil {
		return hook(ctx, siteID, e)
	}
	if rule == nil {
		return "", false
	}
	return rule(e.Slug), true
}

func (m *Module) schema(typ string) (*formschema.Schema, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.types[typ]
	return s, ok
}
