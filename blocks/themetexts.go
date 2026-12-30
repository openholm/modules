package blocks

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"openholm.com/core/module"
)

// Texts for one theme: a block stores Themes beside Data, and the texts of the theme a page is rendered in replace the
// common ones. A field takes such a text when it is a top-level string property of the block's schema marked
// "x-openholm-text" or "x-openholm-theme-text" (a text left out of summaries and descriptions). A theme's own block
// type and a reference to a global block take none.

// Themes are a block's texts for single themes: theme id -> field -> text.
type Themes map[string]map[string]string

// UnmarshalJSON implements json.Unmarshaler.
func (t *Themes) UnmarshalJSON(raw []byte) error {
	var m map[string]map[string]string
	if err := json.Unmarshal(raw, &m); err != nil {
		return err
	}
	if m == nil {
		m = map[string]map[string]string{}
	}
	*t = m
	return nil
}

// NoThemeText is CheckThemes' message for a field that takes no text for a theme.
const NoThemeText = "takes no text for a theme"

// themeTextProps lists, sorted, the properties of schema that take a text for a theme.
func themeTextProps(schema []byte) []string {
	var root struct {
		Properties map[string]struct {
			Type      any  `json:"type"`
			Text      bool `json:"x-openholm-text"`
			ThemeText bool `json:"x-openholm-theme-text"`
		} `json:"properties"`
	}
	if json.Unmarshal(schema, &root) != nil {
		return nil
	}
	var out []string
	for name, p := range root.Properties {
		if p.Type == "string" && (p.Text || p.ThemeText) {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

// ThemeTexts are the data properties of block type typ that take a text for a theme, sorted; nil for a theme's own
// type, a reference to a global block and an unknown type.
func (m *Module) ThemeTexts(typ string) []string {
	d, ok := m.defs[typ]
	if !ok || d.theme != "" || d.Type == GlobalType || d.Kind == module.BlockKindGlobal {
		return nil
	}
	return slices.Clone(d.themeText)
}

// CheckThemes checks b.Themes; pointers are relative to the block: "/themes/<theme>/<field>" ("~" and "/" escaped).
// A text is checked as the common value would be, by the field's schema; what is wrong in the common data is Check's
// to report. An empty text stands for the common one.
func (m *Module) CheckThemes(b Block) []module.FieldError {
	b = m.canonical(b)
	schema, ok := m.schemas[b.Type]
	if !ok || len(b.Themes) == 0 {
		return nil
	}
	fields := m.ThemeTexts(b.Type)
	var common map[string]any
	if json.Unmarshal(b.Data, &common) != nil {
		common = nil // Check reports the data
	}
	var errs []module.FieldError
	for _, th := range slices.Sorted(maps.Keys(b.Themes)) {
		texts := b.Themes[th]
		at := func(field string) string { return "/themes" + jsonPointer([]string{th, field}) }
		merged := maps.Clone(common)
		var used []string
		for _, name := range slices.Sorted(maps.Keys(texts)) {
			switch {
			case !slices.Contains(fields, name):
				errs = append(errs, module.FieldError{Pointer: at(name), Message: NoThemeText})
			case texts[name] != "" && merged != nil:
				merged[name] = texts[name]
				used = append(used, name)
			}
		}
		if len(used) == 0 {
			continue
		}
		for _, e := range PointerErrors(schema.Validate(any(merged)), schema.Schema, "/data") {
			for _, name := range used {
				if rest, ok := strings.CutPrefix(e.Pointer, "/data"+jsonPointer([]string{name})); ok && rest == "" {
					errs = append(errs, module.FieldError{Pointer: at(name), Message: e.Message})
				}
			}
		}
	}
	return errs
}

// applyThemeTexts puts the texts b has for theme into data, its decoded common data.
func (m *Module) applyThemeTexts(b Block, data map[string]any, theme string) {
	texts := b.Themes[theme]
	if theme == "" || len(texts) == 0 {
		return
	}
	for _, name := range m.ThemeTexts(b.Type) {
		if s := texts[name]; s != "" {
			data[name] = s
		}
	}
}
