package transfer

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"
)

// itemRow is a transfer_items row: a bundle key and the entry the import made of it.
type itemRow struct {
	Key, DocID, Locale, EntryID, Hash string
	RedirectFrom                      string // the old path to redirect once published; "" for none
	RedirectID                        int64  // the seo redirect the module made at a publish; 0 for none
	RedirectError                     string // why the last publish could not make the redirect; "" for none
}

// loadItems reads the transfer_items rows of a site by key.
func (m *Module) loadItems(ctx context.Context, siteID int64) (map[string]itemRow, error) {
	rows, err := m.db.QueryContext(ctx,
		`SELECT key, doc_id, locale, entry_id, hash, redirect_from, redirect_id, redirect_error FROM transfer_items WHERE site_id = ?`, siteID)
	if err != nil {
		return nil, fmt.Errorf("transfer: read items: %w", err)
	}
	defer rows.Close()
	out := map[string]itemRow{}
	for rows.Next() {
		var r itemRow
		var from, refusal sql.NullString
		var id sql.NullInt64
		if err := rows.Scan(&r.Key, &r.DocID, &r.Locale, &r.EntryID, &r.Hash, &from, &id, &refusal); err != nil {
			return nil, fmt.Errorf("transfer: read items: %w", err)
		}
		r.RedirectFrom, r.RedirectID, r.RedirectError = from.String, id.Int64, refusal.String
		out[r.Key] = r
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("transfer: read items: %w", err)
	}
	return out, nil
}

// saveItem stores the entry key was imported as, the hash of its draft now and the old path to redirect from. The
// redirect id is kept on an update: it belongs to the publish that made the redirect.
func (m *Module) saveItem(ctx context.Context, siteID int64, r itemRow) error {
	// A row of the same entry under another key (a bundle whose keys changed) gives way: an entry has one key. The
	// redirect it made goes to the new row, as it is the same entry.
	var oldFrom sql.NullString
	var oldID sql.NullInt64
	err := m.db.QueryRowContext(ctx, `SELECT redirect_from, redirect_id FROM transfer_items WHERE entry_id = ? AND NOT (site_id = ? AND key = ?)`,
		r.EntryID, siteID, r.Key).Scan(&oldFrom, &oldID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("transfer: save item %s: %w", r.Key, err)
	}
	if _, err := m.db.ExecContext(ctx, `DELETE FROM transfer_items WHERE entry_id = ? AND NOT (site_id = ? AND key = ?)`,
		r.EntryID, siteID, r.Key); err != nil {
		return fmt.Errorf("transfer: save item %s: %w", r.Key, err)
	}
	if r.RedirectFrom == "" {
		r.RedirectFrom = oldFrom.String
	}
	var from any // NULL for none
	if r.RedirectFrom != "" {
		from = r.RedirectFrom
	}
	_, err = m.db.ExecContext(ctx,
		`INSERT INTO transfer_items (site_id, key, doc_id, locale, entry_id, hash, imported_at, redirect_from) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT (site_id, key) DO UPDATE SET doc_id = excluded.doc_id, locale = excluded.locale,
		   entry_id = excluded.entry_id, hash = excluded.hash, imported_at = excluded.imported_at,
		   redirect_from = excluded.redirect_from`,
		siteID, r.Key, r.DocID, r.Locale, r.EntryID, r.Hash, time.Now().UTC().Format(time.RFC3339), from)
	if err != nil {
		return fmt.Errorf("transfer: save item %s: %w", r.Key, err)
	}
	if oldID.Valid {
		if _, err := m.db.ExecContext(ctx, `UPDATE transfer_items SET redirect_id = ? WHERE site_id = ? AND key = ? AND redirect_id IS NULL`,
			oldID.Int64, siteID, r.Key); err != nil {
			return fmt.Errorf("transfer: save item %s: %w", r.Key, err)
		}
	}
	return nil
}

// setHash records the hash of the draft of key after a later write of the same run (the link pass).
func (m *Module) setHash(ctx context.Context, siteID int64, key, hash string) error {
	if _, err := m.db.ExecContext(ctx, `UPDATE transfer_items SET hash = ? WHERE site_id = ? AND key = ?`, hash, siteID, key); err != nil {
		return fmt.Errorf("transfer: save item %s: %w", key, err)
	}
	return nil
}

// knownMedia is the file an earlier import took from src (an address, or the sum of a file of a bundle), when the
// library still has it live; "" otherwise. A failed read is logged and says none: the file is taken again.
func (m *Module) knownMedia(ctx context.Context, siteID int64, src string) string {
	var pid string
	err := m.db.QueryRowContext(ctx, `SELECT pid FROM transfer_media WHERE site_id = ? AND src = ?`, siteID, src).Scan(&pid)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			slog.ErrorContext(ctx, "transfer: read a known file", "src", short(src), "err", err)
		}
		return ""
	}
	if info, ok := m.r.Media().Lookup(ctx, siteID, pid); !ok || info.Trashed {
		return ""
	}
	return pid
}

// rememberMedia records that src gave the file pid. A failed write is logged: the next run takes the file again.
func (m *Module) rememberMedia(ctx context.Context, siteID int64, src, pid string) {
	if _, err := m.db.ExecContext(ctx,
		`INSERT INTO transfer_media (site_id, src, pid) VALUES (?, ?, ?) ON CONFLICT (site_id, src) DO UPDATE SET pid = excluded.pid`,
		siteID, src, pid); err != nil {
		slog.ErrorContext(ctx, "transfer: record a file", "src", short(src), "err", err)
	}
}

// slugTaken reports whether an entry of typ in locale other than id has slug as its draft or live address.
func (m *Module) slugTaken(ctx context.Context, siteID int64, typ, locale, slug, id string) (bool, error) {
	var n int
	err := m.db.QueryRowContext(ctx,
		`SELECT count(*) FROM content_entries WHERE site_id = ? AND type = ? AND locale = ? AND (slug = ? OR published_slug = ?)
		   AND trashed_at IS NULL AND id <> ?`, siteID, typ, locale, slug, slug, id).Scan(&n)
	if err != nil {
		return false, fmt.Errorf("transfer: slug: %w", err)
	}
	return n > 0, nil
}

// The kinds and statuses of a transfer_runs row.
const (
	kindImport = "import"
	kindExport = "export"

	statusQueued  = "queued"
	statusRunning = "running"
	statusDone    = "done"
	statusFailed  = "failed"
	statusStopped = "stopped"
)

// runRow is a transfer_runs row: one import or export started through the admin API.
type runRow struct {
	ID, SiteID          int64
	Kind, Status        string
	DryRun, Force, Stop bool
	File                string // the bundle, relative to the data directory; "" for none
	StartedAt           time.Time
	FinishedAt          time.Time // zero while the run is not over
	Report              *runReport
	CreatedBy           int64
}

// runReport is what a run stores as its report: the import or export report, and why the run failed.
type runReport struct {
	Report
	Error string `json:"error,omitempty" doc:"Why the run failed; empty unless the status is failed"`
}

func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// newRun adds a queued run and returns its id.
func (m *Module) newRun(ctx context.Context, siteID int64, kind string, dry, force bool, by int64) (int64, error) {
	var createdBy any // NULL for none
	if by != 0 {
		createdBy = by
	}
	var id int64
	err := m.db.QueryRowContext(ctx,
		`INSERT INTO transfer_runs (site_id, kind, dry_run, force, status, started_at, created_by) VALUES (?, ?, ?, ?, ?, ?, ?) RETURNING id`,
		siteID, kind, dry, force, statusQueued, stamp(time.Now()), createdBy).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("transfer: new run: %w", err)
	}
	return id, nil
}

// loadRun reads run id; siteID 0 reads it on any site. ok is false when there is no such run.
func (m *Module) loadRun(ctx context.Context, siteID, id int64) (r runRow, ok bool, err error) {
	var file, finished, report sql.NullString
	var by sql.NullInt64
	var started string
	err = m.db.QueryRowContext(ctx,
		`SELECT id, site_id, kind, dry_run, force, status, file, started_at, finished_at, report, stop, created_by
		 FROM transfer_runs WHERE id = ? AND (? = 0 OR site_id = ?)`, id, siteID, siteID).
		Scan(&r.ID, &r.SiteID, &r.Kind, &r.DryRun, &r.Force, &r.Status, &file, &started, &finished, &report, &r.Stop, &by)
	if errors.Is(err, sql.ErrNoRows) {
		return runRow{}, false, nil
	}
	if err != nil {
		return runRow{}, false, fmt.Errorf("transfer: run %d: %w", id, err)
	}
	r.File, r.CreatedBy = file.String, by.Int64
	r.StartedAt, _ = time.Parse(time.RFC3339, started)
	if finished.Valid {
		r.FinishedAt, _ = time.Parse(time.RFC3339, finished.String)
	}
	if report.Valid {
		r.Report = &runReport{}
		if err := json.Unmarshal([]byte(report.String), r.Report); err != nil {
			return runRow{}, false, fmt.Errorf("transfer: run %d: report: %w", id, err)
		}
	}
	return r, true, nil
}

// setRunFile records the bundle file of a run ("" for none).
func (m *Module) setRunFile(ctx context.Context, id int64, file string) error {
	var v any
	if file != "" {
		v = file
	}
	if _, err := m.db.ExecContext(ctx, `UPDATE transfer_runs SET file = ? WHERE id = ?`, v, id); err != nil {
		return fmt.Errorf("transfer: run %d: %w", id, err)
	}
	return nil
}

// startRun marks a run running from now, and reports whether it did. Only a queued or running run starts: one that was
// expired or stopped meanwhile stays over, so a late job cannot bring it back.
func (m *Module) startRun(ctx context.Context, id int64) (bool, error) {
	res, err := m.db.ExecContext(ctx, `UPDATE transfer_runs SET status = ?, started_at = ? WHERE id = ? AND status IN (?, ?)`,
		statusRunning, stamp(time.Now()), id, statusQueued, statusRunning)
	if err != nil {
		return false, fmt.Errorf("transfer: run %d: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("transfer: run %d: %w", id, err)
	}
	return n > 0, nil
}

// finishRun writes the outcome of a run: its status, report and bundle file ("" for none).
func (m *Module) finishRun(ctx context.Context, id int64, status string, rep runReport, file string) error {
	raw, err := json.Marshal(rep)
	if err != nil {
		return fmt.Errorf("transfer: run %d: %w", id, err)
	}
	var f any
	if file != "" {
		f = file
	}
	if _, err := m.db.ExecContext(ctx, `UPDATE transfer_runs SET status = ?, finished_at = ?, report = ?, file = ? WHERE id = ?`,
		status, stamp(time.Now()), string(raw), f, id); err != nil {
		return fmt.Errorf("transfer: run %d: %w", id, err)
	}
	return nil
}

// askStop sets the stop flag of a run of the site; false when there is no such run.
func (m *Module) askStop(ctx context.Context, siteID, id int64) (bool, error) {
	res, err := m.db.ExecContext(ctx, `UPDATE transfer_runs SET stop = TRUE WHERE id = ? AND site_id = ?`, id, siteID)
	if err != nil {
		return false, fmt.Errorf("transfer: stop run %d: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("transfer: stop run %d: %w", id, err)
	}
	return n > 0, nil
}

// stopAsked reports whether someone asked run id to stop. A failed read says no: the run goes on.
func (m *Module) stopAsked(ctx context.Context, id int64) bool {
	var stop bool
	if err := m.db.QueryRowContext(ctx, `SELECT stop FROM transfer_runs WHERE id = ?`, id).Scan(&stop); err != nil {
		slog.ErrorContext(ctx, "transfer: read the stop flag", "run", id, "err", err)
		return false
	}
	return stop
}
