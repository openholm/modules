package releases

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"openholm.com/core/events"
	"openholm.com/core/site"
	"openholm.com/modules/blocks"
	"openholm.com/modules/content"
)

const (
	nimbusSources = `[{"key":"app","repo":"acme/nimbus-app"},{"key":"extension","repo":"acme/nimbus-extension"}]`
	nimbusLatest  = "https://github.com/acme/nimbus-app/releases/latest"
	nimbusDL      = "https://github.com/acme/nimbus-app/releases/download/v0.1.0/"
	extRepo      = "acme/nimbus-extension"
	extLatest    = "https://github.com/acme/nimbus-extension/releases/latest"
)

// nimbusDownload is the nimbus download block: three systems, Linux with a format choice. The release of
// testdata/stable.json has the .dmg (12.3 MB), the .rpm and SHA256SUMS only.
const nimbusDownload = `{"source":"app","title":"Download Nimbus",
 "panels":[
  {"os":"macos","label":"macOS","requirements":"Apple Silicon",
   "formats":[{"label":".dmg","pattern":"Nimbus_{v}_aarch64.dmg"}],
   "checksums":{"label":"SHA256SUMS","pattern":"SHA256SUMS"},"signature":{"label":"Signature","pattern":"SHA256SUMS.asc"},
   "commands":[{"label":"Homebrew","text":"brew install --cask acme/tap/nimbus"}]},
  {"os":"windows","label":"Windows","requirements":"64-bit",
   "formats":[{"label":".exe","pattern":"Nimbus_{v}_x64-setup.exe"}],
   "checksums":{"label":"SHA256SUMS","pattern":"SHA256SUMS"},"note":"Command-line install: coming soon"},
  {"os":"linux","label":"Linux","requirements":"x86_64",
   "formats":[{"label":"AppImage","hint":"any distribution","pattern":"Nimbus_{v}_amd64.AppImage"},
     {"label":".deb","hint":"Debian, Ubuntu","pattern":"Nimbus_{v}_amd64.deb"},
     {"label":".rpm","hint":"Fedora","pattern":"Nimbus-{v}-*.x86_64.rpm"}],
   "checksums":{"label":"SHA256SUMS","pattern":"SHA256SUMS"},
   "commands":[{"label":"Fedora","text":"sudo dnf install nimbus"}],"steps":[{"text":"Make it executable"}]}],
 "links":[{"label":"All releases","href":"https://github.com/acme/nimbus-app/releases"},{"label":"Browser extension","href":"/extension"}]}`

// oneDownload is a one-panel download block, like tonic's.
const oneDownload = `{"source":"app","panels":[{"os":"macos","label":"macOS","requirements":"Apple Silicon",
 "formats":[{"label":".dmg","pattern":"Nimbus_{v}_aarch64.dmg"}],
 "commands":[{"label":"Homebrew","text":"brew install --cask acme/tap/nimbus"}],
 "note":"Signed and notarized.","steps":[{"text":"Open the file"},{"text":"Drag it to Applications"}]}]}`

// extensionBlock is the nimbus extension-install block.
const extensionBlock = `{"source":"extension","name":"Nimbus browser extension","description":"Fills passwords from Nimbus.",
 "stores":[
  {"family":"chromium","label":"Chrome Web Store","url":"https://chromewebstore.google.com/detail/bomiboipfgkkpdpdgpnanimjkilabddb",
   "id":"bomiboipfgkkpdpdgpnanimjkilabddb","browsers":"Chrome, Edge, Brave, Vivaldi, Opera","steps":[{"text":"Pair it in Nimbus"}]},
  {"family":"firefox","label":"Firefox Add-ons","url":"https://addons.mozilla.org/firefox/addon/nimbus-password-manager/",
   "id":"nimbus-password-manager@site.test","minVersion":"Firefox 140","browsers":"Firefox"}],
 "zip":{"label":"Install from a zip instead","pattern":"nimbus-{v}-chrome.zip","steps":[{"text":"Unzip it"}]},
 "verify":{"command":"shasum -a 256 -c SHA256SUMS --ignore-missing"},
 "checksums":{"pattern":"SHA256SUMS"},"signature":{"pattern":"SHA256SUMS.asc"},
 "links":[{"label":"Source","href":"https://github.com/acme/nimbus-extension"}]}`

// extensionRelease is a release of the extension with the chrome zip, the sums and their signature.
func extensionRelease() string {
	dl := "https://github.com/acme/nimbus-extension/releases/download/v0.3.0/"
	return `{"tag_name":"v0.3.0","draft":false,"prerelease":false,"published_at":"2026-11-21T08:00:00Z","assets":[
	 {"name":"nimbus-0.3.0-chrome.zip","size":524288,"browser_download_url":"` + dl + `nimbus-0.3.0-chrome.zip"},
	 {"name":"SHA256SUMS","size":300,"browser_download_url":"` + dl + `SHA256SUMS"},
	 {"name":"SHA256SUMS.asc","size":800,"browser_download_url":"` + dl + `SHA256SUMS.asc"}]}`
}

func block(typ, data string) blocks.Block {
	return blocks.Block{Type: typ, Data: json.RawMessage(data)}
}

// page publishes the site's page slug in locale with the blocks and announces it, as the admin API does.
func (e env) page(t *testing.T, s site.Site, locale, slug string, bs ...blocks.Block) {
	t.Helper()
	en, err := e.c.Put(context.Background(), content.PutInput{SiteID: s.ID, Type: "pages.page", Locale: locale, Slug: slug,
		Status: "published", Fields: json.RawMessage(`{"title":"Nimbus"}`), Blocks: bs})
	if err != nil {
		t.Fatal(err)
	}
	e.m.r.Publish(context.Background(), events.Event{Name: events.ContentPublished, SiteID: s.ID, Type: en.Type, Doc: en.DocID, Locale: en.Locale})
}

// nimbusSite is a site with the nimbus sources; withData fetches the fixtures first.
func (e env) nimbusSite(t *testing.T, withData bool) site.Site {
	t.Helper()
	s := e.site(t, "nimbus.localhost", nimbusSources)
	if withData {
		e.gh.set(nimbus, 200, fixture(t, "stable.json"))
		e.gh.set(extRepo, 200, extensionRelease())
		e.refreshAll(t)
	}
	return s
}

func wantIn(t *testing.T, s string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(s, w) {
			t.Errorf("want %q in:\n%s", w, s)
		}
	}
}

func wantNotIn(t *testing.T, s string, bad ...string) {
	t.Helper()
	for _, b := range bad {
		if strings.Contains(s, b) {
			t.Errorf("unwanted %q in:\n%s", b, s)
		}
	}
}

var (
	hrefRe = regexp.MustCompile(`href="([^"]*)"`)
	idRe   = regexp.MustCompile(` id="([^"]*)"`)
)

// buttons are the download buttons of body: the href (or "" for a plain one) and label of each.
func buttons(body string) [][2]string {
	re := regexp.MustCompile(`<(?:a|span) class="download-button"(?: href="([^"]*)")?[^>]*><span data-download-label>([^<]*)</span>`)
	var out [][2]string
	for _, m := range re.FindAllStringSubmatch(body, -1) {
		out = append(out, [2]string{m[1], m[2]})
	}
	return out
}

// uniqueIDs fails when an id is repeated in body.
func uniqueIDs(t *testing.T, body string) {
	t.Helper()
	seen := map[string]bool{}
	for _, m := range idRe.FindAllStringSubmatch(body, -1) {
		if seen[m[1]] {
			t.Errorf("id %q repeated", m[1])
		}
		seen[m[1]] = true
	}
}

func TestDownloadOnePanelHasNoTabs(t *testing.T) {
	e := newPageEnv(t)
	s := e.nimbusSite(t, true)
	e.page(t, s, "en", "home", block("download", oneDownload))
	body := e.get(t, s.Host, "/").Body.String()
	wantIn(t, body, `data-download`, `data-os="macos"`, "Apple Silicon", "brew install --cask acme/tap/nimbus",
		"Signed and notarized.", "<li>Open the file</li>", "<li>Drag it to Applications</li>", `data-copy="`)
	wantNotIn(t, body, `role="tablist"`, `role="tab"`, `role="tabpanel"`, `data-your`, `data-format`)
	if b := buttons(body); len(b) != 1 || b[0] != [2]string{nimbusDL + "Nimbus_0.1.0_aarch64.dmg", "Download v0.1.0"} {
		t.Errorf("buttons = %q", b)
	}
	uniqueIDs(t, body)
}

func TestDownloadThreePanelsTablist(t *testing.T) {
	e := newPageEnv(t)
	s := e.nimbusSite(t, true)
	e.page(t, s, "en", "home", block("download", nimbusDownload))
	body := e.get(t, s.Host, "/").Body.String()
	wantIn(t, body, `role="tablist"`, `data-download`)
	wantNotIn(t, body, `role="tabpanel"`)
	tabs := regexp.MustCompile(`<button type="button" role="tab"[^>]*>`).FindAllString(body, -1)
	if len(tabs) != 3 {
		t.Fatalf("%d tabs:\n%s", len(tabs), body)
	}
	for i, tab := range tabs {
		sel := `aria-selected="false"`
		if i == 0 {
			sel = `aria-selected="true"` // the first system is shown before (and without) the script
		}
		if !strings.Contains(tab, sel) {
			t.Errorf("tab %d: want %s in %s", i, sel, tab)
		}
		ctl := regexp.MustCompile(`aria-controls="([^"]+)"`).FindStringSubmatch(tab)
		if ctl == nil {
			t.Fatalf("tab %d has no aria-controls: %s", i, tab)
		}
		// The panel it controls is in the page and plain: not hidden, no tabpanel role, tabindex or label (the script
		// adds them when it builds the tabs), so without the script all panels are stacked.
		panel := regexp.MustCompile(`<section [^>]*id="` + regexp.QuoteMeta(ctl[1]) + `"[^>]*>`).FindString(body)
		if panel == "" || strings.Contains(panel, "role=") || strings.Contains(panel, "tabindex") ||
			strings.Contains(panel, "aria-labelledby") || strings.Contains(panel, "hidden") {
			t.Errorf("tab %d controls %q: panel %q", i, ctl[1], panel)
		}
	}
	for _, os := range []string{"macos", "windows", "linux"} {
		wantIn(t, body, `role="tab" class="download-tab"`, `data-os="`+os+`"`)
	}
	if n := strings.Count(body, "data-your"); n != 3 {
		t.Errorf("%d chip slots, want 3", n)
	}
	uniqueIDs(t, body)
}

func TestDownloadFormatHrefAndSize(t *testing.T) {
	e := newPageEnv(t)
	s := e.nimbusSite(t, true)
	e.page(t, s, "en", "home", block("download", nimbusDownload))
	body := e.get(t, s.Host, "/").Body.String()
	b := buttons(body)
	if len(b) != 3 || b[0] != [2]string{nimbusDL + "Nimbus_0.1.0_aarch64.dmg", "Download v0.1.0"} {
		t.Fatalf("buttons = %q", b)
	}
	wantIn(t, body, `<span class="download-size" data-download-size>12.3 MB</span>`,
		`href="`+nimbusDL+`SHA256SUMS">SHA256SUMS</a>`,
		// The .rpm choice carries its own address, label and size for the script.
		`data-href="`+nimbusDL+`Nimbus-0.1.0-1.x86_64.rpm" data-label="Download v0.1.0 · .rpm" data-size="9.0 MB"`)
	// SHA256SUMS.asc is not in the release: no signature link.
	wantNotIn(t, body, ">Signature</a>")
}

func TestDownloadFallbackNoData(t *testing.T) {
	e := newPageEnv(t)
	s := e.nimbusSite(t, false)
	e.page(t, s, "en", "home", block("download", nimbusDownload))
	rec := e.get(t, s.Host, "/")
	body := rec.Body.String()
	b := buttons(body)
	if len(b) != 3 {
		t.Fatalf("buttons = %q", b)
	}
	for _, x := range b {
		if x != [2]string{nimbusLatest, "Download"} {
			t.Errorf("button %q, want %s Download", x, nimbusLatest)
		}
	}
	for _, m := range hrefRe.FindAllStringSubmatch(body, -1) {
		if strings.Contains(m[1], "/releases/download/") {
			t.Errorf("a link to a file without data: %s", m[1])
		}
	}
	wantNotIn(t, body, "MB", "Download v", ">SHA256SUMS</a>", ">Signature</a>")
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control %q: a page without data must not be kept", cc)
	}

	// A source key the site does not have: no address to offer, the button is plain text.
	e.page(t, s, "en", "other", block("download", strings.Replace(oneDownload, `"source":"app"`, `"source":"nope"`, 1)))
	body = e.get(t, s.Host, "/other").Body.String()
	if b := buttons(body); len(b) != 1 || b[0] != [2]string{"", "Download"} {
		t.Errorf("unknown source: buttons = %q", b)
	}
	wantNotIn(t, body, "github.com")
}

func TestDownloadFallbackMissingAsset(t *testing.T) {
	e := newPageEnv(t)
	s := e.nimbusSite(t, true)
	e.page(t, s, "en", "home", block("download", nimbusDownload))
	body := e.get(t, s.Host, "/").Body.String()
	want := [][2]string{
		{nimbusDL + "Nimbus_0.1.0_aarch64.dmg", "Download v0.1.0"}, // found
		{nimbusLatest, "Download"},                                // no .exe in the release
		{nimbusLatest, "Download"},                                // no AppImage (the Linux default)
	}
	if b := buttons(body); len(b) != 3 || b[0] != want[0] || b[1] != want[1] || b[2] != want[2] {
		t.Errorf("buttons = %q, want %q", b, want)
	}
	// Within Linux: the missing .deb falls back, the .rpm is a file.
	wantIn(t, body,
		`data-href="`+nimbusLatest+`" data-label="Download" data-size=""`,
		`data-href="`+nimbusDL+`Nimbus-0.1.0-1.x86_64.rpm" data-label="Download v0.1.0 · .rpm" data-size="9.0 MB"`)
	// Without the script, the other formats are plain links.
	wantIn(t, body, `<a href="`+nimbusDL+`Nimbus-0.1.0-1.x86_64.rpm">.rpm</a>`, `<a href="`+nimbusLatest+`">.deb</a>`)
	// A panel none of whose files is in the release shows no checksums; one with a file found (Linux: .rpm) does.
	for os, want := range map[string]bool{"macos": true, "windows": false, "linux": true} {
		panel := regexp.MustCompile(`(?s)<section [^>]*data-os="` + os + `".*?</section>`).FindString(body)
		if has := strings.Contains(panel, ">SHA256SUMS</a>"); has != want {
			t.Errorf("%s panel: checksums link %v, want %v", os, has, want)
		}
	}
}

func TestDownloadUkStrings(t *testing.T) {
	e := newPageEnv(t)
	s := e.nimbusSite(t, true)
	if err := e.app.AddLocale(context.Background(), s.ID, "uk"); err != nil {
		t.Fatal(err)
	}
	e.m.r.Publish(context.Background(), events.Event{Name: events.SiteChanged, SiteID: s.ID})
	e.page(t, s, "uk", "home", block("download", nimbusDownload))
	body := e.get(t, s.Host, "/uk/").Body.String()
	wantIn(t, body, "Завантажити v0.1.0", "Ваша система", "Копіювати", "Скопійовано", "12,3 МБ", "Формат")
	wantNotIn(t, body, "Your system", ">Copy<", "12.3 MB")
}

// jsonLD is the JSON-LD printed in body, decoded; nil when there is none.
func jsonLD(t *testing.T, body string) map[string]any {
	t.Helper()
	m := regexp.MustCompile(`<script type="application/ld\+json">(.*?)</script>`).FindStringSubmatch(body)
	if m == nil {
		return nil
	}
	var v map[string]any
	if err := json.Unmarshal([]byte(m[1]), &v); err != nil {
		t.Fatalf("JSON-LD %s: %v", m[1], err)
	}
	return v
}

func TestExtensionJSONLD(t *testing.T) {
	e := newPageEnv(t)
	s := e.nimbusSite(t, true)
	withApp := strings.Replace(extensionBlock, `"source":"extension",`,
		`"source":"extension","appName":"Nimbus Password Manager","appURL":"https://nimbus.site.test/",`, 1)
	e.page(t, s, "en", "home", block("extension-install", withApp))
	ld := jsonLD(t, e.get(t, s.Host, "/").Body.String())
	if ld == nil {
		t.Fatal("no JSON-LD")
	}
	for k, want := range map[string]string{
		"@context": "https://schema.org", "@type": "SoftwareApplication", "name": "Nimbus browser extension",
		"description": "Fills passwords from Nimbus.", "applicationCategory": "BrowserApplication",
		"operatingSystem": "Chrome, Edge, Brave, Vivaldi, Opera, Firefox", "softwareVersion": "0.3.0",
	} {
		if ld[k] != want {
			t.Errorf("%s = %v, want %q", k, ld[k], want)
		}
	}
	urls, _ := ld["installUrl"].([]any)
	if len(urls) != 2 || urls[0] != "https://chromewebstore.google.com/detail/bomiboipfgkkpdpdgpnanimjkilabddb" ||
		urls[1] != "https://addons.mozilla.org/firefox/addon/nimbus-password-manager/" {
		t.Errorf("installUrl = %v", ld["installUrl"])
	}
	if o, _ := ld["offers"].(map[string]any); o["@type"] != "Offer" || o["price"] != "0" {
		t.Errorf("offers = %v", ld["offers"])
	}
	if p, _ := ld["isPartOf"].(map[string]any); p["@type"] != "SoftwareApplication" || p["name"] != "Nimbus Password Manager" ||
		p["url"] != "https://nimbus.site.test/" {
		t.Errorf("isPartOf = %v", ld["isPartOf"])
	}

	// Without data: no version; without appName, the product is the site.
	e2 := newPageEnv(t)
	s2 := e2.nimbusSite(t, false)
	e2.page(t, s2, "en", "home", block("extension-install", extensionBlock))
	ld = jsonLD(t, e2.get(t, s2.Host, "/").Body.String())
	if ld == nil {
		t.Fatal("no JSON-LD without data")
	}
	if _, ok := ld["softwareVersion"]; ok {
		t.Errorf("softwareVersion without data: %v", ld["softwareVersion"])
	}
	if p, _ := ld["isPartOf"].(map[string]any); p["name"] != s2.Name || p["url"] != nil {
		t.Errorf("isPartOf without appName = %v, want the site name %q", ld["isPartOf"], s2.Name)
	}
}

func TestExtensionWithData(t *testing.T) {
	e := newPageEnv(t)
	s := e.nimbusSite(t, true)
	e.page(t, s, "en", "home", block("extension-install", extensionBlock))
	body := e.get(t, s.Host, "/").Body.String()
	dl := "https://github.com/acme/nimbus-extension/releases/download/v0.3.0/"
	wantIn(t, body, `data-extension`, `data-store="chromium"`, `data-store="firefox"`, "Your browser",
		"Version 0.3.0, published 2026-11-21", `href="https://github.com/acme/nimbus-extension/releases/tag/v0.3.0">Release notes</a>`,
		"bomiboipfgkkpdpdgpnanimjkilabddb", "Requires Firefox 140 or newer", "<summary>Install from a zip instead</summary>",
		`href="`+dl+`nimbus-0.3.0-chrome.zip"`, "Download v0.3.0", "0.5 MB",
		"shasum -a 256 -c SHA256SUMS --ignore-missing", `href="`+dl+`SHA256SUMS">SHA256SUMS</a>`, `href="`+dl+`SHA256SUMS.asc">Signature</a>`)
	wantNotIn(t, body, "Open the releases page")
	uniqueIDs(t, body)
}

func TestExtensionFallback(t *testing.T) {
	e := newPageEnv(t)
	s := e.nimbusSite(t, false)
	e.page(t, s, "en", "home", block("extension-install", extensionBlock))
	rec := e.get(t, s.Host, "/")
	body := rec.Body.String()
	wantIn(t, body, `<a class="download-button" href="`+extLatest+`" data-download-button><span data-download-label>Open the releases page</span></a>`,
		`data-store="chromium"`, `data-store="firefox"`, "shasum -a 256 -c SHA256SUMS --ignore-missing")
	wantNotIn(t, body, "/releases/download/", ">SHA256SUMS</a>", ">Signature</a>", "Version ", "MB")
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control %q", cc)
	}
}

func TestScriptTagOnce(t *testing.T) {
	e := newPageEnv(t)
	s := e.nimbusSite(t, true)
	e.page(t, s, "en", "home", block("download", nimbusDownload), block("download", oneDownload), block("extension-install", extensionBlock))
	for range 2 { // the stored page too
		body := e.get(t, s.Host, "/").Body.String()
		tags := regexp.MustCompile(`<script src="(/_m/releases/releases\.[0-9a-f]{10}\.js)" defer></script>`).FindAllStringSubmatch(body, -1)
		if len(tags) != 1 {
			t.Fatalf("%d script tags, want 1:\n%s", len(tags), body)
		}
		uniqueIDs(t, body)
		js := e.get(t, s.Host, tags[0][1])
		if ct := js.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/javascript") || !strings.Contains(js.Body.String(), "openholmCopy") ||
			!strings.Contains(js.Body.String(), "data-ready") {
			t.Errorf("script: %s %.80q", ct, js.Body.String())
		}
		// The copy contract: a failed copy shows its state on the button too, as a successful one does.
		if !strings.Contains(js.Body.String(), "flash(btn, failed, 'failed')") {
			t.Error("script: a failed copy does not set data-copy-state=failed")
		}
	}
	// Another page (another request) gets its own tag.
	e.page(t, s, "en", "extension", block("extension-install", extensionBlock))
	if n := strings.Count(e.get(t, s.Host, "/extension").Body.String(), `<script src="/_m/releases/`); n != 1 {
		t.Errorf("second page: %d script tags", n)
	}
}

func TestDownloadSchema(t *testing.T) {
	b := blocks.New()
	m := New(b)
	if err := m.defineBlocks(b); err != nil {
		t.Fatal(err)
	}
	seven := strings.TrimSuffix(strings.Repeat(`{"os":"macos","label":"m","formats":[{"label":"x","pattern":"x"}]},`, 7), ",")
	for name, data := range map[string]string{
		"no source":   `{"panels":[{"os":"macos","label":"m","formats":[{"label":"x","pattern":"x"}]}]}`,
		"no panels":   `{"source":"app","panels":[]}`,
		"bad os":      `{"source":"app","panels":[{"os":"beos","label":"m","formats":[{"label":"x","pattern":"x"}]}]}`,
		"no formats":  `{"source":"app","panels":[{"os":"macos","label":"m","formats":[]}]}`,
		"7 panels":    `{"source":"app","panels":[` + seven + `]}`,
		"http link":   `{"source":"app","panels":[{"os":"macos","label":"m","formats":[{"label":"x","pattern":"x"}]}],"links":[{"label":"a","href":"http://x"}]}`,
		"extra field": `{"source":"app","color":"red","panels":[{"os":"macos","label":"m","formats":[{"label":"x","pattern":"x"}]}]}`,
		"count text":  `{"source":"app","showDownloads":"yes","panels":[{"os":"macos","label":"m","formats":[{"label":"x","pattern":"x"}]}]}`,
	} {
		if errs := b.Check(block("download", data)); len(errs) == 0 {
			t.Errorf("download %s: accepted", name)
		}
	}
	for name, data := range map[string]string{
		"no stores":  `{"source":"extension","name":"X","stores":[]}`,
		"bad family": `{"source":"extension","name":"X","stores":[{"family":"safari","label":"S"}]}`,
		"no name":    `{"source":"extension","stores":[{"family":"firefox","label":"S"}]}`,
		"http url":   `{"source":"extension","name":"X","stores":[{"family":"firefox","label":"S","url":"http://x"}]}`,
	} {
		if errs := b.Check(block("extension-install", data)); len(errs) == 0 {
			t.Errorf("extension-install %s: accepted", name)
		}
	}
	for typ, data := range map[string]string{"download": nimbusDownload, "extension-install": extensionBlock, "download ": counting(oneDownload)} {
		if errs := b.Check(block(strings.TrimSpace(typ), data)); len(errs) != 0 {
			t.Errorf("valid %s: %v", typ, errs)
		}
	}
	var schema struct {
		Properties map[string]struct {
			Type    string `json:"type"`
			Default any    `json:"default"`
		} `json:"properties"`
	}
	if err := json.Unmarshal([]byte(downloadSchema), &schema); err != nil {
		t.Fatal(err)
	}
	if p := schema.Properties["showDownloads"]; p.Type != "boolean" || p.Default != false {
		t.Errorf("showDownloads = %+v, want a boolean defaulting to false", p)
	}
}

// The script is served at its hashed address only.
func TestDownloadScriptRoute(t *testing.T) {
	e := newPageEnv(t)
	s := e.nimbusSite(t, false)
	req := httptest.NewRequest(http.MethodGet, "/_m/releases/releases.0000000000.js", nil)
	req.Host = s.Host
	rec := httptest.NewRecorder()
	e.app.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("old hash: %d", rec.Code)
	}
}

func TestDownloadPanelTitleFallback(t *testing.T) {
	e := newPageEnv(t)
	s := e.nimbusSite(t, true)
	data := strings.Replace(nimbusDownload, `{"os":"macos","label":"macOS",`, `{"os":"macos","label":"macOS","title":"Nimbus for macOS",`, 1)
	e.page(t, s, "en", "home", block("download", data))
	body := e.get(t, s.Host, "/").Body.String()
	// The heading is the title when set, else the label; the tab always shows the label.
	wantIn(t, body, `<h3 class="download-panel-title">Nimbus for macOS</h3>`, `<h3 class="download-panel-title">Windows</h3>`,
		`data-os="macos">macOS<span`)
	wantNotIn(t, body, `<h3 class="download-panel-title">macOS</h3>`, "data-ready")
}

func TestDownloadPanelLinks(t *testing.T) {
	e := newPageEnv(t)
	s := e.nimbusSite(t, true)
	data := strings.Replace(nimbusDownload, `"commands":[{"label":"Homebrew"`,
		`"links":[{"label":"Homebrew tap","href":"https://github.com/acme/homebrew-tap"},{"label":"Extension","href":"/extension"}],"commands":[{"label":"Homebrew"`, 1)
	e.page(t, s, "en", "home", block("download", data))
	body := e.get(t, s.Host, "/").Body.String()
	panel := regexp.MustCompile(`(?s)<section [^>]*data-os="macos".*?</section>`).FindString(body)
	wantIn(t, panel, `<ul class="download-panel-links"><li><a href="https://github.com/acme/homebrew-tap">Homebrew tap</a></li><li><a href="/extension">Extension</a></li></ul>`)
	if n := strings.Count(body, "download-panel-links"); n != 1 {
		t.Errorf("%d panel link lists, want 1 (the macOS panel only)", n)
	}

	b := blocks.New()
	if err := New(b).defineBlocks(b); err != nil {
		t.Fatal(err)
	}
	five := strings.TrimSuffix(strings.Repeat(`{"label":"a","href":"/a"},`, 5), ",")
	for name, links := range map[string]string{
		"http":     `[{"label":"a","href":"http://x"}]`,
		"no label": `[{"href":"/a"}]`,
		"5 links":  `[` + five + `]`,
	} {
		bad := `{"source":"app","panels":[{"os":"macos","label":"m","formats":[{"label":"x","pattern":"x"}],"links":` + links + `}]}`
		if errs := b.Check(block("download", bad)); len(errs) == 0 {
			t.Errorf("panel links %s: accepted", name)
		}
	}
	if errs := b.Check(block("download", data)); len(errs) != 0 {
		t.Errorf("valid panel links: %v", errs)
	}
}

func TestExtensionZipMissing(t *testing.T) {
	e := newPageEnv(t)
	s := e.site(t, "nimbus.localhost", nimbusSources)
	// A release with its sums and signature but without the chrome zip.
	e.gh.set(extRepo, 200, strings.Replace(extensionRelease(), "nimbus-0.3.0-chrome.zip", "nimbus-0.3.0-edge.zip", 2))
	e.refreshAll(t)
	e.page(t, s, "en", "home", block("extension-install", extensionBlock))
	body := e.get(t, s.Host, "/").Body.String()
	wantIn(t, body, `<a class="download-button" href="`+extLatest+`" data-download-button><span data-download-label>Open the releases page</span></a>`,
		"shasum -a 256 -c SHA256SUMS --ignore-missing")
	wantNotIn(t, body, ">SHA256SUMS</a>", ">Signature</a>", "Version 0.3.0", "Release notes", "/releases/download/")
}

func TestDownloadPlainText(t *testing.T) {
	b := blocks.New()
	if err := New(b).defineBlocks(b); err != nil {
		t.Fatal(err)
	}
	vs, err := b.Views([]blocks.Block{block("download", nimbusDownload), block("extension-install", extensionBlock)}, blocks.ViewOptions{})
	if err != nil {
		t.Fatal(err)
	}
	plain := b.Plain(vs)
	// The block title, a panel's requirements and note; the extension's name and description.
	for _, want := range []string{"Download Nimbus", "Apple Silicon", "Command-line install: coming soon", "Nimbus browser extension",
		"Fills passwords from Nimbus."} {
		if !strings.Contains(plain, want) {
			t.Errorf("want %q in the plain text:\n%s", want, plain)
		}
	}
}

// The layout is the block's class (none when unset); an unknown one is refused.
func TestDownloadLayout(t *testing.T) {
	e := newPageEnv(t)
	s := e.nimbusSite(t, true)
	narrow := strings.Replace(oneDownload, `{"source":"app",`, `{"source":"app","layout":"narrow",`, 1)
	e.page(t, s, "en", "home", block("download", narrow))
	body := e.get(t, s.Host, "/").Body.String()
	wantIn(t, body, `<div class="download download--narrow"`)

	e.page(t, s, "en", "wide", block("download", oneDownload))
	body = e.get(t, s.Host, "/wide").Body.String()
	wantIn(t, body, `<div class="download"`)
	wantNotIn(t, body, "download--")

	b := blocks.New()
	if err := New(b).defineBlocks(b); err != nil {
		t.Fatal(err)
	}
	if errs := b.Check(block("download", narrow)); len(errs) != 0 {
		t.Errorf("narrow: %v", errs)
	}
	bad := strings.Replace(oneDownload, `{"source":"app",`, `{"source":"app","layout":"tall",`, 1)
	if errs := b.Check(block("download", bad)); len(errs) == 0 {
		t.Error("layout tall: accepted")
	}
}

// A panel reads as on the legacy sites: the command's label heads its box, then the panel's links, the steps and the
// note last.
func TestDownloadPanelOrder(t *testing.T) {
	e := newPageEnv(t)
	s := e.nimbusSite(t, true)
	data := strings.Replace(oneDownload, `"note":`, `"links":[{"label":"Homebrew tap","href":"https://github.com/acme/homebrew-tap"}],"note":`, 1)
	e.page(t, s, "en", "home", block("download", data))
	body := e.get(t, s.Host, "/").Body.String()
	wantIn(t, body, `<p class="download-command-label">Homebrew</p>
<div class="download-command"><pre><code id="`)
	order := []string{`class="download-commands"`, `class="download-panel-links"`, `class="download-steps"`, `class="download-note"`}
	last := -1
	for _, mark := range order {
		i := strings.Index(body, mark)
		if i <= last {
			t.Errorf("%s at %d, not after %d:\n%s", mark, i, last, body)
		}
		last = i
	}
}

// counting is a download block's JSON with showDownloads on and a title.
func counting(data string) string {
	return strings.Replace(data, `{"source":"app",`, `{"source":"app","showDownloads":true,"title":"Download Nimbus",`, 1)
}

// countLine is the download count of body; "" when there is none.
func countLine(body string) string {
	m := regexp.MustCompile(`<span class="download-count">([^<]*)</span>`).FindStringSubmatch(body)
	if m == nil {
		return ""
	}
	return m[1]
}

// setCount makes nimbus-app's release list count n and refreshes.
func (e env) setCount(t *testing.T, n int) {
	t.Helper()
	e.gh.setList(nimbus, listPage("App.dmg", n, "SHA256SUMS", 7))
	e.refreshAll(t)
}

func TestGroupDigits(t *testing.T) {
	for n, want := range map[int64]string{0: "0", 7: "7", 999: "999", 1000: "1,000", 1234: "1,234", 1234567: "1,234,567"} {
		if got := groupDigits(n, ","); got != want {
			t.Errorf("groupDigits(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestDownloadCountShown(t *testing.T) {
	e := newPageEnv(t)
	s := e.nimbusSite(t, true)
	e.page(t, s, "en", "home", block("download", counting(oneDownload)))
	for n, want := range map[int]string{92: "Downloaded 92 times", 1: "Downloaded 1 time", 1234: "Downloaded 1,234 times"} {
		e.setCount(t, n)
		body := e.get(t, s.Host, "/").Body.String()
		if got := countLine(body); got != want {
			t.Errorf("%d: line %q, want %q", n, got, want)
		}
		// Beside the file size under the button, in the card: "12.3 MB · Downloaded 92 times".
		meta := regexp.MustCompile(`<span class="download-meta"><span class="download-size" data-download-size>([^<]*)</span> <span class="download-sep" aria-hidden="true">·</span> <span class="download-count">`)
		card := body[strings.Index(body, `class="download-card"`):]
		if m := meta.FindStringSubmatch(card); m == nil || m[1] != "12.3 MB" || strings.Index(card, "download-meta") < strings.Index(card, "download-button") {
			t.Errorf("%d: the count is not beside the size under the button:\n%s", n, card)
		}
		if strings.Contains(body[:strings.Index(body, `class="download-card"`)], "download-count") {
			t.Errorf("%d: the count also shows above the card", n)
		}
	}
}

func TestDownloadCountHidden(t *testing.T) {
	e := newPageEnv(t)
	s := e.nimbusSite(t, true)
	e.page(t, s, "en", "home", block("download", oneDownload))
	e.setCount(t, 92)
	if body := e.get(t, s.Host, "/").Body.String(); strings.Contains(body, "download-count") {
		t.Errorf("switch off: the line shows")
	}
	e.page(t, s, "en", "home", block("download", counting(oneDownload)))
	e.setCount(t, 0)
	if body := e.get(t, s.Host, "/").Body.String(); strings.Contains(body, "download-count") {
		t.Errorf("count 0: the line shows")
	}

	// Never counted (the list is not there), and no release data at all.
	e2 := newPageEnv(t)
	s2 := e2.nimbusSite(t, true)
	e2.page(t, s2, "en", "home", block("download", counting(oneDownload)))
	if body := e2.get(t, s2.Host, "/").Body.String(); strings.Contains(body, "download-count") {
		t.Errorf("never counted: the line shows")
	}
	e3 := newPageEnv(t)
	s3 := e3.nimbusSite(t, false)
	e3.gh.setList(nimbus, listPage("App.dmg", 92))
	e3.refreshAll(t)
	e3.page(t, s3, "en", "home", block("download", counting(oneDownload)))
	if body := e3.get(t, s3.Host, "/").Body.String(); strings.Contains(body, "download-count") {
		t.Errorf("no release data: the line shows")
	}
}

func TestDownloadCountUkForms(t *testing.T) {
	e := newPageEnv(t)
	s := e.nimbusSite(t, true)
	if err := e.app.AddLocale(context.Background(), s.ID, "uk"); err != nil {
		t.Fatal(err)
	}
	e.m.r.Publish(context.Background(), events.Event{Name: events.SiteChanged, SiteID: s.ID})
	e.page(t, s, "uk", "home", block("download", counting(oneDownload)))
	for n, want := range map[int]string{
		1: "Завантажено 1 раз", 3: "Завантажено 3 рази", 5: "Завантажено 5 разів", 21: "Завантажено 21 раз",
		1234: "Завантажено 1\u202f234 рази",
	} {
		e.setCount(t, n)
		if got := countLine(e.get(t, s.Host, "/uk/").Body.String()); got != want {
			t.Errorf("uk %d: line %q, want %q", n, got, want)
		}
	}
}
