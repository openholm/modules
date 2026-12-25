---
fits: [business-site, local-business, structured-data]
industries: [any]
setup: S
---
## For the client
The business's phones, addresses and opening hours live in one place: change them once and every page shows the new
ones. Search engines learn what the business is, where it is and when it is open, from the structured data of every
page.

## Gives
- Site settings in the admin, under their own permission (a manager can edit opening hours without the other site
  settings): type of business, legal name, company and VAT numbers, price range, phones, e-mail, area served, and up
  to 20 locations, each with an address, coordinates, a map link, phones, e-mail, opening hours (a week grid in the
  admin, one or two ranges a day, past midnight) and exceptions (holidays, other hours). Texts per language.
- The `seo` module adds them to the site's JSON-LD: one location makes the publisher a LocalBusiness of the chosen type
  (Restaurant, Dentist, Shop…) with its address and opening hours; two or more add a LocalBusiness per location that
  belongs to the organization. Past exceptions leave the site by themselves, within an hour after midnight.
- The template func `org` for themes: phones with tel: links, one-line addresses, opening hours merged into rows
  ("Mon–Fri 09:00–18:00"), the nearest exceptions.
- A Contacts block that shows one location or all of them: address, phones, e-mail, hours, exceptions, a map link.

## Limits
- Only when the site's SEO defaults say it is published by an organization; on a personal site it adds nothing.
- No page per location and no list of locations; no "open now" badge (pages are cached).
- Up to 20 locations, 5 phones each, 14 hours rows and 30 exceptions per location.
- No embedded maps: a link to a map service only.
- One site: the data is not shared with other sites of the same installation.
- No promise of rich results: the markup helps search engines understand the business.

## Extension points
- Template override `block/org-contacts` in the theme (S): the Contacts block in the theme's look.
- `org` in the theme's templates (S): contacts in the header or footer, a page of opening hours.
