package content

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"openholm.com/core/module"
)

// Shared fields: a top-level property of a type's schema marked "x-openholm-shared": true has one value per document,
// owned by the row in the site's default language. Rows in the other languages read it from that row at read time: its
// draft for draft reads, its live copy for live reads. When that source is missing (no row, a trashed row, a row or
// copy that is not live) the key is left out, so an unpublished value never shows. Values stored on the other rows are
// never read; writes through them only accept the current value and drop it (collection.Update), and Translate does
// not copy them. The schema check of such a row (Get's issues, publish) sees the same draft values as a draft read
// (sharedChecked).

// sharedMark is the schema keyword marking a shared field.
const sharedMark = "x-openholm-shared"

// sharedMarks returns the top-level properties of raw schema marked shared, sorted. Marks deeper in the schema are
// not shared fields.
func sharedMarks(raw []byte) ([]string, error) {
	var s struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, err
	}
	var out []string
	for name, prop := range s.Properties {
		var p map[string]json.RawMessage
		if json.Unmarshal(prop, &p) != nil { // a boolean schema has no marks
			continue
		}
		mark, ok := p[sharedMark]
		if !ok {
			continue
		}
		var on bool
		if err := json.Unmarshal(mark, &on); err != nil {
			return nil, fmt.Errorf("property %q: %s must be true or false", name, sharedMark)
		}
		if on {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out, nil
}

// SharedFields lists the fields of type typ shared by every language of a document ("x-openholm-shared"), sorted.
func (m *Module) SharedFields(typ string) []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return slices.Clone(m.shared[typ])
}

// sharedRow is one set of fields a read overlays: of document doc in locale, a live copy or a draft. fields is
// rewritten in place.
type sharedRow struct {
	doc, locale string
	live        bool
	fields      *json.RawMessage
}

// sharedSource is the shared fields of a document's default-language row: of its draft, and of its live copy
// (nil when not live).
type sharedSource struct {
	draft, live map[string]json.RawMessage
}

// maxSharedDocs bounds the document ids one source query names; past it the query reads the default-language rows of
// the whole type.
const maxSharedDocs = 500

// overlayShared gives every row of type typ on site siteID that is not in the site's default language the shared
// fields of its document's default-language row (see the package rules above). Default-language rows are left as
// they are. One query reads the sources of every document involved.
func (m *Module) overlayShared(ctx context.Context, siteID int64, typ string, rows []sharedRow) error {
	keys := m.SharedFields(typ)
	if len(keys) == 0 || len(rows) == 0 {
		return nil
	}
	s, err := m.site(ctx, siteID)
	if err != nil {
		return fmt.Errorf("content: shared fields: %w", err)
	}
	var docs []string
	seen := map[string]bool{}
	for _, r := range rows {
		if r.locale != s.DefaultLocale && r.fields != nil && !seen[r.doc] {
			seen[r.doc] = true
			docs = append(docs, r.doc)
		}
	}
	if len(docs) == 0 {
		return nil
	}
	src, err := m.sharedSources(ctx, siteID, typ, s.DefaultLocale, docs, keys)
	if err != nil {
		return err
	}
	for _, r := range rows {
		if r.locale == s.DefaultLocale || r.fields == nil {
			continue
		}
		from := src[r.doc].draft
		if r.live {
			from = src[r.doc].live
		}
		*r.fields = withShared(*r.fields, keys, from)
	}
	return nil
}

// sharedSources reads the shared fields keys of the default-language (locale) rows of docs outside the trash.
func (m *Module) sharedSources(ctx context.Context, siteID int64, typ, locale string, docs, keys []string) (map[string]sharedSource, error) {
	query := `SELECT doc_id, fields,
		CASE WHEN status = 'published' AND published_slug IS NOT NULL THEN published_fields END
		FROM content_entries WHERE site_id = ? AND type = ? AND locale = ? AND trashed_at IS NULL`
	args := []any{siteID, typ, locale}
	if len(docs) <= maxSharedDocs {
		query += ` AND doc_id IN (?` + strings.Repeat(`, ?`, len(docs)-1) + `)`
		for _, d := range docs {
			args = append(args, d)
		}
	}
	rows, err := m.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("content: shared fields: %w", err)
	}
	defer rows.Close()
	out := map[string]sharedSource{}
	for rows.Next() {
		var (
			doc, draft string
			live       *string
		)
		if err := rows.Scan(&doc, &draft, &live); err != nil {
			return nil, fmt.Errorf("content: shared fields: %w", err)
		}
		src := sharedSource{draft: pick(json.RawMessage(draft), keys)}
		if live != nil {
			src.live = pick(json.RawMessage(*live), keys)
		}
		out[doc] = src
	}
	return out, rows.Err()
}

// pick returns the members keys of fields object raw; none for malformed fields.
func pick(raw json.RawMessage, keys []string) map[string]json.RawMessage {
	var f map[string]json.RawMessage
	if json.Unmarshal(raw, &f) != nil {
		return nil
	}
	out := map[string]json.RawMessage{}
	for _, k := range keys {
		if v, ok := f[k]; ok {
			out[k] = v
		}
	}
	return out
}

// withShared returns fields object raw with each of keys set to its value in src, or removed when src has none.
// Fields that already agree are returned as they are; malformed ones too (nothing to overlay).
func withShared(raw json.RawMessage, keys []string, src map[string]json.RawMessage) json.RawMessage {
	var f map[string]json.RawMessage
	if json.Unmarshal(raw, &f) != nil || f == nil {
		return raw
	}
	changed := false
	for _, k := range keys {
		cur, has := f[k]
		v, ok := src[k]
		switch {
		case ok && (!has || !sameJSON(cur, v)):
			f[k] = v
			changed = true
		case !ok && has:
			delete(f, k)
			changed = true
		}
	}
	if !changed {
		return raw
	}
	return encodeFields(f)
}

// withoutShared returns fields object raw without keys; raw itself when it has none of them or is malformed.
func withoutShared(raw json.RawMessage, keys []string) json.RawMessage {
	var f map[string]json.RawMessage
	if json.Unmarshal(raw, &f) != nil || f == nil {
		return raw
	}
	n := len(f)
	for _, k := range keys {
		delete(f, k)
	}
	if len(f) == n {
		return raw
	}
	return encodeFields(f)
}

// encodeFields encodes a fields object without HTML escaping (fields are not HTML); members keep their bytes.
func encodeFields(f map[string]json.RawMessage) json.RawMessage {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(f); err != nil { // members decoded as valid JSON: cannot fail
		panic("content: encode fields: " + err.Error())
	}
	return json.RawMessage(bytes.TrimSuffix(b.Bytes(), []byte("\n")))
}

// sameJSON reports whether a and b are the same JSON value, whatever their spacing and member order.
func sameJSON(a, b json.RawMessage) bool {
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	return reflect.DeepEqual(x, y)
}

// overlayLive overlays live entries es of type typ on site siteID (Entry.Fields is their live copy).
func (m *Module) overlayLive(ctx context.Context, siteID int64, typ string, es []Entry) error {
	if len(es) == 0 || len(m.SharedFields(typ)) == 0 {
		return nil
	}
	rows := make([]sharedRow, len(es))
	for i := range es {
		rows[i] = sharedRow{doc: es[i].DocID, locale: es[i].Locale, live: true, fields: &es[i].Fields}
	}
	return m.overlayShared(ctx, siteID, typ, rows)
}

// overlayEntries overlays admin entries es of the collection's type: their drafts and live copies. A missing row
// (no fields) is skipped; titles follow the overlaid draft.
func (c collection) overlayEntries(ctx context.Context, siteID int64, es []module.Entry) error {
	if len(es) == 0 || len(c.m.SharedFields(c.typ)) == 0 {
		return nil
	}
	var rows []sharedRow
	for i := range es {
		e := &es[i]
		if e.ID == "" {
			continue
		}
		rows = append(rows, sharedRow{doc: e.DocID, locale: e.Locale, fields: &e.Fields})
		if e.Live != nil {
			rows = append(rows, sharedRow{doc: e.DocID, locale: e.Locale, live: true, fields: &e.Live.Fields})
		}
	}
	if err := c.m.overlayShared(ctx, siteID, c.typ, rows); err != nil {
		return err
	}
	tf := c.m.titleField(c.typ)
	for i := range es {
		if es[i].ID != "" {
			es[i].Title = titleOf(es[i].Fields, tf)
		}
	}
	return nil
}

// sharedChecked is the draft fields of st as the schema check sees them: in a language other than the default one,
// with the default-language draft's shared values, as a draft read shows them. A required shared field then never
// blocks a translation while the default language has it.
func (c collection) sharedChecked(ctx context.Context, st stored) (json.RawMessage, error) {
	fields := json.RawMessage(st.draft.fields)
	rows := []sharedRow{{doc: st.docID, locale: st.locale, fields: &fields}}
	if err := c.m.overlayShared(ctx, st.siteID, c.typ, rows); err != nil {
		return nil, err
	}
	return fields, nil
}

// dropShared applies the write rule to the fields of a draft of entry st: in the default language they are kept as
// they are; in another, a shared field equal to the default-language row's draft value is dropped (not stored) and
// a different one is refused at its pointer, naming the default language.
func (c collection) dropShared(ctx context.Context, st stored, fields string) (string, error) {
	keys := c.m.SharedFields(c.typ)
	if len(keys) == 0 {
		return fields, nil
	}
	s, err := c.m.site(ctx, st.siteID)
	if err != nil {
		return "", fmt.Errorf("content: shared fields: %w", err)
	}
	if st.locale == s.DefaultLocale {
		return fields, nil
	}
	sent := pick(json.RawMessage(fields), keys)
	if len(sent) == 0 {
		return fields, nil
	}
	src, err := c.m.sharedSources(ctx, st.siteID, c.typ, s.DefaultLocale, []string{st.docID}, keys)
	if err != nil {
		return "", err
	}
	cur := src[st.docID].draft
	var errs []module.FieldError
	for _, k := range keys {
		v, ok := sent[k]
		if !ok {
			continue
		}
		if want, has := cur[k]; !has || !sameJSON(v, want) {
			errs = append(errs, sharedError(k, s.DefaultLocale))
		}
	}
	if len(errs) > 0 {
		return "", module.ValidationError{Errors: errs}
	}
	return string(withoutShared(json.RawMessage(fields), keys)), nil
}

// sharedError refuses a changed value of shared field key on a row not in the default language.
func sharedError(key, defaultLocale string) module.FieldError {
	return module.FieldError{Pointer: "/fields/" + pointerToken(key), Message: "edited in " + defaultLocale}
}

// pointerToken escapes a member name for a JSON pointer (RFC 6901).
func pointerToken(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "~", "~0"), "/", "~1")
}
