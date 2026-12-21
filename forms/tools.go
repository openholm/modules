package forms

import (
	"encoding/json"

	"openholm.com/core/module"
)

// registerTools adds the MCP tools for form setup. They need a token with the settings grant. The Inbox, deleting a
// form, the test send and the names picker are not offered, and notifyEmails and telegramChatId are left out of the
// documented arguments: forms-update refuses a token that changes them (notifyGuard).
func registerTools(r module.Registrar) {
	const site = `"site": {"type": "integer", "description": "The site id (list_sites)"}`
	r.MCPTool(module.MCPTool{
		Name: "forms_list",
		Description: "List the forms of a site: id, name, how many fields, their labels, message counts, the pages that use each form " +
			"and who is notified. Use it to find a form id. It does not return messages: the Inbox is only in the admin.",
		Op:    "forms-list",
		Input: json.RawMessage(`{"type": "object", "properties": {` + site + `}, "required": ["site"]}`),
	})
	r.MCPTool(module.MCPTool{
		Name: "forms_get",
		Description: "Read one form with everything forms_update needs: name, fields, texts by language, notifyEmails, " +
			"telegramChatId and the version. lockedKeys are field keys that already appear in a message: do not rename or remove those fields (see forms_update).",
		Op: "forms-get",
		Input: json.RawMessage(`{"type": "object", "properties": {` + site + `,
			"id": {"type": "integer", "description": "The form id (forms_list)"}}, "required": ["site", "id"]}`),
	})
	r.MCPTool(module.MCPTool{
		Name: "forms_create",
		Description: "Add a form that starts from a preset: contact (name, e-mail, message), order or blank (no fields). " +
			"The new form notifies nobody: a person adds the recipients (e-mail addresses, Telegram chat) in the admin. " +
			"Shape its fields and texts afterwards with forms_update. A form shows on a page only through a form block of that page. The new form is live at once: a form " +
			"block that shows it takes messages. Deleting a form is only possible in the admin.",
		Op: "forms-create",
		Input: json.RawMessage(`{"type": "object", "properties": {` + site + `,
			"name": {"type": "string", "description": "1-80 characters, unique on the site"},
			"preset": {"type": "string", "enum": ["contact", "order", "blank"], "description": "The fields the form starts with"}},
			"required": ["site", "name", "preset"]}`),
	})
	r.MCPTool(module.MCPTool{
		Name: "forms_update",
		Description: "Save a form: send the whole form (name, fields, texts) with the version you read in forms_get, not a part " +
			"of it; fields and texts are replaced as given. A stale version answers 409 conflict: read the form again. At most 30 " +
			"fields. A form shown on a page changes for visitors the moment you save: there is no draft; only when the person " +
			"asked for the change. A key listed in lockedKeys of forms_get already appears in messages: keep that field with the same key. Old messages keep that key, so a field you rename, or remove and add back under another key, is a different field to them. The server refuses a locked rename only when the field carries prevKey, which forms_get does not return, so it will not stop you. notifyEmails and telegramChatId can " +
			"only be changed in the admin: leave them out and the stored ones are kept; sending a different value is refused " +
			"with 403 token_forbidden.",
		Op: "forms-update",
		Input: json.RawMessage(`{"type": "object", "properties": {` + site + `,
			"id": {"type": "integer", "description": "The form id (forms_list)"},
			"version": {"type": "string", "description": "The version from forms_get"},
			"name": {"type": "string", "description": "1-80 characters, unique on the site"},
			"fields": {"type": "array", "items": {"type": "object"}, "description": "At most 30, in the form's order, as forms_get returns them"},
			"texts": {"type": "object", "description": "Button and success words by language code, as forms_get returns them"}},
			"required": ["site", "id", "version", "name", "fields", "texts"]}`),
	})
}
