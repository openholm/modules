// Package profile is the profile module: who publishes a site, for search engines. A site published by a person
// describes them in its JSON-LD with a job title, a photo, skills and a country; the seo module merges these into the
// publisher through its extension point (seo.AddPublisher).
package profile

import (
	"encoding/json"
	"strings"

	"openholm.com/core/media"
	"openholm.com/core/module"
	"openholm.com/modules/seo"
)

// photoPreset is the preset of the photo: the focal point of the file keeps the face; JPEG, as the seo social image.
const photoPreset = "profile"

// settingsSchema is the "profile" settings group.
var settingsSchema = `{
  "type": "object", "title": "Profile",
  "description": "Who publishes this site, for search engines. Used when the site is published by a person (SEO defaults).",
  "additionalProperties": false,
  "properties": {
    "jobTitle": {"type": "object", "title": "Job title · per language", "x-openholm-locales": true,
      "additionalProperties": {"type": "string", "maxLength": 120}, "default": {},
      "description": "What the person does. Empty: the default language's title."},
    "photo": ` + media.Field(media.FieldOpts{Types: []string{media.KindImage}, Title: "Photo",
	Label: "A portrait; the focal point of the file stays in the frame"}) + `,
    "knowsAbout": {"type": "array", "title": "Skills and topics", "x-openholm-widget": "tags", "maxItems": 50, "default": [],
      "items": {"type": "string", "maxLength": 60}},
    "country": {"type": "string", "title": "Country", "pattern": "^$|^[A-Z]{2}$", "default": "",
      "description": "Two letters, ISO 3166-1: UA, PL, IL"}
  }
}`

// Module is the profile module.
type Module struct{}

// New returns the profile module.
func New() *Module { return &Module{} }

// Info implements module.Module. Bump Version by hand with a public change.
func (m *Module) Info() module.Info {
	return module.Info{
		Name: "profile", Version: "0.1.1", Description: "Who publishes the site: job title, photo, skills and country for search engines",
		Requires: map[string]string{"seo": ">=0.1.5"},
	}
}

// Register implements module.Module.
func (m *Module) Register(r module.Registrar) error {
	// In the Site search section, after the SEO defaults (25).
	r.Settings(module.SettingsGroup{
		ID: "profile", Label: "Profile", Perm: "site.settings", Order: 26, Section: module.SectionSiteSearch, Schema: json.RawMessage(settingsSchema),
	})
	r.Preset(photoPreset, "fill 600x600 jpeg q85")
	// The name is the module's own, so seo's per-site switch of the module applies to the contribution.
	seo.AddPublisher("profile", contribute)
	return nil
}

// contribute is the publisher contributor: the job title, photo, skills and country of a person. An organization gets
// nothing. Only non-empty values are returned: seo leaves out empty top-level values, not nested ones.
func contribute(p seo.Page, kind string) map[string]any {
	if kind != "Person" || p.Setting == nil {
		return nil
	}
	out := map[string]any{}
	if t := jobTitle(p.Setting("profile.jobTitle"), p.Locale, p.Site.DefaultLocale); t != "" {
		out["jobTitle"] = t
	}
	if img := seo.Image(p, p.Setting("profile.photo"), photoPreset).Object(); img != nil {
		out["image"] = img
	}
	if skills := skills(p.Setting("profile.knowsAbout")); len(skills) > 0 {
		out["knowsAbout"] = skills
	}
	if c, _ := p.Setting("profile.country").(string); strings.TrimSpace(c) != "" {
		out["address"] = map[string]any{"@type": "PostalAddress", "addressCountry": strings.TrimSpace(c)}
	}
	return out
}

// jobTitle is the title (the profile.jobTitle setting, {locale: title}) in locale, else in the default language.
func jobTitle(titles any, locale, fallback string) string {
	m, _ := titles.(map[string]any)
	for _, code := range []string{locale, fallback} {
		if s, _ := m[code].(string); strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

// skills are the non-blank items of the profile.knowsAbout setting, trimmed.
func skills(v any) []string {
	list, _ := v.([]any)
	var out []string
	for _, item := range list {
		if s, _ := item.(string); strings.TrimSpace(s) != "" {
			out = append(out, strings.TrimSpace(s))
		}
	}
	return out
}
