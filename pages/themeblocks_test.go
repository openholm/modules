package pages

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"

	"openholm.com/core/app"
	"openholm.com/core/auth"
	"openholm.com/core/config"
	"openholm.com/core/module"
	"openholm.com/core/themekit"
	defaulttheme "openholm.com/core/themes/default"
	"openholm.com/modules/blocks"
	"openholm.com/modules/content"
)

// shopTheme is the fixture theme "shop": a pricing block whose prepare step counts the plans into cols.
func shopTheme() module.Theme {
	return themekit.New(os.DirFS("testdata/themeblocks/shop"), func(r module.ThemeRegistrar) error {
		r.PrepareBlock("pricing", func(_ context.Context, d map[string]any) (map[string]any, error) {
			plans, _ := d["plans"].([]any)
			d["cols"] = len(plans)
			return d, nil
		})
		return nil
	})
}

func pricingBlock(plans ...string) blocks.Block {
	data, _ := json.Marshal(map[string]any{"plans": plans})
	return blocks.Block{Type: "pricing", Data: data}
}

// logLines records slog messages from the moment it is installed.
type logLines struct {
	mu   sync.Mutex
	msgs []string
}

func (h *logLines) Enabled(context.Context, slog.Level) bool { return true }
func (h *logLines) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.msgs = append(h.msgs, r.Message)
	return nil
}
func (h *logLines) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *logLines) WithGroup(string) slog.Handler      { return h }

func (h *logLines) count(sub string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for _, m := range h.msgs {
		if strings.Contains(m, sub) {
			n++
		}
	}
	return n
}

// recordLogs replaces the default logger (newEnv silenced it) for the rest of the test.
func recordLogs(t *testing.T) *logLines {
	t.Helper()
	h := &logLines{}
	prev := slog.Default()
	slog.SetDefault(slog.New(h))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return h
}

func TestThemeBlockPrepare(t *testing.T) {
	e := newEnvWith(t, "shop", nil, shopTheme())
	e.put(t, "plans", "published", heroBlock(), pricingBlock("Free", "Pro", "Team"))
	rec := e.get("/plans")
	body := rec.Body.String()
	if rec.Code != 200 || !strings.Contains(body, `<section class="pricing" data-cols="3"><p>Free</p><p>Pro</p><p>Team</p></section>`) ||
		!strings.Contains(body, "Big title") {
		t.Fatalf("GET /plans = %d %s", rec.Code, body)
	}
	if _, ok := e.c.BlockSchemas("shop")["pricing"]; !ok {
		t.Error("pricing is not a block type of shop sites")
	}
	if _, ok := e.c.BlockSchemas("plain")["pricing"]; ok {
		t.Error("pricing is a block type of plain sites")
	}
}

func TestUnavailableBlockNotRendered(t *testing.T) {
	e := newEnvWith(t, "plain", nil, shopTheme())
	logs := recordLogs(t)
	// A page keeps a block of another compiled theme: it is checked against that theme's schema and stored.
	e.put(t, "one", "published", heroBlock(), pricingBlock("Free"), paragraphBlock())
	e.put(t, "two", "published", pricingBlock("Pro"))
	for _, path := range []string{"/one", "/two"} {
		rec := e.get(path)
		body := rec.Body.String()
		if rec.Code != 200 || strings.Contains(body, "pricing") || strings.Contains(body, "Free") {
			t.Fatalf("GET %s = %d %s", path, rec.Code, body)
		}
		if path == "/one" && (!strings.Contains(body, "Big title") || !strings.Contains(body, "<strong>bold</strong>")) {
			t.Errorf("the other blocks are missing: %s", body)
		}
	}
	if n := logs.count("not available"); n != 1 {
		t.Errorf("warnings = %d (%v), want 1 per theme", n, logs.msgs)
	}
	en := e.entry(t, "one")
	if !strings.Contains(string(en.Blocks), `"pricing"`) {
		t.Errorf("stored blocks = %s, want the pricing block kept", en.Blocks)
	}
	if len(en.Issues) != 0 {
		t.Errorf("issues = %+v", en.Issues)
	}
}

func TestThemeBlockNameCollisionStopsStart(t *testing.T) {
	b := blocks.New()
	c := content.New(b)
	cfg := config.Config{Addr: "127.0.0.1:0", DataDir: t.TempDir()}
	_, err := app.New(context.Background(), cfg, b, c, New(c), themekit.Dir("testdata/themeblocks/clash"))
	if err == nil || !strings.Contains(err.Error(), `block type "hero" defined by theme "clash" and module "blocks"`) {
		t.Fatalf("err = %v", err)
	}
}

func TestDeprecatedBlockTypeRewritten(t *testing.T) {
	e := newEnvWith(t, "plain", func(b *blocks.Module) { b.DeprecatedType("banner", "hero", "0.2.0") })
	logs := recordLogs(t)
	ctx := context.Background()
	e.put(t, "old", "published", heroBlock())
	// Stored before the rename: the draft and the live copy hold "banner".
	if _, err := e.db.ExecContext(ctx, `UPDATE content_entries SET blocks = replace(blocks, '"hero"', '"banner"'),
		published_blocks = replace(published_blocks, '"hero"', '"banner"')`); err != nil {
		t.Fatal(err)
	}
	e.changed()
	en := e.entry(t, "old")
	if !strings.Contains(string(en.Blocks), `"banner"`) || len(en.Issues) != 0 {
		t.Fatalf("stored = %s, issues %+v", en.Blocks, en.Issues)
	}
	for range 2 {
		rec := e.get("/old")
		if body := rec.Body.String(); rec.Code != 200 || !strings.Contains(body, `<h1 class="hero-title">Big title</h1>`) {
			t.Fatalf("GET /old = %d %s", rec.Code, body)
		}
		e.changed()
	}

	// The next save writes the new name.
	upd, err := e.c.Collection("pages.page").Update(ctx, en.ID, module.SaveInput{
		SiteID: e.site.ID, Locale: "en", Slug: "old", Fields: en.Fields, Blocks: en.Blocks, Version: en.Version, By: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(upd.Blocks), "banner") || !strings.Contains(string(upd.Blocks), `"type":"hero"`) {
		t.Errorf("saved = %s", upd.Blocks)
	}
	var bs []blocks.Block
	if err := json.Unmarshal(upd.Blocks, &bs); err != nil || len(bs) != 1 || bs[0].ID == "" || bs[0].ID != mustBlocks(t, en.Blocks)[0].ID {
		t.Errorf("saved blocks = %s: the id must stay", upd.Blocks)
	}
	// So does a put from a file.
	put, err := e.c.Put(ctx, content.PutInput{SiteID: e.site.ID, Type: "pages.page", Locale: "en", Slug: "new", Status: "draft",
		Fields: json.RawMessage(`{"title":"New"}`), Blocks: []blocks.Block{{Type: "banner", Data: json.RawMessage(`{"title":"T"}`)}}})
	if err != nil || len(put.Blocks) != 1 || put.Blocks[0].Type != "hero" {
		t.Errorf("put = %+v (%v)", put.Blocks, err)
	}
	if n := logs.count(`block type "banner" is deprecated since 0.2.0, use "hero"`); n != 1 {
		t.Errorf("logged %d times (%v), want once for the site", n, logs.msgs)
	}
}

func mustBlocks(t *testing.T, raw json.RawMessage) []blocks.Block {
	t.Helper()
	var bs []blocks.Block
	if err := json.Unmarshal(raw, &bs); err != nil {
		t.Fatal(err)
	}
	return bs
}

// Every starter of the core's default theme is valid against the block types of a default site with the modules
// (until openholm theme check validates starters, D3).
func TestDefaultStartersValid(t *testing.T) {
	e := newEnv(t, "plain")
	files := defaulttheme.New().Files()
	names, err := fs.Glob(files, "starters/*.json")
	if err != nil || len(names) == 0 {
		t.Fatalf("starters = %v (%v)", names, err)
	}
	schemas := e.b.SchemasFor("default")
	for _, name := range names {
		raw, err := fs.ReadFile(files, name)
		if err != nil {
			t.Fatal(err)
		}
		var s struct {
			Type   string         `json:"type"`
			Blocks []blocks.Block `json:"blocks"`
		}
		if err := json.Unmarshal(raw, &s); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if s.Type != "pages.page" {
			t.Errorf("%s: type %q", name, s.Type)
		}
		for i, b := range s.Blocks {
			if _, ok := schemas[b.Type]; !ok {
				t.Errorf("%s: block %d: %q is no block type of a default site", name, i, b.Type)
			}
		}
		if err := e.b.Validate("default", s.Blocks); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// ownerAPI signs in an owner and returns a caller of the admin API.
func (e env) ownerAPI(t *testing.T) func(method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	ctx := context.Background()
	users := auth.NewStore(e.db)
	u, err := users.CreateUser(ctx, "owner@example.test", "Owner", "correct horse battery staple", true)
	if err != nil {
		t.Fatal(err)
	}
	token, err := users.NewSession(ctx, u.ID, "test", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	return func(method, path string, body any) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest(method, "/api/v1"+path, bytes.NewReader(raw))
		req.Host = "admin.localhost"
		req.Header.Set("X-Openholm", "1")
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(&http.Cookie{Name: "openholm_session", Value: token})
		rec := httptest.NewRecorder()
		e.app.Handler().ServeHTTP(rec, req)
		return rec
	}
}

type entryAnswer struct {
	ID       string
	Slug     string
	Fields   json.RawMessage
	Blocks   json.RawMessage
	Version  string
	Live     *struct{ Blocks json.RawMessage }
	Issues   []struct{ Pointer, Message string }
	Warnings []struct{ Pointer, Message string }
}

func decodeEntry(t *testing.T, what string, rec *httptest.ResponseRecorder) entryAnswer {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("%s = %d %s", what, rec.Code, rec.Body)
	}
	var out entryAnswer
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// sameJSON reports whether a and b hold the same JSON value.
func sameJSON(a, b json.RawMessage) bool {
	var x, y any
	return json.Unmarshal(a, &x) == nil && json.Unmarshal(b, &y) == nil && reflect.DeepEqual(x, y)
}

// Review Focus 1: the site switched from shop to plain under an open editor; its autosave of a page holding the
// shop pricing block succeeds, keeps the block as it was, and publishing warns without refusing.
func TestSaveKeepsUnavailableThemeBlock(t *testing.T) {
	e := newEnvWith(t, "shop", nil, shopTheme())
	call := e.ownerAPI(t)
	e.put(t, "plans", "published", heroBlock(), pricingBlock("Free", "Pro"))
	id := e.entry(t, "plans").ID
	path := fmt.Sprintf("/sites/%d/collections/pages.page/entries/%s", e.site.ID, id)

	open := decodeEntry(t, "GET entry", call(http.MethodGet, path, nil))
	if len(open.Warnings) != 0 || len(open.Issues) != 0 {
		t.Fatalf("on shop: warnings %+v, issues %+v", open.Warnings, open.Issues)
	}

	if rec := call(http.MethodPut, fmt.Sprintf("/sites/%d/theme", e.site.ID), map[string]any{"theme": "plain"}); rec.Code != http.StatusOK {
		t.Fatalf("switch to plain = %d %s", rec.Code, rec.Body)
	}

	// The autosave sends back what the editor opened.
	saved := decodeEntry(t, "autosave", call(http.MethodPut, path, map[string]any{
		"slug": open.Slug, "fields": open.Fields, "blocks": open.Blocks, "version": open.Version,
	}))
	if !sameJSON(saved.Blocks, open.Blocks) {
		t.Errorf("blocks after the save = %s, want %s", saved.Blocks, open.Blocks)
	}
	if len(saved.Issues) != 0 {
		t.Errorf("issues = %+v, want none", saved.Issues)
	}
	want := "Block from theme Shop — not available with the current theme"
	if len(saved.Warnings) != 1 || saved.Warnings[0].Pointer != "/blocks/1" || saved.Warnings[0].Message != want {
		t.Errorf("warnings = %+v, want one at /blocks/1: %q", saved.Warnings, want)
	}

	// Publishing goes ahead; the live copy keeps the block, the page leaves it out.
	pub := decodeEntry(t, "publish", call(http.MethodPost, path+"/publish", map[string]any{"version": saved.Version}))
	if pub.Live == nil || !sameJSON(pub.Live.Blocks, open.Blocks) {
		t.Errorf("live after publish = %+v", pub.Live)
	}
	if len(pub.Warnings) != 1 {
		t.Errorf("warnings after publish = %+v", pub.Warnings)
	}
	rec := e.get("/plans")
	if body := rec.Body.String(); rec.Code != 200 || strings.Contains(body, "Free") || !strings.Contains(body, "Big title") {
		t.Errorf("GET /plans = %d %s", rec.Code, body)
	}
}

// A block of a type nothing in the build defines (an API caller's typo) is kept as sent, as before; it is an issue
// on save and read, so the publish is refused until the block is removed.
func TestUnknownBlockTypeStopsPublish(t *testing.T) {
	e := newEnvWith(t, "shop", nil, shopTheme())
	call := e.ownerAPI(t)
	rec := call(http.MethodPost, fmt.Sprintf("/sites/%d/collections/pages.page/entries", e.site.ID),
		map[string]any{"slug": "typo", "fields": map[string]any{"title": "Typo"},
			"blocks": []any{heroBlock(), map[string]any{"type": "nope", "data": map[string]any{}}}})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", rec.Code, rec.Body)
	}
	rec.Code = http.StatusOK // decodeEntry reads 200 answers
	created := decodeEntry(t, "create", rec)
	want := `Unknown block type "nope" — remove the block to publish`
	if len(created.Issues) != 1 || created.Issues[0].Pointer != "/blocks/1/type" || created.Issues[0].Message != want {
		t.Fatalf("issues = %+v, want one at /blocks/1/type: %q", created.Issues, want)
	}
	if len(created.Warnings) != 0 {
		t.Errorf("warnings = %+v, want none", created.Warnings)
	}
	path := fmt.Sprintf("/sites/%d/collections/pages.page/entries/%s", e.site.ID, created.ID)
	if got := decodeEntry(t, "GET entry", call(http.MethodGet, path, nil)); len(got.Issues) != 1 {
		t.Errorf("issues on read = %+v", got.Issues)
	}
	if rec := call(http.MethodPost, path+"/publish", map[string]any{"version": created.Version}); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("publish = %d %s, want 422", rec.Code, rec.Body)
	}

	// Without the block the page publishes.
	saved := decodeEntry(t, "save", call(http.MethodPut, path, map[string]any{"slug": "typo",
		"fields": map[string]any{"title": "Typo"}, "blocks": []any{heroBlock()}, "version": created.Version}))
	if len(saved.Issues) != 0 {
		t.Fatalf("issues after removing = %+v", saved.Issues)
	}
	if rec := call(http.MethodPost, path+"/publish", map[string]any{"version": saved.Version}); rec.Code != http.StatusOK {
		t.Fatalf("publish = %d %s", rec.Code, rec.Body)
	}
}
