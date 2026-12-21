package releases

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/uptrace/bun"
)

const stampLayout = "2006-01-02T15:04:05Z"

func stamp(t time.Time) string { return t.UTC().Format(stampLayout) }

// row is one source's stored state: its release (Version empty until a fetch succeeded), the last success and the
// failure since then; its download count (Release.Downloads, -1 until counted), the last count and its failure.
type row struct {
	Release
	FetchedAt      time.Time // zero: never fetched
	Error          string
	ErrorAt        time.Time // zero: no failure since the last success
	DownloadsAt    time.Time // zero: never counted
	DownloadsError string
}

// store keeps the releases_latest rows.
type store struct{ db *bun.DB }

const rowColumns = `key, repo, version, tag, notes_url, published_at, assets, COALESCE(fetched_at, ''), error, COALESCE(error_at, ''),
	COALESCE(downloads, -1), COALESCE(downloads_at, ''), downloads_error`

func scanRow(sc interface{ Scan(...any) error }) (row, error) {
	var r row
	var published, assets, fetched, errAt, countedAt string
	if err := sc.Scan(&r.Key, &r.Repo, &r.Version, &r.Tag, &r.NotesURL, &published, &assets, &fetched, &r.Error, &errAt,
		&r.Downloads, &countedAt, &r.DownloadsError); err != nil {
		return row{}, err
	}
	r.DownloadsAt = parseStamp(countedAt)
	if err := json.Unmarshal([]byte(assets), &r.Assets); err != nil {
		return row{}, fmt.Errorf("releases: assets of %s: %w", r.Key, err)
	}
	r.PublishedAt, r.FetchedAt, r.ErrorAt = parseStamp(published), parseStamp(fetched), parseStamp(errAt)
	return r, nil
}

func parseStamp(s string) time.Time {
	t, _ := time.Parse(stampLayout, s)
	return t
}

// get returns the row of the site's key; ok is false when there is none.
func (s *store) get(ctx context.Context, siteID int64, key string) (row, bool, error) {
	r, err := scanRow(s.db.QueryRowContext(ctx, `SELECT `+rowColumns+` FROM releases_latest WHERE site_id = ? AND key = ?`, siteID, key))
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return row{}, false, nil
	case err != nil:
		return row{}, false, fmt.Errorf("releases: read %s: %w", key, err)
	}
	return r, true, nil
}

// list returns the site's rows by key.
func (s *store) list(ctx context.Context, siteID int64) (map[string]row, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+rowColumns+` FROM releases_latest WHERE site_id = ?`, siteID)
	if err != nil {
		return nil, fmt.Errorf("releases: list: %w", err)
	}
	defer rows.Close()
	out := map[string]row{}
	for rows.Next() {
		r, err := scanRow(rows)
		if err != nil {
			return nil, err
		}
		out[r.Key] = r
	}
	return out, rows.Err()
}

// sameData reports whether a and b show the same on a page.
func sameData(a, b Release) bool {
	return a.Repo == b.Repo && a.Version == b.Version && a.Tag == b.Tag && a.NotesURL == b.NotesURL &&
		a.PublishedAt.Equal(b.PublishedAt) && slices.Equal(a.Assets, b.Assets)
}

// succeed stores rel (Key and Repo set) as fetched at now, clearing the failure; changed is true when a page showing
// the source now shows something else.
func (s *store) succeed(ctx context.Context, siteID int64, rel Release, now time.Time) (changed bool, err error) {
	old, found, err := s.get(ctx, siteID, rel.Key)
	if err != nil {
		return false, err
	}
	assets, err := json.Marshal(nonNil(rel.Assets))
	if err != nil {
		return false, fmt.Errorf("releases: encode assets: %w", err)
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO releases_latest
		(site_id, key, repo, version, tag, notes_url, published_at, assets, fetched_at, error, error_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, '', NULL)
		ON CONFLICT (site_id, key) DO UPDATE SET repo = excluded.repo, version = excluded.version, tag = excluded.tag,
			notes_url = excluded.notes_url, published_at = excluded.published_at, assets = excluded.assets,
			fetched_at = excluded.fetched_at, error = '', error_at = NULL`,
		siteID, rel.Key, rel.Repo, rel.Version, rel.Tag, rel.NotesURL, stampOrEmpty(rel.PublishedAt), string(assets), stamp(now)); err != nil {
		return false, fmt.Errorf("releases: store %s: %w", rel.Key, err)
	}
	return !found || !sameData(old.Release, rel), nil
}

// fail records that the fetch of src failed at now with msg. The last good data stays, unless it came from another
// repository than the source names now: that is cleared, and changed is true when there was any.
func (s *store) fail(ctx context.Context, siteID int64, src Source, msg string, now time.Time) (changed bool, err error) {
	old, found, err := s.get(ctx, siteID, src.Key)
	if err != nil {
		return false, err
	}
	switch {
	case !found:
		// A run beside this one may have stored the key since get: its data stays, only the failure is recorded.
		_, err = s.db.ExecContext(ctx, `INSERT INTO releases_latest (site_id, key, repo, error, error_at) VALUES (?, ?, ?, ?, ?)
			ON CONFLICT (site_id, key) DO UPDATE SET error = excluded.error, error_at = excluded.error_at`,
			siteID, src.Key, src.Repo, msg, stamp(now))
	case !strings.EqualFold(old.Repo, src.Repo):
		changed = old.Version != ""
		_, err = s.db.ExecContext(ctx, `UPDATE releases_latest SET repo = ?, version = '', tag = '', notes_url = '',
			published_at = '', assets = '[]', fetched_at = NULL, error = ?, error_at = ? WHERE site_id = ? AND key = ?`,
			src.Repo, msg, stamp(now), siteID, src.Key)
	default:
		_, err = s.db.ExecContext(ctx, `UPDATE releases_latest SET error = ?, error_at = ? WHERE site_id = ? AND key = ?`,
			msg, stamp(now), siteID, src.Key)
	}
	if err != nil {
		return false, fmt.Errorf("releases: record the failure of %s: %w", src.Key, err)
	}
	return changed, nil
}

// counted stores n as the download count of the site's key, counted at now, clearing the count's failure; changed is
// true when a page showing the source now shows another number. The row is there (apply stored the release first).
func (s *store) counted(ctx context.Context, siteID int64, key string, n int64, now time.Time) (changed bool, err error) {
	old, found, err := s.get(ctx, siteID, key)
	if err != nil || !found {
		return false, err
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE releases_latest SET downloads = ?, downloads_at = ?, downloads_error = ''
		WHERE site_id = ? AND key = ?`, n, stamp(now), siteID, key); err != nil {
		return false, fmt.Errorf("releases: store the count of %s: %w", key, err)
	}
	return old.Downloads != n, nil
}

// countFailed records that the count of the site's key failed with msg (no time of a failed count is kept). The
// last count stays, unless clear (it came from another repository than the source names now): then it goes, and
// changed is true when there was one.
func (s *store) countFailed(ctx context.Context, siteID int64, key, msg string, clear bool) (changed bool, err error) {
	old, found, err := s.get(ctx, siteID, key)
	if err != nil || !found {
		return false, err
	}
	q := `UPDATE releases_latest SET downloads_error = ? WHERE site_id = ? AND key = ?`
	if clear {
		q = `UPDATE releases_latest SET downloads = NULL, downloads_at = NULL, downloads_error = ? WHERE site_id = ? AND key = ?`
		changed = old.Downloads >= 0
	}
	if _, err := s.db.ExecContext(ctx, q, msg, siteID, key); err != nil {
		return false, fmt.Errorf("releases: record the failed count of %s: %w", key, err)
	}
	return changed, nil
}

// removeExcept deletes the site's rows whose key is not in keep and returns the deleted keys that had data.
func (s *store) removeExcept(ctx context.Context, siteID int64, keep []string) ([]string, error) {
	rows, err := s.list(ctx, siteID)
	if err != nil {
		return nil, err
	}
	var shown []string
	for key, r := range rows {
		if slices.Contains(keep, key) {
			continue
		}
		if _, err := s.db.ExecContext(ctx, `DELETE FROM releases_latest WHERE site_id = ? AND key = ?`, siteID, key); err != nil {
			return shown, fmt.Errorf("releases: delete %s: %w", key, err)
		}
		if r.Version != "" {
			shown = append(shown, key)
		}
	}
	slices.Sort(shown)
	return shown, nil
}

func stampOrEmpty(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return stamp(t)
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}
