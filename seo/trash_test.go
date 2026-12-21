package seo_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"openholm.com/core/auth"
	"openholm.com/core/events"
	"openholm.com/core/menus"
	"openholm.com/core/module"
)

// A page moved to the trash through the admin API leaves the public site at once: its page and its old address answer
// 404 (no 301), the sitemap and the hreflang of its other language leave it out, a menu item pointing to it is left
// out, while its media uses stay counted (it may come back).
func TestTrashedOffPublicSite(t *testing.T) {
	e := newEnv(t, "trash")
	ctx := context.Background()
	e.addLocale(t, "uk")
	cover := e.file(t, "0a0a0a0a0a0a", "image/png", 1600, 1000)
	coll := e.c.Collection("pages.page")

	// "about" was first published at /about-old, so /about-old is its old address.
	e.page(t, "en", "about-old", `{"title":"About","cover":`+mval(cover, "Cover")+`}`)
	about := e.entry(t, "en", "about-old")
	upd, err := coll.Update(ctx, about.ID, module.SaveInput{SiteID: e.site.ID, Slug: "about", Version: about.Version, By: 7,
		Fields: about.Fields, Blocks: about.Blocks})
	if err != nil {
		t.Fatal(err)
	}
	about, err = coll.Publish(ctx, e.site.ID, about.ID, upd.Version, "", 7)
	if err != nil {
		t.Fatal(err)
	}
	e.announce(events.ContentPublished, about)
	e.translate(t, "about", "uk", "pro", `{"title":"Pro"}`)
	e.page(t, "en", "contact", `{"title":"Contact"}`)
	if err := e.app.Menus().Save(ctx, e.site.ID, "header", []menus.Item{
		{ID: -1, Kind: menus.KindPage, Type: "pages.page", Doc: about.DocID, Weight: 1},
		{ID: -2, Kind: menus.KindLink, URL: "/blog", Weight: 2, Labels: map[string]string{"en": "Blog"}},
	}, 0); err != nil {
		t.Fatal(err)
	}
	e.log.pub(ctx, events.Event{Name: events.MenusChanged, SiteID: e.site.ID})
	uses := func() int {
		t.Helper()
		var n int
		if err := e.db.QueryRowContext(ctx, `SELECT count(*) FROM core_media_uses WHERE entry_id = ?`, about.ID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// Before: everything is there (and cached).
	if rec := e.get("/about"); rec.Code != 200 {
		t.Fatalf("/about = %d", rec.Code)
	}
	if rec := e.get("/about-old"); rec.Code != http.StatusMovedPermanently {
		t.Fatalf("/about-old = %d, want 301", rec.Code)
	}
	wantIn(t, body(t, e.get("/sitemap.xml")), "<loc>http://p.localhost/about</loc>")
	wantIn(t, body(t, e.get("/uk/pro")), `hreflang="en" href="http://p.localhost/about"`)
	wantIn(t, body(t, e.get("/contact")), "<nav>[About /about][Blog /blog]</nav>")
	if n := uses(); n != 1 {
		t.Fatalf("media uses of about = %d, want 1", n)
	}

	// Delete the en entry as the admin does.
	users := auth.NewStore(e.db)
	u, err := users.CreateUser(ctx, "owner@example.test", "Owner", "correct horse battery staple", true)
	if err != nil {
		t.Fatal(err)
	}
	session, err := users.NewSession(ctx, u.ID, "test", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodDelete,
		fmt.Sprintf("/api/v1/sites/%d/collections/pages.page/entries/%s?version=%s", e.site.ID, about.ID, about.Version), nil)
	req.Host = "admin.localhost"
	req.Header.Set("X-Openholm", "1")
	req.AddCookie(&http.Cookie{Name: "openholm_session", Value: session})
	rec := httptest.NewRecorder()
	e.app.Handler().ServeHTTP(rec, req)
	var out struct{ TrashID string }
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &out) != nil || out.TrashID == "" {
		t.Fatalf("delete = %d %s, want 200 {trashId}", rec.Code, rec.Body)
	}

	for _, p := range []string{"/about", "/about-old", "/~trash-" + about.ID} {
		if rec := e.get(p); rec.Code != http.StatusNotFound {
			t.Errorf("%s = %d %s, want 404", p, rec.Code, rec.Header().Get("Location"))
		}
	}
	sm := body(t, e.get("/sitemap.xml"))
	wantNotIn(t, sm, "http://p.localhost/about<", `href="http://p.localhost/about"`, "about-old", "~trash")
	wantIn(t, sm, "<loc>http://p.localhost/uk/pro</loc>")
	uk := body(t, e.get("/uk/pro"))
	wantNotIn(t, uk, `hreflang="en"`, "x-default")
	if nav := body(t, e.get("/contact")); !strings.Contains(nav, "<nav>[Blog /blog]</nav>") {
		t.Errorf("menu after the trash:\n%s", nav)
	}
	if n := uses(); n != 1 {
		t.Errorf("media uses of the trashed page = %d, want 1 (it may come back)", n)
	}
}
