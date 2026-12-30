package portfolio

import (
	"cmp"
	"context"
	"log/slog"
	"slices"

	"openholm.com/core/rendercache"
	"openholm.com/core/site"
	"openholm.com/modules/blocks"
	"openholm.com/modules/content"
)

// featureType is the type of the feature block.
const featureType = "feature"

// featureSchema: a part of a page about one kind of work: anchor is its in-page id and the category whose
// projects it lists.
const featureSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["anchor"],
  "properties": {
    "anchor": {"type": "string", "title": "Anchor", "description": "The in-page id; lists the projects with this category", "maxLength": 40, "pattern": "^[a-z0-9-]+$"},
    "eyebrow": {"type": "string", "maxLength": 60, "x-openholm-theme-text": true},
    "title": {"type": "string", "maxLength": 200, "x-openholm-text": true},
    "text": {"type": "string", "maxLength": 600, "x-openholm-text": true},
    "pointsTitle": {"type": "string", "title": "Title of the points", "description": "Empty: the theme's own words", "maxLength": 60},
    "points": {
      "type": "array",
      "maxItems": 12,
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": ["text"],
        "properties": {"text": {"type": "string", "minLength": 1, "maxLength": 200, "x-openholm-text": true}}
      }
    },
    "note": {"type": "string", "maxLength": 400, "x-openholm-text": true}
  }
}`

// defineFeature adds the feature block to the blocks module.
func (m *Module) defineFeature(b *blocks.Module) error {
	return b.Define(blocks.Def{Type: featureType, Label: "Feature", Icon: "star", Schema: []byte(featureSchema), Owner: "portfolio", Prepare: m.prepareFeature})
}

// prepareFeature adds .Data.projects to the block: the live projects of the request language whose categories
// include the anchor, in listing order, as []ProjectCard (empty for none). A publish of any project drops the page.
func (m *Module) prepareFeature(ctx context.Context, data map[string]any) (map[string]any, error) {
	rendercache.Tag(ctx, "type:"+typeName)
	data["projects"] = []ProjectCard{}
	anchor, _ := data["anchor"].(string)
	s, ok := site.FromContext(ctx)
	if !ok || anchor == "" {
		return data, nil
	}
	locale := cmp.Or(site.LocaleFrom(ctx), s.DefaultLocale)
	live, err := m.listed(ctx, s.ID, typeName, locale, 0)
	if err != nil {
		slog.ErrorContext(ctx, "portfolio: feature projects", "anchor", anchor, "err", err)
		rendercache.NoStore(ctx) // a page without its projects must not be kept
		return data, nil
	}
	var in []content.Entry
	for _, e := range live {
		if slices.Contains(decodeFields(e.Fields).strs("categories"), anchor) {
			in = append(in, e)
		}
	}
	data["projects"] = m.cards(ctx, s, locale, in)
	return data, nil
}
