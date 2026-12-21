package blog

import (
	"context"
	"errors"
	"log/slog"

	"openholm.com/core/rendercache"
	"openholm.com/core/site"
	"openholm.com/modules/content"
	"openholm.com/modules/taxonomy"
)

// relatedCount is how many related posts a post page shows.
const relatedCount = 3

// related are at most n posts to show under post (its live copy, or its draft in a preview), completed as cards:
// the posts its related field chooses, in their order, then the posts taxonomy.Related finds (most shared tags and
// categories, then newest). Only posts live in post's language, never post itself or one twice.
func (m *Module) related(ctx context.Context, s site.Site, post content.Entry, n int) []PostCard {
	all := m.posts(ctx, s, post.Locale)
	byDoc := make(map[string]PostCard, len(all))
	byID := make(map[string]PostCard, len(all))
	for _, c := range all {
		byDoc[c.entry.DocID], byID[c.entry.ID] = c, c
	}
	seen := map[string]bool{post.DocID: true}
	var out []PostCard
	add := func(c PostCard, ok bool) {
		if ok && !seen[c.entry.DocID] && len(out) < n {
			seen[c.entry.DocID] = true
			out = append(out, c)
		}
	}
	chosen := refIDs(decodeFields(post.Fields)["related"])
	for _, doc := range chosen {
		add(byDoc[doc], byDoc[doc].entry.ID != "")
	}
	if len(out) < n {
		// Enough for n after skipping the chosen ones it may repeat.
		ids, err := m.tax.Related(ctx, s.ID, post.ID, n+len(chosen))
		if err != nil && !errors.Is(err, taxonomy.ErrNotFound) {
			slog.ErrorContext(ctx, "blog: related posts", "entry", post.ID, "err", err)
			rendercache.NoStore(ctx)
		}
		for _, id := range ids {
			c, ok := byID[id]
			add(c, ok)
		}
	}
	return m.cards(ctx, s, out)
}

// refIDs are the document ids of a reference field's list value; none for another value.
func refIDs(v any) []string {
	list, _ := v.([]any)
	var out []string
	for _, x := range list {
		if s, ok := x.(string); ok && s != "" {
			out = append(out, s)
		}
	}
	return out
}
