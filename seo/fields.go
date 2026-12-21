package seo

import (
	"encoding/json"

	"openholm.com/core/media"
)

// fieldsSchema is the schema of the "seo" object in the fields of a content type with SEO. The meta
// description is the type's own description field, not part of it. image is the page's social image: when
// empty, the cover is used, then the site's default.
var fieldsSchema = `{
      "type": "object",
      "title": "SEO",
      "x-openholm-always": true,
      "additionalProperties": false,
      "properties": {
        "title": {"type": "string", "title": "SEO title", "maxLength": 200},
        "noindex": {"type": "boolean", "title": "Hide from search engines"},
        "canonical": {"type": "string", "title": "Canonical URL", "maxLength": 500, "pattern": "^(https://\\S+)?$"},
        "socialTitle": {"type": "string", "title": "Social title", "maxLength": 200},
        "socialDescription": {"type": "string", "title": "Social description", "maxLength": 300},
        "image": ` + media.Field(media.FieldOpts{Types: []string{media.KindImage}, Title: "Social image"}) + `
      }
    }`

// FieldsFragment is the "seo" property a content type with SEO adds to the properties of its fields
// schema, as a JSON object.
var FieldsFragment = `{"seo": ` + fieldsSchema + `}`

// FieldsProperty is FieldsFragment as one member, to write into a properties object in place.
var FieldsProperty = `"seo": ` + fieldsSchema

// Fields are the seo fields of an entry.
type Fields struct {
	Title             string `json:"title"`
	NoIndex           bool   `json:"noindex"`
	Canonical         string `json:"canonical"`
	SocialTitle       string `json:"socialTitle"`
	SocialDescription string `json:"socialDescription"`
	Image             any    `json:"image"` // the media value as stored; nil for none
}

// fieldsOf reads the seo fields of entry fields; a field of the wrong type (possible in a draft) reads
// as empty. NoIndex is content.NoIndex's answer, so malformed fields hide the page.
func fieldsOf(fields json.RawMessage, noindex bool) Fields {
	var raw struct {
		SEO map[string]any `json:"seo"`
	}
	_ = json.Unmarshal(fields, &raw)
	str := func(k string) string { s, _ := raw.SEO[k].(string); return s }
	return Fields{
		Title: str("title"), NoIndex: noindex, Canonical: str("canonical"),
		SocialTitle: str("socialTitle"), SocialDescription: str("socialDescription"), Image: raw.SEO["image"],
	}
}
