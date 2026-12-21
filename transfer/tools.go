package transfer

import (
	"encoding/json"

	"openholm.com/core/module"
)

// commandsToolDescription tells an agent how to write a bundle and run it; it names every member of an entry.
const commandsToolDescription = "Get the curl commands that import a content bundle into a site, start an export of the site and " +
	"download the export. Use it to move content from another CMS: you write the bundle yourself (a zip " +
	"with bundle.json, entries.jsonl and media/, in the format of the openholm.com/modules transfer README: one " +
	"JSON line per entry with key, type, locale, translationOf (the key of the default-language original " +
	"of a translation), slug, source, fields, terms, refs, media and one body of html, markdown or blocks), then run the import command in a shell where OPENHOLM_TOKEN holds your API " +
	"token; it prints {\"run\": id}. Try dryRun first: it reports what would be created or updated and " +
	"writes nothing. The import makes drafts only (publish them yourself or let the owner do it); terms it " +
	"creates are live at once; a redirect from the old address (source) comes when an entry is published, " +
	"not at import. A re-run with the same keys updates the entries whose drafts were not edited since. " +
	"For the download, put the run id of the export in place of RUN once transfer_run says done."

// registerTools adds the MCP tools of imports and exports. They run the module's operations, so they need an owner's
// token with the settings grant. The bundle itself is uploaded by curl, not through MCP: it can be hundreds of MB.
func (m *Module) registerTools() {
	m.r.MCPTool(module.MCPTool{
		Name:        "transfer_commands",
		Description: commandsToolDescription,
		Op:          "transfer-commands",
		Input: json.RawMessage(`{"type": "object", "properties": {
			"site": {"type": "integer", "description": "The site id (list_sites)"},
			"path": {"type": "string", "description": "The bundle zip on the machine that will run curl"},
			"dryRun": {"type": "boolean", "description": "Check and report only; nothing is written"},
			"force": {"type": "boolean", "description": "Overwrite drafts edited since their import"}},
			"required": ["site"]}`),
	})
	m.r.MCPTool(module.MCPTool{
		Name: "transfer_run",
		Description: "Get the status of an import or export run (queued, running, done, failed, stopped) and, once it " +
			"is over, its report: the counts of every entry (created, updated, unchanged, skipped, failed; in a dry " +
			"run would_create and would_update count as created and updated), the new terms, the error of a failed " +
			"run, and the entries with something to tell: skipped or failed ones and those with problems by code " +
			"(key, result, entry id). Entries that went as asked without a problem are left out, so the answer stays " +
			"short for a big bundle; itemsTotal counts every entry and itemsMatching those of the list. all=true " +
			"lists every entry; offset and limit (default 100, at most 1000) page the list. The codes are listed in " +
			"the transfer README of openholm.com/modules. Imported entries are drafts; terms are live; redirects come when " +
			"an entry is published. Runs are kept 30 days.",
		Op: "transfer-run",
		Input: json.RawMessage(`{"type": "object", "properties": {
			"site": {"type": "integer", "description": "The site id (list_sites)"},
			"run": {"type": "integer", "description": "The run id the import or export command printed"},
			"all": {"type": "boolean", "description": "List every entry, not only those with something to tell"},
			"offset": {"type": "integer", "minimum": 0, "description": "Skip this many entries of the list"},
			"limit": {"type": "integer", "minimum": 0, "maximum": 1000, "description": "At most this many entries; default 100"}},
			"required": ["site", "run"]}`),
	})
	m.r.MCPTool(module.MCPTool{
		Name: "transfer_stop",
		Description: "Stop an import or export run. An import stops between two entries and keeps the drafts written " +
			"so far (a later run of the same bundle carries on: keys make it idempotent); a queued run stops before " +
			"it starts; transfer_run then says stopped. An export that is running finishes as done; a run that is over is " +
			"not changed.",
		Op: "transfer-stop",
		Input: json.RawMessage(`{"type": "object", "properties": {
			"site": {"type": "integer", "description": "The site id (list_sites)"},
			"run": {"type": "integer", "description": "The run id"}},
			"required": ["site", "run"]}`),
	})
}
