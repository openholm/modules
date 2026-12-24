package organization

import _ "embed"

// aiDoc is the module's description for the catalog (openholm.com/core docs/ai-md.md).
//
//go:embed ai.md
var aiDoc []byte

// AIDoc implements module.Described.
func (m *Module) AIDoc() []byte { return aiDoc }
