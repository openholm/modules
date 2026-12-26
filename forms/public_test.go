package forms_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/uptrace/bun"

	"openholm.com/core/app"
	"openholm.com/core/auth"
	"openholm.com/core/config"
	"openholm.com/core/events"
	"openholm.com/core/module"
	"openholm.com/core/preview"
	"openholm.com/core/secrets"
	"openholm.com/core/site"
	"openholm.com/core/themekit"
	"openholm.com/modules/blocks"
	"openholm.com/modules/content"
	"openholm.com/modules/forms"
	"openholm.com/modules/pages"
)

// pubEnv is a real app serving pages with a contact form on site "P" (en, uk): /contacts and /uk/kontakty hold it,
// /about does not.
type pubEnv struct {
	app    *app.App
	mod    *forms.Module
	db     *bun.DB
	c      *content.Module
	store  *forms.Store
	site   site.Site
	key    []byte
	form   forms.Form
	by     int64 // the person the forms are saved by
	mu     *sync.Mutex
	events *[]events.Event
}

// eventCapture hands the forms events to the test.
type eventCapture struct {
	mu  *sync.Mutex
	got *[]events.Event
}

func (eventCapture) Info() module.Info { return module.Info{Name: "eventcapture", Version: "0.1.0"} }
func (c eventCapture) Register(r module.Registrar) error {
	r.Subscribe("forms.*", 0, func(_ context.Context, e events.Event) {
		c.mu.Lock()
		defer c.mu.Unlock()
		*c.got = append(*c.got, e)
	})
	return nil
}

func ptr[T any](v T) *T { return &v }

// contactForm is the form of the tests: name (required), email (required), topic (select), extras (checkbox),
// message (required textarea, at most 200 characters). The uk label of name is empty.
func contactForm(siteID int64) forms.Form {
	opt := func(id, en, uk string) forms.Option {
		return forms.Option{ID: id, Labels: map[string]string{"en": en, "uk": uk}}
	}
	txt := func(en, uk string) map[string]forms.FieldText {
		return map[string]forms.FieldText{"en": {Label: en}, "uk": {Label: uk}}
	}
	return forms.Form{
		SiteID: siteID, Name: "Contact",
		Fields: []forms.Field{
			{Key: "name", Type: forms.TypeText, Required: true, Texts: map[string]forms.FieldText{"en": {Label: "Name", Help: "How should I call you?"}}},
			{Key: "email", Type: forms.TypeEmail, Required: true, Texts: txt("E-mail", "Пошта")},
			{Key: "topic", Type: forms.TypeSelect, Options: []forms.Option{opt("a", "Support", "Підтримка"), opt("b", "Sales", "Продаж")}, Texts: txt("Topic", "Тема")},
			{Key: "extras", Type: forms.TypeCheckbox, Options: []forms.Option{opt("x", "X ray", "Ікс"), opt("y", "Yankee", "Ігрек")}, Texts: txt("Extras", "Додатково")},
			{Key: "message", Type: forms.TypeTextarea, Required: true, MaxLength: ptr(200), Texts: txt("Message", "Повідомлення")},
		},
		Texts: map[string]forms.FormText{
			"en": {Button: "Send it", Success: "Thanks, got it."},
			"uk": {Button: "Відправити", Success: "Дякую, отримав."},
		},
	}
}

func formBlock(id int64) blocks.Block {
	return blocks.Block{Type: "form", Data: json.RawMessage(fmt.Sprintf(`{"form":%d}`, id))}
}

func newPubEnv(t *testing.T) pubEnv { return newPubEnvIn(t, t.TempDir()) }

// newPubEnvIn is newPubEnv on the data dir dir, where a test may have put files first.
func newPubEnvIn(t *testing.T, dir string) pubEnv {
	t.Helper()
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	ctx := context.Background()
	b := blocks.New()
	c := content.New(b)
	var db *bun.DB
	mu, got := &sync.Mutex{}, &[]events.Event{}
	cfg := config.Config{Addr: "127.0.0.1:0", DataDir: dir, AdminHost: "admin.localhost"}
	fm := forms.New(c)
	parts := []module.Module{b, c, pages.New(c), fm, dbCapture{&db}, eventCapture{mu, got},
		themekit.Dir(filepath.Join("testdata", "themes", "plain")), themekit.Dir(filepath.Join("testdata", "themes", "wordy"))}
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
	if s, err = a.Sites().ByID(ctx, s.ID); err != nil {
		t.Fatal(err)
	}
	// The module reads its key from the database on first use; this is the same row (made here when nobody did).
	key, err := secrets.Get(ctx, db, "forms.key", filepath.Join(dir, "forms.key"), secrets.NewKey)
	if err != nil || len(key) != 32 {
		t.Fatalf("forms.key = %d bytes, %v", len(key), err)
	}
	st := forms.NewStore(db)
	e := pubEnv{app: a, mod: fm, db: db, c: c, store: st, site: s, key: key, mu: mu, events: got}
	e.by = e.userID(t)
	f, err := st.Create(ctx, contactForm(s.ID), e.by)
	if err != nil {
		t.Fatal(err)
	}
	e.form = f
	e.put(t, s.ID, "en", "contacts", formBlock(f.ID))
	e.put(t, s.ID, "uk", "kontakty", formBlock(f.ID))
	e.put(t, s.ID, "en", "about")
	return e
}

// userID adds a person the forms are made by.
func (e pubEnv) userID(t *testing.T) int64 {
	t.Helper()
	u, err := auth.NewStore(e.db).CreateUser(context.Background(), "ed@example.test", "Ed", "correct horse battery staple", false)
	if err != nil {
		t.Fatal(err)
	}
	return u.ID
}

func (e pubEnv) put(t *testing.T, siteID int64, locale, slug string, bs ...blocks.Block) {
	t.Helper()
	if _, err := e.c.Put(context.Background(), content.PutInput{
		SiteID: siteID, Type: "pages.page", Locale: locale, Slug: slug, Status: content.StatusPublished,
		Fields: json.RawMessage(`{"title":"` + slug + `"}`), Blocks: bs,
	}); err != nil {
		t.Fatal(err)
	}
}

func (e pubEnv) get(path string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Host = e.site.Host
	rec := httptest.NewRecorder()
	e.app.Handler().ServeHTTP(rec, req)
	return rec
}

// post sends v to the form id from address ip.
func (e pubEnv) post(id int64, v url.Values, ip string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/_forms/%d", id), strings.NewReader(v.Encode()))
	req.Host = e.site.Host
	req.RemoteAddr = ip + ":40000"
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	e.app.Handler().ServeHTTP(rec, req)
	return rec
}

// token is a token of form id issued age ago.
func (e pubEnv) token(id int64, age time.Duration) string {
	return forms.Issue(e.key, id, time.Now().Add(-age))
}

// valid is a correct submission of the contact form from page.
func (e pubEnv) valid(page string) url.Values {
	return url.Values{
		"_token": {e.token(e.form.ID, time.Minute)}, "_page": {page}, "website": {""},
		"name": {"Ann"}, "email": {"ann@example.com"}, "topic": {"a"}, "extras": {"x", "y"}, "message": {"Hello"},
	}
}

type row struct {
	ID                                 int64
	Folder, Reason, Locale, Page, Data string
}

func (e pubEnv) rows(t *testing.T) []row {
	t.Helper()
	rs, err := e.db.QueryContext(context.Background(),
		`SELECT id, folder, spam_reason, locale, page_path, data FROM forms_submissions ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rs.Close()
	var out []row
	for rs.Next() {
		var r row
		if err := rs.Scan(&r.ID, &r.Folder, &r.Reason, &r.Locale, &r.Page, &r.Data); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

func (e pubEnv) submitted() []events.Event { return e.named(forms.EventSubmitted) }

// named are the events called name so far.
func (e pubEnv) named(name string) []events.Event {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(*e.events), func(ev events.Event) bool { return ev.Name != name })
}

// inboxChanged is how many times the Inbox of the site was said to have changed since the last call.
func (e pubEnv) inboxChanged(t *testing.T) int {
	t.Helper()
	got := e.named(forms.EventChanged)
	for _, ev := range got {
		if ev != (events.Event{Name: forms.EventChanged, SiteID: e.site.ID}) {
			t.Errorf("event = %+v, want the site alone", ev)
		}
	}
	e.mu.Lock()
	*e.events = nil
	e.mu.Unlock()
	return len(got)
}

var tokenRe = regexp.MustCompile(`name="_token" value="([^"]+)"`)

func tokenOf(t *testing.T, body string) string {
	t.Helper()
	m := tokenRe.FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("no token in %s", body)
	}
	return m[1]
}

func wantIn(t *testing.T, body string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(body, p) {
			t.Errorf("body lacks %q:\n%s", p, body)
		}
	}
}

func TestFormPageNotCached(t *testing.T) {
	e := newPubEnv(t)
	first := e.get("/contacts")
	if first.Code != http.StatusOK || first.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("form page = %d %q", first.Code, first.Header().Get("Cache-Control"))
	}
	wantIn(t, first.Body.String(), fmt.Sprintf(`<form class="form" id="form-%d" method="post" action="/_forms/%d#form-%d"`, e.form.ID, e.form.ID, e.form.ID),
		`name="_page" value="/contacts"`, "Send it")
	// A change nobody announces still shows: the page is rendered again, with a fresh token.
	f := e.form
	f.Texts = map[string]forms.FormText{"en": {Button: "Go"}}
	if _, err := e.store.Update(context.Background(), f, f.UpdatedAt, e.by); err != nil {
		t.Fatal(err)
	}
	second := e.get("/contacts")
	if !strings.Contains(second.Body.String(), ">Go</button>") || tokenOf(t, second.Body.String()) == tokenOf(t, first.Body.String()) {
		t.Errorf("second render is not fresh:\n%s", second.Body)
	}

	// A page without the form is cached as before.
	about := e.get("/about")
	if about.Header().Get("Cache-Control") != "no-cache" || about.Header().Get("ETag") == "" {
		t.Fatalf("about = %q %q", about.Header().Get("Cache-Control"), about.Header().Get("ETag"))
	}
	if _, err := e.db.Exec(`UPDATE content_entries SET published_fields = '{"title":"Changed"}' WHERE published_slug = 'about'`); err != nil {
		t.Fatal(err)
	}
	if body := e.get("/about").Body.String(); strings.Contains(body, "Changed") {
		t.Error("the page without a form was not served from the cache")
	}
}

// introForm defines an "intro" block as the sections module does: a block of another module that shows the form.
func (e pubEnv) introForm(t *testing.T) {
	t.Helper()
	if err := e.c.Blocks().Define(blocks.Def{
		Type: "intro", Schema: []byte(`{"type":"object"}`),
		Prepare: func(ctx context.Context, data map[string]any) (map[string]any, error) {
			id, _ := data["form"].(float64)
			v, err := e.mod.BlockView(ctx, int64(id))
			data["form"] = v
			return data, err
		},
	}); err != nil {
		t.Fatal(err)
	}
}

// A form inside an intro block is shown, sent and answered as one in a form block.
func TestSubmitIntroForm(t *testing.T) {
	e := newPubEnv(t)
	e.introForm(t)
	e.put(t, e.site.ID, "en", "ask", blocks.Block{Type: "intro", Data: json.RawMessage(fmt.Sprintf(`{"title":"T","form":%d}`, e.form.ID))})
	page := e.get("/ask")
	if page.Code != http.StatusOK || page.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("intro page = %d %q", page.Code, page.Header().Get("Cache-Control"))
	}
	wantIn(t, page.Body.String(), `name="_page" value="/ask"`, "Send it")

	rec := e.post(e.form.ID, e.valid("/ask"), "192.0.2.1")
	if want := fmt.Sprintf("/ask?sent=%d#form-%d", e.form.ID, e.form.ID); rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != want {
		t.Fatalf("POST = %d %q, want 303 %q: %s", rec.Code, rec.Header().Get("Location"), want, rec.Body)
	}
	if rows := e.rows(t); len(rows) != 1 || rows[0].Folder != "inbox" || rows[0].Page != "/ask" {
		t.Fatalf("rows = %+v", rows)
	}
	wantIn(t, e.get(fmt.Sprintf("/ask?sent=%d", e.form.ID)).Body.String(), "Thanks, got it.")

	bad := e.valid("/ask")
	bad.Set("email", "nope")
	if rec := e.post(e.form.ID, bad, "192.0.2.2"); rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), `aria-invalid="true"`) {
		t.Errorf("bad POST = %d: %s", rec.Code, rec.Body)
	}
}

// BlockView is the form block's view: a form that is gone, and the module off.
func TestBlockViewStates(t *testing.T) {
	e := newPubEnv(t)
	ctx := site.WithLocale(site.WithSite(context.Background(), e.site), "en")
	status := func(id int64) any {
		t.Helper()
		v, err := e.mod.BlockView(ctx, id)
		if err != nil || v.Type != "form" {
			t.Fatalf("view = %+v, %v", v, err)
		}
		return v.Data["status"]
	}
	if got := status(e.form.ID); got != "form" {
		t.Errorf("status = %v, want form", got)
	}
	if got := status(e.form.ID + 999); got != "deleted" {
		t.Errorf("status of a form that is gone = %v, want deleted", got)
	}
	if err := e.app.SetModule(ctx, e.site.ID, "forms", false, 0); err != nil {
		t.Fatal(err)
	}
	if got := status(e.form.ID); got != "off" {
		t.Errorf("status with the module off = %v, want off", got)
	}
}

func TestSubmitStoresAndRedirects(t *testing.T) {
	e := newPubEnv(t)
	rec := e.post(e.form.ID, e.valid("/contacts"), "192.0.2.1")
	want := fmt.Sprintf("/contacts?sent=%d#form-%d", e.form.ID, e.form.ID)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != want {
		t.Fatalf("POST = %d %q, want 303 %q: %s", rec.Code, rec.Header().Get("Location"), want, rec.Body)
	}
	rows := e.rows(t)
	if len(rows) != 1 || rows[0].Folder != "inbox" || rows[0].Locale != "en" || rows[0].Page != "/contacts" {
		t.Fatalf("rows = %+v", rows)
	}
	var data []map[string]string
	if err := json.Unmarshal([]byte(rows[0].Data), &data); err != nil {
		t.Fatal(err)
	}
	wantData := []map[string]string{
		{"key": "name", "label": "Name", "type": "text", "value": "Ann"},
		{"key": "email", "label": "E-mail", "type": "email", "value": "ann@example.com"},
		{"key": "topic", "label": "Topic", "type": "select", "value": "Support"},
		{"key": "extras", "label": "Extras", "type": "checkbox", "value": "X ray, Yankee"},
		{"key": "message", "label": "Message", "type": "textarea", "value": "Hello"},
	}
	if fmt.Sprint(data) != fmt.Sprint(wantData) {
		t.Errorf("data = %v\nwant %v", data, wantData)
	}
	done := e.get(strings.Split(want, "#")[0])
	body := done.Body.String()
	if done.Code != http.StatusOK || !strings.Contains(body, "Thanks, got it.") || strings.Contains(body, "<form") {
		t.Errorf("after send = %d:\n%s", done.Code, body)
	}
	// The success text links back to the page without ?sent, so the form shows again.
	again := fmt.Sprintf(`<a href="/contacts#form-%d">Send another message</a>`, e.form.ID)
	if !strings.Contains(body, again) {
		t.Errorf("after send: no %s in\n%s", again, body)
	}
	if body := e.get(fmt.Sprintf("/uk/kontakty?sent=%d", e.form.ID)).Body.String(); !strings.Contains(body,
		fmt.Sprintf(`<a href="/uk/kontakty#form-%d">Надіслати ще одне повідомлення</a>`, e.form.ID)) {
		t.Errorf("uk after send: no link back in\n%s", body)
	}

	// The uk page stores the uk labels and the uk locale.
	rec = e.post(e.form.ID, e.valid("/uk/kontakty"), "192.0.2.2")
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != fmt.Sprintf("/uk/kontakty?sent=%d#form-%d", e.form.ID, e.form.ID) {
		t.Fatalf("uk POST = %d %q", rec.Code, rec.Header().Get("Location"))
	}
	rows = e.rows(t)
	if len(rows) != 2 || rows[1].Locale != "uk" || !strings.Contains(rows[1].Data, `"label":"Тема","type":"select","value":"Підтримка"`) ||
		!strings.Contains(rows[1].Data, `"label":"Name"`) {
		t.Errorf("uk row = %+v", rows[1])
	}
}

func TestSubmitRerenderKeepsValues(t *testing.T) {
	e := newPubEnv(t)
	v := e.valid("/contacts")
	v.Set("email", "not-an-address")
	v.Set("message", "   ")
	v.Set("topic", "b")
	rec := e.post(e.form.ID, v, "192.0.2.1")
	body := rec.Body.String()
	if rec.Code != http.StatusUnprocessableEntity || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("POST = %d %q:\n%s", rec.Code, rec.Header().Get("Cache-Control"), body)
	}
	id := e.form.ID
	wantIn(t, body,
		"This field is required", "Enter a valid e-mail", `class="form-errors"`,
		fmt.Sprintf(`href="#form-%d-message"`, id), fmt.Sprintf(`href="#form-%d-email"`, id),
		`aria-invalid="true"`, `value="Ann"`, `value="not-an-address"`,
		`<option value="b" selected>Sales</option>`, `value="x" checked`, `value="y" checked`,
		fmt.Sprintf(`aria-describedby="form-%d-email-error"`, id))
	// A fresh token, issued when the page first opened: fixing a value quickly is not "sent too fast".
	tok := tokenOf(t, body)
	was, _, _ := forms.Check(e.key, v.Get("_token"), id, time.Now())
	is, _, err := forms.Check(e.key, tok, id, time.Now())
	if tok == v.Get("_token") || err != nil || !is.Equal(was) {
		t.Errorf("re-render token %q (issued %v, %v), posted %q (issued %v)", tok, is, err, v.Get("_token"), was)
	}
	if len(e.rows(t)) != 0 {
		t.Error("an invalid message was stored")
	}

	// An expired token keeps the values and asks to send again.
	v = e.valid("/contacts")
	v.Set("_token", e.token(id, 25*time.Hour))
	v.Set("name", "Bob")
	rec = e.post(id, v, "192.0.2.1")
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expired = %d", rec.Code)
	}
	wantIn(t, rec.Body.String(), "The page was open too long — check and send again", `value="Bob"`)

	// The 21st message in an hour from one address is refused, values kept.
	var last *httptest.ResponseRecorder
	for range 21 {
		last = e.post(id, e.valid("/contacts"), "192.0.2.9")
	}
	if last.Code != http.StatusTooManyRequests {
		t.Fatalf("21st = %d", last.Code)
	}
	wantIn(t, last.Body.String(), "Too many messages — try again later", `value="Ann"`)
	if n := len(e.rows(t)); n != 20 {
		t.Errorf("stored %d messages, want 20", n)
	}
}

func TestSubmitAfterEdit(t *testing.T) {
	e := newPubEnv(t)
	v := e.valid("/contacts") // token issued before the edit
	v.Del("extras")
	f := e.form
	f.Fields = slices.DeleteFunc(slices.Clone(f.Fields), func(fl forms.Field) bool { return fl.Key == "topic" })
	for i := range f.Fields {
		if f.Fields[i].Key == "extras" {
			f.Fields[i].Required = true
		}
	}
	if _, err := e.store.Update(context.Background(), f, f.UpdatedAt, e.by); err != nil {
		t.Fatal(err)
	}
	rec := e.post(e.form.ID, v, "192.0.2.1")
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("POST = %d", rec.Code)
	}
	body := rec.Body.String()
	wantIn(t, body, fmt.Sprintf(`href="#form-%d-extras-x"`, e.form.ID), "Extras: This field is required")
	if strings.Contains(body, fmt.Sprintf(`form-%d-topic`, e.form.ID)) {
		t.Error("the removed field is still shown")
	}
	v.Set("extras", "y")
	if rec := e.post(e.form.ID, v, "192.0.2.1"); rec.Code != http.StatusSeeOther {
		t.Fatalf("POST = %d:\n%s", rec.Code, rec.Body)
	}
	if rows := e.rows(t); len(rows) != 1 || strings.Contains(rows[0].Data, "topic") {
		t.Errorf("rows = %+v", rows)
	}
}

func TestSubmitCountsRunes(t *testing.T) {
	e := newPubEnv(t)
	v := e.valid("/contacts")
	v.Set("message", strings.Repeat("ж", 200))
	if rec := e.post(e.form.ID, v, "192.0.2.1"); rec.Code != http.StatusSeeOther {
		t.Fatalf("200 runes = %d", rec.Code)
	}
	v = e.valid("/contacts")
	v.Set("message", strings.Repeat("ж", 201))
	rec := e.post(e.form.ID, v, "192.0.2.1")
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("201 runes = %d", rec.Code)
	}
	wantIn(t, rec.Body.String(), "Too long — up to 200 characters")
	// A line break sent as CR LF counts once, as the browser counts it.
	v = e.valid("/contacts")
	v.Set("message", strings.Repeat("ж\r\n", 100))
	if rec := e.post(e.form.ID, v, "192.0.2.1"); rec.Code != http.StatusSeeOther {
		t.Fatalf("CR LF = %d", rec.Code)
	}
}

func TestSubmitBodyLimit(t *testing.T) {
	e := newPubEnv(t)
	v := e.valid("/contacts")
	v.Set("message", strings.Repeat("a", 70<<10))
	if rec := e.post(e.form.ID, v, "192.0.2.1"); rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("70 KB = %d", rec.Code)
	}
}

func TestReusedTokenNoDouble(t *testing.T) {
	e := newPubEnv(t)
	v := e.valid("/contacts")
	for i := range 2 {
		if rec := e.post(e.form.ID, v, "192.0.2.1"); rec.Code != http.StatusSeeOther {
			t.Fatalf("POST %d = %d", i+1, rec.Code)
		}
	}
	if n := len(e.rows(t)); n != 1 {
		t.Errorf("stored %d messages, want 1", n)
	}
	if n := len(e.submitted()); n != 1 {
		t.Errorf("%d events, want 1", n)
	}
}

func TestPageCheck(t *testing.T) {
	e := newPubEnv(t)
	ctx := context.Background()
	// Another site has a page holding this form's id.
	other, err := e.app.Sites().Create(ctx, site.CreateInput{Name: "Q", Host: "q.localhost", DefaultLocale: "en", Theme: "plain"})
	if err != nil {
		t.Fatal(err)
	}
	e.put(t, other.ID, "en", "elsewhere", formBlock(e.form.ID))
	for _, page := range []string{"/about", "/elsewhere", "/nope", "", "https://p.localhost/contacts", "/contacts?x=1", "/uk/contacts"} {
		if rec := e.post(e.form.ID, e.valid(page), "192.0.2.1"); rec.Code != http.StatusBadRequest {
			t.Errorf("_page %q = %d, want 400", page, rec.Code)
		}
	}
	// The form of site P posted on the host of site Q.
	req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/_forms/%d", e.form.ID), strings.NewReader(e.valid("/elsewhere").Encode()))
	req.Host = other.Host
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	e.app.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("form of P on site Q = %d, want 404", rec.Code)
	}
	if rec := e.post(e.form.ID+100, e.valid("/contacts"), "192.0.2.1"); rec.Code != http.StatusNotFound {
		t.Errorf("unknown form = %d, want 404", rec.Code)
	}
	if len(e.rows(t)) != 0 {
		t.Error("a refused message was stored")
	}

	if err := e.app.SetModule(ctx, e.site.ID, "forms", false, 0); err != nil {
		t.Fatal(err)
	}
	if rec := e.post(e.form.ID, e.valid("/contacts"), "192.0.2.1"); rec.Code != http.StatusNotFound {
		t.Errorf("module off: POST = %d, want 404", rec.Code)
	}
	if rec := e.get("/contacts"); rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "<form") {
		t.Errorf("module off: page = %d:\n%s", rec.Code, rec.Body)
	}
}

func TestFormBlockLocaleFallback(t *testing.T) {
	e := newPubEnv(t)
	rec := e.get("/uk/kontakty")
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("uk page = %d", rec.Code)
	}
	wantIn(t, body, ">Name", "How should I call you?", ">Пошта", "<option value=\"a\">Підтримка</option>", ">Відправити</button>",
		`name="_page" value="/uk/kontakty"`)
	if strings.Contains(body, "Надіслати") {
		t.Error("the module's button text shows instead of the form's own")
	}

	v := e.valid("/uk/kontakty")
	v.Del("name")
	rec = e.post(e.form.ID, v, "192.0.2.1")
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("POST = %d", rec.Code)
	}
	wantIn(t, rec.Body.String(), "Це поле обов’язкове", "Повідомлення не надіслано")

	// A theme's own string wins over the module's.
	if err := e.app.SwitchTheme(context.Background(), e.site.ID, "wordy", nil, 0); err != nil {
		t.Fatal(err)
	}
	rec = e.post(e.form.ID, v, "192.0.2.1")
	wantIn(t, rec.Body.String(), "Заповніть, будь ласка")
}

func TestSpamStoredQuietly(t *testing.T) {
	e := newPubEnv(t)
	v := e.valid("/contacts")
	v.Set("website", "http://spam.example")
	rec := e.post(e.form.ID, v, "192.0.2.1")
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != fmt.Sprintf("/contacts?sent=%d#form-%d", e.form.ID, e.form.ID) {
		t.Fatalf("spam POST = %d %q", rec.Code, rec.Header().Get("Location"))
	}
	rows := e.rows(t)
	if len(rows) != 1 || rows[0].Folder != "spam" || rows[0].Reason != "A hidden field was filled — robots fill every field" {
		t.Fatalf("rows = %+v", rows)
	}
	// Sent at once after the page opened.
	v = e.valid("/contacts")
	v.Set("_token", e.token(e.form.ID, 0))
	e.post(e.form.ID, v, "192.0.2.2")
	if rows := e.rows(t); len(rows) != 2 || rows[1].Folder != "spam" || !strings.HasPrefix(rows[1].Reason, "Sent 0 seconds after") {
		t.Errorf("rows = %+v", rows)
	}
}

func TestSpamNoEvent(t *testing.T) {
	e := newPubEnv(t)
	v := e.valid("/contacts")
	v.Set("website", "x")
	e.post(e.form.ID, v, "192.0.2.1")
	if got := e.submitted(); len(got) != 0 {
		t.Errorf("events = %+v", got)
	}
	var n int
	if err := e.db.QueryRow(`SELECT COUNT(*) FROM forms_deliveries`).Scan(&n); err != nil || n != 0 {
		t.Errorf("deliveries = %d, %v", n, err)
	}
}

// Spam that is stored changes the Inbox's numbers; what is not stored changes nothing.
func TestStoredSpamIsAnnounced(t *testing.T) {
	e := newPubEnv(t)
	v := e.valid("/contacts")
	v.Set("website", "x")
	e.post(e.form.ID, v, "192.0.2.1")
	if n := e.inboxChanged(t); n != 1 {
		t.Errorf("stored spam: told %d times, want once", n)
	}
	e.post(e.form.ID, v, "192.0.2.1") // the same token again
	if n := e.inboxChanged(t); n != 0 {
		t.Errorf("a reused token: told %d times", n)
	}
	if _, err := e.db.Exec(`UPDATE forms_spam_daily SET stored = 200`); err != nil {
		t.Fatal(err)
	}
	v = e.valid("/contacts")
	v.Set("website", "x")
	e.post(e.form.ID, v, "192.0.2.3")
	if n := e.inboxChanged(t); n != 0 {
		t.Errorf("spam over the cap: told %d times", n)
	}
}

// What a person does in the Inbox is announced when it changed something, so the other open tabs follow.
func TestInboxChangeIsAnnounced(t *testing.T) {
	e := newPubEnv(t)
	in := env{app: e.app, db: e.db, site: e.site}
	call := in.adminAs(t, "admin")
	id := in.msg(t, e.form.ID, "inbox", "2026-12-01T10:00:00Z")
	in.msg(t, e.form.ID, "spam", "2026-12-01T10:00:00Z")
	in.msg(t, e.form.ID, "spam", "2026-12-01T11:00:00Z")
	msg := in.mp(fmt.Sprintf("/messages/%d", id))
	empty := map[string]any{"form": 0}
	for _, c := range []struct {
		name, method, path string
		body               any
		code, want         int
	}{
		{"the list", "GET", in.mp("/messages"), nil, 200, 0},
		{"open unread", "GET", msg, nil, 200, 1},
		{"open again", "GET", msg, nil, 200, 0},
		{"mark unread", "PATCH", msg, map[string]any{"read": false}, 200, 1},
		{"move", "PATCH", msg, map[string]any{"folder": "archive"}, 200, 1},
		{"note", "PATCH", msg, map[string]any{"note": "n"}, 200, 0},
		{"no such message", "PATCH", in.mp("/messages/999999"), map[string]any{"read": true}, 404, 0},
		{"empty spam", "POST", in.mp("/spam/empty"), empty, 200, 1},
		{"empty spam of none", "POST", in.mp("/spam/empty"), empty, 200, 0},
		{"delete", "DELETE", msg, nil, 204, 1},
		{"delete again", "DELETE", msg, nil, 404, 0},
	} {
		e.inboxChanged(t)
		rec := call(c.method, c.path, c.body)
		if n := e.inboxChanged(t); rec.Code != c.code || n != c.want {
			t.Errorf("%s = %d, told %d times, want %d and %d", c.name, rec.Code, n, c.code, c.want)
		}
	}
}

func TestSpamDailyCap(t *testing.T) {
	e := newPubEnv(t)
	day := time.Now().UTC().Format("2006-01-02")
	if _, err := e.db.Exec(`INSERT INTO forms_spam_daily (site_id, day, stored, blocked) VALUES (?, ?, 200, 0)`, e.site.ID, day); err != nil {
		t.Fatal(err)
	}
	v := e.valid("/contacts")
	v.Set("website", "x")
	if rec := e.post(e.form.ID, v, "192.0.2.1"); rec.Code != http.StatusSeeOther {
		t.Fatalf("POST = %d", rec.Code)
	}
	if rows := e.rows(t); len(rows) != 0 {
		t.Errorf("spam over the cap stored: %+v", rows)
	}
	var stored, blocked int
	if err := e.db.QueryRow(`SELECT stored, blocked FROM forms_spam_daily WHERE site_id = ? AND day = ?`, e.site.ID, day).Scan(&stored, &blocked); err != nil {
		t.Fatal(err)
	}
	if stored != 200 || blocked != 1 {
		t.Errorf("stored, blocked = %d, %d", stored, blocked)
	}
	// A real message is still stored.
	if rec := e.post(e.form.ID, e.valid("/contacts"), "192.0.2.2"); rec.Code != http.StatusSeeOther || len(e.rows(t)) != 1 {
		t.Errorf("real message after the cap = %d, rows %d", rec.Code, len(e.rows(t)))
	}
}

func TestSubmittedEventNoValues(t *testing.T) {
	e := newPubEnv(t)
	e.post(e.form.ID, e.valid("/uk/kontakty"), "192.0.2.1")
	rows := e.rows(t)
	got := e.submitted()
	if len(rows) != 1 || len(got) != 1 {
		t.Fatalf("rows %d, events %+v", len(rows), got)
	}
	want := events.Event{Name: "forms.submitted", SiteID: e.site.ID, Type: "forms.form",
		Doc: fmt.Sprint(e.form.ID), Entry: fmt.Sprint(rows[0].ID), Locale: "uk"}
	if got[0] != want {
		t.Errorf("event = %+v, want %+v", got[0], want)
	}
}

func TestDeletedFormBlock(t *testing.T) {
	e := newPubEnv(t)
	ctx := context.Background()
	if err := e.store.Delete(ctx, e.site.ID, e.form.ID); err != nil {
		t.Fatal(err)
	}
	rec := e.get("/contacts")
	if body := rec.Body.String(); rec.Code != http.StatusOK || strings.Contains(body, "<form") || strings.Contains(body, "Form deleted") {
		t.Errorf("site page = %d:\n%s", rec.Code, body)
	}
	var entryID string
	if err := e.db.QueryRow(`SELECT id FROM content_entries WHERE site_id = ? AND slug = 'contacts'`, e.site.ID).Scan(&entryID); err != nil {
		t.Fatal(err)
	}
	raw, err := preview.NewStore(e.db, time.Now).Create(ctx, e.site.ID, "pages.page", entryID, preview.KindPanel, time.Hour, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	if body := e.get("/_preview/" + raw).Body.String(); !strings.Contains(body, "Form deleted") {
		t.Errorf("preview lacks the notice:\n%s", body)
	}
	if rec := e.post(e.form.ID, e.valid("/contacts"), "192.0.2.1"); rec.Code != http.StatusNotFound {
		t.Errorf("POST to a deleted form = %d", rec.Code)
	}
}

// A form a page shows through a live global block (module globals) takes the page's posts like one of its own.
func TestSubmitThroughGlobal(t *testing.T) {
	e := newPubEnv(t)
	ctx := context.Background()
	holds := fmt.Sprintf(`[{"id":"g1","type":"form","data":{"form":%d}}]`, e.form.ID)
	page := `[{"id":"r1","type":"global","data":{"doc":"gstrip"}}]`
	for _, row := range []struct{ id, typ, slug, blocks string }{{"gstrip", "globals.block", "strip", holds}, {"pstrip", "pages.page", "strip-page", page}} {
		if _, err := e.db.ExecContext(ctx,
			`INSERT INTO content_entries (id, site_id, type, locale, slug, status, fields, blocks, created_at, updated_at, doc_id,
			   published_slug, published_fields, published_blocks)
			 VALUES (?, ?, ?, 'en', ?, 'published', '{"title":"T"}', ?, '2026-11-23T10:00:00Z', '2026-11-23T10:00:00Z', ?, ?, '{"title":"T"}', ?)`,
			row.id, e.site.ID, row.typ, row.slug, row.blocks, row.id, row.slug, row.blocks); err != nil {
			t.Fatal(err)
		}
	}
	rec := e.post(e.form.ID, e.valid("/strip-page"), "192.0.2.1")
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST = %d: %s", rec.Code, rec.Body)
	}
	if rows := e.rows(t); len(rows) != 1 || rows[0].Page != "/strip-page" {
		t.Fatalf("rows = %+v", rows)
	}
}
