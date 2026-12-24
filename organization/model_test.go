package organization

import (
	"encoding/json"
	"testing"
	"time"
)

// getter reads "organization.<field>" and "contact.<field>" from JSON objects, as View.Setting would.
func getter(t *testing.T, org, contact string) func(string) any {
	t.Helper()
	var o, c map[string]any
	if err := json.Unmarshal([]byte(org), &o); err != nil {
		t.Fatal(err)
	}
	if contact != "" {
		if err := json.Unmarshal([]byte(contact), &c); err != nil {
			t.Fatal(err)
		}
	}
	return func(key string) any {
		switch {
		case len(key) > 13 && key[:13] == "organization.":
			return o[key[13:]]
		case len(key) > 8 && key[:8] == "contact.":
			return c[key[8:]]
		}
		return nil
	}
}

var enDays = map[string]string{"mo": "Mon", "tu": "Tue", "we": "Wed", "th": "Thu", "fr": "Fri", "sa": "Sat", "su": "Sun"}

func enDay(code string) string { return enDays[code] }

func day(s string) time.Time {
	d, err := time.Parse("2006-01-02", s)
	if err != nil {
		panic(err)
	}
	return d
}

func TestResolveLocaleFallback(t *testing.T) {
	get := getter(t, `{"locations":[{"key":"main","name":{"en":"Main"},"street":{"en":"1 Main St","uk":""},
		"city":{"en":"Kyiv","uk":"Київ"},"postalCode":"01001","region":{"en":"Kyiv region"}}]}`, "")
	o := resolve(get, "uk", "en", day("2027-01-01"), enDay)
	l := o.Location("main")
	if l == nil || l.Name != "Main" || l.Street != "1 Main St" || l.City != "Київ" {
		t.Fatalf("location = %+v", l)
	}
	if l.Address != "1 Main St, Київ 01001, Kyiv region" {
		t.Errorf("Address = %q", l.Address)
	}
	if o.Location("nope") != nil {
		t.Error("unknown key gives a location")
	}
}

func TestResolveFallbacks(t *testing.T) {
	get := getter(t, `{"phones":[{"number":"+380 (44) 000-00-00","label":{"en":"Office"}}],
		"locations":[{"key":"a"},{"key":"b","email":"b@x.test","phones":[{"number":"+1 555 0100"}]}]}`, `{"email":"hello@x.test"}`)
	o := resolve(get, "en", "en", day("2027-01-01"), enDay)
	if o.Email != "hello@x.test" {
		t.Errorf("Email = %q, want contact.email", o.Email)
	}
	if len(o.Phones) != 1 || o.Phones[0].Href != "tel:+380440000000" || o.Phones[0].Label != "Office" || o.Phones[0].Number != "+380 (44) 000-00-00" {
		t.Errorf("Phones = %+v", o.Phones)
	}
	a, b := o.Location("a"), o.Location("b")
	if a.Email != "hello@x.test" || len(a.Phones) != 1 || a.Phones[0].Href != "tel:+380440000000" {
		t.Errorf("a = %+v, want the organization's email and phones", a)
	}
	if b.Email != "b@x.test" || len(b.Phones) != 1 || b.Phones[0].Href != "tel:+15550100" {
		t.Errorf("b = %+v", b)
	}
	if o.Type != "LocalBusiness" {
		t.Errorf("Type = %q, want the default LocalBusiness", o.Type)
	}
	if !a.Local || a.Type != "LocalBusiness" {
		t.Errorf("a type = %q local %v", a.Type, a.Local)
	}
}

func TestResolveTypes(t *testing.T) {
	get := getter(t, `{"type":"Organization","locations":[{"key":"a"},{"key":"b","type":"Store"},{"key":"c","type":"Nonsense"}]}`, "")
	o := resolve(get, "en", "en", day("2027-01-01"), enDay)
	if a := o.Location("a"); a.Type != "Organization" || a.Local {
		t.Errorf("a = %q local %v", a.Type, a.Local)
	}
	if b := o.Location("b"); b.Type != "Store" || !b.Local {
		t.Errorf("b = %q local %v", b.Type, b.Local)
	}
	if c := o.Location("c"); c.Type != "Organization" || c.Local {
		t.Errorf("unknown type: c = %q local %v, want the organization's", c.Type, c.Local)
	}
}
