---
fits: [blog, news, rss-feed, categories, tags, entry-listing, structured-data]
industries: [any]
setup: S
---
## For the client
A blog or news section: posts with authors, categories and tags, a paged list of posts, pages for each category, tag
and author, an RSS feed, and a block that shows the latest posts on any page, in every language of the site.

## Gives
- Posts in the admin: a title, a summary, a body of blocks, an optional publish date, one category, tags, a cover
  image, one author, up to 6 hand-picked related posts and the search fields of the `seo` module; a new post starts
  with the signed-in user's author. The category, author and related posts are set once for all languages.
- Categories (a tree) and tags (a flat list), translated, from the `taxonomy` module; editors can create them while
  writing a post. Category addresses are flat or follow the tree, by a site setting; old addresses redirect.
- Authors: a name, role and bio per language, a photo, up to 10 links, and the admin user the author is.
- Public pages under `/blog`: the feed, headed by the blocks of the page with the slug `blog` when there is one, with
  a number of posts per page set per site (1 to 50); a page per post with its date, reading time, category path,
  tags, author and up to 3 related posts (hand-picked first, then those sharing the most terms); paged lists for each
  tag, category (with the categories below it) and author. A renamed post keeps its old address working.
- An RSS feed per language with the 20 newest posts: title, summary, date, author, category and cover.
- A latest-posts block for other pages: 1 to 12 newest posts, optionally of one category or one tag, with a link to
  all of them.
- Structured data for search engines: the blog, each post as an article with breadcrumbs, each author as a profile
  page; posts, terms and authors in the sitemap with their languages.
- Default templates inside the theme's header and footer when the theme provides them (the core's default theme
  does), with documented class names a theme can style; English and Ukrainian interface texts.

## Limits
- No comments, no newsletter or e-mail subscription, no likes or share buttons.
- No scheduled publishing: a post goes live when someone publishes it; the date field only changes the date shown and
  the order.
- The RSS feed carries the summary, not the full text; no feeds per category or tag, no Atom.
- No archives by year or month and no search within the blog.
- One category and one author per post.
- One blog per site, at the same address on every site of the installation (`/blog` unless the build sets another);
  editors cannot change it in the admin.
- No import of its own: posts and authors from WordPress or other platforms come in through the `transfer` module,
  from a bundle someone writes.
- A theme that provides no header and footer for module pages shows the blog as bare pages without the site's menu.

## Extension points
- Theme templates `frame/start` and `frame/end` (S): blog pages inside the site's header, menu and footer.
- Template overrides `page/blog.index`, `page/blog.post`, `page/blog.tag`, `page/blog.category` and `page/blog.author` in the theme (M): every blog page in the client's own layout.
- Template overrides of the parts `blog/card`, `blog/card-h3`, `blog/pager`, `blog/author`, `blog/term-page` in the theme (S): change one part and keep the default pages.
- Template override `page/blog.post/<slug>` in the theme (S): one post with a layout of its own.
- Template override `block/latest-posts` in the theme (S): another layout of the block.
- Theme strings `i18n/<locale>.json` with `blog.` keys (S): other wording, or a language the module does not ship.
- `blog.WithBasePath` in the client's build (S): the blog at another address (`/news`), the same on every site of the build.
- `content.published` event with the type `blog.post` (M): a module in the client's repo reacts to each published post (send it to a newsletter service or a social network); it also fires when an edit is published again, so the module tells a first publication apart itself.
