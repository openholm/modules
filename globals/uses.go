package globals

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strconv"

	"github.com/uptrace/bun"

	"openholm.com/core/db"
	"openholm.com/core/events"
	"openholm.com/core/module"
	"openholm.com/modules/blocks"
	"openholm.com/modules/content"
)

// The uses index (globals_uses) holds the global blocks each entry row shows: live = false rows from its draft, live =
// true rows from its live copy. It is kept from the content events, the way the core keeps its media index: the row is
// read again, so events out of order still leave its last state. A trashed entry keeps its rows (it may come back; the
// queries skip it); a purged one loses them. "openholm globals reindex" repairs the index.

// onContent records the uses of the entry event e names, of any type but the global blocks' own.
func (m *Module) onContent(ctx context.Context, e events.Event) {
	if e.SiteID == 0 || e.Entry == "" || e.Type == TypeName || e.Name == events.ContentTrashed {
		return
	}
	m.index.Lock()
	defer m.index.Unlock()
	err := db.Hold(ctx, m.db, indexLock(e.SiteID), func() error {
		return m.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
			if e.Name == events.ContentDeleted {
				return unlink(ctx, tx, e.SiteID, e.Entry)
			}
			return indexRow(ctx, tx, e.SiteID, e.Entry)
		})
	})
	if err != nil {
		slog.ErrorContext(ctx, "globals: uses not updated; run openholm globals reindex", "event", e.Name, "site", e.SiteID,
			"type", e.Type, "entry", e.Entry, "err", err)
	}
}

// indexLock is the row lock that orders a site's uses index writes across the copies of Openholm.
func indexLock(siteID int64) string { return "globals.index:" + strconv.FormatInt(siteID, 10) }

// unlink deletes every use of entry id.
func unlink(ctx context.Context, conn bun.IConn, siteID int64, id string) error {
	_, err := conn.ExecContext(ctx, `DELETE FROM globals_uses WHERE site_id = ? AND entry_id = ?`, siteID, id)
	return err
}

// indexRow replaces the uses of entry row id as it is now (a row gone loses them).
func indexRow(ctx context.Context, tx bun.IConn, siteID int64, id string) error {
	var r usesRow
	err := tx.QueryRowContext(ctx,
		`SELECT id, doc_id, type, locale, blocks, COALESCE(published_blocks, '') FROM content_entries WHERE site_id = ? AND id = ?`,
		siteID, id).Scan(&r.id, &r.doc, &r.typ, &r.locale, &r.draft, &r.live)
	if errors.Is(err, sql.ErrNoRows) {
		return unlink(ctx, tx, siteID, id)
	}
	if err != nil {
		return err
	}
	return writeUses(ctx, tx, siteID, r)
}

// usesRow is what the index reads of one entry row: its blocks as stored, draft and live ("" when not live).
type usesRow struct {
	id, doc, typ, locale string
	draft, live          string
}

// writeUses replaces the uses of row r.
func writeUses(ctx context.Context, tx bun.IConn, siteID int64, r usesRow) error {
	if err := unlink(ctx, tx, siteID, r.id); err != nil {
		return err
	}
	if r.typ == TypeName {
		return nil
	}
	for _, side := range []struct {
		raw  string
		live bool
	}{{r.draft, false}, {r.live, true}} {
		for _, doc := range refsOf(side.raw) {
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO globals_uses (site_id, entry_id, doc_id, type, locale, global_doc, live) VALUES (?, ?, ?, ?, ?, ?, ?)`,
				siteID, r.id, r.doc, r.typ, r.locale, doc, side.live); err != nil {
				return err
			}
		}
	}
	return nil
}

// refsOf lists, once each in order, the global blocks the blocks raw (a stored JSON array) reference.
func refsOf(raw string) []string {
	var bs []blocks.Block
	if raw == "" || json.Unmarshal([]byte(raw), &bs) != nil {
		return nil
	}
	var out []string
	for _, b := range bs {
		if b.Type != blocks.GlobalType {
			continue
		}
		var data struct {
			Doc string `json:"doc"`
		}
		if json.Unmarshal(b.Data, &data) == nil && data.Doc != "" && !slices.Contains(out, data.Doc) {
			out = append(out, data.Doc)
		}
	}
	return out
}

// Uses lists the entry rows outside the trash that show global block doc on site siteID, by type, document and
// language, each with whether its draft and its live copy do and its draft title.
func (m *Module) Uses(ctx context.Context, siteID int64, doc string) ([]module.DocUse, error) {
	rows, err := m.db.QueryContext(ctx,
		`SELECT u.entry_id, u.doc_id, u.type, u.locale, u.live, ce.fields FROM globals_uses u
		 JOIN content_entries ce ON ce.id = u.entry_id AND ce.trashed_at IS NULL
		 WHERE u.site_id = ? AND u.global_doc = ? ORDER BY u.type, u.doc_id, u.locale, u.live`, siteID, doc)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []module.DocUse
	for rows.Next() {
		var u module.DocUse
		var live bool
		var fields string
		if err := rows.Scan(&u.Entry, &u.Doc, &u.Type, &u.Locale, &live, &fields); err != nil {
			return nil, err
		}
		if n := len(out); n > 0 && out[n-1].Entry == u.Entry {
			out[n-1].Live = out[n-1].Live || live
			out[n-1].Draft = out[n-1].Draft || !live
			continue
		}
		u.Draft, u.Live = !live, live
		u.Title, _ = m.content.Describe(content.Entry{Type: u.Type, Fields: json.RawMessage(fields)})
		out = append(out, u)
	}
	return out, rows.Err()
}

// Counts gives, per global block of site siteID that entries outside the trash show, how many documents show it.
func (m *Module) Counts(ctx context.Context, siteID int64) (map[string]int, error) {
	rows, err := m.db.QueryContext(ctx,
		`SELECT u.global_doc, COUNT(DISTINCT u.doc_id) FROM globals_uses u
		 JOIN content_entries ce ON ce.id = u.entry_id AND ce.trashed_at IS NULL
		 WHERE u.site_id = ? GROUP BY u.global_doc`, siteID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var doc string
		var n int
		if err := rows.Scan(&doc, &n); err != nil {
			return nil, err
		}
		out[doc] = n
	}
	return out, rows.Err()
}
