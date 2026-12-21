# blog

A blog on top of `content` and `taxonomy`: posts, authors, tags and categories, the feed with its pages, a post page,
the pages of a tag, a category and an author, an RSS feed per language and the `latest-posts` block.

## Wiring

```go
b := blocks.New()
c := content.New(b)
tax := taxonomy.New(c)
blog.New(c, tax)                              // at /blog
blog.New(c, tax, blog.WithBasePath("/news"))  // at /news, on every site of the build
```

The base path starts with `/`, has no trailing `/` and is made of slugs (`/news`, `/journal/posts`); another value
fails the start. The language prefix comes before it (`/en/blog`). Requires `content` >=0.2.8, `blocks` >=0.2.6,
`pages` >=0.1.2 (the feed's head), `seo` >=0.1.4 (feed links, `og:type`) and `taxonomy` >=0.1.1. A site switches the
module off in Settings → Modules like any other.

## Content

`blog.post` (admin: Content → Posts, with Categories, Tags and Authors under it):

| Field | Notes |
|---|---|
| `title` | required, ≤ 200 |
| `summary` | ≤ 500; cards, RSS, meta description |
| `date` | RFC 3339 date-time (`2026-03-04T10:00:00Z`, optional fractions, `Z` or `±HH:MM`), optional: the publish date shown and ordered by; empty = the first publication. Another form is a validation issue at `/fields/date` (the draft keeps it, publishing is refused with 422) |
| `category` | one term of `blog_categories`, **shared** by every language |
| `tags` | terms of `blog_tags`, per language |
| `cover` | image; card image and social image unless `seo.image` is set |
| `author` | one `blog.author` document, **shared**; a new post starts with the author whose `user` is the signed-in user |
| `related` | up to 6 `blog.post` documents, ordered, **shared** |
| `seo` | the seo fields |

`blog.author`: `title` (the name, required), `role` (≤ 120), `bio` (≤ 1000) per language; `photo`, `links` (≤ 10
`{label, url}`, `url` http(s)) and `user` (the admin user id this author is) **shared**; `seo`. Address
`<base>/author/<slug>`. An admin user is at most one author per site: saving an author whose `user` another author of
the site already has (drafts included) is refused with 422 at `/fields/user`, naming that author.

Shared fields (`x-openholm-shared`) are owned by the default-language row; the other languages read its live values,
none while it is not live.

Vocabularies: `blog_tags` (flat, `<base>/tag/<slug>`) and `blog_categories` (a tree, `<base>/category/<slug>`, or
nested `<base>/category/<parent>/<slug>` by the site setting). Permissions: posts `blog.create`, `blog.edit`,
`blog.edit.own`, `blog.publish`, `blog.delete`; terms `blog.terms.{create,edit,publish,delete}`; authors
`blog.authors.{create,edit,publish,delete}`.

Settings group `blog` (per site, Settings → General): `perPage` (1–50, 10) and `categoryPaths` (`flat` | `nested`,
`flat`).

## Public pages

| Address | Page | Template chain | `.Data` |
|---|---|---|---|
| `<base>` | the feed, page 1, headed by the pages entry `blog` when it is live | `page/blog.index` | `FeedView` |
| `<base>/page/<n>` | feed page n ≥ 2; `/page/1` → 301 `<base>`; 0, `02`, not a number or past the last page → 404 | `page/blog.index` | `FeedView` |
| `<base>/<slug>` | a post; a former slug → 301 | `page/blog.post/<slug>`, `page/blog.post` | `PostView` |
| `<base>/tag/<slug>` (+`/page/<n>`) | a tag: its live posts in the language | `page/blog.tag` | `TermView` |
| `<base>/category/<path>` (+`/page/<n>`) | a category: its live posts and those of the categories below it, its child categories | `page/blog.category` | `TermView` |
| `<base>/author/<slug>` (+`/page/<n>`) | an author: name, role, photo, bio, links, their live posts in the language | `page/blog.author` | `AuthorView` |
| `<base>/rss.xml` | RSS 2.0 of the language | — | — |

Posts are ordered by their effective date (`date`, else the first publication), newest first, then by entry id. An
empty feed is a 200 page with an empty state. Every blog page links its language's feed in the head
(`seo.Page.Feeds`); a post's `og:type` is `article`.

Tag, category and author pages:

- A term or author with no live row in the request language is a 404 (its default-language row is not shown there).
- `<path>` is the category's address in the site's mode: `generics` (flat) or `tutorials/go/generics` (nested). Any
  other address of a live category (an old slug, the other mode, a trailing `/`) answers 301 to the current one, its
  page number kept; so does a tag's or an author's former slug, and a page's address with a trailing `/`
  (`…/category/go/page/2/`). A trailing `page/<n>` after a category's path is its page n when n is a page number;
  otherwise the whole path is a category's (a category slugged `page`: `…/category/page`, its child
  `…/tutorials/page/go` in nested mode).
- Paging is the feed's: `/page/1` → 301 to the first page; 0, `02`, not a number or past the last page → 404.
- A live term or author with no live posts in the language (for a category: none on it or below it, the set
  `taxonomy.EntriesOf` counts) is a 200 page with the empty state and `noindex`; the sitemap leaves it out in that
  language (taxonomy's sitemap rule for terms, the blog's `SitemapPath` for authors), and the hreflang links of the
  other languages' pages do not point at it. The language switcher (`.Translations`) still lists it.
- hreflang links are on the first page only, between the term's (author's) first pages, with nested addresses in
  nested mode. The feed's hreflang links likewise name only the languages whose feed has posts.

Previews: the editor's preview of a post, an author, a tag and a category renders its draft like its page (an
author's or a term's first page, with the live posts that page lists); the tags' and categories' previews are given to
taxonomy through `Vocabulary.Preview`.

### Views

`FeedView`: `.Title` (the `blog` page's title, else the public string `blog.title`), `.Page` (`*content.View` of the
`blog` page, nil when none is live), `.Posts` (`[]PostCard` of this page), `.Pager`, `.Categories`
(`[]CategoryLink`: the categories with live posts of the language on them or below them, in tree order, for a
sidebar; a parent with posts only below it stays), `.Translations`, `.SEO`.

`CategoryLink`: the fields of `taxonomy.TreeTerm` — `.Doc`, `.Title`, `.Slug`, `.Locale`, `.Path` (titles above it,
joined by ` › `), `.Parent`, `.Depth` (0 at the top level), `.Count` (live posts in the language, the categories below
included), `.Children` (the number of categories listed right under it) — and `.URL`, its page in the language by the
site's category address mode (flat or nested).

`PostView`: `.Entry`, `.Title`, `.Summary`, `.Date` (`time.Time`, the effective date), `.DateText` (`YYYY-MM-DD` in
the site's time zone), `.ReadingTime` (minutes, 200 words a minute, at least 1), `.Cover` (`*module.MediaRef`),
`.Blocks`, `.Category` (`*TermLink`), `.Crumbs` (`[]TermLink`: the categories above `.Category`, top-level first),
`.Tags` (`[]TermLink`), `.Author` (`*AuthorCard`), `.Related` (`[]PostCard`), `.Translations`, `.SEO`, `.JSONLD`,
and the method `.DocID`.

`TermView` (tag and category pages): `.Title`, `.Description` (the term's, in the language), `.Kind` (`tag` or
`category`), `.Crumbs` (`[]TermLink`: the categories above a category, top-level first; empty for a tag),
`.Children` (`[]TermLink`: the categories right under a category that have live posts of the language on them or
below them, in tree order; empty for a tag), `.Categories` (`[]CategoryLink`: the category tree as in the feed, for a
sidebar; nil for a tag), `.Posts`, `.Pager`, `.Translations` (the languages the term is live in, at its addresses there), `.SEO`.

`AuthorView`: `.Name`, `.Role`, `.Bio`, `.Photo` (`*module.MediaRef`, nil for none), `.Links` (`[]Link`: `.Label`,
`.URL`), `.Posts`, `.Pager`, `.Translations`, `.SEO`, `.JSONLD`.

`FeedView`, `PostView` and `AuthorView` carry `.JSONLD`: the page's own structured data, which the default templates
print with `jsonld` in a `<script type="application/ld+json">` of its own (part `blog/jsonld`), next to the seo head's
`WebSite`/`WebPage` graph and never repeating it (nodes point at the page's `<canonical>#webpage`):

- feed: a `Blog` (name, url, inLanguage, description), `@id` and url the feed's first page on every page of it;
- post: a `@graph` of a `BlogPosting` (headline, description, image, `datePublished` = the effective date,
  `dateModified` = the last publication, author `Person` {name, url, image, sameAs = the author's links},
  `articleSection` = the category, `keywords` = the tags, inLanguage, url, mainEntityOfPage) and a `BreadcrumbList`
  (the blog › the categories above the post's › its category › the post; a category without a page in the language
  is left out);
- author: a `ProfilePage` whose `mainEntity` is a `Person` (name, jobTitle = role, description = bio, image, url =
  the author's first page, sameAs = links); the `ProfilePage` is the page's `WebPage` node itself (`@id`
  `<canonical>#webpage`). A person's image is the photo through the preset `thumb`.

Related posts (`PostView.Related`, at most 3): the post's `related` posts in their order, then the posts sharing most
tags and categories with it (`taxonomy.Related`), newest first; only posts live in the page's language, never the post
itself or one twice.

`PostCard`: `.Title`, `.Summary`, `.URL`, `.Date`, `.DateText`, `.ReadingTime`, `.ReadingText` (the reading time as
the public string `blog.minutes` for that count, as `{{ .T "blog.minutes" n }}` gives it: `3 min read`), `.Cover`,
`.Category`.
`TermLink`: `.Title`, `.URL` (empty when the term has no page). `AuthorCard`: `.Name`, `.Role`, `.URL`, `.Photo`.
`Pager`: `.Page`, `.Pages` (at least 1), `.Prev`, `.Next` (addresses, empty at the ends).

A tag, category or author without a live row in the page's language is shown by its default-language title with
no link: its `.URL` is empty (there is no page of it in that language), and the default templates print the title
alone. The same holds for `TermView.Crumbs` and `.Children`, the cards of related posts and of the block, and the
block's "All posts" link (none for a term without a page in the language).

### Default templates and the frame

The defaults (`templates/blog.html`) print their content between the theme's `frame/start` and `frame/end` when the
theme defines both (core theme reference, "The frame"); otherwise each page is a bare standalone document with the
seo head and a language switcher. Every view has `.Translations`, which a frame may read. Parts a theme may reuse or
override: `blog/start`, `blog/end`, `blog/cards`, `blog/pager` and `blog/jsonld` (take the page's View),
`blog/term-page` (the tag and category page), `blog/card` and `blog/card-h3` (a `PostCard`, one `<li>` of a
`.post-list`, its title an `<h2>` or an `<h3>`; both made of `blog/card-cover` and `blog/card-meta`), `blog/date` (a
post or card), `blog/term` (a `TermLink`), `blog/author` (an `AuthorCard`).

Class names for CSS:

| Class | Element |
|---|---|
| `.blog-feed` | the feed's wrapper |
| `.blog-term` | a tag's or category's page, with `.blog-tag` or `.blog-category` (`.term-crumbs`, `.term-description`, `.term-children` inside) |
| `.blog-author` | an author's page (`.author-profile` with `.author-photo`, `.author-name`, `.author-role`, `.author-bio`, `.author-links` inside) |
| `.post-list`, `.post-card` | the list of cards and one card (`.post-card-cover`, `.post-card-title`, `.post-card-summary` inside); `.post-card-title` is an `<h2>` in the lists of the feed, tag, category and author pages (under the page's `<h1>`) and an `<h3>` in `.post-related` and `.latest-posts` (under their `<h2>`) |
| `.blog-empty` | the empty state of a list |
| `.post` | the post's `<article>` (`.post-cover`, `.post-summary` inside) |
| `.post-meta` | the line of date, reading time and category (`.reading-time`, `.post-category`) |
| `.post-tags` | the post's tags |
| `.author-card` | the post's author (`.author-photo`, `.author-name`, `.author-role`) |
| `.post-related` | the related posts under a post (an `<h2>` and a `.post-list`) |
| `.latest-posts` | the block (`.latest-posts-title`, a `.post-list`, `.latest-posts-more`) |
| `.pager` | the links to the newer and older pages (`.pager-page`) |

Public strings (`i18n/`): `blog.title`, `blog.empty`, `blog.minutes` (`{{.Count}}`), `blog.tags`, `blog.pages`,
`blog.newer`, `blog.older`, `blog.related`, `blog.all` (the block's link), `blog.breadcrumbs` (label of
`.term-crumbs`), `blog.subcategories` (label of `.term-children`).

## Block `latest-posts`

Defined with `c.Blocks().Define`, template `block/latest-posts` (`templates/block-latest-posts.html`). Data:

| Field | Schema |
|---|---|
| `title` | string ≤ 120, optional: the block's heading |
| `count` | integer 1–12, default 3 |
| `category` | a terms field of `blog_categories`, Max 1, no creation: the posts of that category and the ones below it |
| `tag` | a terms field of `blog_tags`, Max 1, no creation |

`category` and `tag` together (both non-empty) are refused by the schema: one filter at most. The prepare step adds
`posts` (`[]PostCard`: the `count` newest live posts of the page's language, filtered), `more` (the feed's address, or
the filter term's page in the language; empty when that term has none there) and `moreText` (`blog.all`). The
default template prints the title (`<h2>`), the cards (`blog/card-h3`) and the link; with no posts it prints nothing
at all. A publish of any post drops the page (`type:blog.post`).

### RSS

`<base>/rss.xml`, one per language: the 20 newest posts, with title, link and guid (the absolute address on the
primary host), `pubDate` (the effective date), `dc:creator` (the author's name), `category`, the summary as
`description` and the cover as `<enclosure>` (length 0). The channel is titled `<site> — <blog.title>`, described by
the site's tagline. `Content-Type: application/rss+xml; charset=utf-8`.

## Render cache

Feed, post, tag, category, author and RSS pages and the block are tagged `type:blog.post` (any post published,
unpublished or trashed drops them), the post page with its `doc:`, the author's `doc:` and taxonomy's tags of the
terms shown; term pages with taxonomy's tags (`taxonomy:<vocabulary>`, `doc:<term>`); author pages with the author's
`doc:`; the feed and the post page (its breadcrumbs) with the `blog` page's `doc:` (or `type:pages.page` while there
is none). A settings change drops the whole site.
