package transfer_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"openholm.com/modules/transfer"
)

// oldHost stands for the pictures of the old site: a.png and b.png of img.example.com, fetched through the module's
// fetch. down makes every fetch fail, as a host that answers 404 does.
type oldHost struct {
	hits int
	down bool
}

func (h *oldHost) install(t *testing.T, e env) {
	t.Helper()
	files := map[string][]byte{}
	for name, file := range map[string]string{"a.png": "cover.png", "b.png": "inline.png"} {
		data, err := os.ReadFile(filepath.Join("testdata", "wp-small", "media", "2019", file))
		if err != nil {
			t.Fatal(err)
		}
		files["https://img.example.com/"+name] = data
	}
	transfer.SetFromURL(e.tr, func(ctx context.Context, siteID int64, rawURL string, by int64) (string, bool, error) {
		h.hits++
		data, ok := files[rawURL]
		if h.down || !ok {
			return "", false, errors.New("the answer was 404")
		}
		return transfer.MediaWriter(e.tr).Upload(ctx, siteID, filepath.Base(rawURL), bytes.NewReader(data), by)
	})
}

// remoteBundle has a post with a cover and a picture in its body from the old site, and a post with a cover only.
func remoteBundle(t *testing.T, title string) transfer.Bundle {
	t.Helper()
	entries := `{"key":"a","type":"test.post","slug":"a","fields":{"title":"` + title + `"},"media":{"cover":{"src":"https://img.example.com/a.png"}},"html":"<p>one</p><img src=\"https://img.example.com/b.png\" alt=\"B\">"}
{"key":"c","type":"test.post","slug":"c","fields":{"title":"` + title + `"},"media":{"cover":{"src":"https://img.example.com/a.png"}}}
`
	return readBundle(t, fstest.MapFS{
		"bundle.json":   {Data: []byte(`{"format":"openholm-bundle","version":1}`)},
		"entries.jsonl": {Data: []byte(entries)},
	})
}

// pictures are the cover pid and the body of entry key.
func (e env) pictures(t *testing.T, key string) (cover, body string) {
	t.Helper()
	x := e.entry(t, postType, key)
	c, _ := fields(t, x)["cover"].(map[string]any)
	cover, _ = c["id"].(string)
	return cover, string(x.Blocks)
}

func TestImportRerunReusesPictures(t *testing.T) {
	e := newEnv(t, true)
	host := &oldHost{}
	host.install(t, e)
	rep := e.importBundle(t, remoteBundle(t, "A"), transfer.ImportOptions{})
	if rep.Created != 2 || host.hits != 2 {
		t.Fatalf("first run: %d created, %d fetches; items %+v", rep.Created, host.hits, rep.Items)
	}
	cover, body := e.pictures(t, "a")
	if cover == "" || !strings.Contains(body, `"type":"image"`) {
		t.Fatalf("first run: cover %q, body %s", cover, body)
	}

	// The host is healthy: a re-run takes the files the library has, and fetches nothing.
	host.hits = 0
	e.importBundle(t, remoteBundle(t, "A"), transfer.ImportOptions{})
	if host.hits != 0 {
		t.Errorf("a re-run fetched %d times, want 0", host.hits)
	}

	// The host is gone: a re-run still has every picture, and does not try to fetch.
	host.down = true
	rep = e.importBundle(t, remoteBundle(t, "A2"), transfer.ImportOptions{})
	if host.hits != 0 {
		t.Errorf("a re-run with the host down fetched %d times, want 0", host.hits)
	}
	for _, key := range []string{"a", "c"} {
		got := item(t, rep, key)
		if got.Result != transfer.ResultUpdated || hasCode(got.Problems, transfer.CodeMediaFailed) {
			t.Errorf("%s = %+v, want updated without media_failed", key, got)
		}
	}
	c2, body2 := e.pictures(t, "a")
	if c2 != cover || !strings.Contains(body2, `"type":"image"`) {
		t.Errorf("after the re-run: cover %q (was %q), body %s", c2, cover, body2)
	}
	if title := fields(t, e.entry(t, postType, "a"))["title"]; title != "A2" {
		t.Errorf("title = %v, the update was not written", title)
	}
}

func TestImportRerunKeepsPicturesItCannotGetAgain(t *testing.T) {
	e := newEnv(t, true)
	host := &oldHost{}
	host.install(t, e)
	e.importBundle(t, remoteBundle(t, "A"), transfer.ImportOptions{})
	coverA, bodyA := e.pictures(t, "a")
	coverC, _ := e.pictures(t, "c")

	// The library lost the files (they went to the trash) and the host is gone: nothing can be taken again.
	if _, err := e.db.ExecContext(context.Background(), `UPDATE core_media SET trashed_at = '2026-12-08T00:00:00Z' WHERE site_id = ?`, e.site.ID); err != nil {
		t.Fatal(err)
	}
	host.down = true
	rep := e.importBundle(t, remoteBundle(t, "B"), transfer.ImportOptions{})

	// The cover-only post is updated and keeps the cover its draft has.
	got := item(t, rep, "c")
	if got.Result != transfer.ResultUpdated || !hasCode(got.Problems, transfer.CodeMediaFailed) {
		t.Errorf("c = %+v, want updated with media_failed", got)
	}
	if cover, _ := e.pictures(t, "c"); cover != coverC {
		t.Errorf("c cover = %q, want the draft's %q", cover, coverC)
	}
	if title := fields(t, e.entry(t, postType, "c"))["title"]; title != "B" {
		t.Errorf("c title = %v, want B", title)
	}

	// The post with a picture in its body is left alone: its draft would lose the picture.
	got = item(t, rep, "a")
	if got.Result != transfer.ResultSkipped || !hasCode(got.Problems, transfer.CodeMediaFailed) {
		t.Errorf("a = %+v, want skipped with media_failed", got)
	}
	if cover, body := e.pictures(t, "a"); cover != coverA || body != bodyA {
		t.Errorf("a was overwritten: cover %q, body %s", cover, body)
	}
	if title := fields(t, e.entry(t, postType, "a"))["title"]; title != "A" {
		t.Errorf("a title = %v, want A", title)
	}
}
