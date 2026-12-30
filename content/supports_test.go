package content

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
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

// supMod defines "test.sup": title (required), summary, intro, note.
type supMod struct{ c *Module }

func (supMod) Info() module.Info {
	return module.Info{Name: "sup", Version: "0.1.0", Requires: map[string]string{"content": ">=0.1.0"}}
}

func (m supMod) Register(module.Registrar) error {
	return m.c.DefineType(TypeDef{
		Name: "test.sup", TitleField: "title",
		Fields: []byte(`{"type":"object","additionalProperties":false,"required":["title"],"properties":{
			"title":{"type":"string","minLength":1},"summary":{"type":"string","maxLength":5},"intro":{"type":"string"},
			"note":{"type":"string"}}}`),
		Path: func(slug string) string { return "/" + slug },
	})
}

// supTheme "sp" renders paragraph whole and image with its image field; of test.sup it uses intro.
func supTheme() module.Theme {
	return themekit.New(fstest.MapFS{"theme.json": {Data: []byte(`{"id":"sp","name":"Sp","version":"0.1.0",
		"supports":{"blocks":{"paragraph":"*","image":["image"]},"types":{"test.sup":["intro"]}}}`)}}, nil)
}

// sqTheme "sq", the arm of the tests' theme test, renders quote; of test.sup it uses summary.
func sqTheme() module.Theme {
	return themekit.New(fstest.MapFS{"theme.json": {Data: []byte(`{"id":"sq","name":"Sq","version":"0.1.0",
		"supports":{"blocks":{"quote":"*"},"types":{"test.sup":["summary"]}}}`)}}, nil)
}

// draftTest saves a draft theme test of the site with the arm "sq".
func (e supEnv) draftTest(t *testing.T) {
	t.Helper()
	arms := []site.Arm{{Theme: "sq", Share: 50}}
	if err := e.app.SaveThemeTest(context.Background(), e.site.ID, "t1", arms, 0); err != nil {
		t.Fatal(err)
	}
}

func (e supEnv) get(t *testing.T, id string) module.Entry {
	t.Helper()
	got, err := e.coll.Get(context.Background(), e.site.ID, id)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

type supEnv struct {
	app  *app.App
	coll module.Collection
	site site.Site
}

func newSupEnv(t *testing.T) supEnv {
	t.Helper()
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	ctx := context.Background()
	c := New(blocks.New())
	cfg := config.Config{Addr: "127.0.0.1:0", DataDir: t.TempDir()}
	a, err := app.New(ctx, cfg, c.blocks, c, supMod{c}, supTheme(), sqTheme())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	if err := a.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	s, err := a.Sites().Create(ctx, site.CreateInput{Name: "S", Host: "s.localhost", DefaultLocale: "en", Theme: "sp"})
	if err != nil {
		t.Fatal(err)
	}
	return supEnv{app: a, coll: c.Collection("test.sup"), site: s}
}

func (e supEnv) create(t *testing.T, fields, blocksJSON string) module.Entry {
	t.Helper()
	got, err := e.coll.Create(context.Background(), module.SaveInput{SiteID: e.site.ID, Locale: "en", Slug: "a",
		Fields: json.RawMessage(fields), Blocks: json.RawMessage(blocksJSON)})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func (e supEnv) update(t *testing.T, cur module.Entry, fields, blocksJSON string) module.Entry {
	t.Helper()
	got, err := e.coll.Update(context.Background(), cur.ID, module.SaveInput{SiteID: e.site.ID, Locale: "en", Slug: "a",
		Fields: json.RawMessage(fields), Blocks: json.RawMessage(blocksJSON), Version: cur.Version})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func field(t *testing.T, raw json.RawMessage, name string) any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return m[name]
}

func blockData(t *testing.T, raw json.RawMessage, id string) map[string]any {
	t.Helper()
	var bs []struct {
		ID   string         `json:"id"`
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(raw, &bs); err != nil {
		t.Fatal(err)
	}
	for _, b := range bs {
		if b.ID == id {
			return b.Data
		}
	}
	t.Fatalf("no block %s in %s", id, raw)
	return nil
}

const supPara = `{"id":"p00001","type":"paragraph","data":{"spans":[{"text":"hi"}]}}`

func TestUpdateKeepsUnusedEntryField(t *testing.T) {
	e := newSupEnv(t)
	cur := e.create(t, `{"title":"T","summary":"x","intro":"i"}`, `[]`)
	got := e.update(t, cur, `{"title":"T2","intro":"j"}`, `[]`)
	if field(t, got.Fields, "summary") != "x" || field(t, got.Fields, "intro") != "j" || field(t, got.Fields, "title") != "T2" {
		t.Errorf("fields = %s, want summary kept, intro and title as sent", got.Fields)
	}
}

func TestUpdateWritesSentUnusedValue(t *testing.T) {
	e := newSupEnv(t)
	cur := e.create(t, `{"title":"T","summary":"x"}`, `[]`)
	if got := e.update(t, cur, `{"title":"T","summary":"y"}`, `[]`); field(t, got.Fields, "summary") != "y" {
		t.Errorf("fields = %s, want summary y", got.Fields)
	}
}

func TestUpdateKeepsUnusedBlockField(t *testing.T) {
	e := newSupEnv(t)
	img := `{"id":"i00001","type":"image","data":{"image":{"id":"m1","alt":"a"},"caption":"c","link":"/x"}}`
	cur := e.create(t, `{"title":"T"}`, `[`+img+`,`+supPara+`]`)
	// Reordered, the image sent without its unused fields, and a new image without an id.
	sent := `[` + supPara + `,{"id":"i00001","type":"image","data":{"image":{"id":"m2","alt":"b"}}},` +
		`{"type":"image","data":{"image":{"id":"m3","alt":"c"}}}]`
	got := e.update(t, cur, `{"title":"T"}`, sent)
	d := blockData(t, got.Blocks, "i00001")
	if d["caption"] != "c" || d["link"] != "/x" || d["image"].(map[string]any)["id"] != "m2" {
		t.Errorf("image data = %v, want caption and link kept, image as sent", d)
	}
	if !strings.Contains(string(got.Blocks), `"m3"`) || strings.Count(string(got.Blocks), `"caption"`) != 1 {
		t.Errorf("blocks = %s, want the new image as sent", got.Blocks)
	}
}

func TestUnusedFieldErrorIsWarning(t *testing.T) {
	e := newSupEnv(t)
	cur := e.create(t, `{"title":"T","summary":"too long"}`, `[]`)
	if len(cur.Issues) != 0 {
		t.Errorf("issues = %+v, want none", cur.Issues)
	}
	if len(cur.Warnings) != 1 || cur.Warnings[0].Pointer != "/fields/summary" {
		t.Errorf("warnings = %+v, want the summary error", cur.Warnings)
	}
	if _, err := e.coll.Publish(context.Background(), e.site.ID, cur.ID, cur.Version, "", 0); err != nil {
		t.Errorf("publish = %v, want it to go live", err)
	}
}

func TestUnsupportedBlockErrorsAreWarnings(t *testing.T) {
	e := newSupEnv(t)
	cur := e.create(t, `{"title":"T"}`, `[{"id":"h00001","type":"hero","data":{}}]`) // hero needs a title
	if len(cur.Issues) != 0 {
		t.Errorf("issues = %+v, want none", cur.Issues)
	}
	var unsupported, data bool
	for _, w := range cur.Warnings {
		unsupported = unsupported || (w.Pointer == "/blocks/0" && w.Message == "Block type hero — not shown by the current theme")
		data = data || strings.HasPrefix(w.Pointer, "/blocks/0/data")
	}
	if !unsupported || !data {
		t.Errorf("warnings = %+v, want the unsupported block and its data error", cur.Warnings)
	}
	if _, err := e.coll.Publish(context.Background(), e.site.ID, cur.ID, cur.Version, "", 0); err != nil {
		t.Errorf("publish = %v, want it to go live", err)
	}
}

func TestThemeSwitchBringsFieldAndIssueBack(t *testing.T) {
	e := newSupEnv(t)
	ctx := context.Background()
	cur := e.create(t, `{"title":"T","summary":"too long"}`, `[]`)
	if err := e.app.Sites().SetTheme(ctx, e.site.ID, "default"); err != nil {
		t.Fatal(err)
	}
	got, err := e.coll.Get(ctx, e.site.ID, cur.ID)
	if err != nil {
		t.Fatal(err)
	}
	if field(t, got.Fields, "summary") != "too long" || len(got.Issues) != 1 || got.Issues[0].Pointer != "/fields/summary" {
		t.Errorf("fields %s, issues %+v; want summary back with its issue", got.Fields, got.Issues)
	}
	if _, err := e.coll.Publish(ctx, e.site.ID, cur.ID, got.Version, "", 0); err == nil {
		t.Error("publish went through with the summary issue")
	}
}

func TestTestedThemeErrorStopsPublish(t *testing.T) {
	e := newSupEnv(t)
	ctx := context.Background()
	cur := e.create(t, `{"title":"T","summary":"too long"}`, `[]`)
	if len(cur.Issues) != 0 || len(cur.Warnings) != 1 {
		t.Fatalf("issues %+v, warnings %+v; want a warning without the test", cur.Issues, cur.Warnings)
	}
	e.draftTest(t)
	got := e.get(t, cur.ID)
	if len(got.Issues) != 1 || got.Issues[0].Pointer != "/fields/summary" || len(got.Warnings) != 0 {
		t.Errorf("issues %+v, warnings %+v; want the summary issue", got.Issues, got.Warnings)
	}
	if _, err := e.coll.Publish(ctx, e.site.ID, cur.ID, got.Version, "", 0); err == nil {
		t.Error("publish went through with the summary issue")
	}
}

func TestTestedThemeKeeps(t *testing.T) {
	e := newSupEnv(t)
	img := `{"id":"i00001","type":"image","data":{"image":{"id":"m1","alt":"a"},"caption":"c"}}`
	cur := e.create(t, `{"title":"T","summary":"x","note":"n"}`, `[`+img+`]`)
	e.draftTest(t)
	got := e.update(t, cur, `{"title":"T2"}`, `[{"id":"i00001","type":"image","data":{"image":{"id":"m1","alt":"a"}}}]`)
	if field(t, got.Fields, "note") != "n" || field(t, got.Fields, "summary") != nil {
		t.Errorf("fields = %s, want note kept and summary removed", got.Fields)
	}
	if d := blockData(t, got.Blocks, "i00001"); d["caption"] != "c" {
		t.Errorf("image data = %v, want the caption kept", d)
	}
}

func TestTestedThemeWarnings(t *testing.T) {
	e := newSupEnv(t)
	cur := e.create(t, `{"title":"T"}`, `[{"id":"q00001","type":"quote","data":{"spans":[{"text":"q"}]}},`+
		`{"id":"h00001","type":"hero","data":{"title":"H"}}]`)
	about := func(es module.Entry, i int) (n int) {
		for _, w := range es.Warnings {
			if w.Pointer == fmt.Sprintf("/blocks/%d", i) && strings.Contains(w.Message, "not shown by the current theme") {
				n++
			}
		}
		return n
	}
	if about(cur, 0) != 1 || about(cur, 1) != 1 {
		t.Fatalf("warnings = %+v, want both blocks without the test", cur.Warnings)
	}
	e.draftTest(t)
	if got := e.get(t, cur.ID); about(got, 0) != 0 || about(got, 1) != 1 || len(got.Issues) != 0 {
		t.Errorf("issues %+v, warnings %+v; want the hero warning only", got.Issues, got.Warnings)
	}
}

// A draft test may outlive its theme: an arm the build lacks shows nothing, so it changes nothing.
func TestTestedThemeNotInBuild(t *testing.T) {
	e := newSupEnv(t)
	ctx := context.Background()
	img := `{"id":"i00001","type":"image","data":{"image":{"id":"0123456789ab","alt":"a"},"caption":"c"}}`
	hero := `{"id":"h00001","type":"hero","data":{"title":"H"}}`
	cur := e.create(t, `{"title":"T","summary":"too long"}`, `[`+img+`,`+hero+`]`)
	// Stored directly: the app refuses to save a test with a theme it lacks.
	if err := e.app.Sites().SaveTest(ctx, e.site.ID, "t1", []site.Arm{{Theme: "gone", Share: 50}}, 0); err != nil {
		t.Fatal(err)
	}
	bare := `{"id":"i00001","type":"image","data":{"image":{"id":"0123456789ab","alt":"a"}}}`
	got := e.update(t, cur, `{"title":"T2"}`, `[`+bare+`,`+hero+`]`)
	if field(t, got.Fields, "summary") != "too long" || blockData(t, got.Blocks, "i00001")["caption"] != "c" {
		t.Errorf("fields %s, blocks %s; want the hidden values kept", got.Fields, got.Blocks)
	}
	got = e.get(t, cur.ID)
	var hidden bool
	for _, w := range got.Warnings {
		hidden = hidden || (w.Pointer == "/blocks/1" && strings.Contains(w.Message, "not shown by the current theme"))
	}
	if len(got.Issues) != 0 || !hidden {
		t.Errorf("issues %+v, warnings %+v; want no issue and the hero warning", got.Issues, got.Warnings)
	}
	if _, err := e.coll.Publish(ctx, e.site.ID, cur.ID, got.Version, "", 0); err != nil {
		t.Errorf("publish = %v, want it to go live", err)
	}
}
