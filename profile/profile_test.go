package profile_test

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
	"openholm.com/modules/pages"
	"openholm.com/modules/profile"
	"openholm.com/modules/seo"
)

type env struct {
	app  *app.App
	db   *bun.DB
	c    *content.Module
	site site.Site
	pub  func(context.Context, events.Event)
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

// newEnv builds a real app with blocks, content, pages, seo and profile, migrated, with one site "P" on the head theme.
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
	parts := []module.Module{b, c, pages.New(c), seo.New(c), profile.New(), dbCapture{&db, &pub}}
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
	return env{app: a, db: db, c: c, site: s, pub: pub}
}

func (e env) get(path string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Host = "p.localhost"
	rec := httptest.NewRecorder()
	e.app.Handler().ServeHTTP(rec, req)
	return rec
}

// page stores a published en page.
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

// translate publishes the en page slug in locale at the same slug.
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

// setting saves the value of a settings group of the site.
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

// file stores a w×h file row of the site (kind image or video) and returns its pid; variant URLs need no bytes.
func (e env) file(t *testing.T, pid, kind string, w, h int) string {
	t.Helper()
	mime := "image/png"
	if kind == "video" {
		mime = "video/mp4"
	}
	if _, err := e.db.ExecContext(context.Background(), `INSERT INTO core_media (pid, site_id, kind, mime, name, size, sha256, storage_key,
		width, height, created_at, updated_at) VALUES (?, ?, ?, ?, 'f', 1, ?, 'k', ?, ?, '2026-11-18T00:00:00Z', '2026-11-18T00:00:00Z')`,
		pid, e.site.ID, kind, mime, "sha-"+pid, w, h); err != nil {
		t.Fatal(err)
	}
	return pid
}

func mval(pid, alt string) string { return fmt.Sprintf(`{"id":%q,"alt":%q}`, pid, alt) }

// publisher is the JSON-LD publisher of the page at path.
func (e env) publisher(t *testing.T, path string) map[string]any {
	t.Helper()
	rec := e.get(path)
	if rec.Code != 200 {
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
	for _, n := range ld.Graph {
		if n["@type"] == "WebSite" {
			pub, _ := n["publisher"].(map[string]any)
			// An organization's publisher is a node of its own; the WebSite holds its @id.
			if id, ok := pub["@id"].(string); ok && len(pub) == 1 {
				for _, o := range ld.Graph {
					if o["@id"] == id && o["@type"] != "WebSite" {
						return o
					}
				}
			}
			return pub
		}
	}
	t.Fatal("no WebSite in the JSON-LD")
	return nil
}

// ownKeys are the publisher keys of the profile module.
var ownKeys = []string{"jobTitle", "image", "knowsAbout", "address"}

func wantNone(t *testing.T, pub map[string]any) {
	t.Helper()
	for _, k := range ownKeys {
		if _, has := pub[k]; has {
			t.Errorf("unwanted %q in the publisher: %v", k, pub)
		}
	}
}

func keys(m map[string]any) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

// With no profile settings the publisher is the seo module's own: no empty keys.
func TestProfileEmpty(t *testing.T) {
	e := newEnv(t)
	e.page(t, "about", `{"title":"About"}`)
	pub := e.publisher(t, "/about")
	if len(pub) != 4 || pub["@type"] != "Person" || pub["@id"] != "http://p.localhost/#publisher" || pub["name"] != "P" || pub["url"] != "http://p.localhost/" {
		t.Errorf("publisher = %v (keys %v)", pub, keys(pub))
	}
	wantNone(t, pub)

	// Saved but blank values add nothing either.
	e.setting(t, "profile", `{"jobTitle":{"en":"  "},"knowsAbout":[" ",""],"country":""}`)
	if pub := e.publisher(t, "/about"); len(pub) != 4 {
		t.Errorf("publisher with blank settings = %v", pub)
	}
	e.setting(t, "contact", `{"profiles":[{"label":"GitHub","url":"https://github.com/someone"}]}`)
	if pub := e.publisher(t, "/about"); len(pub) != 5 || pub["sameAs"] == nil {
		t.Errorf("publisher with profiles = %v", pub)
	}
}

func TestProfileFields(t *testing.T) {
	e := newEnv(t)
	photo := e.file(t, "0a0a0a0a0a0a", "image", 1200, 1500)
	e.page(t, "about", `{"title":"About"}`)
	e.translate(t, "about", "uk")
	e.setting(t, "profile", `{"jobTitle":{"en":"Senior Software Engineer","uk":"Senior інженер-програміст"},
		"photo":`+mval(photo, "Portrait")+`,"knowsAbout":["Go","Payments"],"country":"UA"}`)

	pub := e.publisher(t, "/about")
	if pub["jobTitle"] != "Senior Software Engineer" {
		t.Errorf("jobTitle = %v", pub["jobTitle"])
	}
	img, _ := pub["image"].(map[string]any)
	url, _ := img["url"].(string)
	if !regexp.MustCompile(`^http://p\.localhost/_media/`+photo+`/v/profile/600\.[0-9a-f]+\.jpeg$`).MatchString(url) ||
		img["@type"] != "ImageObject" || img["width"] != 600.0 || img["height"] != 600.0 {
		t.Errorf("image = %v", img)
	}
	if got, _ := json.Marshal(pub["knowsAbout"]); string(got) != `["Go","Payments"]` {
		t.Errorf("knowsAbout = %s", got)
	}
	if got, _ := json.Marshal(pub["address"]); string(got) != `{"@type":"PostalAddress","addressCountry":"UA"}` {
		t.Errorf("address = %s", got)
	}
	if pub["@type"] != "Person" || pub["name"] != "P" || pub["@id"] != "http://p.localhost/#publisher" {
		t.Errorf("seo keys = %v", pub)
	}
	if uk := e.publisher(t, "/uk/about"); uk["jobTitle"] != "Senior інженер-програміст" {
		t.Errorf("uk jobTitle = %v", uk["jobTitle"])
	}
}

func TestProfileJobTitleFallback(t *testing.T) {
	e := newEnv(t)
	e.page(t, "about", `{"title":"About"}`)
	e.translate(t, "about", "uk")
	e.setting(t, "profile", `{"jobTitle":{"en":"Baker"}}`)
	if uk := e.publisher(t, "/uk/about"); uk["jobTitle"] != "Baker" {
		t.Errorf("uk jobTitle = %v, want the default language's", uk["jobTitle"])
	}
	e.setting(t, "profile", `{"jobTitle":{}}`)
	wantNone(t, e.publisher(t, "/uk/about"))
	wantNone(t, e.publisher(t, "/about"))
}

func TestProfileOrganization(t *testing.T) {
	e := newEnv(t)
	photo := e.file(t, "0a0a0a0a0a0a", "image", 1200, 1500)
	e.page(t, "about", `{"title":"About"}`)
	e.setting(t, "seo", `{"publisher":"organization"}`)
	e.setting(t, "profile", `{"jobTitle":{"en":"Baker"},"photo":`+mval(photo, "P")+`,"knowsAbout":["Cakes"],"country":"UA"}`)
	pub := e.publisher(t, "/about")
	if pub["@type"] != "Organization" {
		t.Errorf("publisher = %v", pub)
	}
	wantNone(t, pub)
}

func TestProfileModuleOff(t *testing.T) {
	e := newEnv(t)
	photo := e.file(t, "0a0a0a0a0a0a", "image", 1200, 1500)
	e.page(t, "about", `{"title":"About"}`)
	e.setting(t, "profile", `{"jobTitle":{"en":"Baker"},"photo":`+mval(photo, "P")+`,"knowsAbout":["Cakes"],"country":"UA"}`)
	if err := e.app.Sites().SetModule(context.Background(), e.site.ID, "profile", false, 0); err != nil {
		t.Fatal(err)
	}
	pub := e.publisher(t, "/about")
	wantNone(t, pub)
	if pub["@id"] != "http://p.localhost/#publisher" {
		t.Errorf("publisher = %v", pub)
	}
}

// A photo that is trashed or is not a picture adds no image; the page renders and the other fields stay.
func TestProfilePhotoGone(t *testing.T) {
	e := newEnv(t)
	gone := e.file(t, "0a0a0a0a0a0a", "image", 1200, 1500)
	video := e.file(t, "0b0b0b0b0b0b", "video", 1280, 720)
	e.page(t, "about", `{"title":"About"}`)
	if _, err := e.db.Exec(`UPDATE core_media SET trashed_at = '2026-12-05T10:00:00Z' WHERE pid = ?`, gone); err != nil {
		t.Fatal(err)
	}
	for _, pid := range []string{gone, video} {
		e.setting(t, "profile", `{"jobTitle":{"en":"Baker"},"photo":`+mval(pid, "P")+`}`)
		pub := e.publisher(t, "/about") // status 200 is checked by publisher
		if _, has := pub["image"]; has || pub["jobTitle"] != "Baker" {
			t.Errorf("photo %s: publisher = %v", pid, pub)
		}
	}
}

func TestProfilePhotoIsUse(t *testing.T) {
	e := newEnv(t)
	photo := e.file(t, "0a0a0a0a0a0a", "image", 1200, 1500)
	e.setting(t, "profile", `{"photo":`+mval(photo, "P")+`}`)
	var n int
	if err := e.db.QueryRow(`SELECT count(*) FROM core_media_uses u JOIN core_media m ON m.id = u.media_id
		WHERE m.pid = ? AND u.owner = 'setting' AND u.path = '/settings/profile/photo'`, photo).Scan(&n); err != nil || n != 1 {
		t.Errorf("photo uses = %d (%v), want 1", n, err)
	}
}

func TestProfileSchema(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	users := auth.NewStore(e.db)
	u, err := users.CreateUser(ctx, "owner@example.test", "Owner", "correct horse battery staple", true)
	if err != nil {
		t.Fatal(err)
	}
	token, err := users.NewSession(ctx, u.ID, "test", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	put := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPut, fmt.Sprintf("/api/v1/sites/%d/settings/profile", e.site.ID), strings.NewReader(body))
		req.Host = "admin.localhost"
		req.Header.Set("X-Openholm", "1")
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(&http.Cookie{Name: "openholm_session", Value: token})
		rec := httptest.NewRecorder()
		e.app.Handler().ServeHTTP(rec, req)
		return rec
	}
	skills := func(n int) string {
		return `["` + strings.Join(strings.Fields(strings.Repeat("x ", n)), `","`) + `"]`
	}
	for name, body := range map[string]string{
		"empty":    `{}`,
		"full":     `{"jobTitle":{"en":"Baker"},"knowsAbout":["Go"],"country":"UA"}`,
		"no land":  `{"country":""}`,
		"50 items": `{"knowsAbout":` + skills(50) + `}`,
	} {
		if rec := put(body); rec.Code != http.StatusOK {
			t.Errorf("%s = %d %s, want 200", name, rec.Code, rec.Body)
		}
	}
	for name, body := range map[string]string{
		"lower-case country": `{"country":"ua"}`,
		"three letters":      `{"country":"UKR"}`,
		"51 items":           `{"knowsAbout":` + skills(51) + `}`,
		"long item":          `{"knowsAbout":["` + strings.Repeat("x", 61) + `"]}`,
		"long job title":     `{"jobTitle":{"en":"` + strings.Repeat("x", 121) + `"}}`,
		"unknown property":   `{"bio":"x"}`,
	} {
		if rec := put(body); rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s = %d %s, want 422", name, rec.Code, rec.Body)
		}
	}
}
