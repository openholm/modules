package taxonomy

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"

	"github.com/uptrace/bun"
	"golang.org/x/text/collate"
	"golang.org/x/text/language"

	"openholm.com/core/db"
	"openholm.com/core/events"
	"openholm.com/core/site"
)

// Node is a term's place in its vocabulary's tree.
type Node struct {
	Doc    string // the term's doc id
	Parent string // "" at the top level
	Pos    *int   // place among its siblings; nil: after the placed ones, by title
}

// termRow is one language row of a term outside the trash.
type termRow struct {
	slug, title         string // the draft's
	liveSlug, liveTitle string // "" when the row is not live
}

// term is a term outside the trash (at least one language row not trashed) with its tree row.
type term struct {
	doc    string
	parent string // "" at the top level; a parent in the trash or gone reads as the top level
	pos    *int
	title  string             // sorts the unplaced: the default language's draft title, else any row's
	rows   map[string]termRow // by locale
}

// forest is the tree of a vocabulary on a site, read in one go: vocabularies hold tens to hundreds of terms.
type forest struct {
	def      string // the site's default language
	terms    map[string]*term
	children map[string][]*term // parent doc ("" = top level) -> children in their order
}

// load reads the terms of v on siteID outside the trash, with their tree rows. A term without a tree row (written
// without an event) is at the top level, unplaced.
func load(ctx context.Context, conn bun.IConn, siteID int64, v Vocabulary, def string) (*forest, error) {
	f := &forest{def: def, terms: map[string]*term{}, children: map[string][]*term{}}
	rows, err := conn.QueryContext(ctx,
		`SELECT doc_id, locale, slug, status, COALESCE(published_slug, ''), fields, COALESCE(published_fields, '') FROM content_entries
		 WHERE site_id = ? AND type = ? AND trashed_at IS NULL ORDER BY locale`, siteID, v.Type())
	if err != nil {
		return nil, fmt.Errorf("taxonomy: read terms: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var doc, locale, slug, status, liveSlug, fields, liveFields string
		if err := rows.Scan(&doc, &locale, &slug, &status, &liveSlug, &fields, &liveFields); err != nil {
			return nil, fmt.Errorf("taxonomy: read terms: %w", err)
		}
		t := f.terms[doc]
		if t == nil {
			t = &term{doc: doc, rows: map[string]termRow{}}
			f.terms[doc] = t
		}
		r := termRow{slug: slug, title: fieldTitle(fields)}
		if status == "published" && liveSlug != "" {
			r.liveSlug, r.liveTitle = liveSlug, fieldTitle(liveFields)
		}
		t.rows[locale] = r
		if r.title != "" && (t.title == "" || locale == def) {
			t.title = r.title
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("taxonomy: read terms: %w", err)
	}
	tree, err := conn.QueryContext(ctx,
		`SELECT term_doc, parent_doc, pos FROM taxonomy_tree WHERE site_id = ? AND vocabulary = ?`, siteID, v.Name)
	if err != nil {
		return nil, fmt.Errorf("taxonomy: read tree: %w", err)
	}
	defer tree.Close()
	for tree.Next() {
		var doc string
		var parent sql.NullString
		var pos sql.NullInt64
		if err := tree.Scan(&doc, &parent, &pos); err != nil {
			return nil, fmt.Errorf("taxonomy: read tree: %w", err)
		}
		t := f.terms[doc]
		if t == nil {
			continue // a trashed term keeps its row
		}
		t.parent = parent.String
		if pos.Valid {
			p := int(pos.Int64)
			t.pos = &p
		}
	}
	if err := tree.Err(); err != nil {
		return nil, fmt.Errorf("taxonomy: read tree: %w", err)
	}
	for _, t := range f.terms {
		if _, ok := f.terms[t.parent]; !ok || !v.Tree {
			t.parent = ""
		}
	}
	f.breakCycles()
	col := collate.New(language.Make(def), collate.IgnoreCase)
	for _, t := range f.terms {
		f.children[t.parent] = append(f.children[t.parent], t)
	}
	for _, list := range f.children {
		slices.SortFunc(list, func(a, b *term) int {
			switch {
			case a.pos != nil && b.pos != nil:
				if c := cmp.Compare(*a.pos, *b.pos); c != 0 {
					return c
				}
			case a.pos != nil:
				return -1
			case b.pos != nil:
				return 1
			}
			if c := col.CompareString(a.title, b.title); c != 0 {
				return c
			}
			return strings.Compare(a.doc, b.doc)
		})
	}
	return f, nil
}

// fieldTitle reads the title of a term's fields; a malformed value is untitled.
func fieldTitle(fields string) string {
	var x struct {
		Title string `json:"title"`
	}
	_ = json.Unmarshal([]byte(fields), &x)
	return x.Title
}

// breakCycles puts at the top level a term whose stored parents loop (only a write past Move could store one), so
// every walk up ends.
func (f *forest) breakCycles() {
	for _, t := range f.terms {
		seen := map[string]bool{t.doc: true}
		for p := t.parent; p != ""; p = f.terms[p].parent {
			if seen[p] {
				t.parent = ""
				break
			}
			seen[p] = true
		}
	}
}

// ancestors are the docs above doc, root first.
func (f *forest) ancestors(doc string) []string {
	var out []string
	for p := f.terms[doc].parent; p != ""; p = f.terms[p].parent {
		out = append(out, p)
	}
	slices.Reverse(out)
	return out
}

// descendants are the docs below doc ("" = every term), in tree order (pre-order).
func (f *forest) descendants(doc string) []string {
	var out []string
	var walk func(string)
	walk = func(p string) {
		for _, c := range f.children[p] {
			out = append(out, c.doc)
			walk(c.doc)
		}
	}
	walk(doc)
	return out
}

// open reads the forest of vocabulary vocab on siteID, once per request within a memo (WithMemo); ErrNotFound for an
// unknown vocabulary or site. The forest is shared by the memo's readers: they never change it.
func (m *Module) open(ctx context.Context, siteID int64, vocab string) (*forest, error) {
	v, ok := m.vocabulary(vocab)
	if !ok {
		return nil, ErrNotFound
	}
	mm, key := memoOf(ctx), forestKey{siteID, vocab}
	if mm != nil {
		if f, ok := mm.forest(key); ok {
			return f, nil
		}
	}
	def, err := m.defaultLocale(ctx, siteID)
	if err != nil {
		return nil, err
	}
	m.loads.Add(1)
	f, err := load(ctx, m.db, siteID, v, def)
	if err != nil {
		return nil, err
	}
	if mm != nil {
		mm.keepForest(key, f)
	}
	return f, nil
}

// defaultLocale is the default language of site siteID, read once per request within a memo; ErrNotFound for an
// unknown site.
func (m *Module) defaultLocale(ctx context.Context, siteID int64) (string, error) {
	mm := memoOf(ctx)
	if mm != nil {
		if l, ok := mm.locale(siteID); ok {
			return l, nil
		}
	}
	s, err := m.sites.ByID(ctx, siteID)
	if errors.Is(err, site.ErrNotFound) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	if mm != nil {
		mm.keepLocale(siteID, s.DefaultLocale)
	}
	return s.DefaultLocale, nil
}

// Children lists the terms right under doc ("" = the top level) in their order: placed ones by position, then the
// unplaced by title. Terms in the trash are left out.
func (m *Module) Children(ctx context.Context, siteID int64, vocab, doc string) ([]Node, error) {
	f, err := m.open(ctx, siteID, vocab)
	if err != nil {
		return nil, err
	}
	if _, ok := f.terms[doc]; doc != "" && !ok {
		return nil, ErrNotFound
	}
	out := []Node{}
	for _, t := range f.children[doc] {
		out = append(out, Node{Doc: t.doc, Parent: t.parent, Pos: t.pos})
	}
	return out, nil
}

// Ancestors lists the terms above doc, the top-level one first; none for a top-level term.
func (m *Module) Ancestors(ctx context.Context, siteID int64, vocab, doc string) ([]string, error) {
	f, err := m.open(ctx, siteID, vocab)
	if err != nil {
		return nil, err
	}
	if _, ok := f.terms[doc]; !ok {
		return nil, ErrNotFound
	}
	return f.ancestors(doc), nil
}

// Descendants lists every term below doc ("" = the whole vocabulary) in tree order: each term, then its subtree.
func (m *Module) Descendants(ctx context.Context, siteID int64, vocab, doc string) ([]string, error) {
	f, err := m.open(ctx, siteID, vocab)
	if err != nil {
		return nil, err
	}
	if _, ok := f.terms[doc]; doc != "" && !ok {
		return nil, ErrNotFound
	}
	return f.descendants(doc), nil
}

// Move puts doc under parent ("" = the top level) at place pos among its new siblings, live at once (no draft, no
// history). The terms before it in that level get explicit places too; the unplaced ones after it keep sorting by
// title. A negative pos leaves doc unplaced. A parent of another vocabulary, or in the trash, is ErrNotFound; a parent
// that is doc or below it is ErrCycle and changes nothing; any parent in a flat vocabulary is ErrFlat.
func (m *Module) Move(ctx context.Context, siteID int64, vocab, doc, parent string, pos int) error {
	v, ok := m.vocabulary(vocab)
	if !ok {
		return ErrNotFound
	}
	if parent != "" && !v.Tree {
		return ErrFlat
	}
	def, err := m.defaultLocale(ctx, siteID)
	if err != nil {
		return err
	}
	m.tree.Lock()
	err = m.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := db.Lock(ctx, tx, treeLock(siteID)); err != nil {
			return err
		}
		f, err := load(ctx, tx, siteID, v, def)
		if err != nil {
			return err
		}
		if _, ok := f.terms[doc]; !ok {
			return ErrNotFound
		}
		if parent != "" {
			if _, ok := f.terms[parent]; !ok {
				return ErrNotFound
			}
			if parent == doc || slices.Contains(f.ancestors(parent), doc) {
				return ErrCycle
			}
		}
		var level []string // the new siblings in their order, doc left out
		placed := 0
		for _, t := range f.children[parent] {
			if t.doc == doc {
				continue
			}
			level = append(level, t.doc)
			if t.pos != nil {
				placed++
			}
		}
		if pos < 0 {
			return setPlace(ctx, tx, siteID, vocab, doc, parent, nil)
		}
		at := min(pos, len(level))
		level = slices.Insert(level, at, doc)
		// Places for every term up to doc and every one placed before: the order shown stays the order stored.
		for i, d := range level[:max(at+1, placed+1)] {
			if err := setPlace(ctx, tx, siteID, vocab, d, parent, &i); err != nil {
				return err
			}
		}
		return nil
	})
	m.tree.Unlock()
	if err != nil {
		return err
	}
	m.dropCache(ctx, siteID, vocab)
	return nil
}

// treeLock is the row lock that orders a site's tree writes across the copies of Openholm: each reads the tree, then
// writes places. The mutex tree is the fast path inside a copy.
func treeLock(siteID int64) string { return "taxonomy.tree:" + strconv.FormatInt(siteID, 10) }

// setPlace writes the tree row of doc: under parent ("" = the top level) at pos (nil = unplaced).
func setPlace(ctx context.Context, conn bun.IConn, siteID int64, vocab, doc, parent string, pos *int) error {
	var p any
	if parent != "" {
		p = parent
	}
	_, err := conn.ExecContext(ctx,
		`INSERT INTO taxonomy_tree (site_id, vocabulary, term_doc, parent_doc, pos) VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT (site_id, term_doc) DO UPDATE SET vocabulary = excluded.vocabulary, parent_doc = excluded.parent_doc, pos = excluded.pos`,
		siteID, vocab, doc, p, pos)
	if err != nil {
		return fmt.Errorf("taxonomy: move: %w", err)
	}
	return nil
}

// onContent keeps the tree in step with the terms' documents and the link index in step with the entries of the
// attached types. The core announces content events after the write committed (the admin API, the trash jobs).
func (m *Module) onContent(ctx context.Context, e events.Event) {
	if e.SiteID == 0 {
		return
	}
	if v, ok := m.vocabularyOf(e.Type); ok && e.Doc != "" {
		m.onTerm(ctx, e, v)
	}
	if fields, ok := m.fieldsOf(e.Type); ok && e.Entry != "" {
		m.indexEntry(ctx, e, fields)
		m.content.DropListCache(e.SiteID)
	}
}

// onTerm handles event e of a term of v: the tree upkeep, the links of a purged term, and a cache drop of the pages
// showing the vocabulary on every event (a new, renamed, published or trashed term changes them).
func (m *Module) onTerm(ctx context.Context, e events.Event, v Vocabulary) {
	m.tree.Lock()
	err := m.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := db.Lock(ctx, tx, treeLock(e.SiteID)); err != nil {
			return err
		}
		return upkeep(ctx, tx, e, v)
	})
	m.tree.Unlock()
	if err != nil {
		slog.ErrorContext(ctx, "taxonomy: tree upkeep", "event", e.Name, "type", e.Type, "doc", e.Doc, "err", err)
	}
	if e.Name == events.ContentDeleted {
		m.unlinkTerm(ctx, e, v)
	}
	m.dropCache(ctx, e.SiteID, v.Name)
}

// upkeep applies the tree rules to event e of a term of v.
//   - saved: a new term gets a top-level row; a restored term whose parent is not alive goes to the top level.
//   - trashed: when the whole document is in the trash, its children go up to its parent; it keeps its own row,
//     the way back for a restore.
//   - deleted: when no row of the document is left, its tree row goes.
func upkeep(ctx context.Context, tx bun.Tx, e events.Event, v Vocabulary) error {
	switch e.Name {
	case events.ContentSaved:
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO taxonomy_tree (site_id, vocabulary, term_doc) VALUES (?, ?, ?) ON CONFLICT (site_id, term_doc) DO NOTHING`,
			e.SiteID, v.Name, e.Doc); err != nil {
			return err
		}
		var parent sql.NullString
		if err := tx.QueryRowContext(ctx, `SELECT parent_doc FROM taxonomy_tree WHERE site_id = ? AND term_doc = ?`,
			e.SiteID, e.Doc).Scan(&parent); err != nil {
			return err
		}
		if !parent.Valid {
			return nil
		}
		if alive, err := docCount(ctx, tx, e.SiteID, parent.String, true); err != nil || alive > 0 {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE taxonomy_tree SET parent_doc = NULL, pos = NULL WHERE site_id = ? AND term_doc = ?`,
			e.SiteID, e.Doc)
		return err
	case events.ContentTrashed:
		if alive, err := docCount(ctx, tx, e.SiteID, e.Doc, true); err != nil || alive > 0 {
			return err
		}
		return liftChildren(ctx, tx, e.SiteID, v, e.Doc)
	case events.ContentDeleted:
		if rows, err := docCount(ctx, tx, e.SiteID, e.Doc, false); err != nil || rows > 0 {
			return err
		}
		// The children went up when the document went to the trash; this only catches a missed event.
		if err := liftChildren(ctx, tx, e.SiteID, v, e.Doc); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM taxonomy_tree WHERE site_id = ? AND term_doc = ?`, e.SiteID, e.Doc)
		return err
	}
	return nil
}

// liftChildren moves the children of doc outside the trash up to doc's nearest ancestor outside the trash (the top
// level when there is none), unplaced: when doc's parent went to the trash with it, they skip it. A trashed child
// keeps its row as it is: its old parent decides where a restore puts it.
func liftChildren(ctx context.Context, tx bun.Tx, siteID int64, v Vocabulary, doc string) error {
	parent, err := parentOf(ctx, tx, siteID, doc)
	if err != nil {
		return err
	}
	seen := map[string]bool{doc: true}
	for parent != "" {
		if seen[parent] {
			parent = "" // stored parents that loop (only a write past Move could store them): the top level
			break
		}
		seen[parent] = true
		alive, err := docCount(ctx, tx, siteID, parent, true)
		if err != nil {
			return err
		}
		if alive > 0 {
			break
		}
		if parent, err = parentOf(ctx, tx, siteID, parent); err != nil {
			return err
		}
	}
	var p any
	if parent != "" {
		p = parent
	}
	_, err = tx.ExecContext(ctx,
		`UPDATE taxonomy_tree SET parent_doc = ?, pos = NULL
		 WHERE site_id = ? AND vocabulary = ? AND parent_doc = ?
		   AND term_doc IN (SELECT doc_id FROM content_entries WHERE site_id = ? AND type = ? AND trashed_at IS NULL)`,
		p, siteID, v.Name, doc, siteID, v.Type())
	return err
}

// parentOf reads the stored parent of doc: "" at the top level or without a tree row.
func parentOf(ctx context.Context, tx bun.Tx, siteID int64, doc string) (string, error) {
	var parent sql.NullString
	err := tx.QueryRowContext(ctx, `SELECT parent_doc FROM taxonomy_tree WHERE site_id = ? AND term_doc = ?`, siteID, doc).Scan(&parent)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	return parent.String, nil
}

// docCount counts the language rows of document doc, only those outside the trash when alive.
func docCount(ctx context.Context, tx bun.Tx, siteID int64, doc string, alive bool) (int, error) {
	q := `SELECT count(*) FROM content_entries WHERE site_id = ? AND doc_id = ?`
	if alive {
		q += ` AND trashed_at IS NULL`
	}
	var n int
	err := tx.QueryRowContext(ctx, q, siteID, doc).Scan(&n)
	return n, err
}
