package globals

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"openholm.com/core/adminapi"
	"openholm.com/core/events"
	"openholm.com/core/module"
	"openholm.com/core/site"
	"openholm.com/core/slug"
	"openholm.com/modules/content"
)

type listIn struct {
	Site   int64  `path:"site"`
	Locale string `query:"locale" doc:"The language of the page being edited; each global block is read in it, else in the site's default language. Defaults to the default language"`
}

// GlobalOut is a global block as the editor shows it in the insert menu and on a reference card.
type GlobalOut struct {
	Doc          string          `json:"doc" doc:"The document id: what a global block's reference stores"`
	ID           string          `json:"id" doc:"The row read: in the language asked for, else the default language's"`
	Locale       string          `json:"locale" doc:"The language of the row read"`
	Title        string          `json:"title"`
	Live         bool            `json:"live" doc:"The row is published: pages show its live blocks"`
	DraftChanged bool            `json:"draftChanged" doc:"Live, with a draft that differs from what pages show"`
	Blocks       json.RawMessage `json:"blocks" doc:"The live blocks when live (what pages show), else the draft's"`
	Uses         int             `json:"uses" doc:"How many documents outside the trash show it (draft or live)"`
}

type listOut struct {
	Body []GlobalOut
}

type usesIn struct {
	Site int64  `path:"site"`
	Doc  string `path:"doc" maxLength:"64"`
}

type usesOut struct {
	Body []adminapi.DocUseOut
}

type createIn struct {
	Site int64 `path:"site"`
	Body struct {
		Title  string          `json:"title" minLength:"1" maxLength:"200"`
		Blocks json.RawMessage `json:"blocks" doc:"The blocks, [{type, data}] (ids are kept or given); a global block reference is refused"`
	}
}

type createOut struct {
	Body struct {
		Doc string `json:"doc"`
		ID  string `json:"id"`
	}
}

// registerAPI adds the operations of the editor's insert menu, reference cards and "Save as global block". Any member
// of the site and any token may call them: reading needs globals.edit or the right to edit some type with blocks,
// saving globals.create and globals.publish.
func (m *Module) registerAPI(api huma.API) {
	access := adminapi.Access{SiteMember: true, Token: adminapi.TokenAllowed}
	tags := []string{"globals"}
	const base = "/modules/globals/{site}/blocks"

	adminapi.Register(api, access, huma.Operation{
		OperationID: "globals-list", Method: http.MethodGet, Path: base, Tags: tags,
		Summary: "The site's global blocks outside the trash, by title: each in the language asked for (else the default language's), with its blocks and how many documents show it",
	}, m.listOp)

	adminapi.Register(api, access, huma.Operation{
		OperationID: "globals-uses", Method: http.MethodGet, Path: base + "/{doc}/uses", Tags: tags,
		Summary: "The entries outside the trash that show a global block, with whether their draft and live copy do",
	}, m.usesOp)

	adminapi.Register(api, access, huma.Operation{
		OperationID: "globals-create", Method: http.MethodPost, Path: base, Tags: tags,
		Summary:       "Save blocks as a new global block in the site's default language and publish it (needs the create and publish permissions)",
		DefaultStatus: http.StatusCreated,
	}, m.createOp)
}

func (m *Module) listOp(ctx context.Context, in *listIn) (*listOut, error) {
	s, _ := adminapi.SiteFrom(ctx)
	locale := in.Locale
	if locale == "" {
		locale = s.DefaultLocale
	}
	if !s.HasLocale(locale) {
		return nil, adminapi.Error(http.StatusUnprocessableEntity, "invalid_locale", "not a language of the site",
			module.FieldError{Pointer: "/locale", Message: "not a language of the site"})
	}
	if err := mayRead(ctx); err != nil {
		return nil, err
	}
	rows, err := m.db.QueryContext(ctx,
		`SELECT id, doc_id, locale, fields, blocks, COALESCE(published_blocks, ''), status, draft_changed FROM content_entries
		 WHERE site_id = ? AND type = ? AND trashed_at IS NULL ORDER BY doc_id, locale`, s.ID, TypeName)
	if err != nil {
		return nil, adminapi.Internal(ctx, "list global blocks", err)
	}
	defer rows.Close()
	byDoc := map[string]*GlobalOut{}
	var order []string
	for rows.Next() {
		var g GlobalOut
		var fields, draft, live, status string
		if err := rows.Scan(&g.ID, &g.Doc, &g.Locale, &fields, &draft, &live, &status, &g.DraftChanged); err != nil {
			return nil, adminapi.Internal(ctx, "list global blocks", err)
		}
		cur, seen := byDoc[g.Doc]
		// The row in the language asked for wins; the default language's stands in until then.
		if seen && cur.Locale == locale || seen && g.Locale != locale && g.Locale != s.DefaultLocale {
			continue
		}
		g.Live = status == "published"
		g.Blocks = json.RawMessage(draft)
		if g.Live && live != "" {
			g.Blocks = json.RawMessage(live)
		}
		g.DraftChanged = g.Live && g.DraftChanged
		g.Title, _ = m.content.Describe(content.Entry{Type: TypeName, Fields: json.RawMessage(fields)})
		if !seen {
			order = append(order, g.Doc)
		}
		byDoc[g.Doc] = &g
	}
	if err := rows.Err(); err != nil {
		return nil, adminapi.Internal(ctx, "list global blocks", err)
	}
	counts, err := m.Counts(ctx, s.ID)
	if err != nil {
		return nil, adminapi.Internal(ctx, "count global block uses", err)
	}
	out := &listOut{Body: []GlobalOut{}}
	for _, doc := range order {
		g := byDoc[doc]
		g.Uses = counts[doc]
		out.Body = append(out.Body, *g)
	}
	slices.SortStableFunc(out.Body, func(a, b GlobalOut) int { return strings.Compare(strings.ToLower(a.Title), strings.ToLower(b.Title)) })
	return out, nil
}

func (m *Module) usesOp(ctx context.Context, in *usesIn) (*usesOut, error) {
	s, _ := adminapi.SiteFrom(ctx)
	if err := mayRead(ctx); err != nil {
		return nil, err
	}
	us, err := m.Uses(ctx, s.ID, in.Doc)
	if err != nil {
		return nil, adminapi.Internal(ctx, "global block uses", err)
	}
	out := adminapi.DocUses(ctx, us)
	if out == nil {
		out = []adminapi.DocUseOut{}
	}
	return &usesOut{Body: out}, nil
}

func (m *Module) createOp(ctx context.Context, in *createIn) (*createOut, error) {
	s, _ := adminapi.SiteFrom(ctx)
	title := strings.TrimSpace(in.Body.Title)
	if title == "" {
		return nil, adminapi.Error(http.StatusUnprocessableEntity, "invalid_entry", "the global block needs a name",
			module.FieldError{Pointer: "/title", Message: "required"})
	}
	if err := need(ctx, permCreate); err != nil {
		return nil, err
	}
	if err := need(ctx, permPublish); err != nil {
		return nil, err
	}
	u, _ := adminapi.UserFrom(ctx)
	e, err := m.createRow(ctx, s, title, in.Body.Blocks, u.ID)
	if err != nil {
		return nil, saveErr(ctx, "create global block", err)
	}
	m.emit(ctx, events.ContentSaved, s.ID, e)
	if e, err = m.Collection().Publish(ctx, s.ID, e.ID, e.Version, "", u.ID); err != nil {
		return nil, saveErr(ctx, "publish global block", err)
	}
	m.emit(ctx, events.ContentPublished, s.ID, e)
	out := &createOut{}
	out.Body.Doc, out.Body.ID = e.DocID, e.ID
	return out, nil
}

// createRow creates the draft of a new global block in the site's default language at the first free address of its
// name's slug, slug-2, slug-3…
func (m *Module) createRow(ctx context.Context, s site.Site, title string, bs json.RawMessage, by int64) (module.Entry, error) {
	fields, err := json.Marshal(map[string]string{"title": title})
	if err != nil {
		return module.Entry{}, err
	}
	if len(bs) == 0 {
		bs = json.RawMessage(`[]`)
	}
	base := slug.Make(title, 80)
	if base == "" {
		base = "block"
	}
	coll := m.Collection()
	for n := 1; n <= 100; n++ {
		sl := base
		if n > 1 {
			sl = fmt.Sprintf("%s-%d", base, n)
		}
		var one int
		err := m.db.QueryRowContext(ctx,
			`SELECT 1 FROM content_entries WHERE site_id = ? AND type = ? AND locale = ? AND (slug = ? OR published_slug = ?)
			   AND trashed_at IS NULL`, s.ID, TypeName, s.DefaultLocale, sl, sl).Scan(&one)
		if err == nil {
			continue
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return module.Entry{}, err
		}
		e, err := coll.Create(ctx, module.SaveInput{SiteID: s.ID, Locale: s.DefaultLocale, Slug: sl, Fields: fields, Blocks: bs, By: by})
		var ve module.ValidationError
		if errors.As(err, &ve) && len(ve.Errors) == 1 && ve.Errors[0].Pointer == "/slug" {
			continue // taken meanwhile, or reserved
		}
		return e, err
	}
	return module.Entry{}, fmt.Errorf("globals: no free address for %q", base)
}

// emit announces a change of global block row e the way the core admin API does after its writes.
func (m *Module) emit(ctx context.Context, name string, siteID int64, e module.Entry) {
	m.r.Publish(ctx, events.Event{Name: name, SiteID: siteID, Type: TypeName, Doc: e.DocID, Entry: e.ID, Locale: e.Locale})
}

// saveErr answers a refused save or publish as 422 with its field errors, anything else as 500.
func saveErr(ctx context.Context, what string, err error) error {
	var ve module.ValidationError
	if errors.As(err, &ve) {
		return adminapi.Error(http.StatusUnprocessableEntity, "invalid_entry", "the global block is not valid", ve.Errors...)
	}
	return adminapi.Internal(ctx, what, err)
}

// mayRead refuses the call (403 forbidden) unless the caller edits global blocks or the entries of some type with
// blocks: a page editor sees the global blocks to place them and to read the cards of those placed.
func mayRead(ctx context.Context) error {
	ok, err := adminapi.Can(ctx, permEdit)
	if err == nil && !ok {
		ok, err = adminapi.CanEditBlocks(ctx)
	}
	if err != nil {
		return adminapi.Internal(ctx, "check permission", err)
	}
	if !ok {
		return adminapi.Error(http.StatusForbidden, "forbidden", "not allowed")
	}
	return nil
}

// need refuses the call (403 forbidden) unless the caller holds perm on the site.
func need(ctx context.Context, perm string) error {
	ok, err := adminapi.Can(ctx, perm)
	if err != nil {
		return adminapi.Internal(ctx, "check permission", err)
	}
	if !ok {
		return adminapi.Error(http.StatusForbidden, "forbidden", "not allowed")
	}
	return nil
}
