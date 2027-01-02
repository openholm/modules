package content

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"

	"openholm.com/core/rendercache"
	"openholm.com/core/site"
	"openholm.com/modules/blocks"
)

// ListingFilterGroup is one taxonomy vocabulary attached to a content type, with its live terms in a locale.
type ListingFilterGroup struct {
	Field string // content type field name ("category", "tags")
	Vocab string // vocabulary name ("blog_categories", "blog_tags")
	Label string // human label ("Categories", "Tags")
	Tree  bool   // true for hierarchical categories, false for flat tags
	Terms []ListingFilterTerm
}

// ListingFilterTerm is one live term of a vocabulary in a locale, with the live entry ids matching it (descendants
// included for tree vocabularies).
type ListingFilterTerm struct {
	Doc      string
	Slug     string
	Title    string
	Depth    int
	EntryIDs map[string]struct{}
}

// TaxonomyListingFunc reads the attached taxonomy filter groups of content type typ in locale on siteID (live entries
// only). Nil when the taxonomy module is not registered.
type TaxonomyListingFunc func(ctx context.Context, siteID int64, typ, locale string) ([]ListingFilterGroup, error)

// SetTaxonomyListing sets the source of taxonomy filter groups for listing blocks. The taxonomy module calls it during
// Register.
func (m *Module) SetTaxonomyListing(f TaxonomyListingFunc) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.taxListing = f
}

// DropListCache drops the cached listing snapshots of siteID (0 = every site). Called by taxonomy when terms, tree
// positions or entry links change.
func (m *Module) DropListCache(siteID int64) {
	if m.listCache != nil {
		m.listCache.dropSite(siteID)
	}
}

// dropListCacheType drops the cached listing snapshots of (siteID, typ); taxonomy term types drop the whole site
// because they affect every content type that picks from their vocabulary.
func (m *Module) dropListCacheType(siteID int64, typ string) {
	if m.listCache == nil {
		return
	}
	if strings.HasPrefix(typ, "taxonomy.") || typ == "" {
		m.listCache.dropSite(siteID)
		return
	}
	m.listCache.dropType(siteID, typ)
}

// ListPage serves a listing block on page e with filtering, text search and pagination (blocks.ViewOptions.ListPage).
// Entries of a type with an address are loaded in the type's sort order, excluding the current page and home page ("/").
// Uses per-request memoization (WithURLMemo) and the module's bounded listCache when rd.Listed is not overridden.
func (m *Module) ListPage(ctx context.Context, s site.Site, e Entry, rd Reads) func(q blocks.ListQuery) blocks.ListResult {
	customListed := rd.Listed != nil
	listed := rd.or(m).Listed
	return func(q blocks.ListQuery) blocks.ListResult {
		if !m.HasPath(q.Type) {
			return blocks.ListResult{}
		}
		rendercache.Tag(ctx, "type:"+q.Type)

		needsAll := q.Search || q.Categories || q.Tags || q.Paging
		var live []Entry
		var err error
		if customListed {
			reqLimit := 0
			if !needsAll {
				reqLimit = q.Limit + 2
			}
			live, err = listed(ctx, s.ID, q.Type, e.Locale, reqLimit)
		} else {
			live, err = m.cachedListed(ctx, s.ID, q.Type, e.Locale)
		}
		if err != nil {
			slog.ErrorContext(ctx, "content: listing", "type", q.Type, "err", err)
			rendercache.NoStore(ctx)
			return blocks.ListResult{}
		}

		// Filter out the page itself and the home page ("/").
		eligible := make([]Entry, 0, len(live))
		eligibleIDs := make(map[string]struct{}, len(live))
		for _, l := range live {
			path := m.Path(q.Type, l.Slug)
			if l.DocID == e.DocID || path == "/" {
				continue
			}
			eligible = append(eligible, l)
			eligibleIDs[l.ID] = struct{}{}
		}

		// Load and apply taxonomy filters when requested.
		var filters []blocks.ListFilter
		var allowedIDs map[string]struct{}
		emptyByFilter := false
		if q.Categories || q.Tags {
			groups, ferr := m.cachedFilters(ctx, s.ID, q.Type, e.Locale)
			if ferr != nil {
				slog.ErrorContext(ctx, "content: listing filters", "type", q.Type, "err", ferr)
				rendercache.NoStore(ctx)
			}
			// Collect field names of this type to avoid param collisions when singularizing ("tags" -> "tag").
			fieldNames := make(map[string]bool, len(groups))
			for _, g := range groups {
				fieldNames[g.Field] = true
			}
			for _, g := range groups {
				if (g.Tree && !q.Categories) || (!g.Tree && !q.Tags) {
					continue
				}
				rendercache.Tag(ctx, "taxonomy:"+g.Vocab)
				param := filterParamName(g.Field, fieldNames)
				selected := ""
				if q.RawFilters != nil {
					selected = q.RawFilters[param]
				}
				opts := make([]blocks.ListFilterOption, 0, len(g.Terms))
				var matchedTerm *ListingFilterTerm
				for i := range g.Terms {
					t := &g.Terms[i]
					rendercache.Tag(ctx, "doc:"+t.Doc)
					count := countEligible(t.EntryIDs, eligibleIDs)
					if t.Slug == selected && selected != "" {
						matchedTerm = t
					}
					if count == 0 {
						continue
					}
					opts = append(opts, blocks.ListFilterOption{
						Slug:  t.Slug,
						Title: t.Title,
						Depth: t.Depth,
						Count: count,
					})
				}
				if len(opts) == 0 && selected == "" {
					continue
				}
				filters = append(filters, blocks.ListFilter{
					Field:    g.Field,
					Param:    param,
					Label:    g.Label,
					Tree:     g.Tree,
					Selected: selected,
					Options:  opts,
				})
				if selected != "" {
					if matchedTerm == nil {
						emptyByFilter = true
					} else if !emptyByFilter {
						if allowedIDs == nil {
							allowedIDs = make(map[string]struct{}, len(matchedTerm.EntryIDs))
							for id := range matchedTerm.EntryIDs {
								allowedIDs[id] = struct{}{}
							}
						} else {
							for id := range allowedIDs {
								if _, ok := matchedTerm.EntryIDs[id]; !ok {
									delete(allowedIDs, id)
								}
							}
						}
					}
				}
			}
		}

		// Filter entries by taxonomy matches and search tokens.
		tokens := searchTokens(q.Query)
		filtered := make([]Entry, 0, len(eligible))
		if !emptyByFilter {
			for _, l := range eligible {
				if allowedIDs != nil {
					if _, ok := allowedIDs[l.ID]; !ok {
						continue
					}
				}
				if len(tokens) > 0 {
					title, desc := m.Describe(l)
					if !matchesTokens(title, desc, tokens) {
						continue
					}
				}
				filtered = append(filtered, l)
			}
		}

		total := len(filtered)
		limit := max(q.Limit, 1)
		var shown []Entry
		if q.Paging {
			page := max(q.Page, 1)
			from := (page - 1) * limit
			if from >= 0 && from < total {
				shown = filtered[from:min(from+limit, total)]
			}
		} else {
			shown = filtered[:min(limit, total)]
		}

		items := make([]blocks.ListItem, 0, len(shown))
		for _, l := range shown {
			rendercache.Tag(ctx, "doc:"+l.DocID)
			title, desc := m.Describe(l)
			var fields map[string]any
			_ = json.Unmarshal(l.Fields, &fields)
			cover, _ := fields["cover"].(map[string]any)
			items = append(items, blocks.ListItem{
				Title:       title,
				Description: desc,
				Cover:       cover,
				Fields:      fields,
				URL:         site.PublicURL(s, e.Locale, m.Path(q.Type, l.Slug), false),
			})
		}
		return blocks.ListResult{Items: items, Total: total, Filters: filters}
	}
}

func (m *Module) cachedListed(ctx context.Context, siteID int64, typ, locale string) ([]Entry, error) {
	k := listCacheKey{siteID: siteID, typ: typ, locale: locale}
	if memo, _ := ctx.Value(urlMemoKey{}).(*urlMemo); memo != nil {
		if entries, ok := memo.getListed(k); ok {
			return entries, nil
		}
	}
	now := m.now()
	if m.listCache != nil {
		if entries, ok := m.listCache.getEntries(k, now); ok {
			if memo, _ := ctx.Value(urlMemoKey{}).(*urlMemo); memo != nil {
				memo.putListed(k, entries)
			}
			return entries, nil
		}
	}
	var epoch uint64
	if m.listCache != nil {
		epoch = m.listCache.begin()
	}
	entries, err := m.Listed(ctx, siteID, typ, locale, 0)
	if err != nil {
		return nil, err
	}
	if m.listCache != nil {
		m.listCache.putEntries(k, entries, m.now(), epoch)
	}
	if memo, _ := ctx.Value(urlMemoKey{}).(*urlMemo); memo != nil {
		memo.putListed(k, entries)
	}
	return entries, nil
}

func (m *Module) cachedFilters(ctx context.Context, siteID int64, typ, locale string) ([]ListingFilterGroup, error) {
	m.mu.RLock()
	fn := m.taxListing
	m.mu.RUnlock()
	if fn == nil {
		return nil, nil
	}
	k := listCacheKey{siteID: siteID, typ: typ, locale: locale}
	if memo, _ := ctx.Value(urlMemoKey{}).(*urlMemo); memo != nil {
		if groups, ok := memo.getFilters(k); ok {
			return groups, nil
		}
	}
	now := m.now()
	if m.listCache != nil {
		if groups, ok := m.listCache.getFilters(k, now); ok {
			if memo, _ := ctx.Value(urlMemoKey{}).(*urlMemo); memo != nil {
				memo.putFilters(k, groups)
			}
			return groups, nil
		}
	}
	var epoch uint64
	if m.listCache != nil {
		epoch = m.listCache.begin()
	}
	groups, err := fn(ctx, siteID, typ, locale)
	if err != nil {
		return nil, err
	}
	if m.listCache != nil {
		m.listCache.putFilters(k, groups, m.now(), epoch)
	}
	if memo, _ := ctx.Value(urlMemoKey{}).(*urlMemo); memo != nil {
		memo.putFilters(k, groups)
	}
	return groups, nil
}

// filterParamName picks a readable GET parameter name for an attached taxonomy field ("tags" -> "tag",
// "categories" -> "category" when there is no collision; otherwise the field name itself).
func filterParamName(field string, all map[string]bool) string {
	switch field {
	case "tags":
		if !all["tag"] {
			return "tag"
		}
	case "categories":
		if !all["category"] {
			return "category"
		}
	}
	return field
}

func countEligible(ids, eligible map[string]struct{}) int {
	n := 0
	for id := range ids {
		if _, ok := eligible[id]; ok {
			n++
		}
	}
	return n
}

func searchTokens(q string) []string {
	if q == "" {
		return nil
	}
	return strings.Fields(strings.ToLower(q))
}

func matchesTokens(title, desc string, tokens []string) bool {
	haystack := strings.ToLower(title + " " + desc)
	for _, tok := range tokens {
		if !strings.Contains(haystack, tok) {
			return false
		}
	}
	return true
}
