package transfer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"

	"openholm.com/core/module"
	"openholm.com/core/site"
	"openholm.com/core/slug"
	"openholm.com/modules/content"
	"openholm.com/modules/taxonomy"
)

// ImportOptions tell Import where to write and how.
type ImportOptions struct {
	SiteID     int64
	By         int64       // the user the entries, terms and files are credited to; 0: none
	DryRun     bool        // check and plan only: nothing is written, uploaded or fetched
	Force      bool        // overwrite drafts edited since the import, and import again entries deleted since
	ShouldStop func() bool // checked between entries; nil = never
}

// ErrStopped is the error of an import that ShouldStop stopped between two entries. The report tells what was done.
var ErrStopped = errors.New("transfer: the import was stopped")

// slugMax caps the length of an address made from a title.
const slugMax = 80

// Import writes the items of b into a site as drafts: new keys are created, keys imported before are updated while
// their drafts were not edited since. It never publishes an entry; only the terms it creates go live. A problem of an
// item is in its report line and never stops the others; the error is for a run that could not start, or ErrStopped.
func (m *Module) Import(ctx context.Context, b Bundle, o ImportOptions) (Report, error) {
	s, err := m.r.Sites().ByID(ctx, o.SiteID)
	if err != nil {
		return Report{}, fmt.Errorf("transfer: site %d: %w", o.SiteID, err)
	}
	rows, err := m.loadItems(ctx, s.ID)
	if err != nil {
		return Report{}, err
	}
	imp := &importer{
		m: m, ctx: ctx, s: s, b: b, o: o, types: m.typeInfos(), rows: rows,
		byKey: map[string]*state{}, docs: map[string]target{}, sources: map[string]string{},
		media: map[string]mediaResult{}, froms: map[string]string{}, terms: map[string]bool{},
	}
	err = imp.run()
	return imp.report(), err
}

// fieldKind is what a field of a type holds, by the marks of its schema.
type fieldKind int

const (
	kindPlain fieldKind = iota
	kindTerms           // "x-openholm-terms": term doc ids, given by name in the bundle's terms
	kindRef             // "x-openholm-widget": "ref": document ids, given by key in refs
	kindMedia           // "x-openholm-widget": "media": {id, alt}, given by src in media
)

var kindNames = map[fieldKind]string{kindTerms: "terms", kindRef: "refs", kindMedia: "media"}

type fieldInfo struct {
	kind   fieldKind
	vocab  string   // terms
	single bool     // ref: one document (a string), not a list
	types  []string // ref: the types a value may name
}

// typeInfo is what the importer knows of a content type: its top-level fields and which are shared by every language.
type typeInfo struct {
	fields map[string]fieldInfo
	shared map[string]bool
}

// typeInfos reads the fields of every content type from its schema.
func (m *Module) typeInfos() map[string]typeInfo {
	out := map[string]typeInfo{}
	for _, p := range m.content.Provided() {
		var s struct {
			Properties map[string]json.RawMessage `json:"properties"`
		}
		_ = json.Unmarshal(p.Schema, &s) // a compiled schema; one without properties has no fields
		ti := typeInfo{fields: map[string]fieldInfo{}, shared: map[string]bool{}}
		for name, raw := range s.Properties {
			var prop struct {
				Type   json.RawMessage `json:"type"`
				Widget string          `json:"x-openholm-widget"`
				Terms  *struct {
					Vocabulary string `json:"vocabulary"`
				} `json:"x-openholm-terms"`
				Ref *struct {
					Types []string `json:"types"`
				} `json:"x-openholm-ref"`
			}
			_ = json.Unmarshal(raw, &prop) // a boolean schema is a plain field
			fi := fieldInfo{}
			switch {
			case prop.Terms != nil:
				fi = fieldInfo{kind: kindTerms, vocab: prop.Terms.Vocabulary}
			case prop.Widget == "ref" && prop.Ref != nil:
				fi = fieldInfo{kind: kindRef, single: string(prop.Type) == `"string"`, types: prop.Ref.Types}
			case prop.Widget == "media":
				fi = fieldInfo{kind: kindMedia}
			}
			ti.fields[name] = fi
		}
		for _, k := range m.content.SharedFields(p.Name) {
			ti.shared[k] = true
		}
		out[p.Name] = ti
	}
	return out
}

// target is an entry a key stands for: written in this run or imported before. A dry run's planned entries are
// placeholders, known to exist but without ids.
type target struct {
	typ, doc, entry string
	placeholder     bool
}

// state is one item of the bundle through the run.
type state struct {
	it     Item
	locale string
	base   *url.URL // the old page, for relative links and pictures; nil when unknown
	rep    ItemReport
	// written: the entry was saved in this run; entry is it as saved last, fields its fields without the refs (the
	// link pass adds them).
	written bool
	entry   module.Entry
	fields  map[string]json.RawMessage
	// cur is the draft of a key imported before, as the write pass found it; nil for a new one. lost counts the
	// pictures of the body that could not be taken in the write pass.
	cur  *module.Entry
	lost int
}

func (st *state) problem(code, msg string) {
	st.rep.Problems = append(st.rep.Problems, Problem{Key: st.it.Key, Line: st.it.Line, Code: code, Message: msg})
}

// finish gives the item its result; a problem with it, when code is not "".
func (st *state) finish(result, code, msg string) {
	st.rep.Result = result
	if code != "" {
		st.problem(code, msg)
	}
}

// importer is one run of Import.
type importer struct {
	m     *Module
	ctx   context.Context
	s     site.Site
	b     Bundle
	o     ImportOptions
	types map[string]typeInfo
	rows  map[string]itemRow // transfer_items of the site before the run

	items   []*state          // in the bundle's order
	byKey   map[string]*state // items by key
	docs    map[string]target // what each key stands for, as far as known
	sources map[string]string // normalised old URL (normURL) -> key
	media   map[string]mediaResult
	froms   map[string]string // redirect path -> key of the item that will redirect from it
	terms   map[string]bool   // Report.TermsCreated, seen
	created []string          // Report.TermsCreated
	linking bool              // the link pass runs: every key of the bundle that will be written is
}

func (imp *importer) stopped() bool { return imp.o.ShouldStop != nil && imp.o.ShouldStop() }

// halt is why the run ends before the next item, nil to go on: its context is done (the entries written so far stay,
// the rest is not attempted), or ShouldStop says so.
func (imp *importer) halt() error {
	if err := imp.ctx.Err(); err != nil {
		return fmt.Errorf("transfer: the import was cancelled: %w", err)
	}
	if imp.stopped() {
		return ErrStopped
	}
	return nil
}

func (imp *importer) translation(st *state) bool { return st.locale != imp.s.DefaultLocale }

func (imp *importer) run() error {
	for key, r := range imp.rows {
		imp.docs[key] = target{doc: r.DocID, entry: r.EntryID}
	}
	imp.check()
	// The write pass: every original before its translations.
	for _, originals := range []bool{true, false} {
		for _, st := range imp.items {
			if st.rep.Result != "" || imp.translation(st) == originals {
				continue
			}
			if err := imp.halt(); err != nil {
				return err
			}
			imp.write(st)
		}
	}
	// The link pass: every key is known now, so references and links between entries can be made.
	imp.linking = true
	for _, st := range imp.items {
		switch {
		case imp.o.DryRun && (st.rep.Result == ResultWouldCreate || st.rep.Result == ResultWouldUpdate || st.rep.Result == ResultUnchanged):
			imp.refs(st, true) // only to report the references that would be missing
		case st.written:
			if err := imp.halt(); err != nil {
				return err
			}
			imp.link(st)
		}
	}
	return nil
}

// report collects the result of the run; items that a stop left untouched are not in it.
func (imp *importer) report() Report {
	rep := Report{TermsCreated: imp.created, Items: []ItemReport{}, Problems: []Problem{}}
	if rep.TermsCreated == nil {
		rep.TermsCreated = []string{}
	}
	for _, st := range imp.items {
		if st.rep.Result == "" {
			continue
		}
		rep.Items = append(rep.Items, st.rep)
		rep.count(st.rep.Result)
	}
	return rep
}

// check is the first pass: each item against the site, and the bundle's translation links. An item that cannot be
// written is skipped here.
func (imp *importer) check() {
	def := imp.s.DefaultLocale
	for _, it := range imp.b.Items {
		st := &state{it: it, locale: it.Locale, rep: ItemReport{Key: it.Key}}
		if st.locale == "" {
			st.locale = def
		}
		st.base = parseBase(it.Source)
		if st.base == nil {
			st.base = parseBase(imp.b.Site)
		}
		imp.items = append(imp.items, st)
		imp.byKey[it.Key] = st
		if u := normURL(it.Source); u != "" {
			if _, dup := imp.sources[u]; !dup {
				imp.sources[u] = it.Key
			}
		}
		if t, ok := imp.docs[it.Key]; ok {
			t.typ = it.Type
			imp.docs[it.Key] = t
		}
	}
	for _, st := range imp.items {
		it := st.it
		if _, ok := imp.types[it.Type]; !ok {
			st.finish(ResultSkipped, CodeUnknownType, fmt.Sprintf("the site has no content type %q", it.Type))
			continue
		}
		if !imp.s.HasLocale(st.locale) {
			st.finish(ResultSkipped, CodeUnknownLocale, fmt.Sprintf("%q is not a language of the site", st.locale))
			continue
		}
		if !imp.translation(st) {
			if it.TranslationOf != "" {
				st.finish(ResultSkipped, CodeInvalidLine, fmt.Sprintf("an entry in the default language (%s) cannot be a translation", def))
			}
			continue
		}
		if it.TranslationOf == "" {
			st.finish(ResultSkipped, CodeMissingOriginal,
				fmt.Sprintf("an entry in %s needs translationOf: the key of its original in %s", st.locale, def))
			continue
		}
		if o, ok := imp.byKey[it.TranslationOf]; ok {
			switch {
			case o.locale != def:
				st.finish(ResultSkipped, CodeOriginalNotDflt,
					fmt.Sprintf("the original %q is in %s, not in the default language %s", o.it.Key, o.locale, def))
			case o.it.Type != it.Type:
				st.finish(ResultSkipped, CodeMissingOriginal, fmt.Sprintf("the original %q is a %s, not a %s", o.it.Key, o.it.Type, it.Type))
			}
			continue
		}
		if r, ok := imp.rows[it.TranslationOf]; ok {
			if r.Locale != def {
				st.finish(ResultSkipped, CodeOriginalNotDflt,
					fmt.Sprintf("the original %q is in %s, not in the default language %s", it.TranslationOf, r.Locale, def))
			}
			continue
		}
		st.finish(ResultSkipped, CodeMissingOriginal, fmt.Sprintf("no entry with key %q in the bundle or imported before", it.TranslationOf))
	}
}

// write is the second pass for one item: media, body, fields and terms, then the entry.
func (imp *importer) write(st *state) {
	it := st.it
	ctx := imp.ctx
	coll := imp.m.content.Collection(it.Type)
	row, known := imp.rows[it.Key]
	var cur module.Entry // the entry of a known key
	if known {
		e, err := coll.Get(ctx, imp.s.ID, row.EntryID)
		switch {
		case errors.Is(err, module.ErrEntryNotFound):
			// Neither a skip nor a forced import may leave the key standing for a document that is gone: the
			// references and links of other items would point at it.
			delete(imp.docs, it.Key)
			if !imp.o.Force {
				st.finish(ResultSkipped, CodeEditedSince, "the entry was deleted or moved to the trash since the import; --force imports it again")
				return
			}
			known = false
		case err != nil:
			st.finish(ResultFailed, CodeWriteFailed, err.Error())
			return
		case imp.hash(it.Type, e.Locale, e.Slug, e.Fields, e.Blocks) != row.Hash && !imp.o.Force:
			st.finish(ResultSkipped, CodeEditedSince, "the draft was edited since the import; --force overwrites it")
			return
		default:
			cur = e
			st.cur = &cur
		}
	}
	var orig target
	if !known && imp.translation(st) {
		o, ok := imp.docs[it.TranslationOf]
		if !ok || (o.entry == "" && !o.placeholder) {
			st.finish(ResultSkipped, CodeMissingOriginal, fmt.Sprintf("the original %q was not imported", it.TranslationOf))
			return
		}
		orig = o
	}

	st.fields = imp.fields(st)
	st.lost = 0
	body, probs := imp.body(st)
	st.rep.Problems = append(st.rep.Problems, probs...)
	fields := merge(st.fields, imp.refs(st, false))
	base := imp.slugBase(st)
	if known && st.lost > 0 && losesFiles(cur.Blocks, body) {
		// The pictures of the old site cannot be fetched again and the library no longer has them: the draft keeps
		// them rather than lose them to an update.
		st.finish(ResultSkipped, CodeMediaFailed, "the draft was left as it is: pictures of the body could not be taken again, "+
			"and the update would remove them from it; run the import again when they can be fetched")
		return
	}

	same := known && imp.unchanged(st, cur, fields, body, base)
	if imp.o.DryRun {
		imp.redirect(st, base) // only to report what would be refused
		switch {
		case same:
			st.finish(ResultUnchanged, "", "")
			return
		case known:
			st.finish(ResultWouldUpdate, "", "")
			return
		}
		imp.docs[it.Key] = target{typ: it.Type, placeholder: true}
		st.finish(ResultWouldCreate, "", "")
		return
	}

	var e module.Entry
	var err error
	result := ResultCreated
	switch {
	case same:
		// Nothing to write: the row below still follows the bundle (the old address may have changed).
		result, e = ResultUnchanged, cur
		if cur.Slug != base {
			st.problem(CodeSlugTaken, fmt.Sprintf("the address %q is taken; the entry has %q", base, cur.Slug))
		}
	case known:
		result = ResultUpdated
		e, err = imp.save(st, coll, cur, fields, copyIDs(body, cur.Blocks), base)
		if err != nil {
			st.finish(ResultFailed, CodeWriteFailed, err.Error())
			return
		}
	case !imp.translation(st):
		e, err = imp.withSlug(st, base, "", func(slug string) (module.Entry, error) {
			return coll.Create(ctx, module.SaveInput{SiteID: imp.s.ID, Locale: st.locale, Slug: slug, Fields: fields, Blocks: body, By: imp.o.By})
		})
		if err != nil {
			st.finish(ResultFailed, CodeWriteFailed, err.Error())
			return
		}
	default:
		tr, err := coll.Translate(ctx, imp.s.ID, orig.entry, st.locale, content.TranslateEmpty, imp.o.By)
		if err != nil {
			st.finish(ResultFailed, CodeWriteFailed, err.Error())
			return
		}
		if e, err = imp.save(st, coll, tr, fields, body, base); err != nil {
			imp.fail(st, coll, tr, err)
			return
		}
	}
	// The entry is written: announce it before its row, so a failure of the row (compensated below) never leaves the
	// media index and the taxonomy links behind a write they were not told of.
	if !same {
		imp.m.saved(ctx, it.Type, e)
	}
	err = imp.m.saveItem(ctx, imp.s.ID, itemRow{Key: it.Key, DocID: e.DocID, Locale: e.Locale, EntryID: e.ID,
		Hash: imp.hash(it.Type, e.Locale, e.Slug, e.Fields, e.Blocks), RedirectFrom: imp.redirect(st, e.Slug)})
	if err != nil {
		if result == ResultCreated {
			imp.fail(st, coll, e, err)
		} else {
			st.finish(ResultFailed, CodeWriteFailed, err.Error())
		}
		return
	}
	imp.issues(st, e)
	imp.docs[it.Key] = target{typ: it.Type, doc: e.DocID, entry: e.ID}
	st.written, st.entry = true, e
	st.rep.EntryID = e.ID
	st.finish(result, "", "")
}

// fail removes entry e that this run created for st, so a failed item leaves nothing behind (its pictures stay in the
// library, unused: the media trash handles them), and reports it. The clean-up ignores the cancellation of the run: a
// run cancelled right after a write is the case it exists for.
func (imp *importer) fail(st *state, coll module.Collection, e module.Entry, cause error) {
	msg := cause.Error()
	ctx := context.WithoutCancel(imp.ctx)
	var trashID string
	var gone []module.Entry
	var err error
	if e.Locale == imp.s.DefaultLocale {
		trashID, _, err = coll.DeleteDocument(ctx, imp.s.ID, e.ID, e.Version, imp.o.By)
	} else {
		trashID, err = coll.Delete(ctx, imp.s.ID, e.ID, e.Version, imp.o.By)
	}
	if err == nil {
		gone, err = coll.PurgeTrash(ctx, imp.s.ID, trashID)
	}
	for _, x := range gone {
		imp.m.deleted(ctx, st.it.Type, x) // the entry was announced as saved: its index rows go with it
	}
	if err != nil {
		msg += fmt.Sprintf("; the entry %s it left could not be removed: %v", e.ID, err)
	}
	st.finish(ResultFailed, CodeWriteFailed, msg)
}

// issues reports the schema problems of the draft written: it is imported all the same, and cannot be published
// before they are fixed.
func (imp *importer) issues(st *state, e module.Entry) {
	if len(e.Issues) == 0 {
		return
	}
	parts := make([]string, len(e.Issues))
	for i, fe := range e.Issues {
		parts[i] = fe.Pointer + ": " + fe.Message
	}
	st.problem(CodeInvalidFields, strings.Join(parts, "; "))
}

// link is the third pass for an entry written in this run: its references and links to the entries written after it.
// A failure leaves the entry as it is and is reported; a re-run tries again.
func (imp *importer) link(st *state) {
	body, probs := imp.body(st)
	for _, p := range probs {
		// The write pass reported the others; a link to an item that was not written is known only now.
		if p.Code == CodeRefMissing {
			st.rep.Problems = append(st.rep.Problems, p)
		}
	}
	fields := merge(st.fields, imp.refs(st, true))
	body = copyIDs(body, st.entry.Blocks)
	typ, e := st.it.Type, st.entry
	if imp.hash(typ, e.Locale, e.Slug, fields, body) == imp.hash(typ, e.Locale, e.Slug, e.Fields, e.Blocks) {
		return
	}
	coll := imp.m.content.Collection(typ)
	got, err := coll.Update(imp.ctx, e.ID, module.SaveInput{SiteID: imp.s.ID, Locale: e.Locale, Slug: e.Slug,
		Fields: fields, Blocks: clearThemes(body, e.Blocks), Version: e.Version, By: imp.o.By})
	if err == nil {
		// Announced before the hash is stored, as in the write pass: the entry is written whatever the row does.
		imp.m.saved(imp.ctx, typ, got)
		st.entry = got
		if st.rep.Result == ResultUnchanged {
			st.rep.Result = ResultUpdated // a reference to an entry new in this run changed it after all
		}
		err = imp.m.setHash(imp.ctx, imp.s.ID, st.it.Key, imp.hash(typ, got.Locale, got.Slug, got.Fields, got.Blocks))
	}
	if err != nil {
		st.problem(CodeWriteFailed, "references and links between entries were not saved: "+err.Error())
	}
}

// unchanged reports whether the draft cur of a known key already is what the write would make of fields and body: the
// same fields and blocks (with the ids of cur's blocks, as the write keeps them) at the address the write would pick.
func (imp *importer) unchanged(st *state, cur module.Entry, fields, body json.RawMessage, base string) bool {
	slug, err := imp.freeSlug(st, base, cur.ID)
	if err != nil || slug != cur.Slug {
		return false
	}
	typ := st.it.Type
	return imp.hash(typ, cur.Locale, slug, fields, copyIDs(body, cur.Blocks)) == imp.hash(typ, cur.Locale, cur.Slug, cur.Fields, cur.Blocks)
}

// freeSlug is the address withSlug tries first for an entry other than id: base, or the first of base-2, base-3… that
// no other entry of the type and language holds.
func (imp *importer) freeSlug(st *state, base, id string) (string, error) {
	for n := 1; n <= 100; n++ {
		cand := base
		if n > 1 {
			cand = fmt.Sprintf("%s-%d", base, n)
		}
		taken, err := imp.m.slugTaken(imp.ctx, imp.s.ID, st.it.Type, st.locale, cand, id)
		if err != nil {
			return "", err
		}
		if !taken {
			return cand, nil
		}
	}
	return "", fmt.Errorf("no free address for %q", base)
}

// save replaces the draft of entry x with fields and body, at the first free address from base.
func (imp *importer) save(st *state, coll module.Collection, x module.Entry, fields, body json.RawMessage, base string) (module.Entry, error) {
	return imp.withSlug(st, base, x.ID, func(slug string) (module.Entry, error) {
		return coll.Update(imp.ctx, x.ID, module.SaveInput{SiteID: imp.s.ID, Locale: x.Locale, Slug: slug,
			Fields: fields, Blocks: clearThemes(body, x.Blocks), Version: x.Version, By: imp.o.By})
	})
}

// withSlug calls write with base, or base-2, base-3… when another entry of the type and language (not id) holds it.
// A suffix is reported.
func (imp *importer) withSlug(st *state, base, id string, write func(slug string) (module.Entry, error)) (module.Entry, error) {
	for n := 1; n <= 100; n++ {
		cand := base
		if n > 1 {
			cand = fmt.Sprintf("%s-%d", base, n)
		}
		taken, err := imp.m.slugTaken(imp.ctx, imp.s.ID, st.it.Type, st.locale, cand, id)
		if err != nil {
			return module.Entry{}, err
		}
		if taken {
			continue
		}
		e, err := write(cand)
		var ve module.ValidationError
		if errors.As(err, &ve) && len(ve.Errors) == 1 && ve.Errors[0].Pointer == "/slug" {
			continue // reserved, a language code, or taken meanwhile
		}
		if err != nil {
			return module.Entry{}, err
		}
		if cand != base {
			st.problem(CodeSlugTaken, fmt.Sprintf("the address %q is taken; the entry has %q", base, cand))
		}
		return e, nil
	}
	return module.Entry{}, fmt.Errorf("no free address for %q", base)
}

// slugBase is the address the item asks for: its slug, or one made from it or from the title by the core rules. A
// slug as WordPress exports it is percent-encoded ("%d1%8f%d0%ba-…"): it is decoded first, so it is spelled in Latin
// like a title.
func (imp *importer) slugBase(st *state) string {
	from := st.it.Slug
	if dec, err := url.PathUnescape(from); err == nil {
		from = dec
	}
	if content.ValidSlug(from) {
		return from
	}
	if from == "" {
		var title string
		_ = json.Unmarshal(st.fields["title"], &title)
		from = title
	}
	if s := slug.Make(from, slugMax); s != "" {
		return s
	}
	return "entry"
}

// fields builds the fields of the item: its plain fields, media and terms. References come later (refs). In a
// translation the shared fields are left out: the original owns them.
func (imp *importer) fields(st *state) map[string]json.RawMessage {
	it := st.it
	ti := imp.types[it.Type]
	out := map[string]json.RawMessage{}
	// own says whether field k of the given kind is written here, reporting a field the type does not have as that.
	own := func(k string, kind fieldKind) (fieldInfo, bool) {
		fi, ok := ti.fields[k]
		switch {
		case !ok:
			st.problem(CodeUnknownField, fmt.Sprintf("%s has no field %q; dropped", it.Type, k))
			return fi, false
		case fi.kind != kind && fi.kind == kindPlain:
			st.problem(CodeUnknownField, fmt.Sprintf("%q is not a %s field of %s; dropped", k, kindNames[kind], it.Type))
			return fi, false
		case fi.kind != kind:
			st.problem(CodeUnknownField, fmt.Sprintf("%q is a %s field: give it in %q; dropped", k, kindNames[fi.kind], kindNames[fi.kind]))
			return fi, false
		}
		return fi, !(imp.translation(st) && ti.shared[k])
	}

	var plain map[string]json.RawMessage
	_ = json.Unmarshal(it.Fields, &plain) // an object or nothing: ReadBundle checked
	for _, k := range slices.Sorted(maps.Keys(plain)) {
		if _, ok := own(k, kindPlain); ok {
			out[k] = imp.fieldFiles(st, plain[k])
		}
	}
	for _, k := range slices.Sorted(maps.Keys(it.Media)) {
		if _, ok := own(k, kindMedia); !ok {
			continue
		}
		src := it.Media[k]
		pid, err := imp.mediaPID(st, k, src.Src)
		if err != nil {
			if old, ok := imp.draftMedia(st, k); ok {
				st.problem(CodeMediaFailed, fmt.Sprintf("%s: %s: %v; the draft keeps the picture it has", k, short(src.Src), err))
				out[k] = old
				continue
			}
			st.problem(CodeMediaFailed, fmt.Sprintf("%s: %s: %v", k, short(src.Src), err))
			continue
		}
		v := map[string]string{"id": pid}
		if src.Alt != "" {
			v["alt"] = src.Alt
		}
		out[k] = marshal(v)
	}
	for _, k := range slices.Sorted(maps.Keys(it.Terms)) {
		fi, ok := own(k, kindTerms)
		if !ok {
			continue
		}
		if imp.m.tax == nil {
			st.problem(CodeTermsUnavailable, fmt.Sprintf("%s: the terms were dropped: the import has no taxonomy", k))
			continue
		}
		res, err := imp.resolveTerms(st, k, fi.vocab, it.Terms[k])
		if err != nil {
			st.problem(CodeTermsUnavailable, fmt.Sprintf("%s: the terms were dropped: %v", k, err))
			continue
		}
		out[k] = marshal(dedupe(res.Docs))
		for _, name := range res.Created {
			if id := fi.vocab + ": " + name; !imp.terms[id] {
				imp.terms[id] = true
				imp.created = append(imp.created, id)
			}
			if imp.translation(st) {
				st.problem(CodeTermDefault, fmt.Sprintf("%s: the term %q had no %s row; one with the same title was made, to translate later",
					k, name, imp.s.DefaultLocale))
			}
		}
	}
	return out
}

// resolveTerms resolves the term names of field k. One bad name (too long, ambiguous) fails a call for all of them:
// the names are then resolved one by one, and only the bad ones are dropped and reported.
func (imp *importer) resolveTerms(st *state, k, vocab string, names []string) (taxonomy.ResolveResult, error) {
	res, err := imp.m.tax.Resolve(imp.ctx, imp.s, vocab, st.locale, names, imp.o.By, imp.o.DryRun)
	if err == nil || len(names) < 2 || errors.Is(err, taxonomy.ErrNotFound) {
		return res, err
	}
	res = taxonomy.ResolveResult{Created: []string{}}
	for _, name := range names {
		one, err := imp.m.tax.Resolve(imp.ctx, imp.s, vocab, st.locale, []string{name}, imp.o.By, imp.o.DryRun)
		if err != nil {
			st.problem(CodeTermsUnavailable, fmt.Sprintf("%s: the term %q was dropped: %v", k, short(name), err))
			continue
		}
		res.Docs = append(res.Docs, one.Docs...)
		res.Created = append(res.Created, one.Created...)
	}
	return res, nil
}

// fieldFiles takes the files of the bundle a plain field names below its top level (an export writes a media value
// in an object field, such as the social image of "seo", as {"src": "media/…"}) and gives each its pid.
func (imp *importer) fieldFiles(st *state, raw json.RawMessage) json.RawMessage {
	if !bytes.Contains(raw, []byte(`"media/`)) {
		return raw
	}
	var v any
	decodeNumbers(raw, &v)
	walkMaps(v, func(x map[string]any) {
		if p := imp.takeFile(st, x); p != nil {
			st.rep.Problems = append(st.rep.Problems, *p)
		}
	})
	return marshal(v)
}

// refs builds the reference fields of the item from the keys known so far. final reports the keys that stand for
// nothing; the write pass leaves them to the link pass, when every key of the bundle is known.
func (imp *importer) refs(st *state, final bool) map[string]json.RawMessage {
	it := st.it
	ti := imp.types[it.Type]
	out := map[string]json.RawMessage{}
	for _, k := range slices.Sorted(maps.Keys(it.Refs)) {
		fi, ok := ti.fields[k]
		if !ok || fi.kind != kindRef {
			if !final {
				st.problem(CodeUnknownField, fmt.Sprintf("%q is not a reference field of %s; dropped", k, it.Type))
			}
			continue
		}
		if imp.translation(st) && ti.shared[k] {
			continue
		}
		var docs []string
		for _, key := range it.Refs[k] {
			t, ok := imp.docs[key]
			switch {
			case !ok || (t.doc == "" && !t.placeholder):
				if final {
					st.problem(CodeRefMissing, fmt.Sprintf("%s: no entry with key %q in the bundle or imported before", k, key))
				}
			case t.typ != "" && len(fi.types) > 0 && !slices.Contains(fi.types, t.typ):
				if final {
					st.problem(CodeRefMissing, fmt.Sprintf("%s: %q is a %s; the field takes %s", k, key, t.typ, strings.Join(fi.types, ", ")))
				}
			default:
				docs = append(docs, t.doc)
			}
		}
		switch {
		case len(docs) == 0:
		case fi.single:
			out[k] = marshal(docs[0])
		default:
			out[k] = marshal(dedupe(docs))
		}
	}
	return out
}

func dedupe(s []string) []string {
	out := make([]string, 0, len(s))
	for _, v := range s {
		if !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}

// parseBase is raw as the base address of a body: an absolute http(s) URL, else nil.
func parseBase(raw string) *url.URL {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return nil
	}
	return u
}
