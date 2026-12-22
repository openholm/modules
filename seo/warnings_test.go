package seo_test

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"openholm.com/core/module"
	"openholm.com/modules/content"
)

// draft creates a draft of type typ and returns the pointers of its warnings, sorted.
func (e env) draft(t *testing.T, typ, slug, fields string) (module.Entry, []string) {
	t.Helper()
	en, err := e.c.Collection(typ).Create(context.Background(), module.SaveInput{
		SiteID: e.site.ID, Locale: "en", Slug: slug, By: 7, Fields: json.RawMessage(fields), Blocks: json.RawMessage(`[]`),
	})
	if err != nil {
		t.Fatal(err)
	}
	return en, pointersOf(en)
}

func pointersOf(en module.Entry) []string {
	out := []string{}
	for _, w := range en.Warnings {
		out = append(out, w.Pointer)
	}
	slices.Sort(out)
	return out
}

func wantPointers(t *testing.T, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("warnings at %v, want %v", got, want)
	}
}

const (
	atDesc  = "/fields/description"
	atTitle = "/fields/seo/title"
	atImage = "/fields/seo/image/id"
)

func TestWarnings(t *testing.T) {
	e := newEnv(t, "head")
	img := mval(e.file(t, "0a0a0a0a0a0a", "image/png", 2400, 1260), "A")
	svg := mval(e.file(t, "0d0d0d0d0d0d", "image/svg+xml", 64, 64), "V")
	x := func(n int) string { return strings.Repeat("x", n) }
	for _, c := range []struct {
		name, slug, fields string
		want               []string
	}{
		{"title only", "a1", `{"title":"T"}`, []string{atDesc, atImage}},
		{"cover", "a2", `{"title":"T","description":"D","cover":` + img + `}`, nil},
		{"social image", "a3", `{"title":"T","description":"D","seo":{"image":` + img + `}}`, nil},
		{"svg cover", "a4", `{"title":"T","description":"D","cover":` + svg + `}`, []string{atImage}},
		{"svg social image, cover", "a5", `{"title":"T","description":"D","cover":` + img + `,"seo":{"image":` + svg + `}}`, nil},
		{"160 letters", "a6", `{"title":"T","description":"` + strings.Repeat("ї", 160) + `","cover":` + img + `}`, nil},
		{"161 letters", "a7", `{"title":"T","description":"` + strings.Repeat("ї", 161) + `","cover":` + img + `}`, []string{atDesc}},
		{"title 56", "a8", `{"title":"` + x(56) + `","description":"D","cover":` + img + `}`, nil},
		{"title 57", "a9", `{"title":"` + x(57) + `","description":"D","cover":` + img + `}`, []string{atTitle}},
		{"short SEO title", "b1", `{"title":"` + x(57) + `","description":"D","cover":` + img + `,"seo":{"title":"Short"}}`, nil},
		{"noindex", "b2", `{"title":"T","seo":{"noindex":true}}`, nil},
		{"blank description", "b3", `{"title":"T","description":"  ","cover":` + img + `}`, []string{atDesc}},
	} {
		t.Run(c.name, func(t *testing.T) {
			en, got := e.draft(t, "pages.page", c.slug, c.fields)
			wantPointers(t, got, c.want...)
			for _, w := range en.Warnings {
				if !w.Advice {
					t.Errorf("%+v is not marked as advice", w)
				}
			}
		})
	}
}

// The home page's title is its SEO title, else the site name, without the pattern.
func TestWarningsHome(t *testing.T) {
	for _, c := range []struct {
		name, seo string
		want      []string
	}{
		{"site name", `{}`, nil},
		{"60", `{"title":"` + strings.Repeat("x", 60) + `"}`, nil},
		{"61", `{"title":"` + strings.Repeat("x", 61) + `"}`, []string{atTitle}},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, "head")
			img := mval(e.file(t, "0a0a0a0a0a0a", "image/png", 2400, 1260), "A")
			_, got := e.draft(t, "pages.page", "home", `{"title":"`+strings.Repeat("x", 57)+`","description":"D","cover":`+img+`,"seo":`+c.seo+`}`)
			wantPointers(t, got, c.want...)
		})
	}
}

func TestWarningsModuleOff(t *testing.T) {
	e := newEnv(t, "head")
	if err := e.app.Sites().SetModule(context.Background(), e.site.ID, "seo", false, 0); err != nil {
		t.Fatal(err)
	}
	_, got := e.draft(t, "pages.page", "a", `{"title":"T"}`)
	wantPointers(t, got)
}

func (e env) define(t *testing.T, name, desc, props string, withSEO bool) {
	t.Helper()
	if err := e.c.DefineType(content.TypeDef{
		Name: name, DescriptionField: desc, SEO: withSEO, Path: func(slug string) string { return "/x/" + slug },
		Fields: []byte(`{"type":"object","properties":{"title":{"type":"string"},` + props + `}}`),
	}); err != nil {
		t.Fatal(err)
	}
}

func TestWarningsWithoutCover(t *testing.T) {
	e := newEnv(t, "head")
	e.define(t, "test.term", "summary", `"summary":{"type":"string"},"seo":{"type":"object"}`, true)
	_, got := e.draft(t, "test.term", "a", `{"title":"T"}`)
	wantPointers(t, got, "/fields/summary")
}

func TestWarningsWithoutSEO(t *testing.T) {
	e := newEnv(t, "head")
	e.define(t, "test.plain", "summary", `"summary":{"type":"string"},"cover":{"type":"object"}`, false)
	_, got := e.draft(t, "test.plain", "a", `{"title":"T"}`)
	wantPointers(t, got)
}

// A cover kept on the default language counts for its translations.
func TestWarningsSharedCover(t *testing.T) {
	e := newEnv(t, "head")
	e.define(t, "test.item", "summary", `"summary":{"type":"string"},"cover":{"type":"object","x-openholm-shared":true},"seo":{"type":"object"}`, true)
	e.addLocale(t, "uk")
	img := mval(e.file(t, "0a0a0a0a0a0a", "image/png", 2400, 1260), "A")
	src, got := e.draft(t, "test.item", "a", `{"title":"T","summary":"S","cover":`+img+`}`)
	wantPointers(t, got)
	tr, err := e.c.Collection("test.item").Translate(context.Background(), e.site.ID, src.ID, "uk", "copy", 7)
	if err != nil {
		t.Fatal(err)
	}
	wantPointers(t, pointersOf(tr))
}

// The messages say only what holds for every type (terms and authors have no generated description) and pattern.
func TestWarningMessages(t *testing.T) {
	e := newEnv(t, "head")
	long := strings.Repeat("x", 70)
	msg := func(slug, pointer string) string {
		t.Helper()
		en, _ := e.draft(t, "pages.page", slug, `{"title":"`+long+`"}`)
		for _, w := range en.Warnings {
			if w.Pointer == pointer {
				return w.Message
			}
		}
		t.Fatalf("no warning at %s", pointer)
		return ""
	}
	if got, want := msg("a", atDesc), "No description of its own: search results show text picked from the page"; got != want {
		t.Errorf("description: %q, want %q", got, want)
	}
	if got, want := msg("b", atTitle), "Page title is 74 characters with the site name: search results show about 60"; got != want {
		t.Errorf("title: %q, want %q", got, want)
	}
	e.setting(t, "seo", `{"titlePattern":"{page}"}`)
	if got, want := msg("c", atTitle), "Page title is 70 characters: search results show about 60"; got != want {
		t.Errorf("title without the site name: %q, want %q", got, want)
	}
}
