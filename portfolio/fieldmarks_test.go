package portfolio

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"openholm.com/core/preview"
	"openholm.com/core/themetest"

	"openholm.com/modules/blocks"
)

func (e env) previewOf(t *testing.T, typ, slug string) string {
	t.Helper()
	raw, err := preview.NewStore(e.db, time.Now).Create(context.Background(), e.site.ID, typ, e.entry(t, typ, "en", slug).ID, preview.KindPanel, time.Hour, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	return e.get("/_preview/" + raw).Body.String()
}

func TestPreviewMarks(t *testing.T) {
	e := newEnv(t, "plain")
	const project = `{"title":"Nimbus","status":"released","summary":"A vault","platforms":["iOS"],"stack":["Go"],"role":"Everything",
	 "download_url":"https://site.test/a.dmg","source_url":"https://site.test/src"}`
	e.project(t, "nimbus", project)
	marks := themetest.CheckMarks(t, e.get("/projects/nimbus").Body.String(), e.previewOf(t, typeName, "nimbus"), json.RawMessage(project))
	if want := []string{"/title", "/status", "/summary", "/role", "/platforms", "/stack", "/download_url", "/source_url"}; !slices.Equal(marks, want) {
		t.Errorf("project: marks %q, want %q", marks, want)
	}

	const feature = `{"anchor":"saas","eyebrow":"E","title":"T","text":"X","pointsTitle":"W","points":[{"text":"P"}],"note":"N"}`
	e.put(t, "pages.page", "en", "saas", `{"title":"Page"}`, blocks.Block{Type: "feature", Data: json.RawMessage(feature)})
	marks = themetest.CheckMarks(t, e.get("/saas").Body.String(), e.previewOf(t, "pages.page", "saas"), json.RawMessage(feature))
	if want := []string{"/eyebrow", "/title", "/text", "/pointsTitle", "/points/0/text", "/note"}; !slices.Equal(marks, want) {
		t.Errorf("feature: marks %q, want %q", marks, want)
	}
}
