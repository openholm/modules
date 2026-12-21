package taxonomy

import (
	"bytes"
	"encoding/json"
)

// FieldOpts shapes a terms field of a schema.
type FieldOpts struct {
	Vocabulary string // the vocabulary's Name, "blog_tags"
	Max        int    // most terms an entry picks: 1 = a single choice, 0 = no limit
	Create     bool   // the picker may create new terms
	Title      string // the field's title
}

// Field returns the JSON Schema of a terms field: the stored value is a list of term doc ids, in the chosen order
// (the first is the main term), marked "x-openholm-widget": "terms" and "x-openholm-terms" for the admin and the link index.
func Field(o FieldOpts) string {
	type terms struct {
		Vocabulary string `json:"vocabulary"`
		Max        int    `json:"max"`
		Create     bool   `json:"create"`
	}
	type item struct {
		Type      string `json:"type"`
		MinLength int    `json:"minLength"`
		MaxLength int    `json:"maxLength"`
	}
	type field struct {
		Type     string `json:"type"`
		Title    string `json:"title,omitempty"`
		Widget   string `json:"x-openholm-widget"`
		Terms    terms  `json:"x-openholm-terms"`
		Unique   bool   `json:"uniqueItems"`
		MaxItems int    `json:"maxItems,omitempty"`
		Items    item   `json:"items"`
	}
	f := field{
		Type: "array", Title: o.Title, Widget: "terms",
		Terms:  terms{Vocabulary: o.Vocabulary, Max: max(o.Max, 0), Create: o.Create},
		Unique: true, MaxItems: max(o.Max, 0),
		Items: item{Type: "string", MinLength: 1, MaxLength: 100},
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b) // no HTML escaping: a schema is not HTML
	enc.SetEscapeHTML(false)
	if err := enc.Encode(f); err != nil {
		panic("taxonomy: field schema: " + err.Error())
	}
	return string(bytes.TrimSuffix(b.Bytes(), []byte("\n")))
}
