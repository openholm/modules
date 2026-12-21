package taxonomy

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"

	"github.com/uptrace/bun"

	"openholm.com/core/db"
	"openholm.com/core/events"
	"openholm.com/core/module"
)

// The link index (taxonomy_links) holds the terms each entry row of an attached type picks: live = false rows from its
// draft, live = true rows from its live copy. It is kept from the content events, the way the core keeps its media
// index: the entry is read again, so events out of order still leave its last state. A trashed entry keeps its rows
// (it may come back; the queries skip it); a purged one loses them. A purged term loses its links; an id that is not
// a term of the field's vocabulary (a purged one included) is not linked. "openholm taxonomy reindex" repairs the index.

// indexEntry records the links of the entry event e names, an entry of an attached type with fields. When a field is
// shared and e names the row in the site's default language, every other row of the document is indexed again too:
// their shared values are that row's (content reads them from it), so its save, publish, unpublish, trash, restore
// or purge changes their links.
func (m *Module) indexEntry(ctx context.Context, e events.Event, fields []termsField) {
	m.index.Lock()
	defer m.index.Unlock()
	m.logIndex(ctx, e, db.Hold(ctx, m.db, indexLock(e.SiteID), func() error {
		if slices.ContainsFunc(fields, func(f termsField) bool { return f.shared }) {
			defer m.indexSiblings(ctx, e, fields)
		}
		if e.Name == events.ContentTrashed {
			return nil
		}
		if e.Name == events.ContentDeleted {
			return unlinkEntry(ctx, m.db, e.SiteID, e.Entry)
		}
		en, err := m.content.Collection(e.Type).Get(ctx, e.SiteID, e.Entry)
		switch {
		case errors.Is(err, module.ErrEntryNotFound):
			return unlinkEntry(ctx, m.db, e.SiteID, e.Entry)
		case err != nil:
			return err
		}
		return m.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
			return writeLinks(ctx, tx, e.Type, fields, en)
		})
	}))
}

// indexLock is the row lock that orders a site's link index writes across the copies of Openholm, so the last one reads
// the newest entry there too. The mutex index is the fast path inside a copy.
func indexLock(siteID int64) string { return "taxonomy.index:" + strconv.FormatInt(siteID, 10) }

// indexSiblings indexes again the other rows outside the trash of the document of e, when e names its row in the
// site's default language. The ids come from the database, not from the row's Languages: a trashed or purged row
// cannot be read. A row trashed meanwhile keeps its links, as indexEntry leaves them. Callers hold m.index and the
// row lock indexLock.
func (m *Module) indexSiblings(ctx context.Context, e events.Event, fields []termsField) {
	def, err := m.defaultLocale(ctx, e.SiteID)
	if err != nil || e.Locale != def || e.Doc == "" {
		m.logIndex(ctx, e, err)
		return
	}
	rows, err := m.db.QueryContext(ctx,
		`SELECT id FROM content_entries WHERE site_id = ? AND type = ? AND doc_id = ? AND id <> ? AND trashed_at IS NULL`,
		e.SiteID, e.Type, e.Doc, e.Entry)
	if err != nil {
		m.logIndex(ctx, e, err)
		return
	}
	ids, err := scanIDs(rows)
	if err != nil {
		m.logIndex(ctx, e, err)
		return
	}
	var entries []module.Entry
	for _, id := range ids {
		en, err := m.content.Collection(e.Type).Get(ctx, e.SiteID, id)
		if errors.Is(err, module.ErrEntryNotFound) {
			continue // trashed or purged meanwhile: its own event handles it
		}
		if err != nil {
			m.logIndex(ctx, e, err)
			return
		}
		entries = append(entries, en)
	}
	if len(entries) == 0 {
		return
	}
	m.logIndex(ctx, e, m.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		for _, en := range entries {
			if err := writeLinks(ctx, tx, e.Type, fields, en); err != nil {
				return err
			}
		}
		return nil
	}))
}

// unlinkTerm deletes the links to term doc of v once no row of its document is left (its last language purged).
func (m *Module) unlinkTerm(ctx context.Context, e events.Event, v Vocabulary) {
	m.index.Lock()
	defer m.index.Unlock()
	m.logIndex(ctx, e, db.Hold(ctx, m.db, indexLock(e.SiteID), func() error {
		var n int
		err := m.db.QueryRowContext(ctx, `SELECT count(*) FROM content_entries WHERE site_id = ? AND doc_id = ?`,
			e.SiteID, e.Doc).Scan(&n)
		if err == nil && n == 0 {
			_, err = m.db.ExecContext(ctx, `DELETE FROM taxonomy_links WHERE site_id = ? AND vocabulary = ? AND term_doc = ?`,
				e.SiteID, v.Name, e.Doc)
		}
		return err
	}))
}

func (m *Module) logIndex(ctx context.Context, e events.Event, err error) {
	if err != nil {
		slog.ErrorContext(ctx, "taxonomy: links not updated; run openholm taxonomy reindex", "event", e.Name, "site", e.SiteID,
			"type", e.Type, "entry", e.Entry, "doc", e.Doc, "err", err)
	}
}

// unlinkEntry deletes every link of entry id.
func unlinkEntry(ctx context.Context, conn bun.IConn, siteID int64, id string) error {
	_, err := conn.ExecContext(ctx, `DELETE FROM taxonomy_links WHERE site_id = ? AND entry_id = ?`, siteID, id)
	return err
}

// link is one row of taxonomy_links for an entry.
type link struct {
	field termsField
	term  string
	pos   int
	live  bool
}

// writeLinks replaces the links of entry en of type typ, from its draft and its live copy, by fields.
func writeLinks(ctx context.Context, tx bun.Tx, typ string, fields []termsField, en module.Entry) error {
	if err := unlinkEntry(ctx, tx, en.SiteID, en.ID); err != nil {
		return err
	}
	var links []link
	add := func(values []byte, live bool) {
		for _, f := range fields {
			for i, doc := range f.termIDs(values) {
				links = append(links, link{field: f, term: doc, pos: i, live: live})
			}
		}
	}
	add(en.Fields, false)
	if en.Live != nil {
		add(en.Live.Fields, true)
	}
	if len(links) == 0 {
		return nil
	}
	terms, err := termTypes(ctx, tx, en.SiteID, links)
	if err != nil {
		return err
	}
	for _, l := range links {
		if terms[l.term] != typePrefix+l.field.vocabulary {
			continue // not a term of the field's vocabulary: unknown, purged, or of another vocabulary
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO taxonomy_links (site_id, entry_id, doc_id, type, locale, vocabulary, field, term_doc, pos, live)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			en.SiteID, en.ID, en.DocID, typ, en.Locale, l.field.vocabulary, l.field.name, l.term, l.pos, l.live); err != nil {
			return fmt.Errorf("taxonomy: write links: %w", err)
		}
	}
	return nil
}

// termTypes maps the term docs links name to the content type of their document, for those that exist on the site
// (in the trash too: a trashed term's links are kept for its restore).
func termTypes(ctx context.Context, tx bun.Tx, siteID int64, links []link) (map[string]string, error) {
	docs := make([]string, 0, len(links))
	for _, l := range links {
		docs = append(docs, l.term)
	}
	rows, err := tx.QueryContext(ctx,
		`SELECT DISTINCT doc_id, type FROM content_entries WHERE site_id = ? AND doc_id IN (?)`, siteID, bun.In(docs))
	if err != nil {
		return nil, fmt.Errorf("taxonomy: read terms: %w", err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var doc, typ string
		if err := rows.Scan(&doc, &typ); err != nil {
			return nil, fmt.Errorf("taxonomy: read terms: %w", err)
		}
		out[doc] = typ
	}
	return out, rows.Err()
}
