package seo_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"openholm.com/core/rendercache"
	"openholm.com/modules/content"
	"openholm.com/modules/seo"
)

// llmsOK reads /llms.txt and fails unless it answers 200 as Markdown.
func llmsOK(t *testing.T, e env) string {
	t.Helper()
	rec := e.get("/llms.txt")
	if rec.Code != 200 {
		t.Fatalf("/llms.txt = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/markdown; charset=utf-8" {
		t.Errorf("content type = %q", ct)
	}
	return body(t, rec)
}

// The file lists the live, indexable pages of the default language under the site name, tagline and intro.
func TestLLMSList(t *testing.T) {
	e := newEnv(t, "head")
	e.setting(t, "general", `{"name":"P","tagline":{"en":"Small studio"}}`)
	e.setting(t, "seo", `{"visible":true,"llmsIntro":"  We make things.\n\nSmall and slow.  "}`)
	e.page(t, "en", "about", `{"title":"About","description":"Who we are"}`)
	e.page(t, "en", "contacts", `{"title":"Contacts"}`)
	e.page(t, "en", "secret", `{"title":"Secret","seo":{"noindex":true}}`)
	want := "# P\n\n> Small studio\n\nWe make things.\n\nSmall and slow.\n\n## Pages\n\n" +
		"- [About](http://p.localhost/about): Who we are\n- [Contacts](http://p.localhost/contacts)\n"
	if got := llmsOK(t, e); got != want {
		t.Errorf("llms.txt =\n%s\nwant\n%s", got, want)
	}
}

// Brackets in a title are escaped and line breaks become spaces, so every entry stays one Markdown line.
func TestLLMSEscaping(t *testing.T) {
	e := newEnv(t, "head")
	e.setting(t, "seo", `{"visible":true}`)
	e.page(t, "en", "a", `{"title":"A [b]\nc \\ d","description":"one\n\ntwo"}`)
	e.page(t, "en", "b", `{"title":"Plain","seo":{"title":"From SEO"}}`)
	got := llmsOK(t, e)
	wantIn(t, got, "- [A \\[b\\] c \\\\ d](http://p.localhost/a): one two\n", "- [From SEO](http://p.localhost/b)\n")
	wantNotIn(t, got, "Plain")
}

// Each line names the other languages of its document; an entry with no default-language copy is left out.
func TestLLMSOtherLanguages(t *testing.T) {
	e := newEnv(t, "head")
	e.addLocale(t, "uk")
	e.setting(t, "seo", `{"visible":true}`)
	e.page(t, "en", "about", `{"title":"About"}`)
	e.translate(t, "about", "uk", "pro-mene", `{"title":"Pro mene"}`)
	e.page(t, "uk", "tilky", `{"title":"Tilky"}`)
	got := llmsOK(t, e)
	wantIn(t, got, "- [About](http://p.localhost/about) · uk: http://p.localhost/uk/pro-mene\n")
	wantNotIn(t, got, "tilky", "Tilky", "Pro mene")
	if rec := e.get("/uk/llms.txt"); rec.Code != 404 {
		t.Errorf("/uk/llms.txt = %d, want 404", rec.Code)
	}
}

// An unpublished page leaves the file at the next request, cached copy or not.
func TestLLMSUnpublish(t *testing.T) {
	e := newEnv(t, "head")
	e.setting(t, "seo", `{"visible":true}`)
	e.page(t, "en", "about", `{"title":"About"}`)
	e.page(t, "en", "contacts", `{"title":"Contacts"}`)
	wantIn(t, llmsOK(t, e), "[About]")
	e.unpublish(t, "en", "about")
	got := llmsOK(t, e)
	wantNotIn(t, got, "About")
	wantIn(t, got, "[Contacts]")
}

// A site hidden from search engines has no llms.txt, nor has one with the setting off, even after it was served.
func TestLLMSOff(t *testing.T) {
	e := newEnv(t, "head")
	e.page(t, "en", "about", `{"title":"About"}`)
	if rec := e.get("/llms.txt"); rec.Code != 404 {
		t.Errorf("hidden site: /llms.txt = %d, want 404", rec.Code)
	}
	e.setting(t, "seo", `{"visible":true}`)
	llmsOK(t, e)
	e.setting(t, "seo", `{"visible":true,"llms":false}`)
	if rec := e.get("/llms.txt"); rec.Code != 404 {
		t.Errorf("setting off: /llms.txt = %d, want 404", rec.Code)
	}
}

// On a site with every language prefixed the file stays at /llms.txt and lists the prefixed addresses.
func TestLLMSPrefixed(t *testing.T) {
	e := prefixedEnv(t)
	e.setting(t, "seo", `{"visible":true}`)
	e.page(t, "en", "about", `{"title":"About"}`)
	e.translate(t, "about", "uk", "pro-mene", `{"title":"Pro"}`)
	got := llmsOK(t, e)
	wantIn(t, got, "- [About](http://p.localhost/en/about) · uk: http://p.localhost/uk/pro-mene\n")
	if rec := e.get("/en/llms.txt"); rec.Code != 404 {
		t.Errorf("/en/llms.txt = %d, want 404", rec.Code)
	}
	if strings.Count(got, "\n## ") != 1 {
		t.Errorf("want one section:\n%s", got)
	}
}

// A SitemapPath hook that tags the render (blog authors read the posts) does not keep llms.txt or the sitemap
// from a page published after them.
func TestListsFreshWithTaggingHook(t *testing.T) {
	e := newEnv(t, "head")
	e.setting(t, "seo", `{"visible":true}`)
	hook := func(ctx context.Context, _ int64, en content.Entry) (string, bool) {
		rendercache.Tag(ctx, "type:seotest.other")
		return "/doc/" + en.Slug, true
	}
	if err := e.c.DefineType(content.TypeDef{
		Name: "seotest.doc", TitleField: "title", SEO: true,
		Fields: []byte(`{"type":"object","additionalProperties":false,"required":["title"],"properties":{"title":{"type":"string"},` + seo.FieldsProperty + `}}`),
		Path:   func(slug string) string { return "/doc/" + slug }, SitemapPath: hook,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.c.Put(context.Background(), content.PutInput{
		SiteID: e.site.ID, Type: "seotest.doc", Locale: "en", Slug: "a", Status: "published", Fields: json.RawMessage(`{"title":"Doc"}`),
	}); err != nil {
		t.Fatal(err)
	}
	wantIn(t, llmsOK(t, e), "[Doc]")
	wantIn(t, body(t, e.get("/sitemap.xml")), "/doc/a")
	e.page(t, "en", "fresh", `{"title":"Fresh"}`)
	wantIn(t, llmsOK(t, e), "[Fresh](http://p.localhost/fresh)")
	wantIn(t, body(t, e.get("/sitemap.xml")), "http://p.localhost/fresh")
}
