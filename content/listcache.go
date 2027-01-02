package content

import (
	"slices"
	"sync"
	"time"
)

const (
	listCacheMaxEntries = 128
	listCacheTTL        = 60 * time.Second
)

type listCacheKey struct {
	siteID int64
	typ    string
	locale string
}

type listCacheEntry struct {
	entries    []Entry
	hasFilters bool
	filters    []ListingFilterGroup
	at         time.Time
}

// listCache holds bounded in-memory snapshots of sorted live entry lists and taxonomy filter groups per
// (site, type, locale) so repeated uncached GET requests with query strings do not hammer the database.
// Invalidations bump epoch so an in-flight read cannot store stale data.
type listCache struct {
	mu    sync.RWMutex
	items map[listCacheKey]*listCacheEntry
	epoch uint64
}

func newListCache() *listCache {
	return &listCache{items: map[listCacheKey]*listCacheEntry{}}
}

func (c *listCache) begin() uint64 {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.epoch
}

func (c *listCache) getEntries(k listCacheKey, now time.Time) ([]Entry, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	e, ok := c.items[k]
	if !ok || now.Sub(e.at) > listCacheTTL {
		return nil, false
	}
	return e.entries, true
}

func (c *listCache) putEntries(k listCacheKey, entries []Entry, now time.Time, epoch uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.epoch != epoch {
		return
	}
	if len(c.items) >= listCacheMaxEntries {
		if _, exists := c.items[k]; !exists {
			c.evictOldest(now)
		}
	}
	prev := c.items[k]
	if prev != nil && now.Sub(prev.at) <= listCacheTTL {
		prev.entries = slices.Clone(entries)
		prev.at = now
		return
	}
	c.items[k] = &listCacheEntry{entries: slices.Clone(entries), at: now}
}

func (c *listCache) getFilters(k listCacheKey, now time.Time) ([]ListingFilterGroup, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	e, ok := c.items[k]
	if !ok || !e.hasFilters || now.Sub(e.at) > listCacheTTL {
		return nil, false
	}
	return e.filters, true
}

func (c *listCache) putFilters(k listCacheKey, filters []ListingFilterGroup, now time.Time, epoch uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.epoch != epoch {
		return
	}
	e, ok := c.items[k]
	if !ok {
		return // entries must exist in the snapshot first
	}
	e.filters = slices.Clone(filters)
	e.hasFilters = true
}

func (c *listCache) dropSite(siteID int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.epoch++
	if siteID == 0 {
		clear(c.items)
		return
	}
	for k := range c.items {
		if k.siteID == siteID {
			delete(c.items, k)
		}
	}
}

func (c *listCache) dropType(siteID int64, typ string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.epoch++
	for k := range c.items {
		if (siteID == 0 || k.siteID == siteID) && (typ == "" || k.typ == typ) {
			delete(c.items, k)
		}
	}
}

// evictOldest removes expired entries first, else drops the single oldest entry. Caller holds c.mu.
func (c *listCache) evictOldest(now time.Time) {
	var oldestKey listCacheKey
	var oldestAt time.Time
	first := true
	expired := false
	for k, e := range c.items {
		if now.Sub(e.at) > listCacheTTL {
			delete(c.items, k)
			expired = true
			continue
		}
		if first || e.at.Before(oldestAt) {
			oldestKey, oldestAt, first = k, e.at, false
		}
	}
	if !expired && !first {
		delete(c.items, oldestKey)
	}
}
