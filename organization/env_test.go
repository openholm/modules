package organization_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/uptrace/bun"

	"openholm.com/core/app"
	"openholm.com/core/auth"
	"openholm.com/core/config"
	"openholm.com/core/events"
	"openholm.com/core/module"
	"openholm.com/core/site"
	"openholm.com/core/themekit"
	"openholm.com/modules/blocks"
	"openholm.com/modules/content"
	"openholm.com/modules/organization"
	"openholm.com/modules/pages"
	"openholm.com/modules/seo"
)

type env struct {
	app  *app.App
	db   *bun.DB
	c    *content.Module
	site site.Site
	pub  func(context.Context, events.Event)
	// token is the session of an owner, for the admin API.
	token string
}

// dbCapture hands the app's database and event bus to the test.
type dbCapture struct {
	db  **bun.DB
	pub *func(context.Context, events.Event)
}

func (dbCapture) Info() module.Info { return module.Info{Name: "dbcapture", Version: "0.1.0"} }
func (d dbCapture) Register(r module.Registrar) error {
	*d.db, *d.pub = r.DB(), r.Publish
	return nil
}

// newEnv builds a real app with blocks, content, pages, seo and organization, migrated, with one site "P" (host
// p.localhost, default language en) on the head theme.
func newEnv(t *testing.T) env {
	t.Helper()
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	ctx := context.Background()
	b := blocks.New()
	c := content.New(b)
	var db *bun.DB
	var pub func(context.Context, events.Event)
	cfg := config.Config{Addr: "127.0.0.1:0", DataDir: t.TempDir(), AdminHost: "admin.localhost"}
	parts := []module.Module{b, c, pages.New(c), seo.New(c), organization.New(c), dbCapture{&db, &pub}}
	dirs, err := os.ReadDir("testdata/themes")
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range dirs {
		if d.IsDir() {
			parts = append(parts, themekit.Dir(filepath.Join("testdata/themes", d.Name())))
		}
	}
	a, err := app.New(ctx, cfg, parts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	if err := a.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	s, err := a.Sites().Create(ctx, site.CreateInput{Name: "P", Host: "p.localhost", DefaultLocale: "en", Theme: "head"})
	if err != nil {
		t.Fatal(err)
	}
	users := auth.NewStore(db)
	u, err := users.CreateUser(ctx, "owner@example.test", "Owner", "correct horse battery staple", true)
	if err != nil {
		t.Fatal(err)
	}
	token, err := users.NewSession(ctx, u.ID, "test", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	return env{app: a, db: db, c: c, site: s, pub: pub, token: token}
}

func (e env) get(path string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Host = "p.localhost"
	rec := httptest.NewRecorder()
	e.app.Handler().ServeHTTP(rec, req)
	return rec
}

// page stores a published en page; blocks is the JSON of its blocks list ("" for none).
func (e env) page(t *testing.T, slug, fields string) {
	t.Helper()
	en, err := e.c.Put(context.Background(), content.PutInput{
		SiteID: e.site.ID, Type: "pages.page", Locale: "en", Slug: slug, Status: "published", Fields: json.RawMessage(fields),
	})
	if err != nil {
		t.Fatal(err)
	}
	e.pub(context.Background(), events.Event{Name: events.ContentPublished, SiteID: e.site.ID, Type: en.Type, Doc: en.DocID, Locale: en.Locale})
}

// translate publishes the en page slug in locale at the same slug, adding the language to the site.
func (e env) translate(t *testing.T, slug, locale string) {
	t.Helper()
	ctx := context.Background()
	if err := e.app.AddLocale(ctx, e.site.ID, locale); err != nil {
		t.Fatal(err)
	}
	e.pub(ctx, events.Event{Name: events.SiteChanged, SiteID: e.site.ID})
	coll := e.c.Collection("pages.page")
	list, err := coll.List(ctx, e.site.ID, "en")
	if err != nil {
		t.Fatal(err)
	}
	for _, en := range list {
		if en.Slug != slug {
			continue
		}
		tr, err := coll.Translate(ctx, e.site.ID, en.ID, locale, "copy", 7)
		if err != nil {
			t.Fatal(err)
		}
		pubd, err := coll.Publish(ctx, e.site.ID, tr.ID, tr.Version, "", 7)
		if err != nil {
			t.Fatal(err)
		}
		e.pub(ctx, events.Event{Name: events.ContentPublished, SiteID: e.site.ID, Type: "pages.page", Doc: pubd.DocID, Locale: pubd.Locale})
		return
	}
	t.Fatalf("no en page %q", slug)
}

// setting saves the value of a settings group of the site, bypassing its checks.
func (e env) setting(t *testing.T, grp, value string) {
	t.Helper()
	_, err := e.db.ExecContext(context.Background(),
		`INSERT INTO core_settings (site_id, grp, value, updated_at) VALUES (?, ?, ?, '2026-11-17T10:00:00Z')
		 ON CONFLICT (site_id, grp) DO UPDATE SET value = excluded.value`, e.site.ID, grp, value)
	if err != nil {
		t.Fatal(err)
	}
	e.pub(context.Background(), events.Event{Name: events.SettingsChanged, SiteID: e.site.ID, Group: grp})
}

// putSettings saves a settings group through the admin API as an owner, with every check.
func (e env) putSettings(t *testing.T, grp, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPut, fmt.Sprintf("/api/v1/sites/%d/settings/%s", e.site.ID, grp), strings.NewReader(body))
	req.Host = "admin.localhost"
	req.Header.Set("X-Openholm", "1")
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(&http.Cookie{Name: "openholm_session", Value: e.token})
	rec := httptest.NewRecorder()
	e.app.Handler().ServeHTTP(rec, req)
	return rec
}

// graph is the @graph of the JSON-LD of the page at path.
func (e env) graph(t *testing.T, path string) []map[string]any {
	t.Helper()
	rec := e.get(path)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s = %d:\n%s", path, rec.Code, rec.Body)
	}
	m := regexp.MustCompile(`(?s)<script type="application/ld\+json">(.*?)</script>`).FindStringSubmatch(rec.Body.String())
	if m == nil {
		t.Fatalf("no JSON-LD:\n%s", rec.Body)
	}
	var ld struct {
		Graph []map[string]any `json:"@graph"`
	}
	if err := json.Unmarshal([]byte(m[1]), &ld); err != nil {
		t.Fatal(err)
	}
	return ld.Graph
}

// fullValue is a valid organization value with two locations, hours and exceptions.
const fullValue = `{"type":"Restaurant","legalName":"Demo LLC","description":{"en":"Food"},"taxID":"12345678","vatID":"",
	"priceRange":"$$","phones":[{"number":"+380 44 000 00 00","label":{"en":"Office"}}],"email":"","areaServed":{},
	"locations":[
	 {"key":"main","name":{"en":"Main"},"type":"","street":{"en":"1 Main St"},"city":{"en":"Kyiv"},"region":{},
	  "postalCode":"01001","country":"UA","lat":50.45,"lng":30.52,"mapUrl":"https://maps.example/x","phones":[],"email":"",
	  "hours":[{"days":["mo","tu","we","th","fr"],"opens":"09:00","closes":"13:00"},{"days":["mo","tu","we","th","fr"],"opens":"14:00","closes":"18:00"}],
	  "exceptions":[{"from":"2027-01-01","to":"","closed":true,"opens":"","closes":"","note":{"en":"New Year"}}]},
	 {"key":"bar","name":{"en":"Bar"},"type":"BarOrPub","street":{"en":"2 Side St"},"city":{"en":"Lviv"},"postalCode":"","country":"UA",
	  "hours":[{"days":["fr","sa"],"opens":"20:00","closes":"02:00"}],"exceptions":[]}]}`

func TestSchemaCompiles(t *testing.T) {
	e := newEnv(t)
	if rec := e.putSettings(t, "organization", `{}`); rec.Code != http.StatusOK {
		t.Errorf("empty = %d %s", rec.Code, rec.Body)
	}
	if rec := e.putSettings(t, "organization", fullValue); rec.Code != http.StatusOK {
		t.Errorf("full = %d %s", rec.Code, rec.Body)
	}
	for name, body := range map[string]string{
		"bad key":     `{"locations":[{"key":"Main St"}]}`,
		"bad time":    `{"locations":[{"key":"a","hours":[{"days":["mo"],"opens":"9:00","closes":"18:00"}]}]}`,
		"bad day":     `{"locations":[{"key":"a","hours":[{"days":["xx"],"opens":"09:00","closes":"18:00"}]}]}`,
		"bad date":    `{"locations":[{"key":"a","exceptions":[{"from":"01.01.2027","closed":true}]}]}`,
		"bad phone":   `{"phones":[{"number":"call me"}]}`,
		"bad type":    `{"type":"Spaceport"}`,
		"dup keys":    `{"locations":[{"key":"a"},{"key":"a"}]}`,
		"21 location": `{"locations":[` + strings.TrimSuffix(strings.Repeat(`{"key":"a"},`, 21), ",") + `]}`,
	} {
		if rec := e.putSettings(t, "organization", body); rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s = %d %s, want 422", name, rec.Code, rec.Body)
		}
	}
}
