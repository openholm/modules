package content

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"openholm.com/core/module"
	"openholm.com/modules/blocks"
)

// Texts for a theme (blocks.Block.Themes) on a write: empty texts and objects are dropped, and a block sent without
// the key keeps what the stored draft has for it, so a client that does not know the key loses nothing. Sending
// "themes": {} or null removes them.

// cleanBlockThemes reads the themes key of the block raw: sent reports that it has the key, ok that the value is null
// or texts by theme and field. out is raw without empty texts and themes, and without the key when nothing is left.
func cleanBlockThemes(raw json.RawMessage) (out json.RawMessage, sent, ok bool) {
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil {
		return raw, false, true // not a block: the structural check says so
	}
	value, sent := obj["themes"]
	if !sent {
		return raw, false, true
	}
	var themes map[string]map[string]any
	if json.Unmarshal(value, &themes) != nil {
		return raw, true, false
	}
	texts := blocks.Themes{}
	empty := len(themes) == 0
	for th, fields := range themes {
		if fields == nil {
			return raw, true, false
		}
		empty = empty || len(fields) == 0
		texts[th] = map[string]string{}
		for name, v := range fields {
			s, isString := v.(string)
			if !isString {
				return raw, true, false
			}
			empty = empty || s == ""
			texts[th][name] = s
		}
	}
	if !empty {
		return raw, true, true
	}
	if texts = cleanThemes(texts); texts == nil {
		delete(obj, "themes")
	} else {
		obj["themes"], _ = json.Marshal(texts)
	}
	out, err := json.Marshal(obj)
	if err != nil {
		return raw, true, true
	}
	return out, true, true
}

// cleanThemes is t without empty texts and themes; nil when nothing is left.
func cleanThemes(t blocks.Themes) blocks.Themes {
	out := blocks.Themes{}
	for th, fields := range t {
		for name, s := range fields {
			if s == "" {
				continue
			}
			if out[th] == nil {
				out[th] = map[string]string{}
			}
			out[th][name] = s
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// keepThemes gives every block of ck sent without the themes key those of the stored draft prev's block of the same
// id and type.
func (c collection) keepThemes(prev draft, ck *checked) {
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
		if json.Unmarshal(raw, &b) != nil || b.ID == "" || ck.themed[b.ID] {
			continue
		}
		j := slices.IndexFunc(old, func(o blocks.Block) bool { return o.ID == b.ID && o.Type == b.Type })
		if j < 0 || len(old[j].Themes) == 0 {
			continue
		}
		var obj map[string]json.RawMessage
		if json.Unmarshal(raw, &obj) != nil {
			continue
		}
		obj["themes"], _ = json.Marshal(old[j].Themes)
		items[i], _ = json.Marshal(obj)
		changed = true
	}
	if changed {
		if out, err := json.Marshal(items); err == nil {
			ck.blocks = string(out)
		}
	}
}

// themeIssues checks the texts for a theme of b, the i-th block, on a site shown in themes. A text stops a publish
// when its theme is one of them, renders the block and uses the field; else it is a warning, as nobody sees it. A
// field that takes no text for a theme is always an error.
func (c collection) themeIssues(themes []string, i int, b blocks.Block) (errs, warns []module.FieldError) {
	unescape := strings.NewReplacer("~1", "/", "~0", "~").Replace
	for _, fe := range c.m.blocks.CheckThemes(b) {
		parts := strings.Split(fe.Pointer, "/") // "", "themes", theme, field
		th, name := unescape(parts[2]), unescape(parts[3])
		shown := slices.Contains(themes, th) && c.m.blocks.UnavailableFrom(th, b) == "" && !c.m.blocks.Unsupported(th, b) &&
			!slices.Contains(c.m.blocks.UnusedFields(th, b), name)
		out := module.FieldError{Pointer: fmt.Sprintf("/blocks/%d%s", i, fe.Pointer), Message: fe.Message}
		if shown || fe.Message == blocks.NoThemeText {
			errs = append(errs, out)
		} else {
			warns = append(warns, out)
		}
	}
	return errs, warns
}
