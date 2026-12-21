package sections

import (
	"context"
	"strconv"
	"strings"

	"openholm.com/core/media"
	"openholm.com/modules/blocks"
)

// defaultProjects is how many projects a block shows without a limit.
const defaultProjects = 3

// action is blocks.ActionSchema (a label and a link) under its own title and help.
func action(title, help string) string {
	return `{"title": ` + strconv.Quote(title) + `, "description": ` + strconv.Quote(help) + `,` +
		strings.TrimPrefix(strings.TrimSpace(blocks.ActionSchema), "{")
}

// Fields shared by the sections. The limits and the text marks are those of the module blocks the sections stand for.
const (
	titleField = `"title": {"type": "string", "title": "Title", "minLength": 1, "maxLength": 200, "x-openholm-text": true}`
	leadField  = `"lead": {"type": "string", "title": "Lead", "description": "One or two sentences under the title", "maxLength": 300, "x-openholm-text": true}`
	// openingLead is the lead of a page's opening section.
	openingLead = `"lead": {"type": "string", "title": "Lead", "description": "One or two sentences under the title", "maxLength": 600, "x-openholm-text": true}`
	fileField   = `"file": {"type": "string", "title": "File name", "description": "A file name some themes show as the section's tab: services.toml", "maxLength": 36, "pattern": "^[a-z0-9][a-z0-9-]{0,29}\\.[a-z]{1,5}$"}`
	spansDef    = `"$defs": {"spans": ` + blocks.SpansSchema + `}`
)

// paragraphs is a list of 1 to max paragraphs of rich text.
func paragraphs(title string, max int) string {
	return `{"type": "array", "title": ` + strconv.Quote(title) + `, "minItems": 1, "maxItems": ` + strconv.Itoa(max) + `, "items": {
      "type": "object", "additionalProperties": false, "required": ["spans"],
      "properties": {"spans": {"$ref": "#/$defs/spans"}}}}`
}

// projectLimit is the number of projects a section shows, at most max.
func projectLimit(max int) string {
	return `"limit": {"type": "integer", "title": "Number of projects", "minimum": 1, "maximum": ` + strconv.Itoa(max) + `, "default": ` + strconv.Itoa(defaultProjects) + `}`
}

// object is a section's schema: an object of props with the required ones, and the shared rich-text definition.
func object(required, props string, defs ...string) string {
	out := `{"type": "object", "additionalProperties": false, "required": [` + required + `], "properties": {` + props + `}`
	for _, d := range defs {
		out += ", " + d
	}
	return out + "}"
}

var linkField = `"link": ` + action("Link", "Shown beside the title: All projects")

// sectionSchemas are the data schemas of the module's types.
var sectionSchemas = map[string]string{
	// The opening of a home page: what the site is, two buttons and the first projects.
	"showcase": object(`"title"`, `
    "eyebrow": {"type": "string", "title": "Line above the title", "maxLength": 80, "x-openholm-text": true},
    `+titleField+`,
    `+openingLead+`,
    "action": `+action("Main button", "The first button")+`,
    "secondary": `+action("Second button", "A quieter button beside the first")+`,
    `+projectLimit(12)+`,
    "link": `+action("Link to all projects", "Shown beside the projects")+`,
    `+fileField),

	// The opening of any other page, with what belongs to it: a story and a portrait, a form, links to its parts.
	"intro": object(`"title"`, `
    `+titleField+`,
    `+openingLead+`,
    "story": `+paragraphs("Story", 12)+`,
    "portrait": `+media.Field(media.FieldOpts{Types: []string{media.KindImage}, Pair: true, Title: "Portrait"})+`,
    "form": {"type": "integer", "title": "Form", "description": "One of the site's forms, shown beside the title", "minimum": 1, "x-openholm-widget": "form"},
    "jumps": {"type": "array", "title": "Links to parts of the page", "minItems": 1, "maxItems": 12, "items": {
      "type": "object", "additionalProperties": false, "required": ["label", "anchor"],
      "properties": {
        "label": {"type": "string", "title": "Label", "minLength": 1, "maxLength": 60},
        "anchor": {"type": "string", "title": "Anchor", "description": "The anchor of a block on this page", "maxLength": 40, "pattern": "^[a-z0-9-]+$"}
      }}},
    `+fileField, spansDef),

	"offers": object(`"items"`, `
    `+titleField+`,
    `+leadField+`,
    `+linkField+`,
    "layout": {"type": "string", "title": "Layout", "enum": ["columns", "list"], "default": "columns"},
    "items": {"type": "array", "title": "Cards", "minItems": 1, "maxItems": 12, "items": {
      "type": "object", "additionalProperties": false, "required": ["title"],
      "properties": {
        "label": {"type": "string", "title": "Small line above the title", "maxLength": 60},
        "title": {"type": "string", "title": "Title", "minLength": 1, "maxLength": 120, "x-openholm-text": true},
        "text": {"type": "string", "title": "Text", "maxLength": 400, "x-openholm-text": true}
      }}},
    `+fileField),

	"projects": object(``, `
    `+titleField+`,
    `+leadField+`,
    `+linkField+`,
    `+projectLimit(48)),

	"experience": object(`"stats"`, `
    `+titleField+`,
    `+leadField+`,
    `+linkField+`,
    "stats": {"type": "array", "title": "Figures", "minItems": 1, "maxItems": 6, "items": {
      "type": "object", "additionalProperties": false, "required": ["value", "label"],
      "properties": {
        "value": {"type": "string", "title": "Value", "minLength": 1, "maxLength": 40, "x-openholm-text": true},
        "label": {"type": "string", "title": "What it counts", "minLength": 1, "maxLength": 160, "x-openholm-text": true}
      }}},
    "areas": {"type": "array", "title": "Areas", "minItems": 1, "maxItems": 12, "items": {
      "type": "object", "additionalProperties": false, "required": ["title"],
      "properties": {
        "title": {"type": "string", "title": "Title", "minLength": 1, "maxLength": 120, "x-openholm-text": true},
        "text": {"type": "string", "title": "Text", "maxLength": 400, "x-openholm-text": true}
      }}},
    `+fileField),

	"reviews": object(`"items"`, `
    `+titleField+`,
    `+leadField+`,
    `+linkField+`,
    "items": {"type": "array", "title": "Reviews", "minItems": 1, "maxItems": 12, "items": {
      "type": "object", "additionalProperties": false, "required": ["text"],
      "properties": {
        "text": {"type": "string", "title": "Text", "minLength": 1, "maxLength": 1000, "x-openholm-text": true},
        "author": {"type": "string", "title": "Author", "maxLength": 200, "x-openholm-text": true}
      }}},
    `+fileField),

	// The texts of a row's cases lie too deep for the text helpers: they do not count in summaries.
	"career": object(`"rows"`, `
    `+titleField+`,
    `+leadField+`,
    `+linkField+`,
    "rows": {"type": "array", "title": "Years", "minItems": 1, "maxItems": 30, "items": {
      "type": "object", "additionalProperties": false, "required": ["when", "text"],
      "properties": {
        "when": {"type": "string", "title": "When", "minLength": 1, "maxLength": 40, "x-openholm-text": true},
        "text": {"type": "string", "title": "What", "minLength": 1, "maxLength": 200, "x-openholm-text": true},
        "detail": {"type": "string", "title": "Detail", "maxLength": 200, "x-openholm-text": true},
        "cases": {"type": "array", "title": "Cases", "minItems": 1, "maxItems": 10, "items": {
          "type": "object", "additionalProperties": false, "required": ["task", "work"],
          "properties": {
            "task": {"type": "string", "title": "Task", "minLength": 1, "maxLength": 300},
            "work": {"type": "string", "title": "What was done", "minLength": 1, "maxLength": 400},
            "result": {"type": "string", "title": "Result", "maxLength": 300}
          }}}
      }}},
    `+fileField),

	"fact-sheet": object(`"items"`, `
    `+titleField+`,
    `+leadField+`,
    `+linkField+`,
    "items": {"type": "array", "title": "Facts", "minItems": 1, "maxItems": 20, "items": {
      "type": "object", "additionalProperties": false, "required": ["label", "value"],
      "properties": {
        "label": {"type": "string", "title": "Label", "minLength": 1, "maxLength": 60, "x-openholm-text": true},
        "value": {"type": "string", "title": "Value", "minLength": 1, "maxLength": 300, "x-openholm-text": true}
      }}},
    `+fileField),

	"text-section": object(`"body"`, `
    `+titleField+`,
    `+leadField+`,
    `+linkField+`,
    "body": `+paragraphs("Text", 20)+`,
    "button": `+action("Button", "Shown under the text")+`,
    `+fileField, spansDef),

	"cta": object(`"title", "button"`, `
    `+titleField+`,
    `+leadField+`,
    "button": `+action("Button", "The one thing to do")+`,
    `+linkField+`,
    `+fileField),
}

// defs are the block definitions, in the order the editor's menu lists them within its group.
func (m *Module) defs() []blocks.Def {
	def := func(typ, label, icon string, prepare func(context.Context, map[string]any) (map[string]any, error)) blocks.Def {
		return blocks.Def{Type: typ, Label: label, Icon: icon, Group: "sections", Schema: []byte(sectionSchemas[typ]), Owner: "sections", Prepare: prepare}
	}
	return []blocks.Def{
		def("showcase", "Home hero", "monitor", m.prepareProjects),
		def("intro", "Page opening", "panel-top", m.prepareIntro),
		def("offers", "Cards", "layout-grid", nil),
		def("projects", "Projects", "box", m.prepareProjects),
		def("experience", "Experience", "chart-column", nil),
		def("reviews", "Reviews", "quote", nil),
		def("career", "Years", "clock", nil),
		def("fact-sheet", "Facts", "list-checks", nil),
		def("text-section", "Text section", "rows-3", nil),
		def("cta", "Call to action", "mouse-pointer-click", nil),
	}
}
