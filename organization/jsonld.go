package organization

import (
	"strings"

	"openholm.com/core/site"
	"openholm.com/modules/seo"
)

// schemaDays are the schema.org days of the day codes.
var schemaDays = map[string]string{"mo": "Monday", "tu": "Tuesday", "we": "Wednesday", "th": "Thursday", "fr": "Friday", "sa": "Saturday", "su": "Sunday"}

// logoPreset is the seo module's preset of the site logo, used as a LocalBusiness image.
const logoPreset = "icon-512"

// orgOf is the business of page p for the JSON-LD; nil when the site is not published by an organization.
func orgOf(p seo.Page) *Org {
	if p.Setting == nil || p.Setting("seo.publisher") != "organization" {
		return nil
	}
	today := siteToday(now(), str(p.Setting("general.timeZone")))
	return resolve(p.Setting, p.Locale, p.Site.DefaultLocale, today, func(code string) string { return code })
}

// locals are the locations of o that are LocalBusinesses: a LocalBusiness type and an address, which Google requires
// (one without an address yet counts as none until it has one).
func (o *Org) locals() []*Location {
	var out []*Location
	for i := range o.Locations {
		if o.Locations[i].Local && postalAddress(&o.Locations[i]) != nil {
			out = append(out, &o.Locations[i])
		}
	}
	return out
}

// ownType is the publisher's type when it does not take a location's: the business's type when it is not a
// LocalBusiness one, else Organization.
func (o *Org) ownType() string {
	if t, ok := typeOf(o.Type); ok && !t.Local {
		return t.Value
	}
	return "Organization"
}

// publisher is the seo publisher contributor: the business's details, and with exactly one location with premises
// the publisher becomes that LocalBusiness. A person gets nothing.
func publisher(p seo.Page, kind string) map[string]any {
	if kind != "Organization" {
		return nil
	}
	o := orgOf(p)
	if o == nil {
		return nil
	}
	out := map[string]any{
		"legalName": o.LegalName, "description": o.Description, "taxID": o.TaxID, "vatID": o.VATID,
		"email": o.Email, "areaServed": o.AreaServed,
	}
	if len(o.Phones) > 0 {
		out["telephone"] = o.Phones[0].Number
	}
	locals := o.locals()
	switch len(locals) {
	case 0:
		out["@type"] = o.ownType()
		if len(o.Locations) > 0 {
			if a := postalAddress(&o.Locations[0]); a != nil {
				out["address"] = a
			}
		}
	case 1:
		l := locals[0]
		out["@type"] = l.Type
		for k, v := range placeProps(p, o, l) {
			out[k] = v
		}
	default:
		out["@type"] = o.ownType()
	}
	return out
}

// nodes is the seo node contributor: with two or more locations with premises, a LocalBusiness node each, part of
// the publisher.
func nodes(p seo.Page) []map[string]any {
	o := orgOf(p)
	if o == nil {
		return nil
	}
	locals := o.locals()
	if len(locals) < 2 {
		return nil
	}
	siteURL := site.PublicURL(p.Site, p.Site.DefaultLocale, "/", true)
	name := inLocale(p.Setting("seo.publisherName"), p.Locale, p.Site.DefaultLocale)
	if name == "" {
		name = p.Site.Name
	}
	var out []map[string]any
	for _, l := range locals {
		n := map[string]any{
			"@type": l.Type, "@id": siteURL + "#location-" + l.Key, "name": name, "url": siteURL,
			"parentOrganization": map[string]any{"@id": siteURL + "#publisher"},
		}
		if l.Name != "" {
			n["name"] = l.Name
		}
		for k, v := range placeProps(p, o, l) {
			n[k] = v
		}
		out = append(out, n)
	}
	return out
}

// placeProps are the LocalBusiness properties of location l: address, geo, map, phone, e-mail, price range, opening
// hours and the site logo as image. Empty values are left out.
func placeProps(p seo.Page, o *Org, l *Location) map[string]any {
	out := map[string]any{}
	if a := postalAddress(l); a != nil {
		out["address"] = a
	}
	if l.Lat != nil && l.Lng != nil {
		out["geo"] = map[string]any{"@type": "GeoCoordinates", "latitude": *l.Lat, "longitude": *l.Lng}
	}
	if l.MapURL != "" {
		out["hasMap"] = l.MapURL
	}
	if len(l.Phones) > 0 {
		out["telephone"] = l.Phones[0].Number
	}
	if l.Email != "" {
		out["email"] = l.Email
	}
	if o.PriceRange != "" {
		out["priceRange"] = o.PriceRange
	}
	if spec := openingHours(l); len(spec) > 0 {
		out["openingHoursSpecification"] = spec
	}
	if img := seo.Image(p, p.Setting("general.logo"), logoPreset).Object(); img != nil {
		out["image"] = img
	}
	return out
}

// postalAddress is the PostalAddress of l; nil when it has no address part.
func postalAddress(l *Location) map[string]any {
	a := map[string]any{"@type": "PostalAddress"}
	for k, v := range map[string]string{"streetAddress": l.Street, "addressLocality": l.City, "addressRegion": l.Region,
		"postalCode": l.PostalCode, "addressCountry": l.Country} {
		if v != "" {
			a[k] = v
		}
	}
	if len(a) == 1 {
		return nil
	}
	return a
}

// openingHours is the openingHoursSpecification of l: a row per saved hours row, then the exceptions that have not
// ended (a closed day is opens = closes = 00:00, as Google reads it).
func openingHours(l *Location) []any {
	var out []any
	for _, r := range l.rows {
		var ds []string
		for _, d := range r.days {
			ds = append(ds, "https://schema.org/"+schemaDays[d])
		}
		out = append(out, map[string]any{"@type": "OpeningHoursSpecification", "dayOfWeek": ds, "opens": r.opens, "closes": r.closes})
	}
	for _, ex := range l.upcoming {
		opens, closes := "00:00", "00:00"
		if !ex.Closed {
			opens, closes, _ = strings.Cut(ex.Time, "–")
		}
		out = append(out, map[string]any{"@type": "OpeningHoursSpecification",
			"validFrom": ex.From.Format("2006-01-02"), "validThrough": ex.To.Format("2006-01-02"), "opens": opens, "closes": closes})
	}
	return out
}
