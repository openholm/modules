package taxonomy

import (
	"encoding/json"
	"net/url"
	"reflect"
	"slices"
	"strings"
)

// termsField is a terms field of an attached type: where it sits in the entry's fields and which vocabulary it picks.
type termsField struct {
	name       string   // the member names from the fields root joined by "." ("categories", "meta.tags")
	path       []string // the member names from the fields root
	vocabulary string
	// shared: one value per document, owned by the row in the site's default language (a top-level property marked
	// "x-openholm-shared": true, content's rule); every language row of the document is linked by that row's value.
	shared bool
}

// maxSchemaDepth bounds $ref chains, nested combinators and nested objects, so a schema that refers to itself ends
// (as media.Refs does).
const maxSchemaDepth = 32

// schemaNode is a schema object with the document it belongs to, for its local $refs.
type schemaNode struct{ m, root map[string]any }

// termsFields finds the terms fields of a fields schema: the members a schema marks "x-openholm-widget": "terms" with
// an "x-openholm-terms" vocabulary, through properties, $ref (local), allOf, anyOf, oneOf, then and else, sorted by name.
// Members of arrays are not followed: a field there has no single place to link from. Read once per attached type.
func termsFields(schema []byte) []termsField {
	var s any
	if json.Unmarshal(schema, &s) != nil {
		return nil
	}
	root, ok := s.(map[string]any)
	if !ok {
		return nil
	}
	shared := sharedProperties(root)
	var out []termsField
	onPath := map[uintptr]bool{} // the schema objects of the members walked into, so a recursive schema ends
	var walk func(nodes []schemaNode, path []string)
	walk = func(nodes []schemaNode, path []string) {
		if len(path) >= maxSchemaDepth {
			return
		}
		for _, n := range nodes {
			if onPath[reflect.ValueOf(n.m).Pointer()] {
				return
			}
		}
		for _, n := range nodes {
			onPath[reflect.ValueOf(n.m).Pointer()] = true
			defer delete(onPath, reflect.ValueOf(n.m).Pointer())
		}
		var keys []string
		for _, n := range nodes {
			props, _ := n.m["properties"].(map[string]any)
			for k := range props {
				if !slices.Contains(keys, k) {
					keys = append(keys, k)
				}
			}
		}
		slices.Sort(keys)
		for _, k := range keys {
			var sub []schemaNode
			for _, n := range nodes {
				props, _ := n.m["properties"].(map[string]any)
				if m, ok := props[k].(map[string]any); ok {
					sub = append(sub, expandSchema(schemaNode{m, n.root}, 0, map[uintptr]bool{})...)
				}
			}
			p := append(slices.Clone(path), k)
			if vocab, ok := termsVocabulary(sub); ok {
				out = append(out, termsField{name: strings.Join(p, "."), path: p, vocabulary: vocab, shared: len(p) == 1 && shared[k]})
				continue
			}
			walk(sub, p)
		}
	}
	walk(expandSchema(schemaNode{root, root}, 0, map[uintptr]bool{}), nil)
	return out
}

// sharedProperties lists the top-level properties of root marked "x-openholm-shared": true, read as content reads them
// (the root's own properties, no $ref or combinator), so taxonomy and content agree on which fields are shared.
func sharedProperties(root map[string]any) map[string]bool {
	out := map[string]bool{}
	props, _ := root["properties"].(map[string]any)
	for k, p := range props {
		if m, ok := p.(map[string]any); ok && m["x-openholm-shared"] == true {
			out[k] = true
		}
	}
	return out
}

// termsVocabulary reports whether nodes mark a terms field, and its vocabulary (the first named).
func termsVocabulary(nodes []schemaNode) (string, bool) {
	for _, n := range nodes {
		if n.m["x-openholm-widget"] != "terms" {
			continue
		}
		t, _ := n.m["x-openholm-terms"].(map[string]any)
		if v, _ := t["vocabulary"].(string); v != "" {
			return v, true
		}
	}
	return "", false
}

// expandSchema resolves n's $ref and flattens its allOf, anyOf, oneOf, then and else into the schemas that apply to
// the same value. seen holds the schema objects taken, by map identity, so a schema that refers to itself ends.
func expandSchema(n schemaNode, depth int, seen map[uintptr]bool) []schemaNode {
	if depth > maxSchemaDepth || n.m == nil {
		return nil
	}
	id := reflect.ValueOf(n.m).Pointer()
	if seen[id] {
		return nil
	}
	seen[id] = true
	out := []schemaNode{n}
	sub := func(m map[string]any) { out = append(out, expandSchema(schemaNode{m, n.root}, depth+1, seen)...) }
	if ref, ok := n.m["$ref"].(string); ok {
		if t := resolveRef(n.root, ref); t != nil {
			sub(t)
		}
	}
	for _, k := range []string{"allOf", "anyOf", "oneOf"} {
		list, _ := n.m[k].([]any)
		for _, s := range list {
			if m, ok := s.(map[string]any); ok {
				sub(m)
			}
		}
	}
	for _, k := range []string{"then", "else"} {
		if m, ok := n.m[k].(map[string]any); ok {
			sub(m)
		}
	}
	return out
}

// resolveRef follows a local $ref ("#", "#/$defs/x") in root; other refs are not followed.
func resolveRef(root map[string]any, ref string) map[string]any {
	if !strings.HasPrefix(ref, "#") {
		return nil
	}
	frag, err := url.PathUnescape(ref[1:])
	if err != nil {
		return nil
	}
	if frag == "" {
		return root
	}
	if !strings.HasPrefix(frag, "/") {
		return nil
	}
	var cur any = root
	for _, tok := range strings.Split(frag[1:], "/") {
		tok = strings.ReplaceAll(strings.ReplaceAll(tok, "~1", "/"), "~0", "~")
		m, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = m[tok]
	}
	m, _ := cur.(map[string]any)
	return m
}

// termIDs reads the value of field f in an entry's fields: the term doc ids in their order, each once. A value of
// another shape gives none.
func (f termsField) termIDs(fields json.RawMessage) []string {
	var v any
	if len(fields) == 0 || json.Unmarshal(fields, &v) != nil {
		return nil
	}
	for _, k := range f.path {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[k]
	}
	list, _ := v.([]any)
	var out []string
	for _, x := range list {
		if s, ok := x.(string); ok && s != "" && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}
