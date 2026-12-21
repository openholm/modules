# taxonomy

Vocabularies of terms (flat tags or a tree of categories) that any content type picks with a terms field.

## Vocabularies

A module declares its vocabularies in code, before or during its own `Register` (it requires `taxonomy`, so taxonomy
registers first); after the start `DefineVocabulary` is an error. It declares the permissions it names itself; the
publish one must end in `.publish`.

```go
if err := tax.DefineVocabulary(taxonomy.Vocabulary{
    Name:   "blog_categories", // "<module>_<name>"; the terms' content type is "taxonomy.blog_categories"
    Tree:   true,              // false: a flat list (tags)
    Label:  "Categories",      // the admin menu item, in the Content panel group Group
    Labels: module.CollectionLabels{Singular: "blog.category", Plural: "blog.categories", New: "blog.category.new"},
    Path:   func(slug string) string { return "/blog/category/" + slug }, // nil: terms have no page, no SEO fields
    Mode:   categoryMode, // func(ctx, siteID) taxonomy.PathMode from a site setting of the module; nil: Flat
    Perms:  module.CollectionPerms{Create: "blog.terms.create", Edit: "blog.terms.edit", Publish: "blog.terms.publish", Delete: "blog.terms.delete"},
    Group:  "blog",            // a group the using module declares (r.PanelGroup); empty: Types
    Icon:   "folder-tree",     // panel icon, one of module.ItemIcons; empty: the group's own
    Order:  11,
    Preview: content.Preview("taxonomy.blog_categories", renderTermDraft), // nil: the terms have no preview
}); err != nil {
    return err
}
```

Terms are ordinary `content` entries of that type (title, description, SEO fields when the vocabulary has a Path):
drafts, publishing, translations, history, trash and slug history work as for pages. The admin lists them at
`/t/taxonomy.<name>`. Terms have no blocks: the admin shows them without a block canvas.

taxonomy serves no term pages, so it has no preview of its own: `Preview` is the terms' collection preview
(`module.CollectionDef.Preview`, the same shape), given by the module that serves the term pages, which renders the
draft term like its public page (`content.Preview(v.Type(), render)` builds one from a render of a `content.Entry`).
Without it the manifest says `preview: false` and the admin offers no Split, Preview or preview link for the terms.

## Terms fields

```go
"categories": ` + taxonomy.Field(taxonomy.FieldOpts{Vocabulary: "blog_categories", Max: 0, Create: true}) + `,
```

The value is a list of term doc ids in the chosen order (the first is the main term). `Max` 1 is a single choice, 0
no limit. A top-level terms field may also be marked `"x-openholm-shared": true` (content's shared field: one value per
document, owned by the default-language row); the link index then links every language row of the document by that
row's value (see Links). A type with terms fields calls `tax.Attach(type, schema)` once. Each field must name a defined vocabulary:
one defined later in the start is checked once every module registered (the start fails otherwise), and an `Attach`
after the start checks at once.

## Tree

`taxonomy_tree` holds one row per term document: parent and position, the same in every language, changed live by
`Move` (no draft, no history). `Move` refuses a parent below the term (`ErrCycle`) and any parent in a flat
vocabulary (`ErrFlat`). Terms with a position come first, the rest by title. `Children`, `Ancestors` and
`Descendants` read it; terms in the trash are left out.

The tree follows the terms' documents through the content events:

- a new term goes to the top level;
- trashing the whole document lifts its children to its parent (deleting one language changes nothing);
- a restored term goes back under its old parent while that parent is alive, else to the top level;
- erasing it for good removes its row.

Every content event of a term drops the cached pages tagged `taxonomy:<vocabulary>` (a `cache.drop` event), and so
does `Move`.

## Addresses

taxonomy serves no public pages: the using module does, at a base of its own (e.g. `/blog/category`), in one of two
modes it chooses per vocabulary: `Flat` (`/generics`) or `Nested` (`/tutorials/go/generics`).

- `TermPath(site, vocab, doc, locale, mode)` is the address below the base; false when the term has no live row in
  that language. An ancestor without a live row there gives its default-language live slug; an ancestor with no live
  row in either is left out of the path (its draft slug is never public), as views leave it out.
- `ResolvePath(site, vocab, locale, rest, mode)` takes the part of the request path below the base, finds the term by
  its last segment (or an old slug of it, through content's slug history) and returns its canonical address: when it
  differs from `"/" + rest` the caller answers 301 to it.

The terms' content type uses `Path`, the flat address, for the page links content builds. The admin shows each term's
address as the public site has it: in `Nested` mode (a vocabulary with `Mode`) the address of a term by its draft slug
below its ancestors' public slugs (as `TermPath` gives them), from one load of the vocabulary per list (content's
`TypeDef.AdminPaths`); a new term starts at the base (`Path("")`), at the top level.

A vocabulary with `Mode` (`func(ctx, siteID) PathMode`, the using module's per-site setting; nil is `Flat`) must have a `Path` of the form `<base>/<slug>` (base = `Path("")` without its trailing `/`; `DefineVocabulary` refuses
another). The sitemap (and its hreflang alternates) takes the terms' content `SitemapPath`: `Path(slug)` in `Flat`
mode, base + `TermPath(…, Nested)` in `Nested` mode, and leaves out a term with no live entry in that language linked
to it or to a term below it (its page would be empty, the entries `EntriesOf` lists). The hreflang links of a term
page are built by the using module, which serves it.

## Links and queries

`taxonomy_links` holds the terms each entry row of an attached type picks: rows from its draft (`live` 0) and from its
live copy (`live` 1). The content events keep it: the entry is read again on a save, publish or unpublish; a trashed
entry keeps its rows (the queries skip it); a purged entry or term loses them. A shared terms field links each
language row by the default-language row's value (content reads it from there: its draft for `live` 0, its live copy
for `live` 1, nothing while that row is not live or is in the trash), so every event of the default-language row
(save, publish, unpublish, trash, restore, purge) reads the document's other rows again too. An id that is not a term of the field's
vocabulary is not linked. Terms fields are found in the schema given to `Attach`, through `properties`, local `$ref`
and `allOf`/`anyOf`/`oneOf`/`then`/`else` (not inside arrays); a nested field is named by its members joined with
`.`.

- `TermsOf(site, type, field, locale, fields, live)` — the terms an entry's field value picks, in its order; each
  shown by its row in `locale`, else in the default language; with `live` a term without a live row there is skipped.
  `Path` is the titles of its ancestors joined by ` › `.
- `Tree(site, vocab, locale, live)` — the vocabulary in tree order with per-language counts that include the terms
  below.
- `EntriesOf(site, vocab, doc, locale, live, limit, offset)` — entry ids linked to the term or below it, newest first
  publication first, and their total.
- `Related(site, entry, limit)` — live entries of the same type and language sharing most terms with the entry's live
  copy, then newest.
- `Resolve(ctx, site, vocab, locale, names, by, dryRun)` — the same finding and creating as `POST /resolve`, for a
  module that imports content: `Docs` (one per name, in order) and `Created` (the names that had no term). Missing
  terms are created published (with a default-language row when `locale` differs), whatever the caller may do: the
  calling module checks access. `dryRun` writes nothing and gives `(new #n)` placeholders. `ErrNotFound` for an unknown
  vocabulary; an ambiguous name or an invalid one is an error and creates nothing.

`WithMemo(ctx)` gives a request a memo of the whole-vocabulary loads: within it `TermsOf`, `Tree`, `TermPath`,
`EntriesOf`, `ResolvePath`, `Children`, `Ancestors`, `Descendants` and the terms' sitemap addresses load each
vocabulary (and the site's default language) once, so a feed calling `TermsOf` per post costs one load. Wrap the
public request's reads only; without it every call loads.

Views tag the cached render with `doc:<term>`, `taxonomy:<vocabulary>` and, for lists, `type:<attached type>`;
`TermPath` and `ResolvePath` with `taxonomy:<vocabulary>` and `doc:<term>`; `Related` with the entry's `doc:` and
`type:` and `taxonomy:` of each vocabulary its type's terms fields pick from.

`openholm taxonomy reindex [--host H]` rebuilds the links of every site (or one) from the entries; the trashed entries keep
theirs. Run it off-peak: it is a separate process, so it does not share the running server's lock and can race an
edit saved meanwhile (run it again afterwards if in doubt).

## Admin API and MCP

Under `/api/v1/modules/taxonomy/{site}/vocabularies/{vocab}` (`vocab` is the vocabulary's Name), open to any member
of the site and to access tokens; the vocabulary's permissions are checked inside (403 `forbidden`), and a token that
may not publish creates drafts.

- `GET /tree?locale=&q=` (`taxonomy-tree`) — the vocabulary (`name`, `tree`, `label`, and whether the caller may
  `create` and `publish` terms) and its terms in tree order, drafts included: `doc`, `id` (the row in `locale`, empty
  when missing), `title`, `slug`, `locale` (of the row shown), `status`, `languages`, `parent`, `depth`, `pos` (place
  among its siblings, what `/move` takes), `count`, `children`, `path`. `q` keeps the terms whose title in any
  language contains it, and their ancestors.
- `POST /terms` (`taxonomy-create`) `{title, locale?, parent?}` — needs Create. A row in the default language and,
  when `locale` differs, a copy in `locale`: both live when the caller may publish (and, under a `parent`, may edit,
  as for a move), else drafts; placed under `parent`. Its address comes from the title by the core's `slug.Make`
  (Cyrillic spelled in Latin, at most 80 characters; `term` when nothing is left), the next free `-2`, `-3`… when
  taken.
- `POST /move` (`taxonomy-move`) `{doc, parent?, pos?}` — live at once, so needs Edit and Publish (a token,
  MayPublish); `Move`; 409 `taxonomy.cycle`, 422 `taxonomy.flat`.
- `POST /resolve` (`taxonomy-resolve`) `{locale?, names, create?}` — term ids for titles (or, in a tree, paths
  `"A/B"`) matched in `locale` (else the default language's title), case ignored, in order, each id once (at its
  first name). `create` is the field's `x-openholm-terms.create` (left out: true): missing ones are created as by
  `/terms` (their missing parents first) when the caller may create terms, else 403; with `create` false they are
  422 `taxonomy.unknown` listing them. Two matches are 409 `taxonomy.ambiguous` with the candidates and their paths
  (also two terms the call itself would create). A refused call creates nothing. At most 50 names, 2000 characters
  and 10 titles each, else 422 `invalid_names`.

The terms created here send the content events themselves (content sends none), so the tree, the links and the
caches follow. MCP tools: `taxonomy_terms` (tree), `taxonomy_resolve` and `taxonomy_move`.
