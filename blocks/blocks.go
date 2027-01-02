// Package blocks is the content-block module: block definitions, validation and default templates.
package blocks

import (
	"cmp"
	"context"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"
	"golang.org/x/text/language"
	"golang.org/x/text/message"
	"openholm.com/core/formschema"
	"openholm.com/core/module"
	"openholm.com/core/theme"
)

//go:embed templates/*.html
var templateFiles embed.FS

//go:embed i18n/*.json
var i18nFiles embed.FS

var (
	anchorRe = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	typeRe   = regexp.MustCompile(`^[a-z][a-z0-9_-]*$`)
	idRe     = regexp.MustCompile(`^[a-z0-9]{6,32}$`)
)

// NewID returns a fresh block id: 10 lowercase hex characters from crypto/rand.
func NewID() string {
	var b [5]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("blocks: crypto/rand: " + err.Error())
	}
	return hex.EncodeToString(b[:])
}

// GlobalType is the block type that places a global block (a set of blocks stored once per site) in an entry: data
// {"doc": "<document id>"}. Views puts the global block's blocks in its place through ViewOptions.Global; the
// globals module defines the type.
const GlobalType = "global"

// Block is one stored content block.
type Block struct {
	ID     string          `json:"id,omitempty"` // stable within an entry; ^[a-z0-9]{6,32}$
	Type   string          `json:"type"`
	Anchor string          `json:"anchor,omitempty"` // ^[a-z0-9]+(-[a-z0-9]+)*$
	Data   json.RawMessage `json:"data"`
	// Themes are texts for one theme, shown instead of those of Data (ThemeTexts). Decoded from null it is empty, not
	// nil: a write tells "remove them" from a block sent without the key.
	Themes Themes `json:"themes,omitempty"`
}

// Def declares a block type.
type Def struct {
	Type   string // ^[a-z][a-z0-9_-]*$
	Label  string // human name for editors ("Paragraph"); the type when empty
	Schema []byte // JSON Schema (draft 2020-12) for Data
	// Icon names the block's icon on its card and in the editor's "/" menu, one of module.BlockIcons; Group its
	// group in that menu, one of module.BlockGroups. Empty: the generic icon, the Sections group.
	Icon, Group string
	// Owner is the module that defines the type on its own behalf ("forms"); empty for the blocks module's own types.
	// The catalog lists the type under it (Provided).
	Owner string
	// Kind marks a block the core treats apart (module.BlockSchema.Kind): module.BlockKindGlobal for the reference to
	// a global block, which no theme's supports leave out. Empty: an ordinary block.
	Kind string
	// Prepare turns the block's data into what its template sees (.Data), with the request's context (ViewOptions.Ctx:
	// module.RequestFrom, rendercache.NoStore, module.Text) and the count of the render (Seq, FirstOnPage); nil = the
	// data as stored. An error fails the page. A theme block's comes from the theme (ThemeRegistrar.PrepareBlock).
	Prepare func(ctx context.Context, data map[string]any) (map[string]any, error)

	text []string // properties holding text, in schema order (textProps)
	// themeText are the properties that take a text for a theme, sorted.
	themeText []string
	// theme is the theme that declares the type; "" for a module block. themeName is its name, for people.
	theme, themeName string
}

// Module is the blocks module.
type Module struct {
	schemas   map[string]*formschema.Schema
	defs      map[string]Def
	listTypes []string // the types a listing may show, sorted (Listable)

	oldTypes  map[string]deprecation            // deprecated type → its replacement
	oldFields map[string]map[string]deprecation // type → deprecated data field → its replacement
	depErrs   []error                           // misuse of DeprecatedType/DeprecatedField, reported at start
	logged    sync.Map                          // deprecated names logged, per site
	warned    sync.Map                          // unavailable theme blocks logged, per theme and type
	// supports are the compiled themes' theme.json supports (Registrar.ThemeSupports), by theme id; a theme missing
	// here or nil renders every module block. Set in Ready, read-only after.
	supports map[string]*theme.Supports
}

// New returns the module with the M1 block set defined.
func New() *Module {
	m := &Module{schemas: map[string]*formschema.Schema{}, defs: map[string]Def{}}
	for _, d := range defaultDefs() {
		if err := m.Define(d); err != nil {
			panic("blocks: bad built-in definition: " + err.Error())
		}
	}
	return m
}

// Info implements module.Module. Bump Version by hand with a public change: below 1.0 an additive change is a patch
// (0.2.0 → 0.2.1) and a minor bump is breaking, since themes require "^0.Y" (= <0.(Y+1).0).
func (m *Module) Info() module.Info {
	return module.Info{Name: "blocks", Version: "0.2.16", Description: "Blocks for page content"}
}

// Register implements module.Module.
func (m *Module) Register(r module.Registrar) error {
	sub, err := fs.Sub(templateFiles, "templates")
	if err != nil {
		return err
	}
	pub, err := fs.Sub(i18nFiles, "i18n")
	if err != nil {
		return err
	}
	r.PublicStrings(pub)
	r.ThemeFuncs(renderFuncs)
	r.TemplateFuncs(m.textFuncs())
	r.Templates(sub)
	// Once every theme is loaded: their blocks join the module's, then the deprecated names are checked.
	r.Ready(func() error {
		if err := m.DefineThemes(r.ThemeBlocks()); err != nil {
			return err
		}
		m.supports = r.ThemeSupports()
		return m.checkDeprecations()
	})
	// The default templates' presets, with the specs of the default theme's (a theme naming one replaces it).
	r.Preset("content", "fit 1200x webp q80")
	r.Preset("card", "fill 800x500 webp q80")
	r.Preset("thumb", "fit 600x webp q75")
	return nil
}

// Listable adds a content type to those a listing block may show: the content module calls it for every type with
// an address. The listing block is defined with the first one; call it before the app serves.
func (m *Module) Listable(typ string) error {
	if slices.Contains(m.listTypes, typ) {
		return nil
	}
	types := append(slices.Clone(m.listTypes), typ)
	slices.Sort(types)
	prev, had := m.defs[listingType]
	if had && len(m.listTypes) == 0 {
		return fmt.Errorf("blocks: type %q already defined", listingType)
	}
	prevSchema := m.schemas[listingType]
	delete(m.defs, listingType)
	delete(m.schemas, listingType)
	if err := m.Define(Def{Type: listingType, Label: "Listing", Icon: "list-ordered", Schema: listingSchema(types)}); err != nil {
		if had {
			m.defs[listingType], m.schemas[listingType] = prev, prevSchema
		}
		return err
	}
	m.listTypes = types
	return nil
}

// Define compiles and registers a block type.
func (m *Module) Define(d Def) error {
	if !typeRe.MatchString(d.Type) {
		return fmt.Errorf("blocks: invalid type name %q", d.Type)
	}
	if _, dup := m.schemas[d.Type]; dup {
		return fmt.Errorf("blocks: type %q already defined", d.Type)
	}
	if d.Icon != "" && !slices.Contains(module.BlockIcons, d.Icon) {
		return fmt.Errorf("blocks: block %q: unknown icon %q", d.Type, d.Icon)
	}
	if d.Group != "" && !slices.Contains(module.BlockGroups, d.Group) {
		return fmt.Errorf("blocks: block %q: unknown group %q", d.Type, d.Group)
	}
	s, err := formschema.Compile(d.Type, d.Schema)
	if err != nil {
		return fmt.Errorf("blocks: schema for %q: %w", d.Type, err)
	}
	if d.Label == "" {
		d.Label = d.Type
	}
	d.text = textProps(d.Schema)
	d.themeText = themeTextProps(d.Schema)
	m.schemas[d.Type] = s
	m.defs[d.Type] = d
	return nil
}

// Provided implements module.Provider: the module block types (no theme's, which come from the theme) with the
// module that defined each, by name.
func (m *Module) Provided() []module.Provided {
	var out []module.Provided
	for _, t := range slices.Sorted(maps.Keys(m.defs)) {
		d := m.defs[t]
		if d.theme != "" {
			continue
		}
		out = append(out, module.Provided{Kind: "block", Name: d.Type, Label: d.Label, Owner: cmp.Or(d.Owner, "blocks"), Schema: json.RawMessage(d.Schema)})
	}
	return out
}

// Schemas returns the module block types (no theme's) with their labels and data schemas; see SchemasFor.
func (m *Module) Schemas() map[string]module.BlockSchema { return m.SchemasFor("") }

// Known reports whether t is a defined block type, of the module or of any compiled theme.
func (m *Module) Known(t string) bool {
	_, ok := m.schemas[t]
	return ok
}

// Check validates one block and returns the problems as pointers relative to the block
// ("/id", "/anchor", "/data/title"). The id is checked for every type; an undefined type has
// no other problems: callers keep such blocks as they are. A block of any compiled theme is checked against its
// own schema; deprecated names are read as their replacements.
func (m *Module) Check(b Block) []module.FieldError {
	b = m.canonical(b)
	var errs []module.FieldError
	if b.ID != "" && !idRe.MatchString(b.ID) {
		errs = append(errs, module.FieldError{Pointer: "/id", Message: fmt.Sprintf("invalid id %q", b.ID)})
	}
	schema, ok := m.schemas[b.Type]
	if !ok {
		return errs
	}
	if b.Anchor != "" && !anchorRe.MatchString(b.Anchor) {
		errs = append(errs, module.FieldError{Pointer: "/anchor", Message: fmt.Sprintf("invalid anchor %q", b.Anchor)})
	}
	if len(b.Data) == 0 {
		return append(errs, module.FieldError{Pointer: "/data", Message: "data is required"})
	}
	var data any
	if err := json.Unmarshal(b.Data, &data); err != nil {
		return append(errs, module.FieldError{Pointer: "/data", Message: "data is not valid JSON"})
	}
	return append(errs, PointerErrors(schema.Validate(data), schema.Schema, "/data")...)
}

// PointerErrors turns a jsonschema validation error into one FieldError per violation,
// each pointer being prefix plus the location inside the validated value. The library's own flat output names a
// violation behind a $ref "validation failed" and drops what failed, so the error tree is walked here: the wrappers
// (schema, $ref, group) are skipped and every other node becomes a message a person reads (a publish sheet, a
// failure e-mail, an agent): the field's title from schema, the validated value's (its key without a title or without
// schema), then what to do — "Tags: add at least one", "Title: at most 80 characters".
func PointerErrors(err error, schema *jsonschema.Schema, prefix string) []module.FieldError {
	if err == nil {
		return nil
	}
	var ve *jsonschema.ValidationError
	if !errors.As(err, &ve) {
		return []module.FieldError{{Pointer: prefix, Message: oneLine(err.Error())}}
	}
	var out []module.FieldError
	var walk func(e *jsonschema.ValidationError)
	walk = func(e *jsonschema.ValidationError) {
		switch k := e.ErrorKind.(type) {
		case *kind.Schema, *kind.Reference, *kind.Group:
		case *kind.Required:
			// The object misses keys: each is named by its own title, at the object's pointer.
			at := schemaAt(schema, e.InstanceLocation)
			for _, key := range k.Missing {
				out = append(out, module.FieldError{Pointer: prefix + jsonPointer(e.InstanceLocation),
					Message: labelOf(propertyOf(at, key), key) + ": required"})
			}
		default:
			key := ""
			if n := len(e.InstanceLocation); n > 0 {
				key = e.InstanceLocation[n-1]
			}
			msg := wording(e.ErrorKind)
			if label := labelOf(schemaAt(schema, e.InstanceLocation), key); label != "" {
				msg = label + ": " + msg
			}
			out = append(out, module.FieldError{Pointer: prefix + jsonPointer(e.InstanceLocation), Message: oneLine(msg)})
		}
		for _, c := range e.Causes {
			walk(c)
		}
	}
	walk(ve)
	if len(out) == 0 {
		out = []module.FieldError{{Pointer: prefix, Message: oneLine(ve.Error())}}
	}
	return out
}

// wording says what a violation asks for; a kind without its own words keeps the library's.
func wording(k jsonschema.ErrorKind) string {
	switch k := k.(type) {
	case *kind.MinItems:
		if k.Want == 1 {
			return "add at least one"
		}
		return fmt.Sprintf("add at least %d", k.Want)
	case *kind.MaxItems:
		return fmt.Sprintf("at most %d", k.Want)
	case *kind.MinLength:
		if k.Want == 1 {
			return "required"
		}
		return fmt.Sprintf("at least %d characters", k.Want)
	case *kind.MaxLength:
		return fmt.Sprintf("at most %d characters", k.Want)
	case *kind.Minimum:
		return "at least " + k.Want.RatString()
	case *kind.Maximum:
		return "at most " + k.Want.RatString()
	case *kind.Pattern, *kind.Format:
		return "wrong format"
	case *kind.Enum, *kind.Const:
		return "not one of the allowed values"
	case *kind.Type:
		return "wrong kind of value"
	}
	return k.LocalizedString(schemaPrinter)
}

// labelOf names a field as the admin's form does (forms/fields.tsx Node): its schema's title, "Text" for inline text
// (spans), else its key in words ("createdAt" → "Created at", "href" → "Link"); "" for the validated value itself
// and for an array item, whose own fields name themselves.
func labelOf(s *jsonschema.Schema, key string) string {
	if s = deref(s); s != nil && s.Title != "" {
		return s.Title
	}
	if _, err := strconv.Atoi(key); err == nil || key == "" {
		return ""
	}
	if key == "spans" {
		return "Text"
	}
	return humanize(key)
}

// humanize is the admin's humanize (forms/fields.tsx): camelCase and snake_case split into words, the first upper.
func humanize(name string) string {
	if name == "href" {
		return "Link"
	}
	words := camelGap.ReplaceAllString(name, "$1 $2")
	words = strings.ToLower(strings.TrimSpace(strings.NewReplacer("_", " ", "-", " ").Replace(words)))
	words = strings.Join(strings.Fields(words), " ")
	if words == "" {
		return ""
	}
	return strings.ToUpper(words[:1]) + words[1:]
}

var camelGap = regexp.MustCompile(`([a-z0-9])([A-Z])`)

// schemaAt follows tokens (an instance location) down schema through properties and array items; nil when lost.
func schemaAt(schema *jsonschema.Schema, tokens []string) *jsonschema.Schema {
	s := schema
	for _, tok := range tokens {
		s = deref(s)
		if s == nil {
			return nil
		}
		if p, ok := s.Properties[tok]; ok {
			s = p
			continue
		}
		i, err := strconv.Atoi(tok)
		if err != nil {
			return nil
		}
		switch {
		case i < len(s.PrefixItems):
			s = s.PrefixItems[i]
		case s.Items2020 != nil:
			s = s.Items2020
		default:
			if one, ok := s.Items.(*jsonschema.Schema); ok {
				s = one
			} else {
				return nil
			}
		}
	}
	return s
}

// propertyOf is the schema of an object schema's property key; nil when there is none.
func propertyOf(s *jsonschema.Schema, key string) *jsonschema.Schema {
	if s = deref(s); s == nil {
		return nil
	}
	return s.Properties[key]
}

// deref follows $ref to the schema that holds the keywords.
func deref(s *jsonschema.Schema) *jsonschema.Schema {
	for i := 0; s != nil && s.Ref != nil && i < 32; i++ {
		s = s.Ref
	}
	return s
}

// schemaPrinter words the schema violations, in English as the library does.
var schemaPrinter = message.NewPrinter(language.English)

// jsonPointer joins the tokens of an instance location into a JSON pointer ("~" and "/" escaped).
func jsonPointer(tokens []string) string {
	var sb strings.Builder
	for _, tok := range tokens {
		sb.WriteByte('/')
		sb.WriteString(strings.NewReplacer("~", "~0", "/", "~1").Replace(tok))
	}
	return sb.String()
}

// Validate checks every block and reports all problems in one error. theme is unused: type names are unique
// build-wide, so a block of any compiled theme validates against its own schema whatever the site's theme
// (Unavailable tells the ones it lacks apart); an unknown type is a problem. Deprecated names are read as their
// replacements.
func (m *Module) Validate(theme string, bs []Block) error {
	var problems []string
	for i, b := range bs {
		b = m.canonical(b)
		add := func(msg string) {
			problems = append(problems, fmt.Sprintf("block %d (%s): %s", i, b.Type, msg))
		}
		if b.ID != "" && !idRe.MatchString(b.ID) {
			add(fmt.Sprintf("invalid id %q", b.ID))
		}
		schema, ok := m.schemas[b.Type]
		if !ok {
			add("unknown block type")
			continue
		}
		for _, e := range m.CheckThemes(b) {
			add(e.Pointer + ": " + e.Message)
		}
		if b.Anchor != "" && !anchorRe.MatchString(b.Anchor) {
			add(fmt.Sprintf("invalid anchor %q", b.Anchor))
		}
		var data any
		if len(b.Data) == 0 {
			add("data is required")
			continue
		}
		if err := json.Unmarshal(b.Data, &data); err != nil {
			add("data is not valid JSON: " + err.Error())
			continue
		}
		if err := schema.Validate(data); err != nil {
			add(oneLine(err.Error()))
		}
	}
	if len(problems) == 0 {
		return nil
	}
	return errors.New(strings.Join(problems, "\n"))
}

func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
