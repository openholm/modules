package organization

import (
	"encoding/json"
	"html/template"
	"strings"
	"time"
)

// Org is the business of a site as templates, the Contacts block and the JSON-LD read it: the organization settings
// resolved to one language, with the fallbacks applied.
type Org struct {
	Type        string // the schema.org type of the business (types)
	LegalName   string
	Description string
	TaxID       string
	VATID       string
	PriceRange  string
	Email       string // the business e-mail, else the contact e-mail (contact.email)
	AreaServed  string
	Phones      []Phone
	Locations   []Location
	// Raw is the saved settings value, for a theme that wants more.
	Raw map[string]any
}

// Location is one place of the business.
type Location struct {
	Key  string
	Name string // in the page's language, else the default language's; else the publisher's name (set by the caller)
	// Type is the location's own type, else the business's; Local is true when it is a LocalBusiness type.
	Type  string
	Local bool
	// Address is the address on one line: "street, city postalCode, region"; the country is left out.
	Address                                   string
	Street, City, Region, PostalCode, Country string
	Lat, Lng                                  *float64
	MapURL                                    string
	Email                                     string  // the location's, else the business's
	Phones                                    []Phone // the location's, else the business's
	// Hours are the display rows of the week, days of equal hours merged; nil when no hours are set.
	Hours []HoursRow
	// Exceptions are the nearest exceptions that have not ended, at most 5.
	Exceptions []Exception

	rows     []hoursSpec // the hours rows as saved, for the JSON-LD
	upcoming []Exception // every exception that has not ended, nearest first, for the JSON-LD
}

// Phone is a phone number with its tel: link.
type Phone struct {
	Number string       // as typed
	Href   template.URL // "tel:" and the number's + and digits (safe: nothing else is kept)
	Label  string
}

// HoursRow is one display row: "Mon–Fri" "09:00–13:00, 14:00–18:00", or closed days.
type HoursRow struct {
	Days   string
	Time   string
	Closed bool
	Ranges []Range
}

// Range is one opening range of a day.
type Range struct{ Opens, Closes string }

// Exception is a day or days with other hours (Closed, or Time).
type Exception struct {
	From, To time.Time
	Closed   bool
	Time     string // "10:00–14:00", empty when closed
	Note     string
}

// hoursSpec is an hours row as saved.
type hoursSpec struct {
	days          []string
	opens, closes string
}

// maxShown is how many exceptions Location.Exceptions holds.
const maxShown = 5

// Location is the location key, nil when there is none.
func (o *Org) Location(key string) *Location {
	if o == nil {
		return nil
	}
	for i := range o.Locations {
		if o.Locations[i].Key == key {
			return &o.Locations[i]
		}
	}
	return nil
}

// fields are the setting keys of the group, read into Org.Raw.
var fields = []string{"type", "legalName", "description", "taxID", "vatID", "priceRange", "phones", "email", "areaServed", "locations"}

// resolve reads the organization settings through get ("organization.<field>", "contact.email") into an Org in
// locale, falling back to defLocale for texts. today is the date in the site's time zone (siteToday); dayName names a
// day code ("mo") for the hours rows.
func resolve(get func(key string) any, locale, defLocale string, today time.Time, dayName func(code string) string) *Org {
	o := &Org{Raw: map[string]any{}}
	for _, f := range fields {
		if v := get("organization." + f); v != nil {
			o.Raw[f] = v
		}
	}
	tr := func(v any) string { return inLocale(v, locale, defLocale) }
	o.Type = "LocalBusiness"
	if t, ok := typeOf(str(o.Raw["type"])); ok {
		o.Type = t.Value
	}
	o.LegalName, o.TaxID, o.VATID, o.PriceRange = str(o.Raw["legalName"]), str(o.Raw["taxID"]), str(o.Raw["vatID"]), str(o.Raw["priceRange"])
	o.Description, o.AreaServed = tr(o.Raw["description"]), tr(o.Raw["areaServed"])
	o.Email = str(o.Raw["email"])
	if o.Email == "" {
		o.Email = str(get("contact.email"))
	}
	o.Phones = phoneList(o.Raw["phones"], tr)
	locs, _ := o.Raw["locations"].([]any)
	for _, item := range locs {
		m, _ := item.(map[string]any)
		l := Location{Key: str(m["key"]), Name: tr(m["name"]), Street: tr(m["street"]), City: tr(m["city"]), Region: tr(m["region"]),
			PostalCode: str(m["postalCode"]), Country: str(m["country"]), MapURL: str(m["mapUrl"]), Email: str(m["email"])}
		l.Type = o.Type
		if t, ok := typeOf(str(m["type"])); ok {
			l.Type = t.Value
		}
		t, _ := typeOf(l.Type)
		l.Local = t.Local
		l.Lat, l.Lng = number(m["lat"]), number(m["lng"])
		if l.Lat == nil || l.Lng == nil {
			l.Lat, l.Lng = nil, nil
		}
		if l.Email == "" {
			l.Email = o.Email
		}
		if l.Phones = phoneList(m["phones"], tr); len(l.Phones) == 0 {
			l.Phones = o.Phones
		}
		l.Address = address(l.Street, l.City, l.PostalCode, l.Region)
		l.rows = hoursSpecs(m["hours"])
		l.Hours = displayHours(l.rows, dayName)
		l.upcoming = exceptions(m["exceptions"], today, tr)
		l.Exceptions = l.upcoming[:min(len(l.upcoming), maxShown)]
		o.Locations = append(o.Locations, l)
	}
	return o
}

// siteToday is the date of at in the time zone tz (an IANA name; another one reads as UTC), at midnight in that zone.
// Exception dates are parsed in its location, so a theme that formats them in the site's zone prints the saved day.
func siteToday(at time.Time, tz string) time.Time {
	loc, err := time.LoadLocation(tz)
	if err != nil || tz == "" || tz == "Local" {
		loc = time.UTC
	}
	y, m, d := at.In(loc).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, loc)
}

// address is the one-line address: "street, city postalCode, region", empty parts left out.
func address(street, city, postalCode, region string) string {
	var parts []string
	for _, p := range []string{street, strings.TrimSpace(city + " " + postalCode), region} {
		if p != "" {
			parts = append(parts, p)
		}
	}
	return strings.Join(parts, ", ")
}

// phoneList reads a phones value.
func phoneList(v any, tr func(any) string) []Phone {
	list, _ := v.([]any)
	var out []Phone
	for _, item := range list {
		m, _ := item.(map[string]any)
		n := str(m["number"])
		if n == "" {
			continue
		}
		out = append(out, Phone{Number: n, Href: telHref(n), Label: tr(m["label"])})
	}
	return out
}

// telHref is the tel: link of a number: its + and digits.
func telHref(n string) template.URL {
	var b strings.Builder
	b.WriteString("tel:")
	for _, r := range n {
		if r == '+' || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return template.URL(b.String())
}

// inLocale is a per-language text {code: text} in locale, else in fallback, trimmed.
func inLocale(v any, locale, fallback string) string {
	m, _ := v.(map[string]any)
	for _, code := range []string{locale, fallback} {
		if s := str(m[code]); s != "" {
			return s
		}
	}
	return ""
}

// str is v as a trimmed string, "" for anything else.
func str(v any) string {
	s, _ := v.(string)
	return strings.TrimSpace(s)
}

// number is v (float64 from a settings read, json.Number from a check) as a number, nil for anything else.
func number(v any) *float64 {
	switch x := v.(type) {
	case float64:
		return &x
	case json.Number:
		if f, err := x.Float64(); err == nil {
			return &f
		}
	}
	return nil
}
