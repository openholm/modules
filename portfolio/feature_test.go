package portfolio

import (
	"encoding/json"
	"strings"
	"testing"

	"openholm.com/modules/blocks"
)

func featureBlock(anchor string) blocks.Block {
	return blocks.Block{Type: "feature", Data: json.RawMessage(`{"anchor":"` + anchor + `","title":"Apps","points":[{"text":"Fast"}]}`)}
}

func TestFeatureListsByCategory(t *testing.T) {
	e := newEnv(t, "probe")
	e.addLocale(t, "uk")
	e.project(t, "tracker", `{"title":"Tracker","status":"in_development","categories":["saas"]}`)
	e.project(t, "tonic", `{"title":"Tonic","status":"released","categories":["saas","mobile"]}`)
	e.project(t, "nimbus", `{"title":"Nimbus","status":"released","categories":["mobile"]}`)
	e.project(t, "beta", `{"title":"Beta","status":"soon","categories":["saas"]}`)
	e.translate(t, "tonic", "uk", "tonic", `{"title":"Тонік","status":"released","categories":["saas"]}`)
	e.put(t, "pages.page", "en", "home", `{"title":"Home"}`, featureBlock("saas"), featureBlock("games"))
	e.put(t, "pages.page", "uk", "home", `{"title":"Дім"}`, featureBlock("saas"))

	body := e.body(t, "/")
	wantIn(t, body, "FEATURE saas n=3 [Tonic][Beta][Tracker]", "FEATURE games n=0 ")
	uk := e.body(t, "/uk/")
	wantIn(t, uk, "FEATURE saas n=1 [Тонік]")

	// A newly published project joins the cached page.
	e.project(t, "alpha", `{"title":"Alpha","status":"released","categories":["saas"]}`)
	wantIn(t, e.body(t, "/"), "FEATURE saas n=4 [Alpha][Tonic][Beta][Tracker]")
}

func TestFeatureDefaultTemplate(t *testing.T) {
	e := newEnv(t, "plain")
	e.project(t, "nimbus", `{"title":"Nimbus","status":"released","categories":["mobile"]}`)
	e.put(t, "pages.page", "en", "home", `{"title":"Home"}`,
		blocks.Block{Type: "feature", Data: json.RawMessage(`{"anchor":"mobile","eyebrow":"Apps","title":"Mobile apps","text":"I make apps","pointsTitle":"What I check","points":[{"text":"Native"}],"note":"More soon"}`)},
		blocks.Block{Type: "feature", Data: json.RawMessage(`{"anchor":"lonely","pointsTitle":"What I check"}`)},
		featureBlock("untitled"))
	body := e.body(t, "/")
	// Printed over the points only: neither without points, nor in place of a missing title.
	if n := strings.Count(body, "<h3>What I check</h3>"); n != 1 {
		t.Errorf("points title printed %d times, want 1:\n%s", n, body)
	}
	if _, untitled, _ := strings.Cut(body, `id="untitled"`); strings.Contains(untitled, "<h3>") {
		t.Errorf("a block without a points title has a heading:\n%s", untitled)
	}
	wantIn(t, body, `id="mobile"`, "Apps", "Mobile apps", "I make apps", "Native", "More soon", `href="/projects/nimbus"`, "Nimbus")
}

func TestFeatureSchema(t *testing.T) {
	e := newEnv(t, "plain")
	for name, data := range map[string]string{
		"no anchor":         `{"title":"X"}`,
		"bad anchor":        `{"anchor":"Mobile Apps"}`,
		"long eyebrow":      `{"anchor":"a","eyebrow":"` + strings.Repeat("e", 61) + `"}`,
		"long points title": `{"anchor":"a","pointsTitle":"` + strings.Repeat("e", 61) + `"}`,
		"many points":       `{"anchor":"a","points":[` + strings.TrimSuffix(strings.Repeat(`{"text":"p"},`, 13), ",") + `]}`,
		"extra":             `{"anchor":"a","color":"red"}`,
	} {
		if errs := e.c.Blocks().Check(blocks.Block{Type: "feature", Data: json.RawMessage(data)}); len(errs) == 0 {
			t.Errorf("%s: accepted", name)
		}
	}
	if errs := e.c.Blocks().Check(featureBlock("mobile-apps")); len(errs) != 0 {
		t.Errorf("valid feature: %v", errs)
	}
}
