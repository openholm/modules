package seo

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"openholm.com/core/media"
	"openholm.com/core/module"
	"openholm.com/core/site"
	"openholm.com/modules/content"
)

// TitleLength is how much of a page title search results show, the site name included.
const TitleLength = 60

// warnings is the SEO advice of the publish checklist for the draft of entry e (content.WarningsFunc): none for a type
// without SEO, on a site where the module is off and for a page hidden from search engines. The lengths are those the
// SEO section of the editor counts to.
func (m *Module) warnings(ctx context.Context, s site.Site, typ string, e module.Entry) []module.FieldError {
	types := m.content.SEOTypes()
	at := slices.IndexFunc(types, func(d content.TypeDef) bool { return d.Name == typ })
	if at < 0 {
		return nil
	}
	if on, err := m.sites.ModuleOn(ctx, s.ID, "seo"); err != nil || !on {
		return nil // advice is not worth failing a read
	}
	noindex, _ := content.NoIndex(e.Fields)
	if noindex {
		return nil
	}
	var out []module.FieldError
	add := func(pointer, msg string) { out = append(out, module.FieldError{Pointer: pointer, Message: msg, Kind: module.KindSEO}) }
	var fields map[string]any
	_ = json.Unmarshal(e.Fields, &fields) // stored fields are an object

	if name := types[at].DescriptionField; name != "" {
		desc, _ := fields[name].(string)
		switch n := utf8.RuneCountInString(strings.TrimSpace(desc)); {
		case n == 0:
			add("/fields/"+name, "No description of its own: search results show text picked from the page")
		case n > SummaryLength:
			add("/fields/"+name, fmt.Sprintf("Description is %d characters: search results show about %d", n, SummaryLength))
		}
	}

	f := fieldsOf(e.Fields, noindex)
	own := strings.TrimSpace(f.Title)
	home := m.content.Path(typ, e.Slug) == "/"
	title := cmp.Or(own, e.Title)
	if home {
		title = cmp.Or(own, s.Name)
	}
	pattern, _ := m.r.Setting(ctx, s.ID, "seo.titlePattern").(string)
	with := ""
	if !home && strings.Contains(pattern, "{site}") {
		with = " with the site name"
	}
	if n := utf8.RuneCountInString(seoTitle(pattern, title, s.Name, home)); n > TitleLength {
		add("/fields/seo/title", fmt.Sprintf("Page title is %d characters%s: search results show about %d", n, with, TitleLength))
	}

	if m.content.HasField(typ, "cover") {
		resolve := m.content.MediaOf(ctx, s.ID)
		// As images: social sites show no SVG.
		picture := func(v any) bool { r := resolve(v); return r.Picture() && r.Kind != media.KindSVG }
		if !picture(f.Image) && !picture(fields["cover"]) {
			add("/fields/seo/image/id", "No social image or cover: a shared link shows the site's default picture or none")
		}
	}
	return out
}
