package transfer

import (
	"context"
	"io"

	"openholm.com/core/jobs"
	"openholm.com/core/module"
)

// RunJob runs the transfer.run job j, as the job runner would.
func RunJob(m *Module, ctx context.Context, j jobs.Job) error { return m.runJob(ctx, j) }

// RunCleanup runs the transfer.cleanup job.
func RunCleanup(m *Module, ctx context.Context) error { return m.cleanupJob(ctx, jobs.Job{}) }

// SetStdout sends what the commands of m print to w.
func SetStdout(m *Module, w io.Writer) { m.stdout = w }

// SetFromURL replaces how m fetches a picture by URL.
func SetFromURL(m *Module, f func(ctx context.Context, siteID int64, rawURL string, by int64) (string, bool, error)) {
	m.fromURL = f
}

// MediaWriter is the core's media writer m stores files with.
func MediaWriter(m *Module) module.MediaWriter { return m.media }

// SetMediaWriter replaces the media writer of m.
func SetMediaWriter(m *Module, w module.MediaWriter) { m.media = w }

// RedirectFrom is redirectFrom.
var RedirectFrom = redirectFrom

// SaveItem writes a transfer_items row of key for entry, as an import does.
func SaveItem(m *Module, siteID int64, key, entry, redirectFrom string) error {
	return m.saveItem(context.Background(), siteID, itemRow{Key: key, DocID: "d-" + entry, Locale: "uk", EntryID: entry,
		Hash: "h", RedirectFrom: redirectFrom})
}

// SetRedirectID stores the redirect the module made for key.
func SetRedirectID(m *Module, siteID int64, key string, id int64) {
	m.setRedirectID(context.Background(), siteID, key, id)
}
