package releases

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"

	"github.com/go-chi/chi/v5"

	"openholm.com/core/app"
	"openholm.com/core/config"
	"openholm.com/core/events"
	"openholm.com/core/jobs"
	"openholm.com/core/module"
	"openholm.com/core/site"
	"openholm.com/core/themekit"
	"openholm.com/modules/blocks"
	"openholm.com/modules/content"
	"openholm.com/modules/pages"
)

type env struct {
	app *app.App
	m   *Module
	gh  *fakeGitHub
	log *eventLog
	c   *content.Module // with pages only (newPageEnv)
}

// eventLog keeps the cache.drop events the app published.
type eventLog struct {
	mu     sync.Mutex
	events []events.Event
}

func (*eventLog) Info() module.Info { return module.Info{Name: "eventlog", Version: "0.1.0"} }
func (l *eventLog) Register(r module.Registrar) error {
	r.Subscribe(events.CacheDrop, 0, func(_ context.Context, e events.Event) {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.events = append(l.events, e)
	})
	return nil
}

// take returns the events kept so far and forgets them.
func (l *eventLog) take() []events.Event {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := l.events
	l.events = nil
	return out
}

// probe serves /rel/{key}: the version ForPage gives for the request's site, "none" for nil, as a block's prepare
// step reading it would show it.
type probe struct{ m *Module }

func (probe) Info() module.Info { return module.Info{Name: "probe", Version: "0.1.0"} }
func (p probe) Register(r module.Registrar) error {
	r.PublicRoute(http.MethodGet, "/rel/{key}", func(w http.ResponseWriter, r *http.Request) {
		s, _ := site.FromContext(r.Context())
		rel := p.m.ForPage(r.Context(), s.ID, chi.URLParam(r, "key"))
		if rel == nil {
			fmt.Fprint(w, "none")
			return
		}
		fmt.Fprint(w, "v"+rel.Version)
	})
	return nil
}

// newEnv builds a real app with blocks and releases, migrated, fetching from a fake GitHub; it has no site yet.
func newEnv(t *testing.T) env { return buildEnv(t, false) }

// newPageEnv is newEnv with the content and pages modules, so a page entry shows the module's blocks.
func newPageEnv(t *testing.T) env { return buildEnv(t, true) }

func buildEnv(t *testing.T, withPages bool) env {
	t.Helper()
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	ctx := context.Background()
	gh := newGitHub(t)
	b := blocks.New()
	m := New(b)
	m.api = gh.srv.URL
	log := &eventLog{}
	parts := []module.Module{b, m, probe{m}, log, themekit.Dir(filepath.Join("testdata", "themes", "plain"))}
	var c *content.Module
	if withPages {
		c = content.New(b)
		parts = append(parts, c, pages.New(c))
	}
	cfg := config.Config{Addr: "127.0.0.1:0", DataDir: t.TempDir(), AdminHost: "admin.localhost"}
	a, err := app.New(ctx, cfg, parts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	if err := a.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	return env{app: a, m: m, gh: gh, log: log, c: c}
}

// site adds a site on host with the release sources given as the JSON of the setting ("" saves nothing).
func (e env) site(t *testing.T, host, sources string) site.Site {
	t.Helper()
	s, err := e.app.Sites().Create(context.Background(), site.CreateInput{Name: host, Host: host, DefaultLocale: "en", Theme: "plain"})
	if err != nil {
		t.Fatal(err)
	}
	if sources != "" {
		e.setSources(t, s.ID, sources)
	}
	return s
}

// setSources saves the site's sources as the settings API would, without its event.
func (e env) setSources(t *testing.T, siteID int64, sources string) {
	t.Helper()
	if _, err := e.m.db.Exec(`INSERT INTO core_settings (site_id, grp, value, updated_at) VALUES (?, 'releases', ?, '2026-11-27T00:00:00Z')
		ON CONFLICT (site_id, grp) DO UPDATE SET value = excluded.value`, siteID, `{"sources":`+sources+`}`); err != nil {
		t.Fatal(err)
	}
}

func (e env) get(t *testing.T, host, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Host = host
	rec := httptest.NewRecorder()
	e.app.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s%s = %d: %s", host, path, rec.Code, rec.Body)
	}
	return rec
}

func (e env) refreshAll(t *testing.T) {
	t.Helper()
	if err := e.m.refreshJob(context.Background(), jobs.Job{Name: jobRefresh}); err != nil {
		t.Fatal(err)
	}
}

func (e env) latest(t *testing.T, siteID int64, key string) (Release, bool) {
	t.Helper()
	rel, ok, err := e.m.Latest(context.Background(), siteID, key)
	if err != nil {
		t.Fatal(err)
	}
	return rel, ok
}

func TestFindPattern(t *testing.T) {
	rel := Release{Version: "0.1.0", Assets: []Asset{
		{Name: "Nimbus_0.1.0_aarch64.dmg", Size: 1, URL: "u1"},
		{Name: "Nimbus-0.1.0-1.x86_64.rpm", Size: 2, URL: "u2"},
		{Name: "Nimbus_0.1.0_x64-setup.exe", Size: 3, URL: "u3"},
		{Name: "SHA256SUMS", Size: 4, URL: "u4"},
		{Name: "SHA256SUMS.asc", Size: 5, URL: "u5"},
	}}
	for pattern, want := range map[string]string{
		"Nimbus_{v}_aarch64.dmg":    "Nimbus_0.1.0_aarch64.dmg",
		"Nimbus-{v}-*.x86_64.rpm":   "Nimbus-0.1.0-1.x86_64.rpm",
		"Nimbus_{v}_*-setup.exe":    "Nimbus_0.1.0_x64-setup.exe",
		"SHA256SUMS":               "SHA256SUMS",
		"SHA256SUMS.asc":           "SHA256SUMS.asc",
		"*.dmg":                    "Nimbus_0.1.0_aarch64.dmg",
		"Nimbus_{v}_x86_64.dmg":     "",
		"Nimbus_0.2.0_aarch64.dmg":  "",
		"Nimbus_{v}_aarch64":        "", // the whole name must match
		"SHA256SUMS*":              "SHA256SUMS",
		"Nimbus.{v}.aarch64.dmg":    "", // a dot is a dot
		"Nimbus-{v}-?.x86_64.rpm":   "", // only * is special
		"":                         "",
		"nimbus_{v}_aarch64.dmg":    "", // case counts
		"Nimbus_{v}_aarch64.dmg*x":  "",
		"Nimbus_{v}_aarch64.dmg{v}": "",
	} {
		a, ok := rel.Find(pattern)
		if ok != (want != "") || a.Name != want {
			t.Errorf("Find(%q) = %+v, %v; want %q", pattern, a, ok, want)
		}
	}
	if a, ok := rel.Find("SHA256SUMS"); !ok || a.Size != 4 || a.URL != "u4" {
		t.Errorf("Find keeps size and URL: %+v", a)
	}
	if got := LatestURL("acme/nimbus-app"); got != "https://github.com/acme/nimbus-app/releases/latest" {
		t.Errorf("LatestURL = %q", got)
	}
}

func TestJobRefreshesEverySiteWithSources(t *testing.T) {
	e := newEnv(t)
	k := e.site(t, "nimbus.localhost", `[{"key":"app","repo":"acme/nimbus-app"},{"key":"extension","repo":"acme/nimbus-extension"}]`)
	b := e.site(t, "tonic.localhost", `[{"key":"app","repo":"acme/tonic"},{"key":"nimbus","repo":"acme/nimbus-app"}]`)
	none := e.site(t, "none.localhost", "")
	off := e.site(t, "off.localhost", `[{"key":"app","repo":"acme/off-app"}]`)
	if err := e.app.SetModule(context.Background(), off.ID, "releases", false, 0); err != nil {
		t.Fatal(err)
	}
	for _, repo := range []string{"acme/nimbus-app", "acme/nimbus-extension", "acme/tonic", "acme/off-app"} {
		e.gh.set(repo, 200, releaseJSON(repo, "v1.0.0", false, false))
	}

	e.refreshAll(t)
	for repo, want := range map[string]int{"acme/nimbus-app": 1, "acme/nimbus-extension": 1, "acme/tonic": 1, "acme/off-app": 0} {
		if got := e.gh.count(repo); got != want {
			t.Errorf("%s fetched %d times, want %d", repo, got, want)
		}
	}
	for _, c := range []struct {
		site int64
		key  string
		repo string
	}{{k.ID, "app", "acme/nimbus-app"}, {k.ID, "extension", "acme/nimbus-extension"}, {b.ID, "app", "acme/tonic"}, {b.ID, "nimbus", "acme/nimbus-app"}} {
		rel, ok := e.latest(t, c.site, c.key)
		if !ok || rel.Version != "1.0.0" || rel.Repo != c.repo || rel.Key != c.key {
			t.Errorf("site %d %s = %+v, %v", c.site, c.key, rel, ok)
		}
	}
	for _, s := range []int64{none.ID, off.ID} {
		if _, ok := e.latest(t, s, "app"); ok {
			t.Errorf("site %d has a release", s)
		}
	}

	// A run for one site (the refresh button), by the job's site or its payload, fetches that site's repositories only.
	for _, j := range []jobs.Job{{Name: jobRefreshSite, SiteID: b.ID}, {Name: jobRefresh, Payload: []byte(fmt.Sprintf(`{"siteID":%d}`, b.ID))}} {
		e.gh.reset()
		if err := e.m.refreshJob(context.Background(), j); err != nil {
			t.Fatal(err)
		}
		for repo, want := range map[string]int{"acme/nimbus-app": 1, "acme/nimbus-extension": 0, "acme/tonic": 1} {
			if got := e.gh.count(repo); got != want {
				t.Errorf("%+v: %s fetched %d times, want %d", j, repo, got, want)
			}
		}
	}
	// Nor does a run for a site where the module is off fetch anything.
	e.gh.reset()
	if err := e.m.refreshJob(context.Background(), jobs.Job{Name: jobRefreshSite, SiteID: off.ID}); err != nil {
		t.Fatal(err)
	}
	if got := e.gh.count("acme/off-app"); got != 0 {
		t.Errorf("off site fetched %d times", got)
	}
}

func TestForPageTagsPage(t *testing.T) {
	e := newEnv(t)
	s := e.site(t, "nimbus.localhost", `[{"key":"app","repo":"acme/nimbus-app"},{"key":"extension","repo":"acme/nimbus-extension"}]`)
	e.gh.set(nimbus, 200, fixture(t, "stable.json"))
	e.refreshAll(t)
	if body := e.get(t, s.Host, "/rel/app").Body.String(); body != "v0.1.0" {
		t.Fatalf("page = %q", body)
	}
	// The page is kept: a change nobody announced is not seen, nor is a drop of another source.
	if _, err := e.m.db.Exec(`UPDATE releases_latest SET version = '9.9.9' WHERE key = 'app'`); err != nil {
		t.Fatal(err)
	}
	e.m.r.Publish(context.Background(), events.Event{Name: events.CacheDrop, SiteID: s.ID, Tag: "releases:extension"})
	if body := e.get(t, s.Host, "/rel/app").Body.String(); body != "v0.1.0" {
		t.Fatalf("after another tag's drop: page = %q, want the cached v0.1.0", body)
	}
	// A new release on GitHub: the refresh drops the page, which shows it.
	e.gh.set(nimbus, 200, releaseJSON(nimbus, "v0.2.0", false, false))
	e.refreshAll(t)
	if body := e.get(t, s.Host, "/rel/app").Body.String(); body != "v0.2.0" {
		t.Fatalf("after a new release: page = %q", body)
	}
}

func TestForPageNoRowIsNilAndNoStore(t *testing.T) {
	e := newEnv(t)
	s := e.site(t, "nimbus.localhost", `[{"key":"app","repo":"acme/nimbus-app"}]`)
	host := s.Host
	rec := e.get(t, host, "/rel/app")
	if rec.Body.String() != "none" || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("no row: %q, Cache-Control %q", rec.Body, rec.Header().Get("Cache-Control"))
	}
	// A failed first fetch leaves a row without data: still nothing to show, still not kept.
	e.refreshAll(t)
	rec = e.get(t, host, "/rel/app")
	if rec.Body.String() != "none" || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("error row: %q, Cache-Control %q", rec.Body, rec.Header().Get("Cache-Control"))
	}
	// The fallback page was not kept, so data that arrives without an event shows at once.
	if _, err := e.m.db.Exec(`UPDATE releases_latest SET version = '0.0.1', tag = 'v0.0.1' WHERE key = 'app'`); err != nil {
		t.Fatal(err)
	}
	if body := e.get(t, host, "/rel/app").Body.String(); body != "v0.0.1" {
		t.Fatalf("page = %q, want v0.0.1", body)
	}
}

func TestSourcesSavedQueuesRefresh(t *testing.T) {
	e := newEnv(t)
	s := e.site(t, "nimbus.localhost", `[{"key":"app","repo":"acme/nimbus-app"}]`)
	ctx := context.Background()
	e.m.r.Publish(ctx, events.Event{Name: events.SettingsChanged, SiteID: s.ID, Group: "seo"})
	e.m.r.Publish(ctx, events.Event{Name: events.SettingsChanged, SiteID: s.ID, Group: "releases"})
	e.m.r.Publish(ctx, events.Event{Name: events.SettingsChanged, SiteID: s.ID, Group: "releases"})
	if got := e.queued(t); got != fmt.Sprintf("%s@%d", jobRefreshSite, s.ID) {
		t.Errorf("queued = %q", got)
	}
}

// queued lists the waiting runs of the module's jobs as "name@site", comma-separated.
func (e env) queued(t *testing.T) string {
	t.Helper()
	rows, err := e.m.db.Query(`SELECT name, site_id FROM core_jobs WHERE name LIKE 'releases.%' AND status = 'queued' AND (dedupe IS NULL OR dedupe != 'schedule') ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out string
	for rows.Next() {
		var name string
		var id int64
		if err := rows.Scan(&name, &id); err != nil {
			t.Fatal(err)
		}
		if out != "" {
			out += ","
		}
		out += fmt.Sprintf("%s@%d", name, id)
	}
	return out
}
