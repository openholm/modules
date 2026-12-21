---
fits: [personal-site, portfolio, landing-page, services]
industries: [any]
setup: S
---
## For the client
Ready-made page sections: an opening with your projects, services as cards, experience in numbers, reviews, a career by
years, facts and a call to action. One block is one section, so a page is built and reordered section by section.

## Gives
- Ten blocks for any page, each a whole section with its own heading, short text and link:
  - a home opening with two buttons and the first projects; an opening for other pages with a story, a portrait, a
    contact form or links to the parts of the page;
  - cards in columns or as a list, the projects of the site, experience as figures and areas, reviews, years of work
    with the cases of each year, facts, a section of text, a call to action.
- The same section in every language of the site, filled per language.
- Plain default templates; a theme draws each section in its own look and can hide fields it does not use.

## Limits
- No blocks inside a section and no free columns: a section holds exactly its own fields.
- Projects are the first ones of the `portfolio` module's order; they cannot be picked one by one or filtered.
- One form per page opening, made in the `forms` module; no other section holds a form.
- Reviews are typed by hand: no import from a review service, no ratings, no photos of authors.
- Needs the `portfolio` and `forms` modules in the build, also when a site uses neither.

## Extension points
- Template override `block/<type>` in the theme (S): a section in the site's own design.
- The theme's `supports` list in `theme.json` (S): which sections and fields the editor offers.
