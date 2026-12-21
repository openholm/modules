---
fits: [text-pages, home-page, landing-page, simple-site]
industries: [any]
setup: S
---
## For the client
The ordinary pages of a site: the home page, about, services, contacts, legal pages. Each is built from blocks and
exists in every language of the site.

## Gives
- A Pages list in the admin: a page has a title, a description, a cover image, the search fields of the `seo` module
  and its blocks; a new empty page can start from one of the theme's starters.
- A home page at the root of each language; every other page at `/<slug>`, with its own slug per language.
- Renaming a page keeps the old address working with a permanent redirect.
- The cover is the page's main image and, unless the page's search fields name another, its picture when shared on
  social networks.
- Pages can be linked from menus and from text in other pages; with the `seo` module they are listed in the sitemap.
- A plain default page template, so a theme that defines nothing still shows every page.

## Limits
- One level of addresses only: no nested pages (`/services/web-design`), no parent and child pages, no breadcrumbs.
- No layout choice per page in the admin: every page uses the theme's page template unless the theme has a template
  named after that page's slug.
- No password-protected or members-only pages.
- No custom HTML, CSS or scripts per page.
- No blog features: no dates, authors, categories or feeds (the `blog` module has them).

## Extension points
- Template override `page/pages.page/<slug>` in the theme (S): a page with a layout of its own, the home page first.
- Template override `page/pages.page` in the theme (S): another layout for every page.
