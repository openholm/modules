package blocks

import (
	"bytes"
	"encoding/json"
	"html/template"
	"strings"
	"unicode/utf8"
)

// Text helpers: the text of blocks for summaries, word counts and reading time. Text is every "spans" array (the inline
// model, also items[].spans of a list) and every property marked "x-openholm-text": true in a block's schema, also
// inside the objects of a top-level array (items[].title); hrefs, anchors, enums, code and undefined block types never
// count.

// textFuncs are the template funcs plain, summary, wordCount, readingTime and sectionGroups.
func (m *Module) textFuncs() template.FuncMap {
	return template.FuncMap{"plain": m.Plain, "summary": m.Summary, "wordCount": m.WordCount, "readingTime": m.ReadingTime,
		"sectionGroups": GroupSections}
}

// Plain is the text of vs: within a block its text properties one per line, in schema order; blocks
// joined by a blank line. Blocks without text are skipped.
func (m *Module) Plain(vs []View) string {
	var out []string
	for _, parts := range m.texts(vs) {
		out = append(out, strings.Join(parts, "\n"))
	}
	return strings.Join(out, "\n\n")
}

// texts lists, per block that has text, its trimmed non-empty text properties in schema order.
func (m *Module) texts(vs []View) [][]string {
	var out [][]string
	for _, v := range vs {
		parts := textParts(v.Data, m.defs[v.Type].text)
		if len(parts) > 0 {
			out = append(out, parts)
		}
	}
	return out
}

// Summary is at most n characters of the text of vs on one line: every text property is a piece, pieces
// joined by ". " (by " " when the previous one already ends in .!?…:;). When the text is longer it is cut
// at a word boundary (inside a single long word, within the word), trailing " .,;:" dropped and "…" added,
// the ellipsis included in n. (The admin's summaryOf mirrors this; summary.fixture.json holds both.)
func (m *Module) Summary(vs []View, n int) string {
	if n <= 0 {
		return ""
	}
	var sb strings.Builder
	for _, parts := range m.texts(vs) {
		for _, p := range parts {
			if sb.Len() > 0 {
				if last, _ := utf8.DecodeLastRuneInString(sb.String()); strings.ContainsRune(".!?…:;", last) {
					sb.WriteString(" ")
				} else {
					sb.WriteString(". ")
				}
			}
			sb.WriteString(strings.Join(strings.Fields(p), " "))
		}
	}
	text := sb.String()
	if utf8.RuneCountInString(text) <= n {
		return text
	}
	runes := []rune(text)
	cut := runes[:n-1]
	if runes[n-1] != ' ' {
		if i := lastSpace(cut); i > 0 {
			cut = cut[:i]
		}
	}
	return strings.TrimRight(string(cut), " .,;:") + "…"
}

func lastSpace(rs []rune) int {
	for i := len(rs) - 1; i >= 0; i-- {
		if rs[i] == ' ' {
			return i
		}
	}
	return -1
}

// WordCount is the number of words in Plain.
func (m *Module) WordCount(vs []View) int { return len(strings.Fields(m.Plain(vs))) }

// ReadingTime is minutes of reading at 200 words a minute, rounded up, at least 1.
func (m *Module) ReadingTime(vs []View) int { return max(1, (m.WordCount(vs)+199)/200) }

// textOf is the text of one property value: a string, or the joined "text" of a list of spans.
func textOf(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case []any:
		var sb strings.Builder
		for _, item := range t {
			if span, ok := item.(map[string]any); ok {
				if s, ok := span["text"].(string); ok {
					sb.WriteString(s)
				}
			}
		}
		return sb.String()
	}
	return ""
}

// textParts is the trimmed non-empty text of data at paths (textProps): a path "items[].title" is the title of
// every object of the items array. Consecutive paths of one array are read item by item, so an item's texts stay
// together (title, text, title, text), in the order of the schema.
func textParts(data map[string]any, paths []string) []string {
	var parts []string
	add := func(v any) {
		if s := strings.TrimSpace(textOf(v)); s != "" {
			parts = append(parts, s)
		}
	}
	for i := 0; i < len(paths); {
		arr, _, ok := strings.Cut(paths[i], "[].")
		if !ok {
			add(data[paths[i]])
			i++
			continue
		}
		j := i
		for j < len(paths) && strings.HasPrefix(paths[j], arr+"[].") {
			j++
		}
		items, _ := data[arr].([]any)
		for _, it := range items {
			obj, _ := it.(map[string]any)
			for _, p := range paths[i:j] {
				add(obj[strings.TrimPrefix(p, arr+"[].")])
			}
		}
		i = j
	}
	return parts
}

// textProps lists, in schema order, the properties of a block schema that hold text: "spans" and those marked
// "x-openholm-text": true; and, as "items[].title", the marked properties (and "spans", as in a list's items) of the
// objects inside a top-level array.
func textProps(schema []byte) []string {
	var root struct {
		Properties json.RawMessage `json:"properties"`
	}
	if json.Unmarshal(schema, &root) != nil {
		return nil
	}
	var out []string
	for _, p := range orderedProps(root.Properties) {
		var s struct {
			Text  bool `json:"x-openholm-text"`
			Items struct {
				Properties json.RawMessage `json:"properties"`
			} `json:"items"`
		}
		_ = json.Unmarshal(p.schema, &s) // a property schema that is not an object holds no mark
		if p.name == "spans" || s.Text {
			out = append(out, p.name)
		}
		for _, ip := range orderedProps(s.Items.Properties) {
			var m struct {
				Text bool `json:"x-openholm-text"`
			}
			_ = json.Unmarshal(ip.schema, &m)
			if m.Text || ip.name == "spans" {
				out = append(out, p.name+"[]."+ip.name)
			}
		}
	}
	return out
}

type namedSchema struct {
	name   string
	schema json.RawMessage
}

// orderedProps lists the members of a JSON object in document order; nil when raw is not an object.
func orderedProps(raw json.RawMessage) []namedSchema {
	if len(raw) == 0 {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil
	}
	var out []namedSchema
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return out
		}
		name, _ := t.(string)
		var sch json.RawMessage
		if err := dec.Decode(&sch); err != nil {
			return out
		}
		out = append(out, namedSchema{name, sch})
	}
	return out
}
