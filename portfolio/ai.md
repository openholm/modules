---
fits: [portfolio, case-studies, personal-site, structured-data]
industries: [any]
setup: S
---
## For the client
A projects section: a list of the work done and a case page for each project, with its facts, links and a body built
from blocks, in every language of the site. Other pages can show the projects of one kind of work.

## Gives
- A Projects list in the admin: a project has a title, a summary, a type (a work or a piece of software), a status
  (released, soon, in development), platforms, a stack, categories, a role, a cover image with an optional dark
  version, a download link and a source code link, the search fields of the `seo` module and a body of blocks.
- A listing of all live projects at `/projects`, headed by the blocks and title of the page with the slug `projects`
  (from the `pages` module) when there is one.
- A case page per project at `/projects/<slug>` with its facts, links and blocks and a link to the next project;
  a renamed project keeps its old address working, and `/<slug>` redirects to the case page when no page has that
  address.
- A feature block for other pages: a section about one kind of work (heading, text, points with an optional title
  of their own, a note) that lists the projects whose categories include the block's anchor.
- With the `seo` module: projects in the sitemap, and structured data describing each project as a creative work or
  a software application made by the site's publisher.
- Plain default templates and English and Ukrainian interface texts.

## Limits
- Fixed addresses: the listing is always `/projects`; there is no option to move it.
- Fixed order: by status (released, soon, in development), then by title. No manual order, no dates, no pagination:
  the listing shows every live project on one page.
- Fixed fields: no client name, year, budget, testimonial or gallery field of its own (a gallery goes in the body as
  a block). Adding a field needs a change in the module.
- Categories are free words typed on each project (up to 10), not managed terms: no category pages, no filters on
  the listing; they only feed the feature block.
- The default listing and case templates are bare documents without the site's header, footer or styles; a styled
  portfolio needs the theme's own project templates (the core's default theme has none).
- No download counts, ratings or prices; the download link points at a file hosted elsewhere.

## Extension points
- Template overrides `page/portfolio.index` and `page/portfolio.project` in the theme (M): the listing and case pages in the site's design.
- Template override `page/portfolio.project/<slug>` in the theme (S): one project with a layout of its own.
- Template overrides `block/feature` and `portfolio/card` in the theme (S): another feature section and project card.
- Theme strings `i18n/<locale>.json` with `portfolio.` keys (S): other wording of statuses and labels, or a language the module does not ship.
