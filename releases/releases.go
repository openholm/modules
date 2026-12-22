// Package releases is the releases module: per site, release sources (a key and a GitHub repository) whose latest
// stable release is fetched every hour and on demand and kept in the module's table. Pages read only the table: a
// render never calls GitHub, and a fetch that fails keeps the last good data. Its blocks (download,
// extension-install; blocks.go) show a source's files, and link to the latest release on GitHub without data.
package releases

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/uptrace/bun"

	"openholm.com/core/events"
	"openholm.com/core/jobs"
	"openholm.com/core/module"
	"openholm.com/core/rendercache"
	"openholm.com/modules/blocks"
	"openholm.com/modules/releases/migrations"
)

//go:embed strings/en.json
var stringFiles embed.FS

const (
	name       = "releases"
	permManage = "releases.manage"
	// jobRefresh runs every hour for every site with sources; jobRefreshSite is queued for one site by the refresh
	// operation and by a save of the sources (a scheduled job cannot be queued).
	jobRefresh     = "releases.refresh"
	jobRefreshSite = "releases.refresh_site"
	// tagPrefix + key is the render cache tag of a page showing that source.
	tagPrefix = "releases:"
	// maxSources is the most sources a site has.
	maxSources = 10
)

// settingsSchema is the "releases" settings group of a site. The schema cannot say that keys are unique: a repeated
// key is ignored when the sources are read, the first one wins.
var settingsSchema = fmt.Sprintf(`{
  "type": "object", "title": "App releases",
  "description": "The GitHub repositories whose latest release the site shows. Checked every hour; Run now on the Background jobs screen checks at once.",
  "additionalProperties": false,
  "properties": {
    "sources": {"type": "array", "title": "Release sources", "maxItems": %d, "default": [], "uniqueItems": true,
      "x-openholm-add": "Add a source",
      "description": "A key names the source in the download blocks; the repository is owner/name on GitHub. Keys must differ.",
      "items": {"type": "object", "additionalProperties": false, "required": ["key", "repo"],
        "properties": {
          "key": {"type": "string", "title": "Key", "pattern": %q,
            "description": "Lower-case letters, digits and -, starting with a letter: app, extension"},
          "repo": {"type": "string", "title": "GitHub repository", "pattern": %q,
            "description": "owner/name, like acme/nimbus-app"}
        }}}
  }
}`, maxSources, keyRe.String(), repoRe.String())

// Asset is one file of a release.
type Asset struct {
	Name string `json:"name"`
	Size int64  `json:"size"` // bytes
	URL  string `json:"url"`  // always https://github.com/{repo}/releases/download/…
}

// Release is the latest stable release of a source: Version is the tag without the "v" ("0.1.0" for "v0.1.0").
// Downloads is the download count of the source's repository, all releases together; -1 until a count succeeded.
type Release struct {
	Key, Repo, Version, Tag, NotesURL string
	PublishedAt                       time.Time
	Assets                            []Asset
	Downloads                         int64
}

// Find is the first asset whose name matches pattern as a whole: {v} stands for the version, * for any run of
// characters (none included); everything else is literal, case included. An empty pattern matches nothing.
func (r Release) Find(pattern string) (Asset, bool) {
	if pattern == "" {
		return Asset{}, false
	}
	var b strings.Builder
	b.WriteString("^")
	for i, part := range strings.Split(pattern, "*") {
		if i > 0 {
			b.WriteString(".*")
		}
		b.WriteString(strings.ReplaceAll(regexp.QuoteMeta(part), regexp.QuoteMeta("{v}"), regexp.QuoteMeta(r.Version)))
	}
	b.WriteString("$")
	re, err := regexp.Compile(b.String())
	if err != nil {
		return Asset{}, false
	}
	for _, a := range r.Assets {
		if re.MatchString(a.Name) {
			return a, true
		}
	}
	return Asset{}, false
}

// LatestURL is the GitHub page of repo's latest release: the link a page offers when it has no data.
func LatestURL(repo string) string { return "https://github.com/" + repo + "/releases/latest" }

// Source is one release source of a site.
type Source struct{ Key, Repo string }

// Module is the releases module.
type Module struct {
	blocks *blocks.Module
	r      module.Registrar
	db     *bun.DB
	store  *store
	api    string // GitHub API base, without a trailing slash; a test's server in tests
	token  string // GitHub token sent with every request; "" sends none
	client *http.Client
	now    func() time.Time
}

// Option sets up the module in New.
type Option func(*Module)

// WithToken makes every GitHub request carry token (a read-only token for public repositories raises the limit
// from 60 requests an hour per IP). An empty token sends none.
func WithToken(token string) Option { return func(m *Module) { m.token = token } }

// New returns the releases module, which adds its blocks (download, extension-install) to b.
func New(b *blocks.Module, opts ...Option) *Module {
	m := &Module{blocks: b, api: "https://api.github.com", client: &http.Client{Timeout: 10 * time.Second}, now: time.Now}
	for _, o := range opts {
		o(m)
	}
	return m
}

// Info implements module.Module. Bump Version by hand with a public change: below 1.0 an additive change is a patch
// and a minor bump is breaking.
func (m *Module) Info() module.Info {
	return module.Info{
		Name: name, Version: "0.1.7", Description: "Latest GitHub releases of the site's apps",
		Requires: map[string]string{"blocks": ">=0.2.5"},
	}
}

// Register implements module.Module.
func (m *Module) Register(r module.Registrar) error {
	m.r, m.db = r, r.DB()
	m.store = &store{db: m.db}
	r.Migrations(migrations.FS)
	r.Permission(module.Permission{ID: permManage, Label: "Set the app release sources and refresh them", Group: "Releases"})
	r.Settings(module.SettingsGroup{
		ID: name, Label: "App releases", Scope: module.ScopeSite, Perm: permManage, Order: 40, Section: module.SectionSiteLook,
		Schema: json.RawMessage(settingsSchema),
	})
	strs, err := fs.Sub(stringFiles, "strings")
	if err != nil {
		return err
	}
	r.Strings(strs)
	if err := m.registerBlocks(r); err != nil {
		return err
	}
	r.Job(jobs.Def{Name: jobRefresh, Schedule: "every 1h", Timeout: time.Minute, Run: m.refreshJob})
	r.Job(jobs.Def{Name: jobRefreshSite, Timeout: time.Minute, Run: m.refreshJob})
	r.Subscribe(events.SettingsChanged, 0, m.sourcesSaved)
	r.API(m.registerAPI)
	r.MCPTool(module.MCPTool{
		Name: "releases_refresh",
		Description: "Fetch the latest GitHub release of every release source of a site now, instead of waiting for " +
			"the hourly check. It only queues the check and answers at once; the site shows the new version within a " +
			"minute. Use it after an app release was published on GitHub. Only stable releases tagged vX.Y.Z count. " +
			"It also counts the downloads of each repository again.",
		Op: "releases-refresh",
		Input: json.RawMessage(`{"type": "object", "properties": {
			"site": {"type": "integer", "description": "The site id (list_sites)"}}, "required": ["site"]}`),
	})
	return nil
}

// Latest is the stored release of the site's source key; ok is false when there is none yet (no source, never
// fetched, or every fetch failed).
func (m *Module) Latest(ctx context.Context, siteID int64, key string) (Release, bool, error) {
	r, found, err := m.store.get(ctx, siteID, key)
	if err != nil || !found || r.Version == "" {
		return Release{}, false, err
	}
	return r.Release, true, nil
}

// ForPage is Latest for a page being rendered with ctx: the page is tagged "releases:<key>" for the render cache, so a
// refresh that changes the source drops it. Without data (or when it cannot be read) it is nil and the page is not
// kept, so the fallback a page shows then is not served once the data is there.
func (m *Module) ForPage(ctx context.Context, siteID int64, key string) *Release {
	rendercache.Tag(ctx, tagPrefix+key)
	rel, ok, err := m.Latest(ctx, siteID, key)
	if err != nil {
		slog.ErrorContext(ctx, "releases: read for a page", "site", siteID, "key", key, "err", err)
	}
	if !ok {
		rendercache.NoStore(ctx)
		return nil
	}
	return &rel
}

// sources reads the site's sources: what the schema refuses and a repeated key are left out. ok is false when the
// setting could not be read, so a refresh then neither fetches nor deletes anything.
func (m *Module) sources(ctx context.Context, siteID int64) (out []Source, ok bool) {
	list, ok := m.r.Setting(ctx, siteID, name+".sources").([]any)
	if !ok {
		return nil, false
	}
	seen := map[string]bool{}
	for _, it := range list {
		o, _ := it.(map[string]any)
		key, _ := o["key"].(string)
		repo, _ := o["repo"].(string)
		if !keyRe.MatchString(key) || !validRepo(repo) || seen[key] || len(out) == maxSources {
			continue
		}
		seen[key] = true
		out = append(out, Source{Key: key, Repo: repo})
	}
	return out, true
}

// sourcesSaved queues a refresh of a site whose sources were saved, so a new source shows and a removed one goes
// without waiting for the hourly run.
func (m *Module) sourcesSaved(ctx context.Context, e events.Event) {
	if e.Group != name || e.SiteID == 0 {
		return
	}
	if err := m.queueRefresh(ctx, e.SiteID); err != nil {
		slog.ErrorContext(ctx, "releases: queue a refresh", "site", e.SiteID, "err", err)
	}
}

// queueRefresh queues one refresh of the site; one already waiting absorbs it.
func (m *Module) queueRefresh(ctx context.Context, siteID int64) error {
	return m.r.Enqueue(ctx, m.db, jobRefreshSite, siteID, nil, fmt.Sprintf("site:%d", siteID))
}

// refreshJob runs a refresh: of the job's site, else of the site of the payload {"siteID"}, else of every site.
func (m *Module) refreshJob(ctx context.Context, j jobs.Job) error {
	siteID := j.SiteID
	if siteID == 0 && len(j.Payload) > 0 {
		var p struct {
			SiteID int64 `json:"siteID"`
		}
		if err := json.Unmarshal(j.Payload, &p); err != nil {
			return fmt.Errorf("releases: payload: %w", err)
		}
		siteID = p.SiteID
	}
	return m.refresh(ctx, siteID)
}

// fetched is the answer of one repository in a run: its latest release and its download count.
type fetched struct {
	rel      Release
	err      error
	count    int64
	countErr error
}

// refresh fetches the sources of the site only (0: of every site) where the module is on, each repository once,
// stores what came and drops the cached pages of every source whose data changed. A failed fetch is recorded on its
// sources, not returned: the status shows it and the next run tries again. Sources no longer set are deleted.
func (m *Module) refresh(ctx context.Context, only int64) error {
	ids := []int64{only}
	if only == 0 {
		list, err := m.r.Sites().List(ctx)
		if err != nil {
			return fmt.Errorf("releases: list sites: %w", err)
		}
		ids = ids[:0]
		for _, s := range list {
			ids = append(ids, s.ID)
		}
	}
	got := map[string]fetched{} // by repository, case folded
	var errs []error
	for _, id := range ids {
		on, err := m.r.Sites().ModuleOn(ctx, id, name)
		if err != nil {
			errs = append(errs, fmt.Errorf("releases: module switch of site %d: %w", id, err))
			continue
		}
		if !on {
			continue
		}
		srcs, ok := m.sources(ctx, id)
		if !ok {
			errs = append(errs, fmt.Errorf("releases: the sources of site %d cannot be read", id))
			continue
		}
		keep := make([]string, 0, len(srcs))
		for _, src := range srcs {
			if err := ctx.Err(); err != nil {
				return errors.Join(append(errs, err)...) // out of time: what was not fetched is not a GitHub failure
			}
			keep = append(keep, src.Key)
			f, done := got[strings.ToLower(src.Repo)]
			if !done {
				f.rel, f.err = m.fetch(ctx, src.Repo)
				if err := ctx.Err(); err != nil {
					return errors.Join(append(errs, err)...) // the run's time ran out during the fetch: not GitHub's failure
				}
				f.count, f.countErr = m.downloads(ctx, src.Repo)
				if err := ctx.Err(); err != nil {
					return errors.Join(append(errs, err)...) // likewise during the count
				}
				got[strings.ToLower(src.Repo)] = f
			}
			if err := m.apply(ctx, id, src, f); err != nil {
				errs = append(errs, err)
			}
		}
		removed, err := m.store.removeExcept(ctx, id, keep)
		if err != nil {
			errs = append(errs, err)
		}
		for _, key := range removed {
			m.dropPages(ctx, id, key)
		}
	}
	return errors.Join(errs...)
}

// apply stores the answer f for the site's source src: the release, then the count. A failed count keeps the last
// one, unless it came from another repository than the source names now.
func (m *Module) apply(ctx context.Context, siteID int64, src Source, f fetched) error {
	old, found, err := m.store.get(ctx, siteID, src.Key)
	if err != nil {
		return err
	}
	repoChanged := found && !strings.EqualFold(old.Repo, src.Repo)
	var changed bool
	if f.err != nil {
		slog.WarnContext(ctx, "releases: fetch failed", "site", siteID, "key", src.Key, "repo", src.Repo, "err", f.err)
		changed, err = m.store.fail(ctx, siteID, src, cut(f.err.Error(), maxError), m.now())
	} else {
		rel := f.rel
		rel.Key, rel.Repo = src.Key, src.Repo
		changed, err = m.store.succeed(ctx, siteID, rel, m.now())
	}
	var countChanged bool
	var countErr error
	if f.countErr != nil {
		slog.WarnContext(ctx, "releases: count failed", "site", siteID, "key", src.Key, "repo", src.Repo, "err", f.countErr)
		countChanged, countErr = m.store.countFailed(ctx, siteID, src.Key, cut(f.countErr.Error(), maxError), repoChanged)
	} else {
		countChanged, countErr = m.store.counted(ctx, siteID, src.Key, f.count, m.now())
	}
	if changed || countChanged {
		m.dropPages(ctx, siteID, src.Key)
	}
	return errors.Join(err, countErr)
}

// dropPages drops the cached pages of the site that show the source key.
func (m *Module) dropPages(ctx context.Context, siteID int64, key string) {
	m.r.Publish(ctx, events.Event{Name: events.CacheDrop, SiteID: siteID, Tag: tagPrefix + key})
}
