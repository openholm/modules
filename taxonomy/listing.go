package taxonomy

import (
	"context"
	"maps"

	"openholm.com/core/rendercache"
	"openholm.com/modules/content"
)

// listingFilters builds the taxonomy filter groups for listing blocks of content type typ in locale on siteID
// (live entries only). Registered with content.Module.SetTaxonomyListing during Register.
func (m *Module) listingFilters(ctx context.Context, siteID int64, typ, locale string) ([]content.ListingFilterGroup, error) {
	fields, ok := m.fieldsOf(typ)
	if !ok || len(fields) == 0 {
		return nil, nil
	}
	groups := make([]content.ListingFilterGroup, 0, len(fields))
	for _, f := range fields {
		v, ok := m.vocabulary(f.vocabulary)
		if !ok {
			continue
		}
		fr, err := m.open(ctx, siteID, f.vocabulary)
		if err != nil {
			return nil, err
		}
		m.tagListing(ctx, f.vocabulary)
		own, err := m.linkedEntries(ctx, siteID, f.vocabulary, locale, true)
		if err != nil {
			return nil, err
		}
		under := map[string]map[string]struct{}{}
		var collect func(doc string) map[string]struct{}
		collect = func(doc string) map[string]struct{} {
			set := map[string]struct{}{}
			for _, id := range own[doc] {
				set[id] = struct{}{}
			}
			for _, c := range fr.children[doc] {
				maps.Copy(set, collect(c.doc))
			}
			under[doc] = set
			return set
		}
		collect("")
		var terms []content.ListingFilterTerm
		var walk func(parent string, depth int)
		walk = func(parent string, depth int) {
			for _, c := range fr.children[parent] {
				x, ok := fr.view(c, locale, true)
				if !ok {
					walk(c.doc, depth)
					continue
				}
				rendercache.Tag(ctx, "doc:"+c.doc)
				terms = append(terms, content.ListingFilterTerm{
					Doc:      c.doc,
					Slug:     x.Slug,
					Title:    x.Title,
					Depth:    depth,
					EntryIDs: under[c.doc],
				})
				walk(c.doc, depth+1)
			}
		}
		walk("", 0)
		groups = append(groups, content.ListingFilterGroup{
			Field: f.name,
			Vocab: f.vocabulary,
			Label: v.Label,
			Tree:  v.Tree,
			Terms: terms,
		})
	}
	return groups, nil
}
