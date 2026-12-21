package blocks

import (
	"context"
	"encoding/json"
	"fmt"
	"html/template"
	"reflect"
	"strings"
	"testing"

	"openholm.com/core/media"
	"openholm.com/core/module"
	"openholm.com/core/theme"
)

// fakeMedia resolves {"id", "alt"} values: the kind is kinds[id] (image by default), "dead00000000" resolves to nil. It
// records the ids in call order, and every ref shares one ImagePage.
type fakeMedia struct {
	kinds map[string]string
	calls []string
	page  module.ImagePage
}

func (f *fakeMedia) resolve(v any) *module.MediaRef {
	m, _ := v.(map[string]any)
	id, _ := m["id"].(string)
	alt, _ := m["alt"].(string)
	f.calls = append(f.calls, id)
	if id == "dead00000000" || !media.ValidPID(id) { // the core resolves a malformed id to nil too
		return nil
	}
	kind := f.kinds[id]
	if kind == "" {
		kind = "image"
	}
	return &module.MediaRef{MediaInfo: module.MediaInfo{PID: id, Kind: kind, URL: "/_media/" + id + "/f"}, Alt: alt, Page: &f.page}
}

func mv(id, alt string) string { return fmt.Sprintf(`{"id":%q,"alt":%q}`, id, alt) }

func TestMediaBlockSchemas(t *testing.T) {
	m := New()
	ok := func(b Block) {
		t.Helper()
		if errs := m.Check(b); len(errs) != 0 {
			t.Errorf("%s %s: %v", b.Type, b.Data, errs)
		}
	}
	bad := func(b Block) {
		t.Helper()
		if errs := m.Check(b); len(errs) == 0 {
			t.Errorf("%s %s accepted", b.Type, b.Data)
		}
	}
	img := mv("0a0a0a0a0a0a", "A")
	ok(blk("image", "", `{"image":`+img+`,"caption":"Hi","link":"/about"}`))
	ok(blk("image", "", `{"image":{"id":"0a0a0a0a0a0a","alt":"A","dark":{"id":"0b0b0b0b0b0b"}}}`))
	bad(blk("image", "", `{"caption":"no image"}`))
	bad(blk("image", "", `{"image":`+img+`,"caption":"`+strings.Repeat("x", 301)+`"}`))
	bad(blk("image", "", `{"image":`+img+`,"link":"javascript:x"}`))
	bad(blk("image", "", `{"image":{"id":"nope"}}`))
	items := func(n int) string {
		var parts []string
		for i := range n {
			parts = append(parts, mv(fmt.Sprintf("%012x", i), "x"))
		}
		return `{"items":[` + strings.Join(parts, ",") + `]}`
	}
	ok(blk("gallery", "", items(1)))
	ok(blk("gallery", "", items(50)))
	bad(blk("gallery", "", items(0)))
	bad(blk("gallery", "", items(51)))
	ok(blk("video", "", `{"video":{"id":"0c0c0c0c0c0c"}}`))
	bad(blk("video", "", `{}`))
	ok(blk("hero", "", `{"title":"T","image":`+img+`}`))
	ok(blk("hero", "", `{"title":"T","image":{"id":"0a0a0a0a0a0a","dark":{"id":"0b0b0b0b0b0b"}}}`))

	// The fields carry the core's media mark with their kinds.
	schemas := m.Schemas()
	want := map[string]struct {
		path string
		opts media.FieldOpts
	}{
		"image":   {"image", media.FieldOpts{Types: []string{"image", "svg", "gif"}, Pair: true}},
		"video":   {"video", media.FieldOpts{Types: []string{"video"}}},
		"hero":    {"image", media.FieldOpts{Types: []string{"image"}, Pair: true}},
		"gallery": {"items", media.FieldOpts{Types: []string{"image"}}},
	}
	for typ, w := range want {
		var s struct {
			Properties map[string]json.RawMessage `json:"properties"`
		}
		if err := json.Unmarshal(schemas[typ].Schema, &s); err != nil {
			t.Fatal(err)
		}
		field := s.Properties[w.path]
		if typ == "gallery" {
			var arr struct {
				Items json.RawMessage `json:"items"`
			}
			json.Unmarshal(field, &arr)
			field = arr.Items
		}
		var got, exp any
		json.Unmarshal(field, &got)
		json.Unmarshal([]byte(media.Field(w.opts)), &exp)
		if !reflect.DeepEqual(got, exp) {
			t.Errorf("%s.%s = %s", typ, w.path, field)
		}
	}
	for typ, label := range map[string]string{"image": "Image", "gallery": "Gallery", "video": "Video"} {
		if schemas[typ].Label != label {
			t.Errorf("%s label = %q", typ, schemas[typ].Label)
		}
	}

	// A listing exists once a content type with an address is listable; its type is one of them.
	if m.Known("listing") {
		t.Fatal("listing defined before any listable type")
	}
	if err := m.Listable("pages.page"); err != nil {
		t.Fatal(err)
	}
	if err := m.Listable("blog.post"); err != nil {
		t.Fatal(err)
	}
	if err := m.Listable("pages.page"); err != nil {
		t.Fatal(err)
	}
	ok(blk("listing", "", `{"type":"pages.page"}`))
	ok(blk("listing", "", `{"type":"blog.post","limit":48}`))
	ok(blk("listing", "", `{"type":"pages.page","limit":1}`))
	bad(blk("listing", "", `{"type":"other.type"}`))
	bad(blk("listing", "", `{"type":"pages.page","limit":0}`))
	bad(blk("listing", "", `{"type":"pages.page","limit":49}`))
	bad(blk("listing", "", `{"limit":3}`))
	var ls struct {
		Properties struct {
			Type struct {
				Enum []string `json:"enum"`
			} `json:"type"`
			Limit struct {
				Default int `json:"default"`
			} `json:"limit"`
		} `json:"properties"`
	}
	json.Unmarshal(m.Schemas()["listing"].Schema, &ls)
	if !reflect.DeepEqual(ls.Properties.Type.Enum, []string{"blog.post", "pages.page"}) || ls.Properties.Limit.Default != 12 ||
		m.Schemas()["listing"].Label != "Listing" {
		t.Errorf("listing schema = %s", m.Schemas()["listing"].Schema)
	}
}

// Media values become resolved refs in the views, in place and in order; a value that does not resolve, and any
// value without a resolver, is nil: a template never sees a raw value.
func TestViewsResolveMedia(t *testing.T) {
	m := New()
	f := &fakeMedia{kinds: map[string]string{"0c0c0c0c0c0c": "video"}}
	bs := []Block{
		blk("paragraph", "", `{"spans":[{"text":"x"}]}`),
		blk("hero", "", `{"title":"T","image":`+mv("0a0a0a0a0a0a", "Hero")+`}`),
		blk("gallery", "", `{"items":[`+mv("000000000003", "c")+`,`+mv("dead00000000", "")+`,`+mv("000000000001", "a")+`]}`),
		blk("video", "", `{"video":{"id":"0c0c0c0c0c0c"}}`),
		blk("image", "", `{"image":`+mv("0b0b0b0b0b0b", "Img")+`,"caption":"Cap"}`),
		// A draft may hold a malformed value: it is nil too.
		blk("image", "", `{"image":{"id":"not a pid"},"caption":"Bad"}`),
		blk("gallery", "", `{"items":["0a0a0a0a0a0a",7]}`),
	}
	vs, err := m.Views(bs, ViewOptions{Media: f.resolve})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := f.calls, []string{"0a0a0a0a0a0a", "000000000003", "dead00000000", "000000000001", "0c0c0c0c0c0c", "0b0b0b0b0b0b",
		"not a pid"}; !reflect.DeepEqual(got, want) {
		t.Errorf("resolved %v, want %v", got, want)
	}
	if r, _ := vs[1].Data["image"].(*module.MediaRef); r == nil || r.Alt != "Hero" || vs[1].Data["title"] != "T" {
		t.Errorf("hero = %#v", vs[1].Data)
	}
	items, _ := vs[2].Data["items"].([]any)
	if len(items) != 3 || items[0].(*module.MediaRef).Alt != "c" || items[1].(*module.MediaRef) != nil || items[2].(*module.MediaRef).Alt != "a" {
		t.Errorf("gallery = %#v", vs[2].Data["items"])
	}
	if r, _ := vs[3].Data["video"].(*module.MediaRef); r == nil || r.Kind != "video" {
		t.Errorf("video = %#v", vs[3].Data)
	}
	if r, _ := vs[4].Data["image"].(*module.MediaRef); r == nil || vs[4].Data["caption"] != "Cap" {
		t.Errorf("image = %#v", vs[4].Data)
	}
	if r, ok := vs[5].Data["image"].(*module.MediaRef); !ok || r != nil {
		t.Errorf("malformed image = %#v", vs[5].Data["image"])
	}
	for i, it := range vs[6].Data["items"].([]any) {
		if r, ok := it.(*module.MediaRef); !ok || r != nil {
			t.Errorf("malformed gallery item %d = %#v", i, it)
		}
	}
	// No page image was marked without LCP.
	for _, v := range vs {
		if r, _ := v.Data["image"].(*module.MediaRef); r != nil && r.LCP {
			t.Errorf("%s marked", v.Type)
		}
	}

	// Without a resolver every media value is nil.
	vs, err = m.Views(bs, ViewOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if r := vs[1].Data["image"].(*module.MediaRef); r != nil {
		t.Errorf("unresolved hero image = %#v", r)
	}
	for _, it := range vs[2].Data["items"].([]any) {
		if it.(*module.MediaRef) != nil {
			t.Errorf("unresolved gallery item = %#v", it)
		}
	}
}

// With LCP the first picture of the blocks is the page's main image: a video or a missing file is passed over.
func TestViewsMarkFirstPicture(t *testing.T) {
	m := New()
	f := &fakeMedia{kinds: map[string]string{"0c0c0c0c0c0c": "video"}}
	bs := []Block{
		blk("video", "", `{"video":{"id":"0c0c0c0c0c0c"}}`),
		blk("gallery", "", `{"items":[`+mv("dead00000000", "")+`,`+mv("000000000001", "a")+`,`+mv("000000000002", "b")+`]}`),
		blk("image", "", `{"image":`+mv("0b0b0b0b0b0b", "Img")+`}`),
	}
	vs, err := m.Views(bs, ViewOptions{Media: f.resolve, LCP: true})
	if err != nil {
		t.Fatal(err)
	}
	items := vs[1].Data["items"].([]any)
	if !items[1].(*module.MediaRef).LCP || items[2].(*module.MediaRef).LCP || vs[2].Data["image"].(*module.MediaRef).LCP ||
		vs[0].Data["video"].(*module.MediaRef).LCP {
		t.Error("want only the first gallery picture marked")
	}
	// The page knows it marks its main image: no other image takes the first-image priority.
	if f.page.Eager(false) {
		t.Error("page not marked")
	}
}

// A listing asks for its type and limit (12 by default) and shows the cards with their covers resolved; with LCP
// a first card's cover is the main image when no picture comes before it.
func TestViewsListing(t *testing.T) {
	m := New()
	if err := m.Listable("pages.page"); err != nil {
		t.Fatal(err)
	}
	f := &fakeMedia{}
	var asked []string
	list := func(typ string, limit int) []ListItem {
		asked = append(asked, fmt.Sprintf("%s/%d", typ, limit))
		return []ListItem{
			{Title: "One", Description: "First", URL: "/one", Cover: map[string]any{"id": "000000000001", "alt": "c1"}},
			{Title: "Two", URL: "/two"},
		}
	}
	vs, err := m.Views([]Block{blk("listing", "", `{"type":"pages.page"}`), blk("listing", "", `{"type":"pages.page","limit":3}`)},
		ViewOptions{Media: f.resolve, List: list, LCP: true})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(asked, []string{"pages.page/12", "pages.page/3"}) {
		t.Errorf("asked %v", asked)
	}
	cards, _ := vs[0].Data["items"].([]ListCard)
	if len(cards) != 2 || cards[0].Title != "One" || cards[0].Description != "First" || cards[0].URL != "/one" ||
		cards[0].Cover == nil || cards[0].Cover.Alt != "c1" || !cards[0].Cover.LCP || cards[1].Cover != nil {
		t.Fatalf("cards = %+v", vs[0].Data["items"])
	}
	if c2 := vs[1].Data["items"].([]ListCard); c2[0].Cover.LCP {
		t.Error("second listing's cover marked too")
	}
	// Without List a listing shows nothing.
	vs, _ = m.Views([]Block{blk("listing", "", `{"type":"pages.page"}`)}, ViewOptions{})
	if cards, _ := vs[0].Data["items"].([]ListCard); len(cards) != 0 {
		t.Errorf("no List: %+v", cards)
	}
}

// stubImg stands in for the core's img: the preset, the alt, whether the ref is the page's main image and, for a
// light/dark pair, the dark version's pid.
func stubImg(theme.Handle) template.FuncMap {
	return template.FuncMap{"img": func(v any, preset string, opts ...string) template.HTML {
		r, _ := v.(*module.MediaRef)
		if r == nil {
			return ""
		}
		dark := ""
		if r.Dark != nil {
			dark = fmt.Sprintf(` data-dark="%s"`, r.Dark.PID)
		}
		return template.HTML(fmt.Sprintf(`<img data-preset="%s" alt="%s" data-lcp="%v"%s>`, preset, template.HTMLEscapeString(r.Alt), r.LCP, dark))
	}}
}

func TestDefaultMediaTemplates(t *testing.T) {
	m := New()
	if err := m.Listable("pages.page"); err != nil {
		t.Fatal(err)
	}
	th := loadTheme(t, nil)
	f := &fakeMedia{kinds: map[string]string{"0c0c0c0c0c0c": "video"}}
	resolve := func(v any) *module.MediaRef {
		r := f.resolve(v)
		if r != nil && r.Kind == "video" {
			r.Caption = "Clip"
			r.Poster = &module.MediaRef{MediaInfo: module.MediaInfo{Kind: "image"},
				Srcset: func(p string) (module.MediaSrcset, bool) {
					return module.MediaSrcset{Src: module.MediaVariant{URL: "/poster/" + p, Width: 1200, Height: 675}}, true
				}}
		}
		if r != nil && r.PID == "0b0b0b0b0b0b" {
			r.Caption = "File caption"
		}
		return r
	}
	list := func(string, int) []ListItem {
		return []ListItem{{Title: "One & more", Description: "D", URL: "/one", Cover: map[string]any{"id": "000000000001", "alt": "c1"}}, {Title: "Two", URL: "/two"}}
	}
	vs, err := m.Views([]Block{
		blk("image", "pic", `{"image":`+mv("0a0a0a0a0a0a", "A <b>")+`,"caption":"Cap","link":"/about"}`),
		blk("image", "", `{"image":`+mv("0b0b0b0b0b0b", "B")+`}`),
		blk("image", "", `{"image":`+mv("dead00000000", "")+`,"caption":"orphan"}`),
		blk("gallery", "g", `{"items":[`+mv("000000000003", "c")+`,`+mv("dead00000000", "")+`,`+mv("000000000001", "a")+`]}`),
		blk("video", "", `{"video":{"id":"0c0c0c0c0c0c"}}`),
		blk("listing", "", `{"type":"pages.page"}`),
		blk("hero", "", `{"title":"T","image":`+mv("0d0d0d0d0d0d", "H")+`}`),
	}, ViewOptions{Media: resolve, List: list})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		`<figure class="image" id="pic"><a href="/about"><img data-preset="content" alt="A &lt;b&gt;" data-lcp="false"></a><figcaption>Cap</figcaption></figure>`,
		// No caption on the use: the file's caption.
		`<figure class="image"><img data-preset="content" alt="B" data-lcp="false"><figcaption>File caption</figcaption></figure>`,
		// A file that does not resolve prints nothing at all.
		``,
		`<div class="gallery" id="g"><figure><img data-preset="thumb" alt="c" data-lcp="false"></figure><figure><img data-preset="thumb" alt="a" data-lcp="false"></figure></div>`,
		`<figure class="video"><video controls preload="none" playsinline poster="/poster/content" width="1200" height="675" src="/_media/0c0c0c0c0c0c/f"></video><figcaption>Clip</figcaption></figure>`,
		`<ul class="listing"><li><a href="/one"><img data-preset="card" alt="c1" data-lcp="false"><span>One &amp; more</span></a><p>D</p></li><li><a href="/two"><span>Two</span></a></li></ul>`,
	}
	for i, w := range want {
		if got := run(t, th, "block/"+vs[i].Type, vs[i]); got != w {
			t.Errorf("block %d (%s):\n%s\nwant\n%s", i, vs[i].Type, got, w)
		}
	}
	if hero := run(t, th, "block/hero", vs[6]); !strings.Contains(hero, `<div class="hero-image"><img data-preset="content" alt="H" data-lcp="false"></div>`) {
		t.Errorf("hero = %s", hero)
	}
	// A video without a poster has no size of its own; a file that is not a video prints nothing.
	f.kinds["0e0e0e0e0e0e"] = "image"
	vs, _ = m.Views([]Block{blk("video", "", `{"video":{"id":"0c0c0c0c0c0c"}}`), blk("video", "", `{"video":{"id":"0e0e0e0e0e0e"}}`)},
		ViewOptions{Media: f.resolve})
	if got := run(t, th, "block/video", vs[0]); got != `<figure class="video"><video controls preload="none" playsinline src="/_media/0c0c0c0c0c0c/f"></video></figure>` {
		t.Errorf("video without poster = %s", got)
	}
	if got := run(t, th, "block/video", vs[1]); got != "" {
		t.Errorf("image as video = %s", got)
	}
}

// The default templates' presets are declared by the module, with the default theme's specs (a theme that names
// the same preset replaces it).
func TestDefaultPresets(t *testing.T) {
	r := &capture{}
	if err := New().Register(r); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"content": "fit 1200x webp q80", "card": "fill 800x500 webp q80", "thumb": "fit 600x webp q75"}
	if !reflect.DeepEqual(r.presets, want) {
		t.Errorf("presets = %v", r.presets)
	}
}

// The light/dark pair of a hero or image block reaches the resolver whole (the core resolves the dark version with
// its pair) and the default templates hand the resolved pair to img, which prints the <picture> (core TestImgDarkPair).
func TestDarkPairReachesImg(t *testing.T) {
	m := New()
	var asked []any
	resolve := func(v any) *module.MediaRef {
		asked = append(asked, v)
		val, _ := v.(map[string]any)
		id, _ := val["id"].(string)
		r := &module.MediaRef{MediaInfo: module.MediaInfo{PID: id, Kind: "image"}, Alt: "A"}
		if d, ok := val["dark"].(map[string]any); ok {
			did, _ := d["id"].(string)
			r.Dark = &module.MediaRef{MediaInfo: module.MediaInfo{PID: did, Kind: "image"}}
		}
		return r
	}
	pair := `{"id":"0a0a0a0a0a0a","alt":"A","dark":{"id":"0b0b0b0b0b0b"}}`
	vs, err := m.Views([]Block{blk("hero", "", `{"title":"T","image":`+pair+`}`), blk("image", "", `{"image":`+pair+`}`)},
		ViewOptions{Media: resolve})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"id": "0a0a0a0a0a0a", "alt": "A", "dark": map[string]any{"id": "0b0b0b0b0b0b"}}
	if len(asked) != 2 || !reflect.DeepEqual(asked[0], want) || !reflect.DeepEqual(asked[1], want) {
		t.Errorf("resolver asked %v", asked)
	}
	th := loadTheme(t, nil)
	for i, v := range vs {
		if got := run(t, th, "block/"+v.Type, v); !strings.Contains(got, `data-dark="0b0b0b0b0b0b"`) {
			t.Errorf("block %d (%s) = %s", i, v.Type, got)
		}
	}
}

// A prepare step names the pictures it resolved itself: they take part in the LCP mark at the block's place.
func TestViewsPreparedPictures(t *testing.T) {
	m := New()
	f := &fakeMedia{}
	if err := m.Define(Def{Type: "covers", Schema: []byte(`{"type":"object"}`),
		Prepare: func(ctx context.Context, data map[string]any) (map[string]any, error) {
			r := f.resolve(map[string]any{"id": "000000000001", "alt": "c"})
			Pictures(ctx, nil, r)
			return map[string]any{"cover": r}, nil
		}}); err != nil {
		t.Fatal(err)
	}
	img := blk("image", "", `{"image":`+mv("0b0b0b0b0b0b", "Img")+`}`)
	for name, c := range map[string]struct {
		bs    []Block
		cover int
		lcp   bool
		on    bool
	}{
		"first":  {[]Block{blk("covers", "", `{}`), img}, 0, true, true},
		"later":  {[]Block{img, blk("covers", "", `{}`)}, 1, false, true},
		"no LCP": {[]Block{blk("covers", "", `{}`), img}, 0, false, false},
	} {
		vs, err := m.Views(c.bs, ViewOptions{Media: f.resolve, LCP: c.on})
		if err != nil {
			t.Fatal(err)
		}
		if got := vs[c.cover].Data["cover"].(*module.MediaRef).LCP; got != c.lcp {
			t.Errorf("%s: cover marked = %v, want %v", name, got, c.lcp)
		}
	}
	Pictures(context.Background(), nil) // outside a render: nothing to mark
}
