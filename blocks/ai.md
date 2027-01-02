---
fits: [text-pages, content-blocks, image-gallery, video, entry-listing]
industries: [any]
setup: S
---
## For the client
The building blocks of every page: text with links, headings, pictures, galleries, video, short grids of cards and
figures, and lists of the newest pages or posts. Editors stack them in order; the theme decides how they look.

## Gives
- Editors build a page as an ordered list of blocks in the admin.
- Text with bold, italic, inline code and links; a link may point at a page or a file of the site and follows it when
  that page or file is renamed or replaced.
- Pictures, galleries and video files picked from the media library, with alt text, captions and an optional
  dark-mode variant of a picture.
- Bulleted and numbered lists (one level).
- Page sections: a heading block that starts a band of the page, so a theme can lay a long page out in parts.
- Simple structured content for landing pages: short text cards, key figures, a timeline, labelled facts, a button.
- A listing block: the live entries of one content type with an address (pages, posts, projects), as cards with cover,
  title and description, with optional server-rendered text search, category and tag filters (from attached
  vocabularies of the `taxonomy` module), pagination, a custom empty-state message and a reset link over plain GET
  parameters (no JavaScript required).
- Every block can carry an anchor for in-page links (`/about#team`).
- For themes and other modules: summaries, word counts and reading time taken from the blocks' text.
- A `global` block stands for a global block stored once per site (the globals module): the page shows that block's
  live blocks in its place, in the page's language, and they change on every page when it is published again.
- Themes can add block types of their own; after a theme switch, blocks of the old theme stay in the content and are
  hidden on the site.
- A block's text can differ per theme. The block stores `themes` beside `data`: theme id → field → text, for example
  `"themes": {"<theme id>": {"eyebrow": "$ whoami"}}`. It works for top-level text fields such as `eyebrow`, `title`
  and `lead`; an empty text means the common one. Leave `themes` out of a write to keep what is stored; send `{}` to
  remove it.

## Limits
- No nested lists and no tables in text.
- No embeds: no YouTube or Vimeo, maps, iframes, raw HTML or scripts. Video means an uploaded MP4 up to 32 MB.
- No columns or nested blocks: a page is one list of blocks; sections only group the blocks that follow them.
- Cards carry text only: no picture or link per card.
- Fixed sizes: a gallery holds up to 50 pictures, a card grid 12 cards, a figures row 6 figures, a timeline 30 events,
  a fact list 20 facts, a listing 48 entries, a list 200 items.
- No accordions, tabs, sliders, pricing tables or testimonial carousels of its own (a theme or module may add them).
- The listing shows one type, newest first or in the type's own order; filters work on vocabularies attached through
  the `taxonomy` module, not free-text string fields.
- The default templates are plain; the look of every block comes from the theme.

## Extension points
- Template override `block/<type>` in the theme (S): another layout for any block.
- Template overrides `render/link` and `render/code` in the theme (S): how every inline link or code mark is printed (external-link marks, file icons).
- `blocks/<type>.schema.json` with its template in the client's theme (S): one more block type for the sites with that theme, data only, no Go code.
- `blocks.Def` with `Define` in a module in the client's repo (M): a block type with a Go prepare step (reads the request, other data or the database) and, through `blocks.NewScript`, its own browser script.
