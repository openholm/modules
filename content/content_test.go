package content

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"openholm.com/core/app"
	"openholm.com/core/config"
	"openholm.com/core/events"
	"openholm.com/core/module"
	"openholm.com/core/site"
	"openholm.com/modules/blocks"
)

// testMod defines the "test.doc" type: fields {title: string}, title required and not empty; and "test.shared" and
// "test.sharedreq" (shared_test.go).
type testMod struct {
	c   *Module
	log *eventLog
}

// eventLog records every event on the core's bus.
type eventLog struct {
	mu  sync.Mutex
	got []events.Event
}

func (l *eventLog) take() []events.Event {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := l.got
	l.got = nil
	return out
}

func (testMod) Info() module.Info {
	return module.Info{Name: "test", Version: "0.1.0", Requires: map[string]string{"content": ">=0.1.0"}}
}

func (m testMod) Register(r module.Registrar) error {
	r.Subscribe("*", 0, func(_ context.Context, e events.Event) {
		m.log.mu.Lock()
		m.log.got = append(m.log.got, e)
		m.log.mu.Unlock()
	})
	for _, d := range []TypeDef{sharedTypeDef, sharedReqTypeDef} {
		if err := m.c.DefineType(d); err != nil {
			return err
		}
	}
	return m.c.DefineType(TypeDef{
		Name: "test.doc",
		Fields: []byte(`{"type":"object","properties":{"title":{"type":"string","minLength":1}},
			"required":["title"]}`),
		Path: func(slug string) string {
			if slug == "home" {
				return "/"
			}
			return "/" + slug
		},
	})
}

type env struct {
	app  *app.App
	c    *Module
	site site.Site
	host string
	log  *eventLog
}

// newEnv builds a real app with blocks, content and the test module, migrated, with one site.
func newEnv(t *testing.T) env {
	t.Helper()
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil))) // silence "no themes" warning
	t.Cleanup(func() { slog.SetDefault(prev) })
	ctx := context.Background()
	c := New(blocks.New())
	cfg := config.Config{Addr: "127.0.0.1:0", DataDir: t.TempDir()}
	log := &eventLog{}
	a, err := app.New(ctx, cfg, c.blocks, c, testMod{c, log})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	if err := a.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	host := "t.localhost"
	s, err := a.Sites().Create(ctx, site.CreateInput{Name: "T", Host: host, DefaultLocale: "en", Theme: "t"})
	if err != nil {
		t.Fatal(err)
	}
	return env{app: a, c: c, site: s, host: host, log: log}
}

func (e env) input(slug, status string) PutInput {
	return PutInput{
		SiteID: e.site.ID, Type: "test.doc", Locale: "en", Slug: slug, Status: status,
		Fields: json.RawMessage(`{"title":"Hello"}`),
		Blocks: []blocks.Block{{Type: "paragraph", Data: json.RawMessage(`{"spans":[{"text":"hi"}]}`)}},
	}
}

func TestPutAndPublished(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	if _, err := e.c.Put(ctx, e.input("about", "published")); err != nil {
		t.Fatal(err)
	}
	got, err := e.c.Published(ctx, e.site.ID, "test.doc", "en", "about")
	if err != nil {
		t.Fatal(err)
	}
	var f struct{ Title string }
	if err := json.Unmarshal(got.Fields, &f); err != nil || f.Title != "Hello" {
		t.Errorf("fields = %s (err %v), want title Hello", got.Fields, err)
	}
	if got.PublishedAt == nil {
		t.Error("PublishedAt is nil")
	}
	if len(got.Blocks) != 1 || got.Blocks[0].Type != "paragraph" {
		t.Errorf("blocks = %+v", got.Blocks)
	}
	if got.ID == "" || got.Status != "published" || got.SiteID != e.site.ID {
		t.Errorf("entry = %+v", got)
	}
}

func TestDraftIsNotPublished(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	got, err := e.c.Put(ctx, e.input("wip", "draft"))
	if err != nil {
		t.Fatal(err)
	}
	if got.PublishedAt != nil {
		t.Errorf("draft PublishedAt = %v, want nil", got.PublishedAt)
	}
	if _, err := e.c.Published(ctx, e.site.ID, "test.doc", "en", "wip"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Published(draft) err = %v, want ErrNotFound", err)
	}
	if _, err := e.c.Published(ctx, e.site.ID, "test.doc", "en", "missing"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Published(missing) err = %v, want ErrNotFound", err)
	}
}

func TestPutUpsertsAndKeepsPublishedAt(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	clock := time.Date(2026, 11, 13, 10, 0, 0, 0, time.UTC)
	e.c.now = func() time.Time { return clock }

	first, err := e.c.Put(ctx, e.input("about", "published"))
	if err != nil {
		t.Fatal(err)
	}
	clock = clock.Add(time.Hour)
	in := e.input("about", "published")
	in.Fields = json.RawMessage(`{"title":"Changed"}`)
	second, err := e.c.Put(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if second.ID != first.ID {
		t.Errorf("ID = %s, want %s", second.ID, first.ID)
	}
	if first.PublishedAt == nil || second.PublishedAt == nil || !second.PublishedAt.Equal(*first.PublishedAt) {
		t.Errorf("PublishedAt = %v, want %v", second.PublishedAt, first.PublishedAt)
	}
	if !second.CreatedAt.Equal(first.CreatedAt) {
		t.Errorf("CreatedAt = %v, want %v", second.CreatedAt, first.CreatedAt)
	}
	if !second.UpdatedAt.After(first.UpdatedAt) {
		t.Errorf("UpdatedAt = %v, want after %v", second.UpdatedAt, first.UpdatedAt)
	}
	if string(second.Fields) != `{"title":"Changed"}` {
		t.Errorf("fields = %s", second.Fields)
	}
	if first.CreatedAt.Location() != time.UTC || first.CreatedAt != clock.Add(-time.Hour) {
		t.Errorf("CreatedAt = %v, want %v UTC", first.CreatedAt, clock.Add(-time.Hour))
	}
}

func TestPutRejects(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	cases := map[string]func(*PutInput){
		"unknown type":   func(in *PutInput) { in.Type = "test.nope" },
		"bad status":     func(in *PutInput) { in.Status = "live" },
		"uppercase slug": func(in *PutInput) { in.Slug = "About" },
		"path slug":      func(in *PutInput) { in.Slug = "../x" },
		"empty slug":     func(in *PutInput) { in.Slug = "" },
		"empty locale":   func(in *PutInput) { in.Locale = "" },
		"missing title":  func(in *PutInput) { in.Fields = json.RawMessage(`{}`) },
		"bad fields":     func(in *PutInput) { in.Fields = json.RawMessage(`{`) },
		"invalid block": func(in *PutInput) {
			in.Blocks = []blocks.Block{{Type: "nope", Data: json.RawMessage(`{}`)}}
		},
	}
	for name, mutate := range cases {
		in := e.input("ok", "draft")
		mutate(&in)
		if _, err := e.c.Put(ctx, in); err == nil {
			t.Errorf("%s: Put succeeded, want error", name)
		}
	}
	if _, err := e.c.Published(ctx, e.site.ID, "test.doc", "en", "ok"); !errors.Is(err, ErrNotFound) {
		t.Errorf("rejected puts left an entry: %v", err)
	}
}

func TestDefineType(t *testing.T) {
	c := New(blocks.New())
	good := []byte(`{"type":"object"}`)
	for _, name := range []string{"Test.doc", "test", "test.", "test.doc.x", "1a.b", "a-b.c"} {
		if err := c.DefineType(TypeDef{Name: name, Fields: good}); err == nil {
			t.Errorf("DefineType(%q) succeeded, want error", name)
		}
	}
	if err := c.DefineType(TypeDef{Name: "a.b", Fields: []byte(`{"type":`)}); err == nil {
		t.Error("bad JSON schema accepted")
	}
	if err := c.DefineType(TypeDef{Name: "a.b", Fields: []byte(`{"type":"nonsense"}`)}); err == nil {
		t.Error("uncompilable schema accepted")
	}
	if err := c.DefineType(TypeDef{Name: "a.b", Fields: good}); err != nil {
		t.Fatal(err)
	}
	if err := c.DefineType(TypeDef{Name: "a.b", Fields: good}); err == nil {
		t.Error("duplicate type accepted")
	}
}

// A type's label reaches the seo module through SEOTypes.
func TestSEOTypesKeepLabel(t *testing.T) {
	c := New(blocks.New())
	if err := c.DefineType(TypeDef{
		Name: "a.doc", Label: "Docs", SEO: true, Fields: []byte(`{"type":"object"}`),
		Path: func(slug string) string { return "/" + slug },
	}); err != nil {
		t.Fatal(err)
	}
	ts := c.SEOTypes()
	if len(ts) != 1 || ts[0].Label != "Docs" {
		t.Fatalf("SEOTypes = %+v, want one type labelled Docs", ts)
	}
}
