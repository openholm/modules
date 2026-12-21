package transfer

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"openholm.com/core/jobs"
)

const (
	// jobRun runs one import or export of the admin API: payload {"run": id}.
	jobRun = "transfer.run"
	// jobCleanup forgets old runs daily.
	jobCleanup = "transfer.cleanup"
	// keepDays is how long a run, its report and an export's zip are kept.
	keepDays = 30
	// strayAge is how old a file of the transfer folder that no run names must be before the clean-up removes it: a
	// run being written (an upload, an export's part file) is younger.
	strayAge = 24 * time.Hour
	// runDir is the folder under the data directory that holds the bundles of runs.
	runDir = "transfer"
	// staleAfter is how long after its start (for a queued run, after it was asked for) a run that is still queued or
	// running, and whose job is gone from the core queue, is taken for dead: the 2 hours of the job and a margin. A job
	// that is still waiting or running keeps its run alive however long that takes.
	staleAfter = 2*time.Hour + 30*time.Minute
	// staleError is the error in the report of such a run.
	staleError = "the run did not finish"
)

// defineJobs adds the module's jobs. Their labels on the Background jobs screen are the transfer.job.* strings.
func (m *Module) defineJobs() {
	m.r.Job(jobs.Def{Name: jobRun, Heavy: true, Timeout: 2 * time.Hour, Run: m.runJob})
	m.r.Job(jobs.Def{Name: jobCleanup, Schedule: "daily 03:40", Run: m.cleanupJob})
}

// runFile is the name of the bundle of run id, relative to the data directory.
func runFile(id int64) string { return filepath.Join(runDir, strconv.FormatInt(id, 10)+".zip") }

// enqueueRun queues the job of run id. The dedupe key keeps one waiting job per run. An import's job is pinned to this
// copy of Openholm: its uploaded bundle is in this copy's data directory (the core pins on Postgres only; SQLite copies
// share the data directory).
func (m *Module) enqueueRun(ctx context.Context, siteID, id int64, pinned bool) error {
	return m.r.EnqueueWith(ctx, m.db, jobRun, siteID, map[string]int64{"run": id}, "run:"+strconv.FormatInt(id, 10),
		jobs.EnqueueOpts{Pinned: pinned})
}

// runJob runs the import or export of a run. Only a run that is queued or running is worked on: one marked done,
// failed or stopped is over, so a second run of the job does nothing. A run that fails is marked failed with the
// reason in its report and the job succeeds, so the runner does not repeat a broken bundle six times; so is one that
// ran out of its time. The job returns an error only when the database fails around the run (reading it, marking
// it running, writing its outcome), or when the server stops during the run: the run then stays running with its
// upload, and the runner queues the job again, which resumes harmlessly (an import is idempotent by key).
func (m *Module) runJob(ctx context.Context, j jobs.Job) error {
	var p struct {
		Run int64 `json:"run"`
	}
	if err := json.Unmarshal(j.Payload, &p); err != nil || p.Run <= 0 {
		slog.WarnContext(ctx, "transfer: a run job without a run", "payload", string(j.Payload))
		return nil
	}
	r, ok, err := m.loadRun(ctx, 0, p.Run)
	if err != nil {
		return err
	}
	if !ok || (r.Status != statusQueued && r.Status != statusRunning) {
		return nil
	}
	started, err := m.startRun(ctx, r.ID)
	if err != nil {
		return err
	}
	if !started {
		// The run was ended (expired, stopped) since it was read: a late job leaves it as it is.
		return nil
	}

	var (
		rep  runReport
		file string // the bundle the run keeps
	)
	switch {
	case r.Stop:
		rep.Report = emptyReport()
		err = ErrStopped
	case r.Kind == kindImport:
		rep.Report, err = m.importRun(ctx, r)
	case r.Kind == kindExport:
		rep.Report, err = m.exportRun(ctx, r)
		if err == nil {
			file = runFile(r.ID)
		}
	default:
		err = fmt.Errorf("unknown kind %q", r.Kind)
	}
	if err != nil && errors.Is(ctx.Err(), context.Canceled) {
		// The server stops: leave the run and its upload for the next attempt.
		return err
	}

	status := statusDone
	switch {
	case errors.Is(err, ErrStopped):
		status = statusStopped
	case err != nil:
		status, rep.Error = statusFailed, err.Error()
	}
	if err := m.finishRun(context.WithoutCancel(ctx), r.ID, status, rep, file); err != nil {
		return err
	}
	// The upload goes once its run is over; the clean-up removes a file that stays behind.
	if r.Kind == kindImport {
		if err := os.Remove(filepath.Join(m.r.DataDir(), runFile(r.ID))); err != nil && !errors.Is(err, os.ErrNotExist) {
			slog.WarnContext(ctx, "transfer: remove the bundle of a run", "run", r.ID, "err", err)
		}
	}
	return nil
}

// emptyReport is the report of a run that did nothing.
func emptyReport() Report {
	return Report{TermsCreated: []string{}, Items: []ItemReport{}, Problems: []Problem{}}
}

// importRun imports the uploaded bundle of r. The bundle is opened as the CLI opens one, so every limit of a bundle
// applies; ShouldStop reads the run's stop flag between entries.
func (m *Module) importRun(ctx context.Context, r runRow) (Report, error) {
	b, problems, closer, err := Open(filepath.Join(m.r.DataDir(), runFile(r.ID)))
	if err != nil {
		return emptyReport(), err
	}
	defer closer.Close()
	rep, err := m.Import(ctx, b, ImportOptions{SiteID: r.SiteID, By: r.CreatedBy, DryRun: r.DryRun, Force: r.Force,
		ShouldStop: func() bool { return m.stopAsked(ctx, r.ID) }})
	rep.Problems = append(problems, rep.Problems...)
	if rep.Items == nil {
		rep.Items = []ItemReport{}
	}
	if rep.TermsCreated == nil {
		rep.TermsCreated = []string{}
	}
	return rep, err
}

// exportRun writes the site's bundle to a part file and moves it into place when it is whole, so the file of a
// run is never half written.
func (m *Module) exportRun(ctx context.Context, r runRow) (rep Report, err error) {
	dir := filepath.Join(m.r.DataDir(), runDir)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return emptyReport(), err
	}
	f, err := os.CreateTemp(dir, strconv.FormatInt(r.ID, 10)+".zip.*.part")
	if err != nil {
		return emptyReport(), err
	}
	defer func() {
		if err != nil {
			f.Close()
			os.Remove(f.Name())
		}
	}()
	if rep, err = m.Export(ctx, r.SiteID, f); err != nil {
		return rep, err
	}
	if err = f.Close(); err != nil {
		return rep, err
	}
	if err = os.Rename(f.Name(), filepath.Join(m.r.DataDir(), runFile(r.ID))); err != nil {
		return rep, err
	}
	return rep, nil
}

// cleanupJob deletes the runs older than 30 days with their files, and the files of the transfer folder that no
// run names (an upload or a part file a crash left behind) once they are a day old.
func (m *Module) cleanupJob(ctx context.Context, _ jobs.Job) error {
	if err := m.expireRuns(ctx); err != nil {
		return err
	}
	cutoff := stamp(time.Now().AddDate(0, 0, -keepDays))
	rows, err := m.db.QueryContext(ctx, `SELECT id, file FROM transfer_runs WHERE started_at < ?`, cutoff)
	if err != nil {
		return fmt.Errorf("transfer: clean up: %w", err)
	}
	type old struct {
		id   int64
		file sql.NullString
	}
	var olds []old
	for rows.Next() {
		var o old
		if err := rows.Scan(&o.id, &o.file); err != nil {
			rows.Close()
			return fmt.Errorf("transfer: clean up: %w", err)
		}
		olds = append(olds, o)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("transfer: clean up: %w", err)
	}
	for _, o := range olds {
		// The file goes first: a run row is what names a file, so a row left after a failed removal retries it.
		if o.file.Valid {
			if err := os.Remove(filepath.Join(m.r.DataDir(), o.file.String)); err != nil && !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("transfer: clean up run %d: %w", o.id, err)
			}
		}
		if _, err := m.db.ExecContext(ctx, `DELETE FROM transfer_runs WHERE id = ?`, o.id); err != nil {
			return fmt.Errorf("transfer: clean up run %d: %w", o.id, err)
		}
	}
	return m.removeStrays(ctx)
}

// noLiveJob is the condition that a run has no job in the core queue that is waiting (a first attempt, or a retry
// after a failure) or running. Heavy jobs run one at a time and a failed job is retried after 1 h and 6 h, so a run
// can wait far longer than staleAfter and is still not dead while its job is.
const noLiveJob = `NOT EXISTS (SELECT 1 FROM core_jobs j WHERE j.name = ? AND j.dedupe = 'run:' || CAST(transfer_runs.id AS TEXT)
	AND j.status IN ('queued', 'running'))`

// failedJob is the last_error of the latest failed job of a run (NULL when none failed): its retries are over, or
// the copy of Openholm that held its upload stopped.
const failedJob = `(SELECT j.last_error FROM core_jobs j WHERE j.name = ? AND j.dedupe = 'run:' || CAST(transfer_runs.id AS TEXT)
	AND j.status = 'failed' ORDER BY j.id DESC LIMIT 1)`

// expireRuns marks failed the runs still queued or running that have no job left in the core queue: at once when
// their job failed (with the job's error), staleAfter after their start otherwise; it removes their uploads. A late
// job of such a run finds it failed and does nothing.
func (m *Module) expireRuns(ctx context.Context) error {
	rows, err := m.db.QueryContext(ctx, `SELECT id, kind, `+failedJob+` FROM transfer_runs WHERE status IN (?, ?)
		AND (started_at < ? OR `+failedJob+` IS NOT NULL) AND `+noLiveJob,
		jobRun, statusQueued, statusRunning, stamp(time.Now().Add(-staleAfter)), jobRun, jobRun)
	if err != nil {
		return fmt.Errorf("transfer: end stale runs: %w", err)
	}
	type stale struct {
		id   int64
		kind string
		why  string
	}
	var runs []stale
	for rows.Next() {
		var r stale
		var failed sql.NullString
		if err := rows.Scan(&r.id, &r.kind, &failed); err != nil {
			rows.Close()
			return fmt.Errorf("transfer: end stale runs: %w", err)
		}
		r.why = staleError
		if failed.String != "" {
			r.why = failed.String
		}
		runs = append(runs, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("transfer: end stale runs: %w", err)
	}
	for _, r := range runs {
		raw, err := json.Marshal(runReport{Report: emptyReport(), Error: r.why})
		if err != nil {
			return fmt.Errorf("transfer: end stale runs: %w", err)
		}
		// Only while it is still not over and has no job: a job that ended it or appeared meanwhile keeps its own say.
		res, err := m.db.ExecContext(ctx, `UPDATE transfer_runs SET status = ?, finished_at = ?, report = ?, file = NULL
			WHERE id = ? AND status IN (?, ?) AND `+noLiveJob, statusFailed, stamp(time.Now()), string(raw), r.id,
			statusQueued, statusRunning, jobRun)
		if err != nil {
			return fmt.Errorf("transfer: end stale run %d: %w", r.id, err)
		}
		if n, err := res.RowsAffected(); err != nil || n == 0 {
			continue
		}
		// An import's upload goes with its run; an export's part file is a stray the clean-up removes after a day.
		if r.kind == kindImport {
			if err := os.Remove(filepath.Join(m.r.DataDir(), runFile(r.id))); err != nil && !errors.Is(err, os.ErrNotExist) {
				slog.WarnContext(ctx, "transfer: remove the bundle of a run", "run", r.id, "err", err)
			}
		}
	}
	return nil
}

// removeStrays removes the files of the transfer folder that no run names and that are older than strayAge.
func (m *Module) removeStrays(ctx context.Context) error {
	dir := filepath.Join(m.r.DataDir(), runDir)
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("transfer: clean up: %w", err)
	}
	named := map[string]bool{}
	rows, err := m.db.QueryContext(ctx, `SELECT id, status, file FROM transfer_runs`)
	if err != nil {
		return fmt.Errorf("transfer: clean up: %w", err)
	}
	for rows.Next() {
		var id int64
		var status string
		var file sql.NullString
		if err := rows.Scan(&id, &status, &file); err != nil {
			rows.Close()
			return fmt.Errorf("transfer: clean up: %w", err)
		}
		// The bundle of a run that has not ended is its own even before the row records it.
		if status == statusQueued || status == statusRunning {
			named[filepath.Base(runFile(id))] = true
		}
		if file.Valid {
			named[filepath.Base(file.String)] = true
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("transfer: clean up: %w", err)
	}
	for _, e := range entries {
		if e.IsDir() || named[e.Name()] {
			continue
		}
		info, err := e.Info()
		if err != nil || time.Since(info.ModTime()) < strayAge {
			continue
		}
		if err := os.Remove(filepath.Join(dir, e.Name())); err != nil && !errors.Is(err, os.ErrNotExist) {
			slog.WarnContext(ctx, "transfer: remove a stray file", "file", e.Name(), "err", err)
		}
	}
	return nil
}

// storeUpload copies an uploaded bundle to the file of run id, through a part file so the job never reads half a
// bundle.
func (m *Module) storeUpload(id int64, src io.Reader) (err error) {
	dir := filepath.Join(m.r.DataDir(), runDir)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, strconv.FormatInt(id, 10)+".zip.*.part")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			f.Close()
			os.Remove(f.Name())
		}
	}()
	if _, err = io.Copy(f, src); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(m.r.DataDir(), runFile(id)))
}
