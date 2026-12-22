package sections

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"openholm.com/core/preview"
	"openholm.com/core/themetest"
	"openholm.com/modules/blocks"
)

// previewOf is the editor's preview of the page with slug.
func (e env) previewOf(t *testing.T, slug string) string {
	t.Helper()
	list, err := e.c.Collection("pages.page").List(context.Background(), e.site.ID, "en")
	if err != nil {
		t.Fatal(err)
	}
	for _, en := range list {
		if en.Slug != slug {
			continue
		}
		raw, err := preview.NewStore(e.db, time.Now).Create(context.Background(), e.site.ID, "pages.page", en.ID, preview.KindPanel, time.Hour, 0, false)
		if err != nil {
			t.Fatal(err)
		}
		return e.body(t, "/_preview/"+raw)
	}
	t.Fatalf("no page %q", slug)
	return ""
}

func TestPreviewMarks(t *testing.T) {
	e := newEnv(t)
	e.put(t, "portfolio.project", "en", "nimbus", `{"title":"Nimbus","status":"released","summary":"A vault"}`)
	head := []string{"/title", "/lead", "/link/label"}
	want := map[string][]string{
		"showcase":     {"/eyebrow", "/title", "/lead", "/action/label", "/secondary/label", "/link/label"},
		"intro":        {"/title", "/lead", "/jumps/0/label", "/story/0/spans", "/story/1/spans"},
		"offers":       append(slices.Clone(head), "/items/0/label", "/items/0/title", "/items/0/text"),
		"projects":     head,
		"experience":   append(slices.Clone(head), "/stats/0/value", "/stats/0/label", "/areas/0/title", "/areas/0/text"),
		"reviews":      append(slices.Clone(head), "/items/0/text", "/items/0/author"),
		"career":       append(slices.Clone(head), "/rows/0/when", "/rows/0/text", "/rows/0/detail", "/rows/0/cases/0/task", "/rows/0/cases/0/work", "/rows/0/cases/0/result"),
		"fact-sheet":   append(slices.Clone(head), "/items/0/label", "/items/0/value"),
		"text-section": append(slices.Clone(head), "/body/0/spans", "/button/label"),
		"cta":          append(slices.Clone(head), "/button/label"),
	}
	for typ, data := range full {
		slug := typ + "-page" // /projects is the portfolio's own
		e.put(t, "pages.page", "en", slug, `{"title":"Page"}`, blocks.Block{Type: typ, Data: json.RawMessage(data)})
		marks := themetest.CheckMarks(t, e.body(t, "/"+slug), e.previewOf(t, slug), json.RawMessage(data))
		if !slices.Equal(marks, want[typ]) {
			t.Errorf("%s: marks %q, want %q", typ, marks, want[typ])
		}
	}
}
