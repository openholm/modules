package releases

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"
	"time"

	"openholm.com/core/events"
)

// row reads the stored version, error and error time of the site's key.
func (e env) row(t *testing.T, siteID int64, key string) (version, errText string, errAt sql.NullString) {
	t.Helper()
	if err := e.m.db.QueryRow(`SELECT version, error, error_at FROM releases_latest WHERE site_id = ? AND key = ?`, siteID, key).
		Scan(&version, &errText, &errAt); err != nil {
		t.Fatal(err)
	}
	return version, errText, errAt
}

func (e env) keys(t *testing.T, siteID int64) string {
	t.Helper()
	rows, err := e.m.db.Query(`SELECT key FROM releases_latest WHERE site_id = ? ORDER BY key`, siteID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			t.Fatal(err)
		}
		out = append(out, k)
	}
	return fmt.Sprint(out)
}

func TestRefreshKeepsLastGoodOnError(t *testing.T) {
	e := newEnv(t)
	s := e.site(t, "nimbus.localhost", `[{"key":"app","repo":"acme/nimbus-app"}]`)
	e.gh.set(nimbus, 200, fixture(t, "stable.json"))
	e.refreshAll(t)
	if v, errText, errAt := e.row(t, s.ID, "app"); v != "0.1.0" || errText != "" || errAt.Valid {
		t.Fatalf("after success: %q %q %v", v, errText, errAt)
	}
	for name, set := range map[string]func(){
		"500":        func() { e.gh.set(nimbus, 500, "oops") },
		"bad tag":    func() { e.gh.set(nimbus, 200, releaseJSON(nimbus, "v0.2.0-rc.1", false, false)) },
		"prerelease": func() { e.gh.set(nimbus, 200, releaseJSON(nimbus, "v0.3.0", false, true)) },
	} {
		set()
		e.refreshAll(t)
		v, errText, errAt := e.row(t, s.ID, "app")
		if v != "0.1.0" || errText == "" || !errAt.Valid {
			t.Errorf("%s: version %q, error %q at %v", name, v, errText, errAt)
		}
		rel, ok := e.latest(t, s.ID, "app")
		if !ok || rel.Version != "0.1.0" || len(rel.Assets) != 3 {
			t.Errorf("%s: latest = %+v, %v", name, rel, ok)
		}
	}
	// The next success clears the error.
	e.gh.set(nimbus, 200, fixture(t, "stable.json"))
	e.refreshAll(t)
	if v, errText, errAt := e.row(t, s.ID, "app"); v != "0.1.0" || errText != "" || errAt.Valid {
		t.Errorf("after recovery: %q %q %v", v, errText, errAt)
	}
}

func TestRefreshPublishesCacheDropOnlyOnChange(t *testing.T) {
	e := newEnv(t)
	s := e.site(t, "nimbus.localhost", `[{"key":"app","repo":"acme/nimbus-app"}]`)
	drop := events.Event{Name: events.CacheDrop, SiteID: s.ID, Tag: "releases:app"}

	// A first failure: nothing was shown, nothing changes.
	e.refreshAll(t)
	if got := e.log.take(); len(got) != 0 {
		t.Errorf("first failure published %v", got)
	}
	// The first data.
	e.gh.set(nimbus, 200, fixture(t, "stable.json"))
	e.refreshAll(t)
	if got := e.log.take(); len(got) != 1 || got[0] != drop {
		t.Errorf("first data published %v, want %v", got, drop)
	}
	// The same data again, and a failure: the pages stay.
	e.refreshAll(t)
	e.gh.set(nimbus, 500, "oops")
	e.refreshAll(t)
	if got := e.log.take(); len(got) != 0 {
		t.Errorf("unchanged data published %v", got)
	}
	// A new version.
	e.gh.set(nimbus, 200, releaseJSON(nimbus, "v0.2.0", false, false))
	e.refreshAll(t)
	if got := e.log.take(); len(got) != 1 || got[0] != drop {
		t.Errorf("new version published %v, want %v", got, drop)
	}
}

func TestRemovedSourceRowDeleted(t *testing.T) {
	e := newEnv(t)
	s := e.site(t, "nimbus.localhost", `[{"key":"app","repo":"acme/nimbus-app"},{"key":"extension","repo":"acme/nimbus-extension"},{"key":"old","repo":"acme/old"}]`)
	other := e.site(t, "tonic.localhost", `[{"key":"extension","repo":"acme/nimbus-extension"}]`)
	e.gh.set(nimbus, 200, fixture(t, "stable.json"))
	e.gh.set("acme/nimbus-extension", 200, releaseJSON("acme/nimbus-extension", "v1.0.0", false, false))
	e.refreshAll(t)
	if got := e.keys(t, s.ID); got != "[app extension old]" {
		t.Fatalf("keys = %s", got)
	}
	e.log.take()

	e.setSources(t, s.ID, `[{"key":"app","repo":"acme/nimbus-app"}]`)
	e.refreshAll(t)
	if got := e.keys(t, s.ID); got != "[app]" {
		t.Errorf("keys = %s, want [app]", got)
	}
	if got := e.keys(t, other.ID); got != "[extension]" {
		t.Errorf("other site's keys = %s", got)
	}
	// The pages that showed the removed source with data go; "old" never had data.
	want := events.Event{Name: events.CacheDrop, SiteID: s.ID, Tag: "releases:extension"}
	if got := e.log.take(); len(got) != 1 || got[0] != want {
		t.Errorf("published %v, want %v", got, want)
	}

	// No sources at all: every row goes.
	e.setSources(t, s.ID, `[]`)
	e.refreshAll(t)
	if got := e.keys(t, s.ID); got != "[]" {
		t.Errorf("keys = %s, want none", got)
	}
}

func TestSourceRepoChangedDropsOldData(t *testing.T) {
	e := newEnv(t)
	s := e.site(t, "nimbus.localhost", `[{"key":"app","repo":"acme/nimbus-app"}]`)
	e.gh.set(nimbus, 200, fixture(t, "stable.json"))
	e.refreshAll(t)
	e.log.take()
	// The key now names a repository without a release: the old repository's data must not show under it.
	e.setSources(t, s.ID, `[{"key":"app","repo":"acme/nimbus-next"}]`)
	e.refreshAll(t)
	if rel, ok := e.latest(t, s.ID, "app"); ok {
		t.Errorf("latest = %+v from the old repository", rel)
	}
	want := events.Event{Name: events.CacheDrop, SiteID: s.ID, Tag: "releases:app"}
	if got := e.log.take(); len(got) != 1 || got[0] != want {
		t.Errorf("published %v, want %v", got, want)
	}
	// Its first release arrives.
	e.gh.set("acme/nimbus-next", 200, releaseJSON("acme/nimbus-next", "v2.0.0", false, false))
	e.refreshAll(t)
	if rel, ok := e.latest(t, s.ID, "app"); !ok || rel.Repo != "acme/nimbus-next" || rel.Version != "2.0.0" {
		t.Errorf("latest = %+v, %v", rel, ok)
	}
}

func TestSourcesSettingRules(t *testing.T) {
	e := newEnv(t)
	s := e.site(t, "nimbus.localhost", "")
	// What the schema refuses on save, and a repeated key, is left out when read (first wins).
	e.setSources(t, s.ID, `[{"key":"app","repo":"acme/nimbus-app"},{"key":"app","repo":"acme/other"},
		{"key":"Bad","repo":"acme/x"},{"key":"dots","repo":"acme/.."},{"key":"ext","repo":"acme/nimbus-extension"}]`)
	got, ok := e.m.sources(t.Context(), s.ID)
	if !ok || fmt.Sprint(got) != "[{app acme/nimbus-app} {ext acme/nimbus-extension}]" {
		t.Errorf("sources = %v", got)
	}
}

func TestRefreshDeadlineIsNotAFailure(t *testing.T) {
	e := newEnv(t)
	s := e.site(t, "nimbus.localhost", `[{"key":"app","repo":"acme/nimbus-app"},{"key":"new","repo":"acme/new-app"}]`)
	e.gh.set(nimbus, 200, fixture(t, "stable.json"))
	e.gh.set("acme/new-app", 200, releaseJSON("acme/new-app", "v1.0.0", false, false))
	e.refreshAll(t)
	e.log.take()
	if _, err := e.m.db.Exec(`DELETE FROM releases_latest WHERE key = 'new'`); err != nil {
		t.Fatal(err)
	}

	// The job runs out of time while GitHub is slow: the cut fetch is not GitHub's failure, so nothing is recorded.
	e.gh.slow(nimbus, time.Second, fixture(t, "stable.json"))
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	// Only the deadline is reported: no attempt to record a failure (which the spent context would refuse anyway).
	if err := e.m.refresh(ctx, s.ID); !errors.Is(err, context.DeadlineExceeded) || err.Error() != context.DeadlineExceeded.Error() {
		t.Errorf("refresh out of time = %v, want only the deadline", err)
	}
	if v, errText, errAt := e.row(t, s.ID, "app"); v != "0.1.0" || errText != "" || errAt.Valid {
		t.Errorf("after the deadline: version %q, error %q at %v", v, errText, errAt)
	}
	if got := e.keys(t, s.ID); got != "[app]" {
		t.Errorf("rows = %s, want only app (no failure row for the source not reached)", got)
	}
	if got := e.log.take(); len(got) != 0 {
		t.Errorf("published %v", got)
	}
}

func TestCountStored(t *testing.T) {
	e := newEnv(t)
	s := e.site(t, "nimbus.localhost", `[{"key":"app","repo":"acme/nimbus-app"}]`)
	e.gh.set(nimbus, 200, fixture(t, "stable.json"))
	e.gh.setList(nimbus, listPage("App.dmg", 80, "SHA256SUMS", 5), listPage("App.exe", 12))
	e.refreshAll(t)
	if rel, ok := e.latest(t, s.ID, "app"); !ok || rel.Downloads != 92 {
		t.Fatalf("latest = %+v, %v; want 92 downloads", rel, ok)
	}
	out := decode[statusReply](t, e.adminAs(t, s, "admin")("GET", fmt.Sprintf("/modules/releases/%d/status", s.ID), nil), 200)
	app := out.Sources[0]
	if app.Downloads == nil || *app.Downloads != 92 || app.DownloadsAt == nil || app.DownloadsError != "" {
		t.Errorf("status = %+v", app)
	}
}

func TestCountKeptOnError(t *testing.T) {
	e := newEnv(t)
	s := e.site(t, "nimbus.localhost", `[{"key":"app","repo":"acme/nimbus-app"}]`)
	e.gh.set(nimbus, 200, fixture(t, "stable.json"))
	e.gh.setList(nimbus, listPage("App.dmg", 92))
	e.refreshAll(t)
	// The list fails, the latest release moves on: the release updates, the count stays.
	e.gh.failListPage(nimbus, 1, 500)
	e.gh.set(nimbus, 200, releaseJSON(nimbus, "v0.2.0", false, false))
	e.refreshAll(t)
	rel, ok := e.latest(t, s.ID, "app")
	if !ok || rel.Version != "0.2.0" || rel.Downloads != 92 {
		t.Errorf("latest = %+v, %v; want 0.2.0 with 92 downloads", rel, ok)
	}
	admin := e.adminAs(t, s, "admin")
	status := fmt.Sprintf("/modules/releases/%d/status", s.ID)
	if app := decode[statusReply](t, admin("GET", status, nil), 200).Sources[0]; app.DownloadsError == "" || app.LastError != "" {
		t.Errorf("status = %+v, want a count error only", app)
	}
	// The next success clears the error.
	e.gh.mu.Lock()
	e.gh.listStatus = map[string]int{}
	e.gh.mu.Unlock()
	e.gh.setList(nimbus, listPage("App.dmg", 95))
	e.refreshAll(t)
	if app := decode[statusReply](t, admin("GET", status, nil), 200).Sources[0]; app.DownloadsError != "" || app.Downloads == nil || *app.Downloads != 95 {
		t.Errorf("after recovery = %+v", app)
	}
}

func TestCountClearedOnRepoChange(t *testing.T) {
	e := newEnv(t)
	s := e.site(t, "nimbus.localhost", `[{"key":"app","repo":"acme/nimbus-app"}]`)
	e.gh.set(nimbus, 200, fixture(t, "stable.json"))
	e.gh.setList(nimbus, listPage("App.dmg", 92))
	e.refreshAll(t)
	e.log.take()
	// The key now names a repository whose release comes but whose list fails: the old count must not show.
	next := "acme/nimbus-next"
	e.gh.set(next, 200, releaseJSON(next, "v2.0.0", false, false))
	e.setSources(t, s.ID, `[{"key":"app","repo":"acme/nimbus-next"}]`)
	e.refreshAll(t)
	if rel, ok := e.latest(t, s.ID, "app"); !ok || rel.Repo != next || rel.Downloads != -1 {
		t.Errorf("latest = %+v, %v; want %s without a count", rel, ok, next)
	}
	want := events.Event{Name: events.CacheDrop, SiteID: s.ID, Tag: "releases:app"}
	if got := e.log.take(); len(got) != 1 || got[0] != want {
		t.Errorf("published %v, want %v", got, want)
	}
}

func TestCountChangeDropsPages(t *testing.T) {
	e := newEnv(t)
	s := e.site(t, "nimbus.localhost", `[{"key":"app","repo":"acme/nimbus-app"}]`)
	drop := events.Event{Name: events.CacheDrop, SiteID: s.ID, Tag: "releases:app"}
	e.gh.set(nimbus, 200, fixture(t, "stable.json"))
	e.gh.setList(nimbus, listPage("App.dmg", 92))
	e.refreshAll(t)
	if got := e.log.take(); len(got) != 1 || got[0] != drop {
		t.Errorf("first data published %v, want one %v", got, drop)
	}
	e.refreshAll(t)
	if got := e.log.take(); len(got) != 0 {
		t.Errorf("same count published %v", got)
	}
	e.gh.setList(nimbus, listPage("App.dmg", 93))
	e.refreshAll(t)
	if got := e.log.take(); len(got) != 1 || got[0] != drop {
		t.Errorf("new count published %v, want one %v", got, drop)
	}
}

func TestRepoFetchedOncePerRun(t *testing.T) {
	e := newEnv(t)
	e.site(t, "nimbus.localhost", `[{"key":"app","repo":"acme/nimbus-app"}]`)
	e.site(t, "tonic.localhost", `[{"key":"app","repo":"acme/nimbus-app"}]`)
	e.gh.set(nimbus, 200, fixture(t, "stable.json"))
	e.gh.setList(nimbus, listPage("App.dmg", 92))
	e.refreshAll(t)
	if c := e.gh.count(nimbus + "#list"); c != 1 {
		t.Errorf("list calls = %d, want 1", c)
	}
}
