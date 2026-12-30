package content

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"openholm.com/core/module"
	"openholm.com/core/site"
	"openholm.com/modules/blocks"
)

// Theme supports: the fields and block data properties the site's theme does not use are hidden in the admin and
// left out of the MCP schema, so a write may come without them. Their stored values are kept, and their schema
// problems are warnings: the site never shows them. A block of a module type the theme does not render is warned
// about, like a block of another theme. While the site has a theme test, "the theme" is every theme of the test and
// the current one (shownIn): a field or a block counts as unused only when none of them uses it.

// shownIn are s.Themes without those of the test that the build lacks, as in the core's admin manifest: they show
// nothing, while their missing supports would read as "uses everything". The first stays.
func (m *Module) shownIn(s site.Site) []string {
	themes := s.Themes()
	out := themes[:1:1]
	for _, id := range themes[1:] {
		if _, ok := m.supports[id]; ok {
			out = append(out, id)
		}
	}
	return out
}

// unusedFields are the top-level fields of typ none of themes uses, sorted; nil for none.
func (m *Module) unusedFields(themes []string, typ string) []string {
	m.mu.RLock()
	schema := m.fields[typ]
	m.mu.RUnlock()
	var out []string
	for i, th := range themes {
		names := module.UnusedTypeFields(m.supports[th], typ, schema, m.titleField(typ))
		if i == 0 {
			out = names
			continue
		}
		out = slices.DeleteFunc(out, func(n string) bool { return !slices.Contains(names, n) })
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// keepUnused puts back into ck what the write left out of the stored draft prev on a site shown in themes: each entry
// field none of them uses, and, per block id of the same type, each such data property. A value that
// was sent is kept as sent; a new block has nothing to keep.
func (c collection) keepUnused(themes []string, prev draft, ck *checked) {
	if names := c.m.unusedFields(themes, c.typ); len(names) > 0 {
		ck.fields = string(keepKeys(json.RawMessage(ck.fields), json.RawMessage(prev.fields), names))
	}
	var old []blocks.Block
	if json.Unmarshal([]byte(prev.blocks), &old) != nil || len(old) == 0 {
		return
	}
	var items []json.RawMessage
	if json.Unmarshal([]byte(ck.blocks), &items) != nil {
		return
	}
	changed := false
	for i, raw := range items {
		var b blocks.Block
		if json.Unmarshal(raw, &b) != nil || b.ID == "" {
			continue
		}
		names := c.m.blocks.UnusedInAll(themes, b)
		j := slices.IndexFunc(old, func(o blocks.Block) bool { return o.ID == b.ID && o.Type == b.Type })
		if len(names) == 0 || j < 0 {
			continue
		}
		data := keepKeys(b.Data, old[j].Data, names)
		if string(data) == string(b.Data) {
			continue
		}
		var obj map[string]json.RawMessage
		if json.Unmarshal(raw, &obj) != nil {
			continue
		}
		obj["data"] = data
		items[i], _ = json.Marshal(obj)
		changed = true
	}
	if changed {
		out, err := json.Marshal(items)
		if err == nil {
			ck.blocks = string(out)
		}
	}
}

// keepKeys returns the object sent with each of names that it lacks and prev has copied from prev; sent itself when
// nothing is copied or either is not an object.
func keepKeys(sent, prev json.RawMessage, names []string) json.RawMessage {
	var s, p map[string]json.RawMessage
	if json.Unmarshal(sent, &s) != nil || s == nil || json.Unmarshal(prev, &p) != nil {
		return sent
	}
	changed := false
	for _, n := range names {
		if _, ok := s[n]; ok {
			continue
		}
		if v, ok := p[n]; ok {
			s[n] = v
			changed = true
		}
	}
	if !changed {
		return sent
	}
	out, err := json.Marshal(s)
	if err != nil {
		return sent
	}
	return out
}

// under reports whether pointer is at or inside one of the properties names of the object at base.
func under(pointer, base string, names []string) bool {
	for _, n := range names {
		p := base + "/" + n
		if pointer == p || strings.HasPrefix(pointer, p+"/") {
			return true
		}
	}
	return false
}

// unsupportedWarning is the warning on a block of a module type the site's theme does not render.
func unsupportedWarning(i int, typ string) module.FieldError {
	return module.FieldError{Pointer: fmt.Sprintf("/blocks/%d", i), Message: fmt.Sprintf("Block type %s — not shown by the current theme", typ)}
}
