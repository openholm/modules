package portfolio

import (
	"slices"
	"testing"

	"openholm.com/modules/blocks"
)

func TestFeatureEyebrowTakesAThemeText(t *testing.T) {
	m := blocks.New()
	if err := m.Define(blocks.Def{Type: featureType, Schema: []byte(featureSchema)}); err != nil {
		t.Fatal(err)
	}
	if got := m.ThemeTexts("feature"); !slices.Contains(got, "eyebrow") {
		t.Errorf("feature: %q, want eyebrow among them", got)
	}
}
