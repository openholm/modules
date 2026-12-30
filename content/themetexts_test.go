package content

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"openholm.com/core/app"
	"openholm.com/core/config"
	"openholm.com/core/module"
	"openholm.com/core/site"
	"openholm.com/core/themekit"
	"openholm.com/modules/blocks"
)

// newTextsEnv is a site with theme "a" in a build that has themes "a", "b" and "c", each using everything.
func newTextsEnv(t *testing.T) supEnv {
	t.Helper()
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	ctx := context.Background()
	c := New(blocks.New())
	cfg := config.Config{Addr: "127.0.0.1:0", DataDir: t.TempDir()}
	parts := []module.Module{c.blocks, c, supMod{c}}
	for _, id := range []string{"a", "b", "c"} {
		parts = append(parts, themekit.New(fstest.MapFS{"theme.json": {Data: []byte(
			`{"id":"` + id + `","name":"` + id + `","version":"0.1.0"}`)}}, nil))
	}
	a, err := app.New(ctx, cfg, parts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	if err := a.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	s, err := a.Sites().Create(ctx, site.CreateInput{Name: "S", Host: "s.localhost", DefaultLocale: "en", Theme: "a"})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.AddLocale(ctx, s.ID, "uk"); err != nil {
		t.Fatal(err)
	}
	if s, err = a.Sites().ByID(ctx, s.ID); err != nil {
		t.Fatal(err)
	}
	return supEnv{app: a, coll: c.Collection("test.sup"), site: s}
}

const (
	supFields = `{"title":"T"}`
	textsID   = "block00001"
)

// hero is one hero block; themes is the raw value of its key, "" leaves the key out.
func hero(data, themes string) string {
	if themes != "" {
		themes = `,"themes":` + themes
	}
	return `[{"id":"` + textsID + `","type":"hero","data":` + data + themes + `}]`
}

const heroThemes = `{"a":{"eyebrow":"$ whoami"}}`

// themesOf is the themes of the first block of raw as compact JSON; "" without the key.
func themesOf(t *testing.T, raw json.RawMessage) string {
	t.Helper()
	var bs []map[string]any
	if err := json.Unmarshal(raw, &bs); err != nil || len(bs) == 0 {
		t.Fatalf("blocks %s: %v", raw, err)
	}
	v, ok := bs[0]["themes"]
	if !ok {
		return ""
	}
	out, _ := json.Marshal(v)
	return string(out)
}

func TestThemesSurviveASaveWithoutThem(t *testing.T) {
	e := newTextsEnv(t)
	en := e.create(t, supFields, hero(`{"title":"T"}`, heroThemes))
	en = e.update(t, en, supFields, hero(`{"title":"Changed"}`, ""))
	if got := themesOf(t, en.Blocks); got != heroThemes {
		t.Errorf("update without the key: themes %s", got)
	}
	en = e.update(t, en, supFields, string(en.Blocks))
	if got := themesOf(t, en.Blocks); got != heroThemes {
		t.Errorf("update as read: themes %s", got)
	}
	en = e.update(t, en, supFields, `[{"id":"`+textsID+`","type":"section","data":{"title":"T"}}]`)
	if got := themesOf(t, en.Blocks); got != "" {
		t.Errorf("another type under the same id keeps themes %s", got)
	}

	m := e.coll.(collection).m
	in := PutInput{SiteID: e.site.ID, Type: "test.sup", Locale: "en", Slug: "seed", Status: StatusDraft,
		Fields: json.RawMessage(supFields)}
	put := func(blocksJSON string) json.RawMessage {
		t.Helper()
		var bs []blocks.Block
		if err := json.Unmarshal([]byte(blocksJSON), &bs); err != nil {
			t.Fatal(err)
		}
		in.Blocks = bs
		got, err := m.Put(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(got.Blocks)
		return raw
	}
	seed := `[{"type":"hero","data":{"title":"T"},"themes":` + heroThemes + `}]`
	put(seed)
	if got := themesOf(t, put(`[{"type":"hero","data":{"title":"Again"}}]`)); got != heroThemes {
		t.Errorf("put of a seed file without ids: themes %s", got)
	}
	for _, empty := range []string{`{}`, `null`, `{"a":{"eyebrow":""}}`} {
		put(seed)
		if got := themesOf(t, put(`[{"type":"hero","data":{"title":"T"},"themes":`+empty+`}]`)); got != "" {
			t.Errorf("put with themes %s: stored %s", empty, got)
		}
	}
}

func TestThemesCleared(t *testing.T) {
	e := newTextsEnv(t)
	en := e.create(t, supFields, hero(`{"title":"T"}`, heroThemes))
	for _, empty := range []string{`{}`, `null`, `{"a":{}}`, `{"a":{"eyebrow":""}}`} {
		en = e.update(t, en, supFields, hero(`{"title":"T"}`, heroThemes))
		en = e.update(t, en, supFields, hero(`{"title":"T"}`, empty))
		if strings.Contains(string(en.Blocks), "themes") {
			t.Errorf("themes %s: stored %s", empty, en.Blocks)
		}
	}
	made := e.update(t, en, supFields, hero(`{"title":"T"}`, `{"a":{"eyebrow":"x","lead":""},"b":{}}`))
	if got := themesOf(t, made.Blocks); got != `{"a":{"eyebrow":"x"}}` {
		t.Errorf("empty parts kept: %s", got)
	}
}

func TestThemesWrongShape(t *testing.T) {
	e := newTextsEnv(t)
	for _, bad := range []string{`[]`, `"x"`, `{"a":"x"}`, `{"a":null}`, `{"a":{"eyebrow":1}}`, `{"a":{"eyebrow":null}}`} {
		_, err := e.coll.Create(context.Background(), module.SaveInput{SiteID: e.site.ID, Locale: "en", Slug: "a",
			Fields: json.RawMessage(supFields), Blocks: json.RawMessage(hero(`{"title":"T"}`, bad))})
		if got := pointers(t, err); got["/blocks/0/themes"] != "must be texts by theme and field" {
			t.Errorf("themes %s: %v", bad, got)
		}
	}
}

func issuePointers(errs []module.FieldError) []string {
	var out []string
	for _, e := range errs {
		out = append(out, e.Pointer)
	}
	return out
}

func TestThemeTextStopsPublish(t *testing.T) {
	e := newTextsEnv(t)
	ctx := context.Background()
	long := strings.Repeat("x", 81)
	const at = "/blocks/0/themes/a/eyebrow"
	en := e.create(t, supFields, hero(`{"title":"T"}`, `{"a":{"eyebrow":"`+long+`"}}`))
	if got := issuePointers(en.Issues); !reflect.DeepEqual(got, []string{at}) {
		t.Errorf("issues %v, want %s", got, at)
	}
	if _, err := e.coll.Publish(ctx, e.site.ID, en.ID, en.Version, "", 0); err == nil {
		t.Error("publish passed")
	} else if _, ok := pointers(t, err)[at]; !ok {
		t.Errorf("publish: %v", err)
	}

	en = e.update(t, en, supFields, hero(`{"title":"T"}`, `{"c":{"eyebrow":"`+long+`"}}`))
	if len(en.Issues) != 0 || !reflect.DeepEqual(issuePointers(en.Warnings), []string{"/blocks/0/themes/c/eyebrow"}) {
		t.Errorf("a theme outside the site's: issues %v, warnings %v", en.Issues, en.Warnings)
	}
	en, err := e.coll.Publish(ctx, e.site.ID, en.ID, en.Version, "", 0)
	if err != nil {
		t.Fatalf("publish with a warning: %v", err)
	}
	if err := e.app.SaveThemeTest(ctx, e.site.ID, "t1", []site.Arm{{Theme: "c", Share: 50}}, 0); err != nil {
		t.Fatal(err)
	}
	if got := issuePointers(e.get(t, en.ID).Issues); !reflect.DeepEqual(got, []string{"/blocks/0/themes/c/eyebrow"}) {
		t.Errorf("with a test of c: issues %v", got)
	}

	// A field that takes no text is wrong for any theme.
	en = e.update(t, en, supFields, hero(`{"title":"T"}`, `{"gone":{"image":"x"}}`))
	if got := issuePointers(en.Issues); !reflect.DeepEqual(got, []string{"/blocks/0/themes/gone/image"}) {
		t.Errorf("wrong field: issues %v", got)
	}
}

func TestRequiredCommonTextWithAThemeText(t *testing.T) {
	e := newTextsEnv(t)
	en := e.create(t, supFields, hero(`{}`, `{"a":{"title":"Own"}}`))
	if got := issuePointers(en.Issues); !reflect.DeepEqual(got, []string{"/blocks/0/data"}) {
		t.Errorf("issues %v, want the common data's", got)
	}
}

func TestThemesTravel(t *testing.T) {
	e := newTextsEnv(t)
	ctx := context.Background()
	en := e.create(t, supFields, hero(`{"title":"T"}`, heroThemes))
	en, err := e.coll.Publish(ctx, e.site.ID, en.ID, en.Version, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := themesOf(t, en.Live.Blocks); got != heroThemes {
		t.Errorf("published: %s", got)
	}
	uk, err := e.coll.Translate(ctx, e.site.ID, en.ID, "uk", "copy", 1)
	if err != nil {
		t.Fatal(err)
	}
	if got := themesOf(t, uk.Blocks); got != heroThemes {
		t.Errorf("translation: %s", got)
	}
	revs, err := e.coll.History(ctx, e.site.ID, en.ID)
	if err != nil || len(revs) == 0 {
		t.Fatalf("history %v %v", revs, err)
	}
	en = e.update(t, en, supFields, hero(`{"title":"T"}`, `{}`))
	en, err = e.coll.Restore(ctx, e.site.ID, en.ID, revs[len(revs)-1].ID, en.Version, 1)
	if err != nil {
		t.Fatal(err)
	}
	if got := themesOf(t, en.Blocks); got != heroThemes {
		t.Errorf("restored: %s", got)
	}
}
