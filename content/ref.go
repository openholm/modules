package content

import (
	"bytes"
	"encoding/json"
)

// RefOpts shapes a reference field of a schema.
type RefOpts struct {
	Types []string // content types a value may name, "blog.author"
	Max   int      // 1: one document (a string); more: an ordered list of at most Max; 0: a list without a limit
	Title string   // the field's title
}

// refMaxLength bounds a stored document id (a UUID is 36 characters).
const refMaxLength = 64

// RefField returns the JSON Schema of a reference field: the stored value is a document id (Max 1) or a list of
// distinct document ids in the chosen order, marked "x-openholm-widget": "ref" and "x-openholm-ref" for the admin's picker.
func RefField(o RefOpts) string {
	type ref struct {
		Types []string `json:"types"`
		Max   int      `json:"max"`
	}
	type item struct {
		Type      string `json:"type"`
		MaxLength int    `json:"maxLength"`
	}
	type one struct {
		Type      string `json:"type"`
		Title     string `json:"title,omitempty"`
		MaxLength int    `json:"maxLength"`
		Widget    string `json:"x-openholm-widget"`
		Ref       ref    `json:"x-openholm-ref"`
	}
	type many struct {
		Type     string `json:"type"`
		Title    string `json:"title,omitempty"`
		MaxItems int    `json:"maxItems,omitempty"`
		Items    item   `json:"items"`
		Unique   bool   `json:"uniqueItems"`
		Widget   string `json:"x-openholm-widget"`
		Ref      ref    `json:"x-openholm-ref"`
	}
	r := ref{Types: append([]string{}, o.Types...), Max: max(o.Max, 0)}
	var v any = many{
		Type: "array", Title: o.Title, MaxItems: r.Max, Items: item{Type: "string", MaxLength: refMaxLength},
		Unique: true, Widget: "ref", Ref: r,
	}
	if o.Max == 1 {
		v = one{Type: "string", Title: o.Title, MaxLength: refMaxLength, Widget: "ref", Ref: r}
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b) // no HTML escaping: a schema is not HTML
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		panic("content: ref field schema: " + err.Error())
	}
	return string(bytes.TrimSuffix(b.Bytes(), []byte("\n")))
}
