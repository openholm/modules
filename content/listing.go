package content

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
)

// Newest returns at most limit live copies of type typ in locale on a site, the newest publication first, like
// Published (live slug and fields, shared fields overlaid), without blocks: for listing blocks. A negative limit
// means all.
func (m *Module) Newest(ctx context.Context, siteID int64, typ, locale string, limit int) ([]Entry, error) {
	if m.db == nil {
		return nil, errors.New("content: module is not registered")
	}
	args := []any{siteID, typ, locale}
	// No LIMIT clause for all: Postgres refuses a negative LIMIT, which SQLite reads as none.
	limitSQL := ""
	if limit >= 0 {
		limitSQL, args = " LIMIT ?", append(args, limit)
	}
	rows, err := m.db.QueryContext(ctx,
		`SELECT id, site_id, type, locale, published_slug, status, published_fields, '[]',
		        created_at, COALESCE(last_published_at, updated_at), published_at, doc_id, published_version, last_published_at
		 FROM content_entries WHERE site_id = ? AND type = ? AND locale = ? AND status = 'published'
		   AND published_slug IS NOT NULL AND trashed_at IS NULL ORDER BY COALESCE(last_published_at, updated_at) DESC, id DESC`+limitSQL,
		args...)
	if err != nil {
		return nil, fmt.Errorf("content: newest entries: %w", err)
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

// Listed returns the live copies of type typ in locale on a site, like Newest, in the order of the type's Sort
// (TypeDef.Sort; equal entries stay newest first), or newest publication first when it has none. At most limit
// of them; limit <= 0 means all.
func (m *Module) Listed(ctx context.Context, siteID int64, typ, locale string, limit int) ([]Entry, error) {
	m.mu.RLock()
	sortFn := m.sorts[typ]
	m.mu.RUnlock()
	if sortFn == nil {
		return m.Newest(ctx, siteID, typ, locale, cmp.Or(max(limit, 0), -1)) // a negative limit is none
	}
	all, err := m.Newest(ctx, siteID, typ, locale, -1)
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(all, sortFn)
	if limit > 0 && len(all) > limit {
		all = all[:limit]
	}
	return all, nil
}

// Describe is the title and description of e by the fields its type names; "" for a field that is missing or not
// a string.
func (m *Module) Describe(e Entry) (title, description string) {
	m.mu.RLock()
	tf, df := m.titles[e.Type], m.descs[e.Type]
	m.mu.RUnlock()
	var f map[string]any
	_ = json.Unmarshal(e.Fields, &f) // malformed fields read as empty
	title, _ = f[tf].(string)
	if df != "" {
		description, _ = f[df].(string)
	}
	return title, description
}
