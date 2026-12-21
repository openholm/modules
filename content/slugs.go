package content

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
)

// Redirect looks up an old address: when slug is a former live address of an entry of the
// same site, type and locale that is live now, it returns that entry's current live slug.
// Chains collapse because every old address points to the entry, never to another old
// address. Anything else, and any read error (logged), is ok == false.
func (m *Module) Redirect(ctx context.Context, siteID int64, typ, locale, slug string) (target string, ok bool) {
	if m.db == nil {
		return "", false
	}
	err := m.db.QueryRowContext(ctx,
		`SELECT e.published_slug FROM content_slugs s JOIN content_entries e ON e.id = s.entry_id
		 WHERE s.site_id = ? AND s.type = ? AND s.locale = ? AND s.slug = ?
		   AND e.status = 'published' AND e.published_slug IS NOT NULL AND e.published_slug <> s.slug
		   AND e.trashed_at IS NULL`,
		siteID, typ, locale, slug).Scan(&target)
	switch {
	case err == nil:
		return target, true
	case errors.Is(err, sql.ErrNoRows):
	default:
		slog.ErrorContext(ctx, "content: slug history lookup", "slug", slug, "err", err)
	}
	return "", false
}
