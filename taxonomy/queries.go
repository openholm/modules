package taxonomy

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/uptrace/bun"

	"openholm.com/core/rendercache"
)

// Term is a term as a view in one language shows it.
type Term struct {
	Doc    string
	Title  string // the live title in a live view, the draft's otherwise
	Slug   string // the live slug in a live view, the draft's otherwise
	Locale string // the language of the row shown: the view's, else the site's default (fallback)
	Path   string // the titles of its ancestors, the top-level one first, joined by " › "; "" at the top level
	Live   bool   // the row shown is live
}

// TreeTerm is a term in a vocabulary's tree.
type TreeTerm struct {
	Term
	Parent   string // the nearest ancestor the view shows; "" at the top level
	Depth    int    // 0 at the top level
	Count    int    // entries in the view's language linked to the term or a term below it, each once
	Children int    // the terms the view shows right under it
}

// pick chooses the row of t a view in locale shows: that language's, else the site's default language's. A live
// view takes only a live row and skips the term without one; a draft view (the admin) takes any row as a last resort,
// the first language in code order. It returns the row's language.
func (f *forest) pick(t *term, locale string, live bool) (string, bool) {
	for _, l := range []string{locale, f.def} {
		if r, ok := t.rows[l]; ok && (!live || r.liveSlug != "") {
			return l, true
		}
	}
	if live {
		return "", false
	}
	locales := slices.Sorted(maps.Keys(t.rows))
	if len(locales) == 0 {
		return "", false
	}
	return locales[0], true
}

// view builds the Term of t a view in locale shows; false when the view skips it.
func (f *forest) view(t *term, locale string, live bool) (Term, bool) {
	l, ok := f.pick(t, locale, live)
	if !ok {
		return Term{}, false
	}
	r := t.rows[l]
	out := Term{Doc: t.doc, Locale: l, Live: r.liveSlug != "", Title: r.title, Slug: r.slug}
	if live {
		out.Title, out.Slug = r.liveTitle, r.liveSlug
	}
	var path []string
	for _, a := range f.ancestors(t.doc) {
		at := f.terms[a]
		if al, ok := f.pick(at, locale, live); ok { // an ancestor the view skips is left out of the path
			if live {
				path = append(path, at.rows[al].liveTitle)
			} else {
				path = append(path, at.rows[al].title)
			}
		}
	}
	out.Path = strings.Join(path, " › ")
	return out, true
}

// TermsOf lists the terms an entry of attached type typ picks in its terms field named field ("categories"), with
// fields the entry's fields (its draft's or its live copy's), as a view in locale shows them, in the stored order.
// An id that is not a term of the field's vocabulary outside the trash is skipped, and so, when live, is a term with
// no live row in locale or the default language. ErrNotFound for a type or field not attached.
func (m *Module) TermsOf(ctx context.Context, siteID int64, typ, field, locale string, fields json.RawMessage, live bool) ([]Term, error) {
	all, _ := m.fieldsOf(typ)
	i := slices.IndexFunc(all, func(f termsField) bool { return f.name == field })
	if i < 0 {
		return nil, ErrNotFound
	}
	f := all[i]
	ids := f.termIDs(fields)
	rendercache.Tag(ctx, "taxonomy:"+f.vocabulary)
	for _, id := range ids {
		rendercache.Tag(ctx, "doc:"+id)
	}
	out := []Term{}
	if len(ids) == 0 {
		return out, nil
	}
	fr, err := m.open(ctx, siteID, f.vocabulary)
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		t, ok := fr.terms[id]
		if !ok {
			continue
		}
		if x, ok := fr.view(t, locale, live); ok {
			out = append(out, x)
		}
	}
	return out, nil
}

// Tree lists the terms of vocab outside the trash as a view in locale shows them, in tree order (each term, then
// its subtree). A term the view skips (live, without a live row in locale or the default language) is left out and
// the terms below it hang from its nearest shown ancestor. Count is per locale and includes the entries of the
// terms below; Children counts the shown terms right under a term.
func (m *Module) Tree(ctx context.Context, siteID int64, vocab, locale string, live bool) ([]TreeTerm, error) {
	f, err := m.open(ctx, siteID, vocab)
	if err != nil {
		return nil, err
	}
	m.tagListing(ctx, vocab)
	own, err := m.linkedEntries(ctx, siteID, vocab, locale, live)
	if err != nil {
		return nil, err
	}
	// The entries of each term's subtree, each once.
	under := map[string]map[string]bool{}
	var collect func(doc string) map[string]bool
	collect = func(doc string) map[string]bool {
		set := map[string]bool{}
		for _, id := range own[doc] {
			set[id] = true
		}
		for _, c := range f.children[doc] {
			maps.Copy(set, collect(c.doc))
		}
		under[doc] = set
		return set
	}
	collect("")
	out := []TreeTerm{}
	at := map[string]int{} // doc -> index in out
	var walk func(parent, shown string, depth int)
	walk = func(parent, shown string, depth int) {
		for _, c := range f.children[parent] {
			x, ok := f.view(c, locale, live)
			if !ok {
				walk(c.doc, shown, depth)
				continue
			}
			rendercache.Tag(ctx, "doc:"+c.doc)
			at[c.doc] = len(out)
			out = append(out, TreeTerm{Term: x, Parent: shown, Depth: depth, Count: len(under[c.doc])})
			if shown != "" {
				out[at[shown]].Children++
			}
			walk(c.doc, c.doc, depth+1)
		}
	}
	walk("", "", 0)
	return out, nil
}

// linkedEntries maps each term of vocab to the entries in locale outside the trash linked to it, from their live
// copies when live, else from their drafts.
func (m *Module) linkedEntries(ctx context.Context, siteID int64, vocab, locale string, live bool) (map[string][]string, error) {
	rows, err := m.db.QueryContext(ctx,
		`SELECT DISTINCT l.term_doc, l.entry_id FROM taxonomy_links l JOIN content_entries c ON c.id = l.entry_id
		 WHERE l.site_id = ? AND l.vocabulary = ? AND l.live = ? AND l.locale = ? AND c.trashed_at IS NULL`,
		siteID, vocab, live, locale)
	if err != nil {
		return nil, fmt.Errorf("taxonomy: read links: %w", err)
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var doc, id string
		if err := rows.Scan(&doc, &id); err != nil {
			return nil, fmt.Errorf("taxonomy: read links: %w", err)
		}
		out[doc] = append(out[doc], id)
	}
	return out, rows.Err()
}

// tagListing tags the render with what a list of the entries or terms of vocab shows: the vocabulary (its terms and
// tree) and the attached types that pick from it (an entry published, unpublished or trashed changes the counts).
func (m *Module) tagListing(ctx context.Context, vocab string) {
	rendercache.Tag(ctx, "taxonomy:"+vocab)
	for _, typ := range m.attachedTypes(vocab) {
		rendercache.Tag(ctx, "type:"+typ)
	}
}

// limitClause is " LIMIT ?" with limit when it is above 0; none for no limit (SQLite's LIMIT -1 is not portable).
func limitClause(limit int) (string, []any) {
	if limit <= 0 {
		return "", nil
	}
	return " LIMIT ?", []any{limit}
}

// EntriesOf lists the ids of the entries in locale outside the trash linked to term doc of vocab or to a term below
// it, by their live copies when live, else by their drafts: newest first publication first (an entry never published
// by its creation), at most limit (0: all) from offset. total counts them all. ErrNotFound when doc is not a term of
// vocab outside the trash.
func (m *Module) EntriesOf(ctx context.Context, siteID int64, vocab, doc, locale string, live bool, limit, offset int) (ids []string, total int, err error) {
	f, err := m.open(ctx, siteID, vocab)
	if err != nil {
		return nil, 0, err
	}
	if _, ok := f.terms[doc]; !ok {
		return nil, 0, ErrNotFound
	}
	rendercache.Tag(ctx, "doc:"+doc)
	m.tagListing(ctx, vocab)
	docs := append([]string{doc}, f.descendants(doc)...)
	const linked = `SELECT l.entry_id FROM taxonomy_links l
		WHERE l.site_id = ? AND l.vocabulary = ? AND l.term_doc IN (?) AND l.live = ? AND l.locale = ?`
	args := []any{siteID, siteID, vocab, bun.In(docs), live, locale}
	if err := m.db.QueryRowContext(ctx,
		`SELECT count(*) FROM content_entries c WHERE c.site_id = ? AND c.trashed_at IS NULL AND c.id IN (`+linked+`)`,
		args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("taxonomy: entries of a term: %w", err)
	}
	offset = max(offset, 0)
	// SQLite takes no OFFSET without a LIMIT: with no limit the rows before offset are skipped here.
	page := ""
	if limit > 0 {
		page, args = " LIMIT ? OFFSET ?", append(args, limit, offset)
	}
	rows, err := m.db.QueryContext(ctx,
		`SELECT c.id FROM content_entries c WHERE c.site_id = ? AND c.trashed_at IS NULL AND c.id IN (`+linked+`)
		 ORDER BY COALESCE(c.published_at, c.created_at) DESC, c.id DESC`+page, args...)
	if err != nil {
		return nil, 0, fmt.Errorf("taxonomy: entries of a term: %w", err)
	}
	ids, err = scanIDs(rows)
	if err != nil {
		return nil, 0, fmt.Errorf("taxonomy: entries of a term: %w", err)
	}
	if limit <= 0 {
		ids = ids[min(offset, len(ids)):]
	}
	return ids, total, nil
}

// Related lists the ids of the live entries of the same type and language as entry id that share terms with its
// live copy (terms outside the trash), most shared terms first, then newest first publication first; at most limit
// (0: all). An entry not live shares none. ErrNotFound when id is not an entry of the site outside the trash.
func (m *Module) Related(ctx context.Context, siteID int64, entryID string, limit int) ([]string, error) {
	var typ, doc string
	err := m.db.QueryRowContext(ctx,
		`SELECT type, doc_id FROM content_entries WHERE site_id = ? AND id = ? AND trashed_at IS NULL`, siteID, entryID).Scan(&typ, &doc)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("taxonomy: related: %w", err)
	}
	rendercache.Tag(ctx, "doc:"+doc, "type:"+typ)
	// The shared terms count only while they are outside the trash: a term trashed or restored changes the list.
	fields, _ := m.fieldsOf(typ)
	for _, f := range fields {
		rendercache.Tag(ctx, "taxonomy:"+f.vocabulary)
	}
	lim, limArgs := limitClause(limit)
	rows, err := m.db.QueryContext(ctx,
		`SELECT o.entry_id FROM taxonomy_links s
		 JOIN taxonomy_links o ON o.site_id = s.site_id AND o.vocabulary = s.vocabulary AND o.term_doc = s.term_doc
		      AND o.type = s.type AND o.locale = s.locale AND o.live = TRUE AND o.doc_id <> s.doc_id
		 JOIN content_entries c ON c.id = o.entry_id AND c.trashed_at IS NULL
		 WHERE s.site_id = ? AND s.entry_id = ? AND s.live = TRUE
		   AND EXISTS (SELECT 1 FROM content_entries t WHERE t.site_id = s.site_id AND t.doc_id = s.term_doc AND t.trashed_at IS NULL)
		 GROUP BY o.entry_id
		 ORDER BY count(DISTINCT o.term_doc) DESC, MAX(c.published_at) DESC NULLS LAST, o.entry_id DESC`+lim,
		append([]any{siteID, entryID}, limArgs...)...)
	if err != nil {
		return nil, fmt.Errorf("taxonomy: related: %w", err)
	}
	ids, err := scanIDs(rows)
	if err != nil {
		return nil, fmt.Errorf("taxonomy: related: %w", err)
	}
	return ids, nil
}

// scanIDs reads a column of ids and closes rows.
func scanIDs(rows *sql.Rows) ([]string, error) {
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}
