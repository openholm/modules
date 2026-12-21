package seo

import (
	"encoding/json"

	"openholm.com/core/module"
)

// registerTools adds the MCP tools for the redirects of a site. They need a token with the settings grant; removing
// a redirect is not offered (it stays with a person in the admin).
func registerTools(r module.Registrar) {
	r.MCPTool(module.MCPTool{
		Name: "seo_list_redirects",
		Description: "List the manual redirects of a site: id, from, to, who added it and when. Use it before adding a " +
			"redirect, to see which old addresses already redirect, and to find the id of one to change.",
		Op:    "redirects-list",
		Input: json.RawMessage(`{"type": "object", "properties": {"site": {"type": "integer", "description": "The site id (list_sites)"}}, "required": ["site"]}`),
	})
	r.MCPTool(module.MCPTool{
		Name: "seo_create_redirect",
		Description: "Add a redirect from an old address to a new one; visitors get a 301 at once, so check both addresses first. " +
			"from and to are paths on the site starting with / (with the language prefix when the language is not the " +
			"default, like /uk/old); to may also be an https:// URL. The request's query string is added to the target. " +
			"It refuses (422) an address that a live page answers, one that already redirects, a loop, a chain of two hops " +
			"and a path that belongs to the site itself. Removing a redirect is only possible in the admin.",
		Op: "redirects-create",
		Input: json.RawMessage(`{"type": "object", "properties": {
			"site": {"type": "integer", "description": "The site id (list_sites)"},
			"from": {"type": "string", "description": "The old address: a path starting with /, like /old-page; a query or trailing slash is dropped"},
			"to": {"type": "string", "description": "The new address: a path on the site (/new-page) or an https:// URL"}},
			"required": ["site", "from", "to"]}`),
	})
	r.MCPTool(module.MCPTool{
		Name: "seo_update_redirect",
		Description: "Change the from and to of an existing redirect (its id is in seo_list_redirects); the change is live at once. " +
			"Send both from and to, even when only one changes. The same checks as for a new redirect apply " +
			"(paths starting with /, no live page at from, no loop, one hop).",
		Op: "redirects-put",
		Input: json.RawMessage(`{"type": "object", "properties": {
			"site": {"type": "integer", "description": "The site id (list_sites)"},
			"id": {"type": "integer", "description": "The redirect id (seo_list_redirects)"},
			"from": {"type": "string", "description": "The old address: a path starting with /"},
			"to": {"type": "string", "description": "The new address: a path on the site (/…) or an https:// URL"}},
			"required": ["site", "id", "from", "to"]}`),
	})
}
