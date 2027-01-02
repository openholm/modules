package content

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
	"unicode/utf8"

	"github.com/uptrace/bun"

	"openholm.com/core/db"
	"openholm.com/core/module"
)

// Checkpoint rule: before a draft write replaces the stored draft, the old draft is kept
// when another author wrote it or the newest revision is older than checkpointAge.
// Checkpoints older than checkpointKeep are pruned on the next checkpoint of the entry.
const (
	checkpointAge  = 10 * time.Minute
	checkpointKeep = 30 * 24 * time.Hour
	maxNote        = 200
)

// draft is the slug, fields and blocks of an entry as stored text.
type draft struct{ slug, fields, blocks string }

// stored is the state of an entry a lifecycle write starts from.
type stored struct {
	id, locale     string
	docID          string
	sourceLocale   string        // "" for an original
	sourceVersion  sql.NullInt64 // source version a translation matches
	siteID         int64
	version        string // updated_at
	createdAt      string
	updatedBy      sql.NullInt64
	updatedByToken sql.NullInt64
	draft          draft
	live           *draft // nil when not live
	changed        bool
	restoredFrom   sql.NullInt64
}

// load reads entry id of this collection on siteID; a trashed entry is ErrEntryNotFound.
func (c collection) load(ctx context.Context, siteID int64, id string) (stored, error) {
	var (
		st                               stored
		liveSlug, liveFields, liveBlocks sql.NullString
	)
	err := c.m.db.QueryRowContext(ctx,
		`SELECT id, locale, site_id, updated_at, created_at, updated_by, updated_by_token, slug, fields, blocks,
		        published_slug, published_fields, published_blocks, draft_changed, restored_from,
		        doc_id, COALESCE(source_locale, ''), source_version
		 FROM content_entries WHERE id = ? AND site_id = ? AND type = ? AND trashed_at IS NULL`, id, siteID, c.typ).
		Scan(&st.id, &st.locale, &st.siteID, &st.version, &st.createdAt, &st.updatedBy, &st.updatedByToken,
			&st.draft.slug, &st.draft.fields, &st.draft.blocks, &liveSlug, &liveFields, &liveBlocks,
			&st.changed, &st.restoredFrom, &st.docID, &st.sourceLocale, &st.sourceVersion)
	if errors.Is(err, sql.ErrNoRows) {
		return stored{}, module.ErrEntryNotFound
	}
	if err != nil {
		return stored{}, fmt.Errorf("content: load: %w", err)
	}
	if liveSlug.Valid {
		st.live = &draft{liveSlug.String, liveFields.String, liveBlocks.String}
	}
	return st, nil
}

// loadAt is load that refuses a stale version with a ConflictError.
func (c collection) loadAt(ctx context.Context, siteID int64, id, version string) (stored, error) {
	st, err := c.load(ctx, siteID, id)
	if err != nil {
		return stored{}, err
	}
	if st.version != version {
		return stored{}, st.conflict()
	}
	return st, nil
}

func (st stored) conflict() error {
	at, err := parseTime(st.version)
	if err != nil {
		return err
	}
	return module.ConflictError{UpdatedBy: int64Ptr(st.updatedBy), UpdatedAt: at}
}

// conflict explains a conditional write that changed no row: the entry was changed or
// removed after it was loaded. Call it outside a transaction.
func (c collection) conflict(ctx context.Context, siteID int64, id string) error {
	st, err := c.load(ctx, siteID, id)
	if err != nil {
		return err
	}
	return st.conflict()
}

// tokenArg is the personal access token behind a write as a query argument: NULL for a
// write by a signed-in user or the CLI.
func tokenArg(ctx context.Context) any {
	if id := module.ActorFrom(ctx).TokenID; id != 0 {
		return id
	}
	return nil
}

// nullable turns a user id pointer into a query argument.
func nullable(p *int64) any {
	if p == nil {
		return nil
	}
	return *p
}

// writeDraft replaces the draft of st with d as user by (nil: the CLI). The old draft becomes
// a checkpoint when keep is set or the checkpoint rule asks for one, unless the newest revision
// already holds it. restoredFrom is the version number the new draft comes from, or nil.
func (c collection) writeDraft(ctx context.Context, st stored, d draft, by *int64, keep bool, restoredFrom any) (module.Entry, error) {
	now, err := c.m.stamp(st.version)
	if err != nil {
		return module.Entry{}, err
	}
	nowT, _ := parseTime(now)
	// Read before the transaction: SQLite has one connection, which the transaction holds.
	newest, found, err := c.m.newestRevision(ctx, st.id)
	if err != nil {
		return module.Entry{}, err
	}
	if !keep {
		ref := st.createdAt
		if found {
			ref = newest.createdAt
		}
		refT, err := parseTime(ref)
		if err != nil {
			return module.Entry{}, err
		}
		keep = st.writtenByOther(by, module.ActorFrom(ctx).TokenID) || nowT.Sub(refT) > checkpointAge
	}
	if found && newest.draft == st.draft {
		keep = false
	}

	tx, err := c.m.db.BeginTx(ctx, nil)
	if err != nil {
		return module.Entry{}, fmt.Errorf("content: save draft: %w", err)
	}
	defer tx.Rollback()
	if keep {
		if err := checkpoint(ctx, tx, st, nowT); err != nil {
			return module.Entry{}, err
		}
	}
	res, err := tx.ExecContext(ctx,
		`UPDATE content_entries SET slug = ?, fields = ?, blocks = ?, updated_at = ?, updated_by = ?,
		   updated_by_token = ?, restored_from = ?,
		   draft_changed = CASE
		     WHEN published_slug IS NULL THEN FALSE
		     WHEN published_slug = ? AND published_fields = ? AND published_blocks = ? THEN FALSE
		     ELSE TRUE END
		 WHERE id = ? AND site_id = ? AND type = ? AND updated_at = ? AND trashed_at IS NULL`,
		d.slug, d.fields, d.blocks, now, nullable(by), tokenArg(ctx), restoredFrom, d.slug, d.fields, d.blocks,
		st.id, st.siteID, c.typ, st.version)
	if db.IsUnique(err, "") {
		return module.Entry{}, errSlugTaken
	}
	if err != nil {
		return module.Entry{}, fmt.Errorf("content: save draft: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return module.Entry{}, err
	} else if n == 0 {
		tx.Rollback() // free the connection before the lookup (SQLite has one)
		return module.Entry{}, c.conflict(ctx, st.siteID, st.id)
	}
	if err := tx.Commit(); err != nil {
		return module.Entry{}, fmt.Errorf("content: save draft: %w", err)
	}
	return c.Get(ctx, st.siteID, st.id)
}

// writtenByOther reports whether the stored draft has another author than a write by user by
// (nil: the CLI) through token tok (0: none). An author is a user and a token together.
func (st stored) writtenByOther(by *int64, tok int64) bool {
	if st.updatedByToken.Int64 != tok { // NULL scans as 0
		return true
	}
	if by == nil {
		return st.updatedBy.Valid
	}
	return !st.updatedBy.Valid || st.updatedBy.Int64 != *by
}

type revisionRow struct {
	createdAt string
	draft     draft
}

// newestRevision returns the latest revision of entry id.
func (m *Module) newestRevision(ctx context.Context, id string) (revisionRow, bool, error) {
	var r revisionRow
	err := m.db.QueryRowContext(ctx,
		`SELECT created_at, slug, fields, blocks FROM content_revisions WHERE entry_id = ? ORDER BY id DESC LIMIT 1`, id).
		Scan(&r.createdAt, &r.draft.slug, &r.draft.fields, &r.draft.blocks)
	if errors.Is(err, sql.ErrNoRows) {
		return revisionRow{}, false, nil
	}
	if err != nil {
		return revisionRow{}, false, fmt.Errorf("content: newest revision: %w", err)
	}
	return r, true, nil
}

// checkpoint keeps the stored draft of st as a checkpoint by its author and prunes the
// entry's old checkpoints.
func checkpoint(ctx context.Context, tx bun.IDB, st stored, now time.Time) error {
	_, err := tx.ExecContext(ctx,
		`INSERT INTO content_revisions (entry_id, site_id, kind, slug, fields, blocks, created_at, created_by, created_by_token)
		 VALUES (?, ?, 'checkpoint', ?, ?, ?, ?, ?, ?)`,
		st.id, st.siteID, st.draft.slug, st.draft.fields, st.draft.blocks, now.Format(timeFormat),
		st.updatedBy, st.updatedByToken)
	if err != nil {
		return fmt.Errorf("content: checkpoint: %w", err)
	}
	_, err = tx.ExecContext(ctx,
		`DELETE FROM content_revisions WHERE entry_id = ? AND kind = 'checkpoint' AND created_at < ?`,
		st.id, now.Add(-checkpointKeep).Format(timeFormat))
	if err != nil {
		return fmt.Errorf("content: prune checkpoints: %w", err)
	}
	return nil
}

// publish copies the draft of st to the live copy and records version n+1 by user by (nil:
// the CLI). The version stamp moves, but updated_by stays the author of the draft. A live
// entry without changes is returned as it is. An old live slug moves to content_slugs; the
// new one leaves it (a live page wins over a redirect). A translation records the live version
// of its source as the one it matches. When an original goes live from a draft, the
// translations made from that draft without it being edited afterwards (created at or after
// the draft's last change) adopt the new version, so they are not Outdated at once; their own
// version stamp stays, an open editor of one gets no conflict.
func (c collection) publish(ctx context.Context, st stored, note string, by *int64) (module.Entry, error) {
	if st.live != nil && !st.changed {
		return c.Get(ctx, st.siteID, st.id)
	}
	fields, err := c.sharedChecked(ctx, st)
	if err != nil {
		return module.Entry{}, err
	}
	s, err := c.m.site(ctx, st.siteID)
	if err != nil {
		return module.Entry{}, fmt.Errorf("content: publish: %w", err)
	}
	if issues, _ := c.issues(c.m.shownIn(s), fields, json.RawMessage(st.draft.blocks)); len(issues) > 0 {
		return module.Entry{}, module.ValidationError{Errors: issues}
	}
	now, err := c.m.stamp(st.version)
	if err != nil {
		return module.Entry{}, err
	}
	var noteArg any
	if note != "" {
		noteArg = note
	}
	tx, err := c.m.db.BeginTx(ctx, nil)
	if err != nil {
		return module.Entry{}, fmt.Errorf("content: publish: %w", err)
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx,
		`UPDATE content_entries SET status = 'published',
		   published_slug = slug, published_fields = fields, published_blocks = blocks,
		   published_at = COALESCE(published_at, ?), last_published_at = ?, published_by = ?,
		   published_version = (SELECT COALESCE(MAX(n), 0) + 1 FROM content_revisions
		                        WHERE entry_id = content_entries.id AND kind = 'version'),
		   draft_changed = FALSE, restored_from = NULL, updated_at = ?,
		   source_version = COALESCE((`+sourceLiveVersion+`), source_version)
		 WHERE id = ? AND site_id = ? AND type = ? AND updated_at = ? AND trashed_at IS NULL`,
		now, now, nullable(by), now, st.id, st.siteID, c.typ, st.version)
	if db.IsUnique(err, "") {
		return module.Entry{}, errSlugTaken
	}
	if err != nil {
		return module.Entry{}, fmt.Errorf("content: publish: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return module.Entry{}, err
	} else if n == 0 {
		tx.Rollback() // free the connection before the lookup (SQLite has one)
		return module.Entry{}, c.conflict(ctx, st.siteID, st.id)
	}
	_, err = tx.ExecContext(ctx,
		`INSERT INTO content_revisions (entry_id, site_id, kind, n, slug, fields, blocks, created_at, created_by, created_by_token, note, restored_from)
		 SELECT id, site_id, 'version', published_version, published_slug, published_fields, published_blocks,
		        last_published_at, published_by, ?, ?, ?
		 FROM content_entries WHERE id = ?`, tokenArg(ctx), noteArg, st.restoredFrom, st.id)
	if err != nil {
		return module.Entry{}, fmt.Errorf("content: record version: %w", err)
	}
	if st.live == nil && st.sourceLocale == "" {
		_, err = tx.ExecContext(ctx,
			`UPDATE content_entries SET source_version =
			   (SELECT published_version FROM content_entries WHERE id = ?)
			 WHERE site_id = ? AND type = ? AND doc_id = ? AND source_locale = ? AND source_version IS NULL
			   AND created_at >= ? AND trashed_at IS NULL`,
			st.id, st.siteID, c.typ, st.docID, st.locale, st.version)
		if err != nil {
			return module.Entry{}, fmt.Errorf("content: adopt translations: %w", err)
		}
	}
	_, err = tx.ExecContext(ctx,
		`DELETE FROM content_slugs WHERE site_id = ? AND type = ? AND locale = ? AND slug = ?`,
		st.siteID, c.typ, st.locale, st.draft.slug)
	if err != nil {
		return module.Entry{}, fmt.Errorf("content: slug history: %w", err)
	}
	if st.live != nil && st.live.slug != st.draft.slug {
		_, err = tx.ExecContext(ctx,
			`INSERT INTO content_slugs (site_id, type, locale, slug, entry_id, created_at) VALUES (?, ?, ?, ?, ?, ?)
			 ON CONFLICT (site_id, type, locale, slug) DO UPDATE SET entry_id = excluded.entry_id, created_at = excluded.created_at`,
			st.siteID, c.typ, st.locale, st.live.slug, st.id, now)
		if err != nil {
			return module.Entry{}, fmt.Errorf("content: slug history: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return module.Entry{}, fmt.Errorf("content: publish: %w", err)
	}
	c.m.dropListCacheType(st.siteID, c.typ)
	return c.Get(ctx, st.siteID, st.id)
}

// Publish implements module.Collection.
func (c collection) Publish(ctx context.Context, siteID int64, id, version, note string, by int64) (module.Entry, error) {
	st, err := c.loadAt(ctx, siteID, id, version)
	if err != nil {
		return module.Entry{}, err
	}
	if utf8.RuneCountInString(note) > maxNote {
		return module.Entry{}, module.ValidationError{Errors: []module.FieldError{
			{Pointer: "/note", Message: fmt.Sprintf("at most %d characters", maxNote)}}}
	}
	return c.publish(ctx, st, note, &by)
}

// Unpublish implements module.Collection. It clears the live copy; the draft, the first
// publication time, every revision and the slug history stay: the entry's old addresses stop
// redirecting (Redirect needs a live entry) and come back when it is published again.
// An entry that is not live is returned as it is. The version stamp moves, but updated_by
// stays the author of the draft.
func (c collection) Unpublish(ctx context.Context, siteID int64, id, version string, by int64) (module.Entry, error) {
	st, err := c.loadAt(ctx, siteID, id, version)
	if err != nil {
		return module.Entry{}, err
	}
	if st.live == nil {
		return c.Get(ctx, siteID, id)
	}
	now, err := c.m.stamp(st.version)
	if err != nil {
		return module.Entry{}, err
	}
	tx, err := c.m.db.BeginTx(ctx, nil)
	if err != nil {
		return module.Entry{}, fmt.Errorf("content: unpublish: %w", err)
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx,
		`UPDATE content_entries SET status = 'draft', published_slug = NULL, published_fields = NULL,
		   published_blocks = NULL, published_version = NULL, draft_changed = FALSE, updated_at = ?
		 WHERE id = ? AND site_id = ? AND type = ? AND updated_at = ? AND trashed_at IS NULL`,
		now, id, siteID, c.typ, st.version)
	if err != nil {
		return module.Entry{}, fmt.Errorf("content: unpublish: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return module.Entry{}, err
	} else if n == 0 {
		tx.Rollback() // free the connection before the lookup (SQLite has one)
		return module.Entry{}, c.conflict(ctx, siteID, id)
	}
	if err := tx.Commit(); err != nil {
		return module.Entry{}, fmt.Errorf("content: unpublish: %w", err)
	}
	c.m.dropListCacheType(siteID, c.typ)
	return c.Get(ctx, siteID, id)
}

// Discard implements module.Collection. An entry without changes is returned as it is; one
// that is not live has nothing to go back to (ErrNotPublished).
func (c collection) Discard(ctx context.Context, siteID int64, id, version string, by int64) (module.Entry, error) {
	st, err := c.loadAt(ctx, siteID, id, version)
	if err != nil {
		return module.Entry{}, err
	}
	if st.live == nil {
		return module.Entry{}, module.ErrNotPublished
	}
	if !st.changed {
		return c.Get(ctx, siteID, id)
	}
	return c.writeDraft(ctx, st, *st.live, &by, true, nil)
}

// Restore implements module.Collection. Nothing goes live; the next publish records the
// version number restored from.
func (c collection) Restore(ctx context.Context, siteID int64, id string, rev int64, version string, by int64) (module.Entry, error) {
	st, err := c.loadAt(ctx, siteID, id, version)
	if err != nil {
		return module.Entry{}, err
	}
	r, err := c.revision(ctx, id, rev)
	if err != nil {
		return module.Entry{}, err
	}
	if err := c.renameClash(ctx, st, r.Slug); err != nil {
		return module.Entry{}, err
	}
	if taken, err := c.m.liveSlugTaken(ctx, siteID, c.typ, "", r.Slug, id); err != nil {
		return module.Entry{}, err
	} else if taken {
		return module.Entry{}, errSlugTaken
	}
	var from any
	if r.Kind == "version" {
		from = r.N
	}
	return c.writeDraft(ctx, st, draft{r.Slug, string(r.Fields), string(r.Blocks)}, &by, true, from)
}

// RestoreBlock implements module.BlockRestorer. It copies one block from revision rev into the
// current draft (replacing in place by id, or inserting right after the nearest preceding block
// from rev that still exists in the draft, else at index 0), leaving the slug, fields and other
// blocks untouched and keeping the replaced draft as a checkpoint.
func (c collection) RestoreBlock(ctx context.Context, siteID int64, id string, rev int64, blockID string, blockIndex int, version string, by int64) (module.Entry, error) {
	st, err := c.loadAt(ctx, siteID, id, version)
	if err != nil {
		return module.Entry{}, err
	}
	r, err := c.revision(ctx, id, rev)
	if err != nil {
		return module.Entry{}, err
	}
	revBlocks, err := parseRawBlocks(r.Blocks)
	if err != nil {
		return module.Entry{}, fmt.Errorf("content: restore block: revision blocks: %w", err)
	}
	revIdx := findRawBlock(revBlocks, blockID, blockIndex)
	if revIdx < 0 {
		return module.Entry{}, module.ErrEntryNotFound
	}
	draftBlocks, err := parseRawBlocks(json.RawMessage(st.draft.blocks))
	if err != nil {
		return module.Entry{}, fmt.Errorf("content: restore block: draft blocks: %w", err)
	}

	target := revBlocks[revIdx]
	targetID := rawBlockID(target)

	draftPos := make(map[string]int, len(draftBlocks))
	usedIDs := make(map[string]bool, len(draftBlocks))
	for i, raw := range draftBlocks {
		if bid := rawBlockID(raw); bid != "" {
			if _, seen := draftPos[bid]; !seen {
				draftPos[bid] = i
			}
			usedIDs[bid] = true
		}
	}

	// Assign a fresh unique id if the historical block had none.
	if targetID == "" {
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(target, &obj); err != nil {
			return module.Entry{}, fmt.Errorf("content: restore block: %w", err)
		}
		targetID = newBlockID(usedIDs)
		obj["id"], _ = json.Marshal(targetID)
		target, _ = json.Marshal(obj)
	}

	var next []json.RawMessage
	if pos, ok := draftPos[targetID]; ok {
		next = make([]json.RawMessage, len(draftBlocks))
		copy(next, draftBlocks)
		next[pos] = target
	} else {
		insertAt := 0
		for j := revIdx - 1; j >= 0; j-- {
			if prevID := rawBlockID(revBlocks[j]); prevID != "" {
				if pos, ok := draftPos[prevID]; ok {
					insertAt = pos + 1
					break
				}
			}
		}
		next = make([]json.RawMessage, 0, len(draftBlocks)+1)
		next = append(next, draftBlocks[:insertAt]...)
		next = append(next, target)
		next = append(next, draftBlocks[insertAt:]...)
	}

	var buf bytes.Buffer
	buf.WriteByte('[')
	for i, it := range next {
		if i > 0 {
			buf.WriteByte(',')
		}
		buf.Write(it)
	}
	buf.WriteByte(']')

	return c.writeDraft(ctx, st, draft{st.draft.slug, st.draft.fields, buf.String()}, &by, true, nil)
}

func parseRawBlocks(raw json.RawMessage) ([]json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	var items []json.RawMessage
	if err := json.Unmarshal(trimmed, &items); err != nil {
		return nil, err
	}
	return items, nil
}

func rawBlockID(raw json.RawMessage) string {
	var head struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &head)
	return head.ID
}

func findRawBlock(items []json.RawMessage, blockID string, blockIndex int) int {
	if blockID != "" {
		if blockIndex >= 0 && blockIndex < len(items) && rawBlockID(items[blockIndex]) == blockID {
			return blockIndex
		}
		for i, raw := range items {
			if rawBlockID(raw) == blockID {
				return i
			}
		}
		return -1
	}
	if blockIndex >= 0 && blockIndex < len(items) {
		return blockIndex
	}
	return -1
}

// History implements module.Collection.
func (c collection) History(ctx context.Context, siteID int64, id string) ([]module.Revision, error) {
	if _, err := c.load(ctx, siteID, id); err != nil {
		return nil, err
	}
	rows, err := c.m.db.QueryContext(ctx, `SELECT `+revCols+` FROM content_revisions WHERE entry_id = ? ORDER BY id DESC`, id)
	if err != nil {
		return nil, fmt.Errorf("content: history: %w", err)
	}
	defer rows.Close()
	out := []module.Revision{}
	for rows.Next() {
		r, err := scanRevision(rows, false)
		if err != nil {
			return nil, fmt.Errorf("content: history: %w", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("content: history: %w", err)
	}
	return out, nil
}

// Revision implements module.Collection.
func (c collection) Revision(ctx context.Context, siteID int64, id string, rev int64) (module.Revision, error) {
	if _, err := c.load(ctx, siteID, id); err != nil {
		return module.Revision{}, err
	}
	return c.revision(ctx, id, rev)
}

const revCols = `id, kind, COALESCE(n, 0), slug, fields, blocks, created_at, created_by, created_by_token,
	COALESCE(note, ''), COALESCE(restored_from, 0)`

// revision reads revision rev of entry id; a revision of another entry is ErrEntryNotFound.
func (c collection) revision(ctx context.Context, id string, rev int64) (module.Revision, error) {
	r, err := scanRevision(c.m.db.QueryRowContext(ctx,
		`SELECT `+revCols+` FROM content_revisions WHERE id = ? AND entry_id = ?`, rev, id), true)
	if errors.Is(err, sql.ErrNoRows) {
		return module.Revision{}, module.ErrEntryNotFound
	}
	if err != nil {
		return module.Revision{}, fmt.Errorf("content: revision: %w", err)
	}
	return r, nil
}

func scanRevision(row interface{ Scan(...any) error }, withContent bool) (module.Revision, error) {
	var (
		r                    module.Revision
		fields, blocksJSON   string
		created              string
		createdBy, createdTk sql.NullInt64
	)
	if err := row.Scan(&r.ID, &r.Kind, &r.N, &r.Slug, &fields, &blocksJSON, &created, &createdBy, &createdTk,
		&r.Note, &r.RestoredFrom); err != nil {
		return module.Revision{}, err
	}
	if withContent {
		r.Fields, r.Blocks = json.RawMessage(fields), json.RawMessage(blocksJSON)
	}
	r.CreatedBy, r.CreatedByToken = int64Ptr(createdBy), int64Ptr(createdTk)
	var err error
	if r.CreatedAt, err = parseTime(created); err != nil {
		return module.Revision{}, err
	}
	return r, nil
}

// liveSlugTaken reports whether another entry of the same site, type and locale has slug
// as its live address. locale is the locale of a new entry; for an existing entry (id) the
// stored locale wins.
func (m *Module) liveSlugTaken(ctx context.Context, siteID int64, typ, locale, slug, id string) (bool, error) {
	var one int
	err := m.db.QueryRowContext(ctx,
		`SELECT 1 FROM content_entries WHERE site_id = ? AND type = ? AND published_slug = ? AND id <> ?
		   AND trashed_at IS NULL AND locale = COALESCE((SELECT locale FROM content_entries WHERE id = ?), ?)`,
		siteID, typ, slug, id, id, locale).Scan(&one)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("content: check address: %w", err)
	}
	return true, nil
}
