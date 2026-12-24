package organization_test

import (
	"context"
	"testing"
	"time"

	"openholm.com/modules/organization"
)

const pubID = "http://p.localhost/#publisher"

// publisher is the publisher node of g (an organization's is a node of its own), nil when the WebSite holds a person.
func publisher(g []map[string]any) map[string]any {
	for _, n := range g {
		if n["@id"] == pubID && n["@type"] != "WebSite" {
			return n
		}
	}
	return nil
}

// nested is the publisher inside the WebSite of g.
func nested(g []map[string]any) map[string]any {
	for _, n := range g {
		if n["@type"] == "WebSite" {
			p, _ := n["publisher"].(map[string]any)
			return p
		}
	}
	return nil
}

func node(g []map[string]any, id string) map[string]any {
	for _, n := range g {
		if n["@id"] == id {
			return n
		}
	}
	return nil
}

func orgEnv(t *testing.T, value string) env {
	t.Helper()
	organization.SetNow(t, time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC))
	e := newEnv(t)
	e.page(t, "about", `{"title":"About"}`)
	e.setting(t, "seo", `{"publisher":"organization","publisherName":{"en":"Demo"}}`)
	e.setting(t, "organization", value)
	return e
}

const oneLocation = `{"type":"Restaurant","priceRange":"$$","phones":[{"number":"+380 44 000 00 00"}],"locations":[{"key":"main",
	"street":{"en":"1 Main St","uk":"вул. Головна, 1"},"city":{"en":"Kyiv","uk":"Київ"},"postalCode":"01001","country":"UA",
	"lat":50.45,"lng":30.52,"mapUrl":"https://maps.example/x",
	"hours":[{"days":["mo","tu","we","th","fr"],"opens":"09:00","closes":"18:00"}],
	"exceptions":[{"from":"2027-01-01"},{"from":"2026-12-20","to":"2026-12-21"}]}]}`

func TestJSONLDNoLocations(t *testing.T) {
	e := orgEnv(t, `{"type":"Dentist","legalName":"Demo LLC","taxID":"123","phones":[{"number":"+1 555 0100"}],"areaServed":{"en":"Kyiv"}}`)
	g := e.graph(t, "/about")
	p := publisher(g)
	if p["@type"] != "Organization" || p["legalName"] != "Demo LLC" || p["taxID"] != "123" || p["telephone"] != "+1 555 0100" ||
		p["areaServed"] != "Kyiv" || p["name"] != "Demo" {
		t.Errorf("publisher = %v", p)
	}
	if _, has := p["address"]; has {
		t.Errorf("address without a location: %v", p["address"])
	}
}

func TestJSONLDOneLocation(t *testing.T) {
	e := orgEnv(t, oneLocation)
	g := e.graph(t, "/about")
	p := publisher(g)
	if p["@type"] != "Restaurant" || p["priceRange"] != "$$" || p["telephone"] != "+380 44 000 00 00" || p["hasMap"] != "https://maps.example/x" {
		t.Errorf("publisher = %v", p)
	}
	addr, _ := p["address"].(map[string]any)
	if addr["@type"] != "PostalAddress" || addr["streetAddress"] != "1 Main St" || addr["addressLocality"] != "Kyiv" ||
		addr["postalCode"] != "01001" || addr["addressCountry"] != "UA" {
		t.Errorf("address = %v", addr)
	}
	geo, _ := p["geo"].(map[string]any)
	if geo["@type"] != "GeoCoordinates" || geo["latitude"] != 50.45 || geo["longitude"] != 30.52 {
		t.Errorf("geo = %v", geo)
	}
	spec, _ := p["openingHoursSpecification"].([]any)
	if len(spec) != 2 {
		t.Fatalf("openingHoursSpecification = %v", spec)
	}
	week, _ := spec[0].(map[string]any)
	dayList, _ := week["dayOfWeek"].([]any)
	if week["@type"] != "OpeningHoursSpecification" || week["opens"] != "09:00" || week["closes"] != "18:00" ||
		len(dayList) != 5 || dayList[0] != "https://schema.org/Monday" || dayList[4] != "https://schema.org/Friday" {
		t.Errorf("weekly = %v", week)
	}
	ex, _ := spec[1].(map[string]any)
	if ex["validFrom"] != "2027-01-01" || ex["validThrough"] != "2027-01-01" || ex["opens"] != "00:00" || ex["closes"] != "00:00" {
		t.Errorf("exception = %v (the ended one must be gone)", ex)
	}
	for _, n := range g {
		if id, _ := n["@id"].(string); len(id) > len("http://p.localhost/#location") && id[:len("http://p.localhost/#location")] == "http://p.localhost/#location" {
			t.Errorf("one location makes a node: %v", n)
		}
	}
}

func TestJSONLDTwoLocations(t *testing.T) {
	e := orgEnv(t, `{"type":"CafeOrCoffeeShop","locations":[
		{"key":"a","name":{"en":"Centre"},"street":{"en":"1 A St"},"city":{"en":"Kyiv"},"hours":[{"days":["sa"],"opens":"10:00","closes":"15:00"}]},
		{"key":"b","street":{"en":"2 B St"},"city":{"en":"Lviv"},"type":"Bakery"}]}`)
	g := e.graph(t, "/about")
	if p := publisher(g); p["@type"] != "Organization" || p["address"] != nil {
		t.Errorf("publisher = %v", p)
	}
	a, b := node(g, "http://p.localhost/#location-a"), node(g, "http://p.localhost/#location-b")
	if a == nil || b == nil {
		t.Fatalf("graph = %v", g)
	}
	parent, _ := a["parentOrganization"].(map[string]any)
	if a["@type"] != "CafeOrCoffeeShop" || a["name"] != "Centre" || parent["@id"] != pubID || a["url"] != "http://p.localhost/" ||
		a["openingHoursSpecification"] == nil {
		t.Errorf("a = %v", a)
	}
	if b["@type"] != "Bakery" || b["name"] != "Demo" {
		t.Errorf("b = %v, want its own type and the business name", b)
	}
}

func TestJSONLDNonLocalType(t *testing.T) {
	e := orgEnv(t, `{"type":"Organization","locations":[{"key":"office","street":{"en":"1 Main St"},"city":{"en":"Kyiv"},
		"hours":[{"days":["mo"],"opens":"09:00","closes":"18:00"}]}]}`)
	g := e.graph(t, "/about")
	p := publisher(g)
	addr, _ := p["address"].(map[string]any)
	if p["@type"] != "Organization" || addr["streetAddress"] != "1 Main St" || p["openingHoursSpecification"] != nil {
		t.Errorf("publisher = %v", p)
	}
	if node(g, "http://p.localhost/#location-office") != nil {
		t.Error("a location without premises makes a node")
	}

	e = orgEnv(t, `{"type":"Organization","locations":[{"key":"shop","type":"Store","street":{"en":"1 Main St"}}]}`)
	if p := publisher(e.graph(t, "/about")); p["@type"] != "Store" {
		t.Errorf("one local location of its own type: publisher = %v", p)
	}
}

func TestJSONLDPersonPublisher(t *testing.T) {
	e := orgEnv(t, oneLocation)
	e.setting(t, "seo", `{"publisher":"person"}`)
	g := e.graph(t, "/about")
	p := nested(g)
	if p["@type"] != "Person" || p["telephone"] != nil || p["address"] != nil || publisher(g) != nil {
		t.Errorf("person publisher = %v", p)
	}
}

func TestJSONLDModuleOff(t *testing.T) {
	e := orgEnv(t, oneLocation)
	if err := e.app.Sites().SetModule(context.Background(), e.site.ID, "organization", false, 0); err != nil {
		t.Fatal(err)
	}
	e.page(t, "other", `{"title":"Other"}`) // a page the render cache has not seen
	p := publisher(e.graph(t, "/other"))
	if p["@type"] != "Organization" || p["telephone"] != nil || p["address"] != nil {
		t.Errorf("publisher with the module off = %v", p)
	}
}

func TestJSONLDLanguage(t *testing.T) {
	e := orgEnv(t, oneLocation)
	e.translate(t, "about", "uk")
	p := publisher(e.graph(t, "/uk/about"))
	addr, _ := p["address"].(map[string]any)
	if addr["streetAddress"] != "вул. Головна, 1" || addr["addressLocality"] != "Київ" {
		t.Errorf("uk address = %v", addr)
	}
}

// A location with premises but no address yet is not a LocalBusiness (Google requires its address): the publisher
// stays an organization until the address is set; with two locations, only the one with an address is a node.
func TestJSONLDLocationWithoutAddress(t *testing.T) {
	e := orgEnv(t, `{"type":"Restaurant","locations":[{"key":"main","hours":[{"days":["mo"],"opens":"09:00","closes":"18:00"}]}]}`)
	p := publisher(e.graph(t, "/about"))
	if p["@type"] != "Organization" || p["openingHoursSpecification"] != nil || p["address"] != nil {
		t.Errorf("publisher = %v", p)
	}
	e = orgEnv(t, `{"type":"Restaurant","locations":[{"key":"a","street":{"en":"1 A St"}},{"key":"b"},{"key":"c","city":{"en":"Lviv"}}]}`)
	g := e.graph(t, "/about")
	if node(g, "http://p.localhost/#location-a") == nil || node(g, "http://p.localhost/#location-c") == nil || node(g, "http://p.localhost/#location-b") != nil {
		t.Errorf("graph = %v", g)
	}
}
