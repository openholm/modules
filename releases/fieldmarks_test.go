package releases

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"openholm.com/core/module"
	"openholm.com/core/preview"
	"openholm.com/core/themetest"
)

func TestPreviewMarks(t *testing.T) {
	e := newPageEnv(t)
	s := e.nimbusSite(t, true)
	for typ, c := range map[string]struct {
		data string
		some []string
	}{
		"download":          {nimbusDownload, []string{"/title", "/panels/0/title", "/panels/2/formats/1/hint", "/panels/2/steps/0/text", "/links/1/label"}},
		"extension-install": {extensionBlock, []string{"/stores/0/steps/0/text", "/stores/1/id", "/zip/label", "/verify/command", "/links/0/label"}},
	} {
		e.page(t, s, "en", typ, block(typ, c.data))
		list, err := e.c.Collection("pages.page").List(context.Background(), s.ID, "en")
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(list, func(en module.Entry) bool { return en.Slug == typ })
		raw, err := preview.NewStore(e.m.db, time.Now).Create(context.Background(), s.ID, "pages.page", list[i].ID, preview.KindPanel, time.Hour, 0, false)
		if err != nil {
			t.Fatal(err)
		}
		public, shown := e.get(t, s.Host, "/"+typ).Body.String(), e.get(t, s.Host, "/_preview/"+raw).Body.String()
		// A panel without a title of its own prints its label; its mark still names the title, to be filled in.
		marks := themetest.CheckMarks(t, public, shown, json.RawMessage(c.data), json.RawMessage(`{"panels":[{"title":""},{"title":""},{"title":""}]}`))
		for _, want := range c.some {
			if !slices.Contains(marks, want) {
				t.Errorf("%s: no mark %q in %q", typ, want, marks)
			}
		}
	}
}
