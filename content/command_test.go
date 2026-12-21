package content

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"openholm.com/core/events"
	"openholm.com/core/module"
)

func writeJSON(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "entry.json")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestContentPutCommand(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	var out bytes.Buffer
	e.c.stdout = &out
	file := writeJSON(t, `{"type":"test.doc","slug":"about","status":"published",
		"fields":{"title":"About"},
		"blocks":[{"type":"paragraph","data":{"spans":[{"text":"hi"}]}}]}`)

	if err := e.app.RunCommand(ctx, []string{"content", "put", "--host", e.host, "--file", file}); err != nil {
		t.Fatal(err)
	}
	if got, want := out.String(), "test.doc en/about saved\n"; got != want {
		t.Errorf("stdout = %q, want %q", got, want)
	}
	got, err := e.c.Published(ctx, e.site.ID, "test.doc", e.site.DefaultLocale, "about")
	if err != nil {
		t.Fatal(err)
	}
	if got.Locale != "en" || len(got.Blocks) != 1 {
		t.Errorf("entry = %+v", got)
	}
}

func TestContentPutCommandErrors(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	valid := writeJSON(t, `{"type":"test.doc","slug":"a","status":"draft","fields":{"title":"A"}}`)
	invalid := writeJSON(t, `{"type":"test.doc","slug":"A","status":"draft","fields":{"title":"A"}}`)
	cases := map[string][]string{
		"no flags":     {"content", "put"},
		"unknown host": {"content", "put", "--host", "nope.localhost", "--file", valid},
		"missing file": {"content", "put", "--host", e.host, "--file", filepath.Join(t.TempDir(), "x.json")},
		"invalid slug": {"content", "put", "--host", e.host, "--file", invalid},
	}
	for name, args := range cases {
		if err := e.app.RunCommand(ctx, args); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
}

func TestContentPutFromStdin(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	var out bytes.Buffer
	e.c.stdout = &out
	e.c.stdin = strings.NewReader(`{"type":"test.doc","slug":"piped","status":"published",
		"fields":{"title":"Piped"}}`)

	if err := e.app.RunCommand(ctx, []string{"content", "put", "--host", e.host, "--file", "-"}); err != nil {
		t.Fatal(err)
	}
	if got, want := out.String(), "test.doc en/piped saved\n"; got != want {
		t.Errorf("stdout = %q, want %q", got, want)
	}
	if _, err := e.c.Published(ctx, e.site.ID, "test.doc", e.site.DefaultLocale, "piped"); err != nil {
		t.Fatal(err)
	}
}

func TestContentPutCreateOnly(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	var out bytes.Buffer
	e.c.stdout = &out
	first := writeJSON(t, `{"type":"test.doc","slug":"about","status":"published","fields":{"title":"First"}}`)
	second := writeJSON(t, `{"type":"test.doc","slug":"about","status":"published","fields":{"title":"Second"}}`)
	run := func(file string, extra ...string) error {
		args := append([]string{"content", "put", "--host", e.host, "--file", file}, extra...)
		return e.app.RunCommand(ctx, args)
	}
	title := func() string {
		got, err := e.c.Published(ctx, e.site.ID, "test.doc", "en", "about")
		if err != nil {
			t.Fatal(err)
		}
		return string(got.Fields)
	}

	if err := run(first); err != nil {
		t.Fatal(err)
	}
	err := run(second)
	if err == nil || !strings.Contains(err.Error(), "entry exists; use --force to overwrite") {
		t.Fatalf("second put err = %v, want entry exists", err)
	}
	if got := title(); got != `{"title":"First"}` {
		t.Errorf("fields after refused put = %s", got)
	}
	if err := run(second, "--force"); err != nil {
		t.Fatal(err)
	}
	if got := title(); got != `{"title":"Second"}` {
		t.Errorf("fields after --force = %s", got)
	}
}

func TestContentPutBlocksNotArray(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	for _, blocks := range []string{`null`, `{}`, `"x"`} {
		file := writeJSON(t, `{"type":"test.doc","slug":"a","status":"draft","fields":{"title":"A"},"blocks":`+blocks+`}`)
		err := e.app.RunCommand(ctx, []string{"content", "put", "--host", e.host, "--file", file})
		if err == nil {
			t.Errorf("blocks %s: want error", blocks)
		}
	}
	if _, err := e.c.get(ctx, selectEntry, e.site.ID, "test.doc", "en", "a"); !errors.Is(err, ErrNotFound) {
		t.Errorf("entry stored despite refused blocks: %v", err)
	}
}

func TestPutForceStamps(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	frozen := time.Date(2026, 11, 15, 10, 0, 0, 0, time.UTC)
	e.c.now = func() time.Time { return frozen } // the clock does not move between writes
	made, err := e.coll().Create(ctx, e.save("about", "[]"))
	if err != nil {
		t.Fatal(err)
	}
	if made.UpdatedBy == nil || *made.UpdatedBy != 7 {
		t.Fatalf("created updated_by = %v, want 7", made.UpdatedBy)
	}

	var out bytes.Buffer
	e.c.stdout = &out
	file := writeJSON(t, `{"type":"test.doc","slug":"about","status":"draft","fields":{"title":"CLI"}}`)
	if err := e.app.RunCommand(ctx, []string{"content", "put", "--host", e.host, "--file", file, "--force"}); err != nil {
		t.Fatal(err)
	}
	got, err := e.coll().Get(ctx, e.site.ID, made.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Version == made.Version || got.Version < made.Version {
		t.Errorf("version %q after --force, was %q: not bumped", got.Version, made.Version)
	}
	if got.UpdatedBy != nil {
		t.Errorf("updated_by = %d, want NULL for a CLI write", *got.UpdatedBy)
	}
	if got.CreatedBy == nil || *got.CreatedBy != 7 {
		t.Errorf("created_by = %v, want kept 7", got.CreatedBy)
	}
	// The CLI is another author: the API draft was kept as a checkpoint.
	cps := checkpoints(e.history(t, made.ID))
	if len(cps) != 1 || cps[0].CreatedBy == nil || *cps[0].CreatedBy != 7 || string(cps[0].Fields) != `{"title":"Hello"}` {
		t.Errorf("checkpoints = %+v, want the API draft by 7", cps)
	}
	// The old version is stale for the API now.
	in := e.save("about", "[]")
	in.Version = made.Version
	if _, err := e.coll().Update(ctx, made.ID, in); !errors.Is(err, module.ErrConflict) {
		t.Errorf("update with the pre-force version err = %v, want ErrConflict", err)
	}
}

// The CLI announces what it wrote through the same bus the admin API uses.
func TestContentPutCLIEmits(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	put := func(file string, extra ...string) {
		t.Helper()
		args := append([]string{"content", "put", "--host", e.host, "--file", file}, extra...)
		if err := e.app.RunCommand(ctx, args); err != nil {
			t.Fatal(err)
		}
	}
	e.c.stdout = &bytes.Buffer{}

	put(writeJSON(t, `{"type":"test.doc","slug":"draft","status":"draft","fields":{"title":"D"}}`))
	got := e.log.take()
	made, err := e.c.get(ctx, selectEntry, e.site.ID, "test.doc", "en", "draft")
	if err != nil {
		t.Fatal(err)
	}
	want := events.Event{Name: events.ContentSaved, SiteID: e.site.ID, Type: "test.doc", Doc: made.DocID, Entry: made.ID, Locale: "en"}
	if len(got) != 1 || got[0] != want || want.Entry == "" {
		t.Errorf("draft put events = %+v, want exactly %+v", got, want)
	}

	put(writeJSON(t, `{"type":"test.doc","slug":"live","status":"published","fields":{"title":"L"}}`))
	got = e.log.take()
	if len(got) != 2 || got[0].Name != events.ContentSaved || got[1].Name != events.ContentPublished ||
		got[0].Entry == "" || got[0].Entry != got[1].Entry || got[1].Type != "test.doc" || got[1].SiteID != e.site.ID {
		t.Errorf("published put events = %+v, want content.saved then content.published of one entry", got)
	}

	// A refused put announces nothing.
	if err := e.app.RunCommand(ctx, []string{"content", "put", "--host", e.host, "--file", writeJSON(t, `{"type":"test.doc","slug":"live","status":"published","fields":{"title":"L"}}`)}); err == nil {
		t.Fatal("create-only put over an existing entry: want error")
	}
	if got := e.log.take(); len(got) != 0 {
		t.Errorf("refused put emitted %+v", got)
	}
}
