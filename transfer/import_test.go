package transfer_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"openholm.com/core/module"
	"openholm.com/modules/transfer"
)

// linkToNewSite makes the first post link to the third one by a path of the old site: the target is written after
// the link, so only the link pass can make it a docref.
func linkToNewSite(lines []string) []string {
	return replaceIn(lines, "wp:post:120", `<p>Ми переїхали.</p>`,
		`<p>Ми переїхали. Див. <a href=\"/2019/06/novyi-sait\">новий сайт</a>.</p>`)
}

// replaceIn replaces old with repl on the line of key.
func replaceIn(lines []string, key, old, repl string) []string {
	out := slices.Clone(lines)
	for i, l := range out {
		if strings.Contains(l, `"key":"`+key+`"`) {
			if !strings.Contains(l, old) {
				panic("fixture line " + key + " has no " + old)
			}
			out[i] = strings.Replace(l, old, repl, 1)
		}
	}
	return out
}

func TestImportCreatesDrafts(t *testing.T) {
	e := newEnv(t, true)
	rep := e.importBundle(t, fixture(t, linkToNewSite), transfer.ImportOptions{})
	if rep.Created != 5 || rep.Updated != 0 || rep.Skipped != 0 || rep.Failed != 0 {
		t.Fatalf("counts = %d/%d/%d/%d, want 5 created; items %+v", rep.Created, rep.Updated, rep.Skipped, rep.Failed, rep.Items)
	}
	for _, it := range rep.Items {
		if it.Result != "created" || it.EntryID == "" {
			t.Errorf("item %+v, want created", it)
		}
	}

	// Drafts only: nothing of the test types is live.
	if n := e.count(t, `SELECT count(*) FROM content_entries WHERE site_id = ? AND type LIKE 'test.%'`, e.site.ID); n != 5 {
		t.Errorf("entries = %d, want 5", n)
	}
	if n := e.count(t, `SELECT count(*) FROM content_entries WHERE site_id = ? AND type LIKE 'test.%' AND status <> 'draft'`, e.site.ID); n != 0 {
		t.Errorf("%d entries are live", n)
	}

	// The uk original and its en translation are one document.
	ukDoc, _ := e.row(t, "wp:post:120")
	enDoc, _ := e.row(t, "wp:post:121")
	if ukDoc == "" || ukDoc != enDoc {
		t.Errorf("docs = %q, %q, want one", ukDoc, enDoc)
	}
	en := e.entry(t, postType, "wp:post:121")
	if en.Locale != "en" || en.Slug != "how-we-moved" {
		t.Errorf("translation = %s %s", en.Locale, en.Slug)
	}

	// Tags are created live, in both languages; an en tag got a uk row of the same title, which is reported.
	if n := e.count(t, `SELECT count(*) FROM content_entries WHERE site_id = ? AND type = 'taxonomy.test_tags'`, e.site.ID); n == 0 {
		t.Error("no tags were created")
	}
	if n := e.count(t, `SELECT count(*) FROM content_entries WHERE site_id = ? AND type = 'taxonomy.test_tags' AND status <> 'published'`, e.site.ID); n != 0 {
		t.Errorf("%d tags are not live", n)
	}
	uk := e.entry(t, postType, "wp:post:120")
	f := fields(t, uk)
	if tags, _ := f["tags"].([]any); len(tags) != 2 {
		t.Errorf("tags = %v, want 2 docs", f["tags"])
	}
	if !hasCode(item(t, rep, "wp:post:121").Problems, transfer.CodeTermDefault) {
		t.Errorf("en problems = %+v, want %s", item(t, rep, "wp:post:121").Problems, transfer.CodeTermDefault)
	}
	if len(rep.TermsCreated) == 0 {
		t.Error("TermsCreated is empty")
	}

	// The cover and the inline picture are in the library and used by the post.
	if n := e.count(t, `SELECT count(*) FROM core_media WHERE site_id = ? AND trashed_at IS NULL`, e.site.ID); n != 2 {
		t.Errorf("media = %d, want 2; problems %+v", n, item(t, rep, "wp:post:120").Problems)
	}
	cover, _ := f["cover"].(map[string]any)
	if pid, _ := cover["id"].(string); len(pid) != 12 || cover["alt"] != "Новий офіс" {
		t.Errorf("cover = %v", f["cover"])
	}
	if !strings.Contains(string(uk.Blocks), `"type":"image"`) {
		t.Errorf("blocks have no image: %s", uk.Blocks)
	}

	// The author ref is the author's document, shared by the translation.
	authorDoc, _ := e.row(t, "wp:author:2")
	if f["author"] != authorDoc || fields(t, en)["author"] != authorDoc {
		t.Errorf("author = %v / %v, want %s", f["author"], fields(t, en)["author"], authorDoc)
	}
	// The fixture's author has "name", a field the type does not know: it is dropped, and the missing title is an
	// issue of the draft; the author is imported all the same.
	ap := item(t, rep, "wp:author:2").Problems
	if !hasCode(ap, transfer.CodeUnknownField) || !hasCode(ap, transfer.CodeInvalidFields) {
		t.Errorf("author problems = %+v", ap)
	}

	// The link to a post written later is a docref.
	newDoc, _ := e.row(t, "wp:post:130")
	if want := fmt.Sprintf(`"docref":{"type":%q,"doc":%q}`, postType, newDoc); !strings.Contains(string(uk.Blocks), want) {
		t.Errorf("blocks = %s, want %s", uk.Blocks, want)
	}

	// Markdown is converted.
	md := e.entry(t, postType, "wp:post:130")
	if !strings.Contains(string(md.Blocks), `"marks":["strong"]`) {
		t.Errorf("markdown blocks = %s", md.Blocks)
	}

	// Every entry was announced.
	saved := e.rec.savedEntries()
	for _, key := range []string{"wp:author:2", "wp:post:120", "wp:post:121", "wp:post:130", "wp:page:7"} {
		_, id := e.row(t, key)
		if !slices.Contains(saved, id) {
			t.Errorf("%s (%s) was not announced", key, id)
		}
	}
}

func TestImportSlugTaken(t *testing.T) {
	e := newEnv(t, true)
	ctx := context.Background()
	// A page of the site already has the address of the fixture's page.
	if _, err := e.c.Collection(pageType).Create(ctx, module.SaveInput{SiteID: e.site.ID, Locale: "uk", Slug: "pro-nas", Fields: json.RawMessage(`{"title":"Old"}`)}); err != nil {
		t.Fatal(err)
	}
	rep := e.importBundle(t, fixture(t, nil), transfer.ImportOptions{})
	got := item(t, rep, "wp:page:7")
	if got.Result != "created" || !hasCode(got.Problems, transfer.CodeSlugTaken) {
		t.Fatalf("page = %+v", got)
	}
	if x := e.entry(t, pageType, "wp:page:7"); x.Slug != "pro-nas-2" {
		t.Errorf("slug = %q, want pro-nas-2", x.Slug)
	}
	// A re-run keeps the address it got, and says so again.
	rep = e.importBundle(t, fixture(t, nil), transfer.ImportOptions{})
	if got := item(t, rep, "wp:page:7"); got.Result != "unchanged" || !hasCode(got.Problems, transfer.CodeSlugTaken) || e.entry(t, pageType, "wp:page:7").Slug != "pro-nas-2" {
		t.Errorf("re-run: %+v", got)
	}
}

func TestImportStops(t *testing.T) {
	e := newEnv(t, true)
	calls := 0
	rep, err := e.tr.Import(context.Background(), fixture(t, nil), transfer.ImportOptions{SiteID: e.site.ID,
		ShouldStop: func() bool { calls++; return calls > 2 }})
	if !errors.Is(err, transfer.ErrStopped) {
		t.Fatalf("err = %v, want ErrStopped", err)
	}
	if rep.Created != 2 || len(rep.Items) != 2 {
		t.Errorf("report = %+v, want the 2 entries written before the stop", rep)
	}
	if n := e.count(t, `SELECT count(*) FROM transfer_items WHERE site_id = ?`, e.site.ID); n != 2 {
		t.Errorf("rows = %d, want 2", n)
	}
}

func TestImportDryRunWritesNothing(t *testing.T) {
	e := newEnv(t, true)
	rep := e.importBundle(t, fixture(t, linkToNewSite), transfer.ImportOptions{DryRun: true})
	if rep.Created != 5 || rep.Failed != 0 || rep.Skipped != 0 {
		t.Fatalf("counts = %d/%d/%d/%d; items %+v", rep.Created, rep.Updated, rep.Skipped, rep.Failed, rep.Items)
	}
	for _, it := range rep.Items {
		if it.Result != "would_create" || it.EntryID != "" {
			t.Errorf("item %+v, want would_create", it)
		}
	}
	if len(rep.TermsCreated) == 0 {
		t.Error("a dry run tells the terms it would create")
	}
	for _, q := range []string{
		`SELECT count(*) FROM content_entries WHERE site_id = ?`,
		`SELECT count(*) FROM core_media WHERE site_id = ?`,
		`SELECT count(*) FROM taxonomy_tree WHERE site_id = ?`,
		`SELECT count(*) FROM transfer_items WHERE site_id = ?`,
	} {
		if n := e.count(t, q, e.site.ID); n != 0 {
			t.Errorf("%s = %d, want 0", q, n)
		}
	}
	if len(e.rec.savedEntries()) != 0 {
		t.Error("a dry run announced a save")
	}
}

func TestImportTranslationBeforeOriginal(t *testing.T) {
	e := newEnv(t, true)
	b := fixture(t, func(lines []string) []string {
		// The en translation first, then a translation whose original is nowhere.
		out := []string{lines[2], lines[0], lines[1]}
		out = append(out, lines[3:]...)
		return append(out, `{"key":"wp:post:999","type":"test.post","locale":"en","translationOf":"wp:post:998","slug":"lost","fields":{"title":"Lost"}}`)
	})
	rep := e.importBundle(t, b, transfer.ImportOptions{})
	if rep.Created != 5 || rep.Skipped != 1 || rep.Failed != 0 {
		t.Fatalf("counts = %d/%d/%d/%d; items %+v", rep.Created, rep.Updated, rep.Skipped, rep.Failed, rep.Items)
	}
	ukDoc, _ := e.row(t, "wp:post:120")
	enDoc, _ := e.row(t, "wp:post:121")
	if ukDoc == "" || ukDoc != enDoc {
		t.Errorf("docs = %q, %q, want one", ukDoc, enDoc)
	}
	lost := item(t, rep, "wp:post:999")
	if lost.Result != "skipped" || !hasCode(lost.Problems, transfer.CodeMissingOriginal) {
		t.Errorf("lost = %+v", lost)
	}
	if doc, _ := e.row(t, "wp:post:999"); doc != "" {
		t.Error("the lost translation has a row")
	}
}

func TestImportRerunRespectsEdits(t *testing.T) {
	e := newEnv(t, true)
	ctx := context.Background()
	b := fixture(t, linkToNewSite)
	e.importBundle(t, b, transfer.ImportOptions{})
	ids := map[string]string{}
	for _, key := range []string{"wp:author:2", "wp:post:120", "wp:post:121", "wp:post:130", "wp:page:7"} {
		_, ids[key] = e.row(t, key)
	}
	countTest := func() int {
		return e.count(t, `SELECT count(*) FROM content_entries WHERE site_id = ? AND type LIKE 'test.%'`, e.site.ID)
	}

	// A second run of the same bundle finds every entry as it is.
	rep := e.importBundle(t, b, transfer.ImportOptions{})
	if rep.Unchanged != 5 || rep.Updated != 0 || rep.Created != 0 || rep.Skipped != 0 || rep.Failed != 0 {
		t.Fatalf("second run = %d/%d/%d/%d/%d; items %+v", rep.Created, rep.Updated, rep.Unchanged, rep.Skipped, rep.Failed, rep.Items)
	}
	if n := countTest(); n != 5 {
		t.Errorf("entries = %d after a re-run, want 5", n)
	}
	for key, id := range ids {
		if _, now := e.row(t, key); now != id {
			t.Errorf("%s moved from %s to %s", key, id, now)
		}
	}
	// The link pass found nothing to change: the docref is still there.
	newDoc, _ := e.row(t, "wp:post:130")
	if uk := e.entry(t, postType, "wp:post:120"); !strings.Contains(string(uk.Blocks), newDoc) {
		t.Errorf("docref lost on the re-run: %s", uk.Blocks)
	}

	// Someone edits a draft: the next run leaves it alone.
	coll := e.c.Collection(postType)
	x := e.entry(t, postType, "wp:post:130")
	f := fields(t, x)
	f["title"] = "Edited by hand"
	raw, _ := json.Marshal(f)
	if _, err := coll.Update(ctx, x.ID, module.SaveInput{SiteID: e.site.ID, Locale: x.Locale, Slug: x.Slug, Fields: raw, Blocks: x.Blocks, Version: x.Version, By: 1}); err != nil {
		t.Fatal(err)
	}
	rep = e.importBundle(t, b, transfer.ImportOptions{})
	got := item(t, rep, "wp:post:130")
	if got.Result != "skipped" || !hasCode(got.Problems, transfer.CodeEditedSince) || rep.Unchanged != 4 || rep.Skipped != 1 {
		t.Fatalf("after an edit: %+v; counts %d/%d/%d/%d/%d", got, rep.Created, rep.Updated, rep.Unchanged, rep.Skipped, rep.Failed)
	}
	if fields(t, e.entry(t, postType, "wp:post:130"))["title"] != "Edited by hand" {
		t.Error("the edited draft was overwritten")
	}

	// Force overwrites it.
	rep = e.importBundle(t, b, transfer.ImportOptions{Force: true})
	if got := item(t, rep, "wp:post:130"); got.Result != "updated" {
		t.Fatalf("with force: %+v", got)
	}
	if fields(t, e.entry(t, postType, "wp:post:130"))["title"] != "Новий сайт" {
		t.Error("force did not overwrite the edited draft")
	}

	// A new address alone is an edit too: the slug is part of the draft.
	x = e.entry(t, pageType, "wp:page:7")
	if _, err := e.c.Collection(pageType).Update(ctx, x.ID, module.SaveInput{SiteID: e.site.ID, Locale: x.Locale, Slug: "about-us", Fields: x.Fields, Blocks: x.Blocks, Version: x.Version, By: 1}); err != nil {
		t.Fatal(err)
	}
	rep = e.importBundle(t, b, transfer.ImportOptions{})
	if got := item(t, rep, "wp:page:7"); got.Result != "skipped" || !hasCode(got.Problems, transfer.CodeEditedSince) {
		t.Fatalf("after a slug edit: %+v", got)
	}
	if s := e.entry(t, pageType, "wp:page:7").Slug; s != "about-us" {
		t.Errorf("slug = %q, the edit was overwritten", s)
	}
	rep = e.importBundle(t, b, transfer.ImportOptions{Force: true})
	if got := item(t, rep, "wp:page:7"); got.Result != "updated" || e.entry(t, pageType, "wp:page:7").Slug != "pro-nas" {
		t.Fatalf("slug with force: %+v", got)
	}

	// A published entry: a new bundle title goes to its draft, the live copy keeps the old one.
	x = e.entry(t, postType, "wp:post:120")
	if _, err := coll.Publish(ctx, e.site.ID, x.ID, x.Version, "", 1); err != nil {
		t.Fatal(err)
	}
	b2 := fixture(t, func(lines []string) []string {
		return replaceIn(linkToNewSite(lines), "wp:post:120", `"title":"Як ми переїхали"`, `"title":"Як ми переїхали (нове)"`)
	})
	rep = e.importBundle(t, b2, transfer.ImportOptions{})
	if got := item(t, rep, "wp:post:120"); got.Result != "updated" {
		t.Fatalf("published entry: %+v", got)
	}
	x = e.entry(t, postType, "wp:post:120")
	if fields(t, x)["title"] != "Як ми переїхали (нове)" {
		t.Errorf("draft title = %v", fields(t, x)["title"])
	}
	var live map[string]any
	if x.Live == nil || json.Unmarshal(x.Live.Fields, &live) != nil || live["title"] != "Як ми переїхали" {
		t.Errorf("live = %+v", x.Live)
	}
	if n := countTest(); n != 5 {
		t.Errorf("entries = %d, want 5", n)
	}
}

func TestImportFetchesEachSourceOnce(t *testing.T) {
	e := newEnv(t, true)
	png, err := os.ReadFile(filepath.Join("testdata", "wp-small", "media", "2019", "cover.png"))
	if err != nil {
		t.Fatal(err)
	}
	hits := 0
	transfer.SetFromURL(e.tr, func(ctx context.Context, siteID int64, rawURL string, by int64) (string, bool, error) {
		hits++
		return transfer.MediaWriter(e.tr).Upload(ctx, siteID, "a.png", bytes.NewReader(png), by)
	})
	const img = `<img src=\"https://img.example.com/a.png\" alt=\"A\">`
	entries := `{"key":"a","type":"test.post","slug":"a","fields":{"title":"A"},"media":{"cover":{"src":"https://img.example.com/a.png"}},"html":"<p>one</p>` + img + `<p>two</p>` + img + `"}
{"key":"b","type":"test.post","slug":"b","fields":{"title":"B"},"html":"` + img + `"}
`
	b := readBundle(t, fstest.MapFS{
		"bundle.json":   {Data: []byte(`{"format":"openholm-bundle","version":1}`)},
		"entries.jsonl": {Data: []byte(entries)},
	})
	rep := e.importBundle(t, b, transfer.ImportOptions{})
	if rep.Created != 2 || rep.Failed != 0 {
		t.Fatalf("counts = %d/%d/%d/%d; items %+v", rep.Created, rep.Updated, rep.Skipped, rep.Failed, rep.Items)
	}
	if hits != 1 {
		t.Errorf("fetched %d times, want 1", hits)
	}
	if n := e.count(t, `SELECT count(*) FROM core_media WHERE site_id = ?`, e.site.ID); n != 1 {
		t.Errorf("media = %d, want 1", n)
	}
	a := e.entry(t, postType, "a")
	if n := strings.Count(string(a.Blocks), `"type":"image"`); n != 2 {
		t.Errorf("a has %d images, want 2: %s", n, a.Blocks)
	}
}

func TestImportFailedEntryLeavesNothing(t *testing.T) {
	e := newEnv(t, true)
	// The translation is created from its original, then its save is refused by the type's Check.
	b := fixture(t, func(lines []string) []string {
		return replaceIn(lines, "wp:post:121", `"summary":"A short note on the move."`, `"summary":"`+refused+`"`)
	})
	rep := e.importBundle(t, b, transfer.ImportOptions{})
	if rep.Created != 4 || rep.Failed != 1 {
		t.Fatalf("counts = %d/%d/%d/%d; items %+v", rep.Created, rep.Updated, rep.Skipped, rep.Failed, rep.Items)
	}
	got := item(t, rep, "wp:post:121")
	if got.Result != "failed" || !hasCode(got.Problems, transfer.CodeWriteFailed) || got.EntryID != "" {
		t.Errorf("failed item = %+v", got)
	}
	if doc, _ := e.row(t, "wp:post:121"); doc != "" {
		t.Error("the failed entry has a transfer_items row")
	}
	ukDoc, _ := e.row(t, "wp:post:120")
	if n := e.count(t, `SELECT count(*) FROM content_entries WHERE site_id = ? AND doc_id = ?`, e.site.ID, ukDoc); n != 1 {
		t.Errorf("the document has %d rows (trash included), want the original only", n)
	}
	// The original was not touched by the clean-up.
	if uk := e.entry(t, postType, "wp:post:120"); uk.Locale != "uk" {
		t.Errorf("original = %+v", uk)
	}
}

func TestImportWithoutTaxonomy(t *testing.T) {
	e := newEnv(t, false)
	rep := e.importBundle(t, fixture(t, nil), transfer.ImportOptions{})
	if rep.Created != 5 || rep.Failed != 0 {
		t.Fatalf("counts = %d/%d/%d/%d; items %+v", rep.Created, rep.Updated, rep.Skipped, rep.Failed, rep.Items)
	}
	for _, key := range []string{"wp:post:120", "wp:post:121", "wp:post:130"} {
		if !hasCode(item(t, rep, key).Problems, transfer.CodeTermsUnavailable) {
			t.Errorf("%s problems = %+v, want %s", key, item(t, rep, key).Problems, transfer.CodeTermsUnavailable)
		}
	}
	if n := e.count(t, `SELECT count(*) FROM content_entries WHERE site_id = ? AND type LIKE 'taxonomy.%'`, e.site.ID); n != 0 {
		t.Errorf("%d terms were created", n)
	}
	if _, ok := fields(t, e.entry(t, postType, "wp:post:120"))["tags"]; ok {
		t.Error("the post has tags")
	}
}

func TestImportCommand(t *testing.T) {
	e := newEnv(t, true)
	ctx := context.Background()
	dir := writeDir(t, fixtureFS(t, func(lines []string) []string {
		return replaceIn(lines, "wp:post:121", `"summary":"A short note on the move."`, `"summary":"`+refused+`"`)
	}))
	site := strconv.FormatInt(e.site.ID, 10)

	if err := e.app.RunCommand(ctx, []string{"import", "--site", site, "--file", dir, "--dry-run"}); err != nil {
		t.Fatalf("dry run: %v", err)
	}
	if n := e.count(t, `SELECT count(*) FROM transfer_items`); n != 0 {
		t.Errorf("the dry run wrote %d rows", n)
	}
	if out := e.out.String(); !strings.HasPrefix(out, "would create 5 · would update 0 · unchanged 0 · skipped 0 · failed 0\n") {
		t.Errorf("dry run out = %q", out)
	}
	e.out.Reset()

	err := e.app.RunCommand(ctx, []string{"import", "--site", site, "--file", dir})
	if err == nil {
		t.Fatal("a failed entry must fail the command")
	}
	out := e.out.String()
	if !strings.HasPrefix(out, "created 4 · updated 0 · unchanged 0 · skipped 0 · failed 1\n") {
		t.Errorf("out = %q", out)
	}
	if !strings.Contains(out, "wp:post:121: failed ["+transfer.CodeWriteFailed+"] ") {
		t.Errorf("out has no line for the failed entry: %q", out)
	}
	if err := e.app.RunCommand(ctx, []string{"import", "--site", site}); err == nil {
		t.Error("no --file: want an error")
	}
}

func TestImportCancelStopsAndLeavesNoOrphan(t *testing.T) {
	e := newEnv(t, true)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// The context ends right after the second entry was written: the write of its transfer_items row fails, and the
	// compensation must still run, on a context that is not cancelled.
	var second string
	e.rec.onSaved = func(id string) {
		e.rec.mu.Lock()
		n := len(e.rec.saved)
		e.rec.mu.Unlock()
		if n == 2 {
			second = id
			cancel()
		}
	}
	rep, err := e.tr.Import(ctx, fixture(t, nil), transfer.ImportOptions{SiteID: e.site.ID})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if rep.Created != 1 || rep.Failed != 1 || len(rep.Items) != 2 {
		t.Errorf("report = %d created, %d failed, %d items; want 1, 1, 2 (the rest was not attempted): %+v",
			rep.Created, rep.Failed, len(rep.Items), rep.Items)
	}
	if n := e.count(t, `SELECT count(*) FROM content_entries WHERE site_id = ? AND type LIKE 'test.%'`, e.site.ID); n != 1 {
		t.Errorf("entries = %d, want the first one only (no orphan)", n)
	}
	if n := e.count(t, `SELECT count(*) FROM transfer_items WHERE site_id = ?`, e.site.ID); n != 1 {
		t.Errorf("rows = %d, want 1", n)
	}
	// content.saved followed the write itself, not the row of the item, so the removed entry was announced too.
	if !slices.Contains(e.rec.savedEntries(), second) {
		t.Errorf("no content.saved for the entry %s that was written and removed", second)
	}
}

func TestImportDeletedEntryIsNotReferenced(t *testing.T) {
	e := newEnv(t, true)
	ctx := context.Background()
	b := fixture(t, nil)
	e.importBundle(t, b, transfer.ImportOptions{})
	authorDoc, authorID := e.row(t, "wp:author:2")
	author := e.entry(t, authorType, "wp:author:2")
	if _, _, err := e.c.Collection(authorType).DeleteDocument(ctx, e.site.ID, authorID, author.Version, 0); err != nil {
		t.Fatal(err)
	}

	rep := e.importBundle(t, b, transfer.ImportOptions{})
	got := item(t, rep, "wp:author:2")
	if got.Result != "skipped" || !hasCode(got.Problems, transfer.CodeEditedSince) || !strings.Contains(got.Problems[0].Message, "deleted") {
		t.Fatalf("author = %+v", got)
	}
	// The post that named the author no longer points at the deleted document.
	post := e.entry(t, postType, "wp:post:120")
	if strings.Contains(string(post.Fields), authorDoc) {
		t.Errorf("the post still references the deleted author: %s", post.Fields)
	}
	if !hasCode(item(t, rep, "wp:post:120").Problems, transfer.CodeRefMissing) {
		t.Errorf("post problems = %+v, want ref_missing", item(t, rep, "wp:post:120").Problems)
	}
}

func TestImportUnchangedEntriesAreNotWritten(t *testing.T) {
	e := newEnv(t, true)
	b := fixture(t, linkToNewSite)
	e.importBundle(t, b, transfer.ImportOptions{})
	keys := []string{"wp:author:2", "wp:post:120", "wp:post:121", "wp:post:130", "wp:page:7"}
	types := map[string]string{"wp:author:2": authorType, "wp:page:7": pageType}
	typeOf := func(key string) string {
		if typ, ok := types[key]; ok {
			return typ
		}
		return postType
	}
	versions := map[string]string{}
	for _, key := range keys {
		versions[key] = e.entry(t, typeOf(key), key).Version
	}
	saved := len(e.rec.savedEntries())

	// The same bundle: a dry run and a run both say unchanged, and nothing is written.
	for _, dry := range []bool{true, false} {
		rep := e.importBundle(t, b, transfer.ImportOptions{DryRun: dry})
		if rep.Unchanged != 5 || rep.Updated != 0 || rep.Created != 0 {
			t.Fatalf("dry %v: counts %d/%d/%d; items %+v", dry, rep.Created, rep.Updated, rep.Unchanged, rep.Items)
		}
		for _, it := range rep.Items {
			if it.Result != transfer.ResultUnchanged {
				t.Errorf("dry %v: %+v, want unchanged", dry, it)
			}
		}
	}
	for _, key := range keys {
		if v := e.entry(t, typeOf(key), key).Version; v != versions[key] {
			t.Errorf("%s was written: version %s, was %s", key, v, versions[key])
		}
	}
	if n := len(e.rec.savedEntries()); n != saved {
		t.Errorf("%d saves announced for unchanged entries", n-saved)
	}

	// One title changed: only that entry would update, and does.
	b2 := fixture(t, func(lines []string) []string {
		return replaceIn(linkToNewSite(lines), "wp:page:7", `"title":"Про нас"`, `"title":"Про нас (нове)"`)
	})
	for _, dry := range []bool{true, false} {
		rep := e.importBundle(t, b2, transfer.ImportOptions{DryRun: dry})
		want := transfer.ResultUpdated
		if dry {
			want = transfer.ResultWouldUpdate
		}
		if got := item(t, rep, "wp:page:7"); got.Result != want || rep.Updated != 1 || rep.Unchanged != 4 {
			t.Fatalf("dry %v: page = %+v; counts %d/%d/%d", dry, got, rep.Created, rep.Updated, rep.Unchanged)
		}
		if !dry {
			var out bytes.Buffer
			rep.Write(&out, false)
			if !strings.HasPrefix(out.String(), "created 0 · updated 1 · unchanged 4 · skipped 0 · failed 0\n") {
				t.Errorf("out = %q", out.String())
			}
		}
	}
}

// bundleOf reads a bundle of the given lines of entries.jsonl, without files.
func bundleOf(t *testing.T, entries ...string) transfer.Bundle {
	t.Helper()
	return readBundle(t, fstest.MapFS{
		"bundle.json":   {Data: []byte(`{"format":"openholm-bundle","version":1}`)},
		"entries.jsonl": {Data: []byte(strings.Join(entries, "\n") + "\n")},
	})
}

func TestImportUpgradesHTTPPictures(t *testing.T) {
	e := newEnv(t, true)
	host := &oldHost{}
	host.install(t, e)
	b := bundleOf(t,
		`{"key":"a","type":"test.post","slug":"a","fields":{"title":"A"},"media":{"cover":{"src":"http://img.example.com/a.png"}},"html":"<p>one</p><img src=\"http://img.example.com/b.png\">"}`)
	rep := e.importBundle(t, b, transfer.ImportOptions{})
	got := item(t, rep, "a")
	if got.Result != transfer.ResultCreated || hasCode(got.Problems, transfer.CodeMediaFailed) || !hasCode(got.Problems, transfer.CodeHTTPUpgraded) {
		t.Fatalf("a = %+v, want created with http_upgraded", got)
	}
	if cover, body := e.pictures(t, "a"); cover == "" || !strings.Contains(body, `"type":"image"`) {
		t.Errorf("cover %q, body %s", cover, body)
	}
	if host.hits != 2 {
		t.Errorf("fetches = %d, want 2", host.hits)
	}

	// The https address fails too: then the picture is lost.
	e2 := newEnv(t, true)
	down := &oldHost{down: true}
	down.install(t, e2)
	got = item(t, e2.importBundle(t, b, transfer.ImportOptions{}), "a")
	if !hasCode(got.Problems, transfer.CodeHTTPUpgraded) || !hasCode(got.Problems, transfer.CodeMediaFailed) {
		t.Errorf("host down: %+v, want http_upgraded and media_failed", got)
	}
}

func TestImportPercentEncodedSlug(t *testing.T) {
	e := newEnv(t, true)
	b := bundleOf(t,
		`{"key":"a","type":"test.page","slug":"%d1%8f%d0%ba-%d0%bc%d0%b8-%d0%bf%d0%b5%d1%80%d0%b5%d1%97%d1%85%d0%b0%d0%bb%d0%b8","fields":{"title":"A"}}`,
		`{"key":"b","type":"test.page","slug":"hello%20world","fields":{"title":"B"}}`,
		`{"key":"c","type":"test.page","slug":"plain%2Dslug","fields":{"title":"C"}}`)
	rep := e.importBundle(t, b, transfer.ImportOptions{})
	if rep.Created != 3 {
		t.Fatalf("items %+v", rep.Items)
	}
	for key, want := range map[string]string{"a": "iak-my-pereikhaly", "b": "hello-world", "c": "plain-slug"} {
		if got := e.entry(t, pageType, key).Slug; got != want {
			t.Errorf("%s slug = %q, want %q", key, got, want)
		}
	}
}

func TestImportLinksIgnoreWWW(t *testing.T) {
	e := newEnv(t, true)
	b := bundleOf(t,
		`{"key":"a","type":"test.page","slug":"a","source":"https://www.old.example.com/a/","fields":{"title":"A"},"html":"<p><a href=\"https://WWW.old.example.com/b/\">b</a></p>"}`,
		`{"key":"b","type":"test.page","slug":"b","source":"https://old.example.com/b/","fields":{"title":"B"},"html":"<p><a href=\"https://old.example.com/a\">a</a></p>"}`)
	e.importBundle(t, b, transfer.ImportOptions{})
	for from, to := range map[string]string{"a": "b", "b": "a"} {
		doc, _ := e.row(t, to)
		if blocks := string(e.entry(t, pageType, from).Blocks); !strings.Contains(blocks, `"doc":"`+doc+`"`) {
			t.Errorf("%s does not link to %s (%s): %s", from, to, doc, blocks)
		}
	}
}

func TestImportDropsOnlyTheBadTerm(t *testing.T) {
	e := newEnv(t, true)
	bad := strings.Repeat("x", 2001) // longer than a term name may be
	b := bundleOf(t, `{"key":"a","type":"test.post","slug":"a","fields":{"title":"A"},"terms":{"tags":["good","`+bad+`","fine"]}}`)
	for _, dry := range []bool{true, false} {
		rep := e.importBundle(t, b, transfer.ImportOptions{DryRun: dry})
		got := item(t, rep, "a")
		n := 0
		for _, p := range got.Problems {
			if p.Code == transfer.CodeTermsUnavailable {
				n++
				if !strings.Contains(p.Message, "xxxx") {
					t.Errorf("dry %v: the problem does not name the term: %s", dry, p.Message)
				}
			}
		}
		if n != 1 || len(rep.TermsCreated) != 2 {
			t.Errorf("dry %v: %+v, terms %v; want one terms_unavailable and two new terms", dry, got.Problems, rep.TermsCreated)
		}
	}
	if tags, _ := fields(t, e.entry(t, postType, "a"))["tags"].([]any); len(tags) != 2 {
		t.Errorf("tags = %v, want the two good ones", tags)
	}
}
