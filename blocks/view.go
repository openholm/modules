package blocks

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"

	"openholm.com/core/media"
	"openholm.com/core/module"
)

// View is the data a block template receives.
type View struct {
	ID      string // stable block id; the preview wrapper marks the block with it
	Type    string
	Anchor  string
	Data    map[string]any
	Preview bool // wrap the rendered block for the admin preview
}

// EmptySection reports whether the view is a section block whose eyebrow, title, lead and link (label and href)
// are all empty or absent: such a section renders nothing and starts no group.
func (v View) EmptySection() bool {
	if v.Type != "section" {
		return false
	}
	for _, k := range []string{"eyebrow", "title", "lead"} {
		if s, _ := v.Data[k].(string); s != "" {
			return false
		}
	}
	if link, _ := v.Data["link"].(map[string]any); link != nil {
		for _, k := range []string{"label", "href"} {
			if s, _ := link[k].(string); s != "" {
				return false
			}
		}
	}
	return true
}

// DocRef points at another document of the site: the content type and the document id
// (shared by its locales), so one stored link follows renames and serves every language.
type DocRef struct {
	Type string `json:"type"`
	Doc  string `json:"doc"`
}

// ViewOptions tune how Views builds the views.
type ViewOptions struct {
	// Preview marks every view as rendered for the admin preview, and each object of its data with its place in it
	// (module.MarkFields), for the template func field.
	Preview bool
	// Resolve turns a document reference into the address of its live page. It may be nil, and
	// ok is false for a document with no live page: such a span then renders as plain text.
	Resolve func(ref DocRef) (href string, ok bool)
	// Locale is the language Resolve resolves in; templates see it as DocRef.Locale on link hooks.
	Locale string
	// Hosts are the hosts of the request site. Spans with an https link get "external" set to
	// whether the link's host is none of them; ports are ignored.
	Hosts []string
	// Media resolves a media field value for the request (module.MediaLookup.Resolve bound to its ctx and site).
	// Every media value of a block (found by its type's schema) is replaced by what it returns; without Media, by
	// nil. Templates pass the value to img.
	Media module.MediaResolver
	// List gives a listing block the live entries of a content type in the type's order (newest first unless it sorts),
	// at most limit; nil shows none.
	List func(typ string, limit int) []ListItem
	// LCP marks the first picture of the blocks, in block order, as the page's main image (hero or image block,
	// gallery item, listing card cover); the pages module sets it when the page has no cover.
	LCP bool
	// Ctx is the request's context, handed to the blocks' prepare steps (Def.Prepare) with the count of the render
	// (Seq, FirstOnPage); nil means context.Background.
	Ctx context.Context
	// Theme is the request site's theme: blocks of another theme are left out (logged once per theme), "" leaves
	// out every theme block.
	Theme string
	// SiteID is the request site: a deprecated block name met is logged once per site.
	SiteID int64
	// Global gives the blocks a global block shows (a GlobalType block's data.doc): its live blocks in the page's
	// language. They take the reference's place with the ids "<reference id>-<block id>" (unique on the page; the
	// editor maps a preview click to the reference), the reference's anchor on the first one that has none, and no
	// field marks; a reference among them renders nothing.
	// Nil, or nil blocks: the reference renders nothing.
	Global func(doc string) []Block
}

// ListItem is one entry a listing block shows.
type ListItem struct {
	Title, Description, URL string
	Cover                   map[string]any // the entry's cover media value; nil for none
	Fields                  map[string]any // the entry's decoded fields; nil for none
}

// ListCard is a ListItem in a listing's view (.Data.items): its cover resolved for img.
type ListCard struct {
	Title, Description, URL string
	Cover                   *module.MediaRef
	Fields                  map[string]any // the entry's decoded fields, as stored
}

// listingType is the block type of the listing.
const listingType = "listing"

// Views decodes block data into template views, without media: a value of a media field stays as stored.
// Module.Views resolves them.
func Views(bs []Block, o ViewOptions) ([]View, error) { return (*Module)(nil).Views(bs, o) }

// Views decodes block data into template views: deprecated names read as their replacements, blocks of another
// theme than o.Theme left out, links annotated, media values resolved through o.Media, listings filled through
// o.List and blocks passed through their prepare step (Def.Prepare).
func (m *Module) Views(bs []Block, o ViewOptions) ([]View, error) {
	own := hostSet(o.Hosts)
	// One render: the prepare steps share a count (Seq, FirstOnPage).
	ctx := o.Ctx
	if ctx == nil {
		ctx = context.Background()
	}
	ctx = withSeq(ctx)
	out := make([]View, 0, len(bs))
	var refs []*module.MediaRef // the pictures, in block order, for the LCP mark
	for i, b := range bs {
		if b.Type == GlobalType {
			inner, pics, err := m.globalViews(ctx, i, b, o, own)
			if err != nil {
				return nil, err
			}
			out, refs = append(out, inner...), append(refs, pics...)
			continue
		}
		v, pics, ok, err := m.view(ctx, i, b, o, own, false)
		if err != nil {
			return nil, err
		}
		if ok {
			out, refs = append(out, v), append(refs, pics...)
		}
	}
	if o.LCP {
		for _, r := range refs {
			if r.Picture() {
				r.LCP = true
				r.Page.MarkLCP()
				break
			}
		}
	}
	return out, nil
}

// view builds the view of block b, the i-th of the entry, with its pictures in order; ok is false for a block left out
// (another theme's, one the theme does not render). inner marks a block of a global block: no field marks.
func (m *Module) view(ctx context.Context, i int, b Block, o ViewOptions, own map[string]bool, inner bool) (View, []*module.MediaRef, bool, error) {
	var def Def
	if m != nil {
		var notes []string
		b, notes = m.rename(b)
		m.logDeprecated(o.SiteID, notes)
		if from := m.otherTheme(o.Theme, b.Type); from != "" {
			m.warnUnavailable(o.Theme, b.Type, from)
			return View{}, nil, false, nil
		}
		if m.Unsupported(o.Theme, b) {
			m.warnUnsupported(o.Theme, b.Type)
			return View{}, nil, false, nil
		}
		def = m.defs[b.Type]
	}
	marks := o.Preview && !inner
	var refs []*module.MediaRef
	v := View{ID: b.ID, Type: b.Type, Anchor: b.Anchor, Data: map[string]any{}, Preview: o.Preview}
	if len(b.Data) > 0 {
		if err := json.Unmarshal(b.Data, &v.Data); err != nil {
			return View{}, nil, false, fmt.Errorf("block %d (%s): decode data: %w", i, b.Type, err)
		}
		if v.Data == nil {
			v.Data = map[string]any{}
		}
		if m != nil {
			m.applyThemeTexts(b, v.Data, o.Theme)
		}
		annotate(v.Data, own, o)
		if m != nil {
			refs = append(refs, m.resolveMedia(b, v.Data, o)...)
		}
	}
	if m != nil && b.Type == listingType && m.defs[listingType].Schema != nil {
		refs = append(refs, listing(v.Data, o)...)
	}
	if marks {
		module.MarkFields(v.Data)
	}
	if def.Prepare != nil {
		data, err := def.Prepare(ctx, v.Data)
		if err != nil {
			return View{}, nil, false, fmt.Errorf("block %d (%s): prepare: %w", i, b.Type, err)
		}
		if data == nil {
			data = map[string]any{}
		}
		if marks {
			module.MarkRoot(data) // it may be a new map
		}
		v.Data = data
		refs = append(refs, takePictures(ctx)...)
	}
	return v, refs, true, nil
}

// globalViews builds the views of the blocks reference b (the i-th of the entry) places: those o.Global gives for its
// document, each with the id "<b's id>-<its own id, or its place>", b's anchor on the first that has none of its own, no field marks; a reference among them
// renders nothing. Data without a document id renders nothing.
func (m *Module) globalViews(ctx context.Context, i int, b Block, o ViewOptions, own map[string]bool) ([]View, []*module.MediaRef, error) {
	var data struct {
		Doc string `json:"doc"`
	}
	if o.Global == nil || json.Unmarshal(b.Data, &data) != nil || data.Doc == "" {
		return nil, nil, nil
	}
	var (
		out  []View
		refs []*module.MediaRef
	)
	for n, ib := range o.Global(data.Doc) {
		if ib.Type == GlobalType {
			continue
		}
		v, pics, ok, err := m.view(ctx, i, ib, o, own, true)
		if err != nil {
			return nil, nil, err
		}
		if !ok {
			continue
		}
		// Unique on the page (templates build DOM ids from it), and the reference's id before the dash: the editor maps
		// a preview click on it to the reference (stored block ids have no dash).
		v.ID = b.ID + "-" + cmp.Or(ib.ID, strconv.Itoa(n))
		if len(out) == 0 && v.Anchor == "" {
			v.Anchor = b.Anchor
		}
		out, refs = append(out, v), append(refs, pics...)
	}
	return out, refs, nil
}

// resolveMedia replaces every value at a media field of block b in data (found by the schema of its type), valid or
// not, with o.Media's answer (nil without one, or for a value that is not a media value), and returns the resolved
// ones in order. A template never sees a stored value.
func (m *Module) resolveMedia(b Block, data map[string]any, o ViewOptions) []*module.MediaRef {
	d, ok := m.defs[b.Type]
	if !ok {
		return nil
	}
	var out []*module.MediaRef
	for _, path := range media.FieldPaths(d.Schema, b.Data, "") {
		var r *module.MediaRef
		if v, ok := valueAt(data, path).(map[string]any); ok && o.Media != nil {
			r = o.Media(v) // the dark version is resolved with its pair
		}
		setAt(data, path, r)
		if r != nil {
			out = append(out, r)
		}
	}
	return out
}

// listing fills a listing's data with its cards (.Data.items) and returns their resolved covers in order.
func listing(data map[string]any, o ViewOptions) []*module.MediaRef {
	cards := []ListCard{}
	var covers []*module.MediaRef
	typ, _ := data["type"].(string)
	limit := defaultListing
	if n, ok := data["limit"].(float64); ok && n >= 1 && n <= maxListing {
		limit = int(n)
	}
	if o.List != nil && typ != "" {
		for _, it := range o.List(typ, limit) {
			c := ListCard{Title: it.Title, Description: it.Description, URL: it.URL, Fields: it.Fields}
			if it.Cover != nil && o.Media != nil {
				if c.Cover = o.Media(it.Cover); c.Cover != nil {
					covers = append(covers, c.Cover)
				}
			}
			cards = append(cards, c)
		}
	}
	data["items"] = cards
	return covers
}

// pointerTokens splits a JSON pointer ("/items/0") into its unescaped tokens.
func pointerTokens(p string) []string {
	toks := strings.Split(strings.TrimPrefix(p, "/"), "/")
	for i, t := range toks {
		toks[i] = strings.ReplaceAll(strings.ReplaceAll(t, "~1", "/"), "~0", "~")
	}
	return toks
}

// valueAt is the value at JSON pointer p in v; nil when there is none.
func valueAt(v any, p string) any { return at(v, pointerTokens(p)) }

// at is the value at the unescaped pointer tokens toks in v; nil when there is none.
func at(v any, toks []string) any {
	for _, tok := range toks {
		switch c := v.(type) {
		case map[string]any:
			v = c[tok]
		case []any:
			i, err := strconv.Atoi(tok)
			if err != nil || i < 0 || i >= len(c) {
				return nil
			}
			v = c[i]
		default:
			return nil
		}
	}
	return v
}

// setAt replaces the value at JSON pointer p in v (an existing member or item) with x.
func setAt(v any, p string, x any) {
	toks := pointerTokens(p)
	last := toks[len(toks)-1]
	switch c := at(v, toks[:len(toks)-1]).(type) {
	case map[string]any:
		if _, ok := c[last]; ok {
			c[last] = x
		}
	case []any:
		if i, err := strconv.Atoi(last); err == nil && i >= 0 && i < len(c) {
			c[i] = x
		}
	}
}

// hostSet lowercases hosts and drops their ports.
func hostSet(hosts []string) map[string]bool {
	set := make(map[string]bool, len(hosts))
	for _, h := range hosts {
		if name, _, err := net.SplitHostPort(h); err == nil {
			h = name
		}
		set[strings.ToLower(h)] = true
	}
	return set
}

// annotate walks decoded block data and prepares every span map (a "text" string):
//   - a mediaref is resolved through o.Media: "href" becomes the file's address and "media" the file
//     (MediaRefView), or both are removed with the mediaref when the file is in the trash or gone, so the
//     span renders as plain text;
//   - a docref is resolved: "href" becomes its live address (and "locale" the language it was
//     resolved in), or is removed with the docref when it has none, so the span renders as plain
//     text;
//   - a stored href never survives next to either, nor does a stored "media";
//   - an https "href" gets "external" set to whether its host is not one of own; a file of the site is never external,
//     also when it is on the public media host.
func annotate(v any, own map[string]bool, o ViewOptions) {
	switch t := v.(type) {
	case map[string]any:
		if _, ok := t["text"].(string); ok {
			delete(t, "media")
			if ref, ok := t["mediaref"].(map[string]any); ok {
				delete(t, "href")
				delete(t, "docref")
				if f, ok := fileLink(o, ref); ok {
					t["href"] = f.URL
					t["media"] = f
				} else {
					delete(t, "mediaref")
				}
			} else if ref, ok := t["docref"].(map[string]any); ok {
				delete(t, "href")
				typ, _ := ref["type"].(string)
				doc, _ := ref["doc"].(string)
				if href, ok := resolve(o, DocRef{Type: typ, Doc: doc}); ok {
					t["href"] = href
					t["locale"] = o.Locale
				} else {
					delete(t, "docref")
				}
			}
			if href, ok := t["href"].(string); ok && strings.HasPrefix(href, "https://") {
				u, err := url.Parse(href)
				_, file := t["media"]
				t["external"] = !file && (err != nil || !own[strings.ToLower(u.Hostname())])
			}
		}
		for _, c := range t {
			annotate(c, own, o)
		}
	case []any:
		for _, c := range t {
			annotate(c, own, o)
		}
	}
}

// fileLink resolves a span's mediaref through o.Media (which tags the page "media:<pid>" for the render cache); ok is
// false without a resolver and for a file that does not resolve (in the trash, gone, another site's). Only the pid is
// passed on: nothing else of the stored value may reach the resolver (an "lcp" would mark the page's main image).
func fileLink(o ViewOptions, ref map[string]any) (*MediaRefView, bool) {
	id, _ := ref["id"].(string)
	if o.Media == nil || id == "" {
		return nil, false
	}
	r := o.Media(map[string]any{"id": id})
	if r == nil || !safeFileHref(r.URL) {
		return nil, false
	}
	return &MediaRefView{PID: r.PID, URL: r.URL, Name: r.Name, Kind: r.Kind}, true
}

func resolve(o ViewOptions, ref DocRef) (string, bool) {
	if o.Resolve == nil || ref.Type == "" || ref.Doc == "" {
		return "", false
	}
	return o.Resolve(ref)
}
