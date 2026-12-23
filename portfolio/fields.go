package portfolio

import (
	"cmp"
	"encoding/json"
	"strings"

	"openholm.com/core/media"
	"openholm.com/core/module"
	"openholm.com/modules/content"
	"openholm.com/modules/seo"
)

// typeName is the content type of a project.
const typeName = "portfolio.project"

// typeLabel names the type for people: the admin collection and the seo module's llms.txt.
const typeLabel = "Projects"

// Project statuses, in listing order.
const (
	statusReleased      = "released"
	statusSoon          = "soon"
	statusInDevelopment = "in_development"
)

// fieldsSchema: a project. summary is its description (cards, meta description); cover is its main image and its
// social image unless seo.image is set, with an optional dark version (a pair: themes show it in dark mode);
// categories are the anchors of the feature blocks that list it.
var fieldsSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["title", "status"],
  "properties": {
    "title": {"type": "string", "title": "Title", "x-openholm-label": "portfolio.field.title", "minLength": 1, "maxLength": 200},
    "summary": {"type": "string", "title": "Summary", "x-openholm-label": "portfolio.field.summary", "maxLength": 500, "x-openholm-always": true},
    "kind": {"x-openholm-always": true, "type": "string", "title": "Project type", "x-openholm-label": "portfolio.field.kind", "enum": ["work", "software"], "default": "work", "x-openholm-widget": "segmented", "x-openholm-enum-labels": {"work": "Work", "software": "Software"}, "x-openholm-shared": true},
    "status": {"type": "string", "title": "Status", "x-openholm-label": "portfolio.field.status", "enum": ["released", "soon", "in_development"], "x-openholm-widget": "segmented"},
    "platforms": {"x-openholm-always": true, "type": "array", "title": "Platforms", "x-openholm-label": "portfolio.field.platforms", "x-openholm-widget": "tags", "maxItems": 10, "items": {"type": "string", "maxLength": 40}},
    "stack": {"x-openholm-always": true, "type": "array", "title": "Stack", "x-openholm-label": "portfolio.field.stack", "x-openholm-widget": "tags", "maxItems": 20, "items": {"type": "string", "maxLength": 40}},
    "categories": {"type": "array", "title": "Categories", "description": "Lower-case words with dashes; a feature block with the same anchor lists the project", "x-openholm-label": "portfolio.field.categories", "x-openholm-help": "portfolio.field.categories.help", "x-openholm-widget": "tags", "maxItems": 10, "items": {"type": "string", "maxLength": 40, "pattern": "^[a-z0-9-]+$"}},
    "role": {"type": "string", "title": "Role", "x-openholm-label": "portfolio.field.role", "maxLength": 200},
    "cover": ` + module.AlwaysUsed(media.Field(media.FieldOpts{Types: []string{media.KindImage}, Pair: true, Title: "Cover image"})) + `,
    "download_url": {"x-openholm-always": true, "type": "string", "title": "Download link", "x-openholm-label": "portfolio.field.download_url", "x-openholm-widget": "line", "maxLength": 500, "pattern": "^https://"},
    "source_url": {"x-openholm-always": true, "type": "string", "title": "Source code link", "x-openholm-label": "portfolio.field.source_url", "x-openholm-widget": "line", "maxLength": 500, "pattern": "^https://"},
    ` + seo.FieldsProperty + `
  }
}`

// projectPath is the address rule of a project: "/projects/<slug>" within its language.
func projectPath(slug string) string { return listingPath + "/" + slug }

// listingPath is the address of the projects listing within a language.
const listingPath = "/projects"

// fieldMap is the decoded fields of an entry; a value of the wrong type (possible in a draft) reads as empty.
type fieldMap map[string]any

// decodeFields decodes raw entry fields; malformed fields read as empty.
func decodeFields(raw json.RawMessage) fieldMap {
	var f map[string]any
	_ = json.Unmarshal(raw, &f)
	return f
}

// str is the string field k, or "".
func (f fieldMap) str(k string) string {
	s, _ := f[k].(string)
	return s
}

// strs is the list of strings field k, its other items left out; nil when there is none.
func (f fieldMap) strs(k string) []string {
	list, _ := f[k].([]any)
	var out []string
	for _, v := range list {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// statusRank is the place of a status in the listing order; an unknown one goes last.
func statusRank(status string) int {
	switch status {
	case statusReleased:
		return 0
	case statusSoon:
		return 1
	case statusInDevelopment:
		return 2
	}
	return 3
}

// compareProjects is the listing order of projects (content.TypeDef.Sort): by status (released, soon, in
// development), then by title A to Z, ignoring case.
func compareProjects(a, b content.Entry) int {
	fa, fb := decodeFields(a.Fields), decodeFields(b.Fields)
	return cmp.Or(
		cmp.Compare(statusRank(fa.str("status")), statusRank(fb.str("status"))),
		strings.Compare(strings.ToLower(fa.str("title")), strings.ToLower(fb.str("title"))),
	)
}
