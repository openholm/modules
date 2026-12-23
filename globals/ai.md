---
fits: [landing-pages, shared-sections, multi-page-sites]
industries: [any]
setup: S
---
## For the client
A section that appears on many pages (a call to action, guarantees, a contact strip, an FAQ) is made once and placed on
every page that needs it. Changing it once changes it everywhere after it is published again.

## Gives
- Global blocks: a named set of blocks, kept once per site in the admin's Content panel, with drafts, history, trash
  and a version per language.
- In the editor: "Save as global block" in a block's menu turns the selected blocks into one, published at once; the
  "/" menu's Patterns tab places an existing global block on any page; a placed one is a card with "Edit global block"
  and "Detach", which turns it back into ordinary blocks of the page.
- Pages show the global block's published blocks in their own language, else in the site's default language; a new
  publish of the global block changes every page that shows it, with no page published again.
- The admin shows on how many pages each global block is used, and which; a global block in use cannot go to the
  trash (another language of it can: its pages then show the default language).
- An AI assistant creates and edits global blocks like any entry (type `globals.block`) and places one on a page with a
  block `{"type": "global", "data": {"doc": "<document id>"}}`.
- A `globals reindex` command rebuilds the record of which pages show which global block.

## Limits
- No global block inside a global block, and no per-page changes to a placed one: detach it to change it on one page.
- One site only: a global block is not shared between the sites of an installation.
- No preview of a global block on its own: it is seen in the preview of a page that shows it.
- A global block's blocks follow the site's theme like any page's: blocks the theme does not render are left out.

## Extension points
- none
