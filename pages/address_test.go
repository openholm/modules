package pages

import (
	"slices"
	"testing"

	"openholm.com/core/module"
)

// The admin shows a page's public address: "/" for the home page, "/<slug>" for the rest (the core adds the language
// prefix); a new page starts at "/".
func TestAdminAddresses(t *testing.T) {
	e := newEnv(t, "plain")
	a, ok := e.c.Collection(typeName).(module.Addresser)
	if !ok {
		t.Fatal("the pages collection gives no addresses")
	}
	got := a.Addresses(t.Context(), e.site.ID, []module.Entry{{ID: "h", Locale: "en", Slug: "home"}, {ID: "a", Locale: "uk", Slug: "about"}})
	if want := []string{"/", "/about"}; !slices.Equal(got, want) {
		t.Errorf("addresses = %q, want %q", got, want)
	}
	if b := a.AddressBase(); b != "/" {
		t.Errorf("base = %q, want /", b)
	}
}
