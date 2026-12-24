package seo_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"openholm.com/core/auth"
	"openholm.com/core/module"
	"openholm.com/core/site"
	"openholm.com/modules/seo"
)

// file stores a w×h file row of the site (PNG, or SVG) and returns its pid; variant URLs need no bytes.
func (e env) file(t *testing.T, pid, mime string, w, h int) string {
	t.Helper()
	kind := "image"
	if mime == "image/svg+xml" {
		kind = "svg"
	}
	if _, err := e.db.ExecContext(context.Background(), `INSERT INTO core_media (pid, site_id, kind, mime, name, size, sha256, storage_key,
		width, height, created_at, updated_at) VALUES (?, ?, ?, ?, 'f', 1, ?, 'k', ?, ?, '2026-11-18T00:00:00Z', '2026-11-18T00:00:00Z')`,
		pid, e.site.ID, kind, mime, "sha-"+pid, w, h); err != nil {
		t.Fatal(err)
	}
	return pid
}

func mval(pid, alt string) string { return fmt.Sprintf(`{"id":%q,"alt":%q}`, pid, alt) }

// social is the og:image URL pattern of pid through the social preset.
func social(pid string) string {
	return `http://p\.localhost/_media/` + pid + `/v/social/1200\.[0-9a-f]+\.jpeg`
}

func wantMatch(t *testing.T, s string, patterns ...string) {
	t.Helper()
	for _, p := range patterns {
		if !regexp.MustCompile(p).MatchString(s) {
			t.Errorf("want /%s/ in:\n%s", p, s)
		}
	}
}

// og:image is the page's social image, else its cover, else the site's default; an SVG passes to the next one.
func TestOGImageFallbacks(t *testing.T) {
	e := newEnv(t, "head")
	own := e.file(t, "0a0a0a0a0a0a", "image/png", 2400, 1260)
	cover := e.file(t, "0b0b0b0b0b0b", "image/png", 1600, 1000)
	def := e.file(t, "0c0c0c0c0c0c", "image/png", 1300, 700)
	svg := e.file(t, "0d0d0d0d0d0d", "image/svg+xml", 64, 64)
	e.page(t, "en", "own", `{"title":"Own","cover":`+mval(cover, "Cover")+`,"seo":{"image":`+mval(own, "Social")+`}}`)
	e.page(t, "en", "cov", `{"title":"Cov","cover":`+mval(cover, "Cover")+`}`)
	e.page(t, "en", "none", `{"title":"None"}`)
	e.page(t, "en", "svg", `{"title":"Svg","seo":{"image":`+mval(svg, "Vector")+`}}`)

	tags := func(pid, alt string) []string {
		return []string{`<meta property="og:image" content="` + social(pid) + `">`,
			`<meta property="og:image:width" content="1200">\n<meta property="og:image:height" content="630">\n` +
				`<meta property="og:image:alt" content="` + alt + `">`}
	}
	wantMatch(t, body(t, e.get("/own")), tags(own, "Social")...)
	wantMatch(t, body(t, e.get("/cov")), tags(cover, "Cover")...)
	// No image anywhere: no og:image.
	for _, p := range []string{"/none", "/svg"} {
		wantNotIn(t, body(t, e.get(p)), "og:image")
	}
	e.setting(t, "seo", `{"defaultImage":`+mval(def, "Default")+`}`)
	wantMatch(t, body(t, e.get("/none")), tags(def, "Default")...)
	wantMatch(t, body(t, e.get("/svg")), tags(def, "Default")...)
	wantMatch(t, body(t, e.get("/cov")), tags(cover, "Cover")...)

	// The default social image is a use of the file: it is indexed (and so cannot be deleted).
	var n int
	if err := e.db.QueryRow(`SELECT count(*) FROM core_media_uses u JOIN core_media m ON m.id = u.media_id
		WHERE m.pid = ? AND u.owner = 'setting' AND u.path = '/settings/seo/defaultImage'`, def).Scan(&n); err != nil || n != 1 {
		t.Errorf("default social image uses = %d (%v), want 1", n, err)
	}
}

func TestTwitterLargeCard(t *testing.T) {
	e := newEnv(t, "head")
	cover := e.file(t, "0b0b0b0b0b0b", "image/png", 1600, 1000)
	e.page(t, "en", "cov", `{"title":"Cov","cover":`+mval(cover, "A <cover>")+`}`)
	e.page(t, "en", "plain", `{"title":"Plain"}`)
	wantMatch(t, body(t, e.get("/cov")), `<meta name="twitter:card" content="summary_large_image">`,
		`<meta name="twitter:image" content="`+social(cover)+`">\n<meta name="twitter:image:alt" content="A &lt;cover&gt;">`)
	page := body(t, e.get("/plain"))
	wantIn(t, page, `<meta name="twitter:card" content="summary">`)
	wantNotIn(t, page, "twitter:image")
}

// graph is the @graph of the page's JSON-LD.
func graph(t *testing.T, page string) []map[string]any {
	t.Helper()
	m := regexp.MustCompile(`(?s)<script type="application/ld\+json">(.*?)</script>`).FindStringSubmatch(page)
	if m == nil {
		t.Fatalf("no JSON-LD:\n%s", page)
	}
	var ld struct {
		Graph []map[string]any `json:"@graph"`
	}
	if err := json.Unmarshal([]byte(m[1]), &ld); err != nil {
		t.Fatal(err)
	}
	return ld.Graph
}

// pubOf is the JSON-LD publisher in g: the WebSite's publisher, or the top-level node its {@id} names (an
// organization's publisher is a node of its own).
func pubOf(g []map[string]any) map[string]any {
	var pub map[string]any
	for _, n := range g {
		if n["@type"] == "WebSite" {
			pub, _ = n["publisher"].(map[string]any)
		}
	}
	if id, ok := pub["@id"].(string); ok && len(pub) == 1 {
		for _, n := range g {
			if n["@id"] == id && n["@type"] != "WebSite" {
				return n
			}
		}
	}
	return pub
}

func TestJSONLDImageAndLogo(t *testing.T) {
	e := newEnv(t, "head")
	cover := e.file(t, "0b0b0b0b0b0b", "image/png", 1600, 1000)
	logo := e.file(t, "0e0e0e0e0e0e", "image/png", 600, 600)
	e.page(t, "en", "cov", `{"title":"Cov","cover":`+mval(cover, "Cover")+`}`)
	e.setting(t, "general", `{"name":"P","logo":`+mval(logo, "Logo")+`}`)
	check := func(wantLogo bool) {
		t.Helper()
		g := graph(t, body(t, e.get("/cov")))
		for _, n := range g {
			switch n["@type"] {
			case "WebPage":
				img, _ := n["image"].(map[string]any)
				url, _ := img["url"].(string)
				if img["@type"] != "ImageObject" || !regexp.MustCompile(`^`+social(cover)+`$`).MatchString(url) ||
					img["width"] != float64(1200) || img["height"] != float64(630) {
					t.Errorf("WebPage.image = %v", img)
				}
			case "WebSite":
				pub := pubOf(g)
				lg, has := pub["logo"].(map[string]any)
				if has != wantLogo {
					t.Errorf("publisher %v: logo present = %v, want %v", pub["@type"], has, wantLogo)
				}
				url, _ := lg["url"].(string)
				if wantLogo && (lg["@type"] != "ImageObject" ||
					!regexp.MustCompile(`^http://p\.localhost/_media/`+logo+`/v/icon-512/512\.[0-9a-f]+\.png$`).MatchString(url) ||
					lg["width"] != float64(512) || lg["height"] != float64(512)) {
					t.Errorf("publisher.logo = %v", lg)
				}
			}
		}
	}
	check(false) // the default publisher is a person: no logo
	e.setting(t, "seo", `{"publisher":"organization"}`)
	check(true)
	// No cover, no logo: neither key.
	e.setting(t, "general", `{"name":"P"}`)
	e.page(t, "en", "bare", `{"title":"Bare"}`)
	wantNotIn(t, body(t, e.get("/bare")), `"image"`, `"logo"`)
}

// The default social image must be a file of the site: another site's is refused like any settings value.
func TestDefaultImageForeignPidRefused(t *testing.T) {
	e := newEnv(t, "head")
	ctx := context.Background()
	other, err := e.app.Sites().Create(ctx, site.CreateInput{Name: "O", Host: "o.localhost", DefaultLocale: "en", Theme: "head"})
	if err != nil {
		t.Fatal(err)
	}
	own := e.file(t, "0a0a0a0a0a0a", "image/png", 1200, 630)
	if _, err := e.db.Exec(`INSERT INTO core_media (pid, site_id, kind, mime, name, size, sha256, storage_key, width, height, created_at, updated_at)
		VALUES ('0f0f0f0f0f0f', ?, 'image', 'image/png', 'f', 1, 'sha-o', 'k', 1200, 630, '2026-11-18T00:00:00Z', '2026-11-18T00:00:00Z')`, other.ID); err != nil {
		t.Fatal(err)
	}
	users := auth.NewStore(e.db)
	u, err := users.CreateUser(ctx, "owner@example.test", "Owner", "correct horse battery staple", true)
	if err != nil {
		t.Fatal(err)
	}
	token, err := users.NewSession(ctx, u.ID, "test", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	put := func(pid string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPut, fmt.Sprintf("/api/v1/sites/%d/settings/seo", e.site.ID),
			strings.NewReader(`{"publisher":"person","titlePattern":"{page} — {site}","visible":false,"defaultImage":`+mval(pid, "Default")+`}`))
		req.Host = "admin.localhost"
		req.Header.Set("X-Openholm", "1")
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(&http.Cookie{Name: "openholm_session", Value: token})
		rec := httptest.NewRecorder()
		e.app.Handler().ServeHTTP(rec, req)
		return rec
	}
	if rec := put("0f0f0f0f0f0f"); rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "/defaultImage/id") {
		t.Errorf("foreign pid = %d %s, want 422 at /defaultImage/id", rec.Code, rec.Body)
	}
	if rec := put(own); rec.Code != http.StatusOK {
		t.Errorf("own pid = %d %s", rec.Code, rec.Body)
	}
}

// An image on the public media host is used as is; one of the core is on the site's primary host.
func TestHeadImageAbsolute(t *testing.T) {
	const origin = "https://p.example"
	for in, want := range map[string]string{
		"https://media.example/openholm/1/v/a.webp": "https://media.example/openholm/1/v/a.webp",
		"http://localhost:8333/openholm/1/v/a.webp": "http://localhost:8333/openholm/1/v/a.webp",
		"/_media/0a0a0a0a0a0a/v/social/a.webp":      origin + "/_media/0a0a0a0a0a0a/v/social/a.webp",
	} {
		h := seo.NewHead(seo.Page{
			Site: site.Site{Name: "P", Host: "p.example", PrimaryHost: "p.example", DefaultLocale: "en"}, Locale: "en", Path: "/about",
			Media: func(v any) *module.MediaRef {
				if v == nil {
					return nil
				}
				return &module.MediaRef{MediaInfo: module.MediaInfo{Kind: "image", URL: in, Width: 1200, Height: 630}}
			},
			Setting: func(string) any { return "0a0a0a0a0a0a" },
		})
		if h.Image == nil || h.Image.URL != want || h.Logo == nil || h.Logo.URL != want {
			t.Errorf("%s: image %+v, logo %+v, want %s", in, h.Image, h.Logo, want)
		}
	}
}
