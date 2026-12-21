package forms_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/uptrace/bun"

	"openholm.com/core/app"
	"openholm.com/core/auth"
	"openholm.com/core/config"
	"openholm.com/core/module"
	"openholm.com/core/site"
	"openholm.com/core/themekit"
	"openholm.com/modules/blocks"
	"openholm.com/modules/content"
	"openholm.com/modules/forms"
	"openholm.com/modules/pages"
)

type env struct {
	app  *app.App
	db   *bun.DB
	site site.Site
	dir  string // the data directory
}

// dbCapture hands the app's database to the test.
type dbCapture struct{ db **bun.DB }

func (dbCapture) Info() module.Info { return module.Info{Name: "dbcapture", Version: "0.1.0"} }
func (d dbCapture) Register(r module.Registrar) error {
	*d.db = r.DB()
	return nil
}

// newEnv builds a real app with blocks, content, pages and forms, migrated, with one site "P" (default language en).
func newEnv(t *testing.T) env {
	t.Helper()
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	ctx := context.Background()
	b := blocks.New()
	c := content.New(b)
	var db *bun.DB
	dir := t.TempDir()
	cfg := config.Config{Addr: "127.0.0.1:0", DataDir: dir, AdminHost: "admin.localhost"}
	parts := []module.Module{b, c, pages.New(c), forms.New(c), dbCapture{&db}, themekit.Dir(filepath.Join("testdata", "themes", "plain"))}
	a, err := app.New(ctx, cfg, parts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	if err := a.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	s, err := a.Sites().Create(ctx, site.CreateInput{Name: "P", Host: "p.localhost", DefaultLocale: "en", Theme: "plain"})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.AddLocale(ctx, s.ID, "uk"); err != nil {
		t.Fatal(err)
	}
	s, err = a.Sites().ByID(ctx, s.ID)
	if err != nil {
		t.Fatal(err)
	}
	return env{app: a, db: db, site: s, dir: dir}
}

type caller func(method, path string, body any) *httptest.ResponseRecorder

func (e env) request(method, path string, body any, mut func(*http.Request)) *httptest.ResponseRecorder {
	raw, _ := json.Marshal(body)
	req := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(string(raw)))
	req.Host = "admin.localhost"
	req.Header.Set("X-Openholm", "1")
	req.Header.Set("Content-Type", "application/json")
	mut(req)
	rec := httptest.NewRecorder()
	e.app.Handler().ServeHTTP(rec, req)
	return rec
}

// user adds an account with the site role roleKey.
func (e env) user(t *testing.T, roleKey, tag string) auth.User {
	t.Helper()
	ctx := context.Background()
	users := auth.NewStore(e.db)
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
	if err := users.SetSiteRole(ctx, u.ID, e.site.ID, role); err != nil {
		t.Fatal(err)
	}
	return u
}

// adminAs signs in a new user with the site role roleKey and returns a caller of the admin API; paths are under /api/v1.
func (e env) adminAs(t *testing.T, roleKey string) caller {
	t.Helper()
	u := e.user(t, roleKey, "")
	session, err := auth.NewStore(e.db).NewSession(context.Background(), u.ID, "test", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	return func(method, path string, body any) *httptest.ResponseRecorder {
		return e.request(method, path, body, func(r *http.Request) { r.AddCookie(&http.Cookie{Name: "openholm_session", Value: session}) })
	}
}

// tokenAs is a caller with an access token of a new user with the site role roleKey.
func (e env) tokenAs(t *testing.T, roleKey string) caller {
	t.Helper()
	u := e.user(t, roleKey, "-token")
	_, secret, err := auth.NewStore(e.db).CreateAccessToken(context.Background(),
		auth.NewAccessToken{UserID: u.ID, Name: "agent", AllSites: true, MayPublish: true})
	if err != nil {
		t.Fatal(err)
	}
	return func(method, path string, body any) *httptest.ResponseRecorder {
		return e.request(method, path, body, func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+secret) })
	}
}

func (e env) path(suffix string) string {
	return fmt.Sprintf("/modules/forms/%d/forms%s", e.site.ID, suffix)
}

type problem struct {
	Code     string `json:"code"`
	Detail   string `json:"detail"`
	Messages int    `json:"messages"`
	Errors   []struct {
		Location string `json:"location"`
		Message  string `json:"message"`
	} `json:"errors"`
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

func wantProblem(t *testing.T, rec *httptest.ResponseRecorder, status int, code string) problem {
	t.Helper()
	p := decode[problem](t, rec, status)
	if p.Code != code {
		t.Fatalf("code = %q, want %q: %s", p.Code, code, rec.Body)
	}
	return p
}

type formOut struct {
	ID             int64                     `json:"id"`
	Name           string                    `json:"name"`
	Fields         []forms.Field             `json:"fields"`
	Texts          map[string]forms.FormText `json:"texts"`
	NotifyEmails   []string                  `json:"notifyEmails"`
	TelegramChatID string                    `json:"telegramChatId"`
	Version        string                    `json:"version"`
	LockedKeys     []string                  `json:"lockedKeys"`
	UsedOn         []forms.PageRef           `json:"usedOn"`
	Mail           bool                      `json:"mail"`
	Telegram       bool                      `json:"telegram"`
	Locales        []string                  `json:"locales"`
}

func (e env) create(t *testing.T, api caller, name, preset string) formOut {
	t.Helper()
	return decode[formOut](t, api("POST", e.path(""), map[string]any{"name": name, "preset": preset}), 201)
}

// save sends f as the body of an update of form f.ID at version.
func (e env) save(api caller, f formOut) *httptest.ResponseRecorder {
	return api("PUT", e.path(fmt.Sprintf("/%d", f.ID)), map[string]any{
		"name": f.Name, "fields": f.Fields, "texts": f.Texts, "notifyEmails": f.NotifyEmails,
		"telegramChatId": f.TelegramChatID, "version": f.Version,
	})
}

// message stores a message of form id holding the field keys, in folder.
func (e env) message(t *testing.T, formID int64, folder string, keys ...string) {
	t.Helper()
	var data []map[string]string
	for _, k := range keys {
		data = append(data, map[string]string{"key": k, "label": k, "type": "text", "value": "v"})
	}
	raw, _ := json.Marshal(data)
	if _, err := e.db.ExecContext(context.Background(),
		`INSERT INTO forms_submissions (site_id, form_id, folder, locale, page_path, data, created_at) VALUES (?, ?, ?, 'en', '/', ?, '2026-11-23T10:00:00Z')`,
		e.site.ID, formID, folder, string(raw)); err != nil {
		t.Fatal(err)
	}
}

func keysOf(fs []forms.Field) []string {
	var out []string
	for _, f := range fs {
		out = append(out, f.Key)
	}
	return out
}

func TestPresets(t *testing.T) {
	e := newEnv(t)
	admin := e.adminAs(t, "admin")

	contact := e.create(t, admin, "Contact me", "contact")
	if got := keysOf(contact.Fields); !slices.Equal(got, []string{"name", "email", "message"}) {
		t.Errorf("contact keys = %v", got)
	}
	types := func(f formOut) []string {
		var out []string
		for _, fl := range f.Fields {
			out = append(out, fl.Type)
		}
		return out
	}
	if got := types(contact); !slices.Equal(got, []string{"text", "email", "textarea"}) {
		t.Errorf("contact types = %v", got)
	}
	if l := contact.Fields[0].Texts; l["en"].Label != "Name" || l["uk"].Label != "Ім’я" {
		t.Errorf("name labels = %+v", l)
	}
	if tx := contact.Texts; tx["en"].Button != "Send" || tx["uk"].Button != "Надіслати" || tx["en"].Success != "Thanks! I’ll reply soon." || tx["uk"].Success != "Дякую! Скоро відповім." {
		t.Errorf("texts = %+v", tx)
	}
	if contact.ID == 0 || contact.Version == "" || len(contact.NotifyEmails) != 0 || contact.LockedKeys == nil || contact.UsedOn == nil {
		t.Errorf("created = %+v", contact)
	}

	order := e.create(t, admin, "Order", "order")
	if got := keysOf(order.Fields); !slices.Equal(got, []string{"name", "email", "budget", "deadline", "project"}) {
		t.Errorf("order keys = %v", got)
	}
	if got := types(order); !slices.Equal(got, []string{"text", "email", "select", "date", "textarea"}) {
		t.Errorf("order types = %v", got)
	}
	if o := order.Fields[2].Options; len(o) == 0 || o[0].Labels["en"] == "" || o[0].Labels["uk"] == "" {
		t.Errorf("budget options = %+v", o)
	}
	if l := order.Fields[2].Texts; l["en"].Label != "Budget" || l["uk"].Label != "Бюджет" {
		t.Errorf("budget labels = %+v", l)
	}

	blank := e.create(t, admin, "Blank", "blank")
	if len(blank.Fields) != 0 || blank.Texts["en"].Button != "Send" {
		t.Errorf("blank = %+v", blank)
	}

	// The site's contact address is prefilled.
	if _, err := e.db.ExecContext(context.Background(),
		`INSERT INTO core_settings (site_id, grp, value, updated_at) VALUES (?, 'contact', ?, '2026-11-23T10:00:00Z')`,
		e.site.ID, `{"email":"me@example.com"}`); err != nil {
		t.Fatal(err)
	}
	if f := e.create(t, admin, "With address", "contact"); !slices.Equal(f.NotifyEmails, []string{"me@example.com"}) {
		t.Errorf("notify emails = %v, want the contact address", f.NotifyEmails)
	}

	// Bad names and presets.
	if p := wantProblem(t, admin("POST", e.path(""), map[string]any{"name": " ", "preset": "blank"}), 422, "invalid_form"); len(p.Errors) != 1 || p.Errors[0].Location != "/name" {
		t.Errorf("empty name: %+v", p)
	}
	if p := wantProblem(t, admin("POST", e.path(""), map[string]any{"name": "Contact me", "preset": "blank"}), 422, "invalid_form"); len(p.Errors) != 1 || p.Errors[0].Location != "/name" {
		t.Errorf("name twice: %+v", p)
	}
	if rec := admin("POST", e.path(""), map[string]any{"name": "X", "preset": "nope"}); rec.Code != 400 {
		t.Errorf("unknown preset = %d, want 400", rec.Code)
	}
}

func TestFormCrud(t *testing.T) {
	e := newEnv(t)
	admin := e.adminAs(t, "admin")
	f := e.create(t, admin, "Contact", "contact")

	f.Name = "Say hello"
	f.Fields[2].Texts["en"] = forms.FieldText{Label: "Your message", Help: "Be kind"}
	f.NotifyEmails = []string{"a@example.com", "b@example.com"}
	f.TelegramChatID = "-1001"
	saved := decode[formOut](t, e.save(admin, f), 200)
	if saved.Version == f.Version || saved.Name != "Say hello" || saved.Fields[2].Texts["en"].Help != "Be kind" ||
		!slices.Equal(saved.NotifyEmails, f.NotifyEmails) || saved.TelegramChatID != "-1001" {
		t.Errorf("saved = %+v", saved)
	}
	got := decode[formOut](t, admin("GET", e.path(fmt.Sprintf("/%d", f.ID)), nil), 200)
	if got.Version != saved.Version || got.Mail || got.Telegram {
		t.Errorf("get = %+v", got)
	}

	// An invalid save is a 422 with the field; a duplicate name too; the stored form is unchanged.
	bad := saved
	bad.Fields = append(slices.Clone(saved.Fields), saved.Fields[0])
	p := wantProblem(t, e.save(admin, bad), 422, "invalid_form")
	if len(p.Errors) != 1 || p.Errors[0].Location != "/fields/3/key" {
		t.Errorf("duplicate key: %+v", p)
	}
	other := e.create(t, admin, "Other", "blank")
	other.Name = "Say hello"
	if p := wantProblem(t, e.save(admin, other), 422, "invalid_form"); len(p.Errors) != 1 || p.Errors[0].Location != "/name" {
		t.Errorf("duplicate name: %+v", p)
	}

	// List: both forms, by name, with counts and flags.
	list := decode[struct {
		Forms []struct {
			ID                       int64
			Name                     string
			Fields, Messages, Unread int
			FieldLabels              []string
			UsedOn                   []forms.PageRef
		}
		Mail, Telegram bool
	}](t, admin("GET", e.path(""), nil), 200)
	if len(list.Forms) != 2 || list.Forms[0].Name != "Other" || list.Forms[1].Name != "Say hello" || list.Forms[1].Fields != 3 || list.Mail || list.Telegram {
		t.Errorf("list = %+v", list)
	}

	// The Fields column: the default-language labels in the form's order.
	if want := []string{"Name", "E-mail", "Your message"}; !slices.Equal(list.Forms[1].FieldLabels, want) {
		t.Errorf("fieldLabels = %v, want %v", list.Forms[1].FieldLabels, want)
	}
	if list.Forms[0].FieldLabels == nil || len(list.Forms[0].FieldLabels) != 0 {
		t.Errorf("blank form fieldLabels = %#v, want []", list.Forms[0].FieldLabels)
	}

	// Unknown form.
	wantProblem(t, admin("GET", e.path("/9999"), nil), 404, "not_found")
	wantProblem(t, admin("DELETE", e.path("/9999"), nil), 404, "not_found")
}

func TestFormConflict(t *testing.T) {
	e := newEnv(t)
	admin := e.adminAs(t, "admin")
	f := e.create(t, admin, "Contact", "contact")

	first := f
	first.Name = "First"
	decode[formOut](t, e.save(admin, first), 200)

	second := f // still carries the version it read
	second.Name = "Second"
	wantProblem(t, e.save(admin, second), 409, "conflict")
	if got := decode[formOut](t, admin("GET", e.path(fmt.Sprintf("/%d", f.ID)), nil), 200); got.Name != "First" {
		t.Errorf("name = %q after a refused save, want First", got.Name)
	}

	// Two saves in a row, each with the fresh version, both pass.
	cur := decode[formOut](t, admin("GET", e.path(fmt.Sprintf("/%d", f.ID)), nil), 200)
	cur.Name = "Third"
	cur = decode[formOut](t, e.save(admin, cur), 200)
	cur.Name = "Fourth"
	decode[formOut](t, e.save(admin, cur), 200)
}

func TestKeyLockedAfterMessageAPI(t *testing.T) {
	e := newEnv(t)
	admin := e.adminAs(t, "admin")
	f := e.create(t, admin, "Order", "order")
	e.message(t, f.ID, "inbox", "name", "budget")

	got := decode[formOut](t, admin("GET", e.path(fmt.Sprintf("/%d", f.ID)), nil), 200)
	if !slices.Equal(got.LockedKeys, []string{"budget", "name"}) {
		t.Fatalf("lockedKeys = %v", got.LockedKeys)
	}

	// Renaming budget refuses, at that field.
	renamed := got
	renamed.Fields = slices.Clone(got.Fields)
	renamed.Fields[2].PrevKey, renamed.Fields[2].Key = "budget", "cost"
	p := wantProblem(t, e.save(admin, renamed), 422, "invalid_form")
	if len(p.Errors) != 1 || p.Errors[0].Location != "/fields/2/key" {
		t.Errorf("rename: %+v", p)
	}

	// A new label is fine, and so is removing the field.
	relabeled := got
	relabeled.Fields = slices.Clone(got.Fields)
	relabeled.Fields[2].PrevKey = "budget"
	relabeled.Fields[2].Texts = map[string]forms.FieldText{"en": {Label: "How much?"}}
	relabeled = decode[formOut](t, e.save(admin, relabeled), 200)
	if relabeled.Fields[2].Texts["en"].Label != "How much?" || relabeled.Fields[2].PrevKey != "" {
		t.Errorf("relabeled = %+v", relabeled.Fields[2])
	}
	relabeled.Fields = slices.Delete(slices.Clone(relabeled.Fields), 2, 3)
	decode[formOut](t, e.save(admin, relabeled), 200)

	// Messages in Spam lock keys too.
	g := e.create(t, admin, "Contact", "contact")
	e.message(t, g.ID, "spam", "email")
	if got := decode[formOut](t, admin("GET", e.path(fmt.Sprintf("/%d", g.ID)), nil), 200); !slices.Equal(got.LockedKeys, []string{"email"}) {
		t.Errorf("spam lockedKeys = %v", got.LockedKeys)
	}
}

func TestDeleteWithMessages(t *testing.T) {
	e := newEnv(t)
	admin := e.adminAs(t, "admin")
	f := e.create(t, admin, "Contact", "contact")
	e.message(t, f.ID, "inbox", "name")
	e.message(t, f.ID, "inbox", "name")
	e.message(t, f.ID, "spam", "name")

	p := wantProblem(t, admin("DELETE", e.path(fmt.Sprintf("/%d", f.ID)), nil), 409, "has_messages")
	if p.Messages != 2 {
		t.Errorf("messages = %d, want 2 (the Inbox only): %+v", p.Messages, p)
	}
	list := decode[struct {
		Forms []struct{ Messages, Unread int }
	}](t, admin("GET", e.path(""), nil), 200)
	if len(list.Forms) != 1 || list.Forms[0].Messages != 2 || list.Forms[0].Unread != 2 {
		t.Errorf("list = %+v", list)
	}

	// With the Inbox empty, only Spam is left: the form goes, and its Spam with it.
	if _, err := e.db.ExecContext(context.Background(), `DELETE FROM forms_submissions WHERE folder = 'inbox'`); err != nil {
		t.Fatal(err)
	}
	out := decode[struct{ UsedOn []forms.PageRef }](t, admin("DELETE", e.path(fmt.Sprintf("/%d", f.ID)), nil), 200)
	if out.UsedOn == nil || len(out.UsedOn) != 0 {
		t.Errorf("usedOn = %+v, want []", out.UsedOn)
	}
	var n int
	if err := e.db.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM forms_submissions`).Scan(&n); err != nil || n != 0 {
		t.Errorf("submissions left = %d (%v)", n, err)
	}
	wantProblem(t, admin("GET", e.path(fmt.Sprintf("/%d", f.ID)), nil), 404, "not_found")
}

// pageWith publishes a page of slug whose live blocks hold a form block for formID.
func (e env) pageWith(t *testing.T, locale, slug, title string, formID int64) string {
	t.Helper()
	ctx := context.Background()
	id := fmt.Sprintf("entry-%s-%s", locale, slug)
	blocksJSON := fmt.Sprintf(`[{"id":"b1","type":"paragraph","data":{}},{"id":"b2","type":"form","data":{"form":%d}}]`, formID)
	fields := fmt.Sprintf(`{"title":%q}`, title)
	if _, err := e.db.ExecContext(ctx,
		`INSERT INTO content_entries (id, site_id, type, locale, slug, status, fields, blocks, created_at, updated_at, doc_id,
		   published_slug, published_fields, published_blocks)
		 VALUES (?, ?, 'pages.page', ?, ?, 'published', ?, ?, '2026-11-23T10:00:00Z', '2026-11-23T10:00:00Z', ?, ?, ?, ?)`,
		id, e.site.ID, locale, slug, fields, blocksJSON, id, slug, fields, blocksJSON); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestUsedOn(t *testing.T) {
	e := newEnv(t)
	admin := e.adminAs(t, "admin")
	f := e.create(t, admin, "Contact", "contact")
	g := e.create(t, admin, "Order", "order")

	home := e.pageWith(t, "en", "home", "Home", f.ID)
	e.pageWith(t, "uk", "home", "Дім", f.ID)
	e.pageWith(t, "en", "shop", "Shop", g.ID)
	// A draft-only page does not count: it has no live copy.
	if _, err := e.db.ExecContext(context.Background(),
		`INSERT INTO content_entries (id, site_id, type, locale, slug, status, fields, blocks, created_at, updated_at, doc_id)
		 VALUES ('d1', ?, 'pages.page', 'en', 'draft', 'draft', '{"title":"Draft"}', ?, '2026-11-23T10:00:00Z', '2026-11-23T10:00:00Z', 'd1')`,
		e.site.ID, fmt.Sprintf(`[{"id":"b2","type":"form","data":{"form":%d}}]`, f.ID)); err != nil {
		t.Fatal(err)
	}

	got := decode[formOut](t, admin("GET", e.path(fmt.Sprintf("/%d", f.ID)), nil), 200)
	if len(got.UsedOn) != 2 || got.UsedOn[0] != (forms.PageRef{ID: home, Type: "pages.page", Locale: "en", Slug: "home", Title: "Home"}) || got.UsedOn[1].Title != "Дім" {
		t.Errorf("usedOn = %+v", got.UsedOn)
	}
	list := decode[struct {
		Forms []struct {
			Name   string
			UsedOn []forms.PageRef
		}
	}](t, admin("GET", e.path(""), nil), 200)
	if len(list.Forms) != 2 || list.Forms[0].Name != "Contact" || len(list.Forms[0].UsedOn) != 2 || list.Forms[1].Name != "Order" || len(list.Forms[1].UsedOn) != 1 {
		t.Errorf("list = %+v", list)
	}

	// Deleting a form on pages works and names the pages.
	out := decode[struct{ UsedOn []forms.PageRef }](t, admin("DELETE", e.path(fmt.Sprintf("/%d", g.ID)), nil), 200)
	if len(out.UsedOn) != 1 || out.UsedOn[0].Slug != "shop" {
		t.Errorf("delete usedOn = %+v", out.UsedOn)
	}
}

func TestFormsOpsPerms(t *testing.T) {
	e := newEnv(t)
	admin := e.adminAs(t, "admin")
	f := e.create(t, admin, "Contact", "contact")
	one := fmt.Sprintf("/%d", f.ID)

	ops := []struct {
		method, path string
		body         any
	}{
		{"GET", "", nil},
		{"GET", one, nil},
		{"POST", "", map[string]any{"name": "X", "preset": "blank"}},
		{"PUT", one, map[string]any{"name": "X", "version": f.Version}},
		{"DELETE", one, nil},
	}
	editor := e.adminAs(t, "editor")
	for _, op := range ops {
		if rec := editor(op.method, e.path(op.path), op.body); rec.Code != 403 {
			t.Errorf("editor %s %s = %d, want 403: %s", op.method, op.path, rec.Code, rec.Body)
		}
	}

	// A token without the settings grant calls none of them, whatever its user may do (TestFormsTokenClasses covers the grant).
	token := e.tokenAs(t, "admin")
	for _, op := range ops {
		wantProblem(t, token(op.method, e.path(op.path), op.body), 403, "token_forbidden")
	}

	// Nothing changed.
	if got := decode[formOut](t, admin("GET", e.path(one), nil), 200); got.Name != "Contact" {
		t.Errorf("form = %+v", got)
	}
}

func TestMenuAndPermissions(t *testing.T) {
	e := newEnv(t)
	admin := e.adminAs(t, "admin")
	rec := admin("GET", fmt.Sprintf("/sites/%d/manifest", e.site.ID), nil)
	if rec.Code != 200 {
		t.Fatalf("manifest = %d %s", rec.Code, rec.Body)
	}
	body := rec.Body.String()
	for _, want := range []string{`"id":"inbox"`, `"/inbox"`, `"id":"forms"`, `"/forms"`} {
		if !strings.Contains(body, want) {
			t.Errorf("manifest lacks %s", want)
		}
	}
}

// forms-get names the site's languages, the default first, so the editor needs no access to the language settings.
func TestFormsGetLocales(t *testing.T) {
	e := newEnv(t)
	admin := e.adminAs(t, "admin")
	f := e.create(t, admin, "Contact", "contact")
	if !slices.Equal(f.Locales, []string{"en", "uk"}) {
		t.Errorf("created locales = %v", f.Locales)
	}
	got := decode[formOut](t, admin("GET", e.path(fmt.Sprintf("/%d", f.ID)), nil), 200)
	if !slices.Equal(got.Locales, []string{"en", "uk"}) {
		t.Errorf("get locales = %v", got.Locales)
	}
	saved := decode[formOut](t, e.save(admin, got), 200)
	if !slices.Equal(saved.Locales, []string{"en", "uk"}) {
		t.Errorf("saved locales = %v", saved.Locales)
	}
}

// forms-names: any member of the site reads the names; no token does; another site's names are not reachable.
func TestFormsNames(t *testing.T) {
	e := newEnv(t)
	admin := e.adminAs(t, "admin")
	e.create(t, admin, "Zeta", "blank")
	b := e.create(t, admin, "Alpha", "contact")
	path := fmt.Sprintf("/modules/forms/%d/names", e.site.ID)
	type row struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	}

	// A page editor holds no forms permission: the form list refuses, the names answer.
	editor := e.adminAs(t, "editor")
	if rec := editor("GET", e.path(""), nil); rec.Code != 403 {
		t.Fatalf("editor list = %d, want 403", rec.Code)
	}
	for name, call := range map[string]caller{"admin": admin, "editor": editor} {
		got := decode[[]row](t, call("GET", path, nil), 200)
		if len(got) != 2 || got[0].Name != "Alpha" || got[0].ID != b.ID || got[1].Name != "Zeta" {
			t.Errorf("%s names = %+v", name, got)
		}
	}

	wantProblem(t, e.tokenAs(t, "admin")("GET", path, nil), 403, "token_forbidden")

	// A member of site P only cannot read site Q's names; a member of both sees each site's own.
	q, both := e.other(t)
	qPath := fmt.Sprintf("/modules/forms/%d/names", q.ID)
	if rec := editor("GET", qPath, nil); rec.Code != 403 && rec.Code != 404 {
		t.Errorf("foreign site = %d, want 403 or 404: %s", rec.Code, rec.Body)
	}
	if got := decode[[]row](t, both("GET", qPath, nil), 200); len(got) != 0 {
		t.Errorf("site Q names = %+v", got)
	}
	if got := decode[[]row](t, both("GET", path, nil), 200); len(got) != 2 {
		t.Errorf("site P names = %+v", got)
	}
}

// settingsTokenAs is a caller with an access token that may change settings, of a new user with the site role roleKey.
func (e env) settingsTokenAs(t *testing.T, roleKey string) caller {
	t.Helper()
	u := e.user(t, roleKey, "-settings-token")
	_, secret, err := auth.NewStore(e.db).CreateAccessToken(context.Background(),
		auth.NewAccessToken{UserID: u.ID, Name: "settings agent", AllSites: true, MaySettings: true})
	if err != nil {
		t.Fatal(err)
	}
	return func(method, path string, body any) *httptest.ResponseRecorder {
		return e.request(method, path, body, func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+secret) })
	}
}

func (e env) siteBase(suffix string) string {
	return fmt.Sprintf("/modules/forms/%d%s", e.site.ID, suffix)
}

func TestFormsTokenClasses(t *testing.T) {
	e := newEnv(t)
	admin := e.adminAs(t, "admin")
	f := e.create(t, admin, "Contact", "contact")
	one := fmt.Sprintf("/%d", f.ID)
	plain := e.tokenAs(t, "admin")
	granted := e.settingsTokenAs(t, "admin")

	const noGrant = "this token may not change settings"
	const never = "API tokens cannot call this operation"

	settings := []struct {
		op, method, path string
		body             any
	}{
		{"forms-list", "GET", e.path(""), nil},
		{"forms-get", "GET", e.path(one), nil},
		{"forms-create", "POST", e.path(""), map[string]any{"name": "Order", "preset": "order"}},
		{"forms-update", "PUT", e.path(one), map[string]any{"name": "Contact", "version": f.Version}},
	}
	for _, op := range settings {
		if p := wantProblem(t, plain(op.method, op.path, op.body), 403, "token_forbidden"); p.Detail != noGrant {
			t.Errorf("%s without the grant: detail %q, want %q", op.op, p.Detail, noGrant)
		}
	}
	// With the grant they run (forms-update keeps the stored notify values: the guard is tested apart).
	for _, op := range settings {
		body := op.body
		if op.op == "forms-update" {
			body = map[string]any{"name": "Contact", "notifyEmails": f.NotifyEmails, "telegramChatId": f.TelegramChatID, "version": f.Version}
		}
		if rec := granted(op.method, op.path, body); rec.Code != 200 && rec.Code != 201 {
			t.Errorf("%s with the grant = %d: %s", op.op, rec.Code, rec.Body)
		}
	}

	neverOps := []struct {
		op, method, path string
		body             any
	}{
		{"forms-delete", "DELETE", e.path(one), nil},
		{"forms-test", "POST", e.path(one + "/test"), nil},
		{"forms-names", "GET", e.siteBase("/names"), nil},
		{"forms-messages", "GET", e.siteBase("/messages"), nil},
		{"forms-message", "GET", e.siteBase("/messages/1"), nil},
		{"forms-message-put", "PATCH", e.siteBase("/messages/1"), map[string]any{}},
		{"forms-message-delete", "DELETE", e.siteBase("/messages/1"), nil},
		{"forms-folders", "GET", e.siteBase("/folders"), nil},
		{"forms-delivery-retry", "POST", e.siteBase("/messages/1/deliveries/email/retry"), nil},
	}
	for _, op := range neverOps {
		for name, tok := range map[string]caller{"plain": plain, "granted": granted} {
			if p := wantProblem(t, tok(op.method, op.path, op.body), 403, "token_forbidden"); p.Detail != never {
				t.Errorf("%s with the %s token: detail %q, want %q", op.op, name, p.Detail, never)
			}
		}
	}
	// forms-submissions is not an operation of this module's API: the Inbox lists messages through forms-messages.
	if got := decode[formOut](t, admin("GET", e.path(one), nil), 200); got.Name != "Contact" {
		t.Errorf("form = %+v", got)
	}
}

func TestTokenCannotChangeNotify(t *testing.T) {
	e := newEnv(t)
	admin := e.adminAs(t, "admin")
	granted := e.settingsTokenAs(t, "admin")
	f := e.create(t, admin, "Contact", "contact")
	f.NotifyEmails, f.TelegramChatID = []string{"a@example.test", "b@example.test"}, "@desk"
	f = decode[formOut](t, e.save(admin, f), 200)

	send := func(call caller, g formOut) *httptest.ResponseRecorder { return e.save(call, g) }
	detailNames := func(rec *httptest.ResponseRecorder, field string) {
		t.Helper()
		if p := wantProblem(t, rec, 403, "token_forbidden"); !strings.Contains(p.Detail, field) {
			t.Errorf("detail %q does not name %s", p.Detail, field)
		}
	}

	// A changed list, a longer one, a shorter one and an emptied one are refused.
	for _, emails := range map[string][]string{
		"replaced": {"x@example.test", "b@example.test"},
		"added":    {"a@example.test", "b@example.test", "c@example.test"},
		"removed":  {"a@example.test"},
		"emptied":  {},
		"case":     {"A@example.test", "b@example.test"},
	} {
		g := f
		g.NotifyEmails = emails
		detailNames(send(granted, g), "notifyEmails")
	}
	// A changed chat id is refused (an empty one is an omission, which keeps the stored one).
	for _, chat := range []string{"@other", "12345"} {
		g := f
		g.TelegramChatID = chat
		detailNames(send(granted, g), "telegramChatId")
	}
	// Nothing was saved by the refusals.
	if got := decode[formOut](t, admin("GET", e.path(fmt.Sprintf("/%d", f.ID)), nil), 200); got.Version != f.Version ||
		!slices.Equal(got.NotifyEmails, f.NotifyEmails) || got.TelegramChatID != "@desk" {
		t.Fatalf("form changed by refused saves: %+v", got)
	}

	// The stored values again pass: reordered, and the chat id with surrounding spaces; other fields change freely.
	g := f
	g.NotifyEmails, g.TelegramChatID, g.Name = []string{"b@example.test", "a@example.test"}, " @desk ", "Contact us"
	g = decode[formOut](t, send(granted, g), 200)
	if g.Name != "Contact us" || g.TelegramChatID != "@desk" {
		t.Errorf("saved = %+v", g)
	}

	// A person in the admin changes them.
	h := g
	h.NotifyEmails, h.TelegramChatID = []string{"new@example.test"}, "@news"
	h = decode[formOut](t, send(admin, h), 200)
	if !slices.Equal(h.NotifyEmails, []string{"new@example.test"}) || h.TelegramChatID != "@news" {
		t.Errorf("session save = %+v", h)
	}
}

func TestTokenCreatedFormHasNoRecipients(t *testing.T) {
	e := newEnv(t)
	admin := e.adminAs(t, "admin")
	granted := e.settingsTokenAs(t, "admin")
	if _, err := e.db.ExecContext(context.Background(),
		`INSERT INTO core_settings (site_id, grp, value, updated_at) VALUES (?, 'contact', ?, '2026-11-23T10:00:00Z')`,
		e.site.ID, `{"email":"me@example.com"}`); err != nil {
		t.Fatal(err)
	}
	// A token may rewrite contact.email, so it must not choose recipients through the default.
	f := decode[formOut](t, granted("POST", e.path(""), map[string]any{"name": "By agent", "preset": "contact"}), 201)
	if len(f.NotifyEmails) != 0 || f.TelegramChatID != "" {
		t.Errorf("token-created form notifies %v / %q, want nobody", f.NotifyEmails, f.TelegramChatID)
	}
	if g := e.create(t, admin, "By person", "contact"); !slices.Equal(g.NotifyEmails, []string{"me@example.com"}) {
		t.Errorf("session-created form notifies %v, want the contact address", g.NotifyEmails)
	}
}

func TestTokenOmittedNotifyKeepsStored(t *testing.T) {
	e := newEnv(t)
	admin := e.adminAs(t, "admin")
	granted := e.settingsTokenAs(t, "admin")
	f := e.create(t, admin, "Contact", "contact")
	f.NotifyEmails, f.TelegramChatID = []string{"a@example.test"}, "@desk"
	f = decode[formOut](t, e.save(admin, f), 200)
	one := e.path(fmt.Sprintf("/%d", f.ID))

	// A token leaving both out keeps them.
	got := decode[formOut](t, granted("PUT", one, map[string]any{"name": "Renamed", "version": f.Version}), 200)
	if got.Name != "Renamed" || !slices.Equal(got.NotifyEmails, []string{"a@example.test"}) || got.TelegramChatID != "@desk" {
		t.Fatalf("after omitted save: %+v", got)
	}
	// An explicit null and an explicit empty chat id keep too (nothing to tell them from an omission).
	got = decode[formOut](t, granted("PUT", one, map[string]any{"name": "Renamed", "notifyEmails": nil, "telegramChatId": "", "version": got.Version}), 200)
	if !slices.Equal(got.NotifyEmails, []string{"a@example.test"}) || got.TelegramChatID != "@desk" {
		t.Fatalf("after null save: %+v", got)
	}
	// A present value that differs is refused; so is an explicit empty list.
	wantProblem(t, granted("PUT", one, map[string]any{"name": "X", "notifyEmails": []string{"x@example.test"}, "version": got.Version}), 403, "token_forbidden")
	wantProblem(t, granted("PUT", one, map[string]any{"name": "X", "notifyEmails": []string{}, "version": got.Version}), 403, "token_forbidden")
	wantProblem(t, granted("PUT", one, map[string]any{"name": "X", "telegramChatId": "@other", "version": got.Version}), 403, "token_forbidden")
	// A session leaving them out still clears them.
	got = decode[formOut](t, admin("PUT", one, map[string]any{"name": "Renamed", "version": got.Version}), 200)
	if len(got.NotifyEmails) != 0 || got.TelegramChatID != "" {
		t.Errorf("session omission kept %v / %q", got.NotifyEmails, got.TelegramChatID)
	}
}
