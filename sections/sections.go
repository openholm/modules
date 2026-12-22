// Package sections defines blocks that are a whole section of a page each: the heading, the content and the link of the
// section are fields of one block. A theme draws each type with one template, so nothing is read out of the order of
// the blocks, and several themes can show the same page. The module has no tables, routes or settings.
package sections

import (
	"context"
	"embed"
	"io/fs"

	"openholm.com/core/module"
	"openholm.com/modules/content"
	"openholm.com/modules/forms"
	"openholm.com/modules/portfolio"
)

//go:embed templates/*.html
var templateFiles embed.FS

// Module is the sections module.
type Module struct {
	content   *content.Module
	portfolio *portfolio.Module
	forms     *forms.Module
}

// New returns the sections module: its blocks join the blocks of c, the projects come from p and the form of a page
// opening from f.
func New(c *content.Module, p *portfolio.Module, f *forms.Module) *Module {
	return &Module{content: c, portfolio: p, forms: f}
}

// Info implements module.Module. Bump Version by hand with a public change: below 1.0 an additive change is a patch
// (0.1.0 → 0.1.1) and a minor bump is breaking, since themes require "^0.Y" (= <0.(Y+1).0).
func (m *Module) Info() module.Info {
	return module.Info{
		Name: "sections", Version: "0.1.1", Description: "Whole page sections as single blocks: hero, services, projects, experience",
		Requires: map[string]string{"blocks": ">=0.2.11", "content": ">=0.2.11", "portfolio": ">=0.1.7", "forms": ">=0.1.9"},
	}
}

// Register implements module.Module.
func (m *Module) Register(r module.Registrar) error {
	sub, err := fs.Sub(templateFiles, "templates")
	if err != nil {
		return err
	}
	r.Templates(sub)
	for _, d := range m.defs() {
		if err := m.content.Blocks().Define(d); err != nil {
			return err
		}
	}
	return nil
}

// IsSection reports whether typ is one of the module's block types: a block that is a section of the page by itself.
func IsSection(typ string) bool {
	_, ok := sectionSchemas[typ]
	return ok
}

// prepareProjects adds .Data.projects to a showcase or projects block: the first live projects of the request
// language, as []portfolio.ProjectCard (empty for none).
func (m *Module) prepareProjects(ctx context.Context, data map[string]any) (map[string]any, error) {
	limit := defaultProjects
	if n, ok := data["limit"].(float64); ok && n >= 1 {
		limit = int(n)
	}
	data["projects"] = m.portfolio.Cards(ctx, limit)
	return data, nil
}

// prepareIntro replaces .Data.form of an intro block, the id of a form, by the form block's view (a blocks.View that a
// template prints with renderBlock); without a form the key is left out.
func (m *Module) prepareIntro(ctx context.Context, data map[string]any) (map[string]any, error) {
	id, ok := data["form"].(float64)
	delete(data, "form")
	if !ok {
		return data, nil
	}
	v, err := m.forms.BlockView(ctx, int64(id))
	if err != nil {
		return nil, err
	}
	data["form"] = v
	return data, nil
}
