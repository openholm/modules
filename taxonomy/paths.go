package taxonomy

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/uptrace/bun"

	"openholm.com/core/rendercache"
	"openholm.com/modules/content"
)

// PathMode is how the address of a term is built below the vocabulary's base, a choice of the using module.
type PathMode string

const (
	// Flat: the term's own slug, "/generics".
	Flat PathMode = "flat"
	// Nested: the slugs of its ancestors, then its own, "/tutorials/go/generics".
	Nested PathMode = "nested"
)

// TermPath is the address of term doc in locale below the vocabulary's base (where the using module serves its
// term pages, e.g. "/blog/category"), with a leading slash: "/generics" flat, "/tutorials/go/generics" nested. An
// ancestor without a live row in locale gives its default-language slug; one with no live row there either is left
// out, as views leave it out. False when the term has no live row in locale (no page there), is in the trash, or is
// unknown. The render is tagged with the vocabulary and the term.
func (m *Module) TermPath(ctx context.Context, siteID int64, vocab, doc, locale string, mode PathMode) (string, bool) {
	rendercache.Tag(ctx, "taxonomy:"+vocab, "doc:"+doc)
	f, err := m.open(ctx, siteID, vocab)
	if err != nil {
		if !errors.Is(err, ErrNotFound) {
			slog.ErrorContext(ctx, "taxonomy: term path", "vocabulary", vocab, "doc", doc, "err", err)
		}
		return "", false
	}
	return f.path(doc, locale, mode)
}

// ResolvePath finds the term at rest, the part of a request path below the vocabulary's base (chi's "*" parameter),
// in locale. The term is the one whose live slug in locale is the last segment (an old slug of a live term is
// followed through content's slug history); the rest of the path is not trusted. canonical is the term's TermPath:
// when it is not "/"+rest the caller answers 301 to it. ErrNotFound when no live term has that slug. The render is
// tagged with the vocabulary (a term published at that address later drops it) and the term found.
func (m *Module) ResolvePath(ctx context.Context, siteID int64, vocab, locale, rest string, mode PathMode) (doc, canonical string, err error) {
	segs := strings.Split(strings.Trim(rest, "/"), "/")
	for _, s := range segs {
		if !content.ValidSlug(s) { // also rejects "" and so an empty path; checked before any database query
			return "", "", ErrNotFound
		}
	}
	v, ok := m.vocabulary(vocab)
	if !ok {
		return "", "", ErrNotFound
	}
	rendercache.Tag(ctx, "taxonomy:"+vocab)
	f, err := m.open(ctx, siteID, vocab)
	if err != nil {
		return "", "", err
	}
	slug := segs[len(segs)-1]
	doc, ok = f.byLiveSlug(slug, locale)
	if !ok {
		target, moved := m.content.Redirect(ctx, siteID, v.Type(), locale, slug)
		if !moved {
			return "", "", ErrNotFound
		}
		if doc, ok = f.byLiveSlug(target, locale); !ok {
			return "", "", ErrNotFound
		}
	}
	rendercache.Tag(ctx, "doc:"+doc)
	canonical, ok = f.path(doc, locale, mode)
	if !ok {
		return "", "", ErrNotFound
	}
	return doc, canonical, nil
}

// byLiveSlug finds the term whose live row in locale has slug.
func (f *forest) byLiveSlug(slug, locale string) (string, bool) {
	for _, t := range f.terms {
		if r, ok := t.rows[locale]; ok && r.liveSlug == slug {
			return t.doc, true
		}
	}
	return "", false
}

// path builds the address of doc in locale (see TermPath).
func (f *forest) path(doc, locale string, mode PathMode) (string, bool) {
	t, ok := f.terms[doc]
	if !ok {
		return "", false
	}
	own := t.rows[locale].liveSlug
	if own == "" {
		return "", false
	}
	var b strings.Builder
	if mode == Nested {
		for _, a := range f.ancestors(doc) {
			if s, ok := f.segment(a, locale); ok {
				b.WriteString("/" + s)
			}
		}
	}
	b.WriteString("/" + own)
	return b.String(), true
}

// segment is the slug of ancestor doc in a path in locale: its live slug there, else its live slug in the default
// language. False when it has neither: a live view skips it (forest.pick), so its draft slug never shows in public.
func (f *forest) segment(doc, locale string) (string, bool) {
	t := f.terms[doc]
	l, ok := f.pick(t, locale, true)
	if !ok {
		return "", false
	}
	return t.rows[l].liveSlug, true
}

// pathBase is the address of v's term pages without the term: Path("") without its trailing slash.
func pathBase(v Vocabulary) string { return strings.TrimSuffix(v.Path(""), "/") }

// sitemapPath is the content TypeDef.SitemapPath of the terms of v (which has a Path): Path(slug) in Flat mode, base
// + TermPath(…, Nested) in Nested mode. ok is false for a term whose page would be empty in e's language: no live
// entry there linked to it or to a term below it (the entries EntriesOf lists), so the sitemap lists no empty term
// page; and for a term not found.
func (m *Module) sitemapPath(v Vocabulary) func(ctx context.Context, siteID int64, e content.Entry) (string, bool) {
	return func(ctx context.Context, siteID int64, e content.Entry) (string, bool) {
		f, err := m.open(ctx, siteID, v.Name)
		if err != nil {
			if !errors.Is(err, ErrNotFound) {
				slog.ErrorContext(ctx, "taxonomy: sitemap path", "vocabulary", v.Name, "doc", e.DocID, "err", err)
			}
			return "", false
		}
		if _, ok := f.terms[e.DocID]; !ok {
			return "", false
		}
		has, err := m.hasLiveEntries(ctx, siteID, v.Name, append([]string{e.DocID}, f.descendants(e.DocID)...), e.Locale)
		if err != nil {
			slog.ErrorContext(ctx, "taxonomy: sitemap path", "vocabulary", v.Name, "doc", e.DocID, "err", err)
			return "", false
		}
		if !has {
			return "", false
		}
		if v.Mode == nil || v.Mode(ctx, siteID) != Nested {
			return v.Path(e.Slug), true
		}
		p, ok := f.path(e.DocID, e.Locale, Nested)
		if !ok {
			return "", false
		}
		return pathBase(v) + p, true
	}
}

// adminPaths is the content TypeDef.AdminPaths of the terms of v (which has a Mode): in Nested mode on the site, the
// address of each term by its draft slug below the slugs of its ancestors (as TermPath gives them: live ones only, in
// the row's language else the default one), from one load of the vocabulary; "" (the flat Path) in Flat mode and for
// a term not in the tree (in the trash).
func (m *Module) adminPaths(v Vocabulary) func(ctx context.Context, siteID int64, es []content.Entry) []string {
	return func(ctx context.Context, siteID int64, es []content.Entry) []string {
		out := make([]string, len(es))
		if v.Mode(ctx, siteID) != Nested {
			return out
		}
		f, err := m.open(ctx, siteID, v.Name)
		if err != nil {
			if !errors.Is(err, ErrNotFound) {
				slog.ErrorContext(ctx, "taxonomy: admin paths", "vocabulary", v.Name, "err", err)
			}
			return out
		}
		for i, e := range es {
			if _, ok := f.terms[e.DocID]; !ok || e.Slug == "" {
				continue
			}
			var b strings.Builder
			b.WriteString(pathBase(v))
			for _, a := range f.ancestors(e.DocID) {
				if s, ok := f.segment(a, e.Locale); ok {
					b.WriteString("/" + s)
				}
			}
			out[i] = b.String() + "/" + e.Slug
		}
		return out
	}
}

// hasLiveEntries reports whether an entry in locale outside the trash is linked by its live copy to one of the terms
// docs of vocab.
func (m *Module) hasLiveEntries(ctx context.Context, siteID int64, vocab string, docs []string, locale string) (bool, error) {
	var one int
	err := m.db.QueryRowContext(ctx,
		`SELECT 1 FROM taxonomy_links l JOIN content_entries c ON c.id = l.entry_id
		 WHERE l.site_id = ? AND l.vocabulary = ? AND l.term_doc IN (?) AND l.live = TRUE AND l.locale = ? AND c.trashed_at IS NULL
		 LIMIT 1`, siteID, vocab, bun.In(docs), locale).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("taxonomy: live entries of a term: %w", err)
	}
	return true, nil
}
