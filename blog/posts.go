package blog

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"openholm.com/core/module"
	"openholm.com/core/rendercache"
	"openholm.com/core/site"
	"openholm.com/core/theme"
	"openholm.com/modules/blocks"
	"openholm.com/modules/content"
	"openholm.com/modules/taxonomy"
)

// postsKey keys the per-request memo of the post lists in a context.
type postsKey struct{}

// listKey names the live posts of one language of one site.
type listKey struct {
	site   int64
	locale string
}

// postsMemo holds the post lists one request loaded. Errors are not kept: the next call reads again.
type postsMemo struct {
	mu    sync.Mutex
	lists map[listKey][]PostCard
}

// withMemo returns ctx with the memos of a public request: content's address lookups, taxonomy's vocabulary loads
// and the blog's post lists. Wrap a request's reads only: a memo never sees what is written after its load.
func withMemo(ctx context.Context) context.Context {
	ctx = taxonomy.WithMemo(content.WithURLMemo(ctx))
	if _, ok := ctx.Value(postsKey{}).(*postsMemo); ok {
		return ctx
	}
	return context.WithValue(ctx, postsKey{}, &postsMemo{lists: map[listKey][]PostCard{}})
}

// posts lists the live posts of locale on site s in feed order: the newest effective date first (the date field,
// else the first publication), then the greater entry id. The cards carry what the list itself gives (title,
// summary, URL, date); cards fills the rest (cover, reading time, category) for the ones a page shows. Within
// withMemo the list is loaded once per request. The render is tagged "type:blog.post". A read error is logged and
// gives none; the page is then not cached.
func (m *Module) posts(ctx context.Context, s site.Site, locale string) []PostCard {
	rendercache.Tag(ctx, "type:"+postType)
	mm, _ := ctx.Value(postsKey{}).(*postsMemo)
	k := listKey{s.ID, locale}
	if mm != nil {
		mm.mu.Lock()
		list, ok := mm.lists[k]
		mm.mu.Unlock()
		if ok {
			return list
		}
	}
	live, err := m.content.Listed(ctx, s.ID, postType, locale, 0) // in comparePosts order
	if err != nil {
		slog.ErrorContext(ctx, "blog: list posts", "locale", locale, "err", err)
		rendercache.NoStore(ctx)
		return nil
	}
	loc := m.location(ctx, s.ID)
	out := make([]PostCard, 0, len(live))
	for _, e := range live {
		f := decodeFields(e.Fields)
		date := effectiveDate(e, f)
		out = append(out, PostCard{
			Title: f.str("title"), Summary: f.str("summary"), URL: site.PublicURL(s, locale, m.postPath(e.Slug), false),
			Date: date, DateText: dateText(date, loc), entry: e,
		})
	}
	if mm != nil {
		mm.mu.Lock()
		mm.lists[k] = out
		mm.mu.Unlock()
	}
	return out
}

// cards completes the cards cs a page shows (a copy; the list posts gave stays as it is): each gets its cover,
// its reading time (from its live blocks) and its category.
func (m *Module) cards(ctx context.Context, s site.Site, cs []PostCard) []PostCard {
	out := make([]PostCard, len(cs))
	mode := m.categoryMode(ctx, s.ID)
	media := m.content.MediaOf(ctx, s.ID)
	for i, c := range cs {
		f := decodeFields(c.entry.Fields)
		if v := f["cover"]; v != nil {
			if r := media(v); r.Picture() {
				c.Cover = r
			}
		}
		c.ReadingTime = m.readingTime(ctx, s, c.entry)
		if c.ReadingTime > 0 {
			c.ReadingText = module.Text(ctx, "blog.minutes", c.ReadingTime) // as the post page's {{ .T "blog.minutes" n }}
		}
		c.Category = m.category(ctx, s, c.entry, mode)
		out[i] = c
	}
	return out
}

// readingTime is the minutes the live blocks of post e take to read (blocks.Module.ReadingTime, at least 1); 0 when
// they cannot be read (logged; the page is then not cached).
func (m *Module) readingTime(ctx context.Context, s site.Site, e content.Entry) int {
	live, err := m.content.PublishedDoc(ctx, s.ID, postType, e.DocID, e.Locale)
	if err != nil {
		slog.ErrorContext(ctx, "blog: blocks of a post", "entry", e.ID, "err", err)
		rendercache.NoStore(ctx)
		return 0
	}
	vs, err := blocks.Views(live.Blocks, blocks.ViewOptions{}) // decoded only: no media, no prepare steps
	if err != nil {
		slog.ErrorContext(ctx, "blog: blocks of a post", "entry", e.ID, "err", err)
		return 0
	}
	return m.content.Blocks().ReadingTime(vs)
}

// category is the category of post e (its live fields) as a link in e's language; nil without one, or when the
// category has no live row in that language or the default one.
func (m *Module) category(ctx context.Context, s site.Site, e content.Entry, mode taxonomy.PathMode) *TermLink {
	ts := m.termsOf(ctx, s, e, "category", true)
	if len(ts) == 0 {
		return nil
	}
	l := m.categoryLink(ctx, s, ts[0], e.Locale, mode)
	return &l
}

// termsOf lists the terms post e (with its live fields when live, its draft's otherwise) picks in its terms field
// field, as e's language shows them (live rows only when live); none on a read error (logged; the page is then not
// cached).
func (m *Module) termsOf(ctx context.Context, s site.Site, e content.Entry, field string, live bool) []taxonomy.Term {
	ts, err := m.tax.TermsOf(ctx, s.ID, postType, field, e.Locale, e.Fields, live)
	if err != nil {
		slog.ErrorContext(ctx, "blog: terms of a post", "entry", e.ID, "field", field, "err", err)
		rendercache.NoStore(ctx)
		return nil
	}
	return ts
}

// categoryLink is category t, as a page in locale shows it, as a link to its page there by the site's address mode.
// A term shown by its default-language row (no live row in locale) or without an address has no URL: its title is
// printed without a link.
func (m *Module) categoryLink(ctx context.Context, s site.Site, t taxonomy.Term, locale string, mode taxonomy.PathMode) TermLink {
	l := TermLink{Title: t.Title}
	if t.Locale != locale {
		return l
	}
	if path, ok := m.tax.TermPath(ctx, s.ID, catVocab, t.Doc, locale, mode); ok {
		l.URL = site.PublicURL(s, locale, m.base+"/category"+path, false)
	}
	return l
}

// tagLink is tag t, as a page in locale shows it, as a link to its page there; no URL when it is shown by its
// default-language row (no live row in locale).
func (m *Module) tagLink(s site.Site, t taxonomy.Term, locale string) TermLink {
	l := TermLink{Title: t.Title}
	if t.Locale == locale {
		l.URL = site.PublicURL(s, locale, m.base+"/tag/"+t.Slug, false)
	}
	return l
}

// authorCard is the author document doc as a card in locale: its live row there, else its default-language one,
// shown without a URL (it has no page in locale); nil for none, or when neither is live. The render is tagged with the document either way, so the
// author's publication shows.
func (m *Module) authorCard(ctx context.Context, s site.Site, locale, doc string) *AuthorCard {
	if doc == "" {
		return nil
	}
	rendercache.Tag(ctx, "doc:"+doc)
	for _, l := range []string{locale, s.DefaultLocale} {
		a, err := m.content.PublishedDoc(ctx, s.ID, authorType, doc, l)
		if errors.Is(err, content.ErrNotFound) {
			continue
		}
		if err != nil {
			slog.ErrorContext(ctx, "blog: author of a post", "doc", doc, "err", err)
			rendercache.NoStore(ctx)
			return nil
		}
		f := decodeFields(a.Fields)
		c := &AuthorCard{Name: f.str("title"), Role: f.str("role"), sameAs: linkURLs(authorLinks(f))}
		if l == locale {
			c.URL = site.PublicURL(s, l, m.authorPath(a.Slug), false)
			c.permalink = site.PublicURL(s, l, m.authorPath(a.Slug), true)
		}
		c.Photo = m.photo(ctx, s, f)
		return c
	}
	return nil
}

// location is the time zone of site siteID (setting general.timeZone); UTC when unset or unknown.
func (m *Module) location(ctx context.Context, siteID int64) *time.Location {
	name, _ := m.reg.Setting(ctx, siteID, "general.timeZone").(string)
	return theme.Location(name)
}

// dateText is t as YYYY-MM-DD in loc; "" for the zero time.
func dateText(t time.Time, loc *time.Location) string {
	if t.IsZero() {
		return ""
	}
	return t.In(loc).Format("2006-01-02")
}
