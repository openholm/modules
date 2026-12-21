package taxonomy

import (
	"context"
	"sync"
)

// memoKey keys the per-request memo in a context.
type memoKey struct{}

// forestKey names one vocabulary of one site.
type forestKey struct {
	site  int64
	vocab string
}

// memo holds the whole-vocabulary loads of one request: the forests and the sites' default languages. Errors are
// not kept: the next call reads again.
type memo struct {
	mu      sync.Mutex
	forests map[forestKey]*forest
	locales map[int64]string // site -> default language
}

// WithMemo returns ctx with a memo of the whole-vocabulary loads: within it, the reads that load a vocabulary
// (TermsOf, Tree, TermPath, EntriesOf, ResolvePath, Children, Ancestors, Descendants, the terms' sitemap addresses)
// load it once per (site, vocabulary), the site lookup included, so a feed that calls TermsOf per post costs one
// load. Call it once per request, around reads only: a memo never sees what is written after the load (a Move, a
// term published meanwhile), so it must not outlive the request. On a ctx that already has one, it returns ctx.
// Without it every read loads as before.
func WithMemo(ctx context.Context) context.Context {
	if _, ok := ctx.Value(memoKey{}).(*memo); ok {
		return ctx
	}
	return context.WithValue(ctx, memoKey{}, &memo{forests: map[forestKey]*forest{}, locales: map[int64]string{}})
}

// memoOf returns the memo of ctx, nil without one.
func memoOf(ctx context.Context) *memo {
	mm, _ := ctx.Value(memoKey{}).(*memo)
	return mm
}

func (mm *memo) forest(k forestKey) (*forest, bool) {
	mm.mu.Lock()
	defer mm.mu.Unlock()
	f, ok := mm.forests[k]
	return f, ok
}

func (mm *memo) keepForest(k forestKey, f *forest) {
	mm.mu.Lock()
	defer mm.mu.Unlock()
	mm.forests[k] = f
}

func (mm *memo) locale(siteID int64) (string, bool) {
	mm.mu.Lock()
	defer mm.mu.Unlock()
	l, ok := mm.locales[siteID]
	return l, ok
}

func (mm *memo) keepLocale(siteID int64, l string) {
	mm.mu.Lock()
	defer mm.mu.Unlock()
	mm.locales[siteID] = l
}
