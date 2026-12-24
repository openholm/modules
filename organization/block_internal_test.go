package organization

import (
	"testing"
)

// The admin preview's note: an unknown key, or a site the block does not apply to.
func TestBlockNote(t *testing.T) {
	o := resolve(getter(t, `{"locations":[{"key":"main"}]}`, ""), "en", "en", day("2027-01-01"), enDay)
	if d := blockData(o, map[string]any{"location": "nope"}, nil); d["note"] != "No location 'nope'" || len(d["locations"].([]Location)) != 0 {
		t.Errorf("unknown key: %v", d)
	}
	if d := blockData(nil, map[string]any{}, nil); d["note"] != notApplies || len(d["locations"].([]Location)) != 0 {
		t.Errorf("no org: %v", d)
	}
	d := blockData(o, map[string]any{"location": "main", "show": map[string]any{"hours": false}}, nil)
	show := d["show"].(map[string]bool)
	if d["note"] != "" || len(d["locations"].([]Location)) != 1 || show["hours"] || !show["address"] || !show["map"] {
		t.Errorf("main: %v", d)
	}
}
