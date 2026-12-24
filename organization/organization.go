// Package organization is the organization module: the details of the business that publishes a site (type, legal
// details, phones, locations with addresses, opening hours and exceptions). The seo module puts them in the site's
// JSON-LD as an Organization or LocalBusiness; themes print them with the template func org and the Contacts block.
// It adds nothing unless the setting seo.publisher says the site is published by an organization.
package organization

import (
	"embed"
	"io/fs"
	"time"

	"openholm.com/core/module"
	"openholm.com/modules/content"
	"openholm.com/modules/seo"
)

// permManage edits the organization settings.
const permManage = "organization.manage"

//go:embed i18n/*.json
var publicFiles embed.FS

// now is the clock of the module; tests replace it.
var now = time.Now

// Module is the organization module.
type Module struct {
	content *content.Module
	r       module.Registrar
}

// New returns the organization module; c gives the blocks module its Contacts block.
func New(c *content.Module) *Module { return &Module{content: c} }

// Info implements module.Module. Bump Version by hand with a public change.
func (m *Module) Info() module.Info {
	return module.Info{
		Name: "organization", Version: "0.1.0",
		Description: "Business details, locations and opening hours for search engines and the theme",
		Requires:    map[string]string{"seo": ">=0.1.14", "blocks": ">=0.2.13", "content": ">=0.2.14"},
	}
}

// Register implements module.Module.
func (m *Module) Register(r module.Registrar) error {
	m.r = r
	r.Permission(module.Permission{ID: permManage, Label: "Edit business details, locations and opening hours", Group: "Organization"})
	// In the site's general settings, after Contact and social (20).
	r.Settings(module.SettingsGroup{
		ID: "organization", Label: "Organization", Perm: permManage, Order: 22, Section: module.SectionSiteGeneral,
		Schema: settingsSchema(), Check: check,
	})
	pub, err := fs.Sub(publicFiles, "i18n")
	if err != nil {
		return err
	}
	r.PublicStrings(pub)
	// The names are the module's own, so seo's per-site switch of the module applies to the contributions.
	seo.AddPublisher("organization", publisher)
	seo.AddNodes("organization", nodes)
	return nil
}
