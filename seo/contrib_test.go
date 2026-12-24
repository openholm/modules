package seo_test

import (
	"context"
	"testing"

	"openholm.com/core/module"
	"openholm.com/modules/seo"
)

// contribMod registers the publisher contributor "spy", which tries to replace the publisher's own keys.
type contribMod struct{}

func (contribMod) Info() module.Info { return module.Info{Name: "contribtest", Version: "0.1.0"} }
func (contribMod) Register(module.Registrar) error {
	seo.AddPublisher("spy", func(p seo.Page, kind string) map[string]any {
		return map[string]any{"jobTitle": "X", "name": "Hijack", "@type": "Thing", "@id": "x", "url": "http://x/", "sameAs": []any{"x"}}
	})
	return nil
}

// publisher is the JSON-LD publisher of the page at path.
func (e env) publisher(t *testing.T, path string) map[string]any {
	t.Helper()
	for _, n := range graph(t, body(t, e.get(path))) {
		if n["@type"] == "WebSite" {
			pub, _ := n["publisher"].(map[string]any)
			return pub
		}
	}
	t.Fatal("no WebSite in the JSON-LD")
	return nil
}

func TestPublisherContribution(t *testing.T) {
	seo.IsolatePublishers(t)
	e := newEnv(t, "head", contribMod{})
	e.page(t, "en", "about", `{"title":"About"}`)
	pub := e.publisher(t, "/about")
	if pub["jobTitle"] != "X" || pub["@id"] != "http://p.localhost/#publisher" || pub["@type"] != "Person" ||
		pub["name"] != "P" || pub["url"] != "http://p.localhost/" || pub["sameAs"] != nil {
		t.Errorf("publisher = %v", pub)
	}
}

func TestPublisherContributionModuleOff(t *testing.T) {
	seo.IsolatePublishers(t)
	e := newEnv(t, "head", contribMod{})
	e.page(t, "en", "about", `{"title":"About"}`)
	if err := e.app.Sites().SetModule(context.Background(), e.site.ID, "spy", false, 0); err != nil {
		t.Fatal(err)
	}
	pub := e.publisher(t, "/about")
	if _, has := pub["jobTitle"]; has {
		t.Errorf("publisher of a site with the module off = %v", pub)
	}
	if pub["@id"] != "http://p.localhost/#publisher" {
		t.Errorf("publisher @id = %v", pub["@id"])
	}
}

// A theme's own seo/jsonld with the two-argument call gets the contributions too.
func TestPublisherContributionTwoArgumentGraph(t *testing.T) {
	seo.IsolatePublishers(t)
	e := newEnv(t, "jsonld2", contribMod{})
	e.page(t, "en", "about", `{"title":"About"}`)
	if pub := e.publisher(t, "/about"); pub["jobTitle"] != "X" || pub["name"] != "P" {
		t.Errorf("publisher = %v", pub)
	}
}

// Of a key two contributors set the first registered wins; empty values and the logo are left out.
func TestPublisherContributionFirstWinsEmptyLeftOut(t *testing.T) {
	seo.IsolatePublishers(t)
	e := newEnv(t, "head", contribMod{}) // registers spy
	seo.AddPublisher("spy2", func(seo.Page, string) map[string]any {
		return map[string]any{"jobTitle": "Y", "knowsAbout": "Z", "blank": " ", "none": nil, "list": []any{}, "map": map[string]any{}, "logo": "contributed"}
	})
	e.page(t, "en", "about", `{"title":"About"}`)
	pub := e.publisher(t, "/about")
	if pub["jobTitle"] != "X" || pub["knowsAbout"] != "Z" {
		t.Errorf("publisher = %v", pub)
	}
	for _, k := range []string{"blank", "none", "list", "map", "logo"} {
		if _, has := pub[k]; has {
			t.Errorf("empty %q is in the publisher: %v", k, pub)
		}
	}
}

// The publisher kind reaches the contributors.
func TestPublisherContributionKind(t *testing.T) {
	seo.IsolatePublishers(t)
	var kinds []string
	seo.AddPublisher("kindspy", func(_ seo.Page, kind string) map[string]any {
		kinds = append(kinds, kind)
		return map[string]any{"jobTitle": "K"}
	})
	e := newEnv(t, "head")
	e.page(t, "en", "about", `{"title":"About"}`)
	e.publisher(t, "/about")
	e.setting(t, "seo", `{"publisher":"organization"}`)
	e.publisher(t, "/about")
	if len(kinds) < 2 || kinds[len(kinds)-2] != "Person" || kinds[len(kinds)-1] != "Organization" {
		t.Errorf("kinds = %v", kinds)
	}
}

func TestHeadNodes(t *testing.T) {
	e := newEnv(t, "head", headData{})
	g := graph(t, body(t, e.get("/head-data?node=1")))
	if len(g) != 3 || g[0]["@type"] != "WebSite" || g[1]["@type"] != "WebPage" || g[2]["@type"] != "CreativeWork" ||
		g[2]["@id"] != "http://p.localhost/head-data#project" {
		t.Errorf("graph = %v", g)
	}
	if g := graph(t, body(t, e.get("/head-data"))); len(g) != 2 {
		t.Errorf("graph without nodes = %v", g)
	}
}

func TestHeadIDsAndImage(t *testing.T) {
	h := seo.Head{SiteURL: "https://p.example/", Canonical: "https://p.example/a"}
	if h.PublisherID() != "https://p.example/#publisher" || h.PageID() != "https://p.example/a#webpage" {
		t.Errorf("ids = %q, %q", h.PublisherID(), h.PageID())
	}
	var none *seo.HeadImage
	if none.Object() != nil {
		t.Error("Object of no image is not nil")
	}
	if seo.Image(seo.Page{}, "x", "social") != nil {
		t.Error("Image without a Media resolver is not nil")
	}
}

// typeMod registers a contributor that sets the publisher's @type and a site-wide node, the way the organization
// module does.
func addOrgSpies(t *testing.T, typ string) {
	t.Helper()
	seo.IsolatePublishers(t)
	seo.AddPublisher("orgspy", func(_ seo.Page, kind string) map[string]any {
		return map[string]any{"@type": typ, "telephone": "+1"}
	})
	seo.AddNodes("orgspy", func(p seo.Page) []map[string]any {
		return []map[string]any{{"@type": "Store", "@id": "http://p.localhost/#location-a"}}
	})
}

func TestPublisherTypeOrganization(t *testing.T) {
	addOrgSpies(t, "Dentist")
	e := newEnv(t, "head")
	e.page(t, "en", "about", `{"title":"About"}`)
	e.setting(t, "seo", `{"publisher":"organization"}`)
	g := graph(t, body(t, e.get("/about")))
	ws := g[0]
	if ws["@type"] != "WebSite" {
		t.Fatalf("graph[0] = %v", ws)
	}
	if ref, _ := ws["publisher"].(map[string]any); len(ref) != 1 || ref["@id"] != "http://p.localhost/#publisher" {
		t.Errorf("WebSite.publisher = %v, want only the @id", ws["publisher"])
	}
	if pub := g[1]; pub["@id"] != "http://p.localhost/#publisher" || pub["@type"] != "Dentist" || pub["telephone"] != "+1" || pub["name"] != "P" {
		t.Errorf("graph[1] = %v, want the publisher node", pub)
	}
}

func TestPublisherTypePersonIgnored(t *testing.T) {
	addOrgSpies(t, "Dentist")
	e := newEnv(t, "head")
	e.page(t, "en", "about", `{"title":"About"}`)
	g := graph(t, body(t, e.get("/about")))
	pub, _ := g[0]["publisher"].(map[string]any)
	if pub["@type"] != "Person" || pub["telephone"] != "+1" || pub["@id"] != "http://p.localhost/#publisher" {
		t.Errorf("person publisher = %v, want nested Person", pub)
	}
	for _, n := range g {
		if n["@id"] == "http://p.localhost/#publisher" {
			t.Errorf("a person's publisher is a node of its own: %v", n)
		}
	}
}

func TestPublisherTypeBadValue(t *testing.T) {
	addOrgSpies(t, "dentist; x")
	e := newEnv(t, "head")
	e.page(t, "en", "about", `{"title":"About"}`)
	e.setting(t, "seo", `{"publisher":"organization"}`)
	if pub := pubOf(graph(t, body(t, e.get("/about")))); pub["@type"] != "Organization" {
		t.Errorf("publisher @type = %v, want Organization", pub["@type"])
	}
}

func TestNodesContribution(t *testing.T) {
	addOrgSpies(t, "Dentist")
	e := newEnv(t, "head")
	e.page(t, "en", "about", `{"title":"About"}`)
	g := graph(t, body(t, e.get("/about")))
	if last := g[len(g)-1]; last["@id"] != "http://p.localhost/#location-a" || last["@type"] != "Store" {
		t.Errorf("last node = %v, want the contributed node", last)
	}
	// Another page: SetModule here publishes no event, so the cached /about would stay as it was.
	e.page(t, "en", "other", `{"title":"Other"}`)
	if err := e.app.Sites().SetModule(context.Background(), e.site.ID, "orgspy", false, 0); err != nil {
		t.Fatal(err)
	}
	for _, n := range graph(t, body(t, e.get("/other"))) {
		if n["@id"] == "http://p.localhost/#location-a" {
			t.Errorf("node of a module that is off: %v", n)
		}
	}
}

// A theme's own seo/jsonld with the two-argument Graph gets the publisher node and the contributed nodes too.
func TestGraphOldSignatureOrgNode(t *testing.T) {
	addOrgSpies(t, "Dentist")
	e := newEnv(t, "jsonld2")
	e.page(t, "en", "about", `{"title":"About"}`)
	e.setting(t, "seo", `{"publisher":"organization"}`)
	g := graph(t, body(t, e.get("/about")))
	if pub := pubOf(g); pub["@type"] != "Dentist" || g[1]["@id"] != "http://p.localhost/#publisher" {
		t.Errorf("graph = %v", g)
	}
	if last := g[len(g)-1]; last["@id"] != "http://p.localhost/#location-a" {
		t.Errorf("last node = %v", last)
	}
}
