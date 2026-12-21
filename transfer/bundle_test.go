package transfer

import (
	"archive/zip"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

const goodManifest = `{"format":"openholm-bundle","version":1}`

// mapBundle builds an in-memory bundle with a valid manifest and the given entries.jsonl text.
func mapBundle(entries string) fstest.MapFS {
	return fstest.MapFS{
		"bundle.json":   {Data: []byte(goodManifest)},
		"entries.jsonl": {Data: []byte(entries)},
	}
}

func codes(ps []Problem) []string {
	var out []string
	for _, p := range ps {
		out = append(out, p.Code)
	}
	return out
}

func TestReadBundle(t *testing.T) {
	fsys := os.DirFS("testdata/wp-small")
	b, problems, err := ReadBundle(fsys)
	if err != nil {
		t.Fatal(err)
	}
	if len(problems) != 0 {
		t.Fatalf("problems = %+v, want none", problems)
	}
	if b.Site != "https://old.example.com" {
		t.Errorf("Site = %q", b.Site)
	}
	if len(b.Items) != 5 {
		t.Fatalf("items = %d, want 5", len(b.Items))
	}
	post := b.Items[1]
	if post.Key != "wp:post:120" || post.Type != "blog.post" || post.Locale != "uk" || post.Line != 2 {
		t.Errorf("post = %+v", post)
	}
	if post.Slug != "yak-my-pereikhaly" || !strings.HasPrefix(post.Source, "https://old.example.com/2019/") {
		t.Errorf("slug/source = %q %q", post.Slug, post.Source)
	}
	if got := post.Terms["tags"]; len(got) != 2 || got[0] != "переїзд" {
		t.Errorf("tags = %v", got)
	}
	if got := post.Refs["author"]; len(got) != 1 || got[0] != "wp:author:2" {
		t.Errorf("single ref = %v", got)
	}
	if got := post.Media["cover"]; got.Src != "media/2019/cover.png" || got.Alt != "Новий офіс" {
		t.Errorf("cover = %+v", got)
	}
	if post.HTML == nil || !strings.Contains(*post.HTML, `src="media/2019/inline.png"`) {
		t.Errorf("html = %v", post.HTML)
	}
	if !strings.Contains(string(post.Fields), `"seo"`) {
		t.Errorf("fields = %s", post.Fields)
	}
	tr := b.Items[2]
	if tr.TranslationOf != "wp:post:120" || tr.Locale != "en" {
		t.Errorf("translation = %+v", tr)
	}
	if got := tr.Refs["author"]; len(got) != 1 || got[0] != "wp:author:2" {
		t.Errorf("array ref = %v", got)
	}
	if md := b.Items[3].Markdown; md == nil || !strings.Contains(*md, "**новий**") {
		t.Errorf("markdown = %v", md)
	}
	if b.Items[4].Type != "pages.page" {
		t.Errorf("page = %+v", b.Items[4])
	}
	f, err := b.Files.Open(post.Media["cover"].Src)
	if err != nil {
		t.Fatalf("media is not openable: %v", err)
	}
	f.Close()
}

func TestReadBundleDuplicateKey(t *testing.T) {
	b, problems, err := ReadBundle(mapBundle(
		`{"key":"a","type":"pages.page","fields":{"title":"first"}}` + "\n" +
			`{"key":"b","type":"pages.page"}` + "\n" +
			`{"key":"a","type":"pages.page","fields":{"title":"second"}}` + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(problems) != 1 || problems[0].Code != CodeDuplicateKey || problems[0].Line != 3 || problems[0].Key != "a" {
		t.Fatalf("problems = %+v", problems)
	}
	if len(b.Items) != 2 || !strings.Contains(string(b.Items[0].Fields), "first") {
		t.Errorf("items = %+v, want the first a and b", b.Items)
	}
}

func TestReadBundleBodyCount(t *testing.T) {
	b, problems, err := ReadBundle(mapBundle(
		`{"key":"a","type":"pages.page","html":"<p>x</p>","markdown":"x"}` + "\n" +
			`{"key":"b","type":"pages.page","html":"<p>x</p>","blocks":[]}` + "\n" +
			`{"key":"c","type":"pages.page"}` + "\n" +
			`{"key":"d","type":"pages.page","blocks":[{"type":"x"}]}` + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := codes(problems); len(got) != 2 || got[0] != CodeBodyCount || got[1] != CodeBodyCount {
		t.Fatalf("problems = %+v", problems)
	}
	if problems[0].Line != 1 || problems[1].Line != 2 {
		t.Errorf("lines = %d %d", problems[0].Line, problems[1].Line)
	}
	if len(b.Items) != 2 || b.Items[0].Key != "c" || b.Items[1].Key != "d" || b.Items[1].Blocks == nil {
		t.Errorf("items = %+v", b.Items)
	}
}

func TestReadBundleInvalidLines(t *testing.T) {
	b, problems, err := ReadBundle(mapBundle(
		`{"key":"a","type":"pages.page"}` + "\n" +
			`{not json` + "\n" +
			`{"type":"pages.page"}` + "\n" +
			`{"key":"","type":"pages.page"}` + "\n" +
			`{"key":"x","refs":{"author":5}}` + "\n" +
			`{"key":"e","type":"pages.page"}` + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(problems) != 4 {
		t.Fatalf("problems = %+v", problems)
	}
	for i, line := range []int{2, 3, 4, 5} {
		if problems[i].Code != CodeInvalidLine || problems[i].Line != line {
			t.Errorf("problem %d = %+v, want invalid_line at %d", i, problems[i], line)
		}
	}
	if len(b.Items) != 2 || b.Items[1].Key != "e" || b.Items[1].Line != 6 {
		t.Errorf("reading must continue after a bad line: %+v", b.Items)
	}
}

func TestReadBundleBOMAndCRLF(t *testing.T) {
	text := "\xEF\xBB\xBF" + `{"key":"a","type":"pages.page"}` + "\r\n\r\n   \r\n" + `{"key":"b","type":"pages.page"}` + "\r\n"
	b, problems, err := ReadBundle(mapBundle(text))
	if err != nil {
		t.Fatal(err)
	}
	if len(problems) != 0 || len(b.Items) != 2 {
		t.Fatalf("items = %d, problems = %+v", len(b.Items), problems)
	}
	if b.Items[1].Line != 4 {
		t.Errorf("line of b = %d, blank lines must still count", b.Items[1].Line)
	}
	// The manifest may carry a BOM as well, and the last line may lack a line end.
	fsys := mapBundle(`{"key":"z","type":"pages.page"}`)
	fsys["bundle.json"] = &fstest.MapFile{Data: []byte("\xEF\xBB\xBF" + goodManifest)}
	if b, _, err := ReadBundle(fsys); err != nil || len(b.Items) != 1 {
		t.Fatalf("err = %v, items = %d", err, len(b.Items))
	}
}

func TestReadBundleRefusesFormat(t *testing.T) {
	for name, manifest := range map[string]string{
		"version 2":     `{"format":"openholm-bundle","version":2}`,
		"no version":    `{"format":"openholm-bundle"}`,
		"other format":  `{"format":"wxr","version":1}`,
		"not json":      `nope`,
		"fraction":      `{"format":"openholm-bundle","version":1.5}`,
		"string number": `{"format":"openholm-bundle","version":"1"}`,
	} {
		fsys := mapBundle("")
		fsys["bundle.json"] = &fstest.MapFile{Data: []byte(manifest)}
		if _, _, err := ReadBundle(fsys); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
	if _, _, err := ReadBundle(fstest.MapFS{"entries.jsonl": {}}); err == nil {
		t.Error("missing bundle.json: want an error")
	}
	if _, _, err := ReadBundle(fstest.MapFS{"bundle.json": {Data: []byte(goodManifest)}}); err == nil {
		t.Error("missing entries.jsonl: want an error")
	}
}

// TestReadBundleOldFormat: a bundle written before the rename (format "kwap-bundle") still imports, with the same
// entries as one in the current format; a bundle of any other format is refused and the error names it.
func TestReadBundleOldFormat(t *testing.T) {
	entries := `{"key":"a","type":"page","locale":"en","slug":"a","fields":{"title":"A"}}` + "\n"
	var keys [][]string
	for _, format := range []string{"openholm-bundle", "kwap-bundle"} {
		fsys := mapBundle(entries)
		fsys["bundle.json"] = &fstest.MapFile{Data: []byte(`{"format":"` + format + `","version":1}`)}
		b, problems, err := ReadBundle(fsys)
		if err != nil {
			t.Fatalf("%s: %v", format, err)
		}
		if len(problems) > 0 {
			t.Fatalf("%s: problems %+v", format, problems)
		}
		var k []string
		for _, it := range b.Items {
			k = append(k, it.Key)
		}
		keys = append(keys, k)
	}
	if strings.Join(keys[0], ",") != "a" || strings.Join(keys[0], ",") != strings.Join(keys[1], ",") {
		t.Errorf("entries = %v, want [a] for both formats", keys)
	}
	fsys := mapBundle(entries)
	fsys["bundle.json"] = &fstest.MapFile{Data: []byte(`{"format":"other-bundle","version":1}`)}
	if _, _, err := ReadBundle(fsys); err == nil || !strings.Contains(err.Error(), `unsupported bundle: format "other-bundle"`) {
		t.Errorf("other-bundle: err = %v", err)
	}
}

func TestReadBundleLongLineAndZipSlip(t *testing.T) {
	html := strings.Repeat("<p>long line</p>", 2<<20/16)
	line := `{"key":"big","type":"pages.page","html":"` + html + `"}` + "\n"
	if len(line) < 2<<20 {
		t.Fatalf("line is %d bytes", len(line))
	}
	b, problems, err := ReadBundle(mapBundle(line))
	if err != nil || len(problems) != 0 || len(b.Items) != 1 || len(*b.Items[0].HTML) != len(html) {
		t.Fatalf("err = %v, problems = %+v, items = %d", err, problems, len(b.Items))
	}

	for _, name := range []string{"../evil", "/abs", "media\\x.png", "a/../../b", "a//b", "./x", "C:\\x", "a\x00b", "a\tb", "a\x7fb"} {
		path := writeZip(t, func(w *zip.Writer) {
			addFile(t, w, "bundle.json", goodManifest)
			addFile(t, w, "entries.jsonl", "")
			addFile(t, w, name, "x")
		})
		if _, c, err := OpenBundle(path); err == nil {
			c.Close()
			t.Errorf("entry %q: want an error", name)
		}
	}

	// Only the headers claim the size, so nothing near 2 GiB is written.
	path := writeZip(t, func(w *zip.Writer) {
		addFile(t, w, "bundle.json", goodManifest)
		for _, n := range []string{"media/a.bin", "media/b.bin"} {
			h := &zip.FileHeader{Name: n, Method: zip.Store, CompressedSize64: 1, UncompressedSize64: 1<<30 + 1}
			fw, err := w.CreateRaw(h)
			if err != nil {
				t.Fatal(err)
			}
			fw.Write([]byte{0})
		}
	})
	if _, c, err := OpenBundle(path); err == nil {
		c.Close()
		t.Error("declared size over 2 GiB: want an error")
	}
}

func TestReadBundleManifestCap(t *testing.T) {
	big := `{"format":"openholm-bundle","version":1,"site":"` + strings.Repeat("x", 1<<20) + `"}`
	fsys := mapBundle("")
	fsys["bundle.json"] = &fstest.MapFile{Data: []byte(big)}
	if _, _, err := ReadBundle(fsys); err == nil {
		t.Error("bundle.json over 1 MiB: want an error")
	}
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "bundle.json"), []byte(big), 0o644)
	os.WriteFile(filepath.Join(dir, "entries.jsonl"), nil, 0o644)
	if _, _, c, err := Open(dir); err == nil {
		c.Close()
		t.Error("directory bundle.json over 1 MiB: want an error")
	}
}

func TestReadBundleListsAndReservedKey(t *testing.T) {
	b, problems, err := ReadBundle(mapBundle(
		`{"key":"a","refs":{"r":null,"s":"","t":["x","","y"]},"terms":{"tags":null}}` + "\n" +
			`{"key":"b","html":"x","markdown":"y"}` + "\n" +
			`{"key":"b","type":"pages.page"}` + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	a := b.Items[0]
	if len(a.Refs) != 1 || len(a.Refs["t"]) != 2 || a.Refs["t"][1] != "y" || len(a.Terms) != 0 {
		t.Errorf("refs = %v, terms = %v", a.Refs, a.Terms)
	}
	if got := codes(problems); len(got) != 2 || got[0] != CodeBodyCount || got[1] != CodeDuplicateKey || problems[1].Line != 3 {
		t.Errorf("problems = %+v", problems)
	}
	if len(b.Items) != 1 {
		t.Errorf("items = %d", len(b.Items))
	}
}

func TestOpen(t *testing.T) {
	b, problems, c, err := Open("testdata/wp-small")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if len(problems) != 0 || len(b.Items) != 5 || b.Files == nil || b.Site == "" {
		t.Errorf("items = %d, problems = %+v, site = %q", len(b.Items), problems, b.Site)
	}
	path := writeZip(t, func(w *zip.Writer) {
		addFile(t, w, "bundle.json", `{"format":"openholm-bundle","version":2}`)
		addFile(t, w, "entries.jsonl", "")
	})
	if _, _, _, err := Open(path); err == nil {
		t.Error("version 2: want an error")
	}
}

func TestOpenBundle(t *testing.T) {
	// A directory bundle.
	b, c, err := OpenBundle("testdata/wp-small")
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	if b.Files == nil {
		t.Fatal("Files is nil")
	}

	// A zip bundle with a media file in a subfolder and a directory entry.
	path := writeZip(t, func(w *zip.Writer) {
		addFile(t, w, "bundle.json", goodManifest)
		addFile(t, w, "entries.jsonl", `{"key":"a","type":"pages.page"}`+"\n")
		if _, err := w.Create("media/"); err != nil {
			t.Fatal(err)
		}
		addFile(t, w, "media/2019/x.png", "png")
	})
	b, c, err = OpenBundle(path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	got, problems, err := ReadBundle(b.Files)
	if err != nil || len(problems) != 0 || len(got.Items) != 1 {
		t.Fatalf("err = %v, problems = %+v, items = %d", err, problems, len(got.Items))
	}
	f, err := got.Files.Open("media/2019/x.png")
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(f)
	f.Close()
	if string(data) != "png" {
		t.Errorf("media = %q", data)
	}

	if _, _, err := OpenBundle(filepath.Join(t.TempDir(), "missing.zip")); err == nil {
		t.Error("missing path: want an error")
	}
	notZip := filepath.Join(t.TempDir(), "x.zip")
	os.WriteFile(notZip, []byte("not a zip"), 0o644)
	if _, _, err := OpenBundle(notZip); err == nil {
		t.Error("not a zip: want an error")
	}
}

func writeZip(t *testing.T, fill func(w *zip.Writer)) string {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	fill(w)
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "bundle.zip")
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func addFile(t *testing.T, w *zip.Writer, name, data string) {
	t.Helper()
	fw, err := w.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write([]byte(data)); err != nil {
		t.Fatal(err)
	}
}
