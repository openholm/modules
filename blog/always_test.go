package blog

import (
	"encoding/json"
	"testing"
)

// The fields the module reads itself (sorting, feeds, JSON-LD, the author link, the admin list) are
// "x-openholm-always": a theme's supports never hides them.
func TestModuleReadFieldsAlwaysUsed(t *testing.T) {
	for schema, names := range map[string][]string{
		postSchema:   {"summary", "date", "tags", "cover", "author", "seo"},
		authorSchema: {"bio", "role", "photo", "links", "user", "seo"},
	} {
		var s struct {
			Properties map[string]map[string]any `json:"properties"`
		}
		if err := json.Unmarshal([]byte(schema), &s); err != nil {
			t.Fatal(err)
		}
		for _, name := range names {
			if s.Properties[name]["x-openholm-always"] != true {
				t.Errorf("field %q is not x-openholm-always", name)
			}
		}
	}
}
