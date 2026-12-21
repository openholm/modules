package blocks

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

func textViews(t *testing.T, raw ...string) []View {
	t.Helper()
	bs := make([]Block, len(raw))
	for i, r := range raw {
		var b Block
		if err := json.Unmarshal([]byte(r), &b); err != nil {
			t.Fatal(err)
		}
		bs[i] = b
	}
	vs, err := Views(bs, ViewOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return vs
}

func TestPlainIgnoresHrefs(t *testing.T) {
	m := New()
	vs := textViews(t,
		`{"type":"hero","anchor":"top-anchor","data":{"eyebrow":"Hi","title":"Big title","lead":"Lead text","action":{"label":"Go now","href":"/go-href"}}}`,
		`{"type":"paragraph","data":{"spans":[{"text":"Read "},{"text":"this","href":"https://x.example/hidden-href"},{"text":" and "},{"text":"that","docref":{"type":"pages.page","doc":"doc-id-1"}}]}}`,
		`{"type":"code","data":{"text":"secret code","language":"go"}}`,
		`{"type":"divider","data":{}}`,
		`{"type":"heading","data":{"level":2,"spans":[{"text":"Heading"}]}}`,
		`{"type":"quote","data":{"spans":[{"text":"Quoted"}],"attribution":"Someone"}}`,
		`{"type":"unknown","data":{"title":"not a defined type"}}`,
	)
	got := m.Plain(vs)
	want := "Hi\nBig title\nLead text\n\nRead this and that\n\nHeading\n\nQuoted\nSomeone"
	if got != want {
		t.Errorf("plain =\n%q\nwant\n%q", got, want)
	}
	for _, bad := range []string{"href", "anchor", "doc-id", "Go now", "secret code", "go", "pages.page"} {
		if strings.Contains(got, bad) {
			t.Errorf("plain holds %q", bad)
		}
	}
	if n := m.WordCount(vs); n != 12 {
		t.Errorf("wordCount = %d, want 12", n)
	}
}

func TestPlainIncludesItemText(t *testing.T) {
	m := New()
	vs := textViews(t,
		`{"type":"section","anchor":"sec","data":{"eyebrow":"Eyebrow","title":"Section title","lead":"Section lead","link":{"label":"Link label","href":"/link-href"}}}`,
		`{"type":"cards","data":{"items":[{"eyebrow":"Card eyebrow","title":"Card one","text":"Card one text"},{"title":"Card two"}]}}`,
		`{"type":"stats","data":{"items":[{"value":"10+","label":"years"},{"value":"3","label":"teams"}]}}`,
		`{"type":"timeline","data":{"caption":"Caption","items":[{"when":"2020","text":"Joined","detail":"Remote"},{"when":"2022","text":"Left"}]}}`,
		`{"type":"facts","data":{"items":[{"label":"Stack","value":"Go"},{"label":"City","value":"Kyiv"}]}}`,
		`{"type":"button","data":{"label":"Button label","href":"/button-href"}}`,
	)
	got := m.Plain(vs)
	want := "Section title\nSection lead\n\n" +
		"Card one\nCard one text\nCard two\n\n" +
		"10+\nyears\n3\nteams\n\n" +
		"2020\nJoined\nRemote\n2022\nLeft\n\n" +
		"Stack\nGo\nCity\nKyiv"
	if got != want {
		t.Errorf("plain =\n%q\nwant\n%q", got, want)
	}
	for _, bad := range []string{"href", "Eyebrow", "Card eyebrow", "Link label", "Button label", "Caption", "sec"} {
		if strings.Contains(got, bad) {
			t.Errorf("plain holds %q", bad)
		}
	}
	if got, want := m.Summary(vs[:2], 200), "Section title. Section lead. Card one. Card one text. Card two"; got != want {
		t.Errorf("summary = %q, want %q", got, want)
	}
}

func TestSummaryCutsAtWord(t *testing.T) {
	m := New()
	text := strings.Repeat("word ", 50) // 250 characters
	vs := textViews(t, `{"type":"paragraph","data":{"spans":[{"text":"`+text+`"}]}}`)
	got := m.Summary(vs, 160)
	if utf8.RuneCountInString(got) > 160 || !strings.HasSuffix(got, "…") {
		t.Fatalf("summary = %q (%d chars), want ≤ 160 ending with …", got, utf8.RuneCountInString(got))
	}
	if body := strings.TrimSuffix(got, "…"); strings.TrimSuffix(body, " ") != body || strings.Trim(strings.ReplaceAll(body, "word", ""), " ") != "" {
		t.Errorf("summary cuts a word: %q", got)
	}

	if got := m.Summary(nil, 160); got != "" {
		t.Errorf("empty = %q", got)
	}
}

// summaryFixture holds the same cases as the admin's summaryOf test (admin/src/content/summary.fixture.json in
// openholm.com/core), so the SEO panel shows the description the site generates. The two copies must stay equal.
var summaryFixture = filepath.Join("testdata", "summary.fixture.json")

func TestSummaryFixture(t *testing.T) {
	raw, err := os.ReadFile(summaryFixture)
	if err != nil {
		t.Fatalf("shared fixture: %v", err)
	}
	var f struct {
		TextProps map[string][]string `json:"textProps"`
		Cases     []struct {
			Name   string            `json:"name"`
			N      int               `json:"n"`
			Blocks []json.RawMessage `json:"blocks"`
			Want   string            `json:"want"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	m := New()
	// The admin's copy builds its schemas from textProps, so they must match this module's.
	for typ, want := range f.TextProps {
		if got := m.defs[typ].text; !slices.Equal(got, want) && len(got)+len(want) > 0 {
			t.Errorf("textProps[%s] = %v, module has %v", typ, want, got)
		}
	}
	for typ, d := range m.defs {
		if _, ok := f.TextProps[typ]; !ok && len(d.text) > 0 {
			t.Errorf("textProps lacks %s %v", typ, d.text)
		}
	}
	for _, c := range f.Cases {
		bs := make([]string, len(c.Blocks))
		for i, b := range c.Blocks {
			bs[i] = string(b)
		}
		if got := m.Summary(textViews(t, bs...), c.N); got != c.Want {
			t.Errorf("%s: summary = %q, want %q", c.Name, got, c.Want)
		}
	}
}

func TestReadingTime(t *testing.T) {
	m := New()
	if got := m.ReadingTime(nil); got != 1 {
		t.Errorf("empty = %d, want 1", got)
	}
	vs := textViews(t, `{"type":"paragraph","data":{"spans":[{"text":"`+strings.Repeat("w ", 201)+`"}]}}`)
	if got := m.ReadingTime(vs); got != 2 {
		t.Errorf("201 words = %d, want 2", got)
	}
}

func TestListText(t *testing.T) {
	m := New()
	vs := textViews(t,
		`{"type":"paragraph","data":{"spans":[{"text":"Intro"}]}}`,
		`{"type":"list","data":{"style":"bullet","items":[{"spans":[{"text":"First "},{"text":"item","href":"/hidden-href"}]},{"spans":[{"text":"Second"}]}]}}`,
	)
	if got, want := m.Plain(vs), "Intro\n\nFirst item\nSecond"; got != want {
		t.Errorf("plain =\n%q\nwant\n%q", got, want)
	}
	if got, want := m.Summary(vs, 200), "Intro. First item. Second"; got != want {
		t.Errorf("summary = %q, want %q", got, want)
	}
	if n := m.WordCount(vs); n != 4 {
		t.Errorf("wordCount = %d, want 4", n)
	}
}
