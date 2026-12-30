package globals_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"openholm.com/core/auth"
	"openholm.com/core/module"
	"openholm.com/modules/globals"
)

// A page shows the live blocks of its global block in its own language, else in the default language; a draft-only
// or trashed global block shows nothing.
func TestRenderLiveLocaleFallback(t *testing.T) {
	e := newEnv(t)
	g := e.publish(t, globals.TypeName, e.create(t, globals.TypeName, "", "offer", "Offer", list(para("EN-OFFER"))))
	e.publish(t, globals.TypeName, e.translate(t, globals.TypeName, g, "uk", "offer", "Пропозиція", list(para("UK-OFFER"))))
	p := e.publish(t, "pages.page", e.create(t, "pages.page", "", "about", "About", list(para("before"), ref(g.DocID))))
	e.publish(t, "pages.page", e.translate(t, "pages.page", p, "uk", "pro", "Про", list(ref(g.DocID))))
	e.publish(t, "pages.page", e.translate(t, "pages.page", p, "de", "uber", "Über", list(ref(g.DocID))))

	if got := e.page(t, "/about"); !strings.Contains(got, "EN-OFFER") || !strings.Contains(got, "before") {
		t.Errorf("en page = %s", got)
	}
	if got := e.page(t, "/uk/pro"); !strings.Contains(got, "UK-OFFER") || strings.Contains(got, "EN-OFFER") {
		t.Errorf("uk page = %s", got)
	}
	if got := e.page(t, "/de/uber"); !strings.Contains(got, "EN-OFFER") {
		t.Errorf("de page (no de row) = %s, want the default language's blocks", got)
	}

	// A global block never published shows nothing.
	d := e.create(t, globals.TypeName, "", "draft-only", "Draft", list(para("DRAFT-ONLY")))
	e.publish(t, "pages.page", e.create(t, "pages.page", "", "two", "Two", list(ref(d.DocID), para("after"))))
	if got := e.page(t, "/two"); strings.Contains(got, "DRAFT-ONLY") || !strings.Contains(got, "after") {
		t.Errorf("draft global = %s", got)
	}
}

// Publishing the global block again changes the cached page that shows it.
func TestPublishGlobalDropsPage(t *testing.T) {
	e := newEnv(t)
	g := e.publish(t, globals.TypeName, e.create(t, globals.TypeName, "", "offer", "Offer", list(para("ONE"))))
	e.publish(t, "pages.page", e.create(t, "pages.page", "", "about", "About", list(ref(g.DocID))))
	if got := e.page(t, "/about"); !strings.Contains(got, "ONE") {
		t.Fatalf("page = %s", got)
	}
	e.page(t, "/about") // cached now
	e.publish(t, globals.TypeName, e.update(t, globals.TypeName, g, "offer", "Offer", list(para("TWO"))))
	if got := e.page(t, "/about"); !strings.Contains(got, "TWO") || strings.Contains(got, "ONE") {
		t.Errorf("page after the global's publish = %s", got)
	}
}

// A global block cannot hold a reference to another.
func TestSaveRefusesNested(t *testing.T) {
	e := newEnv(t)
	g := e.create(t, globals.TypeName, "", "a", "A", list(para("x")))
	for _, rec := range []func() int{
		func() int {
			return e.api("POST", e.coll(globals.TypeName), map[string]any{"slug": "b", "fields": map[string]any{"title": "B"},
				"blocks": []any{map[string]any{"type": "global", "data": map[string]any{"doc": g.DocID}}}}).Code
		},
		func() int {
			return e.api("PUT", e.coll(globals.TypeName)+"/"+g.ID, map[string]any{"version": g.Version, "slug": "a", "fields": map[string]any{"title": "A"},
				"blocks": []any{map[string]any{"type": "global", "data": map[string]any{"doc": g.DocID}}}}).Code
		},
	} {
		if code := rec(); code != http.StatusUnprocessableEntity {
			t.Errorf("save with a reference = %d, want 422", code)
		}
	}
	rec := e.api("POST", e.coll(globals.TypeName), map[string]any{"slug": "c", "fields": map[string]any{"title": "C"},
		"blocks": []any{map[string]any{"type": "global", "data": map[string]any{"doc": g.DocID}}}})
	if !strings.Contains(rec.Body.String(), "/blocks/0/type") {
		t.Errorf("refusal = %s, want it at /blocks/0/type", rec.Body)
	}
}

// The uses index follows the pages' drafts and live copies, leaves out trashed pages, forgets purged ones and is
// rebuilt the same by reindex.
func TestUsesIndex(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	g := e.publish(t, globals.TypeName, e.create(t, globals.TypeName, "", "offer", "Offer", list(para("x"))))
	uses := func() []module.DocUse {
		t.Helper()
		us, err := e.g.Uses(ctx, e.site.ID, g.DocID)
		if err != nil {
			t.Fatal(err)
		}
		return us
	}
	p := e.create(t, "pages.page", "", "about", "About", list(ref(g.DocID)))
	if us := uses(); len(us) != 1 || !us[0].Draft || us[0].Live || us[0].Title != "About" || us[0].Entry != p.ID {
		t.Fatalf("draft uses = %+v", us)
	}
	p = e.publish(t, "pages.page", p)
	if us := uses(); len(us) != 1 || !us[0].Draft || !us[0].Live {
		t.Fatalf("live uses = %+v", us)
	}
	if n, err := e.g.Counts(ctx, e.site.ID); err != nil || n[g.DocID] != 1 {
		t.Errorf("counts = %v (%v), want 1", n, err)
	}
	before := e.rows(t)
	if err := e.app.RunCommand(ctx, []string{"globals", "reindex"}); err != nil {
		t.Fatal(err)
	}
	if after := e.rows(t); after != before {
		t.Errorf("reindex: rows %s, want %s", after, before)
	}
	trash := decode[struct {
		TrashID string `json:"trashId"`
	}](t, e.api("DELETE", e.coll("pages.page")+"/"+p.ID+"?version="+p.Version, nil), http.StatusOK)
	if us := uses(); len(us) != 0 {
		t.Errorf("uses after the page's trash = %+v", us)
	}
	if rec := e.api("POST", fmt.Sprintf("/sites/%d/trash/purge", e.site.ID), map[string]any{
		"items": []any{map[string]any{"type": "pages.page", "trashId": trash.TrashID}},
	}); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("purge = %d %s", rec.Code, rec.Body)
	}
	if rows := e.rows(t); rows != "" {
		t.Errorf("rows after the purge = %q", rows)
	}
}

// rows is the uses index of the test site, one "entry/global/live" per row, sorted.
func (e env) rows(t *testing.T) string {
	t.Helper()
	rs, err := e.db.QueryContext(context.Background(),
		`SELECT entry_id, global_doc, live FROM globals_uses WHERE site_id = ? ORDER BY entry_id, global_doc, live`, e.site.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer rs.Close()
	var out []string
	for rs.Next() {
		var id, doc string
		var live bool
		if err := rs.Scan(&id, &doc, &live); err != nil {
			t.Fatal(err)
		}
		out = append(out, fmt.Sprint(id, "/", doc, "/", live))
	}
	return strings.Join(out, ",")
}

// A global block a page uses cannot go to the trash, one language or all; once the page is in the trash it can.
func TestTrashRefusedInUse(t *testing.T) {
	e := newEnv(t)
	g := e.publish(t, globals.TypeName, e.create(t, globals.TypeName, "", "offer", "Offer", list(para("x"))))
	p := e.create(t, "pages.page", "", "about", "About", list(ref(g.DocID)))
	for _, q := range []string{"", "&all=true"} {
		rec := e.api("DELETE", e.coll(globals.TypeName)+"/"+g.ID+"?version="+g.Version+q, nil)
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"in_use"`) || !strings.Contains(rec.Body.String(), `"About"`) {
			t.Errorf("trash%s = %d %s, want 409 in_use with the page", q, rec.Code, rec.Body)
		}
	}
	if _, err := e.g.Collection().Delete(context.Background(), e.site.ID, g.ID, g.Version, 0); !errors.As(err, new(module.InUseError)) {
		t.Errorf("Delete = %v, want an InUseError", err)
	}
	decode[struct{}](t, e.api("DELETE", e.coll("pages.page")+"/"+p.ID+"?version="+p.Version, nil), http.StatusOK)
	if rec := e.api("DELETE", e.coll(globals.TypeName)+"/"+g.ID+"?version="+g.Version, nil); rec.Code != http.StatusOK {
		t.Errorf("trash after the page went = %d %s", rec.Code, rec.Body)
	}
}

// Another language of a used global block can go to the trash: its pages show the default language's. The default
// language's row cannot while pages show it.
func TestTrashOtherLanguageOfUsed(t *testing.T) {
	e := newEnv(t)
	g := e.publish(t, globals.TypeName, e.create(t, globals.TypeName, "", "offer", "Offer", list(para("EN-OFFER"))))
	uk := e.publish(t, globals.TypeName, e.translate(t, globals.TypeName, g, "uk", "offer", "Пропозиція", list(para("UK-OFFER"))))
	e.publish(t, "pages.page", e.translate(t, "pages.page", e.publish(t, "pages.page", e.create(t, "pages.page", "", "about", "About", list(ref(g.DocID)))), "uk", "pro", "Про", list(ref(g.DocID))))
	if rec := e.api("DELETE", e.coll(globals.TypeName)+"/"+uk.ID+"?version="+uk.Version, nil); rec.Code != http.StatusOK {
		t.Fatalf("trash of the uk row = %d %s, want 200", rec.Code, rec.Body)
	}
	if got := e.page(t, "/uk/pro"); !strings.Contains(got, "EN-OFFER") {
		t.Errorf("uk page after its row went = %s, want the default language's blocks", got)
	}
	if rec := e.api("DELETE", e.coll(globals.TypeName)+"/"+g.ID+"?version="+g.Version, nil); rec.Code != http.StatusConflict {
		t.Errorf("trash of the en row = %d %s, want 409", rec.Code, rec.Body)
	}
}

// Anyone who edits a type with blocks reads the global blocks (to see and place them); a member who edits no content
// does not. Saving one still needs globals.create and globals.publish.
func TestListForPageEditors(t *testing.T) {
	e := newEnv(t)
	e.publish(t, globals.TypeName, e.create(t, globals.TypeName, "", "offer", "Offer", list(para("x"))))
	g := fmt.Sprintf("/modules/globals/%d/blocks", e.site.ID)
	author := e.userAs(t, "author@example.test", "author")
	if items := decode[[]struct{ Title string }](t, author("GET", g, nil), http.StatusOK); len(items) != 1 || items[0].Title != "Offer" {
		t.Errorf("author list = %+v", items)
	}
	// The pages module off on the site: its edit permission opens nothing.
	if err := e.app.SetModule(context.Background(), e.site.ID, "pages", false, 0); err != nil {
		t.Fatal(err)
	}
	if rec := author("GET", g, nil); rec.Code != http.StatusForbidden {
		t.Errorf("author list with pages off = %d %s, want 403", rec.Code, rec.Body)
	}
	role, err := auth.NewStore(e.db).CreateRole(context.Background(), "Clerk", []string{"users.manage"})
	if err != nil {
		t.Fatal(err)
	}
	clerk := e.userAs(t, "clerk@example.test", role.Key)
	if rec := clerk("GET", g, nil); rec.Code != http.StatusForbidden {
		t.Errorf("clerk list = %d %s, want 403", rec.Code, rec.Body)
	}
}

// globals-create makes a live global block in the default language; it needs the publish permission.
func TestCreateOp(t *testing.T) {
	e := newEnv(t)
	path := fmt.Sprintf("/modules/globals/%d/blocks", e.site.ID)
	out := decode[struct {
		Doc string `json:"doc"`
		ID  string `json:"id"`
	}](t, e.api("POST", path, map[string]any{"title": "Contact strip", "blocks": []any{map[string]any{"type": "paragraph", "data": map[string]any{"spans": []any{map[string]any{"text": "call"}}}}}}), http.StatusCreated)
	got := decode[struct {
		Status string `json:"status"`
		Locale string `json:"locale"`
	}](t, e.api("GET", e.coll(globals.TypeName)+"/"+out.ID, nil), http.StatusOK)
	if got.Status != "published" || got.Locale != "en" || out.Doc == "" {
		t.Errorf("created = %+v %+v, want live in en", out, got)
	}
	author := e.userAs(t, "author@example.test", "author")
	if rec := author("POST", path, map[string]any{"title": "X", "blocks": []any{}}); rec.Code != http.StatusForbidden {
		t.Errorf("author create = %d %s, want 403", rec.Code, rec.Body)
	}
}

// The list gives each global block with its blocks and how many pages use it; uses lists the pages.
func TestListAndUsesOps(t *testing.T) {
	e := newEnv(t)
	g := e.publish(t, globals.TypeName, e.create(t, globals.TypeName, "", "offer", "Offer", list(para("x"))))
	e.update(t, globals.TypeName, g, "offer", "Offer", list(para("y")))
	e.create(t, "pages.page", "", "about", "About", list(ref(g.DocID)))
	type item struct {
		Doc          string `json:"doc"`
		Title        string `json:"title"`
		Live         bool   `json:"live"`
		DraftChanged bool   `json:"draftChanged"`
		Uses         int    `json:"uses"`
		Blocks       []struct {
			Type string `json:"type"`
		} `json:"blocks"`
	}
	items := decode[[]item](t, e.api("GET", fmt.Sprintf("/modules/globals/%d/blocks?locale=en", e.site.ID), nil), http.StatusOK)
	if len(items) != 1 || items[0].Doc != g.DocID || items[0].Title != "Offer" || !items[0].Live || !items[0].DraftChanged || items[0].Uses != 1 || len(items[0].Blocks) != 1 {
		t.Errorf("list = %+v", items)
	}
	uses := decode[[]struct {
		Title string `json:"title"`
		Draft bool   `json:"draft"`
	}](t, e.api("GET", fmt.Sprintf("/modules/globals/%d/blocks/%s/uses", e.site.ID, g.DocID), nil), http.StatusOK)
	if len(uses) != 1 || uses[0].Title != "About" || !uses[0].Draft {
		t.Errorf("uses = %+v", uses)
	}
}

// A page's reference to a global block that is not live, or to no global block, is a warning.
func TestWarnings(t *testing.T) {
	e := newEnv(t)
	d := e.create(t, globals.TypeName, "", "draft", "Draft offer", list(para("x")))
	p := e.create(t, "pages.page", "", "about", "About", list(para("a"), ref(d.DocID), ref("nosuchdoc000")))
	want := map[string]string{
		"/blocks/1/data/doc": "Global block «Draft offer» is not published; it shows nothing",
		"/blocks/2/data/doc": "Global block not found",
	}
	for _, w := range p.Warnings {
		if m, ok := want[w.Pointer]; ok && m == w.Message {
			delete(want, w.Pointer)
		}
	}
	if len(want) > 0 {
		t.Errorf("warnings = %+v, missing %v", p.Warnings, want)
	}
}

// The global block type has no address and offers every block but the reference; the other types offer the reference
// with its kind.
func TestTypeShape(t *testing.T) {
	e := newEnv(t)
	m := decode[struct {
		Collections map[string]struct {
			Kind   string `json:"kind"`
			Blocks map[string]struct {
				Kind string `json:"kind"`
			} `json:"blocks"`
			AddressBase string `json:"addressBase"`
		} `json:"collections"`
	}](t, e.api("GET", fmt.Sprintf("/sites/%d/manifest", e.site.ID), nil), http.StatusOK)
	g, ok := m.Collections[globals.TypeName]
	if !ok || g.Kind != "global" || g.AddressBase != "" {
		t.Fatalf("globals collection = %+v (%v)", g, ok)
	}
	if _, ok := g.Blocks["global"]; ok {
		t.Error("the global block type offers the reference")
	}
	if _, ok := g.Blocks["paragraph"]; !ok {
		t.Error("the global block type lacks paragraph")
	}
	if b, ok := m.Collections["pages.page"].Blocks["global"]; !ok || b.Kind != "global" {
		t.Errorf("pages global block = %+v (%v)", b, ok)
	}
}

// A block inside a global block keeps its texts for a theme, and a page shows the one of its theme.
func TestThemeTextInAGlobalBlock(t *testing.T) {
	e := newEnv(t)
	hero := `{"type":"hero","data":{"title":"COMMON"},"themes":{"test":{"title":"OWN"}}}`
	g := e.publish(t, globals.TypeName, e.create(t, globals.TypeName, "", "offer", "Offer", list(hero)))
	e.publish(t, "pages.page", e.create(t, "pages.page", "", "about", "About", list(ref(g.DocID))))
	if got := e.page(t, "/about"); !strings.Contains(got, "OWN") || strings.Contains(got, "COMMON") {
		t.Errorf("page = %s, want the theme's text", got)
	}
}
