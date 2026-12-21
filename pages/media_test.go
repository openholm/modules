package pages

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/uptrace/bun"

	"openholm.com/core/app"
	"openholm.com/core/auth"
	"openholm.com/core/config"
	"openholm.com/core/media"
	"openholm.com/core/module"
	"openholm.com/core/site"
	"openholm.com/modules/blocks"
	"openholm.com/modules/content"
)

// mediaApp is the real content and pages modules over a site p.localhost (en, uk) with one image file row, and an
// editor's API calls.
type mediaApp struct {
	t      *testing.T
	a      *app.App
	db     *bun.DB
	s      site.Site
	pid    string
	fileID int64
	token  string
}

func newMediaApp(t *testing.T) *mediaApp {
	t.Helper()
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	ctx := context.Background()
	b := blocks.New()
	if err := b.Define(blocks.Def{Type: "pic", Label: "Picture", Schema: []byte(
		`{"type": "object", "additionalProperties": false, "properties": {"image": ` + media.Field(media.FieldOpts{}) + `}}`)}); err != nil {
		t.Fatal(err)
	}
	c := content.New(b)
	var db *bun.DB
	cfg := config.Config{Addr: "127.0.0.1:0", DataDir: t.TempDir(), AdminHost: "admin.localhost"}
	a, err := app.New(ctx, cfg, append([]module.Module{b, c, New(c), dbCapture{&db}}, testThemes(t)...)...)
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

	// A file row (the index, the fill and the alt writes read rows only).
	const pid = "0a1b2c3d4e5f"
	var fileID int64
	err = db.QueryRowContext(ctx, `INSERT INTO core_media (pid, site_id, kind, mime, name, size, sha256, storage_key, created_at, updated_at)
		VALUES (?, ?, 'image', 'image/png', 'cat.png', 1, 'x', 'k', '2026-11-18T00:00:00Z', '2026-11-18T00:00:00Z') RETURNING id`, pid, s.ID).Scan(&fileID)
	if err != nil {
		t.Fatal(err)
	}

	users := auth.NewStore(db)
	roles, err := users.ListRoles(ctx)
	if err != nil {
		t.Fatal(err)
	}
	u, err := users.CreateUser(ctx, "ed@example.test", "Ed", "correct horse battery staple", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range roles {
		if r.Key == "editor" {
			if err := users.SetSiteRole(ctx, u.ID, s.ID, &r.ID); err != nil {
				t.Fatal(err)
			}
		}
	}
	token, err := users.NewSession(ctx, u.ID, "test", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	return &mediaApp{t: t, a: a, db: db, s: s, pid: pid, fileID: fileID, token: token}
}

// call sends an API call below /api/v1/sites/<site> as the editor.
func (m *mediaApp) call(method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, fmt.Sprintf("/api/v1/sites/%d%s", m.s.ID, path), strings.NewReader(body))
	req.Host = "admin.localhost"
	req.Header.Set("X-Openholm", "1")
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(&http.Cookie{Name: "openholm_session", Value: m.token})
	rec := httptest.NewRecorder()
	m.a.Handler().ServeHTTP(rec, req)
	return rec
}

// decodeInto checks the status and reads the answer into v.
func (m *mediaApp) decodeInto(rec *httptest.ResponseRecorder, want int, v any) {
	m.t.Helper()
	if rec.Code != want {
		m.t.Fatalf("status %d, want %d: %s", rec.Code, want, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), v); err != nil {
		m.t.Fatal(err)
	}
}

// A translation through the real content module gets its files' default alt in one more draft write; that write
// is by the same person right after the creation, so the history of the new entry stays empty (no checkpoint).
func TestTranslateAltFillLeavesNoHistory(t *testing.T) {
	m := newMediaApp(t)
	ctx := context.Background()
	db, pid := m.db, m.pid
	if _, err := db.ExecContext(ctx, `INSERT INTO core_media_text (media_id, locale, alt) VALUES (?, 'uk', 'Кіт')`, m.fileID); err != nil {
		t.Fatal(err)
	}
	do := func(method, path, body string) *httptest.ResponseRecorder {
		return m.call(method, "/collections/pages.page/entries"+path, body)
	}
	type entry struct {
		ID     string
		Blocks json.RawMessage
		Issues []struct{ Pointer, Message string }
	}
	decode := func(rec *httptest.ResponseRecorder, want int) entry {
		t.Helper()
		var e entry
		m.decodeInto(rec, want, &e)
		return e
	}

	src := decode(do("POST", "", `{"slug": "cat", "fields": {"title": "Cat"},
		"blocks": [{"type": "pic", "data": {"image": {"id": "`+pid+`", "alt": "A cat"}}}]}`), http.StatusCreated)
	tr := decode(do("POST", "/"+src.ID+"/translations", `{"locale": "uk", "mode": "copy"}`), http.StatusCreated)
	var bs []struct {
		Data struct{ Image struct{ ID, Alt string } }
	}
	if err := json.Unmarshal(tr.Blocks, &bs); err != nil || len(bs) != 1 || bs[0].Data.Image.Alt != "Кіт" || bs[0].Data.Image.ID != pid {
		t.Fatalf("translated blocks = %s (%v)", tr.Blocks, err)
	}
	if len(tr.Issues) != 0 {
		t.Errorf("issues = %+v", tr.Issues)
	}
	rec := do("GET", "/"+tr.ID+"/history", "")
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Errorf("history of the translation = %d %s, want []", rec.Code, rec.Body)
	}
	// The index has the translation's use, with its alt.
	var n int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM core_media_uses WHERE entry_id = ? AND locale = 'uk' AND alt_empty = FALSE`, tr.ID).Scan(&n); err != nil || n != 1 {
		t.Errorf("uk uses with alt = %d (%v), want 1", n, err)
	}
}

// L1: an alt set from the library on a page that is only live lands in a new draft through the real content module;
// the live copy stays as it is until the next publish.
func TestLibraryAltIntoPublishedPage(t *testing.T) {
	m := newMediaApp(t)
	type entry struct {
		ID, Status, Version string
		Changed             bool
		Blocks              json.RawMessage
		Live                *struct{ Blocks json.RawMessage }
	}
	var e entry
	m.decodeInto(m.call("POST", "/collections/pages.page/entries", `{"slug": "cat", "fields": {"title": "Cat"},
		"blocks": [{"type": "pic", "data": {"image": {"id": "`+m.pid+`", "alt": "Old"}}}]}`), http.StatusCreated, &e)
	m.decodeInto(m.call("POST", "/collections/pages.page/entries/"+e.ID+"/publish", `{"version": "`+e.Version+`"}`), http.StatusOK, &e)
	if e.Status != "published" || e.Changed {
		t.Fatalf("published = %+v", e)
	}

	var uses []struct {
		Type, Entry, Path, Alt, Version string
		InDraft, InLive                 bool
	}
	m.decodeInto(m.call("GET", "/media/"+m.pid+"/uses", ""), http.StatusOK, &uses)
	if len(uses) != 1 || uses[0].Entry != e.ID || uses[0].Alt != "Old" || !uses[0].InLive {
		t.Fatalf("uses = %+v", uses)
	}
	u := uses[0]
	body := fmt.Sprintf(`{"type": %q, "entry": %q, "path": %q, "alt": "New", "version": %q}`, u.Type, u.Entry, u.Path, u.Version)
	var use struct{ Alt, Version string }
	m.decodeInto(m.call("PUT", "/media/"+m.pid+"/uses/alt", body), http.StatusOK, &use)
	if use.Alt != "New" {
		t.Errorf("use = %+v", use)
	}
	// The same version again is stale now: 409 changed.
	rec := m.call("PUT", "/media/"+m.pid+"/uses/alt", body)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"code":"changed"`) {
		t.Errorf("stale alt = %d %s", rec.Code, rec.Body)
	}

	m.decodeInto(m.call("GET", "/collections/pages.page/entries/"+e.ID, ""), http.StatusOK, &e)
	alt := func(raw json.RawMessage) string {
		var bs []struct {
			Data struct{ Image struct{ Alt string } }
		}
		if err := json.Unmarshal(raw, &bs); err != nil || len(bs) != 1 {
			t.Fatalf("blocks %s: %v", raw, err)
		}
		return bs[0].Data.Image.Alt
	}
	if e.Status != "published" || !e.Changed || alt(e.Blocks) != "New" || e.Live == nil || alt(e.Live.Blocks) != "Old" {
		t.Errorf("entry = %+v draft %s live %+v", e, e.Blocks, e.Live)
	}
}
