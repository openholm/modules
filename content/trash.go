package content

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"openholm.com/core/db"
	"openholm.com/core/module"
	"openholm.com/core/site"
)

// The trash: a deleted entry keeps its row, revisions and old addresses. While trashed it is a draft (the live copy
// cleared, as by Unpublish) at the placeholder slug '~trash-<id>', so its address and its language are free;
// trashed_slug keeps the real address, trashed_status what it was. Every read outside this file skips it
// (trashed_at IS NULL). A delete is one trash row (trash_id) that comes back whole as
// drafts or not at all; PurgeTrash and PurgeTrashBefore erase rows for good, with their history.

// trashSet moves the matched rows to the trash; its arguments are trashed_at, trashed_by and trash_id. SQLite
// evaluates every expression against the row as it was before the update. Run keepLiveAddresses first.
const trashSet = `trashed_status = CASE WHEN published_slug IS NULL THEN 'draft'
	                            WHEN draft_changed = TRUE THEN 'changed' ELSE 'published' END,
	trashed_slug = slug, slug = '~trash-' || id, trashed_at = ?, trashed_by = ?, trash_id = ?,
	status = 'draft', published_slug = NULL, published_fields = NULL, published_blocks = NULL,
	published_version = NULL, draft_changed = FALSE`

// keepLiveAddresses records, as an old address of the entry, the address a live entry matching where is published at
// when its draft has another: the trash clears the live copy, and without the row that address would be lost for good
// (after a restore and a publish it redirects to the new one). An address another entry holds already stays theirs.
// Run it before the entries move.
func keepLiveAddresses(ctx context.Context, tx interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, at, where string, args ...any) error {
	_, err := tx.ExecContext(ctx,
		`INSERT INTO content_slugs (site_id, type, locale, slug, entry_id, created_at)
		 SELECT site_id, type, locale, published_slug, id, ? FROM content_entries
		 WHERE `+where+` AND trashed_at IS NULL AND published_slug IS NOT NULL AND published_slug <> slug
		 ON CONFLICT (site_id, type, locale, slug) DO NOTHING`,
		append([]any{at}, args...)...)
	if err != nil {
		return fmt.Errorf("content: slug history: %w", err)
	}
	return nil
}

// trashCols are collCols with the real address of a trashed entry in place of its placeholder.
var trashCols = strings.Replace(collCols, "locale, slug,", "locale, COALESCE(trashed_slug, slug),", 1)

// queryer is a database or a transaction.
type queryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

// newTrash returns a new trash id and the time of a move to the trash.
func (m *Module) newTrash() (id, at string, err error) {
	u, err := uuid.NewV7()
	if err != nil {
		return "", "", err
	}
	return u.String(), m.now().UTC().Format(timeFormat), nil
}

// freeTranslations makes the languages translated from locale in document docID stand on their own (no source, so
// never Outdated) when the entry of locale moves to trash row trashID. Those of other trash rows too, so a restore
// never ties them to a newer entry of that language; those of the same row keep their source and come back with it.
func (c collection) freeTranslations(ctx context.Context, tx interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, siteID int64, docID, locale, trashID string) error {
	_, err := tx.ExecContext(ctx,
		`UPDATE content_entries SET source_locale = NULL, source_version = NULL
		 WHERE site_id = ? AND type = ? AND doc_id = ? AND source_locale = ? AND trash_id IS DISTINCT FROM ?`,
		siteID, c.typ, docID, locale, trashID)
	return err
}

// Delete implements module.Collection: the entry moves to the trash as a row of its own.
func (c collection) Delete(ctx context.Context, siteID int64, id, version string, by int64) (string, error) {
	st, err := c.loadAt(ctx, siteID, id, version)
	if err != nil {
		return "", err
	}
	trashID, at, err := c.m.newTrash()
	if err != nil {
		return "", err
	}
	tx, err := c.m.db.BeginTx(ctx, nil)
	if err != nil {
		return "", fmt.Errorf("content: delete: %w", err)
	}
	defer tx.Rollback()
	if err := keepLiveAddresses(ctx, tx, at, `id = ? AND site_id = ? AND type = ? AND updated_at = ?`, id, siteID, c.typ, st.version); err != nil {
		return "", err
	}
	res, err := tx.ExecContext(ctx,
		`UPDATE content_entries SET `+trashSet+`
		 WHERE id = ? AND site_id = ? AND type = ? AND updated_at = ? AND trashed_at IS NULL`,
		at, by, trashID, id, siteID, c.typ, st.version)
	if err != nil {
		return "", fmt.Errorf("content: delete: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return "", err
	} else if n == 0 {
		tx.Rollback() // free the connection before the lookup (SQLite has one)
		return "", c.conflict(ctx, siteID, id)
	}
	if err := c.freeTranslations(ctx, tx, siteID, st.docID, st.locale, trashID); err != nil {
		return "", fmt.Errorf("content: delete: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return "", fmt.Errorf("content: delete: %w", err)
	}
	c.m.dropListCacheType(siteID, c.typ)
	return trashID, nil
}

// DeleteDocument implements module.Collection: every language of entry id's document outside the trash moves to it
// under one trash id, id at version (another is a conflict, nothing moves). It returns the entries moved, as they
// were.
func (c collection) DeleteDocument(ctx context.Context, siteID int64, id, version string, by int64) (string, []module.Entry, error) {
	st, err := c.loadAt(ctx, siteID, id, version)
	if err != nil {
		return "", nil, err
	}
	trashID, at, err := c.m.newTrash()
	if err != nil {
		return "", nil, err
	}
	tx, err := c.m.db.BeginTx(ctx, nil)
	if err != nil {
		return "", nil, fmt.Errorf("content: delete document: %w", err)
	}
	defer tx.Rollback()
	// The entry asked for must still be at version: a save in between is a conflict for the whole document.
	var one int
	err = tx.QueryRowContext(ctx, `SELECT 1 FROM content_entries
		WHERE id = ? AND site_id = ? AND type = ? AND updated_at = ? AND trashed_at IS NULL`,
		id, siteID, c.typ, st.version).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		tx.Rollback() // free the connection before the lookup (SQLite has one)
		return "", nil, c.conflict(ctx, siteID, id)
	}
	if err != nil {
		return "", nil, fmt.Errorf("content: delete document: %w", err)
	}
	gone, err := c.documentEntries(ctx, tx, siteID, st.docID)
	if err != nil {
		return "", nil, err
	}
	if err := keepLiveAddresses(ctx, tx, at, `site_id = ? AND type = ? AND doc_id = ?`, siteID, c.typ, st.docID); err != nil {
		return "", nil, err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE content_entries SET `+trashSet+` WHERE site_id = ? AND type = ? AND doc_id = ? AND trashed_at IS NULL`,
		at, by, trashID, siteID, c.typ, st.docID); err != nil {
		return "", nil, fmt.Errorf("content: delete document: %w", err)
	}
	for _, g := range gone {
		if err := c.freeTranslations(ctx, tx, siteID, st.docID, g.Locale, trashID); err != nil {
			return "", nil, fmt.Errorf("content: delete document: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return "", nil, fmt.Errorf("content: delete document: %w", err)
	}
	c.m.dropListCacheType(siteID, c.typ)
	return trashID, gone, nil
}

// Trash implements module.Collection: the site's trash rows of this type, newest first, their languages by locale.
func (c collection) Trash(ctx context.Context, siteID int64) ([]module.TrashedDoc, error) {
	rows, err := c.m.db.QueryContext(ctx,
		`SELECT trash_id, doc_id, trashed_at, COALESCE(trashed_by, 0), id, locale, COALESCE(trashed_slug, slug), fields,
		        COALESCE(trashed_status, 'draft')
		 FROM content_entries WHERE site_id = ? AND type = ? AND trashed_at IS NOT NULL
		 ORDER BY trashed_at DESC, trash_id DESC, locale`, siteID, c.typ)
	if err != nil {
		return nil, fmt.Errorf("content: trash: %w", err)
	}
	defer rows.Close()
	out := []module.TrashedDoc{}
	titleField := c.m.titleField(c.typ)
	for rows.Next() {
		var (
			d      module.TrashedDoc
			te     module.TrashedEntry
			at     string
			fields []byte
		)
		if err := rows.Scan(&d.TrashID, &d.DocID, &at, &d.TrashedBy, &te.ID, &te.Locale, &te.Slug, &fields, &te.Before); err != nil {
			return nil, fmt.Errorf("content: trash: %w", err)
		}
		te.Title = titleOf(fields, titleField)
		if n := len(out); n > 0 && out[n-1].TrashID == d.TrashID {
			out[n-1].Entries = append(out[n-1].Entries, te)
			continue
		}
		if d.TrashedAt, err = parseTime(at); err != nil {
			return nil, err
		}
		d.Entries = []module.TrashedEntry{te}
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("content: trash: %w", err)
	}
	return out, nil
}

// trashed reads the trashed entries matching where (columns of content_entries), by locale, at their real address.
func (c collection) trashed(ctx context.Context, q queryer, where string, args ...any) ([]module.Entry, error) {
	rows, err := q.QueryContext(ctx,
		`SELECT `+trashCols+` FROM content_entries WHERE `+where+` AND trashed_at IS NOT NULL ORDER BY locale, id`, args...)
	if err != nil {
		return nil, fmt.Errorf("content: trashed entries: %w", err)
	}
	defer rows.Close()
	var out []module.Entry
	for rows.Next() {
		e, err := c.scan(rows, true)
		if err != nil {
			return nil, fmt.Errorf("content: trashed entries: %w", err)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// addressFree reports whether slug may be the address of an entry of locale on site s: no entry of the language
// outside the trash uses it as its draft or live address, and it is not a language's address (localeClash).
func (c collection) addressFree(ctx context.Context, s site.Site, locale, slug string) (bool, error) {
	if c.localeClash(s, locale, slug) != nil {
		return false, nil
	}
	var one int
	err := c.m.db.QueryRowContext(ctx,
		`SELECT 1 FROM content_entries WHERE site_id = ? AND type = ? AND locale = ? AND (slug = ? OR published_slug = ?)
		   AND trashed_at IS NULL`,
		s.ID, c.typ, locale, slug, slug).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("content: check address: %w", err)
	}
	return false, nil
}

// proposeSlug is the first free address slug-2, slug-3… of locale on site s.
func (c collection) proposeSlug(ctx context.Context, s site.Site, locale, slug string) (string, error) {
	for n := 2; n <= 101; n++ {
		cand := fmt.Sprintf("%s-%d", slug, n)
		free, err := c.addressFree(ctx, s, locale, cand)
		if err != nil {
			return "", err
		}
		if free {
			return cand, nil
		}
	}
	return "", errSlugTaken
}

// RestoreTrash implements module.Collection. Every entry of the row is checked first: its language must be free in
// its document and its address (slugs[id] when given) free in its language; any failure is a
// *module.RestoreConflictError and nothing is written. Otherwise all come back as drafts in one transaction, with a
// new version stamp; updated_by stays the author of the draft. Old addresses another entry uses now are dropped; a
// translation whose source language is gone stands on its own.
func (c collection) RestoreTrash(ctx context.Context, siteID int64, trashID string, slugs map[string]string, _ int64) ([]module.Entry, error) {
	entries, err := c.trashed(ctx, c.m.db, `site_id = ? AND type = ? AND trash_id = ?`, siteID, c.typ, trashID)
	if err != nil {
		return nil, err
	}
	if len(entries) == 0 {
		return nil, module.ErrEntryNotFound
	}
	s, err := c.m.site(ctx, siteID)
	if err != nil {
		return nil, fmt.Errorf("content: restore: %w", err)
	}
	conflict := &module.RestoreConflictError{}
	target := make([]string, len(entries))
	for i, e := range entries {
		target[i] = e.Slug
		if fix := slugs[e.ID]; fix != "" && fix != e.Slug {
			if slices.Contains(reservedSlugs, fix) || !slugRe.MatchString(fix) {
				return nil, invalid("/slugs/"+e.ID, "use lowercase letters, digits and single hyphens")
			}
			target[i] = fix
		}
		var one int
		err := c.m.db.QueryRowContext(ctx,
			`SELECT 1 FROM content_entries WHERE site_id = ? AND type = ? AND doc_id = ? AND locale = ? AND trashed_at IS NULL`,
			siteID, c.typ, e.DocID, e.Locale).Scan(&one)
		switch {
		case err == nil:
			conflict.LocalesTaken = append(conflict.LocalesTaken, e.Locale)
		case !errors.Is(err, sql.ErrNoRows):
			return nil, fmt.Errorf("content: restore: %w", err)
		}
		free, err := c.addressFree(ctx, s, e.Locale, target[i])
		if err != nil {
			return nil, err
		}
		if !free {
			proposed, err := c.proposeSlug(ctx, s, e.Locale, target[i])
			if err != nil {
				return nil, err
			}
			conflict.Taken = append(conflict.Taken, module.TakenSlug{EntryID: e.ID, Locale: e.Locale, Slug: target[i], Proposed: proposed})
		}
	}
	if len(conflict.Taken) > 0 || len(conflict.LocalesTaken) > 0 {
		return nil, conflict
	}

	stamps := make([]string, len(entries))
	for i, e := range entries {
		if stamps[i], err = c.m.stamp(e.Version); err != nil {
			return nil, err
		}
	}
	tx, err := c.m.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("content: restore: %w", err)
	}
	defer tx.Rollback()
	for i, e := range entries {
		res, err := tx.ExecContext(ctx,
			`UPDATE content_entries SET slug = ?, updated_at = ?, trashed_at = NULL, trashed_by = NULL, trash_id = NULL,
			   trashed_slug = NULL, trashed_status = NULL
			 WHERE id = ? AND site_id = ? AND type = ? AND trash_id = ?`,
			target[i], stamps[i], e.ID, siteID, c.typ, trashID)
		switch {
		case db.IsUnique(err, "doc_id"):
			return nil, errHasLanguage
		case db.IsUnique(err, ""):
			return nil, errSlugTaken
		case err != nil:
			return nil, fmt.Errorf("content: restore: %w", err)
		}
		if n, err := res.RowsAffected(); err != nil {
			return nil, err
		} else if n == 0 { // restored or erased meanwhile
			return nil, module.ErrEntryNotFound
		}
		_, err = tx.ExecContext(ctx,
			`DELETE FROM content_slugs WHERE entry_id = ? AND EXISTS (
			   SELECT 1 FROM content_entries o WHERE o.site_id = content_slugs.site_id AND o.type = content_slugs.type
			     AND o.locale = content_slugs.locale AND o.id <> content_slugs.entry_id AND o.trashed_at IS NULL
			     AND (o.slug = content_slugs.slug OR o.published_slug = content_slugs.slug))`, e.ID)
		if err != nil {
			return nil, fmt.Errorf("content: restore: slug history: %w", err)
		}
	}
	// After every entry of the row is back: a source language with no entry now leaves its translations standalone.
	for _, e := range entries {
		_, err := tx.ExecContext(ctx,
			`UPDATE content_entries SET source_locale = NULL, source_version = NULL
			 WHERE id = ? AND source_locale IS NOT NULL AND NOT EXISTS (
			   SELECT 1 FROM content_entries s WHERE s.site_id = content_entries.site_id AND s.type = content_entries.type
			     AND s.doc_id = content_entries.doc_id AND s.locale = content_entries.source_locale AND s.trashed_at IS NULL)`,
			e.ID)
		if err != nil {
			return nil, fmt.Errorf("content: restore: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("content: restore: %w", err)
	}
	c.m.dropListCacheType(siteID, c.typ)
	out := make([]module.Entry, 0, len(entries))
	for _, e := range entries {
		got, err := c.Get(ctx, siteID, e.ID)
		if err != nil {
			return nil, err
		}
		out = append(out, got)
	}
	return out, nil
}

// PurgeTrash implements module.Collection. Revisions and old addresses go with the rows (foreign keys cascade).
func (c collection) PurgeTrash(ctx context.Context, siteID int64, trashID string) ([]module.Entry, error) {
	gone, err := c.purge(ctx, `site_id = ? AND type = ? AND trash_id = ?`, siteID, c.typ, trashID)
	if err == nil && len(gone) == 0 {
		return nil, module.ErrEntryNotFound
	}
	return gone, err
}

// PurgeTrashBefore implements module.Collection, for this type on every site.
func (c collection) PurgeTrashBefore(ctx context.Context, cutoff time.Time) ([]module.Entry, error) {
	return c.purge(ctx, `type = ? AND trashed_at < ?`, c.typ, cutoff.UTC().Format(timeFormat))
}

// purge erases the trashed entries matching where (columns of content_entries) and returns them as they were.
func (c collection) purge(ctx context.Context, where string, args ...any) ([]module.Entry, error) {
	tx, err := c.m.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("content: purge trash: %w", err)
	}
	defer tx.Rollback()
	gone, err := c.trashed(ctx, tx, where, args...)
	if err != nil {
		return nil, err
	}
	if len(gone) == 0 {
		return nil, nil
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM content_entries WHERE `+where+` AND trashed_at IS NOT NULL`, args...); err != nil {
		return nil, fmt.Errorf("content: purge trash: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("content: purge trash: %w", err)
	}
	c.m.dropListCacheType(0, c.typ)
	return gone, nil
}
