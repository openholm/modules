package globals

import (
	"context"
	"errors"
	"log/slog"

	"openholm.com/core/rendercache"
	"openholm.com/core/site"
	"openholm.com/modules/blocks"
	"openholm.com/modules/content"
)

// liveBlocks gives the blocks global block doc shows on a page in locale on site s (content.GlobalsFunc): its live
// blocks in that language, else in the site's default language; none when it is not live in either (a draft, trashed,
// gone). The render is tagged with the document either way, so its publish drops the page. A read error is logged and
// gives none; the page is then not cached.
func (m *Module) liveBlocks(ctx context.Context, s site.Site, locale, doc string) []blocks.Block {
	rendercache.Tag(ctx, "doc:"+doc)
	e, err := m.content.PublishedDoc(ctx, s.ID, TypeName, doc, locale)
	if errors.Is(err, content.ErrNotFound) && locale != s.DefaultLocale {
		e, err = m.content.PublishedDoc(ctx, s.ID, TypeName, doc, s.DefaultLocale)
	}
	switch {
	case errors.Is(err, content.ErrNotFound):
		return nil
	case err != nil:
		slog.ErrorContext(ctx, "globals: read a global block", "site", s.ID, "doc", doc, "err", err)
		rendercache.NoStore(ctx)
		return nil
	}
	return e.Blocks
}
