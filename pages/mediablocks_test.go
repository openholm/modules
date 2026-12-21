package pages

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"openholm.com/core/events"
	"openholm.com/modules/blocks"
	"openholm.com/modules/content"
)

// file stores a file row of the site (a w×h PNG, or another kind) and returns its pid. Rendering only computes the
// variant URLs, so no bytes are needed.
func (e env) file(t *testing.T, pid, kind string, w, h int) int64 {
	t.Helper()
	mime := map[string]string{"image": "image/png", "video": "video/mp4", "svg": "image/svg+xml"}[kind]
	var id int64
	err := e.db.QueryRowContext(context.Background(), `INSERT INTO core_media (pid, site_id, kind, mime, name, size, sha256, storage_key,
		width, height, created_at, updated_at) VALUES (?, ?, ?, ?, ?, 1, ?, 'k', ?, ?, '2026-11-18T00:00:00Z', '2026-11-18T00:00:00Z') RETURNING id`,
		pid, e.site.ID, kind, mime, "f-"+pid, "sha-"+pid, w, h).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// putPage publishes slug with fields and blocks, and announces it.
func (e env) putPage(t *testing.T, slug, fields string, bs ...blocks.Block) content.Entry {
	t.Helper()
	en, err := e.c.Put(context.Background(), content.PutInput{SiteID: e.site.ID, Type: "pages.page", Locale: "en", Slug: slug,
		Status: "published", Fields: json.RawMessage(fields), Blocks: bs})
	if err != nil {
		t.Fatal(err)
	}
	e.pub(context.Background(), events.Event{Name: events.ContentPublished, SiteID: e.site.ID, Type: en.Type, Doc: en.DocID, Locale: en.Locale})
	return en
}

func block(typ, data string) blocks.Block {
	return blocks.Block{Type: typ, Data: json.RawMessage(data)}
}

func mval(pid, alt string) string { return fmt.Sprintf(`{"id":%q,"alt":%q}`, pid, alt) }

// imgOf finds the img tag whose alt is alt.
func imgOf(t *testing.T, body, alt string) string {
	t.Helper()
	m := regexp.MustCompile(`<img [^>]*alt="` + regexp.QuoteMeta(alt) + `"[^>]*>`).FindString(body)
	if m == "" {
		t.Fatalf("no img %q in:\n%s", alt, body)
	}
	return m
}

const (
	eager = `loading="eager" fetchpriority="high"`
	lazy  = `loading="lazy" decoding="async"`
)

// The image block prints a figure with the picture through the content preset and its caption; a video prints
// with its poster's size and preload="none".
func TestImageBlockRenders(t *testing.T) {
	e := newEnv(t, "plain")
	e.file(t, "0a0a0a0a0a0a", "image", 1600, 1000)
	posterID := e.file(t, "0b0b0b0b0b0b", "image", 1920, 1080)
	video := e.file(t, "0c0c0c0c0c0c", "video", 0, 0)
	if _, err := e.db.Exec(`UPDATE core_media SET poster_id = ? WHERE id = ?`, posterID, video); err != nil {
		t.Fatal(err)
	}
	e.putPage(t, "pics", `{"title":"Pics"}`,
		block("image", `{"image":`+mval("0a0a0a0a0a0a", "A cat")+`,"caption":"Our cat","link":"/about"}`),
		block("video", `{"video":{"id":"0c0c0c0c0c0c"}}`))
	body := e.get("/pics").Body.String()
	img := imgOf(t, body, "A cat")
	for _, want := range []string{`src="/_media/0a0a0a0a0a0a/v/content/1200.`, `srcset="/_media/0a0a0a0a0a0a/v/content/`, ` 1200w`,
		`width="1200" height="750"`, eager} {
		if !strings.Contains(img, want) {
			t.Errorf("img lacks %q: %s", want, img)
		}
	}
	if !strings.Contains(body, `<figure class="image"><a href="/about">`+img+`</a><figcaption>Our cat</figcaption></figure>`) {
		t.Errorf("figure:\n%s", body)
	}
	video1 := regexp.MustCompile(`<video [^>]*>`).FindString(body)
	for _, want := range []string{`preload="none"`, `controls`, `poster="/_media/0b0b0b0b0b0b/v/content/1200.`, `width="1200" height="675"`,
		`src="/_media/0c0c0c0c0c0c/f-0c0c0c0c0c0c"`} {
		if !strings.Contains(video1, want) {
			t.Errorf("video lacks %q: %s", want, video1)
		}
	}
}

func TestGalleryOrder(t *testing.T) {
	e := newEnv(t, "plain")
	for _, pid := range []string{"000000000001", "000000000002", "000000000003"} {
		e.file(t, pid, "image", 1000, 800)
	}
	e.putPage(t, "g", `{"title":"G"}`, block("gallery", `{"items":[`+mval("000000000003", "third")+`,`+
		mval("000000000001", "first")+`,`+mval("000000000002", "second")+`]}`))
	body := e.get("/g").Body.String()
	a, b, c := strings.Index(body, `alt="third"`), strings.Index(body, `alt="first"`), strings.Index(body, `alt="second"`)
	if a < 0 || !(a < b && b < c) {
		t.Fatalf("gallery not in the stored order:\n%s", body)
	}
	if n := strings.Count(body, `<figure><img src="/_media/`); n != 3 || strings.Count(body, `/v/thumb/600.`) != 6 || !strings.Contains(body, `<div class="gallery">`) {
		t.Errorf("thumbs = %d:\n%s", n, body)
	}
	// The first item is the page's main image, the others lazy.
	if !strings.Contains(imgOf(t, body, "third"), eager) || !strings.Contains(imgOf(t, body, "first"), lazy) {
		t.Errorf("eager:\n%s", body)
	}
}

// The page cover is the main image when there is one; else the first picture of the blocks. The mark wins over the
// first-image rule: the layout's logo printed before is lazy.
func TestFirstImageIsLCP(t *testing.T) {
	e := newEnv(t, "media")
	for _, pid := range []string{"0a0a0a0a0a0a", "0b0b0b0b0b0b", "0c0c0c0c0c0c", "0d0d0d0d0d0d"} {
		e.file(t, pid, "image", 1600, 1000)
	}
	if _, err := e.db.Exec(`INSERT INTO core_settings (site_id, grp, value, updated_at) VALUES (?, 'general', ?, '2026-11-18T00:00:00Z')`,
		e.site.ID, `{"name":"P","logo":`+mval("0d0d0d0d0d0d", "Logo")+`}`); err != nil {
		t.Fatal(err)
	}
	blocksOf := []blocks.Block{
		block("hero", `{"title":"Hi","image":`+mval("0a0a0a0a0a0a", "Hero")+`}`),
		block("image", `{"image":`+mval("0b0b0b0b0b0b", "Body")+`}`),
	}
	e.putPage(t, "plain", `{"title":"No cover"}`, blocksOf...)
	body := e.get("/plain").Body.String()
	for alt, want := range map[string]string{"Logo": lazy, "Hero": eager, "Body": lazy} {
		if !strings.Contains(imgOf(t, body, alt), want) {
			t.Errorf("no cover: %s not %s:\n%s", alt, want, body)
		}
	}

	e.putPage(t, "covered", `{"title":"Cover","cover":`+mval("0c0c0c0c0c0c", "Cover")+`}`, blocksOf...)
	body = e.get("/covered").Body.String()
	for alt, want := range map[string]string{"Logo": lazy, "Hero": lazy, "Body": lazy, "Cover": eager} {
		if !strings.Contains(imgOf(t, body, alt), want) {
			t.Errorf("with cover: %s not %s:\n%s", alt, want, body)
		}
	}
	if img := imgOf(t, body, "Cover"); !strings.Contains(img, `/v/cover/1200.`) || !strings.Contains(img, `width="1200" height="630"`) {
		t.Errorf("cover = %s", img)
	}
}

// A listing shows the newest pages first and is dropped when a page of its type is published; a single page is not
// dropped by publishing another page.
func TestListingTagsAndOrder(t *testing.T) {
	e := newEnv(t, "plain")
	e.file(t, "0a0a0a0a0a0a", "image", 1600, 1000)
	e.putPage(t, "a", `{"title":"A","description":"About A","cover":`+mval("0a0a0a0a0a0a", "Cover A")+`}`)
	e.putPage(t, "b", `{"title":"B"}`)
	e.putPage(t, "c", `{"title":"C"}`)
	e.putPage(t, "home", `{"title":"Home"}`)
	e.putPage(t, "list", `{"title":"List"}`, block("listing", `{"type":"pages.page","limit":3}`))
	for slug, at := range map[string]string{"a": "2026-11-18T12:00:00Z", "b": "2026-11-18T10:00:00Z", "c": "2026-11-18T11:00:00Z",
		"list": "2026-11-18T13:00:00Z", "home": "2026-11-18T14:00:00Z"} {
		if _, err := e.db.Exec(`UPDATE content_entries SET last_published_at = ? WHERE published_slug = ?`, at, slug); err != nil {
			t.Fatal(err)
		}
	}
	e.changed()
	renders := e.countRenders()
	body := e.get("/list").Body.String()
	// Newest first, the listing page itself and the home page left out, the cover through the card preset.
	ia, ic, ib := strings.Index(body, `<a href="/a">`), strings.Index(body, `<a href="/c">`), strings.Index(body, `<a href="/b">`)
	if ia < 0 || !(ia < ic && ic < ib) || strings.Contains(body, `href="/list"`) || strings.Contains(body, `href="/"`) {
		t.Fatalf("listing order:\n%s", body)
	}
	if img := imgOf(t, body, "Cover A"); !strings.Contains(img, `/v/card/800.`) || !strings.Contains(img, `width="800" height="500"`) ||
		!strings.Contains(img, eager) || !strings.Contains(body, `<span>A</span></a><p>About A</p></li>`) {
		t.Errorf("card:\n%s", body)
	}
	e.get("/b")
	e.get("/list")
	e.get("/b")
	if renders["list"] != 1 || renders["b"] != 1 {
		t.Fatalf("renders = %v, want one each", renders)
	}
	// A new page of the type: the listing shows it at once; page b stays cached.
	e.putPage(t, "d", `{"title":"D"}`)
	if body := e.get("/list").Body.String(); !strings.Contains(body, `<a href="/d">`) {
		t.Errorf("listing after a publish:\n%s", body)
	}
	e.get("/b")
	if renders["list"] != 2 || renders["b"] != 1 {
		t.Errorf("renders = %v, want the listing again and b still cached", renders)
	}

	// Unpublishing or deleting a page of the type drops the listing too.
	ctx := context.Background()
	coll := e.c.Collection("pages.page")
	c := e.entry(t, "c")
	un, err := coll.Unpublish(ctx, e.site.ID, c.ID, c.Version, 7)
	if err != nil {
		t.Fatal(err)
	}
	e.announce(events.ContentUnpublished, un)
	if body := e.get("/list").Body.String(); strings.Contains(body, `<a href="/c">`) || renders["list"] != 3 {
		t.Errorf("listing after an unpublish (%d renders):\n%s", renders["list"], body)
	}
	d := e.entry(t, "d")
	if _, err := coll.Delete(ctx, e.site.ID, d.ID, d.Version, 7); err != nil {
		t.Fatal(err)
	}
	e.announce(events.ContentDeleted, d)
	if body := e.get("/list").Body.String(); strings.Contains(body, `<a href="/d">`) || renders["list"] != 4 {
		t.Errorf("listing after a delete (%d renders):\n%s", renders["list"], body)
	}
}

// A read that fails during a render (the listing, the translations: a client that left, a locked database) leaves
// the page incomplete: it is answered but not kept in the render cache, so the next visitor renders it again
// (final review I1).
func TestFailedReadsNotCached(t *testing.T) {
	e := newEnv(t, "plain")
	e.putPage(t, "b", `{"title":"B"}`)
	e.putPage(t, "list", `{"title":"List"}`, block("listing", `{"type":"pages.page","limit":3}`))
	renders := e.countRenders()
	fail := errors.New("database is locked")

	listed := e.p.listed
	e.p.listed = func(context.Context, int64, string, string, int) ([]content.Entry, error) { return nil, fail }
	e.get("/list")
	e.get("/list")
	if renders["list"] != 2 {
		t.Errorf("listing renders = %d, want 2 (a listing that failed is not cached)", renders["list"])
	}
	e.p.listed = listed

	live := e.p.live
	e.p.live = func(context.Context, int64, string, string) ([]content.Entry, error) { return nil, fail }
	e.get("/b")
	e.get("/b")
	if renders["b"] != 2 {
		t.Errorf("renders of b = %d, want 2 (translations that failed are not cached)", renders["b"])
	}
	e.p.live = live
	e.get("/b")
	e.get("/b")
	if renders["b"] != 3 {
		t.Errorf("renders of b = %d, want 3 (a whole render is cached again)", renders["b"])
	}
}
