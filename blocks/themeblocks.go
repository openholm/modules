package blocks

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"

	"openholm.com/core/module"
)

// Theme blocks: a theme declares block types next to the modules' ones. A site uses the module blocks and those of
// its active theme; a block of another compiled theme stays in the content, validated against its own schema, and is
// not rendered (Unavailable lists it for the editor).

// DefineThemes defines the blocks the compiled themes declare (module.Registrar.ThemeBlocks). A type a module or
// another theme already defines is an error.
func (m *Module) DefineThemes(sets []module.ThemeBlockSet) error {
	for _, set := range sets {
		for _, b := range set.Blocks {
			if prev, dup := m.defs[b.Type]; dup && prev.theme != "" {
				return fmt.Errorf("block type %q defined by theme %q and theme %q", b.Type, prev.theme, set.Theme)
			} else if dup {
				return fmt.Errorf("block type %q defined by theme %q and module \"blocks\"", b.Type, set.Theme)
			}
			d := Def{Type: b.Type, Label: b.Label, Icon: b.Icon, Group: b.Group, Schema: b.Schema, theme: set.Theme, themeName: cmp.Or(set.Name, set.Theme), Prepare: b.Prepare}
			if err := m.Define(d); err != nil {
				return fmt.Errorf("theme %q: %w", set.Theme, err)
			}
		}
	}
	return nil
}

// SchemasFor returns the block types a site with theme may use: the modules' and that theme's.
func (m *Module) SchemasFor(theme string) map[string]module.BlockSchema {
	out := map[string]module.BlockSchema{}
	for t, d := range m.defs {
		if d.theme == "" || d.theme == theme {
			out[t] = module.BlockSchema{Label: d.Label, Schema: json.RawMessage(d.Schema), Icon: d.Icon, Group: d.Group,
				Prepared: d.Prepare != nil || t == listingType, Kind: d.Kind}
		}
	}
	return out
}

// Unavailable returns, in order, the ids of the blocks of bs whose type belongs to a theme other than theme: kept
// in the content, not rendered on a site with theme. An unknown type is not listed.
func (m *Module) Unavailable(theme string, bs []Block) []string {
	var out []string
	for _, b := range bs {
		if m.otherTheme(theme, m.canonical(b).Type) != "" {
			out = append(out, b.ID)
		}
	}
	return out
}

// UnavailableFrom returns the name of the theme that declares b's type when that is a theme other than theme (the
// block is kept in the content, not rendered on a site with theme); "" for a module block, an unknown type or a
// block of theme.
func (m *Module) UnavailableFrom(theme string, b Block) string {
	typ := m.canonical(b).Type
	if m.otherTheme(theme, typ) == "" {
		return ""
	}
	return m.defs[typ].themeName
}

// Unknown reports whether b's type (deprecated names read as their replacements) is defined by no module and no
// compiled theme: the block is kept in the content as sent, and no site renders it.
func (m *Module) Unknown(b Block) bool {
	_, ok := m.schemas[m.canonical(b).Type]
	return !ok
}

// Unsupported reports whether b's type (deprecated names read as their replacements) is a module block type the theme
// does not render (theme.json supports): kept in the content, not offered, not rendered on a site with theme. A
// theme's own block type, the reference to a global block and an unknown type are never unsupported.
func (m *Module) Unsupported(theme string, b Block) bool {
	d, ok := m.defs[m.canonical(b).Type]
	return ok && d.theme == "" && d.Kind != module.BlockKindGlobal && !module.BlockSupported(m.supports[theme], d.Type)
}

// UnusedFields returns, sorted, the top-level data properties of b's type that the theme does not use (its supports
// list them; required ones and those marked "x-openholm-always" are always used); nil for a type it uses whole, one it
// does not support or a theme's own type.
func (m *Module) UnusedFields(theme string, b Block) []string {
	d, ok := m.defs[m.canonical(b).Type]
	if !ok || d.theme != "" {
		return nil
	}
	return module.UnusedBlockFields(m.supports[theme], d.Type, d.Schema)
}

// The InAll functions answer for every theme a site is shown in (Site.Themes: the current one first, then those of its
// theme test): what the editor offers, hides and reports. With one theme each equals its single-theme form.

// UnusedInAll returns, sorted, the data properties of b's type that none of themes uses, asked of those that render b;
// nil when none renders it.
func (m *Module) UnusedInAll(themes []string, b Block) []string {
	var out []string
	asked := false
	for _, th := range themes {
		if m.UnavailableFrom(th, b) != "" || m.Unsupported(th, b) {
			continue
		}
		names := m.UnusedFields(th, b)
		if asked {
			out = slices.DeleteFunc(out, func(n string) bool { return !slices.Contains(names, n) })
		} else {
			out, asked = slices.Clone(names), true
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// UnsupportedInAll reports whether b is a module block none of themes renders.
func (m *Module) UnsupportedInAll(themes []string, b Block) bool {
	return !slices.ContainsFunc(themes, func(th string) bool { return !m.Unsupported(th, b) })
}

// UnavailableInAll returns the name of the theme that declares b's type when it is none of themes; "" otherwise.
func (m *Module) UnavailableInAll(themes []string, b Block) string {
	var name string
	for _, th := range themes {
		if name = m.UnavailableFrom(th, b); name == "" {
			return ""
		}
	}
	return name
}

// warnUnsupported logs once per site theme and block type that a module block the theme does not support was not
// rendered.
func (m *Module) warnUnsupported(theme, typ string) {
	if _, seen := m.warned.LoadOrStore("supports\x00"+theme+"\x00"+typ, true); !seen {
		slog.Warn("block not rendered by the theme (theme.json supports)", "theme", theme, "type", typ)
	}
}

// otherTheme is the theme that declares typ when it is not theme; "" for a module block, an unknown type or a
// block of theme.
func (m *Module) otherTheme(theme, typ string) string {
	if d, ok := m.defs[typ]; ok && d.theme != "" && d.theme != theme {
		return d.theme
	}
	return ""
}

// Deprecated names: a renamed block type or data field keeps working for at least one minor version. Validate,
// Check and Views read the old name as the new one, content writes the new one on the next save (Rewrite), and
// each old name met is logged once per site.

type deprecation struct{ replacement, since string }

// DeprecatedType keeps block type old working as replacement: since is the version that renamed it ("0.2.0").
// Misuse (old still defined, an unknown replacement, a second call for old) stops the start.
func (m *Module) DeprecatedType(old, replacement, since string) {
	if _, dup := m.oldTypes[old]; dup {
		m.depErrs = append(m.depErrs, fmt.Errorf("block type %q deprecated twice", old))
		return
	}
	if m.oldTypes == nil {
		m.oldTypes = map[string]deprecation{}
	}
	m.oldTypes[old] = deprecation{replacement, since}
}

// DeprecatedField keeps data field old of block type typ working as replacement. Misuse (an unknown type, the
// same name, a second call for the field) stops the start.
func (m *Module) DeprecatedField(typ, old, replacement, since string) {
	if _, dup := m.oldFields[typ][old]; dup {
		m.depErrs = append(m.depErrs, fmt.Errorf("field %q of block type %q deprecated twice", old, typ))
		return
	}
	if m.oldFields == nil {
		m.oldFields = map[string]map[string]deprecation{}
	}
	if m.oldFields[typ] == nil {
		m.oldFields[typ] = map[string]deprecation{}
	}
	m.oldFields[typ][old] = deprecation{replacement, since}
}

// checkDeprecations runs once every block type is defined (themes too).
func (m *Module) checkDeprecations() error {
	errs := slices.Clone(m.depErrs)
	for _, old := range slices.Sorted(maps.Keys(m.oldTypes)) {
		d := m.oldTypes[old]
		_, deprecated := m.oldTypes[d.replacement]
		switch {
		case d.since == "":
			errs = append(errs, fmt.Errorf("deprecated block type %q: since is required", old))
		case m.Known(old):
			errs = append(errs, fmt.Errorf("deprecated block type %q is still defined", old))
		case !m.Known(d.replacement) || deprecated:
			errs = append(errs, fmt.Errorf("deprecated block type %q: replacement %q is not defined", old, d.replacement))
		}
	}
	for _, typ := range slices.Sorted(maps.Keys(m.oldFields)) {
		for _, old := range slices.Sorted(maps.Keys(m.oldFields[typ])) {
			d := m.oldFields[typ][old]
			switch {
			case !m.Known(typ):
				errs = append(errs, fmt.Errorf("deprecated field %q of block type %q: the type is not defined", old, typ))
			case d.since == "":
				errs = append(errs, fmt.Errorf("deprecated field %q of block type %q: since is required", old, typ))
			case old == d.replacement || d.replacement == "":
				errs = append(errs, fmt.Errorf("deprecated field %q of block type %q: replacement is the same name", old, typ))
			}
		}
	}
	return errors.Join(errs...)
}

// canonical is b with its deprecated type and data fields replaced by the current names.
func (m *Module) canonical(b Block) Block {
	b, _ = m.rename(b)
	return b
}

// rename is canonical with a note per deprecated name it replaced.
func (m *Module) rename(b Block) (Block, []string) {
	if m == nil {
		return b, nil
	}
	var notes []string
	if d, ok := m.oldTypes[b.Type]; ok {
		notes = append(notes, fmt.Sprintf("block type %q is deprecated since %s, use %q", b.Type, d.since, d.replacement))
		b.Type = d.replacement
	}
	fields := m.oldFields[b.Type]
	if len(fields) == 0 {
		return b, notes
	}
	note := func(old string) {
		d := fields[old]
		notes = append(notes, fmt.Sprintf("block field %q of %q is deprecated since %s, use %q", old, b.Type, d.since, d.replacement))
	}
	// Data that is not an object is left to validation.
	var data map[string]json.RawMessage
	if len(b.Data) > 0 && json.Unmarshal(b.Data, &data) == nil && data != nil {
		if renamed := renameFields(data, fields); len(renamed) > 0 {
			if raw, err := json.Marshal(data); err == nil {
				b.Data = raw
			}
			for _, old := range renamed {
				note(old)
			}
		}
	}
	copied := false
	for _, th := range slices.Sorted(maps.Keys(b.Themes)) {
		texts := maps.Clone(b.Themes[th])
		renamed := renameFields(texts, fields)
		if len(renamed) == 0 {
			continue
		}
		if !copied {
			b.Themes, copied = maps.Clone(b.Themes), true // the caller's maps stay as they are
		}
		b.Themes[th] = texts
		for _, old := range renamed {
			note(old)
		}
	}
	return b, notes
}

// renameFields moves the values of the deprecated names of obj to their replacements (a value already there stays)
// and returns, sorted, the old names it met.
func renameFields[V any](obj map[string]V, fields map[string]deprecation) []string {
	var met []string
	for _, old := range slices.Sorted(maps.Keys(fields)) {
		v, ok := obj[old]
		if !ok {
			continue
		}
		d := fields[old]
		if _, taken := obj[d.replacement]; !taken {
			obj[d.replacement] = v
		}
		delete(obj, old)
		met = append(met, old)
	}
	return met
}

// Rewrite replaces the deprecated type and data fields of b by their current names, logging each once per site,
// and reports whether it changed b. Content calls it on every save.
func (m *Module) Rewrite(siteID int64, b *Block) bool {
	nb, notes := m.rename(*b)
	m.logDeprecated(siteID, notes)
	*b = nb
	return len(notes) > 0
}

// logDeprecated logs each note once per site.
func (m *Module) logDeprecated(siteID int64, notes []string) {
	for _, n := range notes {
		if _, seen := m.logged.LoadOrStore(fmt.Sprintf("%d\x00%s", siteID, n), true); !seen {
			slog.Warn(n, "site", siteID)
		}
	}
}

// warnUnavailable logs once per site theme and block type that a block of another theme was not rendered.
func (m *Module) warnUnavailable(theme, typ, from string) {
	if _, seen := m.warned.LoadOrStore(theme+"\x00"+typ, true); !seen {
		slog.Warn("block from another theme not available with the current theme, not rendered",
			"theme", theme, "type", typ, "from", from)
	}
}
