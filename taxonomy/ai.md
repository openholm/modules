---
fits: [categories, tags, structured-content]
industries: [any]
setup: S
---
## For the client
Categories and tags kept as one shared, translated list per kind, picked on posts in the editor. The pages of a
category or a tag come from the module that uses them, today the blog.

## Gives
- Vocabularies that modules declare: a tree (categories, nested to any depth) or a flat list (tags). Today the `blog`
  module declares the only two.
- Each term is an entry of its own: a title and a description in every language, drafts, history, trash, and, when
  the using module gives terms pages, an address and the search fields of the `seo` module. A renamed term keeps its
  old address working.
- In the admin: a list of the terms of each vocabulary under its module's menu item, a tree for categories where a
  term is moved under another at once, and a picker field in the editor that can create a missing term on the spot
  (when the editor may create terms).
- Trashing a category lifts its children one level up; restoring it puts it back under its old parent
  while that parent exists.
- For the using module: the terms of an entry, the entries of a term and of the terms below it, counts per term and
  related entries that share the most terms. Term pages appear in the sitemap with their languages and are left out
  while they have no live entries in that language.
- An AI assistant can list the terms, find terms by name (creating missing ones when allowed) and move them.
- A `taxonomy reindex` command rebuilds the links between entries and terms.

## Limits
- Nothing on the public site by itself: no term pages, lists, filters or templates; the module that uses a vocabulary
  serves them.
- Editors cannot add a vocabulary in the admin: vocabularies are declared in module code. The categories, platforms
  and stack of the `portfolio` module are free words on each project, not terms.
- A term has a title, a description and search fields only: no image, colour, icon or fields of the client's own.
- No faceted search or filtering by several terms for visitors.
- No merging of two terms. An import (the `transfer` module) brings terms by name only: a title, no description.

## Extension points
- `taxonomy.Vocabulary` with `DefineVocabulary` in a module in the client's repo (M): a vocabulary of the client's own (product categories, event types) with its admin list and picker.
- `Resolve` in a module in the client's repo (S): term ids for names, creating the missing terms, as an import of content needs.
- `taxonomy.Field` with `Attach` on a content type of the client's own (S): its entries pick terms of a vocabulary in the editor.
- `TermsOf`, `Tree`, `EntriesOf`, `Related`, `TermPath` and `ResolvePath` in a module in the client's repo (M): term pages, term lists and related entries for a vocabulary of the client's own; the module serves the pages and templates itself.
