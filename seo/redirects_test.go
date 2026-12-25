package seo_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"openholm.com/core/auth"
	"openholm.com/core/events"
	"openholm.com/core/module"
	"openholm.com/core/site"

	"openholm.com/modules/seo"
)

// adminAs signs in a new user with the site role roleKey and returns a caller of the admin API.
func (e env) adminAs(t *testing.T, roleKey string) func(method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	ctx := context.Background()
	users := auth.NewStore(e.db)
	roles, err := users.ListRoles(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var role *int64
	for _, r := range roles {
		if r.Key == roleKey {
			role = &r.ID
		}
	}
	if role == nil {
		t.Fatalf("no role %q", roleKey)
	}
	u, err := users.CreateUser(ctx, roleKey+"@example.test", "Ed "+roleKey, "correct horse battery staple", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := users.SetSiteRole(ctx, u.ID, e.site.ID, role); err != nil {
		t.Fatal(err)
	}
	token, err := users.NewSession(ctx, u.ID, "test", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	return func(method, path string, body any) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest(method, fmt.Sprintf("/api/v1/sites/%d%s", e.site.ID, path), strings.NewReader(string(raw)))
		req.Host = "admin.localhost"
		req.Header.Set("X-Openholm", "1")
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(&http.Cookie{Name: "openholm_session", Value: token})
		rec := httptest.NewRecorder()
		e.app.Handler().ServeHTTP(rec, req)
		return rec
	}
}

type redirectOut struct {
	ID            int64
	From, To      string
	CreatedByName string
	CreatedAt     string
}

func redirectFrom(t *testing.T, rec *httptest.ResponseRecorder, status int) redirectOut {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("= %d %s, want %d", rec.Code, rec.Body, status)
	}
	var r redirectOut
	if err := json.Unmarshal(rec.Body.Bytes(), &r); err != nil {
		t.Fatal(err)
	}
	return r
}

// refused checks a 422 with a field error at loc whose message contains msg.
func refused(t *testing.T, rec *httptest.ResponseRecorder, loc, msg string) {
	t.Helper()
	var p struct {
		Errors []struct{ Location, Message string }
	}
	json.Unmarshal(rec.Body.Bytes(), &p)
	if rec.Code != 422 {
		t.Fatalf("= %d %s, want 422 at %s", rec.Code, rec.Body, loc)
	}
	for _, f := range p.Errors {
		if f.Location == loc && strings.Contains(f.Message, msg) {
			return
		}
	}
	t.Errorf("no error at %s containing %q in %s", loc, msg, rec.Body)
}

func moved(t *testing.T, rec *httptest.ResponseRecorder, to string) {
	t.Helper()
	if rec.Code != http.StatusMovedPermanently || rec.Header().Get("Location") != to {
		t.Errorf("= %d Location %q, want 301 %q", rec.Code, rec.Header().Get("Location"), to)
	}
}

func redirect(from, to string) map[string]string { return map[string]string{"from": from, "to": to} }

func TestRedirectQueryKept(t *testing.T) {
	e := newEnv(t, "head")
	e.page(t, "en", "about", `{"title":"About"}`)
	e.addLocale(t, "uk")
	api := e.adminAs(t, "editor")

	r := redirectFrom(t, api("POST", "/redirects", redirect(" /old-blog/?ref=x#top ", "/about")), 201)
	if r.From != "/old-blog" || r.To != "/about" || r.CreatedByName != "Ed editor" || r.CreatedAt == "" {
		t.Errorf("created = %+v", r)
	}
	moved(t, e.get("/old-blog?utm=1&b=2"), "/about?utm=1&b=2")
	moved(t, e.get("/old-blog/"), "/about")
	if rec := e.get("/old-blog/more"); rec.Code != 404 {
		t.Errorf("nested path = %d, want 404 (exact paths only)", rec.Code)
	}

	// An https target keeps its own query and gets the request's after it; a language path is matched whole.
	redirectFrom(t, api("POST", "/redirects", redirect("/uk/stare", "https://example.com/x?a=1")), 201)
	moved(t, e.get("/uk/stare?b=2"), "https://example.com/x?a=1&b=2")
	if rec := e.get("/stare"); rec.Code != 404 {
		t.Errorf("/stare in the default language = %d, want 404", rec.Code)
	}

	// List, edit, delete.
	rec := api("GET", "/redirects", nil)
	var list []redirectOut
	json.Unmarshal(rec.Body.Bytes(), &list)
	if rec.Code != 200 || len(list) != 2 || list[0].From != "/old-blog" || list[1].From != "/uk/stare" {
		t.Fatalf("list = %d %s", rec.Code, rec.Body)
	}
	upd := redirectFrom(t, api("PUT", fmt.Sprintf("/redirects/%d", r.ID), redirect("/old-blog", "/")), 200)
	if upd.To != "/" || upd.ID != r.ID {
		t.Errorf("updated = %+v", upd)
	}
	moved(t, e.get("/old-blog"), "/")
	if rec := api("DELETE", fmt.Sprintf("/redirects/%d", r.ID), nil); rec.Code != 204 {
		t.Fatalf("delete = %d %s", rec.Code, rec.Body)
	}
	if rec := e.get("/old-blog"); rec.Code != 404 {
		t.Errorf("after delete = %d, want 404", rec.Code)
	}
	if rec := api("DELETE", fmt.Sprintf("/redirects/%d", r.ID), nil); rec.Code != 404 {
		t.Errorf("delete again = %d, want 404", rec.Code)
	}

	// Duplicates, bad addresses and the permission.
	refused(t, api("POST", "/redirects", redirect("/uk/stare/", "/")), "/from", "already redirects")
	for _, to := range []string{"about", "http://example.com/x", "//evil.example/x", "https://", "/a\\b", "javascript:alert(1)"} {
		refused(t, api("POST", "/redirects", redirect("/x", to)), "/to", "")
	}
	for _, from := range []string{"x", "//x", "https://example.com/x"} {
		refused(t, api("POST", "/redirects", redirect(from, "/about")), "/from", "")
	}
	author := e.adminAs(t, "author")
	if rec := author("GET", "/redirects", nil); rec.Code != 403 {
		t.Errorf("author list = %d, want 403", rec.Code)
	}
}

func TestRedirectShadowRefused(t *testing.T) {
	e := newEnv(t, "head")
	e.page(t, "en", "home", `{"title":"Home"}`)
	e.page(t, "en", "about", `{"title":"About me"}`)
	e.addLocale(t, "uk")
	e.translate(t, "about", "uk", "pro-mene", `{"title":"Про мене"}`)
	e.translate(t, "home", "uk", "home", `{"title":"Головна"}`)
	api := e.adminAs(t, "editor")

	refused(t, api("POST", "/redirects", redirect("/about", "/")), "/from", `"About me"`)
	refused(t, api("POST", "/redirects", redirect("/about/", "/")), "/from", `"About me"`)
	refused(t, api("POST", "/redirects", redirect("/", "/about")), "/from", `"Home"`)
	refused(t, api("POST", "/redirects", redirect("/uk/pro-mene", "/")), "/from", `"Про мене"`)
	refused(t, api("POST", "/redirects", redirect("/uk/", "/")), "/from", `"Головна"`)
	// A draft address is not live: allowed.
	e.unpublish(t, "en", "about")
	redirectFrom(t, api("POST", "/redirects", redirect("/about", "/")), 201)
}

func TestRedirectLiveWins(t *testing.T) {
	e := newEnv(t, "head")
	e.page(t, "en", "home", `{"title":"Home"}`)
	e.page(t, "en", "start", `{"title":"Start"}`)
	api := e.adminAs(t, "editor")

	// Saved while /later is not live; once a page is published there, the page answers.
	redirectFrom(t, api("POST", "/redirects", redirect("/later", "/")), 201)
	moved(t, e.get("/later"), "/")
	e.page(t, "en", "later", `{"title":"Later"}`)
	if rec := e.get("/later"); rec.Code != 200 {
		t.Errorf("live page = %d %s, want 200", rec.Code, rec.Body)
	}

	// Slug history runs first: a renamed page's old address goes to the page, not to the manual redirect.
	coll := e.c.Collection("pages.page")
	en := e.entry(t, "en", "start")
	upd, err := coll.Update(context.Background(), en.ID, module.SaveInput{SiteID: e.site.ID, Slug: "begin", Version: en.Version, By: 7, Fields: en.Fields, Blocks: en.Blocks})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := coll.Publish(context.Background(), e.site.ID, en.ID, upd.Version, "", 7); err != nil {
		t.Fatal(err)
	}
	redirectFrom(t, api("POST", "/redirects", redirect("/start", "https://example.com/")), 201)
	moved(t, e.get("/start"), "/begin")
}

func TestRedirectLoopRefused(t *testing.T) {
	e := newEnv(t, "head")
	api := e.adminAs(t, "editor")
	ab := redirectFrom(t, api("POST", "/redirects", redirect("/a", "/b")), 201)

	refused(t, api("POST", "/redirects", redirect("/b", "/a")), "/to", "Loop")
	refused(t, api("POST", "/redirects", redirect("/b", "/a/?x=1")), "/to", "Loop")
	refused(t, api("POST", "/redirects", redirect("/c", "/c/")), "/to", "Loop")
	refused(t, api("POST", "/redirects", redirect("/c", "/a")), "/to", "/a already redirects to /b")
	// A redirect from /b would make /a → /b a chain of two.
	refused(t, api("POST", "/redirects", redirect("/b", "/c")), "/from", "/a redirects here")
	// Editing a redirect is checked against the others only.
	redirectFrom(t, api("PUT", fmt.Sprintf("/redirects/%d", ab.ID), redirect("/a", "/c")), 200)
	refused(t, api("PUT", fmt.Sprintf("/redirects/%d", ab.ID), redirect("/a", "/a")), "/to", "Loop")
	if rec := api("PUT", "/redirects/999", redirect("/z", "/")); rec.Code != 404 {
		t.Errorf("unknown id = %d, want 404", rec.Code)
	}
}

func TestRedirectTargetSpellingsCanonical(t *testing.T) {
	e := newEnv(t, "head")
	if err := e.app.Sites().AddHost(context.Background(), e.site.ID, "p2.localhost"); err != nil {
		t.Fatal(err)
	}
	api := e.adminAs(t, "editor")
	redirectFrom(t, api("POST", "/redirects", redirect("/b", "/c")), 201)

	// (a) an https URL on one of the site's hosts is the site path it names.
	refused(t, api("POST", "/redirects", redirect("/a", "https://p.localhost/a")), "/to", "Loop")
	refused(t, api("POST", "/redirects", redirect("/a", "https://P2.localhost:443/b?x=1")), "/to", "/b already redirects to /c")
	refused(t, api("POST", "/redirects", redirect("/c", "https://p.localhost/b")), "/to", "Loop: /b redirects back to /c")
	// (b) the default-language prefix is answered with a 301 to the path without it.
	refused(t, api("POST", "/redirects", redirect("/a", "/en/a")), "/to", "Loop")
	refused(t, api("POST", "/redirects", redirect("/a", "/en/b/")), "/to", "/b already redirects to /c")
	// (c) dot segments are refused in both addresses.
	refused(t, api("POST", "/redirects", redirect("/a", "/x/../b")), "/to", "")
	refused(t, api("POST", "/redirects", redirect("/a", "https://example.com/./x")), "/to", "")
	refused(t, api("POST", "/redirects", redirect("/x/../a", "/")), "/from", "")
	// A stored target spelled as a site URL still counts for a new redirect from its path.
	ab := redirectFrom(t, api("POST", "/redirects", redirect("/a", "https://p2.localhost/en/d")), 201)
	refused(t, api("POST", "/redirects", redirect("/d", "/e")), "/from", "/a redirects here")
	// Another site's URL is external.
	redirectFrom(t, api("PUT", fmt.Sprintf("/redirects/%d", ab.ID), redirect("/a", "https://example.com/b")), 200)
}

func TestRedirectUnreachableFromRefused(t *testing.T) {
	e := newEnv(t, "head")
	e.addLocale(t, "uk")
	e.addLocale(t, "de")
	if err := e.app.Sites().SetLocaleHidden(context.Background(), e.site.ID, "de", true); err != nil {
		t.Fatal(err)
	}
	api := e.adminAs(t, "editor")
	refused(t, api("POST", "/redirects", redirect("/en/old", "/")), "/from", "use /old")
	refused(t, api("POST", "/redirects", redirect("/en", "/x")), "/from", "Addresses under /en/")
	refused(t, api("POST", "/redirects", redirect("/de/alt", "/")), "/from", "hidden")
	for _, from := range []string{"/sitemap.xml", "/robots.txt", "/llms.txt", "/_assets/x.css", "/admin", "/admin/x", "/uk/_x", "/uk/admin"} {
		refused(t, api("POST", "/redirects", redirect(from, "/")), "/from", "belongs to the site itself")
	}
	// A shown language's address and paths that only look alike are fine.
	redirectFrom(t, api("POST", "/redirects", redirect("/uk/old", "/")), 201)
	redirectFrom(t, api("POST", "/redirects", redirect("/english", "/")), 201)
	redirectFrom(t, api("POST", "/redirects", redirect("/administration", "/")), 201)
}

func TestRedirectOtherSite(t *testing.T) {
	e := newEnv(t, "head")
	ctx := context.Background()
	other, err := e.app.Sites().Create(ctx, site.CreateInput{Name: "O", Host: "o.localhost", DefaultLocale: "en", Theme: "head"})
	if err != nil {
		t.Fatal(err)
	}
	var id int64
	err = e.db.QueryRowContext(ctx, `INSERT INTO seo_redirects (site_id, from_path, "to", created_at) VALUES (?, '/gone', '/', '2026-11-17T10:00:00Z') RETURNING id`, other.ID).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	api := e.adminAs(t, "editor")
	if rec := api("PUT", fmt.Sprintf("/redirects/%d", id), redirect("/x", "/")); rec.Code != 404 {
		t.Errorf("PUT another site's redirect = %d, want 404", rec.Code)
	}
	if rec := api("DELETE", fmt.Sprintf("/redirects/%d", id), nil); rec.Code != 404 {
		t.Errorf("DELETE another site's redirect = %d, want 404", rec.Code)
	}
	if rec := api("GET", "/redirects", nil); strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Errorf("list = %s, want none", rec.Body)
	}
	if rec := e.get("/gone"); rec.Code != 404 {
		t.Errorf("another site's redirect on this host = %d, want 404", rec.Code)
	}
	moved(t, env{app: e.app, host: "o.localhost"}.get("/gone"), "/")
}

// Redirects is in the admin menu of whoever may manage redirects (an editor by default): a screen of the module's
// admin extension, which the manifest lists with its strings.
func TestRedirectsMenuItem(t *testing.T) {
	e := newEnv(t, "head")
	rec := e.adminAs(t, "editor")("GET", "/manifest", nil)
	if rec.Code != 200 {
		t.Fatalf("manifest = %d %s", rec.Code, rec.Body)
	}
	var m struct {
		Sections []struct {
			ID    string
			Items []struct{ ID, Label, Route, Screen string }
		}
		Extensions map[string]struct {
			Entry string
			CSS   []string
		}
		Strings map[string]string
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	if ext := m.Extensions["seo"]; !strings.HasPrefix(ext.Entry, "/assets/ext/seo/assets/") || !strings.HasSuffix(ext.Entry, ".js") {
		t.Errorf("extension = %+v", ext)
	}
	if m.Strings["seo.redirects.title"] != "Redirects" {
		t.Errorf("seo.redirects.title = %q", m.Strings["seo.redirects.title"])
	}
	for _, s := range m.Sections {
		for _, it := range s.Items {
			if it.ID == "redirects" {
				if s.ID != "site.search" || it.Label != "Redirects" || it.Route != "/x/seo/redirects" || it.Screen != "redirects" {
					t.Errorf("item = %s %+v", s.ID, it)
				}
				return
			}
		}
	}
	t.Errorf("no redirects item in %+v", m.Sections)
}

// A redirect from /<code> would be taken over by the language's own address, so the language is refused.
func TestLocaleGuardRefusesARedirectAddress(t *testing.T) {
	e := newEnv(t, "head")
	ctx := context.Background()
	api := e.adminAs(t, "editor")
	redirectFrom(t, api("POST", "/redirects", redirect("/de", "/")), 201)
	err := e.app.AddLocale(ctx, e.site.ID, "de")
	if err == nil || !strings.Contains(err.Error(), "/de") || !errors.Is(err, site.ErrLocaleRefused) {
		t.Fatalf("err = %v, want a refusal naming the redirect", err)
	}
	// A deeper address keeps working under the language (its prefix is kept), so it does not clash.
	redirectFrom(t, api("POST", "/redirects", redirect("/fr/old", "/")), 201)
	if err := e.app.AddLocale(ctx, e.site.ID, "fr"); err != nil {
		t.Errorf("fr refused: %v", err)
	}
	moved(t, e.get("/fr/old"), "/")
}

// Redirects belong to Settings, so each write announces settings.changed for the group "redirects".
func TestRedirectWritesEmit(t *testing.T) {
	e := newEnv(t, "head")
	e.page(t, "en", "about", `{"title":"About"}`)
	api := e.adminAs(t, "editor")
	e.log.take()
	want := events.Event{Name: events.SettingsChanged, SiteID: e.site.ID, Group: "redirects"}
	once := func(what string) {
		t.Helper()
		if got := e.log.take(); len(got) != 1 || got[0] != want {
			t.Errorf("%s events = %+v, want exactly %+v", what, got, want)
		}
	}

	r := redirectFrom(t, api("POST", "/redirects", redirect("/old", "/about")), 201)
	once("create")
	redirectFrom(t, api("PUT", fmt.Sprintf("/redirects/%d", r.ID), redirect("/old", "/")), 200)
	once("update")
	if rec := api("DELETE", fmt.Sprintf("/redirects/%d", r.ID), nil); rec.Code != 204 {
		t.Fatalf("delete = %d %s", rec.Code, rec.Body)
	}
	once("delete")

	// Refused or missing: nothing announced.
	refused(t, api("POST", "/redirects", redirect("x", "/about")), "/from", "")
	if rec := api("DELETE", fmt.Sprintf("/redirects/%d", r.ID), nil); rec.Code != 404 {
		t.Fatalf("delete again = %d", rec.Code)
	}
	if got := e.log.take(); len(got) != 0 {
		t.Errorf("refused writes emitted %+v", got)
	}
}

// tokenAs is a caller with an access token of a new user with the site role roleKey; maySettings is its grant.
func (e env) tokenAs(t *testing.T, roleKey string, maySettings bool) func(method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	ctx := context.Background()
	users := auth.NewStore(e.db)
	roles, err := users.ListRoles(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var role *int64
	for _, r := range roles {
		if r.Key == roleKey {
			role = &r.ID
		}
	}
	if role == nil {
		t.Fatalf("no role %q", roleKey)
	}
	u, err := users.CreateUser(ctx, fmt.Sprintf("%s-token-%v@example.test", roleKey, maySettings), "Ed "+roleKey, "correct horse battery staple", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := users.SetSiteRole(ctx, u.ID, e.site.ID, role); err != nil {
		t.Fatal(err)
	}
	_, secret, err := users.CreateAccessToken(ctx, auth.NewAccessToken{UserID: u.ID, Name: "agent", AllSites: true, MaySettings: maySettings})
	if err != nil {
		t.Fatal(err)
	}
	return func(method, path string, body any) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest(method, fmt.Sprintf("/api/v1/sites/%d%s", e.site.ID, path), strings.NewReader(string(raw)))
		req.Host = "admin.localhost"
		req.Header.Set("X-Openholm", "1")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+secret)
		rec := httptest.NewRecorder()
		e.app.Handler().ServeHTTP(rec, req)
		return rec
	}
}

// tokenDetail checks a 403 token_forbidden with the exact message.
func tokenDetail(t *testing.T, rec *httptest.ResponseRecorder, op, detail string) {
	t.Helper()
	var p struct{ Code, Detail string }
	json.Unmarshal(rec.Body.Bytes(), &p)
	if rec.Code != 403 || p.Code != "token_forbidden" || p.Detail != detail {
		t.Errorf("%s = %d %s, want 403 token_forbidden %q", op, rec.Code, rec.Body, detail)
	}
}

func TestRedirectsTokenClasses(t *testing.T) {
	const noGrant = "this token may not change settings"
	const never = "API tokens cannot call this operation"
	e := newEnv(t, "head")
	e.page(t, "en", "about", `{"title":"About"}`)
	editor := e.adminAs(t, "editor")
	r := redirectFrom(t, editor("POST", "/redirects", redirect("/seed", "/about")), 201)
	one := fmt.Sprintf("/redirects/%d", r.ID)
	plain := e.tokenAs(t, "editor", false)
	granted := e.tokenAs(t, "editor", true)

	// Without the grant the three settings operations are refused; with it they run.
	tokenDetail(t, plain("GET", "/redirects", nil), "redirects-list", noGrant)
	tokenDetail(t, plain("POST", "/redirects", redirect("/old", "/about")), "redirects-create", noGrant)
	tokenDetail(t, plain("PUT", one, redirect("/seed", "/")), "redirects-put", noGrant)
	if rec := granted("GET", "/redirects", nil); rec.Code != 200 {
		t.Errorf("redirects-list with the grant = %d %s", rec.Code, rec.Body)
	}
	c := redirectFrom(t, granted("POST", "/redirects", redirect("/old", "/about")), 201)
	redirectFrom(t, granted("PUT", fmt.Sprintf("/redirects/%d", c.ID), redirect("/old", "/")), 200)

	// Removing one stays with a person, grant or not.
	tokenDetail(t, plain("DELETE", one, nil), "redirects-delete without the grant", never)
	tokenDetail(t, granted("DELETE", one, nil), "redirects-delete with the grant", never)
	if rec := editor("GET", "/redirects", nil); !strings.Contains(rec.Body.String(), "/seed") {
		t.Errorf("redirect removed by a token: %s", rec.Body)
	}
}

// prefixedEnv is a site whose every language, the default one too, sits behind its prefix: en and uk.
func prefixedEnv(t *testing.T) env {
	t.Helper()
	e := newEnv(t, "head")
	e.addLocale(t, "uk")
	if err := e.app.Sites().SetURLMode(context.Background(), e.site.ID, site.URLPrefixed); err != nil {
		t.Fatal(err)
	}
	s, err := e.app.Sites().ByID(context.Background(), e.site.ID)
	if err != nil {
		t.Fatal(err)
	}
	e.site = s
	return e
}

func TestRedirectPrefixedUnprefixedFrom(t *testing.T) {
	e := prefixedEnv(t)
	api := e.adminAs(t, "editor")
	redirectFrom(t, api("POST", "/redirects", redirect("/old-page", "/en/new")), 201)
	redirectFrom(t, api("POST", "/redirects", redirect("/services.html", "/en/new")), 201)

	moved(t, e.get("/old-page"), "/en/new")
	moved(t, e.get("/old-page?utm=1"), "/en/new?utm=1")
	moved(t, e.get("/services.html"), "/en/new")
	// The row is the unprefixed address only: the prefixed one is no such page.
	if rec := e.get("/en/old-page"); rec.Code != 404 {
		t.Errorf("/en/old-page = %d, want 404", rec.Code)
	}
}

// A row over an unprefixed address wins against the generic 302 even when the page is live at its prefixed address.
func TestRedirectPrefixedRowBeatsPrefixRedirect(t *testing.T) {
	e := prefixedEnv(t)
	e.page(t, "en", "about", `{"title":"About"}`)
	api := e.adminAs(t, "editor")
	redirectFrom(t, api("POST", "/redirects", redirect("/about", "/en/new")), 201)
	moved(t, e.get("/about"), "/en/new")
	if rec := e.get("/en/about"); rec.Code != 200 {
		t.Errorf("/en/about = %d, want 200", rec.Code)
	}
}

func TestRedirectPrefixedDefaultFrom(t *testing.T) {
	e := prefixedEnv(t)
	api := e.adminAs(t, "editor")
	redirectFrom(t, api("POST", "/redirects", redirect("/en/old", "/en/new")), 201)
	redirectFrom(t, api("POST", "/redirects", redirect("/uk/stare", "/uk/new")), 201)
	moved(t, e.get("/en/old"), "/en/new")
	moved(t, e.get("/en/old/?a=1"), "/en/new?a=1")
	moved(t, e.get("/uk/stare"), "/uk/new")
}

func TestRedirectCheckPrefixed(t *testing.T) {
	e := prefixedEnv(t)
	e.addLocale(t, "de")
	if err := e.app.Sites().SetLocaleHidden(context.Background(), e.site.ID, "de", true); err != nil {
		t.Fatal(err)
	}
	e.page(t, "en", "about", `{"title":"About"}`)
	api := e.adminAs(t, "editor")

	redirectFrom(t, api("POST", "/redirects", redirect("/en/old", "/en/new")), 201)
	// /about is no live address on a prefixed site: only /en/about is.
	redirectFrom(t, api("POST", "/redirects", redirect("/about", "/en/new2")), 201)
	refused(t, api("POST", "/redirects", redirect("/en/about", "/en/elsewhere")), "/from", `"About"`)
	// The default prefix is not stripped from a target: /en/x is its own address.
	refused(t, api("POST", "/redirects", redirect("/en/x", "/en/x")), "/to", "Loop")
	redirectFrom(t, api("POST", "/redirects", redirect("/x", "/en/y")), 201)
	refused(t, api("POST", "/redirects", redirect("/en/y", "/x")), "/to", "Loop: /x redirects back to /en/y")
	refused(t, api("POST", "/redirects", redirect("/de/x", "/en/new")), "/from", "hidden")
	refused(t, api("POST", "/redirects", redirect("/sitemap.xml", "/en/new")), "/from", "belongs to the site itself")
	refused(t, api("POST", "/redirects", redirect("/en/_x", "/en/new")), "/from", "belongs to the site itself")
}

func TestRedirectGoAPI(t *testing.T) {
	e := newEnv(t, "head")
	e.page(t, "en", "about", `{"title":"About"}`)
	api := e.adminAs(t, "editor")
	ctx := context.Background()
	m := e.seo
	e.log.take()
	want := events.Event{Name: events.SettingsChanged, SiteID: e.site.ID, Group: "redirects"}
	once := func(what string) {
		t.Helper()
		if got := e.log.take(); len(got) != 1 || got[0] != want {
			t.Errorf("%s events = %+v, want exactly %+v", what, got, want)
		}
	}
	listed := func() []redirectOut {
		t.Helper()
		rec := api("GET", "/redirects", nil)
		var list []redirectOut
		if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || rec.Code != 200 {
			t.Fatalf("list = %d %s", rec.Code, rec.Body)
		}
		return list
	}

	// Add, then read back through the API; the path is normalised as the API does.
	id, err := m.AddRedirect(ctx, e.site, " /old/?x=1 ", "/about", 0)
	if err != nil || id == 0 {
		t.Fatalf("AddRedirect = %d, %v", id, err)
	}
	once("add")
	if list := listed(); len(list) != 1 || list[0].ID != id || list[0].From != "/old" || list[0].To != "/about" || list[0].CreatedByName != "" {
		t.Errorf("list = %+v", list)
	}
	moved(t, e.get("/old"), "/about")

	// The checks of the API: a live page, a duplicate and a bad address are a ValidationError and announce nothing.
	for _, c := range []struct{ name, from, to string }{{"live page", "/about", "/"}, {"duplicate", "/old", "/"}, {"bad from", "x", "/"}, {"bad to", "/y", "http://example.com"}} {
		var v module.ValidationError
		if _, err := m.AddRedirect(ctx, e.site, c.from, c.to, 0); !errors.As(err, &v) || len(v.Errors) == 0 {
			t.Errorf("Add %s err = %v, want a ValidationError", c.name, err)
		}
		if err := m.CheckRedirect(ctx, e.site, 0, c.from, c.to); !errors.As(err, &v) {
			t.Errorf("Check %s err = %v, want a ValidationError", c.name, err)
		}
	}
	if got := e.log.take(); len(got) != 0 {
		t.Errorf("refused adds emitted %+v", got)
	}
	// A check never writes; an existing redirect passes the check for its own id.
	if err := m.CheckRedirect(ctx, e.site, 0, "/fresh", "/about"); err != nil {
		t.Errorf("Check ok = %v", err)
	}
	if err := m.CheckRedirect(ctx, e.site, id, "/old", "/"); err != nil {
		t.Errorf("Check own id = %v", err)
	}
	if got := e.log.take(); len(listed()) != 1 || len(got) != 0 {
		t.Errorf("a check wrote: events %+v", got)
	}

	// The creator is stored when given.
	// The editor signed in above is the first user of the database.
	id2, err := m.AddRedirect(ctx, e.site, "/other", "/about", 1)
	if err != nil {
		t.Fatal(err)
	}
	once("add by")
	if list := listed(); len(list) != 2 || list[0].From != "/old" || list[1].ID != id2 || list[1].CreatedByName != "Ed editor" {
		t.Errorf("list = %+v", list)
	}

	// Update changes the target; a refused update changes nothing.
	if err := m.UpdateRedirect(ctx, e.site, id, "/old", "/"); err != nil {
		t.Fatal(err)
	}
	once("update")
	moved(t, e.get("/old"), "/")
	if from, to, ok, err := m.RedirectTarget(ctx, e.site.ID, id); err != nil || !ok || from != "/old" || to != "/" {
		t.Errorf("RedirectTarget = %q, %q, %v, %v; want /old, /, true", from, to, ok, err)
	}
	if _, _, ok, err := m.RedirectTarget(ctx, e.site.ID, 9999); err != nil || ok {
		t.Errorf("RedirectTarget of a missing redirect = %v, %v; want not ok", ok, err)
	}
	var v module.ValidationError
	if err := m.UpdateRedirect(ctx, e.site, id, "/about", "/"); !errors.As(err, &v) {
		t.Errorf("Update to a live page err = %v, want a ValidationError", err)
	}
	if err := m.UpdateRedirect(ctx, e.site, 9999, "/z", "/"); !errors.Is(err, seo.ErrRedirectNotFound) {
		t.Errorf("Update missing err = %v, want ErrRedirectNotFound", err)
	}
	if got := e.log.take(); len(got) != 0 {
		t.Errorf("refused updates emitted %+v", got)
	}

	// Delete twice: the second finds nothing and announces nothing. Another site's redirect is not reachable.
	if err := m.DeleteRedirect(ctx, e.site.ID, id); err != nil {
		t.Fatal(err)
	}
	once("delete")
	if err := m.DeleteRedirect(ctx, e.site.ID, id); !errors.Is(err, seo.ErrRedirectNotFound) {
		t.Errorf("delete again err = %v, want ErrRedirectNotFound", err)
	}
	if err := m.DeleteRedirect(ctx, e.site.ID+1, id2); !errors.Is(err, seo.ErrRedirectNotFound) {
		t.Errorf("delete on another site err = %v, want ErrRedirectNotFound", err)
	}
	if got := e.log.take(); len(got) != 0 {
		t.Errorf("failed deletes emitted %+v", got)
	}
	if rec := e.get("/old"); rec.Code != 404 {
		t.Errorf("after delete = %d, want 404", rec.Code)
	}
}
