---
fits: [seo, social-sharing, structured-data, redirects, sitemap]
industries: [any]
setup: S
---
## For the client
Search engines and social networks see every page properly: its title and description, a picture when the link is
shared, the other languages of the page, a sitemap and structured data. Old addresses can be sent to new ones.

## Gives
- Search fields on every page, post, project or term that has a public address: a title for search results, a switch
  that hides the page from search engines, a canonical address, a title, description and picture for social networks.
- Suggestions in the publish checklist, which never stop publishing: no description or one longer than search results
  show, a page title too long for them, no picture for shared links.
- Site defaults in the admin: whether a person or an organization publishes the site and its name in each language,
  a pattern for page titles, a default picture for shared links, and a switch that keeps the whole site out of search
  engines until launch.
- In the head of each page: the title, a meta description (the page's own, else the first 160 characters of its
  text), the canonical address, Open Graph and Twitter card tags with a 1200 × 630 picture, links between the
  languages of the page, and structured data (JSON-LD) for the website, the page and its publisher with the site's
  social links and, for an organization, its logo; other modules add to it (projects, posts, the person's
  profile).
- `/sitemap.xml` with every live page that search engines may index, its last publication and its other languages;
  `/robots.txt` that follows the visibility switch.
- `/llms.txt` for AI search and assistants: the site name, tagline and an intro of its own, then the live pages search
  engines may index in the default language, grouped by kind, each with its description and its other languages.
  It follows the visibility switch and has a switch of its own.
- A Redirects screen: permanent redirects from an old address to a page of the site or to an outside https address.
  Each is checked before saving (no redirect over a live page, no loops, no chains of two hops); the query string is
  passed on. An AI assistant can list, add and change redirects, not delete them. On a site where every language is
  in its address (`/en/about`), a redirect can start from an old address without the language (`/old-page`) or from
  one with it (`/en/old`).

## Limits
- A new site is hidden from search engines until the visibility switch is turned on.
- Redirects match one exact address each: no wildcards, patterns or redirects of a whole section; permanent (301)
  only, no temporary redirects or "gone" answers; no import from a spreadsheet.
- `robots.txt` is all or nothing: no rules per crawler or per section.
- One sitemap file: no sitemap index and no image, video or news sitemaps.
- `llms.txt` lists titles, addresses and descriptions in the default language only: no `llms-full.txt` with whole
  pages, no Markdown copies of pages, no choice of which pages it lists.
- Structured data covers the website, its pages and the publisher (its name, site address, social links and logo):
  no local business with address and opening hours, products, events, FAQ, reviews or ratings of its own.
- Open Graph language tags only for English and Ukrainian; pages in other languages get none (the links between
  languages still work).
- No keyword analysis, content scoring or audit, and no link to Search Console or other webmaster tools.
- No promise of rich results: the markup helps search engines understand pages, it does not add stars or cards.

## Extension points
- Template overrides `seo/meta`, `seo/opengraph`, `seo/twitter`, `seo/hreflang` and `seo/jsonld` in the theme (S): change one part of the head and keep the rest.
- `seo.AddPublisher` in a module in the client's repo (M): more properties of the publishing person or organization in the structured data (a postal address, a phone, a founding date); a person stays a Person; an organization is a node of its own in the graph and may take a more specific schema.org type (`Dentist`, `Restaurant`).
- `seo.AddNodes` in a module in the client's repo (M): nodes on every page of a site (a business's locations), after the page's own; each with an `@id` under the site address.
- `seo.NewHead` with `seo.Provider` and `Head.Nodes` in a module in the client's repo (M): the client's own public pages get the full head and structured data nodes of their own (an event, a product).
- `content.TypeDef` with `SEO` and `seo.FieldsProperty` on a content type of the client's own (S): its entries get the search fields and appear in the sitemap.
- `seo.CheckRedirect`, `AddRedirect`, `UpdateRedirect`, `DeleteRedirect` and `RedirectTarget` on `*seo.Module` in a module in the client's repo (M): manage redirects from Go with the same checks as the Redirects screen (a refusal is a `module.ValidationError`, a missing redirect `seo.ErrRedirectNotFound`; `RedirectTarget` reads one back); every write announces the change (and empties the site's render cache, so write only what changed).
