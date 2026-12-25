package organization

import (
	"bytes"
	"encoding/json"
)

// typeDef is a business type: the schema.org name stored in the settings, its label in the admin, and whether it is a
// LocalBusiness (a place customers come to, with opening hours).
type typeDef struct {
	Value, Label string
	Local        bool
}

// types are the business types of the type select, in the admin's order. The list may grow in a patch release.
var types = []typeDef{
	{"LocalBusiness", "Local business", true},
	{"Store", "Shop", true},
	{"Restaurant", "Restaurant", true},
	{"CafeOrCoffeeShop", "Café or coffee shop", true},
	{"BarOrPub", "Bar or pub", true},
	{"Bakery", "Bakery", true},
	{"FoodEstablishment", "Other food and drink", true},
	{"LodgingBusiness", "Hotel or lodging", true},
	{"HealthAndBeautyBusiness", "Health and beauty", true},
	{"BeautySalon", "Beauty salon", true},
	{"HairSalon", "Hair salon", true},
	{"MedicalBusiness", "Medical practice", true},
	{"Dentist", "Dental clinic", true},
	{"ProfessionalService", "Professional service", true},
	{"LegalService", "Legal service", true},
	{"AccountingService", "Accounting", true},
	{"FinancialService", "Financial service", true},
	{"RealEstateAgent", "Real estate agency", true},
	{"HomeAndConstructionBusiness", "Home and construction", true},
	{"AutomotiveBusiness", "Car services", true},
	{"AutoRepair", "Car repair", true},
	{"ChildCare", "Childcare", true},
	{"EducationalOrganization", "School or courses", false},
	{"SportsActivityLocation", "Sports and fitness", true},
	{"EntertainmentBusiness", "Entertainment", true},
	{"TravelAgency", "Travel agency", true},
	{"Organization", "No customer premises: online or on site visits", false},
}

// typeOf is the type named value, and whether it is in the list.
func typeOf(value string) (typeDef, bool) {
	for _, t := range types {
		if t.Value == value {
			return t, true
		}
	}
	return typeDef{}, false
}

// days are the codes of the days of the week, Monday first, as stored in hours rows.
var days = []string{"mo", "tu", "we", "th", "fr", "sa", "su"}

// dayNames are the days' English names for the admin (labels and check messages).
var dayNames = map[string]string{"mo": "Monday", "tu": "Tuesday", "we": "Wednesday", "th": "Thursday", "fr": "Friday", "sa": "Saturday", "su": "Sunday"}

const (
	timePattern  = `^([01][0-9]|2[0-3]):[0-5][0-9]$`
	datePattern  = `^\d{4}-\d{2}-\d{2}$`
	keyPattern   = `^[a-z0-9][a-z0-9-]{0,39}$`
	phonePattern = `^\+?[0-9 ()\-]{5,30}$`
	emailPattern = `^$|^[^@\s]+@[^@\s]+\.[^@\s]+$`
	maxLocations = 20
)

type obj = map[string]any

// prop is one property of an object schema; props keeps them in order, which the admin shows the fields in (a map
// would come out sorted by name).
type prop struct {
	name   string
	schema any
}

type props []prop

// MarshalJSON writes the properties as one object, in order.
func (ps props) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, p := range ps {
		if i > 0 {
			b.WriteByte(',')
		}
		k, err := json.Marshal(p.name)
		if err != nil {
			return nil, err
		}
		v, err := json.Marshal(p.schema)
		if err != nil {
			return nil, err
		}
		b.Write(k)
		b.WriteByte(':')
		b.Write(v)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

// perLanguage is a text in each of the site's languages.
func perLanguage(title string, max int, description string) obj {
	o := obj{"type": "object", "title": title + " · per language", "x-openholm-locales": true,
		"additionalProperties": obj{"type": "string", "maxLength": max}, "default": obj{}}
	if description != "" {
		o["description"] = description
	}
	return o
}

func text(title string, max int, description string) obj {
	o := obj{"type": "string", "title": title, "maxLength": max, "default": ""}
	if description != "" {
		o["description"] = description
	}
	return o
}

func phones() obj {
	return obj{"type": "array", "title": "Phones", "maxItems": 5, "default": []any{}, "x-openholm-add": "Add a phone",
		"items": obj{"type": "object", "additionalProperties": false, "required": []string{"number"},
			"properties": props{
				{"number", obj{"type": "string", "title": "Number", "pattern": phonePattern, "default": "",
					"description": "As visitors should see it: +380 44 000 00 00"}},
				{"label", perLanguage("Label", 60, "Reception, Orders… Empty: none")},
			}}}
}

func email(description string) obj {
	return obj{"type": "string", "title": "E-mail", "maxLength": 254, "default": "", "pattern": emailPattern,
		"x-openholm-widget": "line", "description": description}
}

// typeSelect is the type field; withEmpty adds "the organization's" for a location.
func typeSelect(withEmpty bool) obj {
	var enum []string
	labels := obj{}
	if withEmpty {
		enum = append(enum, "")
		labels[""] = "Same as the business"
	}
	for _, t := range types {
		enum = append(enum, t.Value)
		labels[t.Value] = t.Label
	}
	def := "LocalBusiness"
	if withEmpty {
		def = ""
	}
	return obj{"type": "string", "title": "Type of business", "enum": enum, "x-openholm-enum-labels": labels, "default": def,
		"description": "What search engines are told the business is."}
}

func hoursRow() obj {
	labels := obj{}
	for _, d := range days {
		labels[d] = dayNames[d][:3]
	}
	return obj{"type": "object", "additionalProperties": false, "required": []string{"days", "opens", "closes"},
		"properties": props{
			{"days", obj{"type": "array", "title": "Days", "uniqueItems": true, "default": []any{},
				"items": obj{"type": "string", "enum": days}, "x-openholm-widget": "checks", "x-openholm-enum-labels": labels}},
			{"opens", obj{"type": "string", "title": "Opens", "pattern": timePattern, "default": "09:00"}},
			{"closes", obj{"type": "string", "title": "Closes", "pattern": timePattern, "default": "18:00",
				"description": "Earlier than the opening time: past midnight. Open all day: 00:00 to 23:59."}},
		}}
}

func exception() obj {
	return obj{"type": "object", "additionalProperties": false, "required": []string{"from"},
		"properties": props{
			{"from", obj{"type": "string", "title": "From", "format": "date", "pattern": datePattern, "default": ""}},
			{"to", obj{"type": "string", "title": "To", "format": "date", "pattern": "^$|" + datePattern, "default": "", "description": "Empty: one day"}},
			{"open", obj{"type": "boolean", "title": "Open, with other hours", "default": false, "description": "Off: closed all day"}},
			{"opens", obj{"type": "string", "title": "Opens", "pattern": "^$|" + timePattern, "default": "", "x-openholm-visible-when": obj{"field": "open", "equals": true}}},
			{"closes", obj{"type": "string", "title": "Closes", "pattern": "^$|" + timePattern, "default": "", "x-openholm-visible-when": obj{"field": "open", "equals": true}}},
			{"note", perLanguage("Note", 120, "Holiday, stocktaking…")},
		}}
}

func location() obj {
	return obj{"type": "object", "additionalProperties": false, "required": []string{"key"},
		"properties": props{
			{"key", obj{"type": "string", "title": "Key", "pattern": keyPattern, "default": "",
				"description": "Short name for blocks and templates, Latin letters, digits and dashes: main, kyiv-centre"}},
			{"name", perLanguage("Name", 120, "Empty: the business name")},
			{"type", typeSelect(true)},
			{"street", perLanguage("Street address", 200, "")},
			{"city", perLanguage("City", 100, "")},
			{"region", perLanguage("Region", 100, "")},
			{"postalCode", text("Postal code", 20, "")},
			{"country", obj{"type": "string", "title": "Country", "pattern": "^$|^[A-Z]{2}$", "default": "", "description": "Two letters, ISO 3166-1: UA, PL"}},
			{"lat", obj{"type": "number", "title": "Latitude", "minimum": -90, "maximum": 90}},
			{"lng", obj{"type": "number", "title": "Longitude", "minimum": -180, "maximum": 180}},
			{"mapUrl", obj{"type": "string", "title": "Map link", "maxLength": 500, "pattern": `^$|^https://\S+$`, "default": "",
				"x-openholm-widget": "line", "description": "A link to the place on a map service"}},
			{"phones", phones()},
			{"email", email("Empty: the business e-mail")},
			{"hours", obj{"type": "array", "title": "Opening hours", "maxItems": 14, "default": []any{}, "x-openholm-add": "Add hours",
				"x-openholm-widget": "organization.hours",
				"description":       "Days in no row are closed. Two rows for one day: a break.", "items": hoursRow()}},
			{"exceptions", obj{"type": "array", "title": "Exceptions", "maxItems": 30, "default": []any{}, "x-openholm-add": "Add an exception",
				"description": "Holidays and other days with other hours. Past ones leave the site by themselves.", "items": exception()}},
		}}
}

// settingsSchema is the "organization" settings group.
func settingsSchema() json.RawMessage {
	s := obj{
		"type": "object", "title": "Organization", "additionalProperties": false,
		"description": "Business details for search engines and the theme, used when SEO defaults say the site is published by an organization. " +
			"Name: SEO defaults; logo: General; main e-mail and social links: Contact and social. Save makes changes live — settings have no drafts.",
		"properties": props{
			{"type", typeSelect(false)},
			{"legalName", text("Legal name", 200, "The registered name, when it differs from the business name")},
			{"description", perLanguage("Description", 500, "")},
			{"taxID", text("Company or tax number", 50, "")},
			{"vatID", text("VAT number", 50, "")},
			{"priceRange", text("Price range", 20, "$$, or 200–800 UAH")},
			{"phones", phones()},
			{"email", email("Empty: the contact e-mail (Contact and social)")},
			{"areaServed", perLanguage("Area served", 300, "Where the business works: Kyiv and region")},
			{"locations", obj{"type": "array", "title": "Locations", "maxItems": maxLocations, "default": []any{}, "x-openholm-add": "Add a location",
				"description": "Places customers come to. None: an online business or one that comes to the customer.", "items": location()}},
		},
	}
	raw, err := json.Marshal(s)
	if err != nil {
		panic(err)
	}
	return raw
}
