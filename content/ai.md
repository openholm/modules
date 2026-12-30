---
fits: [structured-content, multilingual, content-history]
industries: [any]
setup: S
---
## For the client
The store behind every page, post and project of the site: each language kept as its own copy, with a draft, a
history of changes, and old addresses that keep working after a rename.

## Gives
- Storage of the documents of every content type other modules declare (pages, blog posts, projects): fields checked
  against the type's rules, blocks, an address per language.
- Each language of a document is its own entry with its own draft, publication and address; a translation is marked
  out of date when the original is published again with changes.
- Fields shared by every language of a document (an author, a date) are edited once, in the default language.
- Reference fields: a document can point at other documents (a post at its author or tags), picked in the admin.
- Old addresses: after a page's address changes, the old one answers with a permanent redirect to the new one.
- History: a revision per publication, plus snapshots of the draft taken while editing (kept 30 days); two people
  saving the same entry get a conflict instead of overwriting each other.
- Links in text and menus follow the document, so renaming a page does not break them.
- A `content put` command creates or overwrites one entry from a JSON file, for scripted imports.

## Limits
- No content types of its own: types and their fields come from modules. Editors cannot add a type or a field in the
  admin.
- A text for a theme (a block's `themes`) is for the short text fields of a block only, not for entry fields, rich
  text, lists, links, numbers or pictures. A write that leaves `themes` out keeps what is stored.
- Draft and live only: no review or approval steps, no per-field permissions.
- No import or export of its own: `content put` takes one entry in Openholm's own JSON. Moving many entries in (from
  WordPress, another CMS or another Openholm site) or out is the `transfer` module's.
- No machine translation of its own: a translation starts as a copy or empty and is written by a person or an AI
  assistant.
- Redirects cover only the old addresses of the same document; any other redirect needs the `seo` module.

## Extension points
- `content.TypeDef` with `DefineType` in a module in the client's repo (M): a document type of the client's own (a menu card, a team member, an event) with its fields, a `Label` for people ("Events"; seo's llms.txt heads its section with it), references (`content.RefField`) and shared fields (`x-openholm-shared`); drafts, history, translations, trash and the listing block come with it, and the module adds the admin collection, the public route and its template.
- `TypeDef.Check` on such a type (S): a save rule beyond the field schema (a date range, a unique value).
