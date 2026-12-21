package portfolio

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"regexp"
	"testing"

	"openholm.com/core/module"
	"openholm.com/modules/content"
	"openholm.com/modules/seo"
)

// testHead is the head of the case page /projects/nimbus on the site p.localhost.
func testHead() seo.Head {
	return seo.Head{
		SiteURL: "http://p.localhost/", Canonical: "http://p.localhost/projects/nimbus", Locale: "en",
		Description: "Head description", Image: &seo.HeadImage{URL: "http://p.localhost/media/c.webp", Width: 1200, Height: 630},
	}
}

// has lists the keys among keys that node n holds.
func has(n map[string]any, keys ...string) []string {
	var out []string
	for _, k := range keys {
		if _, ok := n[k]; ok {
			out = append(out, k)
		}
	}
	return out
}

// noEmpty fails on an empty value anywhere in node n: "", [], {} or a nil.
func noEmpty(t *testing.T, path string, v any) {
	t.Helper()
	switch x := v.(type) {
	case nil:
		t.Errorf("%s is null", path)
	case string:
		if x == "" {
			t.Errorf("%s is empty", path)
		}
	case []string:
		if len(x) == 0 {
			t.Errorf("%s is empty", path)
		}
	case []any:
		if len(x) == 0 {
			t.Errorf("%s is empty", path)
		}
		for i, e := range x {
			noEmpty(t, path+"[]"+string(rune('0'+i)), e)
		}
	case map[string]any:
		if len(x) == 0 {
			t.Errorf("%s is empty", path)
		}
		for k, e := range x {
			noEmpty(t, path+"."+k, e)
		}
	}
}

func TestProjectNodeWork(t *testing.T) {
	f := fieldMap{"summary": "S", "stack": []any{"A", "B"}, "platforms": []any{"macOS"}, "download_url": "https://d", "source_url": "https://s"}
	n := projectNode(testHead(), f, "Nimbus")
	want := map[string]any{
		"@type": "CreativeWork", "@id": "http://p.localhost/projects/nimbus#project", "name": "Nimbus", "description": "S",
		"image": map[string]any{"@type": "ImageObject", "url": "http://p.localhost/media/c.webp", "width": 1200, "height": 630},
		"url":   "http://p.localhost/projects/nimbus", "inLanguage": "en",
		"author": map[string]any{"@id": "http://p.localhost/#publisher"}, "creator": map[string]any{"@id": "http://p.localhost/#publisher"},
		"keywords": "A, B", "mainEntityOfPage": map[string]any{"@id": "http://p.localhost/projects/nimbus#webpage"},
	}
	if !reflect.DeepEqual(n, want) {
		t.Errorf("node = %v\nwant   %v", n, want)
	}
	if got := has(n, "operatingSystem", "downloadUrl", "isBasedOn"); got != nil {
		t.Errorf("work node has %v", got)
	}
	noEmpty(t, "node", n)
}

func TestProjectNodeSoftware(t *testing.T) {
	f := fieldMap{
		"kind": "software", "summary": "S", "platforms": []any{"macOS", "Linux"},
		"download_url": "https://d.example/nimbus", "source_url": "https://github.com/x/nimbus",
	}
	n := projectNode(testHead(), f, "Nimbus")
	if n["@type"] != "SoftwareApplication" || n["operatingSystem"] != "macOS, Linux" || n["downloadUrl"] != "https://d.example/nimbus" {
		t.Errorf("node = %v", n)
	}
	wantBase := map[string]any{"@type": "SoftwareSourceCode", "codeRepository": "https://github.com/x/nimbus"}
	if !reflect.DeepEqual(n["isBasedOn"], wantBase) {
		t.Errorf("isBasedOn = %v, want %v", n["isBasedOn"], wantBase)
	}
	noEmpty(t, "node", n)
}

func TestProjectNodeSparse(t *testing.T) {
	h := testHead()
	h.Image = nil
	f := fieldMap{"kind": "software", "summary": "", "platforms": []any{}, "stack": []any{"", 5}, "download_url": "", "source_url": "", "cover": nil}
	n := projectNode(h, f, "Nimbus")
	if n["@type"] != "SoftwareApplication" {
		t.Errorf("@type = %v", n["@type"])
	}
	if got := has(n, "image", "keywords", "operatingSystem", "downloadUrl", "isBasedOn"); got != nil {
		t.Errorf("sparse node has %v: %v", got, n)
	}
	// The summary is empty: the head's description (the blocks' text) stands in.
	if n["description"] != "Head description" {
		t.Errorf("description = %v, want the head's", n["description"])
	}
	noEmpty(t, "node", n)

	h.Description = ""
	if got := has(projectNode(h, fieldMap{}, "Nimbus"), "description"); got != nil {
		t.Errorf("no description anywhere, node has %v", got)
	}
}

func TestProjectKindSchema(t *testing.T) {
	e := newEnv(t, "plain")
	put := func(slug, kind string) error {
		f := `{"title":"X","status":"soon"` + kind + `}`
		_, err := e.c.Put(context.Background(), content.PutInput{
			SiteID: e.site.ID, Type: typeName, Locale: "en", Slug: slug, Status: "draft", Fields: json.RawMessage(f),
		})
		return err
	}
	for slug, kind := range map[string]string{"absent": "", "work": `,"kind":"work"`, "software": `,"kind":"software"`} {
		if err := put(slug, kind); err != nil {
			t.Errorf("kind %q: %v", kind, err)
		}
	}
	if err := put("bad", `,"kind":"building"`); err == nil {
		t.Error(`kind "building" accepted`)
	}
	if got := e.c.SharedFields(typeName); !reflect.DeepEqual(got, []string{"kind"}) {
		t.Errorf("shared fields = %v, want [kind]", got)
	}
}

// graphNodes are the nodes of the @graph of the page's JSON-LD.
func graphNodes(t *testing.T, page string) []map[string]any {
	t.Helper()
	m := regexp.MustCompile(`(?s)<script type="application/ld\+json">(.*?)</script>`).FindStringSubmatch(page)
	if m == nil {
		t.Fatalf("no JSON-LD:\n%s", page)
	}
	var ld struct {
		Graph []map[string]any `json:"@graph"`
	}
	if err := json.Unmarshal([]byte(m[1]), &ld); err != nil {
		t.Fatal(err)
	}
	return ld.Graph
}

// projectNodeOf is the node of the project in the graph of page, nil for none.
func projectNodeOf(t *testing.T, page string) map[string]any {
	t.Helper()
	for _, n := range graphNodes(t, page) {
		if id, _ := n["@id"].(string); regexp.MustCompile(`#project$`).MatchString(id) {
			return n
		}
	}
	return nil
}

func TestProjectKindShared(t *testing.T) {
	e := newEnv(t, "default")
	e.addLocale(t, "uk")
	e.project(t, "nimbus", `{"title":"Nimbus","status":"released","kind":"software","platforms":["macOS"]}`)
	e.translate(t, "nimbus", "uk", "nimbus", `{"title":"Німбус","status":"released"}`)

	en := projectNodeOf(t, e.body(t, "/projects/nimbus"))
	uk := projectNodeOf(t, e.body(t, "/uk/projects/nimbus"))
	if en == nil || en["@type"] != "SoftwareApplication" {
		t.Errorf("en node = %v", en)
	}
	if uk == nil || uk["@type"] != "SoftwareApplication" || uk["inLanguage"] != "uk" {
		t.Errorf("uk node = %v, want a SoftwareApplication in uk", uk)
	}

	// A write through uk with another value is refused; the same value passes.
	ctx := context.Background()
	coll := e.c.Collection(typeName)
	ukEntry := e.entry(t, typeName, "uk", "nimbus")
	save := func(f string) error {
		_, err := coll.Update(ctx, ukEntry.ID, module.SaveInput{
			SiteID: e.site.ID, Locale: "uk", Slug: "nimbus", Version: ukEntry.Version, By: 7, Fields: json.RawMessage(f), Blocks: ukEntry.Blocks,
		})
		return err
	}
	err := save(`{"title":"Німбус","status":"released","kind":"work"}`)
	var ve module.ValidationError
	if !errors.As(err, &ve) || len(ve.Errors) != 1 || ve.Errors[0].Pointer != "/fields/kind" {
		t.Errorf("uk write with kind work: err = %v, want a refusal at /fields/kind", err)
	}
	if err := save(`{"title":"Німбус","status":"released","kind":"software"}`); err != nil {
		t.Errorf("uk write with the shared value: %v", err)
	}
}

func TestListingHasNoProjectNode(t *testing.T) {
	e := newEnv(t, "default")
	e.project(t, "nimbus", `{"title":"Nimbus","status":"released","kind":"software"}`)
	page := e.body(t, "/projects")
	if n := projectNodeOf(t, page); n != nil {
		t.Errorf("listing has a project node: %v", n)
	}
	if len(graphNodes(t, page)) == 0 {
		t.Error("listing has no graph")
	}
	// The case page has one, right after the WebSite and the WebPage.
	g := graphNodes(t, e.body(t, "/projects/nimbus"))
	if len(g) != 3 || g[2]["@type"] != "SoftwareApplication" {
		t.Errorf("case graph = %v", g)
	}
}
