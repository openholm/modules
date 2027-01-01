package content

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"

	"openholm.com/core/db"
	"openholm.com/core/module"
	"openholm.com/modules/blocks"
)

// reservedSlugs cannot be used by editable entries: they collide with the admin.
var reservedSlugs = []string{"admin"}

// BlockSchemas returns the block types editors may use on a site with theme, for module.CollectionDef.Blocks.
func (m *Module) BlockSchemas(theme string) map[string]module.BlockSchema {
	return m.blocks.SchemasFor(theme)
}

// Collection returns the editable collection of a defined type. It panics when the type
// is not defined: that is a programming error at Register.
func (m *Module) Collection(typ string) module.Collection {
	if _, ok := m.schema(typ); !ok {
		panic(fmt.Sprintf("content: collection for undefined type %q", typ))
	}
	return collection{m: m, typ: typ}
}

// collection implements module.Collection over content_entries for one type.
//
// The slug, fields and blocks of a row are the working draft; published_* hold the live
// copy. Every write is conditional on the client's version (updated_at) and yields a new one.
type collection struct {
	m   *Module
	typ string
}

const collCols = `id, doc_id, site_id, locale, slug, status, fields, blocks, created_by, updated_by, updated_by_token,
	created_at, updated_at, published_at, last_published_at,
	published_slug, published_fields, published_blocks, published_version, draft_changed,
	COALESCE(source_locale, ''), COALESCE(source_version, 0)`

func (c collection) scan(row interface{ Scan(...any) error }, withBlocks bool) (module.Entry, error) {
	var (
		e                                    module.Entry
		fields, blocksJSON, created, updated string
		published, lastPublished             sql.NullString
		liveSlug, liveFields, liveBlocks     sql.NullString
		createdBy, updatedBy, updatedByToken sql.NullInt64
		liveVersion                          sql.NullInt64
		changed                              bool
	)
	if err := row.Scan(&e.ID, &e.DocID, &e.SiteID, &e.Locale, &e.Slug, &e.Status, &fields, &blocksJSON,
		&createdBy, &updatedBy, &updatedByToken, &created, &updated, &published, &lastPublished,
		&liveSlug, &liveFields, &liveBlocks, &liveVersion, &changed, &e.SourceLocale, &e.SourceVersion); err != nil {
		return module.Entry{}, err
	}
	e.Fields = json.RawMessage(fields)
	if withBlocks {
		e.Blocks = json.RawMessage(blocksJSON)
	}
	e.CreatedBy, e.UpdatedBy, e.UpdatedByToken = int64Ptr(createdBy), int64Ptr(updatedBy), int64Ptr(updatedByToken)
	var err error
	if e.CreatedAt, err = parseTime(created); err != nil {
		return module.Entry{}, err
	}
	if e.UpdatedAt, err = parseTime(updated); err != nil {
		return module.Entry{}, err
	}
	if e.PublishedAt, err = timePtr(published); err != nil {
		return module.Entry{}, err
	}
	if e.LastPublishedAt, err = timePtr(lastPublished); err != nil {
		return module.Entry{}, err
	}
	if liveSlug.Valid {
		e.Live = &module.LiveCopy{Slug: liveSlug.String, Fields: json.RawMessage(liveFields.String)}
		if withBlocks {
			e.Live.Blocks = json.RawMessage(liveBlocks.String)
		}
		e.Changed = changed
		e.PublishedVersion = int(liveVersion.Int64)
	}
	e.Version = updated
	e.Title = titleOf(e.Fields, c.m.titleField(c.typ))
	return e, nil
}

func int64Ptr(n sql.NullInt64) *int64 {
	if !n.Valid {
		return nil
	}
	return &n.Int64
}

func timePtr(s sql.NullString) (*time.Time, error) {
	if !s.Valid {
		return nil, nil
	}
	t, err := parseTime(s.String)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

func (m *Module) titleField(typ string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.titles[typ]
}

// titleOf returns the string value of field in the fields object, or "".
func titleOf(fields json.RawMessage, field string) string {
	var f map[string]json.RawMessage
	if json.Unmarshal(fields, &f) != nil {
		return ""
	}
	var s string
	if json.Unmarshal(f[field], &s) != nil {
		return ""
	}
	return s
}

// List implements module.Collection: one row per document in locale, with its languages. A
// document with no entry in locale, when locale is a language of the site, is a "missing" row
// carrying the document's title in the default language. Blocks and issues are left out. Shared fields
// are the default language's (shared.go).
func (c collection) List(ctx context.Context, siteID int64, locale string) ([]module.Entry, error) {
	rows, err := c.m.db.QueryContext(ctx,
		`SELECT `+collCols+` FROM content_entries WHERE site_id = ? AND type = ? AND trashed_at IS NULL
		 ORDER BY doc_id, locale`,
		siteID, c.typ)
	if err != nil {
		return nil, fmt.Errorf("content: list: %w", err)
	}
	defer rows.Close()
	var docs [][]module.Entry // entries grouped by document
	for rows.Next() {
		e, err := c.scan(rows, false)
		if err != nil {
			return nil, fmt.Errorf("content: list: %w", err)
		}
		if n := len(docs); n > 0 && docs[n-1][0].DocID == e.DocID {
			docs[n-1] = append(docs[n-1], e)
		} else {
			docs = append(docs, []module.Entry{e})
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("content: list: %w", err)
	}
	out := []module.Entry{}
	if len(docs) == 0 {
		return out, nil
	}
	s, err := c.m.site(ctx, siteID)
	if err != nil {
		return nil, fmt.Errorf("content: list: %w", err)
	}
	type row struct {
		e   module.Entry
		key string // sort key: the row's slug, or the document's for a missing row
	}
	var rs []row
	for _, group := range docs {
		ref := representative(s, group)
		e, ok := inLocale(group, locale)
		if !ok {
			if !s.HasLocale(locale) {
				continue
			}
			e = module.Entry{DocID: ref.DocID, SiteID: siteID, Locale: locale, Status: StatusMissing, Title: ref.Title}
		}
		decorate(s, &e, group)
		rs = append(rs, row{e, cmp.Or(e.Slug, ref.Slug)})
	}
	slices.SortStableFunc(rs, func(a, b row) int { return cmp.Compare(a.key, b.key) })
	for _, r := range rs {
		out = append(out, r.e)
	}
	if err := c.overlayEntries(ctx, siteID, out); err != nil {
		return nil, fmt.Errorf("content: list: %w", err)
	}
	return out, nil
}

// Get implements module.Collection. Issues are checked against the type's schema now, so
// a schema change shows on the next read; warnings against the site's themes now, so a theme switch does too.
// Shared fields of the draft and the live copy are the default language's (shared.go); issues are
// those of that draft, the one a publish checks.
func (c collection) Get(ctx context.Context, siteID int64, id string) (module.Entry, error) {
	e, err := c.scan(c.m.db.QueryRowContext(ctx,
		`SELECT `+collCols+` FROM content_entries WHERE id = ? AND site_id = ? AND type = ? AND trashed_at IS NULL`,
		id, siteID, c.typ), true)
	if errors.Is(err, sql.ErrNoRows) {
		return module.Entry{}, module.ErrEntryNotFound
	}
	if err != nil {
		return module.Entry{}, fmt.Errorf("content: get: %w", err)
	}
	s, err := c.m.site(ctx, siteID)
	if err != nil {
		return module.Entry{}, fmt.Errorf("content: get: %w", err)
	}
	e.Warnings = c.warnings(c.m.shownIn(s), e.Blocks)
	if err := c.withLanguages(ctx, &e); err != nil {
		return module.Entry{}, err
	}
	es := []module.Entry{e}
	if err := c.overlayEntries(ctx, siteID, es); err != nil {
		return module.Entry{}, fmt.Errorf("content: get: %w", err)
	}
	var warns []module.FieldError
	// The draft a publish checks (sharedChecked).
	es[0].Issues, warns = c.issues(c.m.shownIn(s), es[0].Fields, es[0].Blocks)
	es[0].Warnings = append(es[0].Warnings, warns...)
	es[0].Warnings = append(es[0].Warnings, c.m.adviceOn(ctx, s, c.typ, es[0])...)
	return es[0], nil
}

// CheckLive implements module.LiveChecker: runs the same theme, schema and AddWarnings checks as Get on the entry's
// published copy, with the default language's live shared fields overlaid.
func (c collection) CheckLive(ctx context.Context, siteID int64, id string) (issues, warnings []module.FieldError, ok bool, err error) {
	e, err := c.scan(c.m.db.QueryRowContext(ctx,
		`SELECT `+collCols+` FROM content_entries WHERE id = ? AND site_id = ? AND type = ? AND trashed_at IS NULL`,
		id, siteID, c.typ), true)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, false, module.ErrEntryNotFound
	}
	if err != nil {
		return nil, nil, false, fmt.Errorf("content: check live: %w", err)
	}
	if e.Live == nil {
		return nil, nil, false, nil
	}
	s, err := c.m.site(ctx, siteID)
	if err != nil {
		return nil, nil, false, fmt.Errorf("content: check live: %w", err)
	}
	es := []module.Entry{e}
	if err := c.overlayEntries(ctx, siteID, es); err != nil {
		return nil, nil, false, fmt.Errorf("content: check live: %w", err)
	}
	live := es[0]
	live.Slug, live.Fields, live.Blocks = live.Live.Slug, live.Live.Fields, live.Live.Blocks
	live.Title = titleOf(live.Fields, c.m.titleField(c.typ))
	themes := c.m.shownIn(s)
	warnings = c.warnings(themes, live.Blocks)
	issues, more := c.issues(themes, live.Fields, live.Blocks)
	warnings = append(warnings, more...)
	warnings = append(warnings, c.m.adviceOn(ctx, s, c.typ, live)...)
	return issues, warnings, true, nil
}

// checked is an input that passed the structural check, ready to store.
type checked struct {
	fields, blocks string
	themed         map[string]bool // ids of the blocks sent with the themes key (keepThemes)
}

// check refuses what a draft cannot hold: a bad slug, fields that are not an object, blocks
// that are not an array of {id?, type, data, anchor?} objects, and bad or duplicate block ids.
// Schema problems are not checked here: they are issues of the stored draft. Unknown block
// types are kept as sent.
func (c collection) check(in module.SaveInput) (checked, error) {
	var errs []module.FieldError
	add := func(ptr, msg string) { errs = append(errs, module.FieldError{Pointer: ptr, Message: msg}) }

	switch {
	case slices.Contains(reservedSlugs, in.Slug):
		add("/slug", "reserved")
	case !slugRe.MatchString(in.Slug):
		add("/slug", "use lowercase letters, digits and single hyphens")
	}

	fieldsRaw := in.Fields
	if len(fieldsRaw) == 0 {
		fieldsRaw = json.RawMessage(`{}`)
	}
	var obj map[string]json.RawMessage
	// A literal null decodes without error into a nil map; only an object is accepted.
	if err := json.Unmarshal(fieldsRaw, &obj); err != nil || obj == nil {
		add("/fields", "must be an object")
	}

	blocksRaw := in.Blocks
	if len(blocksRaw) == 0 {
		blocksRaw = json.RawMessage(`[]`)
	}
	var items []json.RawMessage
	if err := json.Unmarshal(blocksRaw, &items); err != nil || items == nil {
		add("/blocks", "must be an array of blocks")
	}
	seen := map[string]bool{}
	var missing []int // blocks that get a generated id
	renamed := false  // a block's deprecated type or fields got their current names, or empty themes were dropped
	themed := map[string]bool{}
	for i, raw := range items {
		ptr := fmt.Sprintf("/blocks/%d", i)
		cleaned, sent, ok := cleanBlockThemes(raw)
		if !ok {
			add(ptr+"/themes", "must be texts by theme and field")
			continue
		}
		if !bytes.Equal(cleaned, raw) {
			raw, items[i], renamed = cleaned, cleaned, true
		}
		var b blocks.Block
		if err := json.Unmarshal(raw, &b); err != nil {
			add(ptr, "must be an object with a type and data")
			continue
		}
		if b.Type == "" {
			add(ptr+"/type", "required")
			continue
		}
		if len(b.Data) == 0 {
			add(ptr+"/data", "required")
		} else if c.m.blocks.Rewrite(in.SiteID, &b) {
			c.rewrite(items, i, b)
			renamed = true
		}
		switch {
		case b.ID == "":
			missing = append(missing, i)
		case seen[b.ID]:
			add(ptr+"/id", "duplicate id")
		default:
			seen[b.ID] = true
			themed[b.ID] = sent
			// A block without a type is checked for its id only.
			for _, fe := range c.m.blocks.Check(blocks.Block{ID: b.ID}) {
				add(ptr+fe.Pointer, fe.Message)
			}
		}
	}

	if len(errs) > 0 {
		return checked{}, module.ValidationError{Errors: errs}
	}
	if len(missing) > 0 || renamed {
		// Re-encoding keeps every property of the block as sent; only the id is added (and current names, rewrite).
		for _, i := range missing {
			var obj map[string]json.RawMessage
			if err := json.Unmarshal(items[i], &obj); err != nil {
				return checked{}, fmt.Errorf("content: block %d: %w", i, err)
			}
			obj["id"], _ = json.Marshal(newBlockID(seen))
			items[i], _ = json.Marshal(obj)
		}
		// Joined by hand: json.Marshal would compact the blocks that are kept as sent.
		var buf bytes.Buffer
		buf.WriteByte('[')
		for i, it := range items {
			if i > 0 {
				buf.WriteByte(',')
			}
			buf.Write(it)
		}
		buf.WriteByte(']')
		blocksRaw = buf.Bytes()
	}
	return checked{fields: string(fieldsRaw), blocks: string(blocksRaw), themed: themed}, nil
}

// rewrite puts b's type and data into the block items[i] (an object: it decoded into b), keeping its other
// properties as sent.
func (c collection) rewrite(items []json.RawMessage, i int, b blocks.Block) {
	var obj map[string]json.RawMessage
	if json.Unmarshal(items[i], &obj) != nil {
		return
	}
	obj["type"], _ = json.Marshal(b.Type)
	obj["data"] = b.Data
	if len(b.Themes) > 0 {
		obj["themes"], _ = json.Marshal(b.Themes)
	}
	items[i], _ = json.Marshal(obj)
}

// issues returns the schema problems of a stored draft on a site shown in themes, with the pointers a refused write
// would carry: errs stop a publish; warns are those inside a field or a block none of the themes uses or
// renders, which the site never shows.
func (c collection) issues(themes []string, fields, blocksJSON json.RawMessage) (errs, warns []module.FieldError) {
	var f any
	if err := json.Unmarshal(fields, &f); err != nil {
		errs = append(errs, module.FieldError{Pointer: "/fields", Message: "not valid JSON"})
	} else {
		schema, _ := c.m.schema(c.typ)
		unused := c.m.unusedFields(themes, c.typ)
		for _, fe := range blocks.PointerErrors(schema.Validate(f), schema.Schema, "/fields") {
			if under(fe.Pointer, "/fields", unused) {
				warns = append(warns, fe)
			} else {
				errs = append(errs, fe)
			}
		}
	}
	var items []blocks.Block
	_ = json.Unmarshal(blocksJSON, &items) // stored blocks passed the structural check
	for i, b := range items {
		// A type nothing in the build defines (an API caller's typo, a module no longer built) is kept as sent but
		// stops the publish: no site renders it. Blocks of another compiled theme are only warned about.
		if c.m.blocks.Unknown(b) {
			errs = append(errs, module.FieldError{Pointer: fmt.Sprintf("/blocks/%d/type", i),
				Message: fmt.Sprintf("Unknown block type %q — remove the block to publish", b.Type)})
		}
		unsupported, unused := c.m.blocks.UnsupportedInAll(themes, b), c.m.blocks.UnusedInAll(themes, b)
		for _, fe := range c.m.blocks.Check(b) {
			fe := module.FieldError{Pointer: fmt.Sprintf("/blocks/%d%s", i, fe.Pointer), Message: fe.Message}
			if unsupported || under(fe.Pointer, fmt.Sprintf("/blocks/%d/data", i), unused) {
				warns = append(warns, fe)
			} else {
				errs = append(errs, fe)
			}
		}
		textErrs, textWarns := c.themeIssues(themes, i, b)
		errs, warns = append(errs, textErrs...), append(warns, textWarns...)
	}
	return errs, warns
}

// warnings returns what publishing a draft on a site shown in themes should know without being refused: each block of
// a compiled theme that is none of them, or of a module type none of them renders, kept in the content but not shown
// on the site.
func (c collection) warnings(themes []string, blocksJSON json.RawMessage) []module.FieldError {
	var out []module.FieldError
	var items []blocks.Block
	_ = json.Unmarshal(blocksJSON, &items) // stored blocks passed the structural check
	for i, b := range items {
		if name := c.m.blocks.UnavailableInAll(themes, b); name != "" {
			out = append(out, module.FieldError{Pointer: fmt.Sprintf("/blocks/%d", i),
				Message: fmt.Sprintf("Block from theme %s — not available with the current theme", name)})
		} else if c.m.blocks.UnsupportedInAll(themes, b) {
			out = append(out, unsupportedWarning(i, b.Type))
		}
	}
	return out
}

var errSlugTaken = module.ValidationError{Errors: []module.FieldError{{Pointer: "/slug", Message: "address taken"}}}

// stamp returns the time of a write after prev: the clock, or one nanosecond past prev when
// the clock did not move, so the stored version always changes.
func (m *Module) stamp(prev string) (string, error) {
	now := m.now().UTC()
	if prev != "" {
		p, err := parseTime(prev)
		if err != nil {
			return "", err
		}
		if !now.After(p) {
			now = p.Add(time.Nanosecond)
		}
	}
	return now.Format(timeFormat), nil
}

// Addresses implements module.Addresser: each entry's Path by its draft slug, or what the type's AdminPaths gives
// for it; "" for a missing row and for every entry of a type without a Path.
func (c collection) Addresses(ctx context.Context, siteID int64, entries []module.Entry) []string {
	c.m.mu.RLock()
	rule, hook := c.m.paths[c.typ], c.m.admins[c.typ]
	c.m.mu.RUnlock()
	out := make([]string, len(entries))
	if rule == nil {
		return out
	}
	var given []string
	if hook != nil {
		es := make([]Entry, len(entries))
		for i, e := range entries {
			es[i] = Entry{ID: e.ID, SiteID: e.SiteID, Type: c.typ, Locale: e.Locale, Slug: e.Slug, Status: e.Status, DocID: e.DocID}
		}
		given = hook(ctx, siteID, es)
	}
	for i, e := range entries {
		switch {
		case e.ID == "":
		case i < len(given) && given[i] != "":
			out[i] = given[i]
		default:
			out[i] = rule(e.Slug)
		}
	}
	return out
}

// AddressBase implements module.Addresser: the type's Path of an empty slug ("/blog/"); "" without a Path.
func (c collection) AddressBase() string { return c.m.Path(c.typ, "") }

// checkSave runs the type's Check on a save of an entry of document doc ("" for a new one).
func (c collection) checkSave(ctx context.Context, siteID int64, doc, fields string) error {
	c.m.mu.RLock()
	hook := c.m.checks[c.typ]
	c.m.mu.RUnlock()
	if hook == nil {
		return nil
	}
	if errs := hook(ctx, siteID, doc, json.RawMessage(fields)); len(errs) > 0 {
		return module.ValidationError{Errors: errs}
	}
	return nil
}

// Create implements module.Collection.
func (c collection) Create(ctx context.Context, in module.SaveInput) (module.Entry, error) {
	if in.Locale == "" {
		return module.Entry{}, errors.New("content: locale is required")
	}
	ck, err := c.check(in)
	if err != nil {
		return module.Entry{}, err
	}
	if err := c.checkSave(ctx, in.SiteID, "", ck.fields); err != nil {
		return module.Entry{}, err
	}
	s, err := c.m.site(ctx, in.SiteID)
	if err != nil {
		return module.Entry{}, fmt.Errorf("content: create: %w", err)
	}
	if in.Locale != s.DefaultLocale {
		return module.Entry{}, module.ValidationError{Errors: []module.FieldError{{Pointer: "/locale",
			Message: fmt.Sprintf("a new page starts in the site's default language (%s); add other languages as translations", s.DefaultLocale)}}}
	}
	if err := c.localeClash(s, in.Locale, in.Slug); err != nil {
		return module.Entry{}, err
	}
	id, err := uuid.NewV7()
	if err != nil {
		return module.Entry{}, err
	}
	if taken, err := c.m.liveSlugTaken(ctx, in.SiteID, c.typ, in.Locale, in.Slug, id.String()); err != nil {
		return module.Entry{}, err
	} else if taken {
		return module.Entry{}, errSlugTaken
	}
	now, err := c.m.stamp("")
	if err != nil {
		return module.Entry{}, err
	}
	_, err = c.m.db.ExecContext(ctx,
		`INSERT INTO content_entries (id, doc_id, site_id, type, locale, slug, status, fields, blocks, created_at, updated_at, created_by, updated_by, created_by_token, updated_by_token)
		 VALUES (?, ?, ?, ?, ?, ?, 'draft', ?, ?, ?, ?, ?, ?, ?, ?)`,
		id.String(), id.String(), in.SiteID, c.typ, in.Locale, in.Slug, ck.fields, ck.blocks, now, now, in.By, in.By,
		tokenArg(ctx), tokenArg(ctx))
	if db.IsUnique(err, "") {
		return module.Entry{}, errSlugTaken
	}
	if err != nil {
		return module.Entry{}, fmt.Errorf("content: create: %w", err)
	}
	return c.Get(ctx, in.SiteID, id.String())
}

// Update implements module.Collection. It replaces the draft; the live copy, the status and
// the publication times are kept. Shared fields sent for a language other than the default
// one follow dropShared.
func (c collection) Update(ctx context.Context, id string, in module.SaveInput) (module.Entry, error) {
	st, err := c.loadAt(ctx, in.SiteID, id, in.Version)
	if err != nil {
		return module.Entry{}, err
	}
	ck, err := c.check(in)
	if err != nil {
		return module.Entry{}, err
	}
	if err := c.renameClash(ctx, st, in.Slug); err != nil {
		return module.Entry{}, err
	}
	if taken, err := c.m.liveSlugTaken(ctx, in.SiteID, c.typ, "", in.Slug, id); err != nil {
		return module.Entry{}, err
	} else if taken {
		return module.Entry{}, errSlugTaken
	}
	s, err := c.m.site(ctx, in.SiteID)
	if err != nil {
		return module.Entry{}, fmt.Errorf("content: update: %w", err)
	}
	c.keepUnused(c.m.shownIn(s), st.draft, &ck)
	c.keepThemes(st.draft, &ck)
	if ck.fields, err = c.dropShared(ctx, st, ck.fields); err != nil {
		return module.Entry{}, err
	}
	if err := c.checkSave(ctx, in.SiteID, st.docID, ck.fields); err != nil {
		return module.Entry{}, err
	}
	by := in.By
	return c.writeDraft(ctx, st, draft{in.Slug, ck.fields, ck.blocks}, &by, false, nil)
}

// documentEntries are the entries of document docID outside the trash, every language, without issues or languages.
func (c collection) documentEntries(ctx context.Context, q queryer, siteID int64, docID string) ([]module.Entry, error) {
	rows, err := q.QueryContext(ctx,
		`SELECT `+collCols+` FROM content_entries WHERE site_id = ? AND type = ? AND doc_id = ? AND trashed_at IS NULL
		 ORDER BY locale`,
		siteID, c.typ, docID)
	if err != nil {
		return nil, fmt.Errorf("content: document entries: %w", err)
	}
	defer rows.Close()
	var out []module.Entry
	for rows.Next() {
		e, err := c.scan(rows, true)
		if err != nil {
			return nil, fmt.Errorf("content: document entries: %w", err)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
