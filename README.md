# Openholm modules

The shared modules of [Openholm](https://github.com/openholm/core), one Go module (`openholm.com/modules`) with a
package per module:

| Module | What it adds |
|---|---|
| `blocks` | the building blocks of every page: text, headings, pictures, galleries, video, cards |
| `content` | the store behind every page, post and project: languages, drafts, revisions |
| `pages` | ordinary pages built from blocks, the home page included |
| `seo` | titles, descriptions, social pictures, sitemaps, redirects, structured data |
| `forms` | forms on the pages, their inbox in the admin, mail and Telegram notifications |
| `taxonomy` | categories and tags, translated, picked in the editor |
| `globals` | global blocks: sets of blocks stored once per site that pages show |
| `blog` | posts with authors, categories and tags, their lists, pages and feeds |
| `portfolio` | projects: a list of the work and a case page for each |
| `profile` | who stands behind a personal site, for search engines |
| `releases` | download buttons for the latest version of an app, from its GitHub releases |
| `sections` | ready-made page sections: projects, services, numbers, reviews, career |
| `transfer` | moving an old site's content in, and a site's content out, as a bundle |

A site picks the modules it uses in its `main.go` (see the core's
[Start a site](https://github.com/openholm/core/blob/main/docs/start-a-site.md)). Each module's `ai.md` describes it
for people and AI assistants.

## Licence

MIT, see [LICENSE](LICENSE). Contributions: [CONTRIBUTING.md](CONTRIBUTING.md). Security reports:
[SECURITY.md](SECURITY.md).

## Name and logo

The MIT licence covers the code, not the name. Openholm and its logo name this project. Use them for your own product
or service only in a way that does not suggest it is the official Openholm or endorsed by it.
