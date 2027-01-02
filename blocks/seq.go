package blocks

import (
	"context"
	"strconv"
	"sync"

	"openholm.com/core/module"
)

// seqKey is the context key of a render's *renderSeq.
type seqKey struct{}

// renderSeq counts, per key, the calls of the prepare steps of one Views call (one render of a page's blocks), and
// holds the pictures they name.
type renderSeq struct {
	mu           sync.Mutex
	seq          map[string]int      // Seq
	first        map[string]struct{} // FirstOnPage
	pics         []*module.MediaRef  // Pictures, since the last takePictures
	listCount    int                 // interactive listing blocks seen in this render
	listPrefixes map[string]struct{} // query parameter prefixes claimed by listing blocks in this render
}

// withSeq is ctx with a fresh count: Views hands it to the prepare steps of the blocks it renders.
func withSeq(ctx context.Context) context.Context {
	return context.WithValue(ctx, seqKey{}, &renderSeq{
		seq:          map[string]int{},
		first:        map[string]struct{}{},
		listPrefixes: map[string]struct{}{},
	})
}

// listingSlot allocates a 1-based sequence number and unique GET query parameter prefix for an interactive listing
// block in the current render. The first listing uses no prefix (""); subsequent listings use "<anchor>_" when anchor
// is non-empty and unclaimed, else "l<n>_".
func listingSlot(ctx context.Context, anchor string) (seq int, prefix string) {
	s, _ := ctx.Value(seqKey{}).(*renderSeq)
	if s == nil {
		return 1, ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.listCount++
	seq = s.listCount
	if seq == 1 {
		s.listPrefixes[""] = struct{}{}
		return 1, ""
	}
	if anchor != "" {
		cand := anchor + "_"
		if _, used := s.listPrefixes[cand]; !used {
			s.listPrefixes[cand] = struct{}{}
			return seq, cand
		}
	}
	for n := seq; ; n++ {
		cand := "l" + strconv.Itoa(n) + "_"
		if _, used := s.listPrefixes[cand]; !used {
			s.listPrefixes[cand] = struct{}{}
			return seq, cand
		}
	}
}

// Seq is the number of this call with key among the prepare steps (Def.Prepare) of one render: 1, 2, … in block
// order. A block numbers its element ids with it, so several blocks of one type on a page do not clash. Other keys
// count apart; outside a render (a ctx Views did not hand out) it is 1.
func Seq(ctx context.Context, key string) int {
	s, _ := ctx.Value(seqKey{}).(*renderSeq)
	if s == nil {
		return 1
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq[key]++
	return s.seq[key]
}

// FirstOnPage reports whether this is the first call with key among the prepare steps of one render: a block prints
// something the page needs once (its script tag) only then. It counts apart from Seq; outside a render it is true.
func FirstOnPage(ctx context.Context, key string) bool {
	s, _ := ctx.Value(seqKey{}).(*renderSeq)
	if s == nil {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, seen := s.first[key]; seen {
		return false
	}
	s.first[key] = struct{}{}
	return true
}

// Pictures names the pictures a prepare step (Def.Prepare) resolved itself, such as the covers of a list of projects,
// in the order its template shows them: they take part in the page's main-image mark (ViewOptions.LCP) at the block's
// place, as the media fields of the block's schema do by themselves. nil refs are fine; outside a render it does
// nothing.
func Pictures(ctx context.Context, refs ...*module.MediaRef) {
	s, _ := ctx.Value(seqKey{}).(*renderSeq)
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pics = append(s.pics, refs...)
}

// takePictures returns the pictures named since the last call.
func takePictures(ctx context.Context) []*module.MediaRef {
	s, _ := ctx.Value(seqKey{}).(*renderSeq)
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.pics
	s.pics = nil
	return out
}
