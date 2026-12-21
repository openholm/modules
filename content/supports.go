package content

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"openholm.com/core/module"
	"openholm.com/modules/blocks"
)

// Theme supports: the fields and block data properties the site's theme does not use are hidden in the admin and
// left out of the MCP schema, so a write may come without them. Their stored values are kept, and their schema
// problems are warnings: the site never shows them. A block of a module type the theme does not render is warned
// about, like a block of another theme.

// unusedFields are the top-level fields of typ the theme does not use, sorted; nil for none.
func (m *Module) unusedFields(theme, typ string) []string {
	m.mu.RLock()
	schema := m.fields[typ]
	m.mu.RUnlock()
	return module.UnusedTypeFields(m.supports[theme], typ, schema, m.titleField(typ))
}

// keepUnused puts back into ck what the write left out of the stored draft prev on a site with theme: each entry
// field the theme does not use, and, per block id of the same type, each data property it does not use. A value that
// was sent is kept as sent; a new block has nothing to keep.
func (c collection) keepUnused(theme string, prev draft, ck *checked) {
	if names := c.m.unusedFields(theme, c.typ); len(names) > 0 {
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
		names := c.m.blocks.UnusedFields(theme, b)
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
