package transfer_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"openholm.com/core/auth"
	"openholm.com/core/db/dbtest"
	"openholm.com/core/instances"
	"openholm.com/core/jobs"
	"openholm.com/modules/transfer"
)

// caller sends a request to the admin API; mut sets the credentials.
type caller struct {
	e   env
	mut func(*http.Request)
}

func (c caller) do(method, path, contentType string, body io.Reader) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "/api/v1"+path, body)
	req.Host = "admin.localhost"
	req.Header.Set("X-Openholm", "1")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	c.mut(req)
	rec := httptest.NewRecorder()
	c.e.app.Handler().ServeHTTP(rec, req)
	return rec
}

func (c caller) json(method, path string) *httptest.ResponseRecorder {
	return c.do(method, path, "application/json", strings.NewReader("{}"))
}

// upload posts data as the multipart file of an import of the test site; query is "" or "?dryRun=1…".
func (c caller) upload(data []byte, query string) *httptest.ResponseRecorder {
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	part, _ := w.CreateFormFile("file", "bundle.zip")
	part.Write(data)
	w.Close()
	return c.do("POST", fmt.Sprintf("/modules/transfer/%d/import%s", c.e.site.ID, query), w.FormDataContentType(), &body)
}

// user adds an account: an owner, or a member with roleKey on the test site.
func (e env) user(t *testing.T, tag string, owner bool, roleKey string) auth.User {
	t.Helper()
	ctx := context.Background()
	users := auth.NewStore(e.db)
	u, err := users.CreateUser(ctx, tag+"@example.test", "User "+tag, "correct horse battery staple", owner)
	if err != nil {
		t.Fatal(err)
	}
	if roleKey == "" {
		return u
	}
	roles, err := users.ListRoles(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range roles {
		if r.Key == roleKey {
			if err := users.SetSiteRole(ctx, u.ID, e.site.ID, &r.ID); err != nil {
				t.Fatal(err)
			}
			return u
		}
	}
	t.Fatalf("no role %q", roleKey)
	return u
}

// session is a caller signed in as u in a browser.
func (e env) session(t *testing.T, u auth.User) caller {
	t.Helper()
	sid, err := auth.NewStore(e.db).NewSession(context.Background(), u.ID, "test", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	return caller{e, func(r *http.Request) { r.AddCookie(&http.Cookie{Name: "openholm_session", Value: sid}) }}
}

// token is a caller with an access token of u for every site.
func (e env) token(t *testing.T, u auth.User, settings bool) caller {
	t.Helper()
	_, secret, err := auth.NewStore(e.db).CreateAccessToken(context.Background(),
		auth.NewAccessToken{UserID: u.ID, Name: fmt.Sprintf("agent %v", settings), AllSites: true, MaySettings: settings})
	if err != nil {
		t.Fatal(err)
	}
	return caller{e, func(r *http.Request) {
		r.Header.Del("X-Openholm")
		r.Header.Set("Authorization", "Bearer "+secret)
	}}
}

func (e env) owner(t *testing.T) caller { return e.session(t, e.user(t, "owner", true, "")) }

// zipOf packs fsys as a bundle zip.
func zipOf(t *testing.T, fsys fstest.MapFS) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	names := make([]string, 0, len(fsys))
	for name := range fsys {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		f, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		f.Write(fsys[name].Data)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// runOut is the answer of transfer-run.
type runOut struct {
	Status     string     `json:"status"`
	Kind       string     `json:"kind"`
	DryRun     bool       `json:"dryRun"`
	StartedAt  *time.Time `json:"startedAt"`
	FinishedAt *time.Time `json:"finishedAt"`
	Report     *struct {
		transfer.Report
		Error string `json:"error"`
	} `json:"report"`
	ItemsTotal    int `json:"itemsTotal"`
	ItemsMatching int `json:"itemsMatching"`
}

func decodeAs[T any](t *testing.T, rec *httptest.ResponseRecorder, status int) T {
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

// started is the run id of a 202 answer.
func started(t *testing.T, rec *httptest.ResponseRecorder) int64 {
	t.Helper()
	out := decodeAs[struct {
		Run int64 `json:"run"`
	}](t, rec, http.StatusAccepted)
	if out.Run == 0 {
		t.Fatalf("no run in %s", rec.Body)
	}
	return out.Run
}

func (e env) runStatus(t *testing.T, c caller, run int64) runOut {
	t.Helper()
	return decodeAs[runOut](t, c.json("GET", fmt.Sprintf("/modules/transfer/%d/runs/%d", e.site.ID, run)), 200)
}

// runJobs runs the queued transfer.run jobs inline, as the job runner would, and returns how many ran.
func (e env) runJobs(t *testing.T) int {
	t.Helper()
	ctx := context.Background()
	rows, err := e.db.QueryContext(ctx, `SELECT id, site_id, payload FROM core_jobs WHERE name = 'transfer.run' AND status = 'queued' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	var queued []jobs.Job
	for rows.Next() {
		j := jobs.Job{Name: "transfer.run", Attempt: 1}
		var payload string
		if err := rows.Scan(&j.ID, &j.SiteID, &payload); err != nil {
			t.Fatal(err)
		}
		j.Payload = json.RawMessage(payload)
		queued = append(queued, j)
	}
	rows.Close()
	for _, j := range queued {
		if err := transfer.RunJob(e.tr, ctx, j); err != nil {
			t.Fatalf("job %s: %v", j.Payload, err)
		}
		if _, err := e.db.ExecContext(ctx, `UPDATE core_jobs SET status = 'done' WHERE id = ?`, j.ID); err != nil {
			t.Fatal(err)
		}
	}
	return len(queued)
}

// runFile is where the file of run is kept.
func (e env) runFile(run int64) string {
	return filepath.Join(e.dir, "transfer", fmt.Sprintf("%d.zip", run))
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func TestAPIImportRun(t *testing.T) {
	e := newEnv(t, true)
	owner := e.owner(t)

	run := started(t, owner.upload(zipOf(t, fixtureFS(t, nil)), ""))
	if !exists(e.runFile(run)) {
		t.Fatal("the upload was not stored")
	}
	if st := e.runStatus(t, owner, run); st.Status != "queued" || st.Kind != "import" || st.DryRun || st.Report != nil {
		t.Errorf("before the job = %+v", st)
	}
	if n := e.runJobs(t); n != 1 {
		t.Fatalf("jobs run = %d, want 1", n)
	}
	st := e.runStatus(t, owner, run)
	if st.Status != "done" || st.Report == nil || st.StartedAt == nil || st.FinishedAt == nil {
		t.Fatalf("after the job = %+v", st)
	}
	if r := st.Report; r.Created != 5 || r.Updated != 0 || r.Skipped != 0 || r.Failed != 0 || st.ItemsTotal != 5 {
		t.Errorf("report = %+v, %d items", r, st.ItemsTotal)
	}
	if exists(e.runFile(run)) {
		t.Error("the import zip is still there")
	}
	// An import run has no file to download.
	if rec := owner.json("GET", fmt.Sprintf("/modules/transfer/%d/runs/%d/file", e.site.ID, run)); rec.Code != 404 {
		t.Errorf("file of an import = %d %s, want 404", rec.Code, rec.Body)
	}

	// A second run of the same job does nothing: the run is over.
	if err := transfer.RunJob(e.tr, context.Background(), jobs.Job{Name: "transfer.run", SiteID: e.site.ID,
		Payload: json.RawMessage(fmt.Sprintf(`{"run":%d}`, run)), Attempt: 2}); err != nil {
		t.Fatal(err)
	}
	if again := e.runStatus(t, owner, run); again.Status != "done" || again.Report.Created != 5 {
		t.Errorf("after a second job = %+v", again)
	}

	// A dry run of the same bundle: no entry would change, nothing is written.
	dry := started(t, owner.upload(zipOf(t, fixtureFS(t, nil)), "?dryRun=1"))
	e.runJobs(t)
	if st := e.runStatus(t, owner, dry); st.Status != "done" || !st.DryRun || st.Report.Unchanged != 5 {
		t.Errorf("dry run = %+v %+v", st, st.Report)
	}

	// A broken upload fails its run once, with the reason in the report; the job does not ask for a retry.
	bad := started(t, owner.upload([]byte("not a zip"), ""))
	e.runJobs(t)
	if st := e.runStatus(t, owner, bad); st.Status != "failed" || st.Report == nil || st.Report.Error == "" {
		t.Errorf("broken bundle = %+v", st)
	}
	if exists(e.runFile(bad)) {
		t.Error("the broken zip is still there")
	}
	if rec := owner.json("GET", fmt.Sprintf("/modules/transfer/%d/runs/%d", e.site.ID, 999)); rec.Code != 404 {
		t.Errorf("unknown run = %d, want 404", rec.Code)
	}
}

func TestAPIExportRun(t *testing.T) {
	e := newEnv(t, true)
	e.importBundle(t, fixture(t, nil), transfer.ImportOptions{})
	owner := e.owner(t)

	run := started(t, owner.json("POST", fmt.Sprintf("/modules/transfer/%d/export", e.site.ID)))
	file := fmt.Sprintf("/modules/transfer/%d/runs/%d/file", e.site.ID, run)
	if rec := owner.json("GET", file); rec.Code != 404 {
		t.Errorf("file before the job = %d, want 404", rec.Code)
	}
	e.runJobs(t)
	st := e.runStatus(t, owner, run)
	if st.Status != "done" || st.Kind != "export" || st.Report == nil || st.Report.Exported != 5 {
		t.Fatalf("export = %+v", st)
	}
	rec := owner.json("GET", file)
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "application/zip" {
		t.Fatalf("file = %d %s", rec.Code, rec.Header())
	}
	zr, err := zip.NewReader(bytes.NewReader(rec.Body.Bytes()), int64(rec.Body.Len()))
	if err != nil {
		t.Fatal(err)
	}
	b, problems, err := transfer.ReadBundle(zr)
	if err != nil || len(problems) > 0 || len(b.Items) != 5 {
		t.Errorf("downloaded bundle: %d items, %v, %v", len(b.Items), problems, err)
	}
	// No part file is left beside the zip.
	left, _ := filepath.Glob(filepath.Join(e.dir, "transfer", "*"))
	if len(left) != 1 || left[0] != e.runFile(run) {
		t.Errorf("files = %v", left)
	}
}

// A done export whose zip is not in this copy's data directory: on Postgres the export was made by another copy of
// Openholm (each has a data directory of its own), so the answer says where to get it; on SQLite the copies share the
// directory, so the file was removed.
func TestAPIExportElsewhere(t *testing.T) {
	e := newEnv(t, true)
	e.importBundle(t, fixture(t, nil), transfer.ImportOptions{})
	owner := e.owner(t)
	run := started(t, owner.json("POST", fmt.Sprintf("/modules/transfer/%d/export", e.site.ID)))
	e.runJobs(t)
	if st := e.runStatus(t, owner, run); st.Status != "done" {
		t.Fatalf("export = %+v", st)
	}
	if err := os.Remove(e.runFile(run)); err != nil {
		t.Fatal(err)
	}
	rec := owner.json("GET", fmt.Sprintf("/modules/transfer/%d/runs/%d/file", e.site.ID, run))
	var p struct {
		Code   string `json:"code"`
		Detail string `json:"detail"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
		t.Fatalf("answer %d %s: %v", rec.Code, rec.Body, err)
	}
	if !dbtest.Postgres() {
		if rec.Code != 404 || p.Detail != "no file: it was removed" {
			t.Errorf("SQLite: %d %+v, want 404 it was removed", rec.Code, p)
		}
		return
	}
	want := "this export was made on another Openholm copy; download it there, or run openholm export on the CLI"
	if rec.Code != 409 || p.Code != "export_elsewhere" || p.Detail != want {
		t.Errorf("Postgres: %d %+v, want 409 export_elsewhere: %s", rec.Code, p, want)
	}
}

func TestAPIAccess(t *testing.T) {
	e := newEnv(t, true)
	data := zipOf(t, fixtureFS(t, nil))
	owner := e.user(t, "owner", true, "")
	admin := e.user(t, "admin", false, "admin")

	if rec := e.session(t, admin).upload(data, ""); rec.Code != http.StatusForbidden {
		t.Errorf("non-owner member = %d %s, want 403", rec.Code, rec.Body)
	}
	if rec := e.token(t, owner, false).upload(data, ""); rec.Code != http.StatusForbidden {
		t.Errorf("token without settings = %d %s, want 403", rec.Code, rec.Body)
	}
	if rec := e.token(t, admin, true).upload(data, ""); rec.Code != http.StatusForbidden {
		t.Errorf("non-owner's settings token = %d %s, want 403", rec.Code, rec.Body)
	}
	tok := e.token(t, owner, true)
	run := started(t, tok.upload(data, ""))
	if st := e.runStatus(t, tok, run); st.Status != "queued" {
		t.Errorf("status by token = %+v", st)
	}
	if rec := e.session(t, admin).json("GET", fmt.Sprintf("/modules/transfer/%d/runs/%d", e.site.ID, run)); rec.Code != http.StatusForbidden {
		t.Errorf("non-owner status = %d, want 403", rec.Code)
	}

	// A token limited to another site does not reach this one.
	other := e.newSite(t, "Other", "other.localhost")
	_, secret, err := auth.NewStore(e.db).CreateAccessToken(context.Background(),
		auth.NewAccessToken{UserID: owner.ID, Name: "narrow", MaySettings: true, Sites: []int64{other.site.ID}})
	if err != nil {
		t.Fatal(err)
	}
	narrow := caller{e, func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+secret) }}
	if rec := narrow.upload(data, ""); rec.Code != http.StatusForbidden {
		t.Errorf("token of another site = %d %s, want 403", rec.Code, rec.Body)
	}
}

func TestAPIStop(t *testing.T) {
	e := newEnv(t, true)
	owner := e.owner(t)
	run := started(t, owner.upload(zipOf(t, fixtureFS(t, nil)), ""))
	if rec := owner.json("POST", fmt.Sprintf("/modules/transfer/%d/runs/%d/stop", e.site.ID, run)); rec.Code != http.StatusNoContent {
		t.Fatalf("stop = %d %s", rec.Code, rec.Body)
	}
	e.runJobs(t)
	st := e.runStatus(t, owner, run)
	if st.Status != "stopped" || st.Report == nil || len(st.Report.Items) != 0 || st.Report.Created != 0 {
		t.Errorf("stopped run = %+v %+v", st, st.Report)
	}
	if n := e.count(t, `SELECT count(*) FROM content_entries WHERE site_id = ? AND type LIKE 'test.%'`, e.site.ID); n != 0 {
		t.Errorf("entries = %d, want 0", n)
	}
	if exists(e.runFile(run)) {
		t.Error("the zip of the stopped run is still there")
	}
	if rec := owner.json("POST", fmt.Sprintf("/modules/transfer/%d/runs/%d/stop", e.site.ID, 999)); rec.Code != 404 {
		t.Errorf("stop of an unknown run = %d, want 404", rec.Code)
	}
}

func TestCommands(t *testing.T) {
	e := newEnv(t, true)
	tok := e.token(t, e.user(t, "owner", true, ""), true)
	out := decodeAs[struct {
		Import      string `json:"import"`
		StartExport string `json:"startExport"`
		Download    string `json:"download"`
	}](t, tok.json("GET", fmt.Sprintf("/modules/transfer/%d/commands?path=%s&dryRun=1", e.site.ID, "/tmp/my%20site.zip")), 200)
	origin := "admin.localhost/api/v1/modules/transfer/"
	for name, line := range map[string]string{"import": out.Import, "startExport": out.StartExport, "download": out.Download} {
		if !strings.Contains(line, `Authorization: Bearer $OPENHOLM_TOKEN`) || !strings.Contains(line, origin) {
			t.Errorf("%s = %s", name, line)
		}
	}
	if !strings.Contains(out.Import, `-F 'file=@"/tmp/my site.zip"'`) || !strings.Contains(out.Import, "import?dryRun=1") {
		t.Errorf("import = %s", out.Import)
	}
	if !strings.Contains(out.StartExport, "-X POST") || !strings.Contains(out.StartExport, fmt.Sprintf("/%d/export", e.site.ID)) {
		t.Errorf("startExport = %s", out.StartExport)
	}
	if !strings.Contains(out.Download, "/file") || !strings.Contains(out.Download, "-o ") {
		t.Errorf("download = %s", out.Download)
	}

	// The MCP tool answers the same lines.
	call := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"transfer_commands","arguments":{"site":%d,"path":"b.zip"}}}`, e.site.ID)
	req := httptest.NewRequest("POST", "/mcp", strings.NewReader(call))
	req.Host = "admin.localhost"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	tok.mut(req)
	rec := httptest.NewRecorder()
	e.app.Handler().ServeHTTP(rec, req)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `file=@`) || strings.Contains(rec.Body.String(), `"isError":true`) {
		t.Errorf("transfer_commands = %d %s", rec.Code, rec.Body)
	}
}

func TestCleanup(t *testing.T) {
	e := newEnv(t, true)
	owner := e.owner(t)
	old := started(t, owner.json("POST", fmt.Sprintf("/modules/transfer/%d/export", e.site.ID)))
	recent := started(t, owner.json("POST", fmt.Sprintf("/modules/transfer/%d/export", e.site.ID)))
	e.runJobs(t)
	ago := func(run int64, days int) {
		at := time.Now().UTC().AddDate(0, 0, -days).Format(time.RFC3339)
		if _, err := e.db.Exec(`UPDATE transfer_runs SET started_at = ?, finished_at = ? WHERE id = ?`, at, at, run); err != nil {
			t.Fatal(err)
		}
	}
	ago(old, 31)
	ago(recent, 29)
	if !exists(e.runFile(old)) || !exists(e.runFile(recent)) {
		t.Fatal("the export files were not written")
	}
	if err := transfer.RunCleanup(e.tr, context.Background()); err != nil {
		t.Fatal(err)
	}
	if exists(e.runFile(old)) || e.count(t, `SELECT count(*) FROM transfer_runs WHERE id = ?`, old) != 0 {
		t.Error("the 31-day-old run is still there")
	}
	if !exists(e.runFile(recent)) || e.count(t, `SELECT count(*) FROM transfer_runs WHERE id = ?`, recent) != 1 {
		t.Error("the 29-day-old run was removed")
	}
}

// A server stop during an import leaves the run running with its upload, for the runner's next attempt, which
// finishes it.
func TestAPIRunInterrupted(t *testing.T) {
	e := newEnv(t, true)
	owner := e.owner(t)
	run := started(t, owner.upload(zipOf(t, fixtureFS(t, nil)), ""))
	ctx, cancel := context.WithCancel(context.Background())
	e.rec.mu.Lock()
	e.rec.onSaved = func(string) { cancel() }
	e.rec.mu.Unlock()
	payload := json.RawMessage(fmt.Sprintf(`{"run":%d}`, run))
	if err := transfer.RunJob(e.tr, ctx, jobs.Job{Name: "transfer.run", SiteID: e.site.ID, Payload: payload, Attempt: 1}); err == nil {
		t.Fatal("an interrupted run returned no error")
	}
	if st := e.runStatus(t, owner, run); st.Status != "running" || st.Report != nil {
		t.Errorf("interrupted run = %+v", st)
	}
	if !exists(e.runFile(run)) {
		t.Fatal("the upload of the interrupted run is gone")
	}
	e.rec.mu.Lock()
	e.rec.onSaved = nil
	e.rec.mu.Unlock()
	if err := transfer.RunJob(e.tr, context.Background(), jobs.Job{Name: "transfer.run", SiteID: e.site.ID, Payload: payload, Attempt: 1}); err != nil {
		t.Fatal(err)
	}
	st := e.runStatus(t, owner, run)
	if st.Status != "done" || st.Report.Failed != 0 || st.Report.Created+st.Report.Updated+st.Report.Unchanged+st.Report.Skipped != 5 {
		t.Errorf("resumed run = %+v %+v", st, st.Report)
	}
	if exists(e.runFile(run)) {
		t.Error("the upload is still there")
	}
}

func TestAPIRunReportIsShort(t *testing.T) {
	e := newEnv(t, true)
	owner := e.owner(t)
	// The translation fails; the author has problems; the other three are created without a word.
	run := started(t, owner.upload(zipOf(t, fixtureFS(t, func(lines []string) []string {
		return replaceIn(lines, "wp:post:121", `"summary":"A short note on the move."`, `"summary":"`+refused+`"`)
	})), ""))
	e.runJobs(t)
	get := func(query string) runOut {
		t.Helper()
		return decodeAs[runOut](t, owner.json("GET", fmt.Sprintf("/modules/transfer/%d/runs/%d%s", e.site.ID, run, query)), 200)
	}

	// By default: the counts of every entry, and only the entries with something to tell.
	st := get("")
	if r := st.Report; r == nil || r.Created != 4 || r.Failed != 1 || st.ItemsTotal != 5 {
		t.Fatalf("report = %+v, %d items", st.Report, st.ItemsTotal)
	}
	if st.ItemsMatching != len(st.Report.Items) || len(st.Report.Items) == 0 || len(st.Report.Items) >= 5 {
		t.Errorf("items = %d of %d matching: %+v", len(st.Report.Items), st.ItemsMatching, st.Report.Items)
	}
	keys := map[string]bool{}
	for _, it := range st.Report.Items {
		keys[it.Key] = true
		if len(it.Problems) == 0 && (it.Result == transfer.ResultCreated || it.Result == transfer.ResultUpdated) {
			t.Errorf("a plain entry is listed: %+v", it)
		}
	}
	if !keys["wp:post:121"] || !keys["wp:author:2"] {
		t.Errorf("listed %v, want the failed translation and the author", keys)
	}

	// all=true lists every entry; offset and limit page the list.
	full := get("?all=true")
	if len(full.Report.Items) != 5 || full.ItemsMatching != 5 || full.ItemsTotal != 5 {
		t.Fatalf("all = %d items, %d matching", len(full.Report.Items), full.ItemsMatching)
	}
	page := get("?all=true&offset=1&limit=2")
	if len(page.Report.Items) != 2 || page.Report.Items[0].Key != full.Report.Items[1].Key ||
		page.Report.Items[1].Key != full.Report.Items[2].Key || page.ItemsMatching != 5 || page.Report.Created != 4 {
		t.Errorf("page = %+v, %d matching", page.Report, page.ItemsMatching)
	}
	if past := get("?all=true&offset=9"); len(past.Report.Items) != 0 || past.Report.Items == nil {
		t.Errorf("past the end = %+v", past.Report.Items)
	}
}

// dropJobs deletes the core job rows of runs, as if their jobs were gone from the queue.
func (e env) dropJobs(t *testing.T, runs ...int64) {
	t.Helper()
	for _, run := range runs {
		if _, err := e.db.Exec(`DELETE FROM core_jobs WHERE name = 'transfer.run' AND dedupe = ?`, fmt.Sprintf("run:%d", run)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRunsThatNeverFinishFail(t *testing.T) {
	e := newEnv(t, true)
	owner := e.owner(t)
	stale := started(t, owner.upload(zipOf(t, fixtureFS(t, nil)), ""))
	running := started(t, owner.json("POST", fmt.Sprintf("/modules/transfer/%d/export", e.site.ID)))
	fresh := started(t, owner.upload(zipOf(t, fixtureFS(t, nil)), ""))
	set := func(run int64, status string, age time.Duration) {
		at := time.Now().UTC().Add(-age).Format(time.RFC3339)
		if _, err := e.db.Exec(`UPDATE transfer_runs SET status = ?, started_at = ? WHERE id = ?`, status, at, run); err != nil {
			t.Fatal(err)
		}
	}
	// Past the 2 hours of the job and its margin, with the job gone: no retry is coming.
	set(stale, "queued", 3*time.Hour)
	set(running, "running", 2*time.Hour+31*time.Minute)
	set(fresh, "running", 2*time.Hour)
	e.dropJobs(t, stale, running, fresh)

	// Reading the run ends it.
	st := e.runStatus(t, owner, stale)
	if st.Status != "failed" || st.Report == nil || st.Report.Error != "the run did not finish" || st.FinishedAt == nil {
		t.Fatalf("stale run = %+v %+v", st, st.Report)
	}
	if exists(e.runFile(stale)) {
		t.Error("the upload of the stale run is still there")
	}
	// So does the clean-up, for a run nobody reads.
	if err := transfer.RunCleanup(e.tr, context.Background()); err != nil {
		t.Fatal(err)
	}
	var status string
	if err := e.db.QueryRow(`SELECT status FROM transfer_runs WHERE id = ?`, running).Scan(&status); err != nil || status != "failed" {
		t.Errorf("running run after the clean-up = %q, %v; want failed", status, err)
	}
	if st := e.runStatus(t, owner, fresh); st.Status != "running" {
		t.Errorf("a run within its time = %+v", st)
	}
	// The job of a run marked failed does nothing.
	payload := json.RawMessage(fmt.Sprintf(`{"run":%d}`, stale))
	if err := transfer.RunJob(e.tr, context.Background(), jobs.Job{Name: "transfer.run", SiteID: e.site.ID, Payload: payload, Attempt: 2}); err != nil {
		t.Fatal(err)
	}
	if n := e.count(t, `SELECT count(*) FROM transfer_items`); n != 0 {
		t.Errorf("the failed run imported %d entries", n)
	}
}

func TestQueuedRunWaitsAsLongAsItsJob(t *testing.T) {
	e := newEnv(t, true)
	owner := e.owner(t)
	waiting := started(t, owner.upload(zipOf(t, fixtureFS(t, nil)), ""))
	gone := started(t, owner.upload(zipOf(t, fixtureFS(t, nil)), ""))
	for _, run := range []int64{waiting, gone} {
		at := time.Now().UTC().Add(-5 * time.Hour).Format(time.RFC3339)
		if _, err := e.db.Exec(`UPDATE transfer_runs SET started_at = ? WHERE id = ?`, at, run); err != nil {
			t.Fatal(err)
		}
	}
	// A run asked for hours ago whose job still waits (behind other heavy work, or for a retry) is not dead.
	e.dropJobs(t, gone)
	if st := e.runStatus(t, owner, waiting); st.Status != "queued" {
		t.Fatalf("a run with a waiting job = %+v", st)
	}
	if err := transfer.RunCleanup(e.tr, context.Background()); err != nil {
		t.Fatal(err)
	}
	if st := e.runStatus(t, owner, waiting); st.Status != "queued" || !exists(e.runFile(waiting)) {
		t.Errorf("after the clean-up = %+v, upload kept %v", st, exists(e.runFile(waiting)))
	}
	// The same run with no job row is ended, and its upload goes.
	if st := e.runStatus(t, owner, gone); st.Status != "failed" || st.Report == nil || st.Report.Error != "the run did not finish" {
		t.Fatalf("a run with no job = %+v", st)
	}
	if exists(e.runFile(gone)) {
		t.Error("the upload of the expired run is still there")
	}
	// A job that runs late does not bring the expired run back.
	payload := json.RawMessage(fmt.Sprintf(`{"run":%d}`, gone))
	if err := transfer.RunJob(e.tr, context.Background(), jobs.Job{Name: "transfer.run", SiteID: e.site.ID, Payload: payload, Attempt: 1}); err != nil {
		t.Fatal(err)
	}
	if st := e.runStatus(t, owner, gone); st.Status != "failed" {
		t.Errorf("run after the late job = %+v", st)
	}
	// The waiting run still runs when its job comes.
	if n := e.runJobs(t); n != 1 {
		t.Fatalf("%d jobs ran, want 1", n)
	}
	if st := e.runStatus(t, owner, waiting); st.Status != "done" {
		t.Errorf("the waiting run = %+v", st)
	}
}

// An import pinned to a copy of Openholm that stopped (its upload was in that copy's data directory) is failed by a
// live copy's runner; the run then shows failed with the reason at once, not 2 h 30 m later as a run that did not
// finish.
func TestImportOfStoppedCopyFailsAtOnce(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, true)
	owner := e.owner(t)
	run := started(t, owner.upload(zipOf(t, fixtureFS(t, nil)), ""))
	// The copy that took the upload registered an hour ago and stopped beating: dead.
	gone, err := instances.New(e.db, func() time.Time { return time.Now().Add(-time.Hour) }).Start(ctx, "R1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(`UPDATE core_jobs SET instance_id = ?, pinned = TRUE WHERE name = 'transfer.run' AND dedupe = ?`,
		gone, fmt.Sprintf("run:%d", run)); err != nil {
		t.Fatal(err)
	}
	// A live copy's runner sweeps the queue at its start.
	reg := instances.New(e.db, time.Now)
	if _, err := reg.Start(ctx, "R1", nil); err != nil {
		t.Fatal(err)
	}
	r := jobs.NewRunner(e.db, time.Now)
	r.SetInstances(reg)
	if err := r.Define(jobs.Def{Name: "transfer.run", Module: "transfer", Run: func(context.Context, jobs.Job) error {
		t.Error("the pinned import ran on another copy")
		return nil
	}}); err != nil {
		t.Fatal(err)
	}
	rctx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- r.Run(rctx) }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		var status string
		if err := e.db.QueryRow(`SELECT status FROM core_jobs WHERE name = 'transfer.run' AND dedupe = ?`,
			fmt.Sprintf("run:%d", run)).Scan(&status); err != nil {
			t.Fatal(err)
		}
		if status == "failed" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the pinned job is %s, want failed", status)
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	st := e.runStatus(t, owner, run)
	want := "the copy that received the upload stopped; upload again"
	if st.Status != "failed" || st.Report == nil || st.Report.Error != want || st.FinishedAt == nil {
		t.Fatalf("run = %+v %+v, want failed: %s", st, st.Report, want)
	}
	if exists(e.runFile(run)) {
		t.Error("the upload of the failed run is still there")
	}
}
