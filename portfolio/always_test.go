package portfolio

import (
	"encoding/json"
	"testing"
)

// The fields the module reads itself (the project's JSON-LD, the SEO head, the admin list) are "x-openholm-always": a
// theme's supports never hides them.
func TestModuleReadFieldsAlwaysUsed(t *testing.T) {
	var s struct {
		Properties map[string]map[string]any `json:"properties"`
	}
	if err := json.Unmarshal([]byte(fieldsSchema), &s); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"summary", "cover", "kind", "stack", "platforms", "download_url", "source_url", "seo"} {
		if s.Properties[name]["x-openholm-always"] != true {
			t.Errorf("field %q is not x-openholm-always", name)
		}
	}
}
