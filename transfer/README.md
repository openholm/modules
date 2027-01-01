# transfer: content bundles

The `transfer` module imports a **bundle** into an Openholm site and exports a site's content as one. A bundle is a
plain zip that anyone can write: this page is everything a converter needs (a script, or an AI assistant moving a
WordPress, Tilda or static site).

What an import does:

- Imports make **drafts**. Nothing is published; the owner reviews and publishes.
- New **terms** (tags, categories) are created **published**, so a published post shows them at once.
- **Redirects** from the old addresses appear when an entry is **published**, not at import (a redirect to a draft
  would answer 404).
- A second run of the same bundle updates the entries whose drafts were not edited since the import; so a converter
  can be fixed and run again. An entry the bundle would not change is not written at all (`unchanged`).

## Migration checklist

A site migration on top of `transfer` (by script or via MCP):

1. **Inventory.** List the target site's languages (`list_sites`), content types (`list_content_types`), fields and
   blocks (`get_schema`), and map the old site's URLs, types, taxonomies and media to them. Add missing languages and
   enable needed modules before importing.
2. **Bundle.** Build `bundle.zip` (`bundle.json`, `entries.jsonl`, `media/`) with stable `key`s and old `source` URLs
   so redirects and cross-entry links resolve automatically. Set `translationOf` on every non-default language entry.
3. **Dry run.** Upload with `--dry-run` (CLI) or `transfer_commands` (`dryRun: true`) and read the report
   (`transfer_run`). Fix converter issues (`unknown_type`, `unknown_field`, `missing_original`, `ref_missing`,
   `media_failed`) until the dry run is clean.
4. **Import.** Run without `dryRun`. Entries arrive as drafts; terms are created live; redirects are queued for
   publish. Re-running the same bundle updates untouched drafts safely.
5. **Audit.** Run the read-only MCP tool `audit_site` (`scope: "draft"`, paging with `offset` while `hasMore` is
   true) to catch blocking issues (missing alt text, schema errors, deleted files) and non-blocking warnings (SEO
   titles/descriptions/social images, broken internal links, outdated translations). Fix what needs fixing in drafts.
6. **Publish.** Publish referenced entries first (authors, global blocks, linked pages), then the rest, so links and
   queued redirects go live cleanly. Configure menus, settings and forms, then run `audit_site` once more with
   `scope: "live"` before switching DNS.

## Bundle layout

```
bundle.zip
├── bundle.json      {"format": "openholm-bundle", "version": 1, "site": "https://old.example.com"}
├── entries.jsonl    one entry per line, UTF-8, in any order
└── media/           optional: the files the entries name ("media/2019/cover.jpg")
```

- `bundle.json`: `format` must be `"openholm-bundle"` (or `"kwap-bundle"`, the name of bundles written before the
  project was renamed) and `version` `1`. `site` is optional: the old site's origin. It is the base of relative links
  and pictures of entries without a `source`.
- `entries.jsonl`: one JSON object per line. Blank lines are ignored; a UTF-8 BOM and CRLF line ends are accepted.
- `media/`: any folders below it. Files are referenced by their path from the bundle root, always starting with
  `media/`.
- The CLI also takes a folder with the same layout instead of a zip.

## An entry (one line of entries.jsonl)

| Field | Required | Meaning |
|---|---|---|
| `key` | yes | Your id of the entry, unique in the bundle (`"wp:post:123"`). It is the entry's identity across runs: the same key updates the same entry. Any string. |
| `type` | yes | The Openholm content type: `blog.post`, `blog.author`, `pages.page`, `portfolio.project`… Only types the site has. Taxonomy terms are not entries: give them by name in `terms`. |
| `locale` | no | The language (`"uk"`, `"en"`); the site's default language when missing. It must be a language of the site. |
| `translationOf` | for a translation | The `key` of the same document in the site's **default** language. That entry must be in the bundle or imported before. An entry in the default language must not have it. |
| `slug` | no | The address part (`"how-we-moved"`). Missing: made from `fields.title`. A percent-encoded one (`%d1%8f%d0%ba-…`, as WordPress exports it) is decoded first. An invalid one is cleaned up. A taken one gets `-2`, `-3`… (reported as `slug_taken`). |
| `source` | no | The old absolute address (`"https://old.example.com/2019/05/how-we-moved/"`). Its path becomes the `from` of the redirect at publish; links in the HTML or Markdown of the bundle's entries to this address (by http or https, with or without `www.`) become links to this entry. |
| `fields` | no | The type's fields, **without** media, reference and term fields (they have their own members below). Checked against the type; a field the type does not have is dropped (`unknown_field`). |
| `terms` | no | A term field → term names: `{"tags": ["news", "moving"], "category": "Blog"}`. Names are matched in the entry's language; missing terms are created and published. A name that cannot be used (longer than 2000 characters, matching several terms) is dropped alone (`terms_unavailable`). |
| `refs` | no | A reference field → the `key` (or keys) of other entries: `{"author": "wp:author:2", "related": ["wp:post:99"]}`. They may come later in the file. |
| `media` | no | A top-level media field → `{"src", "alt"}`: `{"cover": {"src": "media/2019/cover.jpg", "alt": "New office"}}`. `src` is a `media/…` path of the bundle or an `https://` address. |
| `html` / `markdown` / `blocks` | at most one | The body. Types without blocks (an author) have none. |

A string or an array is accepted wherever a list of names or keys is expected; an empty string is ignored.

### Fields

- Plain values as the type stores them: strings, numbers, booleans, objects, arrays.
- Dates are RFC 3339 with seconds: `"2019-05-02T10:00:00Z"`.
- The `seo` object (every type with an address has it): `title`, `noindex`, `canonical`, `socialTitle`,
  `socialDescription`, `image`.
- A media value **inside** a plain field (such as `seo.image`) is written as `{"src": "media/…", "alt": "…"}`, with a
  bundle path only; the export writes it so.
- Fields shared by every language of a document (on `blog.post`: `category`, `author`, `related`; on `blog.author`:
  `photo`, `links`, `user`) belong to the default-language entry. A translation's values for them are ignored.
- The types and their fields: the site's admin, the `get_schema` MCP tool, or the module's own code (`blog/fields.go`,
  `pages/pages.go`).

### Body options

- **`html`**: turned into Openholm blocks.

  | HTML | Block |
  |---|---|
  | `p`, loose text | paragraph (empty ones dropped, also those of white space and no-break spaces only, `<p>&nbsp;</p>`) |
  | `h1`–`h6` | heading: h1/h2 → level 2, h3 → 3, h4–h6 → 4 (`heading_changed` for h1, h5, h6) |
  | `ul`, `ol` | list (a nested list is flattened into its parent: `list_flattened`) |
  | `blockquote` | quote (`cite` or `footer` → attribution) |
  | `pre`, `pre > code` | code (language from `class="language-x"`) |
  | `img`, `figure > img + figcaption` | image with alt and caption |
  | `hr` | divider |
  | `table` | one paragraph per row, cells joined with " · " (`table_flattened`) |
  | `iframe`, `video`, `embed`, `object` | a paragraph with a link to the https source (`embed_link`); `script` and `style` are dropped |

  Inline: `strong`/`b`, `em`/`i`, `code`, `br`. Links:
  - to the `source` of another entry of the bundle: a link to that entry (it follows the entry's address);
  - to a file of the bundle: a link to the uploaded file;
  - `https://`, `/…`, `mailto:` (in any case): kept; `http://` is upgraded to https (`http_upgraded`);
  - other schemes: the text only;
  - a link to the old site that is no entry of the bundle stays an absolute https link to the old site.

  Relative addresses (links and `img src`) are resolved against the entry's `source`, else `bundle.json` `site`.
  An `img` is taken from the bundle when its address points at a `media/…` file there, else fetched by https.
- **`markdown`**: turned into HTML (CommonMark), then as `html`.
- **`blocks`**: native Openholm blocks, as an export writes them (a block's `themes`, its texts for single themes,
  travels with it):
  `[{"type": "paragraph", "data": {"spans": [{"text": "Hi", "marks": ["strong"]}]}}]`.
  - Every file is `{"src": "media/…"}` in place of `{"id": "<pid>"}` (in an image block:
    `{"image": {"src": "media/x.jpg", "alt": "…"}}`; in a span link: `{"mediaref": {"src": "media/x.pdf"}}`).
  - A link to another entry is a span with `{"docref": {"type": "<type>", "doc": "<key>"}}`, where `doc` is the
    `key` of the target entry. The export's keys are `openholm:<doc_id>:<locale>`.
  - A global block on the page (module `globals`) is `{"type": "global", "data": {"doc": "<key>"}}`, `doc` the key of the
    global block's entry, as for a link.
  - The blocks schema checks them when the entry is saved; a block it refuses is an issue of the draft
    (`invalid_fields`), fixed in the admin before publishing.
  - Block types: `paragraph`, `heading` (`level` 2–4), `list` (`style` `bullet`|`number`, `start`, `items` of
    `spans`), `quote` (`spans`, `attribution`), `code` (`text`, `language`), `image` (`image`, `caption`, `link`),
    `gallery`, `video`, `divider`, `hero`, `section`, `listing`, and the blocks of the site's theme and modules.
  - A span: `text`, optional `marks` (`strong`, `em`, `code`) and at most one of `href` (`/…`, `https://…`,
    `mailto:`), `docref`, `mediaref`.

### Media

- Allowed files: JPG, PNG, WebP, GIF, SVG, PDF and MP4; at most 32 MB a file and 25 megapixels an image.
- The same bytes are stored once: a second use of a file, in this run or a later one, takes the file the library has.
- `https://` addresses are fetched by the server (public addresses only, the same size limits). An `http://` address
  of a picture (an `img`, a `media` `src`) is fetched by https and reported (`http_upgraded`); when the old site does
  not answer by https, the picture is `media_failed`. A dry run does not fetch or upload anything.
- A file that cannot be taken is reported (`media_failed`), and the entry is written without it.
- A re-run takes again the files an earlier run took (the same address, or a bundle file with the same bytes) from the
  library, without fetching or uploading them, as long as the library still has them live.
- When a re-run cannot take a picture again (the old site is gone and the library lost the file), a media field keeps
  the picture its draft has, and an entry whose body would lose a picture is not updated (`skipped`, `media_failed`).

## Examples

The site's default language is `uk`; `en` is the second one. Each example is one line of `entries.jsonl`, shown
here over several lines.

An **author**:

```json
{"key": "wp:author:2", "type": "blog.author", "locale": "uk", "slug": "olena",
 "fields": {"title": "Олена Коваль", "role": "Редакторка", "bio": "Пише про переїзди та команду.",
            "links": [{"label": "GitHub", "url": "https://github.com/olena"}]},
 "media": {"photo": {"src": "media/authors/olena.jpg", "alt": "Олена Коваль"}}}
```

A **post** in the default language, with an HTML body:

```json
{"key": "wp:post:120", "type": "blog.post", "locale": "uk", "slug": "yak-my-pereikhaly",
 "source": "https://old.example.com/2019/05/yak-my-pereikhaly/",
 "fields": {"title": "Як ми переїхали", "summary": "Коротко про переїзд.", "date": "2019-05-02T10:00:00Z",
            "seo": {"title": "Як ми переїхали до нового офісу", "image": {"src": "media/2019/cover.jpg", "alt": "Новий офіс"}}},
 "terms": {"tags": ["переїзд", "новини"], "category": "Блог"},
 "refs": {"author": "wp:author:2"},
 "media": {"cover": {"src": "https://old.example.com/wp-content/uploads/2019/05/cover.jpg", "alt": "Новий офіс"}},
 "html": "<p>Ми переїхали. Більше <a href=\"/pro-nas/\">про нас</a>.</p><figure><img src=\"/wp-content/uploads/2019/05/team.jpg\" alt=\"Команда\"><figcaption>Уся команда</figcaption></figure>"}
```

Its **translation** into English, with a Markdown body:

```json
{"key": "wp:post:121", "type": "blog.post", "locale": "en", "translationOf": "wp:post:120", "slug": "how-we-moved",
 "source": "https://old.example.com/en/2019/05/how-we-moved/",
 "fields": {"title": "How we moved", "summary": "A short note on the move.", "date": "2019-05-02T10:00:00Z"},
 "terms": {"tags": ["moving", "news"]},
 "markdown": "We **moved**. More [about us](https://old.example.com/pro-nas/)."}
```

The author and the category are shared fields: the translation takes them from `wp:post:120`. The links to
`/pro-nas/` in both posts become links to the page below, whose `source` it is. The English tags have no Ukrainian
terms yet: each gets one with the same title, reported as `term_default_created`, to translate later.

A **page** with native blocks:

```json
{"key": "wp:page:7", "type": "pages.page", "locale": "uk", "slug": "pro-nas",
 "source": "https://old.example.com/pro-nas/",
 "fields": {"title": "Про нас", "description": "Хто ми і що робимо."},
 "media": {"cover": {"src": "media/pages/office.jpg", "alt": "Офіс"}},
 "blocks": [
   {"type": "heading", "data": {"level": 2, "spans": [{"text": "Хто ми"}]}},
   {"type": "paragraph", "data": {"spans": [{"text": "Невелика команда. Читайте, "},
     {"text": "як ми переїхали", "docref": {"type": "blog.post", "doc": "wp:post:120"}}, {"text": "."}]}},
   {"type": "list", "data": {"style": "bullet", "items": [{"spans": [{"text": "Дизайн"}]}, {"spans": [{"text": "Розробка"}]}]}},
   {"type": "image", "data": {"image": {"src": "media/pages/team.jpg", "alt": "Команда"}, "caption": "Офіс у 2019"}}
 ]}
```

## Limits

- The upload through the admin API: at most 512 MB.
- A zip: at most 2 GiB unpacked in all; `entries.jsonl` at most 256 MiB; `bundle.json` at most 1 MiB.
- A zip whose entry names leave the bundle (`..`, an absolute path, a backslash, a control character) is refused
  whole.
- A redirect starts from a path only: a `source` with a query (`/?p=123`) gets none. Redirects are 301, one hop, from
  an address no live page has.
- A translation needs its default-language original; there are no translations without one.
- Not carried: forms, menus, settings, users, comments, the terms' own descriptions and the published state.

## The report

```json
{"created": 3, "updated": 1, "unchanged": 0, "skipped": 1, "failed": 0, "termsCreated": ["blog_tags: переїзд"],
 "items": [{"key": "wp:post:120", "result": "created", "entryId": "…",
            "problems": [{"key": "wp:post:120", "line": 2, "code": "slug_taken", "message": "…"}]}],
 "problems": [{"line": 7, "code": "invalid_line", "message": "…"}]}
```

- `result`: `created`, `updated`, `unchanged` (imported before, and the bundle gives the draft it has: nothing is
  written), `skipped`, `failed`; in a dry run `would_create`, `would_update` and `unchanged`; in an export `exported`
  (and `exported` counts them).
- `items` follow the bundle's order. `problems` at the top are the lines that are not entries.
- `transfer-run` (and the MCP tool `transfer_run`) lists by default only the entries with something to tell: those
  not `created`, `updated`, `unchanged`, `would_create`, `would_update` or `exported`, and those with problems. The
  counts always cover every entry. `all=true` gives every entry; `offset` and `limit` page the list.
- `error` (API runs only, and only in a failed run) says why the run failed as a whole: an unreadable bundle, or
  `the run did not finish` for a run still queued or running 2 h 30 min after its start (after it was asked for, if
  it never started) whose job is gone from the background queue (it died with the server). A run whose job is still
  waiting or running, a retry included, is not ended.

### Problem codes

| Code | Meaning |
|---|---|
| `invalid_line` | The line is not a valid entry (bad JSON, no key, `fields` not an object), or a default-language entry has `translationOf`. Skipped. |
| `duplicate_key` | An earlier line has the same key. The later line is skipped. |
| `body_count` | More than one of `html`, `markdown`, `blocks`. Skipped. |
| `unknown_type` | The site has no such content type. Skipped. |
| `unknown_locale` | The language is not one of the site's. Skipped. |
| `missing_original` | A translation without `translationOf`, or its original is not in the bundle nor imported before, or is of another type. Skipped. |
| `original_not_default` | The original named by `translationOf` is not in the default language. Skipped. |
| `unknown_field` | A field the type does not have, or given in the wrong member (a media field in `fields`). Dropped. |
| `invalid_fields` | The draft does not pass the type's rules (a required field is missing, a value too long). Imported; fix it before publishing. |
| `media_failed` | A file could not be taken (not in the bundle, not https, too large, unsupported). The entry is written without it; on a re-run a media field keeps its draft's picture, and an entry whose body would lose a picture is skipped. |
| `slug_taken` | The address was taken; the entry got a suffixed one. |
| `table_flattened` | A table became one paragraph per row. |
| `embed_link` | An embed became a link to its source, or was dropped without an https source. |
| `http_upgraded` | An `http://` link, embed source or picture address became `https://`. |
| `list_flattened` | A nested list was flattened into its parent list. |
| `heading_changed` | A heading level was changed to fit 2–4. |
| `invalid_block` | A block did not pass the blocks schema and became a paragraph of its text, or the body could not be read. |
| `terms_unavailable` | The terms could not be set (the installation has no taxonomy for the import, or the vocabulary failed), or one name could not be used (too long, matching several terms). Dropped; the other names of the field stay. |
| `term_default_created` | A term named in a translation had no default-language row; one with the same title was created, to translate later. |
| `ref_missing` | A reference or a link names a key that stands for nothing (or an entry of a type the field does not take). Left out; the link text stays. |
| `redirect_query` | The `source` has a query: no redirect is possible. |
| `redirect_refused` | The redirect would be refused at publish (a live page has that address, another entry redirects from it, a loop), or it was refused at the entry's last publish (publish it again once the cause is gone). The entry is imported. |
| `edited_since_import` | The draft was edited (or the entry deleted) since its import: skipped. `force` overwrites it (or imports it again). |
| `write_failed` | The entry could not be saved (it is removed again when this run created it), or its references could not be saved. |
| `form_missing` | Export: a block names a form; forms are not in a bundle, so the target site needs a form with that id. |
| `media_not_exported` | Export: a file could not be put in the bundle (gone from the library, a dark-mode version); left out. |

## Running it

### On the server (CLI)

```sh
openholm import --site S --file BUNDLE.zip|DIR [--dry-run] [--force]   # prints the report; exit 1 if an entry failed
openholm export --site S --out FILE.zip                                 # every entry in every language, as drafts
```

`S` is the site id or its name. Both run next to the running server.

In a Docker installation the command runs in the container, so the bundle must be inside it: the data directory is
`/data` (`OPENHOLM_DATA_DIR`), a named volume shared by the running container and a one-off one. With the compose
service `site` of the core's `examples/site`:

```sh
docker compose cp bundle.zip site:/data/bundle.zip
docker compose run --rm -T site import --site S --file /data/bundle.zip --dry-run   # then without --dry-run
docker compose exec site rm /data/bundle.zip
```

An export is written the same way (`--out /data/export.zip`) and copied out with
`docker compose cp site:/data/export.zip .`. The admin API below needs none of this: it takes the upload itself.

### Through the admin API or MCP

The owner's token with the settings grant (or an owner signed in to the admin) calls these. `{site}` is the site id.

| Operation | Call |
|---|---|
| `transfer-import` | `POST /api/v1/modules/transfer/{site}/import?dryRun=1&force=1`, multipart `file` → 202 `{"run": id}` |
| `transfer-export` | `POST /api/v1/modules/transfer/{site}/export` → 202 `{"run": id}` |
| `transfer-run` | `GET /api/v1/modules/transfer/{site}/runs/{run}?all=true&offset=0&limit=100` → `{status, kind, dryRun, startedAt, finishedAt, report, itemsTotal, itemsMatching}` |
| `transfer-stop` | `POST /api/v1/modules/transfer/{site}/runs/{run}/stop` → 204 |
| `transfer-file` | `GET /api/v1/modules/transfer/{site}/runs/{run}/file` → the zip of a done export |
| `transfer-commands` | `GET /api/v1/modules/transfer/{site}/commands?path=…&dryRun=1` → the curl lines below |

An agent's flow:

1. Write the bundle zip on the machine where it runs.
2. Call the MCP tool `transfer_commands` (site, path, dryRun). It answers three curl lines with `$OPENHOLM_TOKEN`:
   `import`, `startExport` and `download`.
3. Run the `import` line in a shell where `OPENHOLM_TOKEN` holds the API token. It prints `{"run": id}`.
4. Call `transfer_run` (site, run) until `status` is `done`, `failed` or `stopped`, then read the report. Start with
   `dryRun`, fix the converter, then run it for real. The report of a run has the counts of every entry and, by
   default, only the entries with something to tell (skipped, failed, or with problems); `all=true` lists every
   entry, and `offset` / `limit` (default 100, at most 1000) page the list. `itemsTotal` counts every entry,
   `itemsMatching` the entries of the list asked for.
5. `transfer_stop` (site, run) stops an import between two entries; the drafts written so far stay, and a later run
   of the same bundle carries on.

For an export: run `startExport`, wait for `done` with `transfer_run`, then the `download` line with the run id in
place of `RUN`.

- Runs work one at a time with the other heavy jobs, and have 2 hours.
- The uploaded zip is deleted when its run ends. A run, its report and an export's zip are kept 30 days.
- Statuses: `queued`, `running`, `done`, `failed` (the report's `error` says why), `stopped`. A run still queued or
  running 2 h 30 min after its start is marked `failed` when it is read or by the daily clean-up.
