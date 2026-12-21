package transfer

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"

	"openholm.com/core/events"
	"openholm.com/core/module"
	"openholm.com/core/site"
	"openholm.com/modules/seo"
)

// Redirects follow publication, not the import: made at import, a redirect would answer 301 at once and lead to a 404
// while the entry is still a draft. The import only notes the old path (transfer_items.redirect_from) and checks that
// the redirect will be accepted; the redirect is made when the entry goes live, moved when it goes live at another
// address, and removed when the entry is trashed. The module never touches a redirect it did not make.

// redirectFrom is the `from` of the redirect of an old address: its path, percent-decoded, without fragment and
// trailing slash, in the form the seo module stores. ok is false for an address with a query (a seo
// redirect matches the path only) and for one that is not a plain path on a site.
func redirectFrom(source string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(source))
	if err != nil || u.RawQuery != "" || (u.Host == "" && u.Path == "") {
		return "", false
	}
	p := trimSlash(u.Path)
	// seo's normalizeFrom rules: a path on the site, no protocol-relative start, no backslash, no dot segments. The
	// round trip through a URL keeps a decoded "?", "#" or "%" from being read as something else when seo parses it.
	if !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") || strings.Contains(p, `\`) {
		return "", false
	}
	if back, err := url.Parse(p); err != nil || back.Path != p || back.RawQuery != "" {
		return "", false
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "." || seg == ".." {
			return "", false
		}
	}
	return p, true
}

// trimSlash drops trailing slashes; the root stays "/".
func trimSlash(p string) string {
	if p = strings.TrimRight(p, "/"); p == "" {
		return "/"
	}
	return p
}

// futurePath is the address an entry of typ in locale will have once published with slug, as content.URLOf gives it
// (the language prefix by the site's URL mode); "" for a type without an address.
func futurePath(m *Module, s site.Site, typ, locale, slug string) string {
	p := m.content.Path(typ, slug)
	if p == "" {
		return ""
	}
	return site.PublicURL(s, locale, p, false)
}

// redirect plans the redirect of the item st for the entry it will have at slug, before it is written: it reports a
// source that cannot be redirected and a redirect seo would refuse, and returns the path to store as redirect_from, ""
// for none. A problem never stops the item.
func (imp *importer) redirect(st *state, slug string) string {
	it := st.it
	if strings.TrimSpace(it.Source) == "" {
		return ""
	}
	from, ok := redirectFrom(it.Source)
	if !ok {
		if u, err := url.Parse(strings.TrimSpace(it.Source)); err == nil && (u.RawQuery != "") {
			st.problem(CodeRedirectQuery, fmt.Sprintf("%s: a redirect matches the path only; the old address has a query, so it gets none", short(it.Source)))
		} else {
			st.problem(CodeRedirectRefused, fmt.Sprintf("%s: not an address a redirect can start from", short(it.Source)))
		}
		return ""
	}
	to := futurePath(imp.m, imp.s, it.Type, st.locale, slug)
	if to == "" {
		return "" // a type without an address has nothing to redirect to
	}
	if trimSlash(to) == from {
		imp.froms[from] = it.Key // the address does not change: no redirect, and none is needed; the address is taken
		return from
	}
	if other, dup := imp.froms[from]; dup && other != it.Key {
		st.problem(CodeRedirectRefused, fmt.Sprintf("%s: the old address of %s too; only one redirect can start there", from, other))
		return ""
	}
	// A key of an earlier import that this bundle does not have keeps its claim: its entry may be published any day.
	for key, row := range imp.rows {
		if _, inBundle := imp.byKey[key]; !inBundle && key != it.Key && row.RedirectFrom == from {
			st.problem(CodeRedirectRefused, fmt.Sprintf("%s: the old address of %s, imported before; only one redirect can start there", from, key))
			return ""
		}
	}
	imp.froms[from] = it.Key
	err := imp.m.seo.CheckRedirect(imp.ctx, imp.s, imp.rows[it.Key].RedirectID, from, to)
	var ve module.ValidationError
	switch {
	case err == nil && imp.rows[it.Key].RedirectError != "":
		// Accepted now, but the publish could not make it: the entry is live without its redirect until published again.
		st.problem(CodeRedirectRefused, fmt.Sprintf("%s: at the last publish the redirect was refused (%s); publish the entry again to make it",
			from, imp.rows[it.Key].RedirectError))
	case err == nil:
	case errors.As(err, &ve):
		// Kept all the same: the publish tries again, and what refuses it now may be gone by then.
		st.problem(CodeRedirectRefused, fmt.Sprintf("%s -> %s: %s", from, to, refusal(err)))
	default:
		// Not a refusal but a failure of the check (the database, the context): reported as a failed write of the
		// redirect, and the item stays as it is.
		st.problem(CodeWriteFailed, fmt.Sprintf("%s -> %s: the redirect could not be checked: %v", from, to, err))
	}
	return from
}

// refusal is the message of an error of the seo checks.
func refusal(err error) string {
	var ve module.ValidationError
	if !errors.As(err, &ve) || len(ve.Errors) == 0 {
		return err.Error()
	}
	parts := make([]string, len(ve.Errors))
	for i, fe := range ve.Errors {
		parts[i] = fe.Message
	}
	return strings.Join(parts, "; ")
}

// onPublished makes, moves or drops the redirect of an imported entry that went live. A failure is logged with the
// key of the item and leaves the entry as it is: the next publish tries again.
func (m *Module) onPublished(ctx context.Context, e events.Event) {
	if e.SiteID == 0 || e.Entry == "" {
		return
	}
	row, ok, err := m.redirectRow(ctx, e.SiteID, e.Entry)
	if err != nil {
		slog.ErrorContext(ctx, "transfer: redirect lookup", "entry", e.Entry, "err", err)
		return
	}
	if !ok {
		return
	}
	if row.From == "" {
		// The item has no old address now (a re-run without its source): the redirect it made would be a stale hop in
		// front of the slug history redirect of the content module.
		if row.ID != 0 {
			m.dropRedirect(ctx, e.SiteID, row)
		}
		return
	}
	href, live := m.content.URLOf(ctx, e.SiteID, e.Type, e.Doc, e.Locale)
	if !live {
		return
	}
	s, err := m.r.Sites().ByID(ctx, e.SiteID)
	if err != nil {
		slog.ErrorContext(ctx, "transfer: redirect site", "key", row.Key, "site", e.SiteID, "err", err)
		return
	}
	log := func(what string, err error) {
		slog.WarnContext(ctx, "transfer: redirect "+what, "key", row.Key, "from", row.From, "to", href, "err", refusal(err))
		m.setRedirectError(ctx, e.SiteID, row.Key, fmt.Sprintf("%s -> %s: %s", row.From, href, refusal(err)))
	}
	switch {
	case trimSlash(href) == row.From:
		// The entry is at its old address again: a redirect from there would never be used.
		if row.ID != 0 {
			m.dropRedirect(ctx, e.SiteID, row)
		}
		m.setRedirectError(ctx, e.SiteID, row.Key, "")
	case row.ID == 0:
		m.addRedirect(ctx, s, row, href, log)
	default:
		// Every write of a redirect empties the render cache of the site: write only what changed.
		from, to, found, err := m.seo.RedirectTarget(ctx, e.SiteID, row.ID)
		switch {
		case err != nil:
			slog.ErrorContext(ctx, "transfer: redirect read", "key", row.Key, "id", row.ID, "err", err)
		case !found:
			// The owner removed it: the entry is live now, so it is made again.
			m.addRedirect(ctx, s, row, href, log)
		case from == row.From && to == href:
			m.setRedirectError(ctx, e.SiteID, row.Key, "")
		default:
			if err := m.seo.UpdateRedirect(ctx, s, row.ID, row.From, href); err != nil {
				log("update refused", err)
			} else {
				m.setRedirectError(ctx, e.SiteID, row.Key, "")
			}
		}
	}
}

// addRedirect makes the redirect of row to href and stores its id; a refusal is logged and leaves no id.
func (m *Module) addRedirect(ctx context.Context, s site.Site, row redirectState, href string, log func(string, error)) {
	id, err := m.seo.AddRedirect(ctx, s, row.From, href, 0)
	if err != nil {
		log("refused", err)
		id = 0
	} else {
		m.setRedirectError(ctx, s.ID, row.Key, "")
	}
	if id != row.ID {
		m.setRedirectID(ctx, s.ID, row.Key, id)
	}
}

// onRemoved removes the redirect an imported entry made when it went live, when the entry is trashed or unpublished: the
// old address would lead to a 404. Publishing it again makes the redirect again.
func (m *Module) onRemoved(ctx context.Context, e events.Event) {
	if e.SiteID == 0 || e.Entry == "" {
		return
	}
	row, ok, err := m.redirectRow(ctx, e.SiteID, e.Entry)
	if err != nil {
		slog.ErrorContext(ctx, "transfer: redirect lookup", "entry", e.Entry, "err", err)
		return
	}
	if ok && row.ID != 0 {
		m.dropRedirect(ctx, e.SiteID, row)
	}
}

// dropRedirect deletes the redirect of row, which the module made, and forgets its id. One that is gone already is
// as good as deleted.
func (m *Module) dropRedirect(ctx context.Context, siteID int64, row redirectState) {
	if err := m.seo.DeleteRedirect(ctx, siteID, row.ID); err != nil && !errors.Is(err, seo.ErrRedirectNotFound) {
		slog.ErrorContext(ctx, "transfer: redirect delete", "key", row.Key, "id", row.ID, "err", err)
		return
	}
	m.setRedirectID(ctx, siteID, row.Key, 0)
}

// redirectState is what transfer_items says of the redirect of an entry.
type redirectState struct {
	Key  string
	From string // "" for none
	ID   int64  // the seo redirect the module made; 0 for none
}

// redirectRow reads the redirect columns of the item that made entry.
func (m *Module) redirectRow(ctx context.Context, siteID int64, entry string) (redirectState, bool, error) {
	var r redirectState
	var from sql.NullString
	var id sql.NullInt64
	err := m.db.QueryRowContext(ctx, `SELECT key, redirect_from, redirect_id FROM transfer_items WHERE site_id = ? AND entry_id = ?`,
		siteID, entry).Scan(&r.Key, &from, &id)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return r, false, nil
	case err != nil:
		return r, false, err
	}
	r.From, r.ID = from.String, id.Int64
	return r, true, nil
}

// setRedirectError records why the publish of key could not make or move its redirect; "" forgets it. A failure is
// logged: the import then does not report the refusal.
func (m *Module) setRedirectError(ctx context.Context, siteID int64, key, msg string) {
	var v any
	if msg != "" {
		v = msg
	}
	if _, err := m.db.ExecContext(ctx, `UPDATE transfer_items SET redirect_error = ? WHERE site_id = ? AND key = ?`, v, siteID, key); err != nil {
		slog.ErrorContext(ctx, "transfer: redirect error", "key", key, "err", err)
	}
}

// setRedirectID stores the seo redirect the module made for key; 0 forgets it. A failure is logged: the redirect then
// is known to seo only, and the next publish finds the address taken and reports it.
func (m *Module) setRedirectID(ctx context.Context, siteID int64, key string, id int64) {
	var v any
	if id != 0 {
		v = id
	}
	if _, err := m.db.ExecContext(ctx, `UPDATE transfer_items SET redirect_id = ? WHERE site_id = ? AND key = ?`, v, siteID, key); err != nil {
		slog.ErrorContext(ctx, "transfer: redirect id", "key", key, "id", id, "err", err)
	}
}
