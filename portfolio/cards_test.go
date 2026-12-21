package portfolio

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"openholm.com/modules/blocks"
	"openholm.com/modules/content"
)

// cardsEnv is newEnv with a block "cardlist" that shows Cards(limit) of the portfolio module, as another module's
// block does: one English page "/" and one Ukrainian page hold it with limit 2.
func cardsEnv(t *testing.T) env {
	t.Helper()
	e := newEnv(t, "probe")
	e.addLocale(t, "uk")
	if err := e.c.Blocks().Define(blocks.Def{
		Type: "cardlist", Schema: []byte(`{"type":"object","properties":{"limit":{"type":"integer"}}}`),
		Prepare: func(ctx context.Context, data map[string]any) (map[string]any, error) {
			n, _ := data["limit"].(float64)
			return map[string]any{"projects": e.p.Cards(ctx, int(n))}, nil
		},
	}); err != nil {
		t.Fatal(err)
	}
	e.project(t, "tracker", `{"title":"Tracker","status":"in_development"}`)
	e.project(t, "tonic", `{"title":"Tonic","status":"released"}`)
	e.project(t, "nimbus", `{"title":"Nimbus","status":"released"}`)
	e.translate(t, "tonic", "uk", "tonic", `{"title":"Тонік","status":"released"}`)
	list := blocks.Block{Type: "cardlist", Data: json.RawMessage(`{"limit":2}`)}
	e.put(t, "pages.page", "en", "home", `{"title":"Home"}`, list)
	e.put(t, "pages.page", "uk", "home", `{"title":"Дім"}`, list)
	return e
}

func TestCards(t *testing.T) {
	e := cardsEnv(t)
	wantIn(t, e.body(t, "/"), "CARDS n=2 [Nimbus /projects/nimbus][Tonic /projects/tonic]")
	wantIn(t, e.body(t, "/uk/"), "CARDS n=1 [Тонік /uk/projects/tonic]")

	// A newly published project joins the cached page.
	e.project(t, "alpha", `{"title":"Alpha","status":"released"}`)
	wantIn(t, e.body(t, "/"), "CARDS n=2 [Alpha /projects/alpha][Nimbus /projects/nimbus]")

	// Outside a site there are none.
	if got := e.p.Cards(context.Background(), 5); len(got) != 0 {
		t.Errorf("cards without a site = %v", got)
	}
}

// A failed read gives no cards and a page that is not kept.
func TestCardsReadFails(t *testing.T) {
	e := cardsEnv(t)
	ok := e.p.listed
	e.p.listed = func(context.Context, int64, string, string, int) ([]content.Entry, error) {
		return nil, errors.New("down")
	}
	wantIn(t, e.body(t, "/"), "CARDS n=0")
	e.p.listed = ok
	wantIn(t, e.body(t, "/"), "CARDS n=2")
}

func TestCardsModuleOff(t *testing.T) {
	e := cardsEnv(t)
	if err := e.app.SetModule(context.Background(), e.site.ID, "portfolio", false, 0); err != nil {
		t.Fatal(err)
	}
	if body := e.body(t, "/"); !strings.Contains(body, "CARDS n=0") {
		t.Errorf("module off: %s", body)
	}
}
