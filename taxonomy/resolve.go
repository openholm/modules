package taxonomy

import (
	"context"
	"fmt"

	"openholm.com/core/site"
)

// ResolveResult is the answer of Resolve.
type ResolveResult struct {
	Docs    []string // term doc ids, one per name, in the order of names
	Created []string // the names that had no term (created, or would be with dryRun)
}

// Resolve finds or creates the terms named names (titles, or paths "a/b" in a tree vocabulary) in vocab for locale.
// Missing ones are created published, with a default-language row of the same title when locale is not the default.
// There is no permission check: the module that calls it checks the caller's access. dryRun writes nothing and gives
// "(new #n)" placeholders in Docs for the terms it would create. Errors: ErrNotFound for an unknown vocabulary, an
// *ambiguity for a name that matches several terms (nothing is written then), an error for a language the site does
// not have or an invalid name. A name given twice gives its doc twice, so Docs lines up with names.
func (m *Module) Resolve(ctx context.Context, s site.Site, vocab, locale string, names []string, by int64, dryRun bool) (ResolveResult, error) {
	v, ok := m.vocabulary(vocab)
	if !ok {
		return ResolveResult{}, ErrNotFound
	}
	if locale == "" {
		locale = s.DefaultLocale
	}
	if !s.HasLocale(locale) {
		return ResolveResult{}, fmt.Errorf("taxonomy: %q is not a language of the site", locale)
	}
	segs, err := parseNames(names, v.Tree)
	if err != nil {
		return ResolveResult{}, err
	}
	f, err := load(ctx, m.db, s.ID, v, s.DefaultLocale)
	if err != nil {
		return ResolveResult{}, fmt.Errorf("taxonomy: resolve terms: %w", err)
	}
	docs, missing, failed, err := planResolve(ctx, f, locale, segs)
	if err != nil {
		return ResolveResult{}, fmt.Errorf("taxonomy: name %q: %w", names[failed], err)
	}
	res := ResolveResult{Docs: docs, Created: []string{}}
	for _, i := range missing {
		res.Created = append(res.Created, names[i])
	}
	if dryRun || len(missing) == 0 {
		return res, nil
	}
	_, docs, failed, err = m.applyResolve(ctx, s, v, f, locale, segs, by, func(string) bool { return true })
	if err != nil {
		return ResolveResult{}, fmt.Errorf("taxonomy: name %q: %w", names[failed], err)
	}
	res.Docs = docs
	return res, nil
}

// planResolve resolves segs over a copy of f where a missing term is only a placeholder doc "(new #n)": an ambiguous
// name (also among the terms the call would create) fails before anything is written. It returns the doc of each name,
// the indexes of the names that had no term, and, with an error, the index of the name that failed.
func planResolve(ctx context.Context, f *forest, locale string, segs [][]string) (docs []string, missing []int, failed int, err error) {
	n := 0
	plan := &resolver{f: f.clone(), locale: locale, created: map[string]bool{},
		create: func(_ context.Context, rs *resolver, title, parent string) (string, error) {
			n++
			doc := fmt.Sprintf("(new #%d)", n)
			rs.f.placeholder(doc, title, locale, parent)
			return doc, nil
		}}
	docs = make([]string, len(segs))
	for i, s := range segs {
		before := len(plan.created)
		if docs[i], err = plan.ensure(ctx, s); err != nil {
			return nil, nil, i, err
		}
		if len(plan.created) > before {
			missing = append(missing, i)
		}
	}
	return docs, missing, 0, nil
}

// applyResolve resolves segs for real, creating the missing terms through createTerm (a parent before its child).
// live says whether a term created under the given parent goes live at once, else it is a draft. It returns the
// resolver, whose forest is current, and the doc of each name; with an error, the index of the name that failed.
func (m *Module) applyResolve(ctx context.Context, s site.Site, v Vocabulary, f *forest, locale string, segs [][]string, by int64, live func(parent string) bool) (*resolver, []string, int, error) {
	rs := &resolver{f: f, locale: locale, created: map[string]bool{},
		create: func(ctx context.Context, rs *resolver, title, parent string) (string, error) {
			e, err := m.createTerm(ctx, s, v, title, locale, parent, by, live(parent))
			if err != nil {
				return "", err
			}
			if rs.f, err = load(ctx, m.db, s.ID, v, s.DefaultLocale); err != nil {
				return "", err
			}
			return e.DocID, nil
		}}
	docs := make([]string, len(segs))
	for i, sg := range segs {
		var err error
		if docs[i], err = rs.ensure(ctx, sg); err != nil {
			return nil, nil, i, err
		}
	}
	return rs, docs, 0, nil
}
