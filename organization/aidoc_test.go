package organization_test

import (
	"testing"

	"openholm.com/core/catalog"
	"openholm.com/core/module"
	"openholm.com/modules/organization"
)

var _ module.Described = (*organization.Module)(nil)

// TestAIDoc checks that the module's ai.md is embedded and follows the catalog format.
func TestAIDoc(t *testing.T) {
	src := organization.New(nil).AIDoc()
	if len(src) == 0 {
		t.Fatal("AIDoc is empty")
	}
	if _, problems := catalog.Parse(src, catalog.KindModule); len(problems) > 0 {
		t.Errorf("ai.md problems:\n%v", problems)
	}
}
