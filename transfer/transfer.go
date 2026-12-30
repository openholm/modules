package transfer

import (
	"context"
	"embed"
	"io"
	"io/fs"
	"os"

	"github.com/uptrace/bun"

	"openholm.com/core/events"
	"openholm.com/core/module"
	"openholm.com/modules/content"
	"openholm.com/modules/seo"
	"openholm.com/modules/taxonomy"
	"openholm.com/modules/transfer/migrations"
)

//go:embed strings/en.json
var stringFiles embed.FS

// Module is the transfer module: it imports bundles into a site as drafts and exports a site's content as a bundle.
type Module struct {
	content *content.Module
	seo     *seo.Module
	tax     *taxonomy.Module // nil: terms of a bundle are reported and dropped

	r     module.Registrar
	db    *bun.DB
	media module.MediaWriter
	// fromURL fetches a picture of the old site into the library; nil is the core's MediaWriter.FromURL. Tests
	// replace it: the core's fetch refuses the local test servers.
	fromURL func(ctx context.Context, siteID int64, rawURL string, by int64) (pid string, dup bool, err error)
	stdout  io.Writer // what the commands print
}

// New returns the transfer module writing entries through c. tax may be nil (modules have no optional dependencies):
// terms are then reported and dropped.
func New(c *content.Module, s *seo.Module, tax *taxonomy.Module) *Module {
	return &Module{content: c, seo: s, tax: tax, stdout: os.Stdout}
}

// Info implements module.Module. Bump Version by hand with a public change: below 1.0 an additive change is a patch
// and a minor bump is breaking.
func (m *Module) Info() module.Info {
	return module.Info{
		Name: "transfer", Version: "0.1.3", Description: "Import and export of content bundles",
		Requires: map[string]string{"content": ">=0.2.9", "blocks": ">=0.2.8", "seo": ">=0.1.9"},
	}
}

// Register implements module.Module.
func (m *Module) Register(r module.Registrar) error {
	m.r, m.db, m.media = r, r.DB(), r.MediaWriter()
	r.Migrations(migrations.FS)
	r.Subscribe(events.ContentPublished, 0, m.onPublished)
	r.Subscribe(events.ContentTrashed, 0, m.onRemoved)
	r.Subscribe(events.ContentUnpublished, 0, m.onRemoved)
	r.Command("import", "--site S --file BUNDLE.zip|DIR [--dry-run] [--force]  import a content bundle as drafts (S: id or name); exit 1 if an entry failed", m.importCommand)
	r.Command("export", "--site S --out FILE.zip  export the site's content (every entry but terms, as drafts) as a bundle", m.exportCommand)
	strs, err := fs.Sub(stringFiles, "strings")
	if err != nil {
		return err
	}
	r.Strings(strs)
	m.defineJobs()
	r.API(m.registerAPI)
	m.registerTools()
	return nil
}

// fetch takes the picture at rawURL into the site's library.
func (m *Module) fetch(ctx context.Context, siteID int64, rawURL string, by int64) (string, error) {
	f := m.fromURL
	if f == nil {
		f = m.media.FromURL
	}
	pid, _, err := f(ctx, siteID, rawURL, by)
	return pid, err
}

// saved announces a draft write the way the admin API and "content put" do, so the media index and the taxonomy
// links follow it.
func (m *Module) saved(ctx context.Context, typ string, e module.Entry) {
	m.r.Publish(ctx, events.Event{Name: events.ContentSaved, SiteID: e.SiteID, Type: typ, Doc: e.DocID, Entry: e.ID, Locale: e.Locale})
}

// deleted announces an entry erased for good, so what indexed it lets go.
func (m *Module) deleted(ctx context.Context, typ string, e module.Entry) {
	m.r.Publish(ctx, events.Event{Name: events.ContentDeleted, SiteID: e.SiteID, Type: typ, Doc: e.DocID, Entry: e.ID, Locale: e.Locale})
}
