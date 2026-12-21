package releases

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"openholm.com/modules/blocks"
)

// reply is what the fake GitHub answers for one repository.
type reply struct {
	status int
	body   string
	delay  time.Duration
}

// fakeGitHub is the GitHub API for a test: /repos/{owner}/{name}/releases/latest answers the reply set for the
// repository (404 when none), /repos/{owner}/{name}/releases?page=N the list pages set for it (404 when none), and
// every request is counted (a list page under repo+"#list") and its headers kept.
type fakeGitHub struct {
	srv *httptest.Server

	mu         sync.Mutex
	replies    map[string]reply
	lists      map[string][]string // repo → page bodies, page 1 first
	listStatus map[string]int      // repo#page → status instead of the page
	calls      map[string]int
	headers    []http.Header
}

func newGitHub(t *testing.T) *fakeGitHub {
	t.Helper()
	g := &fakeGitHub{replies: map[string]reply{}, lists: map[string][]string{}, listStatus: map[string]int{}, calls: map[string]int{}}
	g.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if repo, ok := strings.CutSuffix(strings.TrimPrefix(r.URL.Path, "/repos/"), "/releases"); ok {
			g.list(w, r, repo)
			return
		}
		repo, ok := strings.CutPrefix(r.URL.Path, "/repos/")
		repo, ok2 := strings.CutSuffix(repo, "/releases/latest")
		g.mu.Lock()
		g.headers = append(g.headers, r.Header.Clone())
		g.calls[repo]++
		rp, set := g.replies[repo]
		g.mu.Unlock()
		if !ok || !ok2 || !set {
			http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
			return
		}
		if rp.delay > 0 {
			select {
			case <-time.After(rp.delay):
			case <-r.Context().Done():
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(rp.status)
		fmt.Fprint(w, rp.body)
	}))
	t.Cleanup(g.srv.Close)
	return g
}

// list answers a page of repo's release list, with a Link to the next page when there is one.
func (g *fakeGitHub) list(w http.ResponseWriter, r *http.Request, repo string) {
	page := 1
	fmt.Sscan(r.URL.Query().Get("page"), &page)
	g.mu.Lock()
	g.headers = append(g.headers, r.Header.Clone())
	g.calls[repo+"#list"]++
	pages := g.lists[repo]
	status := g.listStatus[fmt.Sprintf("%s#%d", repo, page)]
	g.mu.Unlock()
	switch {
	case status != 0:
		http.Error(w, `{"message":"oops"}`, status)
		return
	case page < 1 || page > len(pages):
		http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
		return
	}
	if page < len(pages) {
		w.Header().Set("Link", fmt.Sprintf(`<%s/repos/%s/releases?per_page=100&page=%d>; rel="next", <%s/repos/%s/releases?per_page=100&page=%d>; rel="last"`,
			g.srv.URL, repo, page+1, g.srv.URL, repo, len(pages)))
	}
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprint(w, pages[page-1])
}

// setList makes repo's release list answer pages (page 1 first).
func (g *fakeGitHub) setList(repo string, pages ...string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.lists[repo] = pages
}

// failListPage makes page n of repo's release list answer status.
func (g *fakeGitHub) failListPage(repo string, n, status int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.listStatus[fmt.Sprintf("%s#%d", repo, n)] = status
}

// listPage is a page of a release list: one release whose assets are name, download count pairs.
func listPage(pairs ...any) string {
	var as []string
	for i := 0; i+1 < len(pairs); i += 2 {
		as = append(as, fmt.Sprintf(`{"name":%q,"size":1,"download_count":%d}`, pairs[i], pairs[i+1]))
	}
	return `[{"tag_name":"v0.1.0","draft":false,"prerelease":false,"assets":[` + strings.Join(as, ",") + `]}]`
}

// set makes repo answer status with body.
func (g *fakeGitHub) set(repo string, status int, body string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.replies[repo] = reply{status: status, body: body}
}

func (g *fakeGitHub) slow(repo string, d time.Duration, body string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.replies[repo] = reply{status: http.StatusOK, body: body, delay: d}
}

// count is how many requests repo got; reset forgets them all.
func (g *fakeGitHub) count(repo string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.calls[repo]
}

func (g *fakeGitHub) reset() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.calls, g.headers = map[string]int{}, nil
}

func fixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// releaseJSON is a GitHub release reply with tag, the draft and prerelease flags, and one asset of repo.
func releaseJSON(repo, tag string, draft, prerelease bool) string {
	return fmt.Sprintf(`{"tag_name":%q,"draft":%t,"prerelease":%t,"published_at":"2026-11-26T12:00:00Z",
		"html_url":"https://github.com/%s/releases/tag/%s",
		"assets":[{"name":"App_%s.zip","size":1048576,"browser_download_url":"https://github.com/%s/releases/download/%s/App_%s.zip"}]}`,
		tag, draft, prerelease, repo, tag, tag, repo, tag, tag)
}

// fetcher is a module that only fetches, from g.
func fetcher(g *fakeGitHub) *Module {
	m := New(blocks.New())
	m.api = g.srv.URL
	return m
}

const nimbus = "acme/nimbus-app"

func TestFetchStableRelease(t *testing.T) {
	g := newGitHub(t)
	g.set(nimbus, 200, fixture(t, "stable.json"))
	rel, err := fetcher(g).fetch(context.Background(), nimbus)
	if err != nil {
		t.Fatal(err)
	}
	if rel.Repo != nimbus || rel.Version != "0.1.0" || rel.Tag != "v0.1.0" ||
		rel.NotesURL != "https://github.com/acme/nimbus-app/releases/tag/v0.1.0" ||
		!rel.PublishedAt.Equal(time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)) {
		t.Errorf("release = %+v", rel)
	}
	want := []Asset{
		{Name: "Nimbus_0.1.0_aarch64.dmg", Size: 12897485, URL: "https://github.com/acme/nimbus-app/releases/download/v0.1.0/Nimbus_0.1.0_aarch64.dmg"},
		{Name: "Nimbus-0.1.0-1.x86_64.rpm", Size: 9437184, URL: "https://github.com/acme/nimbus-app/releases/download/v0.1.0/Nimbus-0.1.0-1.x86_64.rpm"},
		{Name: "SHA256SUMS", Size: 412, URL: "https://github.com/acme/nimbus-app/releases/download/v0.1.0/SHA256SUMS"},
	}
	if fmt.Sprint(rel.Assets) != fmt.Sprint(want) {
		t.Errorf("assets = %+v\nwant %+v", rel.Assets, want)
	}
	if g.count(nimbus) != 1 {
		t.Errorf("calls = %d, want 1", g.count(nimbus))
	}
	h := g.headers[0]
	if h.Get("User-Agent") != "openholm-releases" || h.Get("Accept") != "application/vnd.github+json" {
		t.Errorf("headers = %v", h)
	}
	if h.Get("Authorization") != "" {
		t.Errorf("sent a token: %q", h.Get("Authorization"))
	}
}

func TestFetchRejectsBadTag(t *testing.T) {
	g := newGitHub(t)
	m := fetcher(g)
	for _, tag := range []string{"0.1", "v1.2", "v1.2.3-beta", "1.2.3", "v1.2.3.4", "release-1"} {
		g.set(nimbus, 200, releaseJSON(nimbus, tag, false, false))
		if rel, err := m.fetch(context.Background(), nimbus); err == nil {
			t.Errorf("tag %q accepted: %+v", tag, rel)
		}
	}
	g.set(nimbus, 200, releaseJSON(nimbus, "v10.20.30", false, false))
	if rel, err := m.fetch(context.Background(), nimbus); err != nil || rel.Version != "10.20.30" {
		t.Errorf("v10.20.30: %+v, %v", rel, err)
	}
}

func TestFetchSkipsDraftAndPrerelease(t *testing.T) {
	g := newGitHub(t)
	m := fetcher(g)
	for name, body := range map[string]string{
		"draft":      releaseJSON(nimbus, "v0.3.0", true, false),
		"prerelease": releaseJSON(nimbus, "v0.3.0", false, true),
	} {
		g.set(nimbus, 200, body)
		if rel, err := m.fetch(context.Background(), nimbus); err == nil {
			t.Errorf("%s accepted: %+v", name, rel)
		}
	}
}

func TestFetchDropsForeignAssetURLs(t *testing.T) {
	g := newGitHub(t)
	g.set(nimbus, 200, fixture(t, "foreign.json"))
	rel, err := fetcher(g).fetch(context.Background(), nimbus)
	if err != nil {
		t.Fatal(err)
	}
	want := []Asset{{Name: "Nimbus_0.2.0_aarch64.dmg", Size: 13000000,
		URL: "https://github.com/acme/nimbus-app/releases/download/v0.2.0/Nimbus_0.2.0_aarch64.dmg"}}
	if fmt.Sprint(rel.Assets) != fmt.Sprint(want) {
		t.Errorf("assets = %+v\nwant %+v", rel.Assets, want)
	}
	// GitHub names are not case-sensitive: a source typed in another case keeps the release's own assets.
	g.set("Acme/Nimbus-App", 200, fixture(t, "foreign.json"))
	rel, err = fetcher(g).fetch(context.Background(), "Acme/Nimbus-App")
	if err != nil || fmt.Sprint(rel.Assets) != fmt.Sprint(want) {
		t.Errorf("other case: assets = %+v, err %v", rel.Assets, err)
	}
}

func TestFetchTimeoutAndStatus(t *testing.T) {
	g := newGitHub(t)
	m := fetcher(g)
	m.client.Timeout = 50 * time.Millisecond
	ctx := context.Background()
	for name, set := range map[string]func(){
		"404":      func() { g.set(nimbus, 404, `{"message":"Not Found"}`) },
		"500":      func() { g.set(nimbus, 500, `oops`) },
		"403":      func() { g.set(nimbus, 403, `{"message":"API rate limit exceeded"}`) },
		"not json": func() { g.set(nimbus, 200, `<html>`) },
		"slow":     func() { g.slow(nimbus, time.Second, fixture(t, "stable.json")) },
	} {
		set()
		start := time.Now()
		rel, err := m.fetch(ctx, nimbus)
		if err == nil {
			t.Errorf("%s: no error, release %+v", name, rel)
		}
		if d := time.Since(start); d > 900*time.Millisecond {
			t.Errorf("%s: took %v", name, d)
		}
	}
	// A repository no source could name is never asked for.
	for _, repo := range []string{"", "acme", "acme/..", "a/b/c", "acme/nimbus app"} {
		if _, err := m.fetch(ctx, repo); err == nil {
			t.Errorf("repo %q: no error", repo)
		}
	}
}

func TestDownloadsSumsAllPages(t *testing.T) {
	g := newGitHub(t)
	g.setList(nimbus,
		listPage("App.dmg", 50, "App.zip", 30, "SHA256SUMS", 9, "SHA256SUMS.asc", 9),
		listPage("App.exe", 12, "App.dmg.sha256", 9, "App.dmg.asc", 9))
	n, err := fetcher(g).downloads(context.Background(), nimbus)
	if err != nil || n != 92 {
		t.Fatalf("downloads = %d, %v; want 92", n, err)
	}
	if c := g.count(nimbus + "#list"); c != 2 {
		t.Errorf("list calls = %d, want 2", c)
	}
}

func TestCountedAsset(t *testing.T) {
	for name, want := range map[string]bool{
		"SHA256SUMS": false, "SHA256SUMS.asc": false, "x.sha256": false, "x.asc": false,
		"App.dmg": true, "SHA256SUMS.txt": true, "Nimbus_0.1.0_aarch64.dmg": true,
	} {
		if got := countedAsset(name); got != want {
			t.Errorf("countedAsset(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestDownloadsTooManyPages(t *testing.T) {
	g := newGitHub(t)
	pages := make([]string, maxPages+1)
	for i := range pages {
		pages[i] = listPage("App.dmg", 1)
	}
	g.setList(nimbus, pages...)
	if n, err := fetcher(g).downloads(context.Background(), nimbus); err == nil {
		t.Fatalf("downloads = %d, want an error past %d pages", n, maxPages)
	}
	if c := g.count(nimbus + "#list"); c != maxPages {
		t.Errorf("list calls = %d, want %d", c, maxPages)
	}
}

// A next page on another host is never asked for: the token would go with it.
func TestDownloadsNextOtherHost(t *testing.T) {
	var other int
	evil := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		other++
		fmt.Fprint(w, listPage("App.dmg", 1000))
	}))
	t.Cleanup(evil.Close)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Link", `<`+evil.URL+`/repos/acme/nimbus-app/releases?page=2>; rel="next"`)
		fmt.Fprint(w, listPage("App.dmg", 5))
	}))
	t.Cleanup(api.Close)
	m := New(blocks.New(), WithToken("t0k"))
	m.api = api.URL
	if n, err := m.downloads(context.Background(), nimbus); err == nil {
		t.Errorf("downloads = %d, want an error", n)
	}
	if other != 0 {
		t.Errorf("the other host got %d requests", other)
	}
}

func TestDownloadsStatus(t *testing.T) {
	g := newGitHub(t)
	g.setList(nimbus, listPage("App.dmg", 1), listPage("App.dmg", 2))
	g.failListPage(nimbus, 2, 500)
	n, err := fetcher(g).downloads(context.Background(), nimbus)
	if err == nil || !strings.Contains(err.Error(), "500") {
		t.Errorf("downloads = %d, %v; want an error naming 500", n, err)
	}
	if _, err := fetcher(g).downloads(context.Background(), "acme/none"); err == nil {
		t.Error("no list: want an error")
	}
}

func TestTokenHeader(t *testing.T) {
	g := newGitHub(t)
	g.set(nimbus, 200, fixture(t, "stable.json"))
	g.setList(nimbus, listPage("App.dmg", 1))
	m := New(blocks.New(), WithToken("t0k"))
	m.api = g.srv.URL
	if _, err := m.fetch(context.Background(), nimbus); err != nil {
		t.Fatal(err)
	}
	if _, err := m.downloads(context.Background(), nimbus); err != nil {
		t.Fatal(err)
	}
	if len(g.headers) != 2 {
		t.Fatalf("requests = %d", len(g.headers))
	}
	for i, h := range g.headers {
		if h.Get("Authorization") != "Bearer t0k" || h.Get("User-Agent") != "openholm-releases" {
			t.Errorf("request %d headers = %v", i, h)
		}
	}
	g.reset()
	if _, err := fetcher(g).downloads(context.Background(), nimbus); err != nil {
		t.Fatal(err)
	}
	if h := g.headers[0]; h.Get("Authorization") != "" {
		t.Errorf("no token: Authorization %q", h.Get("Authorization"))
	}
}

// A token GitHub rejects (expired, revoked) must not stop the releases: the request is sent again without it.
func TestRejectedTokenFallsBack(t *testing.T) {
	var withToken, without int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			withToken++
			http.Error(w, `{"message":"Bad credentials"}`, http.StatusUnauthorized)
			return
		}
		without++
		if strings.HasSuffix(r.URL.Path, "/releases/latest") {
			fmt.Fprint(w, fixture(t, "stable.json"))
			return
		}
		fmt.Fprint(w, listPage("App.dmg", 92))
	}))
	t.Cleanup(srv.Close)
	m := New(blocks.New(), WithToken("expired"))
	m.api = srv.URL
	if rel, err := m.fetch(context.Background(), nimbus); err != nil || rel.Version != "0.1.0" {
		t.Errorf("fetch = %+v, %v", rel, err)
	}
	if n, err := m.downloads(context.Background(), nimbus); err != nil || n != 92 {
		t.Errorf("downloads = %d, %v", n, err)
	}
	if withToken != 2 || without != 2 {
		t.Errorf("requests with token %d, without %d; want 2 and 2", withToken, without)
	}
}
