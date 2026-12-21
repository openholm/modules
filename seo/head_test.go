package seo_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"openholm.com/core/module"
	"openholm.com/core/site"
	"openholm.com/modules/seo"
)

// headData serves /head-data: a page whose head data is built from the query (og type, feed paths) the way a
// module sets seo.Page.Feeds and seo.Page.OGType.
type headData struct{}

func (headData) Info() module.Info { return module.Info{Name: "headdata", Version: "0.1.0"} }
func (headData) Register(r module.Registrar) error {
	rd := r.Renderer()
	r.PublicRoute(http.MethodGet, "/head-data", func(w http.ResponseWriter, req *http.Request) {
		s, _ := site.FromContext(req.Context())
		p := seo.Page{Site: s, Locale: s.DefaultLocale, Path: "/head-data", Fields: json.RawMessage(`{}`), Title: "Head data"}
		q := req.URL.Query()
		p.OGType = q.Get("og")
		for _, f := range q["feed"] {
			title, url, _ := strings.Cut(f, "|")
			p.Feeds = append(p.Feeds, seo.Feed{Title: title, URL: url})
		}
		h := seo.NewHead(p)
		if q.Get("node") != "" {
			h.Nodes = []map[string]any{{"@type": "CreativeWork", "@id": h.Canonical + "#project", "name": "Case"}}
		}
		rd.Render(w, req, http.StatusOK, "headdata", headProvider{h})
	})
	return nil
}

type headProvider struct{ H seo.Head }

func (p headProvider) SEOHead() *seo.Head { return &p.H }

func TestHeadFeeds(t *testing.T) {
	e := newEnv(t, "head", headData{})

	none := body(t, e.get("/head-data"))
	wantNotIn(t, none, "application/rss+xml")

	one := body(t, e.get("/head-data?feed=Blog%7Chttp://p.localhost/blog/rss.xml"))
	if n := strings.Count(one, `rel="alternate" type="application/rss+xml"`); n != 1 {
		t.Errorf("rss links = %d, want 1:\n%s", n, one)
	}
	wantIn(t, one, `<link rel="alternate" type="application/rss+xml" title="Blog" href="http://p.localhost/blog/rss.xml">`)

	// A path is made absolute on the site's primary host; the title is escaped.
	rel := body(t, e.get("/head-data?feed=A+%22B%22%7C/uk/blog/rss.xml&feed=Second%7Chttp://p.localhost/x.xml"))
	wantIn(t, rel, `title="A &#34;B&#34;" href="http://p.localhost/uk/blog/rss.xml">`, `title="Second" href="http://p.localhost/x.xml">`)
	if n := strings.Count(rel, `type="application/rss+xml"`); n != 2 {
		t.Errorf("rss links = %d, want 2", n)
	}
}

func TestHeadOGType(t *testing.T) {
	e := newEnv(t, "head", headData{})
	wantIn(t, body(t, e.get("/head-data")), `<meta property="og:type" content="website">`)
	got := body(t, e.get("/head-data?og=article"))
	wantIn(t, got, `<meta property="og:type" content="article">`)
	wantNotIn(t, got, `content="website"`)
	// Pages of the pages module keep "website".
	e.page(t, "en", "about", `{"title":"About"}`)
	wantIn(t, body(t, e.get("/about")), `<meta property="og:type" content="website">`)
}
