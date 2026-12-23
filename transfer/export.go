package transfer

import (
	"archive/zip"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"

	"openholm.com/core/media"
	"openholm.com/core/module"
	"openholm.com/core/site"
	"openholm.com/modules/blocks"
)

// Export carries ordinary content between Openholm sites, not a faithful copy of a site: that is backup and restore.
// It writes every non-trashed entry of every content type but the taxonomy vocabularies, in every language, as a
// bundle zip to w:
//   - key "openholm:<doc_id>:<locale>"; translationOf the key of the document in the default language;
//   - source: the entry's live absolute address, none for an entry not live;
//   - the draft (the working copy) of each entry; the published state is not carried;
//   - terms by title, references and document links (docref) by key;
//   - the files the core's media index finds (media fields, image blocks, mediaref spans) as {src: "media/<pid>/<name>"},
//     with their originals under media/.
//
// What cannot travel is in the report: a term field without the taxonomy, a reference to an entry not exported, a
// file that cannot be read and any other media-looking value, a block naming a form. A problem never stops the
// export; the error is for a site that cannot be read, a bundle that cannot be written, or ctx ending (a cancelled
// run is an error, never a bundle with files missing), and w then holds no usable bundle.
func (m *Module) Export(ctx context.Context, siteID int64, w io.Writer) (Report, error) {
	s, err := m.r.Sites().ByID(ctx, siteID)
	if err != nil {
		return Report{}, fmt.Errorf("transfer: site %d: %w", siteID, err)
	}
	ex := &exporter{
		m: m, ctx: ctx, s: s, types: m.typeInfos(), zw: zip.NewWriter(w),
		schemas: map[string]json.RawMessage{}, blockSchemas: map[string]json.RawMessage{},
		docs: map[string]map[string]bool{}, files: map[string]fileResult{},
	}
	for _, p := range m.content.Provided() {
		ex.schemas[p.Name] = p.Schema
	}
	for typ, b := range m.content.BlockSchemas(s.Theme) {
		ex.blockSchemas[typ] = b.Schema
	}
	rep, err := ex.run()
	if err != nil {
		return Report{}, fmt.Errorf("transfer: export: %w", err)
	}
	return rep, nil
}

// exportItem is a line of entries.jsonl as an export writes it.
type exportItem struct {
	Key           string              `json:"key"`
	Type          string              `json:"type"`
	Locale        string              `json:"locale"`
	TranslationOf string              `json:"translationOf,omitempty"`
	Slug          string              `json:"slug,omitempty"`
	Source        string              `json:"source,omitempty"`
	Fields        json.RawMessage     `json:"fields,omitempty"`
	Terms         map[string][]string `json:"terms,omitempty"`
	Refs          map[string][]string `json:"refs,omitempty"`
	Media         map[string]MediaSrc `json:"media,omitempty"`
	Blocks        json.RawMessage     `json:"blocks,omitempty"`
}

// fileResult is a file of the library as the bundle carries it: its bundle path, or why it is not there.
type fileResult struct {
	src string
	why string // "" when src is set
}

// exported is an entry to export with the type it is of.
type exported struct {
	typ string
	e   module.Entry
}

// exporter is one run of Export.
type exporter struct {
	m            *Module
	ctx          context.Context
	s            site.Site
	types        map[string]typeInfo
	schemas      map[string]json.RawMessage // the fields schema of each type
	blockSchemas map[string]json.RawMessage // the data schema of each block type of the site's theme
	zw           *zip.Writer
	docs         map[string]map[string]bool // doc id -> the languages exported
	files        map[string]fileResult      // pid -> the file in the bundle
}

func (ex *exporter) run() (Report, error) {
	entries, err := ex.entries()
	if err != nil {
		return Report{}, err
	}
	manifestJSON := marshal(manifest{Format: formatName, Version: formatVersion, Site: site.Origin(cmp.Or(ex.s.PrimaryHost, ex.s.Host), "")})
	if err := ex.writeFile("bundle.json", append(manifestJSON, '\n'), zip.Deflate); err != nil {
		return Report{}, err
	}
	rep := Report{TermsCreated: []string{}, Items: []ItemReport{}, Problems: []Problem{}}
	var lines bytes.Buffer
	for _, x := range entries {
		if err := ex.ctx.Err(); err != nil {
			return Report{}, err
		}
		it, ir, err := ex.item(x)
		if err != nil {
			return Report{}, err
		}
		lines.Write(marshal(it))
		lines.WriteByte('\n')
		rep.Items = append(rep.Items, ir)
		rep.count(ir.Result)
	}
	if err := ex.ctx.Err(); err != nil {
		return Report{}, err
	}
	if err := ex.writeFile("entries.jsonl", lines.Bytes(), zip.Deflate); err != nil {
		return Report{}, err
	}
	if err := ex.zw.Close(); err != nil {
		return Report{}, err
	}
	return rep, nil
}

// entries lists what is exported: by type, then by language with the default first, in the order of the lists.
func (ex *exporter) entries() ([]exported, error) {
	locales := []string{ex.s.DefaultLocale}
	for _, l := range ex.s.Locales {
		if l.Code != ex.s.DefaultLocale {
			locales = append(locales, l.Code)
		}
	}
	var out []exported
	for _, p := range ex.m.content.Provided() {
		if strings.HasPrefix(p.Name, "taxonomy.") {
			continue // the vocabularies: terms travel as names
		}
		coll := ex.m.content.Collection(p.Name)
		for _, loc := range locales {
			rows, err := coll.List(ex.ctx, ex.s.ID, loc)
			if err != nil {
				return nil, err
			}
			for _, r := range rows {
				if r.ID == "" {
					continue // the document has no entry in this language
				}
				e, err := coll.Get(ex.ctx, ex.s.ID, r.ID)
				if errors.Is(err, module.ErrEntryNotFound) {
					continue // trashed since the list
				}
				if err != nil {
					return nil, err
				}
				out = append(out, exported{typ: p.Name, e: e})
				if ex.docs[e.DocID] == nil {
					ex.docs[e.DocID] = map[string]bool{}
				}
				ex.docs[e.DocID][e.Locale] = true
			}
		}
	}
	return out, nil
}

// itemKey is the bundle key of the entry of doc in locale.
func itemKey(doc, locale string) string { return "openholm:" + doc + ":" + locale }

// keyOf is the key a reference or a link to doc from an entry in locale is written with: the entry of doc in the
// same language, else the one in the default language, else any exported; ok is false for a document not exported.
// Every key of a document stands for the same document on import.
func (ex *exporter) keyOf(doc, locale string) (string, bool) {
	ls := ex.docs[doc]
	switch {
	case len(ls) == 0:
		return "", false
	case ls[locale]:
		return itemKey(doc, locale), true
	case ls[ex.s.DefaultLocale]:
		return itemKey(doc, ex.s.DefaultLocale), true
	}
	for _, l := range ex.s.Locales {
		if ls[l.Code] {
			return itemKey(doc, l.Code), true
		}
	}
	return itemKey(doc, slices.Sorted(maps.Keys(ls))[0]), true
}

// item writes one entry as a bundle line, with its files into the zip.
func (ex *exporter) item(x exported) (exportItem, ItemReport, error) {
	e, typ := x.e, x.typ
	ti := ex.types[typ]
	key := itemKey(e.DocID, e.Locale)
	ir := ItemReport{Key: key, Result: ResultExported, EntryID: e.ID}
	problem := func(code, msg string) { ir.Problems = append(ir.Problems, Problem{Key: key, Code: code, Message: msg}) }
	it := exportItem{Key: key, Type: typ, Locale: e.Locale, Slug: e.Slug}
	translation := e.Locale != ex.s.DefaultLocale
	if translation {
		it.TranslationOf = itemKey(e.DocID, ex.s.DefaultLocale)
	}
	if e.Live != nil {
		if href, ok := ex.m.content.URLOf(ex.ctx, ex.s.ID, typ, e.DocID, e.Locale); ok {
			it.Source = site.Origin(cmp.Or(ex.s.PrimaryHost, ex.s.Host), "") + href
		}
	}

	var fields map[string]any
	decodeNumbers(e.Fields, &fields)
	if fields == nil {
		fields = map[string]any{}
	}
	var body []any
	decodeNumbers(e.Blocks, &body)
	// A translation does not own the shared fields: the default language's entry carries them.
	if translation {
		for k := range ti.shared {
			delete(fields, k)
		}
	}
	// The files the core's media index finds, by the schemas of the type and of the blocks (or, in a block of a type
	// the theme does not offer, by their shape).
	root := map[string]any{"fields": fields, "blocks": body}
	for _, r := range media.Refs(ex.schemas[typ], ex.blockSchemas, marshal(fields), marshal(body)) {
		path := splitPointer(r.Path)
		if len(path) >= 2 && path[0] == "fields" && ti.fields[path[1]].kind == kindMedia {
			if len(path) == 2 && !r.Link {
				src, why, err := ex.file(r.PID)
				if err != nil {
					return it, ir, err
				}
				if src == "" {
					problem(CodeMediaNotExported, fmt.Sprintf("%s: %s; the field was left out", path[1], why))
					continue
				}
				if it.Media == nil {
					it.Media = map[string]MediaSrc{}
				}
				it.Media[path[1]] = MediaSrc{Src: src, Alt: r.Alt}
				continue
			}
			if r.Dark {
				problem(CodeMediaNotExported, fmt.Sprintf("%s: the dark version %s is not carried by a media field of a bundle", path[1], r.PID))
			}
			continue
		}
		node, _ := at(root, path).(map[string]any)
		if node == nil || node["id"] != r.PID {
			continue
		}
		src, why, err := ex.file(r.PID)
		if err != nil {
			return it, ir, err
		}
		if src == "" {
			// A link to the file goes, its text stays; a media value stays without its file, so the draft the
			// import makes shows what is missing, as this one does.
			if parent, _ := at(root, path[:len(path)-1]).(map[string]any); r.Link && parent != nil {
				delete(parent, "mediaref")
			} else {
				delete(node, "id")
			}
			problem(CodeMediaNotExported, fmt.Sprintf("%s: %s; left out", r.Path, why))
			continue
		}
		delete(node, "id")
		node["src"] = src
	}

	// Fields: the plain ones as they are, terms by title, references by key.
	plain := map[string]any{}
	for _, k := range slices.Sorted(maps.Keys(fields)) {
		v := fields[k]
		switch ti.fields[k].kind {
		case kindPlain:
			plain[k] = v
		case kindTerms:
			if len(refDocs(v)) == 0 {
				continue // no terms picked
			}
			if names := ex.terms(typ, k, e, problem); len(names) > 0 {
				if it.Terms == nil {
					it.Terms = map[string][]string{}
				}
				it.Terms[k] = names
			}
		case kindRef:
			var keys []string
			for _, doc := range refDocs(v) {
				if rk, ok := ex.keyOf(doc, e.Locale); ok {
					keys = append(keys, rk)
				} else {
					problem(CodeRefMissing, fmt.Sprintf("%s: the document %s is not exported (trashed, or of a type an export leaves out); left out", k, doc))
				}
			}
			if len(keys) > 0 {
				if it.Refs == nil {
					it.Refs = map[string][]string{}
				}
				it.Refs[k] = keys
			}
		}
	}
	for _, k := range slices.Sorted(maps.Keys(plain)) {
		ex.leftovers(plain[k], "/fields/"+escapeToken(k), problem)
	}
	if len(plain) > 0 {
		it.Fields = marshal(plain)
	}

	// Blocks: document links by key; what else cannot travel is reported.
	for i, b := range body {
		bm, ok := b.(map[string]any)
		if !ok {
			continue
		}
		where := "/blocks/" + strconv.Itoa(i) + "/data"
		data := bm["data"]
		walkMaps(data, func(x map[string]any) {
			ref, ok := x["docref"].(map[string]any)
			if !ok {
				return
			}
			doc, _ := ref["doc"].(string)
			if rk, ok := ex.keyOf(doc, e.Locale); ok {
				ref["doc"] = rk
				return
			}
			delete(x, "docref") // the text stays, as a link to nowhere renders
			problem(CodeRefMissing, fmt.Sprintf("%s: a link to the document %s, which is not exported; the text stays", where, doc))
		})
		typ, _ := bm["type"].(string)
		dm, _ := data.(map[string]any)
		if typ == blocks.GlobalType && dm != nil {
			// A global block's reference names its global block by key, as a document link does.
			if doc, _ := dm["doc"].(string); doc != "" {
				if rk, ok := ex.keyOf(doc, e.Locale); ok {
					dm["doc"] = rk
				} else {
					problem(CodeRefMissing, fmt.Sprintf("%s: a global block %s, which is not exported", where, doc))
				}
			}
		}
		for _, f := range formFields(ex.blockSchemas[typ]) {
			if id, ok := dm[f]; ok {
				problem(CodeFormMissing, fmt.Sprintf("%s: the %s block names the form %v; forms are not in a bundle, so the site it goes to needs a form with that id", where, typ, id))
			}
		}
		ex.leftovers(data, where, problem)
	}
	if len(body) > 0 {
		it.Blocks = marshal(body)
	}
	return it, ir, nil
}

// terms are the titles of the terms of field k of entry e, as its language shows them.
func (ex *exporter) terms(typ, k string, e module.Entry, problem func(code, msg string)) []string {
	if ex.m.tax == nil {
		problem(CodeTermsUnavailable, fmt.Sprintf("%s: the terms were left out: the export has no taxonomy", k))
		return nil
	}
	ts, err := ex.m.tax.TermsOf(ex.ctx, ex.s.ID, typ, k, e.Locale, e.Fields, false)
	if err != nil {
		problem(CodeTermsUnavailable, fmt.Sprintf("%s: the terms were left out: %v", k, err))
		return nil
	}
	var out []string
	for _, t := range ts {
		if t.Title != "" && !slices.Contains(out, t.Title) {
			out = append(out, t.Title)
		}
	}
	return out
}

// file puts the original of the site's file pid into the bundle once and returns its path there. A file that cannot
// be opened (not in the library, trashed, its original missing from the storage, the storage not answering) is
// src "" and why it is not carried: one file never stops an export, and nothing of it is in the zip yet. The error
// is a failure once the file's zip entry was started (the bundle is broken), or the run's context ending.
func (ex *exporter) file(pid string) (src, why string, err error) {
	if r, ok := ex.files[pid]; ok {
		return r.src, r.why, nil
	}
	body, name, err := ex.m.media.Open(ex.ctx, ex.s.ID, pid)
	if err != nil {
		if cerr := ex.ctx.Err(); cerr != nil {
			// Not a problem of the file: the run was cancelled, and every later file would fail the same way.
			return "", "", cerr
		}
		why = fmt.Sprintf("the file %s could not be read: %v", pid, err)
		if errors.Is(err, media.ErrNotFound) {
			why = fmt.Sprintf("the file %s is not in the library", pid)
		}
		ex.files[pid] = fileResult{why: why}
		return "", why, nil
	}
	defer body.Close()
	src = "media/" + pid + "/" + fileName(name)
	// The originals are compressed formats already: stored, not deflated again.
	w, err := ex.zw.CreateHeader(&zip.FileHeader{Name: src, Method: zip.Store})
	if err == nil {
		_, err = io.Copy(w, body)
	}
	if err != nil {
		return "", "", fmt.Errorf("file %s: %w", pid, err)
	}
	ex.files[pid] = fileResult{src: src}
	return src, "", nil
}

func (ex *exporter) writeFile(name string, data []byte, method uint16) error {
	w, err := ex.zw.CreateHeader(&zip.FileHeader{Name: name, Method: method})
	if err == nil {
		_, err = w.Write(data)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

// leftovers reports what in v still looks like a file of the site after the files the media index finds were
// rewritten: a media-shaped value no schema marks, an address of the core's file path. It stays as it is: on another
// site it names nothing.
func (ex *exporter) leftovers(v any, at string, problem func(code, msg string)) {
	var walk func(v any, p string)
	walk = func(v any, p string) {
		switch x := v.(type) {
		case map[string]any:
			if id, _ := x["id"].(string); media.ValidPID(id) {
				problem(CodeMediaNotExported, fmt.Sprintf("%s: %s looks like a file of the site, but nothing marks it as one; it is not carried", p, id))
			}
			for _, k := range slices.Sorted(maps.Keys(x)) {
				walk(x[k], p+"/"+escapeToken(k))
			}
		case []any:
			for i, e := range x {
				walk(e, p+"/"+strconv.Itoa(i))
			}
		case string:
			if strings.Contains(x, "/_media/") {
				problem(CodeMediaNotExported, fmt.Sprintf("%s: %s is the address of a file of the site; it is not carried", p, short(x)))
			}
		}
	}
	walk(v, at)
}

// formFields are the top-level members of a block's data that its schema marks as a form of the site.
func formFields(schema json.RawMessage) []string {
	var s struct {
		Properties map[string]struct {
			Widget string `json:"x-openholm-widget"`
		} `json:"properties"`
	}
	if len(schema) == 0 || json.Unmarshal(schema, &s) != nil {
		return nil
	}
	var out []string
	for _, k := range slices.Sorted(maps.Keys(s.Properties)) {
		if s.Properties[k].Widget == "form" {
			out = append(out, k)
		}
	}
	return out
}

// refDocs are the document ids of a reference or terms field's value: one id or a list.
func refDocs(v any) []string {
	switch x := v.(type) {
	case string:
		if x != "" {
			return []string{x}
		}
	case []any:
		var out []string
		for _, e := range x {
			if s, ok := e.(string); ok && s != "" {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

// walkMaps calls f with every object in v, outer ones first.
func walkMaps(v any, f func(map[string]any)) {
	switch x := v.(type) {
	case map[string]any:
		f(x)
		for _, k := range slices.Sorted(maps.Keys(x)) {
			walkMaps(x[k], f)
		}
	case []any:
		for _, e := range x {
			walkMaps(e, f)
		}
	}
}

// splitPointer splits a JSON pointer ("/fields/seo/image") into its unescaped tokens.
func splitPointer(p string) []string {
	if p == "" {
		return nil
	}
	parts := strings.Split(strings.TrimPrefix(p, "/"), "/")
	for i, s := range parts {
		parts[i] = strings.ReplaceAll(strings.ReplaceAll(s, "~1", "/"), "~0", "~")
	}
	return parts
}

// escapeToken escapes a member name for a JSON pointer.
func escapeToken(k string) string {
	return strings.ReplaceAll(strings.ReplaceAll(k, "~", "~0"), "/", "~1")
}

// at is the value at the tokens of a pointer in v; nil when there is none.
func at(v any, path []string) any {
	for _, tok := range path {
		switch x := v.(type) {
		case map[string]any:
			v = x[tok]
		case []any:
			i, err := strconv.Atoi(tok)
			if err != nil || i < 0 || i >= len(x) {
				return nil
			}
			v = x[i]
		default:
			return nil
		}
	}
	return v
}

// fileName is a file's display name as a safe last segment of a bundle path: no separators, no control characters,
// not "." or "..".
func fileName(name string) string {
	name = strings.Map(func(r rune) rune {
		if r == '/' || r == '\\' || isControl(r) {
			return '-'
		}
		return r
	}, strings.TrimSpace(name))
	if name == "" || name == "." || name == ".." {
		return "file"
	}
	return name
}
