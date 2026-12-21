package taxonomy_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"openholm.com/core/auth"
	"openholm.com/core/db"
)

// send serves one request to the app with sign applied (a session cookie or a bearer token); body is JSON-encoded
// unless it is a string.
func (e env) send(sign func(*http.Request), method, path string, body any) *httptest.ResponseRecorder {
	var rd io.Reader = http.NoBody
	switch b := body.(type) {
	case nil:
	case string:
		rd = strings.NewReader(b)
	default:
		raw, _ := json.Marshal(b)
		rd = strings.NewReader(string(raw))
	}
	req := httptest.NewRequest(method, path, rd)
	req.Host = "admin.localhost"
	req.Header.Set("X-Openholm", "1")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	sign(req)
	rec := httptest.NewRecorder()
	e.app.Handler().ServeHTTP(rec, req)
	return rec
}

// member creates a user with a role of its own holding perms on the site.
func (e env) member(t *testing.T, name string, perms ...string) auth.User {
	t.Helper()
	ctx := context.Background()
	users := auth.NewStore(e.db)
	role, err := users.CreateRole(ctx, "Role "+name, perms)
	if err != nil {
		t.Fatal(err)
	}
	u, err := users.CreateUser(ctx, name+"@example.test", name, "correct horse battery staple", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := users.SetSiteRole(ctx, u.ID, e.site.ID, &role.ID); err != nil {
		t.Fatal(err)
	}
	return u
}

// userAs signs in a new user holding perms on the site and returns a caller of the admin API.
func (e env) userAs(t *testing.T, name string, perms ...string) caller {
	t.Helper()
	u := e.member(t, name, perms...)
	session, err := auth.NewStore(e.db).NewSession(context.Background(), u.ID, "test", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	return func(method, path string, body any) *httptest.ResponseRecorder {
		return e.send(func(r *http.Request) { r.AddCookie(&http.Cookie{Name: "openholm_session", Value: session}) },
			method, "/api/v1"+path, body)
	}
}

// tokenAs returns a caller of the admin API and of /mcp with an access token, that may not publish, of a new user
// holding every term permission.
func (e env) tokenAs(t *testing.T, name string) (api caller, mcp func(msg string) *httptest.ResponseRecorder) {
	t.Helper()
	u := e.member(t, name, termPerms.Create, termPerms.Edit, termPerms.Publish, termPerms.Delete)
	_, secret, err := auth.NewStore(e.db).CreateAccessToken(context.Background(),
		auth.NewAccessToken{UserID: u.ID, Name: "agent", AllSites: true})
	if err != nil {
		t.Fatal(err)
	}
	bearer := func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+secret) }
	api = func(method, path string, body any) *httptest.ResponseRecorder {
		return e.send(bearer, method, "/api/v1"+path, body)
	}
	mcp = func(msg string) *httptest.ResponseRecorder { return e.send(bearer, "POST", "/mcp", msg) }
	return api, mcp
}

func (e env) vocabPath(vocab, rest string) string {
	return fmt.Sprintf("/modules/taxonomy/%d/vocabularies/%s%s", e.site.ID, vocab, rest)
}

func wantCode(t *testing.T, rec *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	var p struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &p)
	if rec.Code != status || p.Code != code {
		t.Fatalf("answer = %d %q, want %d %q: %s", rec.Code, p.Code, status, code, rec.Body)
	}
}

type treeReply struct {
	Vocabulary struct {
		Name    string `json:"name"`
		Tree    bool   `json:"tree"`
		Label   string `json:"label"`
		Create  bool   `json:"create"`
		Publish bool   `json:"publish"`
	} `json:"vocabulary"`
	Terms []treeRow `json:"terms"`
}

type treeRow struct {
	Doc       string `json:"doc"`
	ID        string `json:"id"`
	Title     string `json:"title"`
	Slug      string `json:"slug"`
	Locale    string `json:"locale"`
	Status    string `json:"status"`
	Languages []struct {
		Locale string `json:"locale"`
		ID     string `json:"id"`
		Status string `json:"status"`
	} `json:"languages"`
	Parent   string `json:"parent"`
	Depth    int    `json:"depth"`
	Pos      int    `json:"pos"`
	Count    int    `json:"count"`
	Children int    `json:"children"`
	Path     string `json:"path"`
}

func (r treeReply) titles() []string {
	out := []string{}
	for _, x := range r.Terms {
		out = append(out, x.Title)
	}
	return out
}

func (r treeReply) byTitle(t *testing.T, title string) treeRow {
	t.Helper()
	for _, x := range r.Terms {
		if x.Title == title {
			return x
		}
	}
	t.Fatalf("no term %q in %v", title, r.titles())
	return treeRow{}
}

func (e env) treeAPI(t *testing.T, api caller, vocab, query string) treeReply {
	t.Helper()
	return decode[treeReply](t, api("GET", e.vocabPath(vocab, "/tree"+query), nil), 200)
}

// stored reads the rows of document doc: locale -> status and title of its draft.
func (e env) stored(t *testing.T, doc string) map[string][2]string {
	t.Helper()
	rows, err := e.db.QueryContext(context.Background(),
		`SELECT locale, status, `+db.JSONField(db.DialectOf(e.db), "fields", "title")+` FROM content_entries WHERE doc_id = ?`, doc)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string][2]string{}
	for rows.Next() {
		var l, s, title string
		if err := rows.Scan(&l, &s, &title); err != nil {
			t.Fatal(err)
		}
		out[l] = [2]string{s, title}
	}
	return out
}

func TestTreeAPI(t *testing.T) {
	e := newEnv(t)
	alpha := e.term(t, topics, "alpha", "Alpha")
	beta := e.term(t, topics, "beta", "Beta")
	gamma := e.term(t, topics, "gamma", "Gamma")
	delta := e.term(t, topics, "delta", "Delta")
	e.move(t, topics, beta.DocID, alpha.DocID, -1)
	e.move(t, topics, gamma.DocID, beta.DocID, -1)
	e.translate(t, topics, delta, "uk", "delta-uk", "Дельта")
	e.note(t, "n1", map[string]any{"title": "N1", "topics": []string{gamma.DocID}})
	e.note(t, "n2", map[string]any{"title": "N2", "topics": []string{beta.DocID, gamma.DocID}})

	got := e.treeAPI(t, e.api, topics, "")
	v := got.Vocabulary
	if v.Name != topics || !v.Tree || v.Label != "Topics" || !v.Create || !v.Publish {
		t.Errorf("vocabulary = %+v", v)
	}
	if want := []string{"Alpha", "Beta", "Gamma", "Delta"}; !slices.Equal(got.titles(), want) {
		t.Fatalf("order = %v, want %v", got.titles(), want)
	}
	a, b, g, d := got.Terms[0], got.Terms[1], got.Terms[2], got.Terms[3]
	if a.Doc != alpha.DocID || a.ID != alpha.ID || a.Slug != "alpha" || a.Locale != "en" || a.Status != "published" ||
		a.Parent != "" || a.Depth != 0 || a.Pos != 0 || a.Count != 2 || a.Children != 1 || a.Path != "" {
		t.Errorf("Alpha = %+v", a)
	}
	if b.Parent != alpha.DocID || b.Depth != 1 || b.Pos != 0 || b.Count != 2 || b.Children != 1 || b.Path != "Alpha" {
		t.Errorf("Beta = %+v", b)
	}
	if g.Parent != beta.DocID || g.Depth != 2 || g.Count != 2 || g.Children != 0 || g.Path != "Alpha › Beta" {
		t.Errorf("Gamma = %+v", g)
	}
	if d.Pos != 1 || d.Count != 0 || len(d.Languages) != 2 || d.Languages[0].Locale != "en" ||
		d.Languages[1].Locale != "uk" || d.Languages[1].Status != "published" {
		t.Errorf("Delta = %+v", d)
	}
	if l := a.Languages; len(l) != 2 || l[1].Status != "missing" || l[1].ID != "" {
		t.Errorf("Alpha languages = %+v", l)
	}

	// In Ukrainian: Alpha has no row there (id empty, status missing, the English title), Delta has one.
	uk := e.treeAPI(t, e.api, topics, "?locale=uk")
	if x := uk.byTitle(t, "Alpha"); x.ID != "" || x.Status != "missing" || x.Locale != "en" || x.Count != 0 {
		t.Errorf("uk Alpha = %+v", x)
	}
	if x := uk.byTitle(t, "Дельта"); x.ID == "" || x.Status != "published" || x.Locale != "uk" {
		t.Errorf("uk Delta = %+v", x)
	}

	// q keeps the matches and their ancestors, and matches a title in any language.
	if q := e.treeAPI(t, e.api, topics, "?q=gam"); !slices.Equal(q.titles(), []string{"Alpha", "Beta", "Gamma"}) {
		t.Errorf("q=gam: %v", q.titles())
	}
	if q := e.treeAPI(t, e.api, topics, "?q=%D0%B4%D0%B5%D0%BB%D1%8C%D1%82"); !slices.Equal(q.titles(), []string{"Delta"}) {
		t.Errorf("q=дельт: %v", q.titles())
	}

	wantCode(t, e.api("GET", e.vocabPath("test_nope", "/tree"), nil), 404, "not_found")
}

func TestCreateTwoLanguages(t *testing.T) {
	e := newEnv(t)
	parent := e.term(t, topics, "programming", "Programming")
	type created struct {
		Doc    string `json:"doc"`
		ID     string `json:"id"`
		Title  string `json:"title"`
		Slug   string `json:"slug"`
		Locale string `json:"locale"`
		Status string `json:"status"`
		Parent string `json:"parent"`
		Path   string `json:"path"`
	}

	// An editor (may publish): the default language and the entry's, both live, under the parent.
	x := decode[created](t, e.api("POST", e.vocabPath(topics, "/terms"),
		map[string]any{"title": "Генерики", "locale": "uk", "parent": parent.DocID}), 201)
	if x.Doc == "" || x.ID == "" || x.Locale != "uk" || x.Status != "published" || x.Parent != parent.DocID || x.Path != "Programming" || x.Slug != "heneryky" {
		t.Errorf("created = %+v", x)
	}
	if got := e.stored(t, x.Doc); len(got) != 2 || got["en"] != [2]string{"published", "Генерики"} || got["uk"] != [2]string{"published", "Генерики"} {
		t.Errorf("rows = %v", got)
	}
	if p, _ := e.row(t, x.Doc); p != parent.DocID {
		t.Errorf("parent = %q, want %q", p, parent.DocID)
	}
	if tr := e.treeAPI(t, e.api, topics, "?locale=uk"); !slices.Equal(tr.titles(), []string{"Programming", "Генерики"}) {
		t.Errorf("tree = %v", tr.titles())
	}

	// An author without publish: drafts. In the default language: one row.
	author := e.userAs(t, "author", termPerms.Create)
	if tr := e.treeAPI(t, author, topics, ""); !tr.Vocabulary.Create || tr.Vocabulary.Publish {
		t.Errorf("author vocabulary = %+v", tr.Vocabulary)
	}
	e.drops.take()
	y := decode[created](t, author("POST", e.vocabPath(topics, "/terms"), map[string]any{"title": "Rust", "locale": "uk"}), 201)
	// No parent, so no move: the cache drop comes from the content events the create sent.
	if got := e.drops.take(); !slices.Contains(got, "taxonomy:"+topics) {
		t.Errorf("cache drops = %v", got)
	}
	if _, ok := e.row(t, y.Doc); !ok {
		t.Error("no tree row: the content.saved event did not reach the tree")
	}
	if y.Status != "draft" || y.Parent != "" {
		t.Errorf("author created = %+v", y)
	}
	if got := e.stored(t, y.Doc); len(got) != 2 || got["en"] != [2]string{"draft", "Rust"} || got["uk"] != [2]string{"draft", "Rust"} {
		t.Errorf("author rows = %v", got)
	}
	z := decode[created](t, author("POST", e.vocabPath(labels, "/terms"), map[string]any{"title": "Go"}), 201)
	if got := e.stored(t, z.Doc); len(got) != 1 || got["en"] != [2]string{"draft", "Go"} || z.Locale != "en" {
		t.Errorf("default-language rows = %v (%+v)", got, z)
	}

	// Publish without Edit: live at the top level, a draft under a parent (placing a live term is a move).
	noEdit := e.userAs(t, "noedit", termPerms.Create, termPerms.Publish)
	top := decode[created](t, noEdit("POST", e.vocabPath(topics, "/terms"), map[string]any{"title": "Top"}), 201)
	under := decode[created](t, noEdit("POST", e.vocabPath(topics, "/terms"), map[string]any{"title": "Under", "parent": parent.DocID}), 201)
	if top.Status != "published" || under.Status != "draft" || under.Parent != parent.DocID {
		t.Errorf("without Edit: top %+v, under %+v", top, under)
	}

	// The same title again gets a free address.
	again := decode[created](t, e.api("POST", e.vocabPath(labels, "/terms"), map[string]any{"title": "Go"}), 201)
	if again.Doc == z.Doc || z.Slug != "go" || again.Slug != "go-2" {
		t.Errorf("the same title again: %+v after %+v", again, z)
	}

	// A flat vocabulary has no parents.
	wantCode(t, e.api("POST", e.vocabPath(labels, "/terms"), map[string]any{"title": "Child", "parent": z.Doc}), 422, "taxonomy.flat")
}

func TestCreateNeedsPerm(t *testing.T) {
	e := newEnv(t)
	reader := e.userAs(t, "reader", "test.notes.edit")
	tr := e.treeAPI(t, reader, topics, "")
	if tr.Vocabulary.Create || tr.Vocabulary.Publish {
		t.Errorf("reader vocabulary = %+v", tr.Vocabulary)
	}
	wantCode(t, reader("POST", e.vocabPath(topics, "/terms"), map[string]any{"title": "X", "locale": "en"}), 403, "forbidden")
	if n := len(e.treeAPI(t, e.api, topics, "").Terms); n != 0 {
		t.Errorf("%d terms after a refused create", n)
	}
}

func TestMoveAPICycle409(t *testing.T) {
	e := newEnv(t)
	a := e.term(t, topics, "a", "A")
	b := e.term(t, topics, "b", "B")
	e.move(t, topics, b.DocID, a.DocID, -1)

	wantCode(t, e.api("POST", e.vocabPath(topics, "/move"), map[string]any{"doc": a.DocID, "parent": b.DocID, "pos": 0}), 409, "taxonomy.cycle")
	if p, _ := e.row(t, a.DocID); p != "" {
		t.Errorf("A moved under %q", p)
	}

	// B to the top, first.
	if rec := e.api("POST", e.vocabPath(topics, "/move"), map[string]any{"doc": b.DocID, "parent": "", "pos": 0}); rec.Code != 200 {
		t.Fatalf("move = %d %s", rec.Code, rec.Body)
	}
	if got := e.children(t, topics, ""); !slices.Equal(got, []string{b.DocID, a.DocID}) {
		t.Errorf("top = %v", got)
	}

	// A move is live at once: it needs Edit and Publish; a token, MayPublish too.
	moveB := map[string]any{"doc": b.DocID, "parent": a.DocID, "pos": 0}
	creator := e.userAs(t, "creator", termPerms.Create)
	wantCode(t, creator("POST", e.vocabPath(topics, "/move"), moveB), 403, "forbidden")
	editor := e.userAs(t, "editor", termPerms.Edit)
	wantCode(t, editor("POST", e.vocabPath(topics, "/move"), moveB), 403, "forbidden")
	token, _ := e.tokenAs(t, "agent")
	wantCode(t, token("POST", e.vocabPath(topics, "/move"), moveB), 403, "forbidden")
	if p, _ := e.row(t, b.DocID); p != "" {
		t.Errorf("a refused move moved B under %q", p)
	}
	publisher := e.userAs(t, "publisher", termPerms.Edit, termPerms.Publish)
	if rec := publisher("POST", e.vocabPath(topics, "/move"), moveB); rec.Code != 200 {
		t.Fatalf("move with Edit and Publish = %d %s", rec.Code, rec.Body)
	}
	if p, _ := e.row(t, b.DocID); p != a.DocID {
		t.Errorf("B parent = %q, want A", p)
	}
	wantCode(t, e.api("POST", e.vocabPath(topics, "/move"), map[string]any{"doc": "nope", "parent": "", "pos": 0}), 404, "not_found")
}

type resolveReply struct {
	IDs   []string      `json:"ids"`
	Terms []resolvedRow `json:"terms"`
}

type resolvedRow struct {
	Doc     string `json:"doc"`
	Title   string `json:"title"`
	Path    string `json:"path"`
	Created bool   `json:"created"`
	Status  string `json:"status"`
}

func TestResolveAmbiguous409(t *testing.T) {
	e := newEnv(t)
	alpha := e.term(t, topics, "alpha", "Alpha")
	delta := e.term(t, topics, "delta", "Delta")
	go1 := e.term(t, topics, "go", "Go")
	go2 := e.term(t, topics, "go-2", "Go")
	e.move(t, topics, go1.DocID, alpha.DocID, -1)
	e.move(t, topics, go2.DocID, delta.DocID, -1)
	resolve := func(names ...string) *httptest.ResponseRecorder {
		return e.api("POST", e.vocabPath(topics, "/resolve"), map[string]any{"locale": "en", "names": names})
	}

	rec := resolve("Brand new", "go")
	wantCode(t, rec, 409, "taxonomy.ambiguous")
	for _, s := range []string{"Alpha › Go", "Delta › Go", go1.DocID, go2.DocID} {
		if !strings.Contains(rec.Body.String(), s) {
			t.Errorf("409 does not name %q: %s", s, rec.Body)
		}
	}
	if n := len(e.treeAPI(t, e.api, topics, "").Terms); n != 4 {
		t.Errorf("%d terms after an ambiguous resolve, want 4 (nothing created)", n)
	}

	// A path picks one.
	got := decode[resolveReply](t, resolve("Delta/Go", "alpha / go"), 200)
	if !slices.Equal(got.IDs, []string{go2.DocID, go1.DocID}) {
		t.Errorf("ids = %v", got.IDs)
	}
	if got.Terms[0].Path != "Delta" || got.Terms[0].Created {
		t.Errorf("terms = %+v", got.Terms)
	}
}

func TestResolveCreates(t *testing.T) {
	e := newEnv(t)
	alpha := e.term(t, topics, "alpha", "Alpha")
	resolve := func(api caller, locale string, names ...string) *httptest.ResponseRecorder {
		return api("POST", e.vocabPath(topics, "/resolve"), map[string]any{"locale": locale, "names": names})
	}

	// Alpha has no Ukrainian row: its English title matches. The path creates its missing parent first.
	got := decode[resolveReply](t, resolve(e.api, "uk", "Alpha", "Нова/Підтема", "Alpha/Go"), 200)
	if len(got.IDs) != 3 || got.IDs[0] != alpha.DocID || got.Terms[0].Created {
		t.Fatalf("resolve = %+v", got)
	}
	if !got.Terms[1].Created || got.Terms[1].Path != "Нова" || got.Terms[1].Status != "published" {
		t.Errorf("Підтема = %+v", got.Terms[1])
	}
	if p, _ := e.row(t, got.IDs[2]); p != alpha.DocID {
		t.Errorf("Go parent = %q, want Alpha", p)
	}
	if tr := e.treeAPI(t, e.api, topics, "?locale=uk"); !slices.Equal(tr.titles(), []string{"Alpha", "Go", "Нова", "Підтема"}) {
		t.Errorf("tree = %v", tr.titles())
	}

	// Again: the same ids, nothing new.
	again := decode[resolveReply](t, resolve(e.api, "uk", "Alpha", "Нова/Підтема", "Alpha/Go"), 200)
	if !slices.Equal(again.IDs, got.IDs) || slices.ContainsFunc(again.Terms, func(x resolvedRow) bool { return x.Created }) {
		t.Errorf("again = %+v", again)
	}

	// A token that may not publish creates drafts, in both languages.
	token, _ := e.tokenAs(t, "agent")
	byToken := decode[resolveReply](t, resolve(token, "uk", "Токен"), 200)
	if !byToken.Terms[0].Created || byToken.Terms[0].Status != "draft" {
		t.Errorf("token resolve = %+v", byToken)
	}
	if rows := e.stored(t, byToken.IDs[0]); rows["en"][0] != "draft" || rows["uk"][0] != "draft" {
		t.Errorf("token rows = %v", rows)
	}

	// Without the create permission an unknown name is refused; a known one resolves.
	editor := e.userAs(t, "editor", termPerms.Edit)
	wantCode(t, resolve(editor, "en", "Unknown"), 403, "forbidden")
	if r := decode[resolveReply](t, resolve(editor, "en", "Alpha"), 200); !slices.Equal(r.IDs, []string{alpha.DocID}) {
		t.Errorf("editor resolve = %+v", r)
	}
}

func TestMCPToolsRegistered(t *testing.T) {
	e := newEnv(t)
	e.term(t, topics, "alpha", "Alpha")
	_, mcp := e.tokenAs(t, "agent")
	rec := mcp(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	for _, name := range []string{"taxonomy_terms", "taxonomy_resolve", "taxonomy_move"} {
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"`+name+`"`) {
			t.Errorf("tools/list has no %s: %d %s", name, rec.Code, rec.Body)
		}
	}
	call := fmt.Sprintf(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"taxonomy_terms","arguments":{"site":%d,"vocab":%q}}}`,
		e.site.ID, topics)
	if rec := mcp(call); rec.Code != 200 || !strings.Contains(rec.Body.String(), `Alpha`) || strings.Contains(rec.Body.String(), `"isError":true`) {
		t.Errorf("tools/call taxonomy_terms = %d %s", rec.Code, rec.Body)
	}
	call = fmt.Sprintf(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"taxonomy_resolve","arguments":{"site":%d,"vocab":%q,"locale":"en","names":["Alpha","Beta"]}}}`,
		e.site.ID, topics)
	if rec := mcp(call); rec.Code != 200 || !strings.Contains(rec.Body.String(), `ids`) || strings.Contains(rec.Body.String(), `"isError":true`) {
		t.Errorf("tools/call taxonomy_resolve = %d %s", rec.Code, rec.Body)
	}
}

func TestResolveAmbiguousWithinCall(t *testing.T) {
	e := newEnv(t)
	e.term(t, topics, "a", "A")
	e.term(t, topics, "b", "B")
	// Neither A › Go nor B › Go exists, but the call would create both: then "Go" names two terms.
	rec := e.api("POST", e.vocabPath(topics, "/resolve"), map[string]any{"locale": "en", "names": []string{"A/Go", "B/Go", "Go"}})
	wantCode(t, rec, 409, "taxonomy.ambiguous")
	for _, s := range []string{"A › Go", "B › Go"} {
		if !strings.Contains(rec.Body.String(), s) {
			t.Errorf("409 does not name %q: %s", s, rec.Body)
		}
	}
	if n := len(e.treeAPI(t, e.api, topics, "").Terms); n != 2 {
		t.Errorf("%d terms after an ambiguous resolve, want 2 (nothing created)", n)
	}

	// A name the call creates earlier is found by a later one, not created twice; the field holds it once.
	got := decode[resolveReply](t, e.api("POST", e.vocabPath(topics, "/resolve"), map[string]any{"locale": "en", "names": []string{"A/Go", "Go"}}), 200)
	if len(got.IDs) != 1 || len(got.Terms) != 1 || got.Terms[0].Doc != got.IDs[0] {
		t.Errorf("resolve = %+v, want the one term once", got)
	}
}

func TestResolveDedupes(t *testing.T) {
	e := newEnv(t)
	alpha := e.term(t, labels, "alpha", "Alpha")
	// A terms field holds unique ids: two names of one term give it once, at its first place.
	got := decode[resolveReply](t, e.api("POST", e.vocabPath(labels, "/resolve"), map[string]any{
		"locale": "en", "names": []string{"Alpha", "Beta", "alpha", "BETA"},
	}), 200)
	if len(got.IDs) != 2 || got.IDs[0] != alpha.DocID || len(got.Terms) != 2 || got.Terms[1].Doc != got.IDs[1] || got.Terms[1].Title != "Beta" {
		t.Errorf("resolve = %+v, want Alpha then Beta, once each", got)
	}
}

func TestResolveCreateFlag(t *testing.T) {
	e := newEnv(t)
	alpha := e.term(t, topics, "alpha", "Alpha")
	resolve := func(body map[string]any) *httptest.ResponseRecorder {
		return e.api("POST", e.vocabPath(topics, "/resolve"), body)
	}

	// create false (a field without x-openholm-terms.create): unknown names are refused, listed, and nothing is created.
	rec := resolve(map[string]any{"locale": "en", "names": []string{"Alpha", "Nope", "Alpha/Sub"}, "create": false})
	wantCode(t, rec, 422, "taxonomy.unknown")
	for _, s := range []string{"Nope", "Alpha/Sub", "/names/1", "/names/2"} {
		if !strings.Contains(rec.Body.String(), s) {
			t.Errorf("422 does not name %q: %s", s, rec.Body)
		}
	}
	if strings.Contains(rec.Body.String(), "/names/0") {
		t.Errorf("422 names the known Alpha: %s", rec.Body)
	}
	if n := len(e.treeAPI(t, e.api, topics, "").Terms); n != 1 {
		t.Errorf("%d terms after a refused resolve, want 1 (nothing created)", n)
	}
	// Known names resolve with create false.
	if r := decode[resolveReply](t, resolve(map[string]any{"names": []string{"alpha"}, "create": false}), 200); !slices.Equal(r.IDs, []string{alpha.DocID}) {
		t.Errorf("create false, known name = %+v", r)
	}

	// create true, as left out, creates the missing ones.
	r := decode[resolveReply](t, resolve(map[string]any{"names": []string{"Nope"}, "create": true}), 200)
	if len(r.Terms) != 1 || !r.Terms[0].Created {
		t.Errorf("create true = %+v", r)
	}
}

func TestResolveLimits(t *testing.T) {
	e := newEnv(t)
	resolve := func(names []string) *httptest.ResponseRecorder {
		return e.api("POST", e.vocabPath(topics, "/resolve"), map[string]any{"locale": "en", "names": names})
	}
	many := make([]string, 51)
	for i := range many {
		many[i] = fmt.Sprintf("T%d", i)
	}
	wantCode(t, resolve(many), 422, "invalid_names")
	wantCode(t, resolve([]string{strings.Repeat("A/", 10) + "B"}), 422, "invalid_names")
	wantCode(t, resolve([]string{strings.Repeat("x", 2001)}), 422, "invalid_names")
	if n := len(e.treeAPI(t, e.api, topics, "").Terms); n != 0 {
		t.Errorf("%d terms after refused resolves", n)
	}
	// Ten titles are allowed.
	decode[resolveReply](t, resolve([]string{strings.Repeat("A/", 9) + "B"}), 200)
}
