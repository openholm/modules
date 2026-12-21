package content

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"openholm.com/core/db"
	"openholm.com/core/module"
	"openholm.com/core/site"
)

// Translations: every language of a document is its own entry with its own draft,
// publication and history, sharing doc_id. A translation keeps the language it was made from
// (source_locale) and the live version of that source it matches (source_version); it is
// Outdated, computed on read, while the source is live with a newer version.

// Modes of Translate.
const (
	TranslateCopy  = "copy"
	TranslateEmpty = "empty"
)

// sourceLiveVersion selects, for the content_entries row in scope, the live version of the entry
// it was translated from: NULL for an original or a source that is not live.
const sourceLiveVersion = `SELECT s.published_version FROM content_entries s
	WHERE s.site_id = content_entries.site_id AND s.type = content_entries.type
	  AND s.doc_id = content_entries.doc_id AND s.locale = content_entries.source_locale
	  AND s.published_slug IS NOT NULL AND s.trashed_at IS NULL`

func invalid(ptr, msg string) error {
	return module.ValidationError{Errors: []module.FieldError{{Pointer: ptr, Message: msg}}}
}

var errHasLanguage = invalid("/locale", "the page is already in this language")

// Translate implements module.Collection. The new entry is a draft of the same document in
// locale, by by, at the source's address (with a "-2"… suffix when another page of that
// language has it); blocks get new ids.
func (c collection) Translate(ctx context.Context, siteID int64, id, locale, mode string, by int64) (module.Entry, error) {
	if mode != TranslateCopy && mode != TranslateEmpty {
		return module.Entry{}, invalid("/mode", "copy or empty")
	}
	src, err := c.Get(ctx, siteID, id)
	if err != nil {
		return module.Entry{}, err
	}
	s, err := c.m.site(ctx, siteID)
	if err != nil {
		return module.Entry{}, fmt.Errorf("content: translate: %w", err)
	}
	if !s.HasLocale(locale) {
		return module.Entry{}, invalid("/locale", "not a language of the site")
	}
	for _, l := range src.Languages {
		if l.Locale == locale && l.Status != StatusMissing {
			return module.Entry{}, errHasLanguage
		}
	}
	slug, fields, blocksJSON := src.Slug, src.Fields, src.Blocks
	var srcVersion any // NULL: the source was never published
	if src.Live != nil {
		slug, fields, blocksJSON = src.Live.Slug, src.Live.Fields, src.Live.Blocks
		srcVersion = src.PublishedVersion
	}
	if mode == TranslateEmpty {
		fields, blocksJSON = json.RawMessage(`{}`), json.RawMessage(`[]`)
	}
	fields = withoutShared(fields, c.m.SharedFields(c.typ)) // read from the default language, never stored here
	fresh, err := freshBlockIDs(blocksJSON)
	if err != nil {
		return module.Entry{}, fmt.Errorf("content: translate: %w", err)
	}
	if slug, err = c.freeSlug(ctx, siteID, locale, slug); err != nil {
		return module.Entry{}, err
	}
	newID, err := uuid.NewV7()
	if err != nil {
		return module.Entry{}, err
	}
	now, err := c.m.stamp("")
	if err != nil {
		return module.Entry{}, err
	}
	_, err = c.m.db.ExecContext(ctx,
		`INSERT INTO content_entries (id, doc_id, site_id, type, locale, slug, status, fields, blocks,
		   created_at, updated_at, created_by, updated_by, created_by_token, updated_by_token, source_locale, source_version)
		 VALUES (?, ?, ?, ?, ?, ?, 'draft', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		newID.String(), src.DocID, siteID, c.typ, locale, slug, string(fields), fresh, now, now, by, by, tokenArg(ctx), tokenArg(ctx),
		src.Locale, srcVersion)
	switch {
	case db.IsUnique(err, "doc_id"):
		return module.Entry{}, errHasLanguage
	case db.IsUnique(err, ""):
		return module.Entry{}, errSlugTaken
	case err != nil:
		return module.Entry{}, fmt.Errorf("content: translate: %w", err)
	}
	return c.Get(ctx, siteID, newID.String())
}

// freeSlug returns slug, or the first of slug-2, slug-3… that no entry of locale uses as its
// draft or live address.
func (c collection) freeSlug(ctx context.Context, siteID int64, locale, slug string) (string, error) {
	for n := 1; n <= 100; n++ {
		cand := slug
		if n > 1 {
			cand = fmt.Sprintf("%s-%d", slug, n)
		}
		var one int
		err := c.m.db.QueryRowContext(ctx,
			`SELECT 1 FROM content_entries WHERE site_id = ? AND type = ? AND locale = ? AND (slug = ? OR published_slug = ?)
			   AND trashed_at IS NULL`,
			siteID, c.typ, locale, cand, cand).Scan(&one)
		if errors.Is(err, sql.ErrNoRows) {
			return cand, nil
		}
		if err != nil {
			return "", fmt.Errorf("content: translate: %w", err)
		}
	}
	return "", errSlugTaken
}

// freshBlockIDs returns the blocks array raw with a new id in every block; the rest of each
// block is kept.
func freshBlockIDs(raw json.RawMessage) (string, error) {
	var items []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return "", err
	}
	if len(items) == 0 {
		return "[]", nil
	}
	used := map[string]bool{}
	for _, it := range items {
		it["id"], _ = json.Marshal(newBlockID(used))
	}
	out, err := json.Marshal(items)
	return string(out), err
}

// MarkUpToDate implements module.Collection. It records the source's live version, so the
// version stamp moves but the draft, its author and the history stay. The live version must be
// sourceVersion, the one reviewed (else ErrSourceChanged, a source that is not live included).
// An original and a translation already up to date are returned as they are.
func (c collection) MarkUpToDate(ctx context.Context, siteID int64, id, version string, sourceVersion int, _ int64) (module.Entry, error) {
	st, err := c.loadAt(ctx, siteID, id, version)
	if err != nil {
		return module.Entry{}, err
	}
	if st.sourceLocale == "" {
		return c.Get(ctx, siteID, id)
	}
	var live sql.NullInt64
	err = c.m.db.QueryRowContext(ctx, `SELECT (`+sourceLiveVersion+`) FROM content_entries WHERE id = ? AND trashed_at IS NULL`, id).Scan(&live)
	if err != nil {
		return module.Entry{}, fmt.Errorf("content: mark up to date: %w", err)
	}
	if !live.Valid || live.Int64 != int64(sourceVersion) {
		return module.Entry{}, module.ErrSourceChanged
	}
	if live == st.sourceVersion {
		return c.Get(ctx, siteID, id)
	}
	now, err := c.m.stamp(st.version)
	if err != nil {
		return module.Entry{}, err
	}
	res, err := c.m.db.ExecContext(ctx,
		`UPDATE content_entries SET source_version = ?, updated_at = ?
		 WHERE id = ? AND site_id = ? AND type = ? AND updated_at = ? AND trashed_at IS NULL`,
		live.Int64, now, id, siteID, c.typ, st.version)
	if err != nil {
		return module.Entry{}, fmt.Errorf("content: mark up to date: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return module.Entry{}, err
	} else if n == 0 {
		return module.Entry{}, c.conflict(ctx, siteID, id)
	}
	return c.Get(ctx, siteID, id)
}

// withLanguages fills e.Outdated and e.Languages from the other entries of its document.
func (c collection) withLanguages(ctx context.Context, e *module.Entry) error {
	rows, err := c.m.db.QueryContext(ctx,
		`SELECT `+collCols+` FROM content_entries WHERE site_id = ? AND type = ? AND doc_id = ? AND trashed_at IS NULL
		 ORDER BY locale`,
		e.SiteID, c.typ, e.DocID)
	if err != nil {
		return fmt.Errorf("content: languages: %w", err)
	}
	defer rows.Close()
	var group []module.Entry
	for rows.Next() {
		g, err := c.scan(rows, false)
		if err != nil {
			return fmt.Errorf("content: languages: %w", err)
		}
		group = append(group, g)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("content: languages: %w", err)
	}
	s, err := c.m.site(ctx, e.SiteID)
	if err != nil {
		return fmt.Errorf("content: languages: %w", err)
	}
	decorate(s, e, group)
	return nil
}

// decorate sets e.Outdated and e.Languages, group being every entry of e's document.
func decorate(s site.Site, e *module.Entry, group []module.Entry) {
	e.Outdated = outdated(*e, group)
	e.Languages = make([]module.LangState, 0, len(s.Locales))
	seen := map[string]bool{}
	for _, l := range s.Locales {
		seen[l.Code] = true
		g, ok := inLocale(group, l.Code)
		if !ok {
			e.Languages = append(e.Languages, module.LangState{Locale: l.Code, Status: StatusMissing})
			continue
		}
		e.Languages = append(e.Languages, langState(g, group))
	}
	for _, g := range group { // a language the site no longer lists
		if !seen[g.Locale] {
			e.Languages = append(e.Languages, langState(g, group))
		}
	}
}

func langState(g module.Entry, group []module.Entry) module.LangState {
	return module.LangState{Locale: g.Locale, ID: g.ID, Status: g.Status, Changed: g.Changed, Outdated: outdated(g, group)}
}

// outdated: e is a translation whose source is live with a newer version than e matches.
func outdated(e module.Entry, group []module.Entry) bool {
	if e.SourceLocale == "" {
		return false
	}
	src, ok := inLocale(group, e.SourceLocale)
	return ok && src.Live != nil && src.PublishedVersion > e.SourceVersion
}

func inLocale(group []module.Entry, locale string) (module.Entry, bool) {
	for _, g := range group {
		if g.Locale == locale {
			return g, true
		}
	}
	return module.Entry{}, false
}

// representative is the entry that names a document: the default language's, else the first
// in the site's language order, else any.
func representative(s site.Site, group []module.Entry) module.Entry {
	if e, ok := inLocale(group, s.DefaultLocale); ok {
		return e
	}
	for _, l := range s.Locales {
		if e, ok := inLocale(group, l.Code); ok {
			return e
		}
	}
	return group[0]
}

// localeClash refuses a default-language address that is a language code of the site: "/uk"
// opens the language and "/en", the default, redirects to "/" (reverse of localeGuard).
func (c collection) localeClash(s site.Site, locale, slug string) error {
	if locale != s.DefaultLocale || !s.HasLocale(slug) || c.m.Path(c.typ, slug) != "/"+slug {
		return nil
	}
	return invalid("/slug", fmt.Sprintf("/%s is the address of the language %q: choose another", slug, slug))
}

// renameClash is localeClash for a new draft address of st; an unchanged address passes.
func (c collection) renameClash(ctx context.Context, st stored, slug string) error {
	if slug == st.draft.slug {
		return nil
	}
	s, err := c.m.site(ctx, st.siteID)
	if err != nil {
		return fmt.Errorf("content: check address: %w", err)
	}
	return c.localeClash(s, st.locale, slug)
}

// NoIndex reports whether entry fields hide the page from search engines (seo.noindex), for the
// language switcher, hreflang and the sitemap. Malformed fields or seo fields fail closed: true,
// with the decode error.
func NoIndex(fields json.RawMessage) (bool, error) {
	var f struct {
		SEO *struct {
			NoIndex *bool `json:"noindex"`
		} `json:"seo"`
	}
	if err := json.Unmarshal(fields, &f); err != nil {
		return true, fmt.Errorf("content: seo fields: %w", err)
	}
	return f.SEO != nil && f.SEO.NoIndex != nil && *f.SEO.NoIndex, nil
}

// Translations returns the live copies of document doc in every language it is published in, like
// Published (live slug and fields), without blocks.
func (m *Module) Translations(ctx context.Context, siteID int64, typ, doc string) ([]Entry, error) {
	if m.db == nil {
		return nil, errors.New("content: module is not registered")
	}
	return m.liveRows(ctx, siteID, typ, ` AND doc_id = ?`, doc)
}

// liveRows reads the live copies of the entries of type typ on site siteID matching the condition and (columns of
// content_entries, "" for all), by locale then live slug; UpdatedAt is the newest publication and shared fields are
// overlaid, as in Published.
func (m *Module) liveRows(ctx context.Context, siteID int64, typ, and string, args ...any) ([]Entry, error) {
	rows, err := m.db.QueryContext(ctx,
		`SELECT id, site_id, type, locale, published_slug, status, published_fields, '[]',
		        created_at, COALESCE(last_published_at, updated_at), published_at, doc_id, published_version, last_published_at
		 FROM content_entries WHERE site_id = ? AND type = ?`+and+` AND status = 'published'
		   AND published_slug IS NOT NULL AND trashed_at IS NULL ORDER BY locale, published_slug`,
		append([]any{siteID, typ}, args...)...)
	if err != nil {
		return nil, fmt.Errorf("content: live entries: %w", err)
	}
	out, err := scanEntries(rows)
	if err != nil {
		return nil, err
	}
	if err := m.overlayLive(ctx, siteID, typ, out); err != nil {
		return nil, err
	}
	return out, nil
}

// scanEntries reads and closes rows of selectEntry's columns.
func scanEntries(rows *sql.Rows) ([]Entry, error) {
	defer rows.Close()
	var out []Entry
	for rows.Next() {
		e, err := scanEntry(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// Live returns the live copies of every entry of type typ on a site, in every language, like
// Published (live slug and fields), without blocks: for the sitemap.
func (m *Module) Live(ctx context.Context, siteID int64, typ string) ([]Entry, error) {
	if m.db == nil {
		return nil, errors.New("content: module is not registered")
	}
	return m.liveRows(ctx, siteID, typ, "")
}
