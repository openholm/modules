package organization

import (
	"context"
	"fmt"

	"openholm.com/core/module"
	"openholm.com/core/site"
)

// org is the template func org: the business of the page's site in the page's language, nil when the module is off
// for the site or the site is not published by an organization.
func org(v module.View) *Org {
	if !v.ModuleOn("organization") || v.Setting("seo.publisher") != "organization" {
		return nil
	}
	o := resolve(v.Setting, v.Locale, v.Site.DefaultLocale, siteToday(now(), str(v.Setting("general.timeZone"))),
		func(code string) string { return v.T("organization.day." + code) })
	o.nameLocations(inLocale(v.Setting("seo.publisherName"), v.Locale, v.Site.DefaultLocale), v.Site.Name)
	return o
}

// nameLocations gives a location without a name the publisher's name (else the site name).
func (o *Org) nameLocations(publisherName, siteName string) {
	name := publisherName
	if name == "" {
		name = siteName
	}
	for i := range o.Locations {
		if o.Locations[i].Name == "" {
			o.Locations[i].Name = name
		}
	}
}

const blockType = "org-contacts"

// notApplies is the admin preview's note on a Contacts block that shows nothing because the business does not apply.
const notApplies = "Shown when the Organization module is on and SEO defaults say the site is published by an organization"

// blockSchema is the Contacts block's data.
var blockSchema = `{
  "type": "object", "additionalProperties": false,
  "properties": {
    "heading": {"type": "string", "title": "Heading", "maxLength": 120},
    "location": {"type": "string", "title": "Location", "maxLength": 40, "pattern": "^$|^[a-z0-9][a-z0-9-]{0,39}$",
      "description": "Location key from Settings → Organization; empty shows every location"},
    "show": {"type": "object", "title": "Show", "additionalProperties": false, "properties": {
      "address": {"type": "boolean", "title": "Address", "default": true},
      "phones": {"type": "boolean", "title": "Phones", "default": true},
      "email": {"type": "boolean", "title": "E-mail", "default": true},
      "hours": {"type": "boolean", "title": "Opening hours", "default": true},
      "exceptions": {"type": "boolean", "title": "Exceptions", "default": true},
      "map": {"type": "boolean", "title": "Map link", "default": true}
    }}
  }
}`

// showKeys are the parts of a location the block may show, each on unless the block's data turns it off.
var showKeys = []string{"address", "phones", "email", "hours", "exceptions", "map"}

// prepare turns the Contacts block's data into its template's: the location(s) of the request's site and language.
func (m *Module) prepare(ctx context.Context, data map[string]any) (map[string]any, error) {
	s, ok := site.FromContext(ctx)
	if !ok {
		return blockData(nil, data, nil), nil
	}
	text := func(key string) string { return module.Text(ctx, key) }
	var o *Org
	get := func(key string) any { return m.r.Setting(ctx, s.ID, key) }
	if on, err := m.r.Sites().ModuleOn(ctx, s.ID, "organization"); err == nil && on && get("seo.publisher") == "organization" {
		locale := site.LocaleFrom(ctx)
		o = resolve(get, locale, s.DefaultLocale, siteToday(now(), str(get("general.timeZone"))),
			func(code string) string { return text("organization.day." + code) })
		o.nameLocations(inLocale(get("seo.publisherName"), locale, s.DefaultLocale), s.Name)
	}
	// The page stays cacheable: a save of the settings drops the site's render cache.
	return blockData(o, data, text), nil
}

// blockData is the template data of a Contacts block with data over o (nil: the business does not apply): heading,
// locations, show (each part on unless turned off), note (for the admin preview only), and the words of the
// template. text reads a public string; nil gives none.
func blockData(o *Org, data map[string]any, text func(string) string) map[string]any {
	if text == nil {
		text = func(string) string { return "" }
	}
	show := map[string]bool{}
	given, _ := data["show"].(map[string]any)
	for _, k := range showKeys {
		v, set := given[k].(bool)
		show[k] = !set || v
	}
	out := map[string]any{"heading": str(data["heading"]), "show": show, "note": "", "locations": []Location{},
		"closed": text("organization.closed"), "map": text("organization.map")}
	if o == nil {
		out["note"] = notApplies
		return out
	}
	key := str(data["location"])
	switch l := o.Location(key); {
	case key == "":
		out["locations"] = o.Locations
	case l == nil:
		out["note"] = fmt.Sprintf("No location '%s'", key)
	default:
		out["locations"] = []Location{*l}
	}
	return out
}
