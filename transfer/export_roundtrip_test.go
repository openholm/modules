package transfer_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"openholm.com/core/module"
	"openholm.com/core/site"
	"openholm.com/modules/transfer"
)

// newSite adds a site with the languages of the test site (uk, the default, and en) to the app of e and returns e
// on it.
func (e env) newSite(t *testing.T, name, host string) env {
	t.Helper()
	ctx := context.Background()
	st, err := e.app.Sites().Create(ctx, site.CreateInput{Name: name, Host: host, DefaultLocale: "uk", Theme: "plain"})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.app.AddLocale(ctx, st.ID, "en"); err != nil {
		t.Fatal(err)
	}
	if e.site, err = e.app.Sites().ByID(ctx, st.ID); err != nil {
		t.Fatal(err)
	}
	return e
}

// export writes the bundle of the site of e to a zip file and opens it.
func (e env) export(t *testing.T) (transfer.Report, transfer.Bundle) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "export.zip")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	rep, err := e.tr.Export(context.Background(), e.site.ID, f)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		t.Fatal(err)
	}
	b, problems, closer, err := transfer.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closer.Close() })
	if len(problems) > 0 {
		t.Fatalf("problems reading the export: %+v", problems)
	}
	return rep, b
}

// bundleItem is the item of b with key.
func bundleItem(t *testing.T, b transfer.Bundle, key string) transfer.Item {
	t.Helper()
	for _, it := range b.Items {
		if it.Key == key {
			return it
		}
	}
	t.Fatalf("no bundle item %q", key)
	return transfer.Item{}
}

// fileBytes reads the original of the file pid of the site of e.
func (e env) fileBytes(t *testing.T, pid string) []byte {
	t.Helper()
	body, _, err := transfer.MediaWriter(e.tr).Open(context.Background(), e.site.ID, pid)
	if err != nil {
		t.Fatalf("open %s: %v", pid, err)
	}
	defer body.Close()
	data, err := io.ReadAll(body)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// termTitles are the titles of the terms (doc ids) in locale on the site of e.
func (e env) termTitles(t *testing.T, docs any, locale string) []string {
	t.Helper()
	list, _ := docs.([]any)
	var out []string
	for _, d := range list {
		var raw string
		err := e.db.QueryRowContext(context.Background(),
			`SELECT fields FROM content_entries WHERE site_id = ? AND doc_id = ? AND locale = ?`, e.site.ID, d, locale).Scan(&raw)
		if err != nil {
			t.Fatalf("term %v: %v", d, err)
		}
		var f struct {
			Title string `json:"title"`
		}
		_ = json.Unmarshal([]byte(raw), &f)
		out = append(out, f.Title)
	}
	return out
}

var pidRe = regexp.MustCompile(`"[0-9a-f]{12}"`)

// canonBlocks is blocks without the block ids and with every pid and doc id of the site of a replaced by the one of
// b, by the byte-equal file and by the bundle key: equal bodies of two sites compare equal.
func canonBlocks(t *testing.T, raw json.RawMessage, repl map[string]string) string {
	t.Helper()
	var bs []map[string]any
	if err := json.Unmarshal(raw, &bs); err != nil {
		t.Fatal(err)
	}
	for _, b := range bs {
		delete(b, "id")
	}
	out, _ := json.Marshal(bs)
	s := string(out)
	for from, to := range repl {
		s = strings.ReplaceAll(s, from, to)
	}
	return s
}

func TestExportRoundTrip(t *testing.T) {
	a := newEnv(t, true)
	ctx := context.Background()
	// The new-site post links to a file of the bundle: a mediaref span.
	edit := func(lines []string) []string {
		lines = linkToNewSite(lines)
		return replaceIn(lines, "wp:post:130", `"markdown":"Запустили **новий** сайт."`,
			`"html":"<p>Запустили новий сайт. <a href=\"media/2019/inline.png\">Фото</a>.</p>"`)
	}
	if rep := a.importBundle(t, fixture(t, edit), transfer.ImportOptions{}); rep.Failed > 0 {
		t.Fatalf("import into A: %+v", rep.Items)
	}

	// A social image in the seo object: a media value the core finds by its schema below a top-level field.
	coll := a.c.Collection(postType)
	post := a.entry(t, postType, "wp:post:120")
	f := fields(t, post)
	cover, _ := f["cover"].(map[string]any)
	f["seo"] = map[string]any{"title": "Як ми переїхали", "image": map[string]any{"id": cover["id"], "alt": "Соцмережі"}}
	fj, _ := json.Marshal(f)
	post, err := coll.Update(ctx, post.ID, module.SaveInput{SiteID: a.site.ID, Locale: post.Locale, Slug: post.Slug,
		Fields: fj, Blocks: post.Blocks, Version: post.Version})
	if err != nil {
		t.Fatal(err)
	}
	if post, err = coll.Publish(ctx, a.site.ID, post.ID, post.Version, "", 0); err != nil {
		t.Fatal(err)
	}
	// A trashed entry is not exported.
	page := a.entry(t, pageType, "wp:page:7")
	if _, err := a.c.Collection(pageType).Delete(ctx, a.site.ID, page.ID, page.Version, 0); err != nil {
		t.Fatal(err)
	}

	rep, b := a.export(t)
	if rep.Exported != 4 || len(b.Items) != 4 {
		t.Fatalf("exported %d, bundle %d items, want 4; report %+v", rep.Exported, len(b.Items), rep.Items)
	}
	for _, it := range rep.Items {
		if it.Result != transfer.ResultExported || len(it.Problems) > 0 {
			t.Errorf("export item %+v", it)
		}
	}
	if b.Site != "http://t.localhost" {
		t.Errorf("bundle site = %q", b.Site)
	}
	wpKeys := []string{"wp:author:2", "wp:post:120", "wp:post:121", "wp:post:130"}
	typeOf := map[string]string{"wp:author:2": authorType}
	keyOf := map[string]string{} // fixture key -> export key
	for _, k := range wpKeys {
		typ := typeOf[k]
		if typ == "" {
			typ = postType
		}
		typeOf[k] = typ
		x := a.entry(t, typ, k)
		keyOf[k] = "openholm:" + x.DocID + ":" + x.Locale
	}
	for _, it := range b.Items {
		if strings.HasPrefix(it.Type, "taxonomy.") || !strings.HasPrefix(it.Key, "openholm:") {
			t.Errorf("bundle item %s of %s", it.Key, it.Type)
		}
	}
	uk := bundleItem(t, b, keyOf["wp:post:120"])
	if uk.Source != "http://t.localhost/posts/yak-my-pereikhaly" {
		t.Errorf("source = %q, want the live address", uk.Source)
	}
	if src := bundleItem(t, b, keyOf["wp:post:130"]).Source; src != "" {
		t.Errorf("source of a draft = %q, want none", src)
	}
	if got := bundleItem(t, b, keyOf["wp:post:121"]).TranslationOf; got != keyOf["wp:post:120"] {
		t.Errorf("translationOf = %q, want %q", got, keyOf["wp:post:120"])
	}
	if !slices.Equal(uk.Terms["tags"], []string{"переїзд", "новини"}) {
		t.Errorf("terms = %v", uk.Terms)
	}
	if !slices.Equal(uk.Refs["author"], []string{keyOf["wp:author:2"]}) {
		t.Errorf("refs = %v", uk.Refs)
	}
	if c := uk.Media["cover"]; !strings.HasPrefix(c.Src, "media/") || c.Alt != "Новий офіс" {
		t.Errorf("media = %+v", uk.Media)
	}

	// Into another site: the same documents, as drafts.
	bs := a.newSite(t, "B", "b.localhost")
	repB := bs.importBundle(t, b, transfer.ImportOptions{})
	if repB.Failed > 0 || repB.Skipped > 0 || repB.Created != 4 {
		t.Fatalf("import into B: %+v", repB.Items)
	}
	for _, it := range repB.Items {
		for _, p := range it.Problems {
			// The fixture's author has no title: an issue of its draft in A, and in B. Terms travel by name in each
			// language: the en tags are new in B, as they were in A.
			switch {
			case p.Code == transfer.CodeInvalidFields && it.Key == keyOf["wp:author:2"]:
			case p.Code == transfer.CodeTermDefault && it.Key == keyOf["wp:post:121"]:
			default:
				t.Errorf("B problem %s: %+v", it.Key, p)
			}
		}
	}
	if n := bs.count(t, `SELECT count(*) FROM transfer_items WHERE site_id = ? AND key NOT LIKE 'openholm:%'`, bs.site.ID); n != 0 {
		t.Errorf("%d transfer_items keys are not openholm: keys", n)
	}
	if n := bs.count(t, `SELECT count(*) FROM content_entries WHERE site_id = ? AND type LIKE 'test.%' AND status <> 'draft'`, bs.site.ID); n != 0 {
		t.Errorf("%d entries of B are live", n)
	}

	// The files of A and B by bytes, and the docs of A and B by key: what the bodies may differ in.
	repl := map[string]string{}
	var pidsA, pidsB []string
	for _, q := range []struct {
		e    env
		pids *[]string
	}{{a, &pidsA}, {bs, &pidsB}} {
		rows, err := q.e.db.QueryContext(ctx, `SELECT pid FROM core_media WHERE site_id = ? AND trashed_at IS NULL`, q.e.site.ID)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var p string
			if err := rows.Scan(&p); err != nil {
				t.Fatal(err)
			}
			*q.pids = append(*q.pids, p)
		}
		rows.Close()
	}
	if len(pidsB) != len(pidsA) {
		t.Errorf("files of B = %d, want %d", len(pidsB), len(pidsA))
	}
	for _, pa := range pidsA {
		for _, pb := range pidsB {
			if bytes.Equal(a.fileBytes(t, pa), bs.fileBytes(t, pb)) {
				repl[`"`+pa+`"`] = `"` + pb + `"`
			}
		}
	}
	bEntries := map[string]module.Entry{}
	for _, k := range wpKeys {
		xa := a.entry(t, typeOf[k], k)
		xb := bs.entry(t, typeOf[k], keyOf[k])
		bEntries[k] = xb
		repl[`"`+xa.DocID+`"`] = `"` + xb.DocID + `"`
	}
	for _, k := range wpKeys {
		xa, xb := a.entry(t, typeOf[k], k), bEntries[k]
		if xb.Status != "draft" || xb.Locale != xa.Locale || xb.Slug != xa.Slug {
			t.Errorf("%s in B: %s %s %s, want a draft %s %s", k, xb.Status, xb.Locale, xb.Slug, xa.Locale, xa.Slug)
		}
		fa, fb := fields(t, xa), fields(t, xb)
		if fa["title"] != fb["title"] || fa["summary"] != fb["summary"] {
			t.Errorf("%s fields in B = %v, want %v", k, fb, fa)
		}
		if ca, cb := canonBlocks(t, xa.Blocks, repl), canonBlocks(t, xb.Blocks, nil); ca != cb {
			t.Errorf("%s blocks in B =\n%s\nwant\n%s", k, cb, ca)
		}
		if got, want := bs.termTitles(t, fb["tags"], xb.Locale), a.termTitles(t, fa["tags"], xa.Locale); !slices.Equal(got, want) {
			t.Errorf("%s tags in B = %v, want %v", k, got, want)
		}
	}
	// The translation link and the shared author.
	if bEntries["wp:post:121"].DocID != bEntries["wp:post:120"].DocID {
		t.Error("the en post is not a translation of the uk one in B")
	}
	fb := fields(t, bEntries["wp:post:120"])
	if fb["author"] != bEntries["wp:author:2"].DocID {
		t.Errorf("author in B = %v, want %s", fb["author"], bEntries["wp:author:2"].DocID)
	}
	// The cover and the social image are B's files with A's bytes.
	coverB, _ := fb["cover"].(map[string]any)
	pidB, _ := coverB["id"].(string)
	if pidB == "" || !bytes.Equal(bs.fileBytes(t, pidB), a.fileBytes(t, cover["id"].(string))) || coverB["alt"] != "Новий офіс" {
		t.Errorf("cover in B = %v", fb["cover"])
	}
	seoB, _ := fb["seo"].(map[string]any)
	img, _ := seoB["image"].(map[string]any)
	if img["id"] != pidB || img["alt"] != "Соцмережі" {
		t.Errorf("seo in B = %v, want the image %s", fb["seo"], pidB)
	}
	// The docref between the two posts names B's document; the mediaref is B's file.
	want := `"docref":{"doc":"` + bEntries["wp:post:130"].DocID + `","type":"` + postType + `"}`
	if got := canonBlocks(t, bEntries["wp:post:120"].Blocks, nil); !strings.Contains(got, want) {
		t.Errorf("uk post blocks in B = %s, want %s", got, want)
	}
	if got := string(bEntries["wp:post:130"].Blocks); !strings.Contains(got, `"mediaref":{"id":"`) || !pidRe.MatchString(got) {
		t.Errorf("new-site post blocks in B = %s, want a mediaref", got)
	}
}

// problemsOf are the codes of the problems of the export report item of key.
func problemsOf(t *testing.T, rep transfer.Report, key string) []string {
	t.Helper()
	var out []string
	for _, p := range item(t, rep, key).Problems {
		out = append(out, p.Code)
	}
	slices.Sort(out)
	return out
}

func TestExportReportsWhatCannotTravel(t *testing.T) {
	a := newEnv(t, false) // transfer without the taxonomy
	ctx := context.Background()
	if rep := a.importBundle(t, fixture(t, linkToNewSite), transfer.ImportOptions{}); rep.Failed > 0 {
		t.Fatalf("import: %+v", rep.Items)
	}
	coll := a.c.Collection(postType)
	post := a.entry(t, postType, "wp:post:120")
	f := fields(t, post)
	f["tags"] = []string{"0123456789abcdef"}                         // terms the export cannot name without the taxonomy
	f["cover"] = map[string]any{"id": "0123456789ab", "alt": "Нема"} // a file not in the library
	fj, _ := json.Marshal(f)
	var bs []map[string]any
	if err := json.Unmarshal(post.Blocks, &bs); err != nil {
		t.Fatal(err)
	}
	// The address of a file of the site in a plain link: nothing marks it as a file.
	bs = append(bs, map[string]any{"type": "paragraph", "data": map[string]any{
		"spans": []any{map[string]any{"text": "файл", "href": "/_media/0123456789ab/x.png"}}}})
	bj, _ := json.Marshal(bs)
	if _, err := coll.Update(ctx, post.ID, module.SaveInput{SiteID: a.site.ID, Locale: post.Locale, Slug: post.Slug,
		Fields: fj, Blocks: bj, Version: post.Version}); err != nil {
		t.Fatal(err)
	}
	// The author and the linked post are trashed: the reference and the link name documents not exported.
	for _, x := range []struct{ typ, key string }{{authorType, "wp:author:2"}, {postType, "wp:post:130"}} {
		e := a.entry(t, x.typ, x.key)
		if _, _, err := a.c.Collection(x.typ).DeleteDocument(ctx, a.site.ID, e.ID, e.Version, 0); err != nil {
			t.Fatal(err)
		}
	}

	rep, b := a.export(t)
	if rep.Exported != 3 {
		t.Fatalf("exported %d, want the two posts and the page; %+v", rep.Exported, rep.Items)
	}
	key := "openholm:" + post.DocID + ":uk"
	want := []string{transfer.CodeMediaNotExported, transfer.CodeMediaNotExported, transfer.CodeRefMissing,
		transfer.CodeRefMissing, transfer.CodeTermsUnavailable}
	if got := problemsOf(t, rep, key); !slices.Equal(got, want) {
		t.Errorf("problems = %v, want %v; %+v", got, want, item(t, rep, key).Problems)
	}
	it := bundleItem(t, b, key)
	if it.Terms != nil || it.Refs != nil || it.Media != nil {
		t.Errorf("terms %v refs %v media %v, want none", it.Terms, it.Refs, it.Media)
	}
	// The link to the trashed post keeps its text without the link.
	if strings.Contains(string(it.Blocks), "docref") || !strings.Contains(string(it.Blocks), `"text":"новий сайт"`) {
		t.Errorf("blocks = %s, want the link text without the docref", it.Blocks)
	}
	// The translation does not carry the shared author: nothing is reported for it.
	if got := problemsOf(t, rep, "openholm:"+post.DocID+":en"); len(got) != 0 {
		t.Errorf("en problems = %v, want none", got)
	}
}

func TestImportNativeDocref(t *testing.T) {
	e := newEnv(t, true)
	lines := []string{
		`{"key":"a","type":"` + postType + `","slug":"a","fields":{"title":"A"},"blocks":[{"type":"paragraph","data":{"spans":[` +
			`{"text":"до Б","docref":{"type":"` + postType + `","doc":"b"}},{"text":" і нікуди","docref":{"type":"` + postType + `","doc":"nope"}}]}}]}`,
		`{"key":"b","type":"` + postType + `","slug":"b","fields":{"title":"B"}}`,
	}
	fsys := fstest.MapFS{
		"bundle.json":   {Data: []byte(`{"format":"openholm-bundle","version":1}`)},
		"entries.jsonl": {Data: []byte(strings.Join(lines, "\n") + "\n")},
	}
	rep := e.importBundle(t, readBundle(t, fsys), transfer.ImportOptions{})
	if rep.Created != 2 {
		t.Fatalf("report %+v", rep.Items)
	}
	if got := problemsOf(t, rep, "a"); !slices.Equal(got, []string{transfer.CodeRefMissing}) {
		t.Errorf("problems of a = %+v", item(t, rep, "a").Problems)
	}
	bDoc, _ := e.row(t, "b")
	blocks := string(e.entry(t, postType, "a").Blocks)
	if want := `{"docref":{"doc":"` + bDoc + `","type":"` + postType + `"},"text":"до Б"}`; !strings.Contains(blocks, want) {
		t.Errorf("blocks = %s, want %s", blocks, want)
	}
	if !strings.Contains(blocks, `{"text":" і нікуди"}`) {
		t.Errorf("blocks = %s, want the text of the dead link", blocks)
	}
}

func TestExportCommand(t *testing.T) {
	e := newEnv(t, true)
	ctx := context.Background()
	e.importBundle(t, fixture(t, nil), transfer.ImportOptions{})
	dir := t.TempDir()
	out := filepath.Join(dir, "site.zip")
	if err := e.app.RunCommand(ctx, []string{"export", "--site", "T", "--out", out}); err != nil {
		t.Fatal(err)
	}
	if got := e.out.String(); !strings.HasPrefix(got, "exported 5 entries to "+out+"\n") {
		t.Errorf("out = %q", got)
	}
	b, problems, closer, err := transfer.Open(out)
	if err != nil {
		t.Fatal(err)
	}
	closer.Close()
	if len(problems) > 0 || len(b.Items) != 5 {
		t.Errorf("bundle: %d items, problems %+v", len(b.Items), problems)
	}
	// The written manifest carries the current format name.
	zr, err := zip.OpenReader(out)
	if err != nil {
		t.Fatal(err)
	}
	mf, err := zr.Open("bundle.json")
	if err != nil {
		t.Fatal(err)
	}
	mraw, _ := io.ReadAll(mf)
	zr.Close()
	if !strings.Contains(string(mraw), `"format":"openholm-bundle"`) {
		t.Errorf("bundle.json = %s, want format openholm-bundle", mraw)
	}
	// Only the bundle is left: the file it was written to first is gone.
	if names, _ := os.ReadDir(dir); len(names) != 1 {
		t.Errorf("files = %v, want the bundle only", names)
	}
	if err := e.app.RunCommand(ctx, []string{"export", "--site", "T"}); err == nil {
		t.Error("no --out: want an error")
	}
	if err := e.app.RunCommand(ctx, []string{"export", "--site", "T", "--out", filepath.Join(dir, "no", "such.zip")}); err == nil {
		t.Error("an --out in no folder: want an error")
	}
}

func TestExportGoesOnWithoutAnUnreadableFile(t *testing.T) {
	a := newEnv(t, true)
	if rep := a.importBundle(t, fixture(t, nil), transfer.ImportOptions{}); rep.Failed > 0 {
		t.Fatalf("import: %+v", rep.Items)
	}
	post := a.entry(t, postType, "wp:post:120")
	cover, _ := fields(t, post)["cover"].(map[string]any)
	pid, _ := cover["id"].(string)
	// The library keeps the row of the cover, but its original is gone from the storage.
	var removed int
	err := filepath.WalkDir(a.dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.Contains(p, pid) {
			removed++
			return os.Remove(p)
		}
		return err
	})
	if err != nil || removed == 0 {
		t.Fatalf("removed %d files of %s under %s: %v", removed, pid, a.dir, err)
	}

	rep, b := a.export(t)
	if rep.Exported != 5 {
		t.Fatalf("exported %d, want 5; %+v", rep.Exported, rep.Items)
	}
	key := "openholm:" + post.DocID + ":uk"
	if got := problemsOf(t, rep, key); !slices.Equal(got, []string{transfer.CodeMediaNotExported}) {
		t.Errorf("problems = %+v", item(t, rep, key).Problems)
	} else if msg := item(t, rep, key).Problems[0].Message; !strings.Contains(msg, pid) {
		t.Errorf("message = %q, want the pid %s", msg, pid)
	}
	it := bundleItem(t, b, key)
	if _, ok := it.Media["cover"]; ok {
		t.Errorf("media = %+v, want no cover", it.Media)
	}
	// The other picture of the post is in the bundle.
	if !strings.Contains(string(it.Blocks), `"src":"media/`) {
		t.Errorf("blocks = %s, want the inline picture", it.Blocks)
	}
}

// cancelOnOpen is the site's MediaWriter with an Open that cancels the run when it reads the file pid, as Ctrl-C
// during the read of that file does.
type cancelOnOpen struct {
	module.MediaWriter
	pid    string
	cancel context.CancelFunc
}

func (c *cancelOnOpen) Open(ctx context.Context, siteID int64, pid string) (io.ReadCloser, string, error) {
	if pid == c.pid {
		c.cancel()
		return nil, "", ctx.Err()
	}
	return c.MediaWriter.Open(ctx, siteID, pid)
}

func TestExportCancelled(t *testing.T) {
	e := newEnv(t, true)
	// The en post, the last entry exported, is the only one with the inline picture, as its cover: the run is
	// cancelled while it reads the last file, when no entry is left to notice it.
	edit := func(lines []string) []string {
		lines = replaceIn(lines, "wp:post:120", `<p><img src=\"media/2019/inline.png\" alt=\"Команда\"></p>`, ``)
		return replaceIn(lines, "wp:post:121", `"html":`, `"media":{"cover":{"src":"media/2019/inline.png","alt":"Team"}},"html":`)
	}
	if rep := e.importBundle(t, fixture(t, edit), transfer.ImportOptions{}); rep.Failed > 0 {
		t.Fatalf("import: %+v", rep.Items)
	}
	cover, _ := fields(t, e.entry(t, postType, "wp:post:121"))["cover"].(map[string]any)
	pid, _ := cover["id"].(string)
	w := &cancelOnOpen{MediaWriter: transfer.MediaWriter(e.tr), pid: pid}
	transfer.SetMediaWriter(e.tr, w)

	ctx, cancel := context.WithCancel(context.Background())
	w.cancel = cancel
	if _, err := e.tr.Export(ctx, e.site.ID, io.Discard); !errors.Is(err, context.Canceled) {
		t.Errorf("Export = %v, want context.Canceled", err)
	}

	// The command fails and leaves no file: neither the bundle nor the one it is written to first.
	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	w.cancel = cancel
	dir := t.TempDir()
	if err := e.app.RunCommand(ctx, []string{"export", "--site", "T", "--out", filepath.Join(dir, "site.zip")}); err == nil {
		t.Error("a cancelled export command: want an error")
	}
	if names, _ := os.ReadDir(dir); len(names) != 0 {
		t.Errorf("files = %v, want none", names)
	}
}

// A global block reference ({"type": "global", "data": {"doc": key}}) names its global block by key in a bundle: the
// import makes it that entry's document, an export makes the document the key again; an unknown key is reported.
func TestGlobalRefTravels(t *testing.T) {
	e := newEnv(t, true)
	lines := []string{
		`{"key":"page","type":"` + postType + `","slug":"page","fields":{"title":"Page"},"blocks":[` +
			`{"type":"global","data":{"doc":"strip"}},{"type":"global","data":{"doc":"nope"}}]}`,
		`{"key":"strip","type":"` + postType + `","slug":"strip","fields":{"title":"Strip"}}`,
	}
	fsys := fstest.MapFS{
		"bundle.json":   {Data: []byte(`{"format":"openholm-bundle","version":1}`)},
		"entries.jsonl": {Data: []byte(strings.Join(lines, "\n") + "\n")},
	}
	rep := e.importBundle(t, readBundle(t, fsys), transfer.ImportOptions{})
	if rep.Created != 2 {
		t.Fatalf("report %+v", rep.Items)
	}
	if got := problemsOf(t, rep, "page"); !slices.Equal(got, []string{transfer.CodeRefMissing}) {
		t.Errorf("problems of page = %+v", item(t, rep, "page").Problems)
	}
	stripDoc, _ := e.row(t, "strip")
	blocks := string(e.entry(t, postType, "page").Blocks)
	if want := `"data":{"doc":"` + stripDoc + `"}`; !strings.Contains(blocks, want) {
		t.Errorf("blocks = %s, want %s", blocks, want)
	}

	_, b := e.export(t)
	for _, it := range b.Items {
		if !strings.Contains(string(it.Blocks), `"global"`) {
			continue
		}
		if want := `"doc":"openholm:` + stripDoc + `:uk"`; !strings.Contains(string(it.Blocks), want) {
			t.Errorf("exported blocks = %s, want %s", it.Blocks, want)
		}
	}
}

// A block's texts for a theme travel in a bundle as they are.
func TestThemeTextsRoundTrip(t *testing.T) {
	a := newEnv(t, false)
	ctx := context.Background()
	coll := a.c.Collection(pageType)
	const blocksJSON = `[{"type":"hero","data":{"title":"T"},"themes":{"plain":{"eyebrow":"$ whoami"}}}]`
	en, err := coll.Create(ctx, module.SaveInput{SiteID: a.site.ID, Locale: "uk", Slug: "a",
		Fields: json.RawMessage(`{"title":"A"}`), Blocks: json.RawMessage(blocksJSON)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := coll.Publish(ctx, a.site.ID, en.ID, en.Version, "", 0); err != nil {
		t.Fatal(err)
	}
	_, b := a.export(t)
	to := a.newSite(t, "B", "b.localhost")
	if rep := to.importBundle(t, b, transfer.ImportOptions{}); rep.Created != 1 || rep.Failed > 0 {
		t.Fatalf("report %+v", rep.Items)
	}
	list, err := coll.List(ctx, to.site.ID, "uk")
	if err != nil || len(list) != 1 {
		t.Fatalf("list %+v %v", list, err)
	}
	got, err := coll.Get(ctx, to.site.ID, list[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if want, have := canonBlocks(t, en.Blocks, nil), canonBlocks(t, got.Blocks, nil); have != want {
		t.Errorf("blocks %s, want %s", have, want)
	}

	// A bundle is the whole state: a text removed at the source goes at the next import.
	var bs []map[string]any
	if err := json.Unmarshal(en.Blocks, &bs); err != nil {
		t.Fatal(err)
	}
	bs[0]["themes"] = map[string]any{}
	raw, _ := json.Marshal(bs)
	if en, err = coll.Get(ctx, a.site.ID, en.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := coll.Update(ctx, en.ID, module.SaveInput{SiteID: a.site.ID, Locale: "uk", Slug: "a",
		Fields: en.Fields, Blocks: raw, Version: en.Version}); err != nil {
		t.Fatal(err)
	}
	_, b = a.export(t)
	if rep := to.importBundle(t, b, transfer.ImportOptions{}); rep.Updated != 1 || rep.Failed > 0 {
		t.Fatalf("second import %+v", rep.Items)
	}
	if got, err = coll.Get(ctx, to.site.ID, got.ID); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(got.Blocks), "themes") {
		t.Errorf("removed text stays: %s", got.Blocks)
	}
	if rep := to.importBundle(t, b, transfer.ImportOptions{}); rep.Unchanged != 1 {
		t.Errorf("third import %+v", rep.Items)
	}
}
