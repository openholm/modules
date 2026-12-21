package seo_test

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"strings"
	"testing"

	"openholm.com/modules/content"
	"openholm.com/modules/seo"
)

// A type with a SitemapPath hook is listed at the hook's address, its hreflang alternates carry the hook's
// addresses too, and an entry the hook refuses is absent.
func TestSitemapPathHook(t *testing.T) {
	e := newEnv(t, "head")
	e.addLocale(t, "uk")
	hook := func(_ context.Context, _ int64, en content.Entry) (string, bool) {
		switch en.Slug {
		case "a", "a-uk":
			return "/x/" + en.Slug + "/b", true
		}
		return "", false
	}
	if err := e.c.DefineType(content.TypeDef{
		Name: "seotest.doc", TitleField: "title", SEO: true,
		Fields: []byte(`{"type":"object","additionalProperties":false,"required":["title"],"properties":{"title":{"type":"string"},` + seo.FieldsProperty + `}}`),
		Path:   func(slug string) string { return "/plain/" + slug }, SitemapPath: hook,
	}); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	put := func(locale, slug string) content.Entry {
		t.Helper()
		en, err := e.c.Put(ctx, content.PutInput{
			SiteID: e.site.ID, Type: "seotest.doc", Locale: locale, Slug: slug, Status: "published",
			Fields: json.RawMessage(`{"title":"T"}`),
		})
		if err != nil {
			t.Fatal(err)
		}
		return en
	}
	en, uk := put("en", "a"), put("uk", "a-uk")
	put("en", "hidden")
	// uk joins the document of en.
	if _, err := e.db.ExecContext(ctx, `UPDATE content_entries SET doc_id = ? WHERE id = ?`, en.DocID, uk.ID); err != nil {
		t.Fatal(err)
	}

	raw := body(t, e.get("/sitemap.xml"))
	var doc sitemapDoc
	if err := xml.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("sitemap is not XML: %v\n%s", err, raw)
	}
	wantNotIn(t, raw, "hidden", "/plain/")
	var locs []string
	for _, u := range doc.URLs {
		locs = append(locs, u.Loc)
	}
	if got, want := strings.Join(locs, " "), "http://p.localhost/x/a/b http://p.localhost/uk/x/a-uk/b"; got != want {
		t.Fatalf("locs = %s, want %s", got, want)
	}
	var alts []string
	for _, l := range doc.URLs[0].Links {
		alts = append(alts, l.Hreflang+" "+l.Href)
	}
	want := "en http://p.localhost/x/a/b, uk http://p.localhost/uk/x/a-uk/b, x-default http://p.localhost/x/a/b"
	if got := strings.Join(alts, ", "); got != want {
		t.Errorf("alternates = %s, want %s", got, want)
	}
}

// On a site with every language prefixed the sitemap lists the prefixed addresses, x-default included.
func TestSitemapPrefixed(t *testing.T) {
	e := prefixedEnv(t)
	e.page(t, "en", "about", `{"title":"About"}`)
	e.translate(t, "about", "uk", "pro-mene", `{"title":"Pro"}`)

	raw := body(t, e.get("/sitemap.xml"))
	var doc sitemapDoc
	if err := xml.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("sitemap is not XML: %v\n%s", err, raw)
	}
	var locs []string
	for _, u := range doc.URLs {
		locs = append(locs, u.Loc)
		var alts []string
		for _, l := range u.Links {
			alts = append(alts, l.Hreflang+" "+l.Href)
		}
		if got, want := strings.Join(alts, ", "), "en http://p.localhost/en/about, uk http://p.localhost/uk/pro-mene, x-default http://p.localhost/en/about"; got != want {
			t.Errorf("%s alternates = %s, want %s", u.Loc, got, want)
		}
	}
	if got, want := strings.Join(locs, ", "), "http://p.localhost/en/about, http://p.localhost/uk/pro-mene"; got != want {
		t.Errorf("locs = %s, want %s", got, want)
	}
	wantNotIn(t, raw, "http://p.localhost/about")
}

// On a site with every language prefixed the non-page addresses stay unprefixed: they answer 200 without a redirect,
// robots names the unprefixed sitemap, and their prefixed twins are no such page.
func TestNonPageRoutesPrefixed(t *testing.T) {
	e := prefixedEnv(t)
	e.setting(t, "seo", `{"visible":true}`)

	for _, path := range []string{"/robots.txt", "/sitemap.xml"} {
		rec := e.get(path)
		if rec.Code != 200 || rec.Header().Get("Location") != "" {
			t.Errorf("%s = %d Location %q, want 200 without one", path, rec.Code, rec.Header().Get("Location"))
		}
	}
	if got, want := body(t, e.get("/robots.txt")), "User-agent: *\nAllow: /\nSitemap: http://p.localhost/sitemap.xml\n"; got != want {
		t.Errorf("robots = %q, want %q", got, want)
	}
	for _, path := range []string{"/en/sitemap.xml", "/en/robots.txt", "/uk/sitemap.xml", "/uk/robots.txt"} {
		if rec := e.get(path); rec.Code != 404 {
			t.Errorf("%s = %d, want 404", path, rec.Code)
		}
	}
}
