package seo

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"openholm.com/core/adminapi"
	"openholm.com/core/auth"
	"openholm.com/core/db"
	"openholm.com/core/events"
	"openholm.com/core/module"
	"openholm.com/core/rendercache"
	"openholm.com/core/site"
)

// permRedirects guards the manual redirects of a site.
const permRedirects = "seo.redirects"

const timeLayout = "2006-01-02T15:04:05Z"

// Redirect is a manual redirect.
type Redirect struct {
	ID            int64  `json:"id"`
	From          string `json:"from" doc:"Exact public path as visitors request it: with its language prefix, or on a site with every language prefixed also an old address without one (/old-page); no query, no trailing slash (the root is /)"`
	To            string `json:"to" doc:"A path on the site or an https:// URL; the request's query string is added"`
	CreatedBy     *int64 `json:"createdBy"`
	CreatedByName string `json:"createdByName" doc:"Empty when the id is null or the account is gone"`
	CreatedAt     string `json:"createdAt" doc:"UTC, 2006-01-02T15:04:05Z"`
}

type redirectBody struct {
	From string `json:"from" minLength:"1" maxLength:"1000" doc:"The old address: a path starting with /; a query or trailing slash is dropped"`
	To   string `json:"to" minLength:"1" maxLength:"2000" doc:"A path on the site (/…) or an https:// URL"`
}

type redirectsIn struct {
	Site int64 `path:"site"`
}

type createRedirectIn struct {
	Site int64 `path:"site"`
	Body redirectBody
}

type updateRedirectIn struct {
	Site int64 `path:"site"`
	ID   int64 `path:"id"`
	Body redirectBody
}

type redirectIDIn struct {
	Site int64 `path:"site"`
	ID   int64 `path:"id"`
}

type redirectsOut struct{ Body []Redirect }
type redirectOut struct{ Body Redirect }

// trimSlash drops trailing slashes; the root stays "/".
func trimSlash(p string) string {
	if p = strings.TrimRight(p, "/"); p == "" {
		return "/"
	}
	return p
}

// dotted reports whether path p has a "." or ".." segment: browsers resolve them before asking, so such
// an address is never requested, and as a target it hides where it leads.
func dotted(p string) bool {
	for _, seg := range strings.Split(p, "/") {
		if seg == "." || seg == ".." {
			return true
		}
	}
	return false
}

// normalizeFrom turns an old address into the stored form: its path, without query, fragment or
// trailing slash; ok is false for anything but a plain path on the site.
func normalizeFrom(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") || strings.Contains(raw, `\`) {
		return "", false
	}
	u, err := url.Parse(raw)
	if err != nil || dotted(u.Path) {
		return "", false
	}
	return trimSlash(u.Path), true
}

// parseTo checks a target: a path on the site or an https URL with a host, without dot segments.
func parseTo(raw string) (string, bool) {
	to := strings.TrimSpace(raw)
	if strings.Contains(to, `\`) {
		return "", false
	}
	u, err := url.Parse(to)
	switch {
	case err != nil || dotted(u.Path):
		return "", false
	case strings.HasPrefix(to, "/") && !strings.HasPrefix(to, "//") && u.Scheme == "":
		return to, true
	case u.Scheme == "https" && u.Host != "" && u.User == nil:
		return to, true
	}
	return "", false
}

// sitePath is the address a target names on site s, in the stored form of an old address, for the loop
// checks; "" when the target is elsewhere. An https URL on one of the site's hosts counts as its path, and
// on a site that leaves the default language unprefixed a leading default-language segment is dropped (the
// site answers "/en/b" with a 301 to "/b"); on a prefixed site "/en/b" is its own address.
func sitePath(s site.Site, hosts []string, to string) string {
	u, err := url.Parse(to)
	if err != nil {
		return ""
	}
	switch {
	case u.Scheme == "" && u.Host == "" && strings.HasPrefix(to, "/"):
	case u.Scheme == "https" && slices.Contains(hosts, site.NormalizeHost(u.Host)):
	default:
		return ""
	}
	p := u.Path
	if code, rest, _ := strings.Cut(strings.TrimPrefix(p, "/"), "/"); code == s.DefaultLocale && s.URLMode != site.URLPrefixed {
		p = "/" + rest
	}
	return trimSlash(p)
}

// reservedPath reports whether p (within a language) is the core's own: "/_…" and the admin redirect.
func reservedPath(p string) bool {
	return strings.HasPrefix(p, "/_") || p == "/admin" || strings.HasPrefix(p, "/admin/")
}

// unreachable explains why a request for from never reaches the redirects, or is "": the site sends the
// default-language prefix away (unless every language is prefixed) and answers a hidden language and its
// own paths before any fallback.
func unreachable(s site.Site, from string) string {
	code, rest, _ := strings.Cut(strings.TrimPrefix(from, "/"), "/")
	for _, l := range s.Locales {
		switch {
		case l.Code != code:
			continue
		case code == s.DefaultLocale && s.URLMode != site.URLPrefixed:
			return fmt.Sprintf("Addresses under /%s/ are sent to the address without it: use %s", code, trimSlash("/"+rest))
		case l.Hidden:
			return fmt.Sprintf("The language %s is hidden: its addresses answer 404 before any redirect", code)
		case reservedPath("/" + rest):
			return fmt.Sprintf("%s belongs to the site itself, so this redirect would never be used", from)
		}
		return ""
	}
	if reservedPath(from) || from == "/sitemap.xml" || from == "/robots.txt" || from == "/llms.txt" {
		return fmt.Sprintf("%s belongs to the site itself, so this redirect would never be used", from)
	}
	return ""
}

// redirectFallback answers a request that no page answered with its manual redirect: 301, the request's
// query string added to the target's.
func (m *Module) redirectFallback(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	s, ok := site.FromContext(r.Context())
	if !ok {
		return false
	}
	// An address without a language segment on a prefixed site is stored as sent; PublicURL would add the
	// default language's prefix to it.
	addr := trimSlash(r.URL.Path)
	if !site.Unprefixed(r.Context()) {
		addr = trimSlash(site.PublicURL(s, site.LocaleFrom(r.Context()), r.URL.Path, false))
	}
	var to string
	err := m.db.QueryRowContext(r.Context(),
		`SELECT "to" FROM seo_redirects WHERE site_id = ? AND from_path = ?`, s.ID, addr).Scan(&to)
	if errors.Is(err, sql.ErrNoRows) {
		return false
	}
	if err != nil {
		slog.ErrorContext(r.Context(), "seo: redirect lookup", "path", addr, "err", err)
		rendercache.NoStore(r.Context()) // the page shown instead must not be kept
		return false
	}
	u, err := url.Parse(to)
	if err != nil {
		slog.ErrorContext(r.Context(), "seo: stored redirect target", "to", to, "err", err)
		return false
	}
	if q := r.URL.RawQuery; q != "" {
		if u.RawQuery != "" {
			q = u.RawQuery + "&" + q
		}
		u.RawQuery = q
	}
	w.Header().Set("Location", u.String())
	w.WriteHeader(http.StatusMovedPermanently)
	return true
}

// localeGuard refuses (site.Refused) a new language whose code is a redirect's whole address "/<code>":
// the language's home would take it over. Deeper addresses ("/<code>/old") keep their prefix and still
// reach the redirect.
func (m *Module) localeGuard(ctx context.Context, siteID int64, code string) error {
	var to string
	err := m.db.QueryRowContext(ctx, `SELECT "to" FROM seo_redirects WHERE site_id = ? AND from_path = ?`, siteID, "/"+code).Scan(&to)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil
	case err != nil:
		return fmt.Errorf("seo: check language %q: %w", code, err)
	}
	return site.Refused(fmt.Errorf("a redirect from /%s to %s exists: delete or change it before adding the language %q", code, to, code))
}

// redirects lists the site's redirects by old address, with the names of their authors.
func (m *Module) redirects(ctx context.Context, siteID int64) ([]Redirect, error) {
	return m.queryRedirects(ctx, `WHERE site_id = ? ORDER BY from_path`, siteID)
}

func (m *Module) queryRedirects(ctx context.Context, where string, args ...any) ([]Redirect, error) {
	rows, err := m.db.QueryContext(ctx,
		`SELECT id, from_path, "to", created_by, created_at FROM seo_redirects `+where, args...)
	if err != nil {
		return nil, fmt.Errorf("seo: redirects: %w", err)
	}
	defer rows.Close()
	out := []Redirect{}
	var ids []int64
	for rows.Next() {
		var r Redirect
		var by sql.NullInt64
		if err := rows.Scan(&r.ID, &r.From, &r.To, &by, &r.CreatedAt); err != nil {
			return nil, fmt.Errorf("seo: redirects: %w", err)
		}
		if by.Valid {
			r.CreatedBy = &by.Int64
			ids = append(ids, by.Int64)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("seo: redirects: %w", err)
	}
	rows.Close()
	if len(ids) > 0 {
		names, err := auth.NewStore(m.db).UserNames(ctx, ids)
		if err != nil {
			return nil, err
		}
		for i := range out {
			if out[i].CreatedBy != nil {
				out[i].CreatedByName = names[*out[i].CreatedBy]
			}
		}
	}
	return out, nil
}

// redirect is one redirect of the site; ok is false when there is none with that id.
func (m *Module) redirect(ctx context.Context, siteID, id int64) (Redirect, bool, error) {
	list, err := m.queryRedirects(ctx, `WHERE site_id = ? AND id = ?`, siteID, id)
	if err != nil || len(list) == 0 {
		return Redirect{}, false, err
	}
	return list[0], true, nil
}

// check validates a redirect to save as id (0 for a new one) and returns its stored from and to. It
// refuses (a ValidationError) an address that is not a path, a target that is neither a site path nor
// an https URL, the address of a live page (it would never be used), an address already redirected,
// and anything making a loop or a chain of two hops.
func (m *Module) check(ctx context.Context, s site.Site, id int64, in redirectBody) (string, string, error) {
	var errs []module.FieldError
	bad := func(ptr, msg string, args ...any) {
		errs = append(errs, module.FieldError{Pointer: ptr, Message: fmt.Sprintf(msg, args...)})
	}
	from, okFrom := normalizeFrom(in.From)
	if !okFrom {
		bad("/from", "Use a path on this site, starting with /")
	}
	to, okTo := parseTo(in.To)
	if !okTo {
		bad("/to", "Use a path on this site (/…) or an https:// address")
	}
	if !okFrom || !okTo {
		return "", "", module.ValidationError{Errors: errs}
	}
	if why := unreachable(s, from); why != "" {
		return "", "", module.ValidationError{Errors: []module.FieldError{{Pointer: "/from", Message: why}}}
	}

	title, live, err := m.content.LiveAt(ctx, s, from)
	if err != nil {
		return "", "", err
	}
	if live {
		bad("/from", "The page %q is at %s: a live page always answers there, so this redirect would never be used", title, from)
	}
	others, err := m.redirects(ctx, s.ID)
	if err != nil {
		return "", "", err
	}
	hosts, err := m.sites.Hosts(ctx, s.ID)
	if err != nil {
		return "", "", err
	}
	// Every spelling of a site address (its https URL, the default-language prefix) is compared as a path.
	local := sitePath(s, hosts, to)
	if local == from {
		bad("/to", "Loop: the redirect points to its own address")
	}
	for _, o := range others {
		if o.ID == id {
			continue
		}
		target := sitePath(s, hosts, o.To)
		switch {
		case o.From == from:
			bad("/from", "%s already redirects to %s", from, o.To)
		case local != "" && o.From == local && target == from:
			bad("/to", "Loop: %s redirects back to %s", local, from)
		case local != "" && o.From == local:
			bad("/to", "%s already redirects to %s: point this redirect there directly", local, o.To)
		}
		if target == from && o.From != local {
			bad("/from", "%s redirects here: point it to the new address directly, so every redirect is one hop", o.From)
		}
	}
	if len(errs) > 0 {
		return "", "", module.ValidationError{Errors: errs}
	}
	return from, to, nil
}

// ErrRedirectNotFound is returned by UpdateRedirect and DeleteRedirect for an id the site has no redirect with.
var ErrRedirectNotFound = errors.New("seo: no such redirect")

// CheckRedirect validates a redirect from → to to save as id (0 for a new one) with the checks of the Redirects
// screen, and writes nothing. A refusal is a module.ValidationError whose field errors point at /from or /to.
func (m *Module) CheckRedirect(ctx context.Context, s site.Site, id int64, from, to string) error {
	_, _, err := m.check(ctx, s, id, redirectBody{From: from, To: to})
	return err
}

// AddRedirect adds a redirect from → to to site s after the checks of CheckRedirect, announces the change and
// returns its id. by is the user who adds it; 0 stores none (a module acting on its own).
func (m *Module) AddRedirect(ctx context.Context, s site.Site, from, to string, by int64) (int64, error) {
	from, to, err := m.check(ctx, s, 0, redirectBody{From: from, To: to})
	if err != nil {
		return 0, err
	}
	// A zero id is no user: store NULL, as the column references core_users.
	var creator sql.NullInt64
	if by != 0 {
		creator = sql.NullInt64{Int64: by, Valid: true}
	}
	var id int64
	err = m.db.QueryRowContext(ctx,
		`INSERT INTO seo_redirects (site_id, from_path, "to", created_by, created_at) VALUES (?, ?, ?, ?, ?) RETURNING id`,
		s.ID, from, to, creator, time.Now().UTC().Format(timeLayout)).Scan(&id)
	if err != nil {
		return 0, err
	}
	m.changed(ctx, s.ID)
	return id, nil
}

// UpdateRedirect changes the from and to of redirect id of site s after the checks of CheckRedirect and announces
// the change. It returns ErrRedirectNotFound when the site has no such redirect.
func (m *Module) UpdateRedirect(ctx context.Context, s site.Site, id int64, from, to string) error {
	if _, ok, err := m.redirect(ctx, s.ID, id); err != nil {
		return err
	} else if !ok {
		return ErrRedirectNotFound
	}
	from, to, err := m.check(ctx, s, id, redirectBody{From: from, To: to})
	if err != nil {
		return err
	}
	if _, err := m.db.ExecContext(ctx,
		`UPDATE seo_redirects SET from_path = ?, "to" = ? WHERE site_id = ? AND id = ?`, from, to, s.ID, id); err != nil {
		return err
	}
	m.changed(ctx, s.ID)
	return nil
}

// RedirectTarget reads redirect id of the site back: its from and to as stored. ok is false when the site has no such
// redirect. A module that keeps redirects of its own uses it to write only what changed, as every write announces a
// change that empties the render cache of the whole site.
func (m *Module) RedirectTarget(ctx context.Context, siteID, id int64) (from, to string, ok bool, err error) {
	r, ok, err := m.redirect(ctx, siteID, id)
	return r.From, r.To, ok, err
}

// DeleteRedirect removes redirect id of the site and announces the change. It returns ErrRedirectNotFound when the
// site has no such redirect.
func (m *Module) DeleteRedirect(ctx context.Context, siteID, id int64) error {
	res, err := m.db.ExecContext(ctx, `DELETE FROM seo_redirects WHERE site_id = ? AND id = ?`, siteID, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrRedirectNotFound
	}
	m.changed(ctx, siteID)
	return nil
}

// refusal is the API answer for an error of check or a write.
func refusal(ctx context.Context, what string, err error) error {
	var v module.ValidationError
	if errors.As(err, &v) {
		return adminapi.Error(http.StatusUnprocessableEntity, "invalid_redirect", "the redirect cannot be saved", v.Errors...)
	}
	if db.IsUnique(err, "from_path") {
		return adminapi.Error(http.StatusUnprocessableEntity, "invalid_redirect", "the redirect cannot be saved",
			module.FieldError{Pointer: "/from", Message: "This address already redirects"})
	}
	return adminapi.Internal(ctx, what, err)
}

func notFound() error {
	return adminapi.Error(http.StatusNotFound, "not_found", "no such redirect")
}

// registerAPI adds the redirects operations (Settings → Redirects).
func (m *Module) registerAPI(api huma.API) {
	// Reading, adding and changing redirects is open to a token with the settings grant; removing one stays with a person.
	access := adminapi.Access{SitePerm: permRedirects, Token: adminapi.TokenSettings}
	never := adminapi.Access{SitePerm: permRedirects, Token: adminapi.TokenNever}
	tags := []string{"redirects"}
	const base = "/sites/{site}/redirects"

	adminapi.Register(api, access, huma.Operation{
		OperationID: "redirects-list", Method: http.MethodGet, Path: base, Tags: tags,
		Summary: "The manual redirects of the site, by old address",
	}, func(ctx context.Context, _ *redirectsIn) (*redirectsOut, error) {
		s, _ := adminapi.SiteFrom(ctx)
		list, err := m.redirects(ctx, s.ID)
		if err != nil {
			return nil, adminapi.Internal(ctx, "list redirects", err)
		}
		return &redirectsOut{Body: list}, nil
	})

	adminapi.Register(api, access, huma.Operation{
		OperationID: "redirects-create", Method: http.MethodPost, Path: base, Tags: tags,
		Summary: "Add a redirect; it answers 301 at once", DefaultStatus: http.StatusCreated,
	}, func(ctx context.Context, in *createRedirectIn) (*redirectOut, error) {
		s, _ := adminapi.SiteFrom(ctx)
		u, _ := adminapi.UserFrom(ctx)
		id, err := m.AddRedirect(ctx, s, in.Body.From, in.Body.To, u.ID)
		if err != nil {
			return nil, refusal(ctx, "add redirect", err)
		}
		return m.answer(ctx, s.ID, id)
	})

	adminapi.Register(api, access, huma.Operation{
		OperationID: "redirects-put", Method: http.MethodPut, Path: base + "/{id}", Tags: tags,
		Summary: "Change a redirect; it goes live at once",
	}, func(ctx context.Context, in *updateRedirectIn) (*redirectOut, error) {
		s, _ := adminapi.SiteFrom(ctx)
		switch err := m.UpdateRedirect(ctx, s, in.ID, in.Body.From, in.Body.To); {
		case errors.Is(err, ErrRedirectNotFound):
			return nil, notFound()
		case err != nil:
			return nil, refusal(ctx, "change redirect", err)
		}
		return m.answer(ctx, s.ID, in.ID)
	})

	adminapi.Register(api, never, huma.Operation{
		OperationID: "redirects-delete", Method: http.MethodDelete, Path: base + "/{id}", Tags: tags,
		Summary: "Remove a redirect", DefaultStatus: http.StatusNoContent,
	}, func(ctx context.Context, in *redirectIDIn) (*struct{}, error) {
		s, _ := adminapi.SiteFrom(ctx)
		switch err := m.DeleteRedirect(ctx, s.ID, in.ID); {
		case errors.Is(err, ErrRedirectNotFound):
			return nil, notFound()
		case err != nil:
			return nil, adminapi.Internal(ctx, "delete redirect", err)
		}
		return nil, nil
	})
}

// changed announces that the redirects of a site changed: they are a settings screen, so subscribers
// see settings.changed for the group "redirects".
func (m *Module) changed(ctx context.Context, siteID int64) {
	m.r.Publish(ctx, events.Event{Name: events.SettingsChanged, SiteID: siteID, Group: "redirects"})
}

// answer reads redirect id back for the API.
func (m *Module) answer(ctx context.Context, siteID, id int64) (*redirectOut, error) {
	r, ok, err := m.redirect(ctx, siteID, id)
	if err != nil {
		return nil, adminapi.Internal(ctx, "redirect", err)
	}
	if !ok {
		return nil, notFound()
	}
	return &redirectOut{Body: r}, nil
}
