package releases

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"openholm.com/core/auth"
	"openholm.com/core/site"
)

type caller func(method, path string, body any) *httptest.ResponseRecorder

func (e env) request(host, method, path string, body any, mut func(*http.Request)) *httptest.ResponseRecorder {
	var rd *strings.Reader
	if s, ok := body.(string); ok {
		rd = strings.NewReader(s)
	} else {
		raw, _ := json.Marshal(body)
		rd = strings.NewReader(string(raw))
	}
	req := httptest.NewRequest(method, path, rd)
	req.Host = host
	req.Header.Set("X-Openholm", "1")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	mut(req)
	rec := httptest.NewRecorder()
	e.app.Handler().ServeHTTP(rec, req)
	return rec
}

// user adds an account with the role roleKey on s.
func (e env) user(t *testing.T, s site.Site, roleKey, tag string) auth.User {
	t.Helper()
	ctx := context.Background()
	users := auth.NewStore(e.m.db)
	roles, err := users.ListRoles(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var role *int64
	for _, r := range roles {
		if r.Key == roleKey {
			role = &r.ID
		}
	}
	if role == nil {
		t.Fatalf("no role %q", roleKey)
	}
	u, err := users.CreateUser(ctx, roleKey+tag+"@example.test", "Ed "+roleKey, "correct horse battery staple", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := users.SetSiteRole(ctx, u.ID, s.ID, role); err != nil {
		t.Fatal(err)
	}
	return u
}

// adminAs is a caller of the admin API (paths under /api/v1) signed in as a new user with the role roleKey on s.
func (e env) adminAs(t *testing.T, s site.Site, roleKey string) caller {
	t.Helper()
	u := e.user(t, s, roleKey, "")
	session, err := auth.NewStore(e.m.db).NewSession(context.Background(), u.ID, "test", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	return func(method, path string, body any) *httptest.ResponseRecorder {
		return e.request("admin.localhost", method, "/api/v1"+path, body,
			func(r *http.Request) { r.AddCookie(&http.Cookie{Name: "openholm_session", Value: session}) })
	}
}

// tokenAs is a caller with an access token (no publishing) of a new user with the role roleKey on s; mcp posts a
// JSON-RPC message to /mcp with it.
func (e env) tokenAs(t *testing.T, s site.Site, roleKey string) (api caller, mcp func(msg string) *httptest.ResponseRecorder) {
	t.Helper()
	u := e.user(t, s, roleKey, "-token")
	_, secret, err := auth.NewStore(e.m.db).CreateAccessToken(context.Background(),
		auth.NewAccessToken{UserID: u.ID, Name: "agent", AllSites: true})
	if err != nil {
		t.Fatal(err)
	}
	bearer := func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+secret) }
	api = func(method, path string, body any) *httptest.ResponseRecorder {
		return e.request("admin.localhost", method, "/api/v1"+path, body, bearer)
	}
	mcp = func(msg string) *httptest.ResponseRecorder {
		return e.request("admin.localhost", "POST", "/mcp", msg, bearer)
	}
	return api, mcp
}

func decode[T any](t *testing.T, rec *httptest.ResponseRecorder, status int) T {
	t.Helper()
	var v T
	if rec.Code != status {
		t.Fatalf("status = %d, want %d: %s", rec.Code, status, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode %s: %v", rec.Body, err)
	}
	return v
}

func wantCode(t *testing.T, rec *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	p := decode[struct {
		Code string `json:"code"`
	}](t, rec, status)
	if p.Code != code {
		t.Errorf("code = %q, want %q: %s", p.Code, code, rec.Body)
	}
}

type statusReply struct {
	Sources []struct {
		Key         string     `json:"key"`
		Repo        string     `json:"repo"`
		Version     string     `json:"version"`
		Tag         string     `json:"tag"`
		PublishedAt *time.Time `json:"publishedAt"`
		LastSuccess *time.Time `json:"lastSuccess"`
		LastError   string     `json:"lastError"`
		LastErrorAt *time.Time `json:"lastErrorAt"`
		// The download count: null until a count succeeded.
		Downloads      *int64     `json:"downloads"`
		DownloadsAt    *time.Time `json:"downloadsAt"`
		DownloadsError string     `json:"downloadsError"`
	} `json:"sources"`
}

func TestStatusShape(t *testing.T) {
	e := newEnv(t)
	s := e.site(t, "nimbus.localhost", `[{"key":"app","repo":"acme/nimbus-app"},{"key":"extension","repo":"acme/nimbus-extension"}]`)
	e.gh.set(nimbus, 200, fixture(t, "stable.json"))
	e.refreshAll(t)
	// "new" is added after the run: listed, never fetched.
	e.setSources(t, s.ID, `[{"key":"app","repo":"acme/nimbus-app"},{"key":"extension","repo":"acme/nimbus-extension"},{"key":"new","repo":"acme/new"}]`)

	out := decode[statusReply](t, e.adminAs(t, s, "admin")("GET", fmt.Sprintf("/modules/releases/%d/status", s.ID), nil), 200)
	if len(out.Sources) != 3 {
		t.Fatalf("sources = %+v", out.Sources)
	}
	app, ext, nw := out.Sources[0], out.Sources[1], out.Sources[2]
	if app.Key != "app" || app.Repo != nimbus || app.Version != "0.1.0" || app.Tag != "v0.1.0" || app.PublishedAt == nil ||
		app.LastSuccess == nil || app.LastError != "" || app.LastErrorAt != nil {
		t.Errorf("app = %+v", app)
	}
	if ext.Key != "extension" || ext.Version != "" || ext.LastSuccess != nil || ext.LastError == "" || ext.LastErrorAt == nil {
		t.Errorf("extension = %+v", ext)
	}
	if nw.Key != "new" || nw.Repo != "acme/new" || nw.Version != "" || nw.LastSuccess != nil || nw.LastError != "" {
		t.Errorf("new = %+v", nw)
	}
}

func TestRefreshEnqueues(t *testing.T) {
	e := newEnv(t)
	s := e.site(t, "nimbus.localhost", `[{"key":"app","repo":"acme/nimbus-app"}]`)
	api := e.adminAs(t, s, "admin")
	path := fmt.Sprintf("/modules/releases/%d/refresh", s.ID)
	for range 2 {
		out := decode[struct {
			Status string `json:"status"`
		}](t, api("POST", path, nil), 202)
		if out.Status != "queued" {
			t.Errorf("status = %q", out.Status)
		}
	}
	// One waiting run however often it is pressed; nothing is fetched by the request itself.
	if got := e.queued(t); got != fmt.Sprintf("%s@%d", jobRefreshSite, s.ID) {
		t.Errorf("queued = %q", got)
	}
	if e.gh.count(nimbus) != 0 {
		t.Error("the request fetched from GitHub")
	}
}

func TestPermissions(t *testing.T) {
	e := newEnv(t)
	s := e.site(t, "nimbus.localhost", `[{"key":"app","repo":"acme/nimbus-app"}]`)
	status := fmt.Sprintf("/modules/releases/%d/status", s.ID)
	refresh := fmt.Sprintf("/modules/releases/%d/refresh", s.ID)

	// releases.manage is needed: an editor has none.
	editor := e.adminAs(t, s, "editor")
	wantCode(t, editor("GET", status, nil), 403, "forbidden")
	wantCode(t, editor("POST", refresh, nil), 403, "forbidden")
	editorToken, _ := e.tokenAs(t, s, "editor")
	wantCode(t, editorToken("POST", refresh, nil), 403, "forbidden")

	// A token reads the status and asks for a refresh, also through the MCP tool.
	token, mcp := e.tokenAs(t, s, "admin")
	decode[statusReply](t, token("GET", status, nil), 200)
	decode[map[string]any](t, token("POST", refresh, nil), 202)
	if rec := mcp(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"releases_refresh"`) {
		t.Errorf("tools/list = %d %s", rec.Code, rec.Body)
	}
	call := fmt.Sprintf(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"releases_refresh","arguments":{"site":%d}}}`, s.ID)
	if rec := mcp(call); rec.Code != 200 || !strings.Contains(rec.Body.String(), `queued`) || strings.Contains(rec.Body.String(), `"isError":true`) {
		t.Errorf("tools/call = %d %s", rec.Code, rec.Body)
	}

	// The settings group is the module's, edited with releases.manage, and its schema holds the rules.
	admin := e.adminAs(t, s, "admin")
	put := func(api caller, v string) *httptest.ResponseRecorder {
		return api("PUT", fmt.Sprintf("/sites/%d/settings/releases", s.ID), `{"sources":`+v+`}`)
	}
	wantCode(t, put(editor, `[]`), 403, "forbidden")
	if rec := put(admin, `[{"key":"app","repo":"acme/nimbus-app"},{"key":"extension","repo":"acme/nimbus.extension_2"}]`); rec.Code != 200 {
		t.Errorf("valid sources = %d %s", rec.Code, rec.Body)
	}
	many := make([]string, 11)
	for i := range many {
		many[i] = fmt.Sprintf(`{"key":"k%d","repo":"acme/r%d"}`, i, i)
	}
	for name, v := range map[string]string{
		"11 sources":  "[" + strings.Join(many, ",") + "]",
		"bad key":     `[{"key":"App","repo":"acme/nimbus-app"}]`,
		"long key":    `[{"key":"a` + strings.Repeat("b", 31) + `","repo":"acme/nimbus-app"}]`,
		"bad repo":    `[{"key":"app","repo":"https://github.com/acme/nimbus-app"}]`,
		"no repo":     `[{"key":"app"}]`,
		"other field": `[{"key":"app","repo":"acme/nimbus-app","token":"x"}]`,
		"same source": `[{"key":"app","repo":"acme/nimbus-app"},{"key":"app","repo":"acme/nimbus-app"}]`,
	} {
		if rec := put(admin, v); rec.Code != 422 {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}

	// Off on the site: the operations answer module_off.
	if err := e.app.SetModule(context.Background(), s.ID, "releases", false, 0); err != nil {
		t.Fatal(err)
	}
	wantCode(t, admin("GET", status, nil), 404, "module_off")
	wantCode(t, admin("POST", refresh, nil), 404, "module_off")
}
