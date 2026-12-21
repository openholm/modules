package taxonomy

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"openholm.com/core/events"
	"openholm.com/core/module"
	"openholm.com/core/site"
	"openholm.com/core/slug"
)

// slugMax caps the length of a generated term address.
const slugMax = 80

// createTerm adds a term titled title to v on site s as person by, for the admin picker and the MCP resolve: a row
// in the site's default language and, when locale differs, one in locale (a copy, so with the same title); both are
// published when publish, else drafts. A parent ("" = the top level) must be a term of v outside the trash; the new
// term goes under it unplaced. Content announces nothing itself, so the content events go out here, after each
// write, as the core admin API sends them. It returns the row in locale.
func (m *Module) createTerm(ctx context.Context, s site.Site, v Vocabulary, title, locale, parent string, by int64, publish bool) (module.Entry, error) {
	if parent != "" {
		if !v.Tree {
			return module.Entry{}, ErrFlat
		}
		f, err := load(ctx, m.db, s.ID, v, s.DefaultLocale)
		if err != nil {
			return module.Entry{}, err
		}
		if _, ok := f.terms[parent]; !ok {
			return module.Entry{}, ErrNotFound
		}
	}
	coll := m.content.Collection(v.Type())
	fields, err := json.Marshal(map[string]string{"title": title})
	if err != nil {
		return module.Entry{}, err
	}
	base := slug.Make(title, slugMax)
	if base == "" {
		base = "term" // a title with nothing to spell
	}
	e, err := m.createRow(ctx, coll, s.ID, v, s.DefaultLocale, base, fields, by)
	if err != nil {
		return module.Entry{}, err
	}
	if e, err = m.settle(ctx, coll, s.ID, v, e, by, publish); err != nil {
		return module.Entry{}, err
	}
	out := e
	if locale != s.DefaultLocale {
		tr, err := coll.Translate(ctx, s.ID, e.ID, locale, "copy", by)
		if err != nil {
			return module.Entry{}, fmt.Errorf("taxonomy: create term in %s: %w", locale, err)
		}
		if out, err = m.settle(ctx, coll, s.ID, v, tr, by, publish); err != nil {
			return module.Entry{}, err
		}
	}
	if parent != "" {
		if err := m.Move(ctx, s.ID, v.Name, e.DocID, parent, -1); err != nil {
			return module.Entry{}, err
		}
	}
	return out, nil
}

// createRow creates the draft of a new term in the default language locale at the first free address of base,
// base-2, base-3…
func (m *Module) createRow(ctx context.Context, coll module.Collection, siteID int64, v Vocabulary, locale, base string, fields json.RawMessage, by int64) (module.Entry, error) {
	for n := 1; n <= 100; n++ {
		slug := base
		if n > 1 {
			slug = fmt.Sprintf("%s-%d", base, n)
		}
		var one int
		err := m.db.QueryRowContext(ctx,
			`SELECT 1 FROM content_entries WHERE site_id = ? AND type = ? AND locale = ? AND (slug = ? OR published_slug = ?)
			   AND trashed_at IS NULL`, siteID, v.Type(), locale, slug, slug).Scan(&one)
		if err == nil {
			continue
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return module.Entry{}, fmt.Errorf("taxonomy: create term: %w", err)
		}
		e, err := coll.Create(ctx, module.SaveInput{SiteID: siteID, Locale: locale, Slug: slug, Fields: fields, By: by})
		var ve module.ValidationError
		if errors.As(err, &ve) && len(ve.Errors) == 1 && ve.Errors[0].Pointer == "/slug" {
			continue // reserved, the address of a language, or taken meanwhile
		}
		return e, err
	}
	return module.Entry{}, fmt.Errorf("taxonomy: create term: no free address for %q", base)
}

// settle announces the new row e and, when publish, publishes it and announces that.
func (m *Module) settle(ctx context.Context, coll module.Collection, siteID int64, v Vocabulary, e module.Entry, by int64, publish bool) (module.Entry, error) {
	m.emit(ctx, events.ContentSaved, siteID, v, e)
	if !publish {
		return e, nil
	}
	e, err := coll.Publish(ctx, siteID, e.ID, e.Version, "", by)
	if err != nil {
		return module.Entry{}, fmt.Errorf("taxonomy: publish term: %w", err)
	}
	m.emit(ctx, events.ContentPublished, siteID, v, e)
	return e, nil
}

// emit announces a change of term row e the way the core admin API does after its writes.
func (m *Module) emit(ctx context.Context, name string, siteID int64, v Vocabulary, e module.Entry) {
	m.r.Publish(ctx, events.Event{Name: name, SiteID: siteID, Type: v.Type(), Doc: e.DocID, Entry: e.ID, Locale: e.Locale})
}

// resolve finds the term named segs in locale: a title, or in a tree the titles of its nearest ancestors then its
// own. One match is doc. None: doc is "", and cands holds the matches of the longest prefix of segs when more than
// one term matches it (a parent that would be ambiguous). Several matches are cands.
func (f *forest) resolve(segs []string, locale string) (doc string, cands []string) {
	switch c := f.match(segs, locale); len(c) {
	case 1:
		return c[0], nil
	case 0:
	default:
		return "", c
	}
	for k := len(segs) - 1; k >= 1; k-- {
		if c := f.match(segs[:k], locale); len(c) > 1 {
			return "", c
		} else if len(c) == 1 {
			break
		}
	}
	return "", nil
}

// match lists, in tree order, the terms whose title in locale is the last of segs and whose nearest ancestors' titles
// are the others, case ignored. The title in locale is the one the admin shows: that language's draft, else the
// default language's.
func (f *forest) match(segs []string, locale string) []string {
	n := len(segs)
	var out []string
	for _, doc := range f.descendants("") {
		if !strings.EqualFold(f.title(doc, locale), segs[n-1]) {
			continue
		}
		anc := f.ancestors(doc)
		if len(anc) < n-1 {
			continue
		}
		ok := true
		for i, a := range anc[len(anc)-(n-1):] {
			if !strings.EqualFold(f.title(a, locale), segs[i]) {
				ok = false
				break
			}
		}
		if ok {
			out = append(out, doc)
		}
	}
	return out
}

// title is the draft title of doc a view in locale shows, spaces collapsed.
func (f *forest) title(doc, locale string) string {
	t := f.terms[doc]
	l, ok := f.pick(t, locale, false)
	if !ok {
		return ""
	}
	return strings.Join(strings.Fields(t.rows[l].title), " ")
}

// fullPath is the titles of doc's ancestors and its own in locale, joined by " › ".
func (f *forest) fullPath(doc, locale string) string {
	parts := []string{}
	for _, a := range f.ancestors(doc) {
		parts = append(parts, f.title(a, locale))
	}
	return strings.Join(append(parts, f.title(doc, locale)), " › ")
}

// resolver turns names into terms, creating the missing ones (a parent before its child) through create, which
// keeps f current. A resolve call runs it twice: first over a copy of the forest where create only adds a
// placeholder (the plan: it finds every ambiguity, also one between terms the call itself would create, before any
// write), then for real.
type resolver struct {
	f       *forest
	locale  string
	create  func(ctx context.Context, rs *resolver, title, parent string) (string, error)
	created map[string]bool // docs created by the call
}

// ambiguity is the error of a name that matches several terms (cands, with their full paths).
type ambiguity struct{ cands, paths []string }

func (a *ambiguity) Error() string {
	return fmt.Sprintf("taxonomy: the name matches %d terms: %s", len(a.cands), strings.Join(a.paths, "; "))
}

// ensure returns the term named segs (see forest.resolve), creating it and its missing ancestors; an *ambiguity when
// the name or a prefix of it matches several terms.
func (rs *resolver) ensure(ctx context.Context, segs []string) (string, error) {
	doc, cands := rs.f.resolve(segs, rs.locale)
	if len(cands) > 1 {
		a := &ambiguity{cands: cands}
		for _, c := range cands {
			a.paths = append(a.paths, rs.f.fullPath(c, rs.locale))
		}
		return "", a
	}
	if doc != "" {
		return doc, nil
	}
	parent := ""
	if len(segs) > 1 {
		p, err := rs.ensure(ctx, segs[:len(segs)-1])
		if err != nil {
			return "", err
		}
		parent = p
	}
	doc, err := rs.create(ctx, rs, segs[len(segs)-1], parent)
	if err != nil {
		return "", err
	}
	rs.created[doc] = true
	return doc, nil
}

// clone copies f so terms can be added to the copy alone.
func (f *forest) clone() *forest {
	c := &forest{def: f.def, terms: maps.Clone(f.terms), children: map[string][]*term{}}
	for k, list := range f.children {
		c.children[k] = slices.Clone(list)
	}
	return c
}

// placeholder adds to f a term a resolve call would create: titled title in the default language and in locale,
// under parent, last among its siblings.
func (f *forest) placeholder(doc, title, locale, parent string) {
	r := termRow{title: title}
	t := &term{doc: doc, parent: parent, title: title, rows: map[string]termRow{f.def: r, locale: r}}
	f.terms[doc] = t
	f.children[parent] = append(f.children[parent], t)
}
