package blocks

import (
	"encoding/json"
	"strconv"

	"openholm.com/core/media"
)

const paragraphSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["spans"],
  "properties": {"spans": {"$ref": "#/$defs/spans"}},
  "$defs": {"spans": ` + SpansSchema + `}
}`

const headingSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["level", "spans"],
  "properties": {
    "level": {"type": "integer", "minimum": 2, "maximum": 4},
    "spans": {"$ref": "#/$defs/spans"}
  },
  "$defs": {"spans": ` + SpansSchema + `}
}`

// ActionSchema is a link with a label: the hero's action and secondary, the section's link. The href is a path of the
// site or an https address.
const ActionSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["label", "href"],
  "properties": {
    "label": {"type": "string", "minLength": 1, "maxLength": 60},
    "href": {"type": "string", "pattern": "^(/([^/\\\\]|$)|https://)"}
  }
}`

// Text helpers (text.go) read "spans" and string properties marked "x-openholm-text": true, also those of the objects in
// a top-level array; code text is not text.
var heroSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["title"],
  "properties": {
    "eyebrow": {"type": "string", "maxLength": 80, "x-openholm-text": true},
    "title": {"type": "string", "minLength": 1, "maxLength": 200, "x-openholm-text": true},
    "lead": {"type": "string", "maxLength": 600, "x-openholm-text": true},
    "action": ` + ActionSchema + `,
    "secondary": ` + ActionSchema + `,
    "image": ` + heroImage + `
  }
}`

// Media fields are the core's media field: the stored value {"id", "alt", "dark"?}, marked for the admin's
// picker and the reference index.
var (
	heroImage    = media.Field(media.FieldOpts{Types: []string{media.KindImage}, Pair: true})
	imageField   = media.Field(media.FieldOpts{Types: []string{media.KindImage, media.KindSVG, media.KindGIF}, Pair: true})
	galleryImage = media.Field(media.FieldOpts{Types: []string{media.KindImage}})
	videoField   = media.Field(media.FieldOpts{Types: []string{media.KindVideo}})
)

// imageSchema: one picture with an optional caption (the file's caption when empty) and link (as the hero's).
var imageSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["image"],
  "properties": {
    "image": ` + imageField + `,
    "caption": {"type": "string", "maxLength": 300, "x-openholm-text": true},
    "link": {"type": "string", "pattern": "^(/([^/\\\\]|$)|https://)"}
  }
}`

// gallerySchema: pictures in the order they were added, each with its own alt.
var gallerySchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["items"],
  "properties": {
    "items": {"type": "array", "title": "Images", "minItems": 1, "maxItems": 50, "items": ` + galleryImage + `}
  }
}`

// videoSchema: an MP4; its poster is the file's own (set in the media library).
var videoSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["video"],
  "properties": {"video": ` + videoField + `}
}`

// listingSchema: the live entries of one of types (content types with an address), with optional search,
// taxonomy filters, paging and empty-state text.
func listingSchema(types []string) []byte {
	enum, err := json.Marshal(types)
	if err != nil {
		panic("blocks: listing types: " + err.Error())
	}
	return []byte(`{
  "type": "object",
  "additionalProperties": false,
  "required": ["type"],
  "properties": {
    "type": {"type": "string", "title": "Content type", "enum": ` + string(enum) + `},
    "limit": {"type": "integer", "title": "Items per page", "minimum": 1, "maximum": ` + strconv.Itoa(maxListing) + `, "default": ` + strconv.Itoa(defaultListing) + `},
    "search": {"type": "boolean", "title": "Search", "default": false},
    "categories": {"type": "boolean", "title": "Filter by category", "default": false},
    "tags": {"type": "boolean", "title": "Filter by tag", "default": false},
    "paging": {"type": "boolean", "title": "Paging", "default": false},
    "empty": {"type": "string", "title": "Empty state text", "maxLength": 200, "x-openholm-theme-text": true}
  }
}`)
}

// Listing limits: 12 cards unless the block says, at most 48.
const (
	defaultListing = 12
	maxListing     = 48
)

const quoteSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["spans"],
  "properties": {
    "spans": {"$ref": "#/$defs/spans"},
    "attribution": {"type": "string", "maxLength": 200, "x-openholm-text": true}
  },
  "$defs": {"spans": ` + SpansSchema + `}
}`

// listSchema: one level of items, bulleted or numbered. An item holds inline text only, the same spans as a paragraph,
// so a nested list is not expressible; start numbers the first item of a numbered list (1 when absent).
const listSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["style", "items"],
  "properties": {
    "style": {"type": "string", "enum": ["bullet", "number"]},
    "start": {"type": "integer", "minimum": 1},
    "items": {
      "type": "array",
      "minItems": 1,
      "maxItems": 200,
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": ["spans"],
        "properties": {"spans": {"$ref": "#/$defs/spans"}}
      }
    }
  },
  "$defs": {"spans": ` + SpansSchema + `}
}`

const codeSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["text"],
  "properties": {
    "text": {"type": "string", "maxLength": 20000},
    "language": {"type": "string", "maxLength": 40}
  }
}`

const dividerSchema = `{"type": "object", "additionalProperties": false}`

// SpansSchema is the shared inline-text array. A span links with one of href, docref (a document of the site) or
// mediaref (a file of the site, by pid; the core's reference index finds it by its shape).
const SpansSchema = `{
  "type": "array",
  "minItems": 1,
  "items": {
    "type": "object",
    "additionalProperties": false,
    "required": ["text"],
    "properties": {
      "text": {"type": "string"},
      "marks": {"type": "array", "items": {"type": "string"}},
      "href": {"type": "string", "pattern": "^(/([^/\\\\\\t\\r\\n]|$)|https://|mailto:)"},
      "docref": {
        "type": "object",
        "additionalProperties": false,
        "required": ["type", "doc"],
        "properties": {
          "type": {"type": "string", "minLength": 1, "maxLength": 100},
          "doc": {"type": "string", "minLength": 1, "maxLength": 100}
        }
      },
      "mediaref": {
        "type": "object",
        "additionalProperties": false,
        "required": ["id"],
        "properties": {"id": {"type": "string", "pattern": "^[0-9a-f]{12}$"}}
      }
    },
    "not": {"anyOf": [{"required": ["href", "docref"]}, {"required": ["href", "mediaref"]}, {"required": ["docref", "mediaref"]}]}
  }
}`

// sectionSchema: the heading of a part of a page (eyebrow, title, lead, an optional link).
const sectionSchema = `{
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "eyebrow": {"type": "string", "maxLength": 60, "x-openholm-theme-text": true},
    "title": {"type": "string", "maxLength": 200, "x-openholm-text": true},
    "lead": {"type": "string", "maxLength": 300, "x-openholm-text": true},
    "link": ` + ActionSchema + `
  }
}`

// cardsSchema: a grid of cards, each with an optional eyebrow and text.
const cardsSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["items"],
  "properties": {
    "items": {
      "type": "array",
      "minItems": 1,
      "maxItems": 12,
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": ["title"],
        "properties": {
          "eyebrow": {"type": "string", "maxLength": 60},
          "title": {"type": "string", "minLength": 1, "maxLength": 120, "x-openholm-text": true},
          "text": {"type": "string", "maxLength": 400, "x-openholm-text": true}
        }
      }
    }
  }
}`

// statsSchema: figures, each a value with its label.
const statsSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["items"],
  "properties": {
    "items": {
      "type": "array",
      "minItems": 1,
      "maxItems": 6,
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": ["value", "label"],
        "properties": {
          "value": {"type": "string", "minLength": 1, "maxLength": 40, "x-openholm-text": true},
          "label": {"type": "string", "minLength": 1, "maxLength": 160, "x-openholm-text": true}
        }
      }
    }
  }
}`

// timelineSchema: events in the order given, each with when it was, what, and an optional detail.
const timelineSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["items"],
  "properties": {
    "caption": {"type": "string", "maxLength": 120},
    "items": {
      "type": "array",
      "minItems": 1,
      "maxItems": 30,
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": ["when", "text"],
        "properties": {
          "when": {"type": "string", "minLength": 1, "maxLength": 40, "x-openholm-text": true},
          "text": {"type": "string", "minLength": 1, "maxLength": 200, "x-openholm-text": true},
          "detail": {"type": "string", "maxLength": 200, "x-openholm-text": true}
        }
      }
    }
  }
}`

// factsSchema: a list of labelled facts.
const factsSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["items"],
  "properties": {
    "items": {
      "type": "array",
      "minItems": 1,
      "maxItems": 20,
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": ["label", "value"],
        "properties": {
          "label": {"type": "string", "minLength": 1, "maxLength": 60, "x-openholm-text": true},
          "value": {"type": "string", "minLength": 1, "maxLength": 300, "x-openholm-text": true}
        }
      }
    }
  }
}`

// buttonSchema: one link shown as a button.
const buttonSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["label", "href"],
  "properties": {
    "label": {"type": "string", "minLength": 1, "maxLength": 60},
    "href": {"type": "string", "pattern": "^(/([^/\\\\]|$)|https://)"},
    "style": {"type": "string", "enum": ["primary", "secondary"], "default": "primary"}
  }
}`

func defaultDefs() []Def {
	return []Def{
		{Type: "paragraph", Label: "Paragraph", Icon: "pilcrow", Group: "text", Schema: []byte(paragraphSchema)},
		{Type: "heading", Label: "Heading", Icon: "heading", Group: "text", Schema: []byte(headingSchema)},
		{Type: "hero", Label: "Hero", Icon: "panel-top", Schema: []byte(heroSchema)},
		{Type: "quote", Label: "Quote", Icon: "quote", Group: "text", Schema: []byte(quoteSchema)},
		{Type: "list", Label: "List", Icon: "list", Group: "text", Schema: []byte(listSchema)},
		{Type: "code", Label: "Code", Icon: "code", Group: "text", Schema: []byte(codeSchema)},
		{Type: "divider", Label: "Divider", Icon: "minus", Group: "text", Schema: []byte(dividerSchema)},
		{Type: "image", Label: "Image", Icon: "image", Group: "media", Schema: []byte(imageSchema)},
		{Type: "gallery", Label: "Gallery", Icon: "images", Group: "media", Schema: []byte(gallerySchema)},
		{Type: "video", Label: "Video", Icon: "video", Group: "media", Schema: []byte(videoSchema)},
		{Type: "section", Label: "Section", Icon: "square", Schema: []byte(sectionSchema)},
		{Type: "cards", Label: "Cards", Icon: "layout-grid", Schema: []byte(cardsSchema)},
		{Type: "stats", Label: "Stats", Icon: "chart-column", Schema: []byte(statsSchema)},
		{Type: "timeline", Label: "Timeline", Icon: "clock", Schema: []byte(timelineSchema)},
		{Type: "facts", Label: "Facts", Icon: "info", Schema: []byte(factsSchema)},
		{Type: "button", Label: "Button", Icon: "mouse-pointer-click", Schema: []byte(buttonSchema)},
	}
}
