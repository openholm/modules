// Package forms is the forms module (M7b): form definitions and their admin API, the public form block with its
// no-JS submit and built-in anti-spam; the Inbox and the notifications are added on top of it.
package forms

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"net/http"
	"sync"
	"time"

	"github.com/uptrace/bun"

	"openholm.com/core/module"
	"openholm.com/core/notify"
	"openholm.com/modules/content"
	"openholm.com/modules/forms/migrations"
)

//go:embed strings/en.json
var stringFiles embed.FS

//go:embed i18n/*.json
var publicFiles embed.FS

//go:embed templates/*.html
var templateFiles embed.FS

// Permissions of the module, per site. Only Admin gets them by default (an owner has everything).
const (
	permManage = "forms.manage"
	permInbox  = "forms.inbox"
)

// Module is the forms module.
type Module struct {
	content *content.Module
	r       module.Registrar
	db      *bun.DB
	store   *Store
	keyMu   sync.Mutex
	key     []byte // signs the form tokens; see tokenKey
	guard   *Guard // set by Register: it counts on the database
	now     func() time.Time
	mail    notify.Mailer   // replaces the installation's mailer; tests only
	tg      notify.Telegram // replaces the installation's Telegram sender; tests only
}

// New returns the forms module; its block joins the blocks of c, and a form's page is found among c's entries.
func New(c *content.Module) *Module { return &Module{content: c, now: time.Now} }

// Info implements module.Module. Bump Version by hand with a public change: below 1.0 an additive change is a patch
// and a minor bump is breaking.
func (m *Module) Info() module.Info {
	return module.Info{
		Name: "forms", Version: "0.1.10", Description: "Forms, the Inbox and notifications",
		Requires: map[string]string{"blocks": ">=0.2.3", "content": ">=0.2.7"},
	}
}

// Register implements module.Module.
func (m *Module) Register(r module.Registrar) error {
	m.r, m.db = r, r.DB()
	m.store = NewStore(m.db)
	m.guard = NewGuard(m.db, m.tokenKey)
	r.Migrations(migrations.FS)
	r.Permission(module.Permission{ID: permManage, Label: "Build forms and set who gets notified", Group: "Forms", Defaults: []string{"site_owner"}})
	r.Permission(module.Permission{ID: permInbox, Label: "Read and sort form messages", Group: "Forms", Defaults: []string{"site_owner"}})
	// In Messages: Inbox, then Forms.
	r.AdminMenu(module.MenuItem{Section: module.SectionMessages, ID: "inbox", Label: "Inbox", Route: "/inbox", Perm: permInbox, Order: 55})
	// Forms are set up rarely: they live in the site's settings, next to Contact (Contact 20, Languages 30).
	r.AdminMenu(module.MenuItem{Section: module.SectionSiteGeneral, ID: "forms", Label: "Forms", Route: "/forms", Perm: permManage, Order: 25})
	r.Badge("inbox", func(ctx context.Context, siteID, _ int64) (int, string) { return m.unreadInbox(ctx, siteID), "/inbox" })
	r.API(m.registerAPI)
	registerTools(r)
	strs, err := fs.Sub(stringFiles, "strings")
	if err != nil {
		return err
	}
	r.Strings(strs)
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
	if err := m.defineBlock(m.content.Blocks()); err != nil {
		return err
	}
	r.PublicRoute(http.MethodPost, "/_forms/{id}", m.submit)
	m.defineJobs(r)
	return nil
}

// tokenKey returns the key that signs the form tokens: the installation's forms.key, shared by every copy of Openholm on
// the database. It lives in the database, which is not migrated yet when the module registers, so it is read on first
// use; an error is not remembered, the next request asks again.
func (m *Module) tokenKey() ([]byte, error) {
	m.keyMu.Lock()
	defer m.keyMu.Unlock()
	if m.key == nil {
		key, err := m.r.Secret("forms.key")
		if err != nil {
			return nil, fmt.Errorf("forms: token key: %w", err)
		}
		m.key = key
	}
	return m.key, nil
}
