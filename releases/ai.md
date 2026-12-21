---
fits: [app-download, browser-extension, product-site, structured-data]
industries: [software]
setup: S
---
## For the client
Download buttons that always point at the latest version of the client's app or browser extension, taken from its
GitHub releases: publishing a release on GitHub updates the site within the hour, with no edit in the admin.

## Gives
- Site settings: up to 10 release sources, each a short key and a public GitHub repository. The latest stable
  release of each is fetched every hour, at once when the sources are saved, and on demand from the admin's
  background jobs screen or by an AI assistant.
- A download block: one panel per operating system (macOS, Windows, Linux, other; up to 6), shown as tabs that open on
  the visitor's system. Each panel offers the release's files picked by file-name patterns with the version filled in
  (up to 6 formats), each button naming the version and the file size; requirements, a screenshot with an optional
  dark-mode variant, install commands with copy buttons, steps, a note, and links to checksums and a signature.
  Optionally the total download count beside the file size under the button ("12.3 MB · Downloaded 1,234 times"): the downloads of all
  releases of the repository on GitHub, checksums and signatures left out, counted with the hourly check.
- A browser extension install block: store cards for Chromium-based browsers and Firefox (the visitor's browser is
  marked), a manual install from the release's zip with steps, a command to verify the download, the version and date
  with a link to the release notes, and structured data describing the extension as a free application.
- Pages never wait for GitHub: they show the stored release; a failed fetch keeps the last good one. Without data a
  button links to the latest release page on GitHub.
- The blocks work without JavaScript (panels stacked, every button a link). English and Ukrainian interface texts.

## Limits
- GitHub only, public repositories only: no GitLab, no private repositories, no app store APIs (store links in the
  extension block are typed by hand).
- Only the latest stable release counts, and only when it is tagged `vX.Y.Z`: drafts and prereleases are skipped,
  so no beta channel; no list of older versions or changelog on the site (the notes link goes to GitHub).
- Files are downloaded from GitHub, not hosted or mirrored by the site. The download count is GitHub's total for the
  repository, up to 2,000 releases; no per-release or per-system counts, no history.
- Changes on GitHub show within an hour unless someone refreshes; no webhook from GitHub.
- No status screen in the admin: a failing source shows in the logs and the admin API, while pages keep the last good
  data.
- Only two browser families in the extension block: Chromium-based and Firefox; no Safari.

## Extension points
- Template overrides `block/download` and `block/extension-install` in the theme (S): another layout and styles, keeping the `data-` hooks the script uses.
- Theme strings `i18n/<locale>.json` with `releases.` keys (S): other wording, or a language the module does not ship.
- `releases.Module.ForPage` in a module in the client's repo (M): show the latest version or a file of a source elsewhere (a header badge, a page of the client's own type); the page is refreshed with the source.
