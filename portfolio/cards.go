package portfolio

import (
	"cmp"
	"context"
	"log/slog"

	"openholm.com/core/rendercache"
	"openholm.com/core/site"
	"openholm.com/modules/blocks"
	"openholm.com/modules/content"
)

// Cards are the live projects of the request's site and language in listing order, at most limit (0: all), for a
// block of another module; empty outside a site and with the portfolio module off. Call it from the block's prepare
// step: a publish of any project drops the page, and the covers take part in the page's main-image mark.
func (m *Module) Cards(ctx context.Context, limit int) []ProjectCard {
	rendercache.Tag(ctx, "type:"+typeName)
	s, ok := site.FromContext(ctx)
	if !ok {
		return nil
	}
	locale := cmp.Or(site.LocaleFrom(ctx), s.DefaultLocale)
	on, err := m.reg.Sites().ModuleOn(ctx, s.ID, "portfolio")
	if err == nil && !on {
		return nil
	}
	var live []content.Entry
	if err == nil {
		live, err = m.listed(ctx, s.ID, typeName, locale, limit)
	}
	if err != nil {
		slog.ErrorContext(ctx, "portfolio: project cards", "err", err)
		rendercache.NoStore(ctx) // a page without its projects must not be kept
		return nil
	}
	cards := m.cards(ctx, s, locale, live)
	for _, c := range cards {
		blocks.Pictures(ctx, c.Cover)
	}
	return cards
}
