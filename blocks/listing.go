package blocks

import (
	"context"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"openholm.com/core/module"
	"openholm.com/core/site"
)

// maxListingQuery is the maximum length (in runes) accepted for a search query or filter slug.
const maxListingQuery = 100

// ListQuery is a listing block's request for entries and available taxonomy filter options.
type ListQuery struct {
	Type       string            // content type ("blog.post")
	Limit      int               // items per page (1..48)
	Page       int               // 1-based page number (>= 1)
	Query      string            // trimmed search query, capped at maxListingQuery runes
	RawFilters map[string]string // unprefixed query params that may match attached taxonomy filter params
	Categories bool              // block enabled tree taxonomy filters
	Tags       bool              // block enabled flat taxonomy filters
	Paging     bool              // block enabled paging
	Search     bool              // block enabled text search
}

// ListResult is the result of ViewOptions.ListPage.
type ListResult struct {
	Items   []ListItem
	Total   int          // total matching items before paging
	Filters []ListFilter // available filter groups (Field, Param, Label, Tree, Selected, Options filled; blocks fills URLs)
}

// ListFilter is one taxonomy filter group rendered above a listing block.
type ListFilter struct {
	Field    string // content type field name ("category", "tags")
	Param    string // GET query parameter name (prefixed for 2+ listings, e.g. "category" or "l2_category")
	Label    string // human label ("Categories", "Tags")
	Tree     bool   // true for hierarchical categories, false for flat tags
	Selected string // currently selected term slug; "" when none
	AllURL   string // GET URL clearing this filter (resets page to 1, preserves other params)
	Options  []ListFilterOption
}

// ListFilterOption is one selectable term in a ListFilter.
type ListFilterOption struct {
	Slug   string
	Title  string
	Depth  int    // nesting depth for tree vocabularies (0 at top level)
	Count  int    // live eligible entries in this locale matching the term (or its subtree)
	Active bool   // currently selected
	URL    string // GET URL selecting (or toggling off, when active) this term
}

// ListPager is pagination state for a listing block.
type ListPager struct {
	Page  int    // 1-based current page
	Pages int    // total pages (>= 1)
	Total int    // total matching entries
	Prev  string // URL of previous page; "" on page 1
	Next  string // URL of next page; "" on last page (or past last)
}

// ListingParam is one hidden input in a listing block's GET search form.
type ListingParam struct {
	Name  string
	Value string
}

// ListingView is the template view for a listing block's controls, empty state and pagination (.Data.listing).
type ListingView struct {
	ID                string         // DOM id (block Anchor or "listing-<n>")
	Interactive       bool           // true when search, filters, paging, or reset is shown
	Active            bool           // true when search, any filter, or page > 1 is active on this listing
	Search            bool           // text search enabled
	Action            string         // GET form action URL (base path + #ID)
	QueryParam        string         // GET param name for search ("q", "l2_q", "<anchor>_q")
	Query             string         // current trimmed search query
	Hidden            []ListingParam // hidden inputs preserving active filters and other listings' params
	Filters           []ListFilter   // taxonomy filter groups with options and URLs
	ResetURL          string         // URL clearing all params of this listing; non-empty when Active
	Pager             *ListPager     // non-nil when paging is enabled and (Pages > 1 || Page > 1)
	Total             int            // total matching items
	EmptyText         string         // empty-state message when .Data.items is empty
	SearchLabel       string         // public string blocks.listing.search
	SearchPlaceholder string         // public string blocks.listing.searchPlaceholder
	SearchSubmit      string         // public string blocks.listing.searchSubmit
	AllLabel          string         // public string blocks.listing.all
	ResetLabel        string         // public string blocks.listing.reset
	PrevLabel         string         // public string blocks.listing.prev
	NextLabel         string         // public string blocks.listing.next
	PagesLabel        string         // public string blocks.listing.pages
	FiltersLabel      string         // public string blocks.listing.filters
}

// HasActiveListing reports whether any listing block in vs has an active visitor query (search, filter or page > 1).
// Page renderers pass this to seo.Page.NoIndex so filtered or paged listing URLs stay out of search indexes while
// keeping their canonical link on the clean page URL.
func HasActiveListing(vs []View) bool {
	for _, v := range vs {
		if v.Type != listingType {
			continue
		}
		if lv, _ := v.Data["listing"].(*ListingView); lv != nil && lv.Active {
			return true
		}
	}
	return false
}

// listing fills a listing block's view data (.Data.items and optional .Data.listing) and returns the resolved cover
// media refs in card order for LCP tracking.
func (m *Module) listing(ctx context.Context, b Block, data map[string]any, o ViewOptions) []*module.MediaRef {
	unused := m.UnusedFields(o.Theme, b)
	allowed := func(field string) bool { return !slices.Contains(unused, field) }

	typ, _ := data["type"].(string)
	limit := defaultListing
	if n, ok := data["limit"].(float64); ok && n >= 1 && n <= maxListing {
		limit = int(n)
	}
	useSearch := allowed("search") && boolVal(data["search"])
	useCategories := allowed("categories") && boolVal(data["categories"])
	useTags := allowed("tags") && boolVal(data["tags"])
	usePaging := allowed("paging") && boolVal(data["paging"])
	customEmpty := ""
	if allowed("empty") {
		if s, _ := data["empty"].(string); strings.TrimSpace(s) != "" {
			customEmpty = strings.TrimSpace(s)
		}
	}

	hasOptions := useSearch || useCategories || useTags || usePaging

	// Plain legacy listing without ListPage: use o.List directly and keep .Data.listing nil unless custom empty text applies.
	if o.ListPage == nil {
		var items []ListItem
		if o.List != nil && typ != "" {
			items = o.List(typ, limit)
		}
		cards, covers := resolveListCards(items, o.Media)
		data["items"] = cards
		if len(cards) == 0 && customEmpty != "" {
			data["listing"] = &ListingView{ID: b.Anchor, EmptyText: customEmpty}
		}
		return covers
	}

	// Non-interactive listing with ListPage: fast path, no query parsing, no controls wrapper.
	if !hasOptions {
		var res ListResult
		if typ != "" {
			res = o.ListPage(ListQuery{Type: typ, Limit: limit, Page: 1})
		}
		cards, covers := resolveListCards(res.Items, o.Media)
		data["items"] = cards
		if len(cards) == 0 && customEmpty != "" {
			data["listing"] = &ListingView{ID: b.Anchor, EmptyText: customEmpty}
		}
		return covers
	}

	// Interactive listing: allocate slot/prefix and parse GET parameters from the request.
	seq, prefix := listingSlot(ctx, b.Anchor)
	domID := b.Anchor
	if domID == "" {
		domID = "listing-" + strconv.Itoa(seq)
	}

	req := module.RequestFrom(ctx)
	rawQuery := url.Values{}
	basePath := ""
	if req != nil {
		rawQuery = cloneValues(req.URL.Query())
		if s, ok := site.FromContext(ctx); ok {
			basePath = site.PublicURL(s, site.LocaleFrom(ctx), req.URL.Path, false)
		} else {
			basePath = req.URL.Path
		}
	}

	qParam := prefix + "q"
	pageParam := prefix + "page"

	searchQuery := ""
	if useSearch {
		searchQuery = trimRunes(strings.TrimSpace(rawQuery.Get(qParam)), maxListingQuery)
	}
	pageNum := 1
	if usePaging {
		if n, ok := parsePageNum(rawQuery.Get(pageParam)); ok {
			pageNum = n
		}
	}

	rawFilters := map[string]string{}
	if useCategories || useTags {
		for k, vs := range rawQuery {
			if len(vs) == 0 || k == qParam || k == pageParam {
				continue
			}
			if prefix != "" && !strings.HasPrefix(k, prefix) {
				continue
			}
			unprefixed := strings.TrimPrefix(k, prefix)
			if unprefixed == "" {
				continue
			}
			if v := trimRunes(strings.TrimSpace(vs[0]), maxListingQuery); v != "" {
				rawFilters[unprefixed] = v
			}
		}
	}

	var res ListResult
	if typ != "" {
		res = o.ListPage(ListQuery{
			Type:       typ,
			Limit:      limit,
			Page:       pageNum,
			Query:      searchQuery,
			RawFilters: rawFilters,
			Categories: useCategories,
			Tags:       useTags,
			Paging:     usePaging,
			Search:     useSearch,
		})
	}

	cards, covers := resolveListCards(res.Items, o.Media)
	data["items"] = cards

	// Build prefixed filter groups with URLs.
	ownParams := map[string]bool{qParam: true, pageParam: true}
	anyFilterActive := false
	filters := make([]ListFilter, 0, len(res.Filters))
	for _, f := range res.Filters {
		param := prefix + f.Param
		ownParams[param] = true
		if f.Selected != "" {
			anyFilterActive = true
		}
		allURL := listingURL(basePath, domID, rawQuery, func(v url.Values) {
			v.Del(param)
			v.Del(pageParam)
		})
		opts := make([]ListFilterOption, len(f.Options))
		for i, opt := range f.Options {
			opt.Active = opt.Slug == f.Selected && f.Selected != ""
			if opt.Active {
				opt.URL = allURL
			} else {
				slug := opt.Slug
				opt.URL = listingURL(basePath, domID, rawQuery, func(v url.Values) {
					v.Set(param, slug)
					v.Del(pageParam)
				})
			}
			opts[i] = opt
		}
		f.Param = param
		f.AllURL = allURL
		f.Options = opts
		filters = append(filters, f)
	}

	pages := max(1, (res.Total+limit-1)/limit)
	active := searchQuery != "" || anyFilterActive || (usePaging && pageNum > 1)

	var pager *ListPager
	if usePaging && (pages > 1 || pageNum > 1) {
		p := &ListPager{Page: pageNum, Pages: pages, Total: res.Total}
		if pageNum > 1 {
			prev := min(pageNum-1, pages)
			p.Prev = listingURL(basePath, domID, rawQuery, func(v url.Values) {
				if prev <= 1 {
					v.Del(pageParam)
				} else {
					v.Set(pageParam, strconv.Itoa(prev))
				}
			})
		}
		if pageNum < pages {
			next := pageNum + 1
			p.Next = listingURL(basePath, domID, rawQuery, func(v url.Values) {
				v.Set(pageParam, strconv.Itoa(next))
			})
		}
		pager = p
	}

	resetURL := ""
	if active {
		resetURL = listingURL(basePath, domID, rawQuery, func(v url.Values) {
			for k := range ownParams {
				v.Del(k)
			}
		})
	}

	// Hidden inputs for the search form: preserve all query parameters except this listing's q and page.
	var hidden []ListingParam
	if useSearch {
		keys := make([]string, 0, len(rawQuery))
		for k := range rawQuery {
			if k == qParam || k == pageParam {
				continue
			}
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			for _, val := range rawQuery[k] {
				hidden = append(hidden, ListingParam{Name: k, Value: val})
			}
		}
	}

	interactive := useSearch || len(filters) > 0 || pager != nil || active
	emptyText := customEmpty
	if emptyText == "" && len(cards) == 0 {
		if active {
			emptyText = module.Text(ctx, "blocks.listing.empty")
		} else if interactive {
			emptyText = module.Text(ctx, "blocks.listing.emptyList")
		}
	}

	if !interactive && emptyText == "" {
		return covers
	}

	action := basePath
	if domID != "" {
		action += "#" + domID
	}

	data["listing"] = &ListingView{
		ID:                domID,
		Interactive:       interactive,
		Active:            active,
		Search:            useSearch,
		Action:            action,
		QueryParam:        qParam,
		Query:             searchQuery,
		Hidden:            hidden,
		Filters:           filters,
		ResetURL:          resetURL,
		Pager:             pager,
		Total:             res.Total,
		EmptyText:         emptyText,
		SearchLabel:       module.Text(ctx, "blocks.listing.search"),
		SearchPlaceholder: module.Text(ctx, "blocks.listing.searchPlaceholder"),
		SearchSubmit:      module.Text(ctx, "blocks.listing.searchSubmit"),
		AllLabel:          module.Text(ctx, "blocks.listing.all"),
		ResetLabel:        module.Text(ctx, "blocks.listing.reset"),
		PrevLabel:         module.Text(ctx, "blocks.listing.prev"),
		NextLabel:         module.Text(ctx, "blocks.listing.next"),
		PagesLabel:        module.Text(ctx, "blocks.listing.pages"),
		FiltersLabel:      module.Text(ctx, "blocks.listing.filters"),
	}
	return covers
}

func resolveListCards(items []ListItem, resolve module.MediaResolver) ([]ListCard, []*module.MediaRef) {
	cards := make([]ListCard, 0, len(items))
	var covers []*module.MediaRef
	for _, it := range items {
		c := ListCard{Title: it.Title, Description: it.Description, URL: it.URL, Fields: it.Fields}
		if it.Cover != nil && resolve != nil {
			if c.Cover = resolve(it.Cover); c.Cover != nil {
				covers = append(covers, c.Cover)
			}
		}
		cards = append(cards, c)
	}
	return cards, covers
}

func listingURL(basePath, domID string, base url.Values, mutate func(url.Values)) string {
	v := cloneValues(base)
	mutate(v)
	u := basePath
	if enc := v.Encode(); enc != "" {
		u += "?" + enc
	}
	if domID != "" {
		u += "#" + domID
	}
	return u
}

func cloneValues(in url.Values) url.Values {
	out := make(url.Values, len(in))
	for k, vs := range in {
		out[k] = slices.Clone(vs)
	}
	return out
}

func parsePageNum(raw string) (int, bool) {
	if raw == "" {
		return 0, false
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || strconv.Itoa(n) != raw {
		return 0, false
	}
	return n, true
}

func trimRunes(s string, max int) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	rs := []rune(s)
	return string(rs[:max])
}

func boolVal(v any) bool {
	b, _ := v.(bool)
	return b
}
