package transfer

import (
	"testing"

	"openholm.com/core/catalog"
	"openholm.com/core/module"
)

var _ module.Described = (*Module)(nil)

// TestAIDoc checks that the module's ai.md is embedded and follows the catalog format.
func TestAIDoc(t *testing.T) {
	src := New(nil, nil, nil).AIDoc()
	if len(src) == 0 {
		t.Fatal("AIDoc is empty")
	}
	if _, problems := catalog.Parse(src, catalog.KindModule); len(problems) > 0 {
		t.Errorf("ai.md problems:\n%v", problems)
	}
}
