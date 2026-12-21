package releases

import (
	"cmp"
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"html/template"
	"io/fs"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"openholm.com/core/media"
	"openholm.com/core/module"
	"openholm.com/core/rendercache"
	"openholm.com/core/site"
	"openholm.com/modules/blocks"
)

//go:embed templates/*.html
var templateFiles embed.FS

//go:embed i18n/*.json
var publicFiles embed.FS

//go:embed assets/releases.js
var scriptBody []byte

// script drives the blocks in the browser: tabs and system detection, the format choice, the visitor's browser card
// and the copy buttons. Without it every block still works: panels stacked, every button a link.
var script = blocks.NewScript(name, "releases", scriptBody)

// The module's block types.
const (
	downloadType  = "download"
	extensionType = "extension-install"
)

const (
	linkSchema = `{"type": "object", "additionalProperties": false, "required": ["label", "href"],
  "properties": {
    "label": {"type": "string", "minLength": 1, "maxLength": 80},
    "href": {"type": "string", "title": "Address", "pattern": "^(/([^/\\\\]|$)|https://)"}}}`
	// stepsSchema is a numbered list of instructions.
	stepsSchema = `{"type": "array", "maxItems": 6, "items": {"type": "object", "additionalProperties": false,
  "required": ["text"], "properties": {"text": {"type": "string", "minLength": 1, "maxLength": 300, "x-openholm-text": true}}}}`
	patternSchema = `{"type": "string", "minLength": 1, "maxLength": 200, "title": "File name",
  "description": "The asset's whole file name; {v} is the version (0.1.0), * any run of characters: Nimbus_{v}_aarch64.dmg"}`
	// fileSchema is one more file of the release shown as a link (checksums, signature).
	fileSchema = `{"type": "object", "additionalProperties": false, "required": ["pattern"],
  "properties": {"label": {"type": "string", "maxLength": 60}, "pattern": ` + patternSchema + `}}`
	sourceSchema = `{"type": "string", "title": "Release source", "pattern": %q,
  "description": "The key of a source in the App releases settings: app, extension"}`
)

// downloadSchema: per operating system a panel with the files to download, the commands and steps to install,
// and links under all panels. One panel shows alone; several are tabs.
var downloadSchema = fmt.Sprintf(`{
  "type": "object", "additionalProperties": false, "required": ["source", "panels"],
  "properties": {
    "source": `+sourceSchema+`,
    "title": {"type": "string", "maxLength": 200, "x-openholm-text": true},
    "showDownloads": {"type": "boolean", "title": "Show the download count", "default": false,
      "description": "A line under the title: how many times the app was downloaded from GitHub, all releases together"},
    "layout": {"type": "string", "title": "Layout", "enum": ["wide", "narrow"], "default": "wide",
      "description": "wide: the screenshot wider than the text (app windows); narrow: the text wider, the screenshot centred beside it at most 22rem across (a small or tall screen: a menu-bar panel)"},
    "panels": {"type": "array", "minItems": 1, "maxItems": 6, "items": {
      "type": "object", "additionalProperties": false, "required": ["os", "label", "formats"],
      "properties": {
        "os": {"type": "string", "enum": ["macos", "windows", "linux", "other"],
          "description": "The visitor's system opens its panel"},
        "label": {"type": "string", "minLength": 1, "maxLength": 60, "description": "The tab: macOS"},
        "title": {"type": "string", "maxLength": 120, "x-openholm-text": true,
          "description": "The panel's heading: Nimbus for macOS; the label when empty"},
        "requirements": {"type": "string", "maxLength": 200, "x-openholm-text": true},
        "formats": {"type": "array", "minItems": 1, "maxItems": 6, "items": {
          "type": "object", "additionalProperties": false, "required": ["label", "pattern"],
          "properties": {
            "label": {"type": "string", "minLength": 1, "maxLength": 60},
            "hint": {"type": "string", "maxLength": 80},
            "pattern": `+patternSchema+`}}},
        "checksums": `+fileSchema+`,
        "signature": `+fileSchema+`,
        "commands": {"type": "array", "maxItems": 6, "items": {"type": "object", "additionalProperties": false,
          "required": ["text"], "properties": {
            "label": {"type": "string", "maxLength": 80},
            "text": {"type": "string", "minLength": 1, "maxLength": 2000}}}},
        "note": {"type": "string", "maxLength": 600, "x-openholm-text": true},
        "steps": `+stepsSchema+`,
        "links": {"type": "array", "maxItems": 4, "items": `+linkSchema+`},
        "image": %s}}},
    "links": {"type": "array", "maxItems": 4, "items": `+linkSchema+`}
  }
}`, keyRe.String(), media.Field(media.FieldOpts{Types: []string{media.KindImage}, Pair: true}))

// extensionSchema: a browser extension's stores, its zip from the release for a manual install, how to verify the
// download, and the JSON-LD facts (name, description, the app it belongs to).
var extensionSchema = fmt.Sprintf(`{
  "type": "object", "additionalProperties": false, "required": ["source", "name", "stores"],
  "properties": {
    "source": `+sourceSchema+`,
    "name": {"type": "string", "minLength": 1, "maxLength": 120, "x-openholm-text": true,
      "description": "The extension's name for search engines"},
    "description": {"type": "string", "maxLength": 300, "x-openholm-text": true},
    "appName": {"type": "string", "maxLength": 120, "description": "The app the extension belongs to; the site's name when empty"},
    "appURL": {"type": "string", "pattern": "^https://"},
    "stores": {"type": "array", "minItems": 1, "maxItems": 4, "items": {
      "type": "object", "additionalProperties": false, "required": ["family", "label"],
      "properties": {
        "family": {"type": "string", "enum": ["chromium", "firefox"], "description": "The visitor's browser family marks its card"},
        "label": {"type": "string", "minLength": 1, "maxLength": 60, "description": "The store link: Chrome Web Store"},
        "url": {"type": "string", "pattern": "^https://"},
        "id": {"type": "string", "maxLength": 200},
        "minVersion": {"type": "string", "maxLength": 60, "description": "Firefox 140"},
        "browsers": {"type": "string", "maxLength": 200, "description": "Chrome, Edge, Brave"},
        "steps": `+stepsSchema+`}}},
    "zip": {"type": "object", "additionalProperties": false, "required": ["pattern"], "properties": {
      "label": {"type": "string", "maxLength": 80}, "pattern": `+patternSchema+`, "steps": `+stepsSchema+`}},
    "verify": {"type": "object", "additionalProperties": false, "properties": {
      "command": {"type": "string", "maxLength": 500}}},
    "checksums": `+fileSchema+`,
    "signature": `+fileSchema+`,
    "links": {"type": "array", "maxItems": 6, "items": `+linkSchema+`}
  }
}`, keyRe.String())

// registerBlocks adds the blocks with their templates, strings and script.
func (m *Module) registerBlocks(r module.Registrar) error {
	pub, err := fs.Sub(publicFiles, "i18n")
	if err != nil {
		return err
	}
	r.PublicStrings(pub)
	tpl, err := fs.Sub(templateFiles, "templates")
	if err != nil {
		return err
	}
	r.Templates(tpl)
	pattern, h := script.Route()
	r.PublicRoute(http.MethodGet, pattern, h)
	return m.defineBlocks(m.blocks)
}

// defineBlocks adds the module's block types to b.
func (m *Module) defineBlocks(b *blocks.Module) error {
	if err := b.Define(blocks.Def{Type: downloadType, Label: "Download", Icon: "download", Schema: []byte(downloadSchema), Owner: "releases", Prepare: m.prepareDownload}); err != nil {
		return err
	}
	return b.Define(blocks.Def{Type: extensionType, Label: "Browser extension install", Icon: "puzzle", Schema: []byte(extensionSchema), Owner: "releases", Prepare: m.prepareExtension})
}

// shown is a release source as a block shows it: its release (nil without data) and the address a button offers
// when a file is not there, the latest release on GitHub ("" when the site has no such source).
type shown struct {
	rel      *Release
	fallback string
}

// shownSource reads the site's source key for the page of ctx (ForPage: the page is tagged, and not kept without data).
func (m *Module) shownSource(ctx context.Context, key string) shown {
	s, ok := site.FromContext(ctx)
	if !ok {
		rendercache.NoStore(ctx)
		return shown{}
	}
	if rel := m.ForPage(ctx, s.ID, key); rel != nil {
		return shown{rel: rel, fallback: LatestURL(rel.Repo)}
	}
	srcs, _ := m.sources(ctx, s.ID)
	for _, src := range srcs {
		if src.Key == key {
			return shown{fallback: LatestURL(src.Repo)}
		}
	}
	return shown{}
}

// find is the release's asset matching pattern; never one without data.
func (sh shown) find(pattern string) (Asset, bool) {
	if sh.rel == nil {
		return Asset{}, false
	}
	return sh.rel.Find(pattern)
}

// button is what a download button of pattern shows: the file, its label naming the version and its size; or,
// when there is no such file, the fallback address and the plain label, no size.
func (m *Module) button(ctx context.Context, sh shown, pattern string) (href, label, size string, found bool) {
	if a, ok := sh.find(pattern); ok {
		return a.URL, strings.ReplaceAll(module.Text(ctx, "releases.download.button"), "{version}", sh.rel.Version), sizeText(ctx, a.Size), true
	}
	return sh.fallback, module.Text(ctx, "releases.download.buttonPlain"), "", false
}

// fileLink is a link to the release file f ({label, pattern}) when the release has it; label is the link text
// when f has none ("" for the file's name).
func fileLink(sh shown, f any, label string) map[string]any {
	o, _ := f.(map[string]any)
	if o == nil {
		return nil
	}
	a, ok := sh.find(str(o["pattern"]))
	if !ok {
		return nil
	}
	o["href"] = a.URL
	return map[string]any{"href": a.URL, "label": cmp.Or(str(o["label"]), label, a.Name)}
}

// checks are the links to the checksums and the signature of o (a panel or an extension block) found in the release.
func (m *Module) checks(ctx context.Context, sh shown, o map[string]any) []map[string]any {
	var out []map[string]any
	if c := fileLink(sh, o["checksums"], ""); c != nil {
		out = append(out, c)
	}
	if c := fileLink(sh, o["signature"], module.Text(ctx, "releases.signature")); c != nil {
		out = append(out, c)
	}
	return out
}

// prepareDownload adds to the download block: .id (a prefix of its element ids), .tabs (more than one panel),
// .release (version, date, notesURL, line; nil without data), .text (its strings), .script (the script tag, on the
// page's first block of the module only) and per panel .id, .main (the first format) and .checks (the checksums and
// signature links found, when one of the panel's files is found); per format .href, .button (label), .size and .found, and on the first one .downloads (the download count, "" when
// not shown); per command .id and .copy.
func (m *Module) prepareDownload(ctx context.Context, data map[string]any) (map[string]any, error) {
	sh := m.shownSource(ctx, str(data["source"]))
	prefix := idPrefix(ctx)
	panels := maps(data["panels"])
	// The download count shows beside the size under each panel's button; "" hides it.
	var count string
	if data["showDownloads"] == true && sh.rel != nil && sh.rel.Downloads > 0 {
		count = downloadsText(ctx, sh.rel.Downloads)
	}
	for i, p := range panels {
		pid := prefix + "-" + strconv.Itoa(i+1)
		p["id"] = pid
		formats := maps(p["formats"])
		for _, f := range formats {
			href, label, size, found := m.button(ctx, sh, str(f["pattern"]))
			if found && len(formats) > 1 {
				label += " · " + str(f["label"])
			}
			f["href"], f["button"], f["size"], f["found"] = href, label, size, found
		}
		p["main"] = nil
		if len(formats) > 0 {
			formats[0]["downloads"] = count
			p["main"] = formats[0]
		}
		p["many"] = len(formats) > 1
		// Sums of files the panel does not offer would only confuse: they show when one of its files is there.
		var checks []map[string]any
		if slices.ContainsFunc(formats, func(f map[string]any) bool { return f["found"] == true }) {
			checks = m.checks(ctx, sh, p)
		}
		p["checks"] = checks
		for j, c := range maps(p["commands"]) {
			c["id"] = pid + "-cmd-" + strconv.Itoa(j+1)
			c["copy"] = newCopyButton(ctx, c["id"].(string))
		}
	}
	data["id"] = prefix
	data["tabs"] = len(panels) > 1
	data["release"] = releaseView(ctx, sh.rel)
	data["text"] = texts(ctx, map[string]string{
		"systems": "download.systems", "yourSystem": "download.yourSystem", "format": "download.format",
		"otherFormats": "download.otherFormats",
	})
	data["script"] = scriptTag(ctx)
	return data, nil
}

// prepareExtension adds to the extension-install block: .id, .release, .text and .script as the download block's;
// .jsonld (the SoftwareApplication); .checks (the checksums and signature links found); per store .minText; on
// .zip .href, .button, .size and .found (the zip, or the releases page); on .verify .id and .copy. When the zip is
// not in the release, .release and .checks are empty: the block shows no version or sums for a file it lacks.
func (m *Module) prepareExtension(ctx context.Context, data map[string]any) (map[string]any, error) {
	sh := m.shownSource(ctx, str(data["source"]))
	prefix := idPrefix(ctx)
	var oses, urls []string
	for _, st := range maps(data["stores"]) {
		if b := str(st["browsers"]); b != "" {
			oses = append(oses, b)
		}
		if u := str(st["url"]); u != "" {
			urls = append(urls, u)
		}
		if v := str(st["minVersion"]); v != "" {
			st["minText"] = strings.ReplaceAll(module.Text(ctx, "releases.extension.minVersion"), "{version}", v)
		}
	}
	shownRel := sh.rel
	if z, _ := data["zip"].(map[string]any); z != nil {
		href, label, size, found := m.button(ctx, sh, str(z["pattern"]))
		if !found {
			// The release lacks the file the block offers: neither its version nor its sums are shown.
			sh, shownRel = shown{fallback: sh.fallback}, nil
		}
		if !found {
			label = module.Text(ctx, "releases.extension.openReleases")
		}
		z["href"], z["button"], z["size"], z["found"] = href, label, size, found
		if str(z["label"]) == "" {
			z["label"] = module.Text(ctx, "releases.extension.zip")
		}
	}
	data["checks"] = m.checks(ctx, sh, data)
	if v, _ := data["verify"].(map[string]any); v != nil {
		v["id"] = prefix + "-verify"
		v["copy"] = newCopyButton(ctx, prefix+"-verify")
	}
	app := str(data["appName"])
	if app == "" {
		if s, ok := site.FromContext(ctx); ok {
			app = s.Name
		}
	}
	ld := ldApp{
		Context: "https://schema.org", Type: "SoftwareApplication", Name: str(data["name"]), Description: str(data["description"]),
		Category: "BrowserApplication", OS: strings.Join(oses, ", "), InstallURL: urls,
		Offers:   ldOffer{Type: "Offer", Price: "0", Currency: "USD"},
		IsPartOf: ldPart{Type: "SoftwareApplication", Name: app, URL: str(data["appURL"])},
	}
	if sh.rel != nil {
		ld.Version = sh.rel.Version
	}
	data["jsonld"] = jsonld(ld)
	data["id"] = prefix
	data["release"] = releaseView(ctx, shownRel)
	data["text"] = texts(ctx, map[string]string{
		"yourBrowser": "extension.yourBrowser", "extensionID": "extension.id", "verify": "extension.verify",
	})
	data["script"] = scriptTag(ctx)
	return data, nil
}

// ldApp is the JSON-LD of an extension-install block.
type ldApp struct {
	Context     string   `json:"@context"`
	Type        string   `json:"@type"`
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Category    string   `json:"applicationCategory"`
	OS          string   `json:"operatingSystem,omitempty"`
	InstallURL  []string `json:"installUrl,omitempty"`
	Version     string   `json:"softwareVersion,omitempty"`
	Offers      ldOffer  `json:"offers"`
	IsPartOf    ldPart   `json:"isPartOf"`
}

type ldOffer struct {
	Type     string `json:"@type"`
	Price    string `json:"price"`
	Currency string `json:"priceCurrency"`
}

type ldPart struct {
	Type string `json:"@type"`
	Name string `json:"name"`
	URL  string `json:"url,omitempty"`
}

// jsonld is v as the body of a <script type="application/ld+json">: json.Marshal escapes "<", ">" and "&", so the
// text cannot close the script. A value that does not encode gives null.
func jsonld(v any) template.JS {
	b, err := json.Marshal(v)
	if err != nil {
		return "null"
	}
	return template.JS(b)
}

// releaseView is what a block shows of rel: version, date (YYYY-MM-DD), notesURL and line, the version line in the
// request's language; nil without data.
func releaseView(ctx context.Context, rel *Release) map[string]any {
	if rel == nil {
		return nil
	}
	var date, line string
	if rel.PublishedAt.IsZero() {
		line = strings.ReplaceAll(module.Text(ctx, "releases.versionShort"), "{version}", rel.Version)
	} else {
		date = rel.PublishedAt.UTC().Format("2006-01-02")
		line = strings.NewReplacer("{version}", rel.Version, "{date}", date).Replace(module.Text(ctx, "releases.version"))
	}
	return map[string]any{"version": rel.Version, "date": date, "notesURL": rel.NotesURL, "line": line}
}

// downloadsText is the download count line in the request's language: the plural form of "releases.downloads" for
// n, its {n} the number grouped by "releases.thousands".
func downloadsText(ctx context.Context, n int64) string {
	return strings.ReplaceAll(module.Text(ctx, "releases.downloads", int(n)), "{n}", groupDigits(n, module.Text(ctx, "releases.thousands")))
}

// groupDigits is n (not negative) with sep between each group of three digits: 1234567 → "1,234,567".
func groupDigits(n int64, sep string) string {
	s := strconv.FormatInt(n, 10)
	var b strings.Builder
	for i, r := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteString(sep)
		}
		b.WriteRune(r)
	}
	return b.String()
}

// copyButton is a copy button of a block (template "releases/copy"): ID is the element whose text it copies, Label
// its text, Copied and Failed what it shows and announces after a copy and after a failed one.
type copyButton struct{ ID, Label, Copied, Failed string }

func newCopyButton(ctx context.Context, id string) copyButton {
	return copyButton{ID: id, Label: module.Text(ctx, "releases.copy"), Copied: module.Text(ctx, "releases.copied"),
		Failed: module.Text(ctx, "releases.copyFailed")}
}

// texts are the strings a block's template reads as .Data.text: notes and extra (name → key without the
// "releases." prefix), in the request's language.
func texts(ctx context.Context, extra map[string]string) map[string]string {
	keys := map[string]string{"notes": "notes"}
	for k, v := range extra {
		keys[k] = v
	}
	out := make(map[string]string, len(keys))
	for k, v := range keys {
		out[k] = module.Text(ctx, "releases."+v)
	}
	return out
}

// mib is the size unit: legacy pages and GitHub show binary megabytes.
const mib = 1 << 20

// sizeText is bytes in MB with one decimal ("12.3 MB"), the separator and unit from the string "releases.size";
// "" for no size.
func sizeText(ctx context.Context, bytes int64) string {
	if bytes <= 0 {
		return ""
	}
	tenths := max((bytes*10+mib/2)/mib, 1)
	return strings.NewReplacer("{int}", strconv.FormatInt(tenths/10, 10), "{frac}", strconv.FormatInt(tenths%10, 10)).
		Replace(module.Text(ctx, "releases.size"))
}

// The keys of the module's counts in a render (blocks.Seq, blocks.FirstOnPage).
const (
	seqBlock   = "releases.block"
	seqScripts = "releases.script"
)

// idPrefix is the prefix of the element ids of the module's block being prepared: "releases-<n>" for the n-th of
// the render, so the ids of several blocks of a page stay unique.
func idPrefix(ctx context.Context) string {
	return "releases-" + strconv.Itoa(blocks.Seq(ctx, seqBlock))
}

// scriptTag is the script element for the module's block being prepared: only the render's first prints it.
func scriptTag(ctx context.Context) template.HTML {
	if !blocks.FirstOnPage(ctx, seqScripts) {
		return ""
	}
	return script.Tag()
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

// maps are the objects of the decoded JSON array v.
func maps(v any) []map[string]any {
	list, _ := v.([]any)
	out := make([]map[string]any, 0, len(list))
	for _, it := range list {
		if o, ok := it.(map[string]any); ok {
			out = append(out, o)
		}
	}
	return out
}
