package organization_test

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"openholm.com/modules/blocks"
	"openholm.com/modules/content"
)

const hoursValue = `{"type":"Store","locations":[
	{"key":"main","name":{"en":"Main"},"street":{"en":"1 Main St"},"city":{"en":"Kyiv"},"mapUrl":"https://maps.example/x",
	 "phones":[{"number":"+380 44 000 00 00"}],"email":"main@x.test",
	 "hours":[{"days":["mo","tu","we","th","fr"],"opens":"09:00","closes":"18:00"},{"days":["sa"],"opens":"10:00","closes":"15:00"}],
	 "exceptions":[{"from":"2027-01-01","closed":true,"note":{"en":"New Year"}}]},
	{"key":"second","name":{"en":"Second"},"street":{"en":"2 Side St"},"city":{"en":"Lviv"}}]}`

// orgDiv is what the head theme prints from org in <div id="org">.
func orgDiv(t *testing.T, e env, path string) string {
	t.Helper()
	rec := e.get(path)
	m := regexp.MustCompile(`(?s)<div id="org">(.*?)</div>`).FindStringSubmatch(rec.Body.String())
	if m == nil {
		t.Fatalf("GET %s = %d, no org div:\n%s", path, rec.Code, rec.Body)
	}
	return m[1]
}

func TestOrgFunc(t *testing.T) {
	e := orgEnv(t, hoursValue)
	if got := orgDiv(t, e, "/about"); got != "Main|Mon–Fri 09:00–18:00;Sat 10:00–15:00;Sun Closed;" {
		t.Errorf("en = %q", got)
	}
	e.translate(t, "about", "uk")
	if got := orgDiv(t, e, "/uk/about"); got != "Main|Пн–Пт 09:00–18:00;Сб 10:00–15:00;Нд Вихідний;" {
		t.Errorf("uk = %q", got)
	}
}

func TestOrgFuncEmpty(t *testing.T) {
	e := orgEnv(t, hoursValue)
	e.setting(t, "seo", `{"publisher":"person"}`)
	if got := orgDiv(t, e, "/about"); got != "" {
		t.Errorf("person publisher = %q", got)
	}
	e = orgEnv(t, hoursValue)
	if err := e.app.Sites().SetModule(context.Background(), e.site.ID, "organization", false, 0); err != nil {
		t.Fatal(err)
	}
	e.page(t, "other", `{"title":"Other"}`)
	if got := orgDiv(t, e, "/other"); got != "" {
		t.Errorf("module off = %q", got)
	}
}

// blockPage publishes the en page slug holding one Contacts block with data.
func (e env) blockPage(t *testing.T, slug, data string) string {
	t.Helper()
	if _, err := e.c.Put(context.Background(), content.PutInput{
		SiteID: e.site.ID, Type: "pages.page", Locale: "en", Slug: slug, Status: content.StatusPublished,
		Fields: json.RawMessage(`{"title":"` + slug + `"}`), Blocks: []blocks.Block{{Type: "org-contacts", Data: json.RawMessage(data)}},
	}); err != nil {
		t.Fatal(err)
	}
	rec := e.get("/" + slug)
	if rec.Code != 200 {
		t.Fatalf("GET /%s = %d:\n%s", slug, rec.Code, rec.Body)
	}
	body := rec.Body.String()
	return body[strings.Index(body, "</div>"):] // after the org div
}

func TestBlockOneLocation(t *testing.T) {
	e := orgEnv(t, hoursValue)
	got := e.blockPage(t, "contacts", `{"heading":"Find us","location":"main"}`)
	for _, want := range []string{`<h2>Find us</h2>`, `<address>1 Main St, Kyiv</address>`, `href="tel:&#43;380440000000"`, `&#43;380 44 000 00 00`,
		`href="mailto:main@x.test"`, `<dt>Mon–Fri</dt><dd>09:00–18:00</dd>`, `<dt>Sun</dt><dd>Closed</dd>`, `New Year`,
		`<a href="https://maps.example/x" rel="noopener">Open on map</a>`} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "2 Side St") {
		t.Errorf("the other location shows:\n%s", got)
	}
	got = e.blockPage(t, "nohours", `{"location":"main","show":{"hours":false,"exceptions":false}}`)
	if strings.Contains(got, "09:00") || strings.Contains(got, "New Year") || !strings.Contains(got, "1 Main St") {
		t.Errorf("hours hidden:\n%s", got)
	}
}

func TestBlockAllLocations(t *testing.T) {
	e := orgEnv(t, hoursValue)
	got := e.blockPage(t, "contacts", `{}`)
	a, b := strings.Index(got, "1 Main St"), strings.Index(got, "2 Side St")
	if a < 0 || b < 0 || a > b {
		t.Errorf("both locations in order:\n%s", got)
	}
}

func TestBlockUnknownKey(t *testing.T) {
	e := orgEnv(t, hoursValue)
	got := e.blockPage(t, "contacts", `{"location":"nope"}`)
	if strings.Contains(got, "org-contacts") || strings.Contains(got, "No location") {
		t.Errorf("public page shows the block or its note:\n%s", got)
	}
}

func TestBlockEmpty(t *testing.T) {
	e := orgEnv(t, hoursValue)
	e.setting(t, "seo", `{"publisher":"person"}`)
	if got := e.blockPage(t, "contacts", `{}`); strings.Contains(got, "org-contacts") || strings.Contains(got, "1 Main St") {
		t.Errorf("person publisher shows the block:\n%s", got)
	}
}
