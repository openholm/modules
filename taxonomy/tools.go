package taxonomy

import (
	"encoding/json"

	"openholm.com/core/module"
)

// registerTools adds the MCP tools over the API: list a vocabulary, turn titles into term ids, move a term.
func (m *Module) registerTools(r module.Registrar) {
	r.MCPTool(module.MCPTool{
		Name: "taxonomy_terms",
		Description: "List the terms of a vocabulary (categories, tags) of a site in tree order, drafts included: each " +
			"term's id (doc, what a terms field stores), title in the language asked for (else the default " +
			"language's), status, parent, depth, place, the path of its ancestors' titles and how many entries use " +
			"it. The vocabulary is the one a terms field names in get_schema (x-openholm-terms.vocabulary). q narrows " +
			"the list to titles containing it, with their ancestors. To set an entry's terms use taxonomy_resolve.",
		Op: "taxonomy-tree",
		Input: json.RawMessage(`{"type": "object", "properties": {
			"site": {"type": "integer", "description": "The site id (list_sites)"},
			"vocab": {"type": "string", "description": "The vocabulary's name, e.g. blog_categories (x-openholm-terms.vocabulary in get_schema)"},
			"locale": {"type": "string", "description": "The language of the titles; defaults to the site's default language"},
			"q": {"type": "string", "description": "Only titles containing this, case ignored, with their ancestors"}},
			"required": ["site", "vocab"]}`),
	})
	r.MCPTool(module.MCPTool{
		Name: "taxonomy_resolve",
		Description: "Turn term titles into term ids for an entry's terms field: put the ids it returns, in that order " +
			"(the first is the main term), into the field with update_draft. Titles match in the entry's language " +
			"(else the default language's), case ignored; in a tree vocabulary a name may be a path of titles " +
			"joined by / (\"Tutorials/Go\"). A title that matches no term creates it (under the path's parent) in " +
			"the site's default language and the entry's: live when you may publish the vocabulary (under a parent: " +
			"and edit it), else a draft that the site hides until someone publishes it. Pass create: the field's " +
			"x-openholm-terms.create in get_schema; with create false a title that matches no term is an error listing " +
			"them (taxonomy.unknown) and nothing is created: pick existing terms (taxonomy_terms). A title that " +
			"matches two terms is an error listing them with their paths and creates nothing: call again with the " +
			"path. A term named twice is returned once. At most 50 names of 10 titles each.",
		Op: "taxonomy-resolve",
		Input: json.RawMessage(`{"type": "object", "properties": {
			"site": {"type": "integer", "description": "The site id (list_sites)"},
			"vocab": {"type": "string", "description": "The vocabulary's name, e.g. blog_tags (x-openholm-terms.vocabulary in get_schema)"},
			"locale": {"type": "string", "description": "The language of the entry; defaults to the site's default language"},
			"names": {"type": "array", "items": {"type": "string"}, "minItems": 1, "maxItems": 50,
				"description": "Titles, or in a tree vocabulary paths like \"Tutorials/Go\""},
			"create": {"type": "boolean", "description": "The field's x-openholm-terms.create (get_schema): whether missing terms are created. Left out: true"}},
			"required": ["site", "vocab", "names"]}`),
	})
	r.MCPTool(module.MCPTool{
		Name: "taxonomy_move",
		Description: "Put a term of a tree vocabulary under another (or at the top level) at a place among its new " +
			"siblings. It is live at once: the tree has no draft, no publish and no history, so it needs the right to " +
			"publish the vocabulary (a token that may publish). A term cannot go under " +
			"itself or its descendants. Ids come from taxonomy_terms or taxonomy_resolve; to change which terms an " +
			"entry has, put taxonomy_resolve ids into its terms field with update_draft instead.",
		Op: "taxonomy-move",
		Input: json.RawMessage(`{"type": "object", "properties": {
			"site": {"type": "integer", "description": "The site id (list_sites)"},
			"vocab": {"type": "string", "description": "The vocabulary's name, e.g. blog_categories"},
			"doc": {"type": "string", "description": "The term to move (its doc id)"},
			"parent": {"type": "string", "description": "The new parent's doc id; empty or left out: the top level"},
			"pos": {"type": "integer", "minimum": -1, "description": "Its place among the new siblings, 0 first; left out: after the placed ones, by title"}},
			"required": ["site", "vocab", "doc"]}`),
	})
}
