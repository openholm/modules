package blog

import (
	"bytes"
	"cmp"
	"encoding/json"
	"strings"
	"time"

	"openholm.com/core/media"
	"openholm.com/core/module"
	"openholm.com/modules/content"
	"openholm.com/modules/seo"
	"openholm.com/modules/taxonomy"
)

// The content types of the blog and its vocabularies.
const (
	postType   = "blog.post"
	authorType = "blog.author"
	tagVocab   = "blog_tags"
	catVocab   = "blog_categories"
)

// The names of the types for people: the admin collections and the seo module's llms.txt.
const (
	postLabel   = "Posts"
	authorLabel = "Authors"
)

// shared marks the property schema fragment p as shared by every language of a document (content's
// "x-openholm-shared": one value, owned by the default-language row). The fragment's own keys come out sorted, the
// values inside them as written; it panics on a fragment that is not a JSON object (a bug of this package).
func shared(p string) string {
	var m map[string]json.RawMessage
	if err := json.Unmarshal([]byte(p), &m); err != nil {
		panic("blog: shared schema fragment: " + err.Error())
	}
	m["x-openholm-shared"] = json.RawMessage("true")
	var b bytes.Buffer
	enc := json.NewEncoder(&b) // no HTML escaping: a schema is not HTML
	enc.SetEscapeHTML(false)
	if err := enc.Encode(m); err != nil {
		panic("blog: shared schema fragment: " + err.Error())
	}
	return strings.TrimSuffix(b.String(), "\n")
}

// datePattern is the form of the date field: an RFC 3339 date-time with seconds, optional fractions and a zone
// ("2026-03-04T10:00:00Z", "2026-03-04T10:00:00.123+02:00"), what the admin's date-time widget sends; or empty (no
// date: the first publication). The schema compiler does not assert "format", so the pattern is what refuses other
// values.
const datePattern = `^$|^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(\\.[0-9]{1,9})?(Z|[+-][0-9]{2}:[0-9]{2})$`

// postSchema: a post. date is the publish date shown and ordered by (empty: the first publication); category,
// author and related are shared by every language, tags are per language. The editor edits summary under the title
// ("x-openholm-widget": "lead").
var postSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["title"],
  "properties": {
    "title": {"type": "string", "title": "Title", "x-openholm-label": "blog.field.title", "minLength": 1, "maxLength": 200},
    "summary": {"type": "string", "title": "Summary", "x-openholm-label": "blog.field.summary", "maxLength": 500, "x-openholm-always": true,
      "x-openholm-widget": "lead", "x-openholm-placeholder": "blog.field.summary.placeholder", "x-openholm-help": "blog.field.summary.help"},
    "date": {"x-openholm-always": true, "type": "string", "format": "date-time", "pattern": "` + datePattern + `", "x-openholm-widget": "datetime", "title": "Publish date", "x-openholm-label": "blog.field.date"},
    "category": ` + shared(taxonomy.Field(taxonomy.FieldOpts{Vocabulary: catVocab, Max: 1, Create: true, Title: "Category"})) + `,
    "tags": ` + module.AlwaysUsed(taxonomy.Field(taxonomy.FieldOpts{Vocabulary: tagVocab, Max: 0, Create: true, Title: "Tags"})) + `,
    "cover": ` + module.AlwaysUsed(media.Field(media.FieldOpts{Types: []string{media.KindImage}, Title: "Cover image"})) + `,
    "author": ` + shared(module.AlwaysUsed(content.RefField(content.RefOpts{Types: []string{authorType}, Max: 1, Title: "Author"}))) + `,
    "related": ` + shared(content.RefField(content.RefOpts{Types: []string{postType}, Max: 6, Title: "Related posts"})) + `,
    ` + seo.FieldsProperty + `
  }
}`

// authorSchema: an author. The name, role and bio are per language; the photo, links and the admin user it is are
// shared.
var authorSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["title"],
  "properties": {
    "title": {"type": "string", "title": "Name", "x-openholm-label": "blog.field.name", "minLength": 1, "maxLength": 200},
    "role": {"x-openholm-always": true, "type": "string", "title": "Role", "x-openholm-label": "blog.field.role", "maxLength": 120},
    "bio": {"type": "string", "title": "Bio", "x-openholm-label": "blog.field.bio", "maxLength": 1000, "x-openholm-always": true},
    "photo": ` + shared(module.AlwaysUsed(media.Field(media.FieldOpts{Types: []string{media.KindImage}, Title: "Photo"}))) + `,
    "links": {"x-openholm-always": true, "type": "array", "title": "Links", "x-openholm-label": "blog.field.links", "maxItems": 10, "x-openholm-shared": true,
      "items": {"type": "object", "additionalProperties": false, "required": ["label", "url"], "properties": {
        "label": {"type": "string", "title": "Label", "minLength": 1, "maxLength": 60},
        "url": {"type": "string", "title": "Address", "maxLength": 500, "pattern": "^https?://"}
      }}},
    "user": {"x-openholm-always": true, "type": "integer", "title": "Admin user", "x-openholm-label": "blog.field.user", "x-openholm-help": "blog.field.user.help", "x-openholm-shared": true},
    ` + seo.FieldsProperty + `
  }
}`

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

// effectiveDate is the date a post is shown and ordered by: its date field when it holds a time, else its first
// publication (the zero time for a post never published, a draft's preview).
func effectiveDate(e content.Entry, f fieldMap) time.Time {
	if s := f.str("date"); s != "" {
		if t, err := time.Parse(time.RFC3339, s); err == nil {
			return t.UTC()
		}
	}
	if e.PublishedAt != nil {
		return e.PublishedAt.UTC()
	}
	return time.Time{}
}

// comparePosts is the listing order of posts (content.TypeDef.Sort): the newest effective date first, then the
// greater entry id first.
func comparePosts(a, b content.Entry) int {
	da, db := effectiveDate(a, decodeFields(a.Fields)), effectiveDate(b, decodeFields(b.Fields))
	return cmp.Or(db.Compare(da), cmp.Compare(b.ID, a.ID))
}
