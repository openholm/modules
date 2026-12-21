package portfolio

import (
	"slices"
	"testing"

	"openholm.com/core/module"
)

// The admin shows a project's public address under the listing; a new project starts at "/projects/".
func TestAdminAddresses(t *testing.T) {
	e := newEnv(t, "plain")
	a, ok := e.c.Collection(typeName).(module.Addresser)
	if !ok {
		t.Fatal("the projects collection gives no addresses")
	}
	if got := a.Addresses(t.Context(), e.site.ID, []module.Entry{{ID: "p", Locale: "en", Slug: "shop"}}); !slices.Equal(got, []string{"/projects/shop"}) {
		t.Errorf("addresses = %q, want /projects/shop", got)
	}
	if b := a.AddressBase(); b != "/projects/" {
		t.Errorf("base = %q, want /projects/", b)
	}
}
