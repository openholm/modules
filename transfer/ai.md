---
fits: [content-migration]
industries: [any]
setup: S
---
## For the client
Moving an old site's content into Openholm: posts, pages, authors and their translations come over as drafts with their
pictures, tags and links, and the old addresses redirect to the new ones once the pages go live. The whole content of
an Openholm site can also be exported and brought into another Openholm site.

## Gives
- An import of a bundle: a zip with one JSON line per entry (`entries.jsonl`) and the pictures in `media/`. The bundle
  is written by a converter or an AI assistant from the old site (WordPress, Tilda, a static site) by the format in
  the module's README; Openholm has no importer for a particular CMS.
- Entries arrive as drafts, never published: the owner reviews and publishes them. A body in HTML or Markdown becomes
  Openholm blocks (paragraphs, headings, lists, quotes, code, pictures, dividers); pictures are taken from the bundle or
  fetched from https addresses into the media library.
- Tags and categories are matched by name; the missing ones are created and live at once. Authors, related posts and
  links between the imported entries point at the new entries.
- A redirect from each old address is made when its entry is published, and follows the entry when its address
  changes or it goes to the trash.
- A dry run reports what would be created or updated without writing anything; the report lists every entry with its
  problems by code. A second run of the same bundle updates the entries whose drafts were not edited since, so a
  converter can be fixed and run again. After import, `audit_site` checks drafts across the site for missing alt text,
  SEO warnings, broken internal links and outdated translations before publishing.
- An export of every entry of the site in every language (not the terms themselves) as a bundle of the same format,
  with the files of the media library it uses.
- Run on the server (`openholm import`, `openholm export`) or from the owner's machine or an AI assistant through the admin
  API: the upload runs in the background with a status and a report kept 30 days, and can be stopped.

## Limits
- No converter for any CMS is included: someone (a person or an AI assistant) writes the bundle.
- Only content types the site already has are imported; forms, menus, settings, users, comments and the terms'
  own descriptions are not carried, and an export does not publish anything on the site it goes to.
- HTML is simplified to Openholm's blocks: tables become one paragraph per row, nested lists are flattened, embeds become
  links, scripts and styles are dropped; each change is reported.
- A redirect needs a path: an old address with a query (`/?p=123`) gets none. Redirects are 301, one hop.
- A run in the background waits for the other heavy jobs (image work) and has 2 hours; an upload is at most 512 MB
  and a bundle at most 2 GB unpacked.
- Only the owner can import or export.

## Extension points
- `transfer.Module.Import` with a `Bundle` in a module in the client's repo (M): an import of the client's own source (a CSV, an API of the old system) that builds the bundle in memory and gets the same drafts, terms and redirects.
- `transfer.Module.Export` in a module in the client's repo (S): a scheduled backup of the content as a bundle, or a copy to another site.
