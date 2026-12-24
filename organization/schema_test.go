package organization

import (
	"bytes"
	"encoding/json"
	"slices"
	"testing"
)

// keysOf are the property names of the object schema at path (property names, "items" to step into a list), in the
// order the JSON holds them: the admin shows fields in that order.
func keysOf(t *testing.T, raw []byte, path ...string) []string {
	t.Helper()
	var node json.RawMessage = raw
	for _, step := range path {
		var m map[string]json.RawMessage
		if err := json.Unmarshal(node, &m); err != nil {
			t.Fatal(err)
		}
		if step != "items" {
			var props map[string]json.RawMessage
			if err := json.Unmarshal(m["properties"], &props); err != nil {
				t.Fatal(err)
			}
			node = props[step]
			continue
		}
		node = m["items"]
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(node, &m); err != nil {
		t.Fatal(err)
	}
	d := json.NewDecoder(bytes.NewReader(m["properties"]))
	var keys []string
	if _, err := d.Token(); err != nil {
		t.Fatal(err)
	}
	for d.More() {
		k, err := d.Token()
		if err != nil {
			t.Fatal(err)
		}
		keys = append(keys, k.(string))
		var skip json.RawMessage
		if err := d.Decode(&skip); err != nil {
			t.Fatal(err)
		}
	}
	return keys
}

func TestSchemaOrder(t *testing.T) {
	raw := settingsSchema()
	for _, c := range []struct {
		path []string
		want []string
	}{
		{nil, []string{"type", "legalName", "description", "taxID", "vatID", "priceRange", "phones", "email", "areaServed", "locations"}},
		{[]string{"locations", "items"}, []string{"key", "name", "type", "street", "city", "region", "postalCode", "country", "lat", "lng",
			"mapUrl", "phones", "email", "hours", "exceptions"}},
		{[]string{"locations", "items", "hours", "items"}, []string{"days", "opens", "closes"}},
		{[]string{"locations", "items", "exceptions", "items"}, []string{"from", "to", "closed", "opens", "closes", "note"}},
		{[]string{"phones", "items"}, []string{"number", "label"}},
	} {
		if got := keysOf(t, raw, c.path...); !slices.Equal(got, c.want) {
			t.Errorf("%v: %v, want %v", c.path, got, c.want)
		}
	}
}
