// Package globals is the globals module: global blocks, sets of blocks stored once per site that pages show through a
// block of type global ({"doc": "<document id>"}). A global block is an entry of the content type globals.block with
// drafts, history, trash and languages; a page shows its live blocks in the page's language (else the default
// language's), so publishing it changes every page that shows it. globals_uses keeps which entries show which global
// block, for the admin's counts and the refusal to trash one in use.
package globals

import (
	"embed"
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"sync"

	"github.com/uptrace/bun"

	"openholm.com/core/module"
	"openholm.com/core/site"
	"openholm.com/modules/blocks"
	"openholm.com/modules/content"
	"openholm.com/modules/globals/migrations"
)

//go:embed strings/*.json
var stringFiles embed.FS

// TypeName is the content type of the global blocks.
const TypeName = "globals.block"

// typeLabel names the type for people.
const typeLabel = "Global blocks"

// Permission ids guarding the global blocks.
const (
	permCreate  = "globals.create"
	permEdit    = "globals.edit"
	permPublish = "globals.publish"
	permDelete  = "globals.delete"
)

// fieldsSchema: a global block has a name and blocks.
const fieldsSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["title"],
  "properties": {
    "title": {"type": "string", "title": "Name", "x-openholm-label": "globals.field.title", "minLength": 1, "maxLength": 200}
  }
}`

// refSchema is the data of the block that places a global block.
const refSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["doc"],
  "properties": {
    "doc": {"type": "string", "title": "Global block", "minLength": 1, "maxLength": 64}
  }
}`

// Module is the globals module.
type Module struct {
	content *content.Module
	r       module.Registrar
	db      *bun.DB
	sites   *site.Store
	stdout  io.Writer
	index   sync.Mutex // orders the uses index writes inside one copy of Openholm
}

// New returns the globals module; its global blocks are entries of c, its reference block a block of c's blocks
// module.
func New(c *content.Module) *Module { return &Module{content: c, stdout: os.Stdout} }

// Info implements module.Module. Bump Version by hand with a public change: below 1.0 an additive change is a patch
// and a minor bump is breaking.
func (m *Module) Info() module.Info {
	return module.Info{
		Name: "globals", Version: "0.1.0", Description: "Global blocks: sets of blocks stored once per site that pages show",
		Requires: map[string]string{"content": ">=0.2.14", "blocks": ">=0.2.13"},
	}
}

// Register implements module.Module.
func (m *Module) Register(r module.Registrar) error {
	m.r, m.db, m.sites = r, r.DB(), r.Sites()
	if err := m.content.DefineType(content.TypeDef{
		Name: TypeName, Label: typeLabel, Fields: []byte(fieldsSchema), TitleField: "title",
	}); err != nil {
		return err
	}
	if err := m.content.Blocks().Define(blocks.Def{
		Type: blocks.GlobalType, Label: "Global block", Owner: "globals", Kind: module.BlockKindGlobal, Icon: "box",
		Schema: []byte(refSchema),
	}); err != nil {
		return err
	}
	for _, p := range []module.Permission{
		{ID: permCreate, Label: "Create global blocks", Group: "Global blocks", Defaults: []string{"editor", "site_owner"}},
		{ID: permEdit, Label: "Edit global blocks", Group: "Global blocks", Defaults: []string{"editor", "site_owner"}},
		{ID: permPublish, Label: "Publish global blocks", Group: "Global blocks", Defaults: []string{"editor", "site_owner"}},
		{ID: permDelete, Label: "Delete global blocks", Group: "Global blocks", Defaults: []string{"editor", "site_owner"}},
	} {
		r.Permission(p)
	}
	r.Collection(module.CollectionDef{
		Type: TypeName, Label: typeLabel, Section: module.SectionContent, Order: 12, Icon: "box", Kind: "global",
		TitleField: "title", Fields: json.RawMessage(fieldsSchema), Blocks: m.blockSchemas,
		Perms: module.CollectionPerms{Create: permCreate, Edit: permEdit, Publish: permPublish, Delete: permDelete},
		Impl:  m.Collection(),
		Labels: module.CollectionLabels{
			Singular: "globals.singular", Plural: "globals.plural", New: "globals.new", Empty: "globals.empty",
			EmptyBody: "globals.empty.body",
		},
	})
	strs, err := fs.Sub(stringFiles, "strings")
	if err != nil {
		return err
	}
	r.Strings(strs)
	r.Migrations(migrations.FS)
	r.Subscribe("content.*", 0, m.onContent)
	r.Command("globals reindex", "[--host H]  rebuild globals_uses from content", m.reindexCommand)
	r.API(m.registerAPI)
	m.content.SetGlobals(m.liveBlocks)
	m.content.AddWarnings(m.warnings)
	return nil
}

// blockSchemas are the blocks a global block may hold on a site with theme: every block of the site but the
// reference to a global block.
func (m *Module) blockSchemas(theme string) map[string]module.BlockSchema {
	bs := m.content.BlockSchemas(theme)
	delete(bs, blocks.GlobalType)
	return bs
}

// Collection is the admin collection of the global blocks: the content collection of the type that refuses a
// reference to a global block inside one and a trash of one that entries use.
func (m *Module) Collection() module.Collection {
	return guarded{Collection: m.content.Collection(TypeName), m: m}
}
