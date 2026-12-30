package transfer

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"strings"

	"openholm.com/modules/blocks"
)

// body converts the item's body to blocks: HTML or Markdown through Convert, native blocks with their media paths
// uploaded. No body is no blocks.
func (imp *importer) body(st *state) (json.RawMessage, []Problem) {
	it := st.it
	var htmlBody string
	switch {
	case it.HTML != nil:
		htmlBody = *it.HTML
	case it.Markdown != nil:
		h, err := MarkdownToHTML(*it.Markdown)
		if err != nil {
			return nil, []Problem{{Key: it.Key, Line: it.Line, Code: CodeInvalidBlock, Message: "the markdown could not be read: " + err.Error()}}
		}
		htmlBody = h
	case len(it.Blocks) > 0:
		return imp.nativeBlocks(st)
	default:
		return nil, nil
	}
	bm := imp.m.content.Blocks()
	bs, probs := Convert(htmlBody, ConvertOptions{
		Base:     st.base,
		Link:     func(abs string) (Link, bool) { return imp.linkTo(st, abs) },
		Image:    func(src, _ string) (string, error) { return imp.image(st, src) },
		Validate: func(b blocks.Block) error { return bm.Validate(imp.s.Theme, []blocks.Block{b}) },
	})
	for i := range probs {
		probs[i].Key, probs[i].Line = it.Key, it.Line
	}
	if bs == nil {
		bs = []blocks.Block{}
	}
	return marshal(bs), probs
}

// nativeBlocks takes Openholm blocks as they are, with each {"src": "media/…"} (a file of the bundle) uploaded and
// replaced by its {"id": pid}, and each document link (a "docref" whose "doc" is the key of an item of the bundle or
// of an earlier import, as an export writes it) made a link to that entry's document. A link to a key that stands for
// nothing loses its link and keeps its text. The blocks schema checks them when the entry is saved; a block it
// refuses is an issue of the draft.
func (imp *importer) nativeBlocks(st *state) (json.RawMessage, []Problem) {
	var probs []Problem
	var v any
	dec := json.NewDecoder(bytes.NewReader(st.it.Blocks))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		return nil, []Problem{{Key: st.it.Key, Line: st.it.Line, Code: CodeInvalidBlock, Message: "blocks: " + err.Error()}}
	}
	if _, ok := v.([]any); !ok {
		return nil, []Problem{{Key: st.it.Key, Line: st.it.Line, Code: CodeInvalidBlock, Message: "blocks must be an array of blocks"}}
	}
	walkMaps(v, func(x map[string]any) {
		if p := imp.takeFile(st, x); p != nil {
			probs = append(probs, *p)
		}
		if p := imp.docref(st, x); p != nil {
			probs = append(probs, *p)
		}
	})
	for _, b := range v.([]any) {
		if p := imp.globalRef(st, b); p != nil {
			probs = append(probs, *p)
		}
	}
	return marshal(v), probs
}

// globalRef makes the reference of block b to a global block ({"type": "global", "data": {"doc": key}}) name the
// document of the key it holds, as docref does for a link: a key of the bundle not written yet is left to the link
// pass. A key that stands for nothing stays as it is (the reference shows nothing) and is reported once.
func (imp *importer) globalRef(st *state, b any) *Problem {
	bm, _ := b.(map[string]any)
	if typ, _ := bm["type"].(string); typ != blocks.GlobalType {
		return nil
	}
	data, _ := bm["data"].(map[string]any)
	key, _ := data["doc"].(string)
	if key == "" {
		return nil
	}
	t, known := imp.docs[key]
	switch {
	case known && t.doc != "":
		data["doc"] = t.doc
		return nil
	case known && t.placeholder:
		return nil
	}
	if _, inBundle := imp.byKey[key]; inBundle != imp.linking {
		return nil
	}
	return &Problem{Key: st.it.Key, Line: st.it.Line, Code: CodeRefMissing,
		Message: fmt.Sprintf("a global block %q: no entry with that key in the bundle or imported before; the reference shows nothing", short(key))}
}

// takeFile uploads the file of the bundle a {"src": "media/…"} object without an id names and gives the object its
// {"id": pid} instead. Any other object is left as it is.
func (imp *importer) takeFile(st *state, x map[string]any) *Problem {
	src, ok := x["src"].(string)
	if !ok || !strings.HasPrefix(src, "media/") || x["id"] != nil {
		return nil
	}
	pid, err := imp.bundleFile(src)
	if err != nil {
		return &Problem{Key: st.it.Key, Line: st.it.Line, Code: CodeMediaFailed, Message: short(src) + ": " + err.Error()}
	}
	delete(x, "src")
	x["id"] = pid
	return nil
}

// docref makes the document link of object x (its "docref") name the document of the key it holds. A key of the
// bundle not written yet is left to the link pass; a dry run keeps a planned one as it is. The link of a key that
// stands for nothing is dropped, its text kept, and reported once: in the write pass for a key the bundle and the
// earlier imports do not have, in the link pass for an item of the bundle that was not written.
func (imp *importer) docref(st *state, x map[string]any) *Problem {
	ref, ok := x["docref"].(map[string]any)
	if !ok {
		return nil
	}
	key, _ := ref["doc"].(string)
	t, known := imp.docs[key]
	switch {
	case known && t.doc != "":
		ref["doc"] = t.doc
		if o, ok := imp.byKey[key]; ok {
			ref["type"] = o.it.Type
		} else if t.typ != "" {
			ref["type"] = t.typ
		}
		return nil
	case known && t.placeholder:
		return nil
	}
	delete(x, "docref")
	if _, inBundle := imp.byKey[key]; inBundle != imp.linking {
		return nil
	}
	return &Problem{Key: st.it.Key, Line: st.it.Line, Code: CodeRefMissing,
		Message: fmt.Sprintf("a link to %q: no entry with that key in the bundle or imported before; the text stays", short(key))}
}

// linkTo answers Convert whether abs is a file or an entry of the bundle.
func (imp *importer) linkTo(st *state, abs string) (Link, bool) {
	if p, ok := imp.inBundle(st, abs); ok {
		pid, err := imp.bundleFile(p)
		if err != nil {
			return Link{}, false
		}
		return Link{Kind: "media", PID: pid}, true
	}
	key, ok := imp.sources[normURL(abs)]
	if !ok {
		return Link{}, false
	}
	t, ok := imp.docs[key]
	if !ok || t.doc == "" { // not written yet (the link pass makes it), or only planned in a dry run
		return Link{}, false
	}
	typ := t.typ
	if o, ok := imp.byKey[key]; ok {
		typ = o.it.Type
	}
	return Link{Kind: "doc", Type: typ, Doc: t.doc}, true
}

// hash is the fingerprint of a draft: the SHA-256 of the canonical JSON of its slug, fields and blocks. The slug is
// part of the draft an editor changes, so a new address alone is an edit. In a translation the shared fields are left
// out: they belong to the original's draft, which has a hash of its own.
func (imp *importer) hash(typ, locale, slug string, fields, body json.RawMessage) string {
	f := map[string]any{}
	decodeNumbers(fields, &f)
	if locale != imp.s.DefaultLocale {
		for k := range imp.types[typ].shared {
			delete(f, k)
		}
	}
	var b any
	decodeNumbers(body, &b)
	if b == nil {
		b = []any{}
	}
	sum := sha256.Sum256(marshal(map[string]any{"slug": slug, "fields": f, "blocks": b}))
	return hex.EncodeToString(sum[:])
}

func decodeNumbers(raw json.RawMessage, v any) {
	if len(raw) == 0 {
		return
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	_ = dec.Decode(v) // stored JSON; a malformed one hashes as empty, so it never matches
}

// copyIDs gives the blocks of body the ids of the blocks at the same positions in prev, the entry's blocks: an
// unchanged body then is the same draft, and a changed one keeps the ids an editor's links may name.
func copyIDs(body, prev json.RawMessage) json.RawMessage {
	var cur, old []map[string]json.RawMessage
	if json.Unmarshal(body, &cur) != nil || json.Unmarshal(prev, &old) != nil {
		return body
	}
	for i := range cur {
		if i < len(old) && old[i]["id"] != nil {
			cur[i]["id"] = old[i]["id"]
		}
	}
	// The ids kept and the new ones of the blocks past the old count come from two sources: a clash (unlikely) lets
	// the content module give the later block a fresh id.
	seen := map[string]bool{}
	for _, b := range cur {
		id := string(b["id"])
		if seen[id] {
			delete(b, "id")
		}
		seen[id] = true
	}
	return marshal(cur)
}

// clearThemes gives each block of body that lacks the themes key, where the block of the same id in prev has texts,
// an empty one: a bundle is the whole state, while a write without the key keeps what is stored.
func clearThemes(body, prev json.RawMessage) json.RawMessage {
	var cur, old []map[string]json.RawMessage
	if json.Unmarshal(body, &cur) != nil || json.Unmarshal(prev, &old) != nil {
		return body
	}
	themed := map[string]bool{}
	for _, b := range old {
		if _, ok := b["themes"]; ok {
			themed[string(b["id"])] = true
		}
	}
	changed := false
	for _, b := range cur {
		if _, sent := b["themes"]; !sent && themed[string(b["id"])] {
			b["themes"], changed = json.RawMessage(`{}`), true
		}
	}
	if !changed {
		return body
	}
	return marshal(cur)
}

// merge returns the fields of a and b as one object; b wins.
func merge(a, b map[string]json.RawMessage) json.RawMessage {
	out := maps.Clone(a)
	if out == nil {
		out = map[string]json.RawMessage{}
	}
	maps.Copy(out, b)
	return marshal(out)
}

// marshal encodes v without HTML escaping: content is JSON, not HTML.
func marshal(v any) json.RawMessage {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		panic("transfer: encode: " + err.Error()) // only values built here
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
}

// normURL is the form an old address is matched in: host in lower case without "www.", the path without a trailing
// slash, the query kept, the scheme and the fragment dropped (an http link finds the https source, a link to
// www.old.site the source on old.site); "" when raw is not absolute.
func normURL(raw string) string {
	u := parseBase(raw)
	if u == nil {
		return ""
	}
	p := strings.TrimRight(u.Path, "/")
	if p == "" {
		p = "/"
	}
	out := strings.TrimPrefix(strings.ToLower(u.Host), "www.") + p
	if u.RawQuery != "" {
		out += "?" + u.RawQuery
	}
	return out
}
