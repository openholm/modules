package content

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/google/uuid"

	"openholm.com/core/db"
	"openholm.com/modules/blocks"
)

var slugRe = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// Entry statuses.
const (
	StatusDraft     = "draft"
	StatusPublished = "published"
	StatusMissing   = "missing" // a document with no entry in a language (list rows and chips only)
)

// Entry is one stored content entry.
type Entry struct {
	ID          string // UUID v7
	SiteID      int64
	Type        string
	Locale      string
	Slug        string
	Status      string // "draft" | "published"
	Fields      json.RawMessage
	Blocks      []blocks.Block
	CreatedAt   time.Time
	UpdatedAt   time.Time
	PublishedAt *time.Time // first publication; kept across republish and unpublish

	DocID            string     // document shared by the locales of one document; the id in M4a
	PublishedVersion int        // version number live now; 0 when not published
	LastPublishedAt  *time.Time // newest publication
}

// PutInput describes an entry to create or update.
type PutInput struct {
	SiteID                     int64
	Type, Locale, Slug, Status string
	Fields                     json.RawMessage
	Blocks                     []blocks.Block
	CreateOnly                 bool // refuse to overwrite an existing entry (ErrExists)
}

// ErrNotFound is returned when no matching published entry exists.
var ErrNotFound = errors.New("entry not found")

// ErrExists is returned by a create-only Put when the entry is already there.
var ErrExists = errors.New("entry exists; use --force to overwrite")

// selectEntry reads the draft columns by the draft slug; selectLive reads the live copy by
// the live slug, its UpdatedAt being the newest publication (a draft edit is not public). Both
// give the columns get scans, in the same order.
const (
	selectEntry = `SELECT id, site_id, type, locale, slug, status, fields, blocks, created_at, updated_at,
		published_at, doc_id, published_version, last_published_at
		FROM content_entries WHERE site_id = ? AND type = ? AND locale = ? AND slug = ? AND trashed_at IS NULL`
	selectLive = `SELECT id, site_id, type, locale, published_slug, status, published_fields, published_blocks,
		created_at, COALESCE(last_published_at, updated_at), published_at, doc_id, published_version, last_published_at
		FROM content_entries WHERE site_id = ? AND type = ? AND locale = ? AND published_slug = ? AND status = 'published'
		  AND trashed_at IS NULL`
	// selectLiveDoc is selectLive by document instead of live slug.
	selectLiveDoc = `SELECT id, site_id, type, locale, published_slug, status, published_fields, published_blocks,
		created_at, COALESCE(last_published_at, updated_at), published_at, doc_id, published_version, last_published_at
		FROM content_entries WHERE site_id = ? AND type = ? AND locale = ? AND doc_id = ? AND status = 'published'
		  AND published_slug IS NOT NULL AND trashed_at IS NULL`
)

// Put validates in and creates the entry, or, without CreateOnly, writes the draft of the
// entry whose draft or live slug is in.Slug in the same site, type and locale. Status
// published then publishes the draft (a version by nobody); status draft leaves a live copy
// live. A write that changes nothing stores nothing. Blocks without an id keep the id of
// the stored block at the same position and of the same type, so repeated puts of a seed
// file keep stable ids.
func (m *Module) Put(ctx context.Context, in PutInput) (Entry, error) {
	if m.db == nil {
		return Entry{}, errors.New("content: module is not registered")
	}
	s, err := m.site(ctx, in.SiteID)
	if err != nil {
		return Entry{}, fmt.Errorf("content: put: %w", err)
	}
	if err := m.validate(&in, s.Theme); err != nil {
		return Entry{}, err
	}
	c := collection{m: m, typ: in.Type}
	var id string
	err = m.db.QueryRowContext(ctx,
		`SELECT id FROM content_entries WHERE site_id = ? AND type = ? AND locale = ? AND (slug = ? OR published_slug = ?)
		   AND trashed_at IS NULL ORDER BY slug = ? DESC LIMIT 1`,
		in.SiteID, in.Type, in.Locale, in.Slug, in.Slug, in.Slug).Scan(&id)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		id, err = m.insert(ctx, in)
	case err != nil:
		err = fmt.Errorf("content: put: %w", err)
	case in.CreateOnly:
		return Entry{}, ErrExists
	default:
		err = c.putDraft(ctx, in, id)
	}
	if err != nil {
		return Entry{}, err
	}
	if in.Status == StatusPublished {
		st, err := c.load(ctx, in.SiteID, id)
		if err != nil {
			return Entry{}, err
		}
		if _, err := c.publish(ctx, st, "", nil); err != nil {
			return Entry{}, err
		}
	}
	return m.get(ctx, selectEntry, in.SiteID, in.Type, in.Locale, in.Slug)
}

// insert stores in as a new draft by nobody and returns its id.
func (m *Module) insert(ctx context.Context, in PutInput) (string, error) {
	assignBlockIDs(in.Blocks, nil)
	for i := range in.Blocks {
		in.Blocks[i].Themes = cleanThemes(in.Blocks[i].Themes)
	}
	blocksJSON, err := json.Marshal(in.Blocks)
	if err != nil {
		return "", fmt.Errorf("content: encode blocks: %w", err)
	}
	id, err := uuid.NewV7()
	if err != nil {
		return "", err
	}
	now, err := m.stamp("")
	if err != nil {
		return "", err
	}
	_, err = m.db.ExecContext(ctx,
		`INSERT INTO content_entries (id, doc_id, site_id, type, locale, slug, status, fields, blocks, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, 'draft', ?, ?, ?, ?)`,
		id.String(), id.String(), in.SiteID, in.Type, in.Locale, in.Slug, string(in.Fields), string(blocksJSON), now, now)
	if db.IsUnique(err, "") {
		return "", errSlugTaken
	}
	if err != nil {
		return "", fmt.Errorf("content: put: %w", err)
	}
	return id.String(), nil
}

// putDraft writes in as the draft of entry id by nobody, through the checkpoint rule of
// every draft write. An unchanged draft is left alone.
func (c collection) putDraft(ctx context.Context, in PutInput, id string) error {
	st, err := c.load(ctx, in.SiteID, id)
	if err != nil {
		return err
	}
	var prev []blocks.Block
	_ = json.Unmarshal([]byte(st.draft.blocks), &prev) // ids are reused when it parses
	assignBlockIDs(in.Blocks, prev)
	themed := map[string]bool{}
	for i, b := range in.Blocks {
		themed[b.ID] = b.Themes != nil
		in.Blocks[i].Themes = cleanThemes(b.Themes)
	}
	blocksJSON, err := json.Marshal(in.Blocks)
	if err != nil {
		return fmt.Errorf("content: encode blocks: %w", err)
	}
	ck := checked{fields: string(in.Fields), blocks: string(blocksJSON), themed: themed}
	c.keepThemes(st.draft, &ck)
	d := draft{in.Slug, ck.fields, ck.blocks}
	if d == st.draft {
		return nil
	}
	if taken, err := c.m.liveSlugTaken(ctx, in.SiteID, c.typ, "", in.Slug, id); err != nil {
		return err
	} else if taken {
		return errSlugTaken
	}
	_, err = c.writeDraft(ctx, st, d, nil, false, nil)
	return err
}

// assignBlockIDs gives every block without an id one: the id of prev's block at the same
// position when the types match and the id is free, or a new one.
func assignBlockIDs(bs, prev []blocks.Block) {
	used := map[string]bool{}
	for _, b := range bs {
		if b.ID != "" {
			used[b.ID] = true
		}
	}
	for i := range bs {
		if bs[i].ID != "" {
			continue
		}
		if i < len(prev) && prev[i].Type == bs[i].Type && prev[i].ID != "" && !used[prev[i].ID] {
			bs[i].ID = prev[i].ID
			used[bs[i].ID] = true
			continue
		}
		bs[i].ID = newBlockID(used)
	}
}

// Published returns the live copy of the entry whose live address is slug, or ErrNotFound for
// a missing entry, a draft or an entry whose draft only has that slug. Slug, Fields and Blocks
// are the published ones; unpublished edits are never visible here. Shared fields are the
// default language's live ones (shared.go).
func (m *Module) Published(ctx context.Context, siteID int64, typ, locale, slug string) (Entry, error) {
	if m.db == nil {
		return Entry{}, errors.New("content: module is not registered")
	}
	return m.getLive(ctx, siteID, typ, selectLive, siteID, typ, locale, slug)
}

// PublishedDoc returns the live copy of document doc in locale, like Published, or ErrNotFound when that language
// of the document is not live.
func (m *Module) PublishedDoc(ctx context.Context, siteID int64, typ, doc, locale string) (Entry, error) {
	if m.db == nil {
		return Entry{}, errors.New("content: module is not registered")
	}
	return m.getLive(ctx, siteID, typ, selectLiveDoc, siteID, typ, locale, doc)
}

// getLive is get of one live copy of type typ on site siteID, with its shared fields overlaid.
func (m *Module) getLive(ctx context.Context, siteID int64, typ, query string, args ...any) (Entry, error) {
	e, err := m.get(ctx, query, args...)
	if err != nil {
		return Entry{}, err
	}
	es := []Entry{e}
	if err := m.overlayLive(ctx, siteID, typ, es); err != nil {
		return Entry{}, err
	}
	return es[0], nil
}

// validate checks in for a site with theme; deprecated block names get their current ones.
func (m *Module) validate(in *PutInput, theme string) error {
	schema, ok := m.schema(in.Type)
	if !ok {
		return fmt.Errorf("content: unknown type %q", in.Type)
	}
	if in.Status != StatusDraft && in.Status != StatusPublished {
		return fmt.Errorf("content: invalid status %q", in.Status)
	}
	if !slugRe.MatchString(in.Slug) {
		return fmt.Errorf("content: invalid slug %q", in.Slug)
	}
	if in.Locale == "" {
		return errors.New("content: locale is required")
	}
	if len(in.Fields) == 0 {
		in.Fields = json.RawMessage(`{}`)
	}
	var fields any
	if err := json.Unmarshal(in.Fields, &fields); err != nil {
		return fmt.Errorf("content: fields are not valid JSON: %w", err)
	}
	if err := schema.Validate(fields); err != nil {
		return fmt.Errorf("content: fields: %w", err)
	}
	if in.Blocks == nil {
		in.Blocks = []blocks.Block{}
	}
	for i := range in.Blocks {
		m.blocks.Rewrite(in.SiteID, &in.Blocks[i])
	}
	if err := m.blocks.Validate(theme, in.Blocks); err != nil {
		return fmt.Errorf("content: blocks: %w", err)
	}
	seen := map[string]bool{}
	for _, b := range in.Blocks {
		if b.ID != "" {
			if seen[b.ID] {
				return fmt.Errorf("content: blocks: duplicate block id %q", b.ID)
			}
			seen[b.ID] = true
		}
	}
	return nil
}

func (m *Module) get(ctx context.Context, query string, args ...any) (Entry, error) {
	e, err := scanEntry(m.db.QueryRowContext(ctx, query, args...))
	if errors.Is(err, sql.ErrNoRows) {
		return Entry{}, ErrNotFound
	}
	return e, err
}

// scanEntry reads one row of selectEntry's columns.
func scanEntry(row interface{ Scan(...any) error }) (Entry, error) {
	var (
		e                           Entry
		fields, blocksJSON, created string
		updated                     string
		published, lastPublished    sql.NullString
		publishedVersion            sql.NullInt64
	)
	err := row.Scan(&e.ID, &e.SiteID, &e.Type, &e.Locale, &e.Slug,
		&e.Status, &fields, &blocksJSON, &created, &updated, &published, &e.DocID, &publishedVersion, &lastPublished)
	if errors.Is(err, sql.ErrNoRows) {
		return Entry{}, err
	}
	if err != nil {
		return Entry{}, fmt.Errorf("content: get: %w", err)
	}
	e.Fields = json.RawMessage(fields)
	if err := json.Unmarshal([]byte(blocksJSON), &e.Blocks); err != nil {
		return Entry{}, fmt.Errorf("content: decode blocks: %w", err)
	}
	if e.CreatedAt, err = parseTime(created); err != nil {
		return Entry{}, err
	}
	if e.UpdatedAt, err = parseTime(updated); err != nil {
		return Entry{}, err
	}
	if published.Valid {
		t, err := parseTime(published.String)
		if err != nil {
			return Entry{}, err
		}
		e.PublishedAt = &t
	}
	if lastPublished.Valid {
		t, err := parseTime(lastPublished.String)
		if err != nil {
			return Entry{}, err
		}
		e.LastPublishedAt = &t
	}
	e.PublishedVersion = int(publishedVersion.Int64)
	return e, nil
}

// newBlockID returns a block id not in used and marks it used.
func newBlockID(used map[string]bool) string {
	for {
		id := blocks.NewID()
		if !used[id] {
			used[id] = true
			return id
		}
	}
}

// parseTime reads a stored time in either the nanosecond or the older seconds format.
func parseTime(s string) (time.Time, error) {
	t, err := time.Parse(timeFormat, s)
	if err != nil {
		t, err = time.Parse(timeFormatSecs, s)
	}
	if err != nil {
		return time.Time{}, fmt.Errorf("content: bad stored time %q: %w", s, err)
	}
	return t, nil
}
