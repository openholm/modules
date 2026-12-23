# globals

Global blocks: sets of blocks stored once per site that pages show.

A global block is an entry of the content type `globals.block` (a name and blocks): drafts, publishing, translations,
history and trash work as for pages. A page places one with a block of type `global`:

```json
{"type": "global", "data": {"doc": "<the global block's document id>"}}
```

When a page renders, the reference gives way to the global block's live blocks in the page's language, else in the
site's default language, with the reference's id (a preview click selects the reference) and its anchor on the first
block without one. A global block that is not live renders nothing. The page is tagged with the global block's
document in the render cache, so publishing the global block changes every page that shows it. A global block cannot
hold a reference (the save is refused).

`globals_uses` records which entry rows show which global block, from their drafts and live copies, kept from the
content events like the core's media index; `openholm globals reindex [--host H]` rebuilds it. A global block that
entries outside the trash show cannot go to the trash (409 `in_use` with the entries) in its default language or as
a whole; another language can (its pages then show the default language's blocks); unpublishing it is allowed.

Admin operations (module `globals`, off on a site: 404):

- `GET /modules/globals/{site}/blocks?locale=`: the global blocks with their blocks (live, else draft) and use counts.
- `GET /modules/globals/{site}/blocks/{doc}/uses`: the entries that show one.
- `POST /modules/globals/{site}/blocks` `{title, blocks}`: a new global block in the default language, published.

Permissions: `globals.create`, `globals.edit`, `globals.publish`, `globals.delete` (editors by default). The list and
the uses are open to anyone who edits a type with blocks too (an author sees and places global blocks); saving one
needs `globals.create` and `globals.publish`.
