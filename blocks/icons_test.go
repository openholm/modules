package blocks

import (
	"encoding/json"
	"strings"
	"testing"

	"openholm.com/core/module"
)

// Define refuses an icon or group outside module.BlockIcons / module.BlockGroups; empty is allowed.
func TestDefineIconGroup(t *testing.T) {
	for name, tc := range map[string]struct {
		def  Def
		want string
	}{
		"unknown icon":  {Def{Type: "x", Icon: "nope", Schema: []byte(`{}`)}, `blocks: block "x": unknown icon "nope"`},
		"unknown group": {Def{Type: "x", Group: "misc", Schema: []byte(`{}`)}, `blocks: block "x": unknown group "misc"`},
		"both empty":    {Def{Type: "x", Schema: []byte(`{}`)}, ""},
		"both known":    {Def{Type: "x", Icon: "tag", Group: "media", Schema: []byte(`{}`)}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			err := New().Define(tc.def)
			if tc.want == "" && err != nil {
				t.Fatalf("err = %v, want none", err)
			}
			if tc.want != "" && (err == nil || err.Error() != tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

// The schemas the manifest reads carry each type's icon and group.
func TestSchemasCarryIconGroup(t *testing.T) {
	got := New().Schemas()
	if got["hero"].Icon != "panel-top" || got["hero"].Group != "" {
		t.Errorf("hero = %q/%q, want panel-top/none", got["hero"].Icon, got["hero"].Group)
	}
	if got["image"].Icon != "image" || got["image"].Group != "media" {
		t.Errorf("image = %q/%q, want image/media", got["image"].Icon, got["image"].Group)
	}
	if got["paragraph"].Group != "text" {
		t.Errorf("paragraph group = %q, want text", got["paragraph"].Group)
	}
}

// A theme block with a typo in its icon stops the start, naming the theme and the icon.
func TestThemeBlockUnknownIcon(t *testing.T) {
	err := New().DefineThemes([]module.ThemeBlockSet{{Theme: "t", Blocks: []module.ThemeBlockDef{{Type: "p", Icon: "nope", Schema: json.RawMessage(`{}`)}}}})
	if err == nil || !strings.Contains(err.Error(), `theme "t"`) || !strings.Contains(err.Error(), `unknown icon "nope"`) {
		t.Fatalf("err = %v", err)
	}
	m := New()
	if err := m.DefineThemes([]module.ThemeBlockSet{{Theme: "t", Blocks: []module.ThemeBlockDef{{Type: "p", Icon: "tag", Schema: json.RawMessage(`{}`)}}}}); err != nil {
		t.Fatal(err)
	}
	if got := m.SchemasFor("t")["p"].Icon; got != "tag" {
		t.Errorf("theme block icon = %q, want tag", got)
	}
}

// Every block type of the module names an icon.
func TestEveryModuleBlockHasIcon(t *testing.T) {
	for typ, s := range New().Schemas() {
		if s.Icon == "" {
			t.Errorf("block %q has no icon", typ)
		}
	}
}
