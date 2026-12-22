package blocks

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"openholm.com/core/module"
	"openholm.com/core/themetest"
)

// samples hold every field a default template prints, by block type.
var samples = map[string]string{
	"hero":      `{"eyebrow":"E","title":"T","lead":"L","action":{"label":"Go","href":"/x"},"secondary":{"label":"Else","href":"/y"},"image":{"id":"0123456789ab","alt":"A"}}`,
	"heading":   `{"level":2,"spans":[{"text":"Hi"}]}`,
	"paragraph": `{"spans":[{"text":"a <b>"}]}`,
	"list":      `{"style":"bullet","items":[{"spans":[{"text":"one"}]}]}`,
	"quote":     `{"spans":[{"text":"q"}],"attribution":"Ann"}`,
	"code":      `{"language":"go","text":"x := 1"}`,
	"divider":   `{}`,
	"button":    `{"label":"Go","href":"/x"}`,
	"image":     `{"image":{"id":"0123456789ab","alt":"A"},"caption":"C","link":"/x"}`,
	"gallery":   `{"items":[{"id":"0123456789ab","alt":"A"},{"id":"0123456789ac","alt":"B"}]}`,
	"section":   `{"eyebrow":"E","title":"T","lead":"L","link":{"label":"More","href":"/m"}}`,
	"stats":     `{"items":[{"value":"10+","label":"years"}]}`,
	"facts":     `{"items":[{"label":"City","value":"Kyiv"}]}`,
	"cards":     `{"items":[{"eyebrow":"E","title":"A","text":"a"},{"title":"B"},{"eyebrow":"E","title":"C","text":"c"}]}`,
	"timeline":  `{"caption":"C","items":[{"when":"2015","text":"T","detail":"D"}]}`,
}

// wantMarks are the fields each sample marks; text blocks have none: a click puts the caret there anyway.
var wantMarks = map[string][]string{
	"hero":     {"/eyebrow", "/title", "/lead", "/action/label", "/secondary/label", "/image"},
	"button":   {"/label"},
	"image":    {"/image", "/caption"},
	"gallery":  {"/items/0", "/items/1"},
	"section":  {"/eyebrow", "/title", "/lead", "/link/label"},
	"stats":    {"/items/0/value", "/items/0/label"},
	"facts":    {"/items/0/label", "/items/0/value"},
	"cards":    {"/items/0/eyebrow", "/items/0/title", "/items/0/text", "/items/1/title", "/items/2/eyebrow", "/items/2/title", "/items/2/text"},
	"timeline": {"/caption", "/items/0/when", "/items/0/text", "/items/0/detail"},
}

func TestPreviewMarks(t *testing.T) {
	m := New()
	if err := m.Register(&capture{}); err != nil {
		t.Fatal(err)
	}
	th := loadTheme(t, map[string]string{"templates/one.html": `{{ define "one" }}{{ renderBlock . }}{{ end }}`})
	pic := func(v any) *module.MediaRef {
		o, _ := v.(map[string]any)
		id, _ := o["id"].(string)
		return &module.MediaRef{MediaInfo: module.MediaInfo{PID: id, Kind: "image"}, Alt: "A"}
	}
	render := func(typ, data string, preview bool) string {
		vs, err := m.Views([]Block{blk(typ, "", data)}, ViewOptions{Preview: preview, Media: pic})
		if err != nil {
			t.Fatal(err)
		}
		return run(t, th, "one", vs[0])
	}
	for typ, data := range samples {
		public := render(typ, data, false)
		if public == "" {
			t.Errorf("%s: nothing rendered", typ)
		}
		marks := themetest.CheckMarks(t, public, render(typ, data, true), json.RawMessage(data))
		if !slices.Equal(marks, wantMarks[typ]) {
			t.Errorf("%s: marks %q, want %q", typ, marks, wantMarks[typ])
		}
	}
	// An empty link is no link in the preview either.
	if public, preview := render("section", `{"title":"T","link":{}}`, false), render("section", `{"title":"T","link":{}}`, true); themetest.StripMarks(preview) != public {
		t.Errorf("empty link: preview %q, public %q", preview, public)
	}
}

// Data a prepare step makes anew still knows it is the block's data.
func TestPreparedDataKeepsRoot(t *testing.T) {
	m := New()
	if err := m.Register(&capture{}); err != nil {
		t.Fatal(err)
	}
	err := m.Define(Def{Type: "made", Label: "Made", Schema: []byte(`{"type":"object","properties":{"title":{"type":"string"}}}`), Owner: "test",
		Prepare: func(_ context.Context, data map[string]any) (map[string]any, error) {
			return map[string]any{"title": data["title"]}, nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	for preview, want := range map[bool]string{true: ` data-openholm-field="/title"`, false: ""} {
		vs, err := m.Views([]Block{blk("made", "", `{"title":"T"}`)}, ViewOptions{Preview: preview})
		if err != nil {
			t.Fatal(err)
		}
		if got := string(module.FieldAttr(vs[0].Data, "title")); got != want {
			t.Errorf("preview %v: %q, want %q", preview, got, want)
		}
	}
}

func TestTextFuncsIgnoreMarks(t *testing.T) {
	m := New()
	if err := m.Register(&capture{}); err != nil {
		t.Fatal(err)
	}
	var bs []Block
	for _, typ := range []string{"hero", "cards", "timeline", "paragraph", "quote"} {
		bs = append(bs, blk(typ, "", samples[typ]))
	}
	public, err := m.Views(bs, ViewOptions{})
	if err != nil {
		t.Fatal(err)
	}
	preview, err := m.Views(bs, ViewOptions{Preview: true})
	if err != nil {
		t.Fatal(err)
	}
	if a, b := m.Plain(public), m.Plain(preview); a != b || a == "" {
		t.Errorf("Plain: public %q, preview %q", a, b)
	}
	if a, b := m.Summary(public, 40), m.Summary(preview, 40); a != b {
		t.Errorf("Summary: public %q, preview %q", a, b)
	}
	if m.WordCount(public) != m.WordCount(preview) || m.ReadingTime(public) != m.ReadingTime(preview) {
		t.Error("the word count or the reading time differs")
	}
}
