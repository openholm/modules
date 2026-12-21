package blog

import (
	"cmp"
	"context"
	"errors"
	"log/slog"

	"openholm.com/core/module"
	"openholm.com/core/rendercache"
	"openholm.com/core/site"
	"openholm.com/modules/blocks"
	"openholm.com/modules/taxonomy"
)

// latestType is the type of the latest-posts block.
const latestType = "latest-posts"

// The latest-posts block's count: its default and its bounds.
const (
	latestDefault = 3
	latestMax     = 12
)

// latestSchema: the newest posts of the page's language, of one category (with the ones below it) or one tag at
// most, with a link to all of them.
var latestSchema = `{
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "title": {"type": "string", "title": "Title", "maxLength": 120, "x-openholm-text": true},
    "count": {"type": "integer", "title": "Posts", "minimum": 1, "maximum": 12, "default": 3},
    "category": ` + taxonomy.Field(taxonomy.FieldOpts{Vocabulary: catVocab, Max: 1, Title: "Category"}) + `,
    "tag": ` + taxonomy.Field(taxonomy.FieldOpts{Vocabulary: tagVocab, Max: 1, Title: "Tag"}) + `
  },
  "not": {"required": ["category", "tag"], "properties": {"category": {"minItems": 1}, "tag": {"minItems": 1}}}
}`

// defineLatest adds the latest-posts block to the blocks module.
func (m *Module) defineLatest(b *blocks.Module) error {
	return b.Define(blocks.Def{Type: latestType, Label: "Latest posts", Icon: "newspaper", Schema: []byte(latestSchema), Owner: "blog", Prepare: m.prepareLatest})
}

// prepareLatest adds to the block's data posts, the []PostCard of the newest count live posts of the request
// language (of the category with the ones below it, or of the tag, when one is chosen); more, the address of all of
// them (the feed, or the term's page; empty for a term without a page in the language); and the public string
// moreText (blog.all). A publish of any post drops the page.
func (m *Module) prepareLatest(ctx context.Context, data map[string]any) (map[string]any, error) {
	rendercache.Tag(ctx, "type:"+postType)
	data["posts"], data["more"] = []PostCard{}, ""
	data["moreText"] = module.Text(ctx, "blog.all")
	s, ok := site.FromContext(ctx)
	if !ok {
		return data, nil
	}
	ctx = withMemo(ctx)
	locale := cmp.Or(site.LocaleFrom(ctx), s.DefaultLocale)
	n := latestDefault
	if c, ok := data["count"].(float64); ok {
		n = min(max(int(c), 1), latestMax)
	}
	all := m.posts(ctx, s, locale)
	data["more"] = site.PublicURL(s, locale, m.base, false)
	vocab, kind, doc := catVocab, kindCategory, first(data["category"])
	if doc == "" {
		vocab, kind, doc = tagVocab, kindTag, first(data["tag"])
	}
	if doc != "" {
		var err error
		if all, err = m.termPosts(ctx, s, vocab, doc, locale); err != nil {
			if !errors.Is(err, taxonomy.ErrNotFound) {
				slog.ErrorContext(ctx, "blog: latest posts of a term", "vocabulary", vocab, "doc", doc, "err", err)
				rendercache.NoStore(ctx) // a block without its posts must not be kept
			}
			all = nil
		}
		data["more"] = ""
		mode := taxonomy.Flat
		if vocab == catVocab {
			mode = m.categoryMode(ctx, s.ID)
		}
		if p, ok := m.tax.TermPath(ctx, s.ID, vocab, doc, locale, mode); ok {
			data["more"] = site.PublicURL(s, locale, m.base+"/"+kind+p, false)
		}
	}
	data["posts"] = m.cards(ctx, s, all[:min(n, len(all))])
	return data, nil
}

// first is the first id of a terms field value; "" for none.
func first(v any) string {
	if ids := refIDs(v); len(ids) > 0 {
		return ids[0]
	}
	return ""
}
