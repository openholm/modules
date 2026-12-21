package taxonomy

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"

	"openholm.com/core/adminapi"
	"openholm.com/core/module"
	"openholm.com/core/site"
)

type treeIn struct {
	Site   int64  `path:"site"`
	Vocab  string `path:"vocab" doc:"The vocabulary's name, as the terms field names it (x-openholm-terms.vocabulary), e.g. blog_categories"`
	Locale string `query:"locale" doc:"The language of the view; defaults to the site's default language"`
	Q      string `query:"q" doc:"Only the terms whose title in any language contains this (case ignored), with their ancestors"`
}

type vocabularyOut struct {
	Name    string `json:"name"`
	Tree    bool   `json:"tree" doc:"Terms nest (categories); false: a flat list (tags)"`
	Label   string `json:"label"`
	Create  bool   `json:"create" doc:"The caller may create terms"`
	Publish bool   `json:"publish" doc:"The caller may publish terms: the terms it creates are live at once"`
}

type treeTermOut struct {
	Doc       string             `json:"doc" doc:"The term's id, what a terms field stores"`
	ID        string             `json:"id" doc:"The term's row in the view's language; empty when it has none"`
	Title     string             `json:"title" doc:"The draft title in the view's language, else the default language's"`
	Slug      string             `json:"slug"`
	Locale    string             `json:"locale" doc:"The language of the row shown"`
	Status    string             `json:"status" enum:"draft,published,missing" doc:"The row in the view's language"`
	Languages []adminapi.LangOut `json:"languages" doc:"The term in every language of the site, in the site's order"`
	Parent    string             `json:"parent" doc:"The parent term's doc; empty at the top level"`
	Depth     int                `json:"depth" doc:"0 at the top level"`
	Pos       int                `json:"pos" doc:"Its place among its siblings, 0 first: what /move takes"`
	Count     int                `json:"count" doc:"Entries in the view's language (drafts) linked to it or a term below it"`
	Children  int                `json:"children" doc:"Terms right under it"`
	Path      string             `json:"path" doc:"Titles of its ancestors, the top-level one first, joined by \" › \""`
}

type treeOut struct {
	Body struct {
		Vocabulary vocabularyOut `json:"vocabulary"`
		Terms      []treeTermOut `json:"terms" doc:"In tree order: each term, then its subtree"`
	}
}

type createIn struct {
	Site  int64  `path:"site"`
	Vocab string `path:"vocab" doc:"The vocabulary's name, as the terms field names it (x-openholm-terms.vocabulary), e.g. blog_categories"`
	Body  struct {
		Title  string `json:"title" minLength:"1" maxLength:"200"`
		Locale string `json:"locale,omitempty" doc:"The language of the entry being edited; the term gets a row in the site's default language and one in this language. Defaults to the default language"`
		Parent string `json:"parent,omitempty" doc:"The parent term's doc (tree vocabularies); empty: the top level"`
	}
}

type termOut struct {
	Body struct {
		Doc    string `json:"doc" doc:"The term's id, what a terms field stores"`
		ID     string `json:"id" doc:"The term's row in the language asked for"`
		Title  string `json:"title"`
		Slug   string `json:"slug"`
		Locale string `json:"locale"`
		Status string `json:"status" enum:"draft,published"`
		Parent string `json:"parent"`
		Path   string `json:"path" doc:"Titles of its ancestors, joined by \" › \""`
	}
}

type moveIn struct {
	Site  int64  `path:"site"`
	Vocab string `path:"vocab" doc:"The vocabulary's name, as the terms field names it (x-openholm-terms.vocabulary), e.g. blog_categories"`
	Body  struct {
		Doc    string `json:"doc" minLength:"1" doc:"The term to move"`
		Parent string `json:"parent,omitempty" doc:"The new parent's doc; empty: the top level"`
		Pos    *int   `json:"pos,omitempty" minimum:"-1" doc:"Its place among the new siblings, 0 first; -1 or left out: after the placed ones, by title"`
	}
}

type moveOut struct {
	Body struct {
		Doc    string `json:"doc"`
		Parent string `json:"parent"`
		Pos    int    `json:"pos" doc:"Its place among its siblings now"`
	}
}

type resolveIn struct {
	Site  int64  `path:"site"`
	Vocab string `path:"vocab" doc:"The vocabulary's name, as the terms field names it (x-openholm-terms.vocabulary), e.g. blog_categories"`
	Body  struct {
		Locale string   `json:"locale,omitempty" doc:"The language of the entry; titles match in it, else in the default language. Defaults to the default language"`
		Names  []string `json:"names" minItems:"1" doc:"At most 50 term titles; in a tree vocabulary also paths of at most 10 titles, \"Tutorials/Go\""`
		Create *bool    `json:"create,omitempty" doc:"Whether missing terms are created: pass the field's x-openholm-terms.create. Left out: true. false: a name that matches no term is 422 taxonomy.unknown and nothing is created"`
	}
}

type resolvedOut struct {
	Doc     string `json:"doc"`
	Title   string `json:"title"`
	Path    string `json:"path" doc:"Titles of its ancestors, joined by \" › \""`
	Created bool   `json:"created" doc:"Created by this call"`
	Status  string `json:"status" enum:"draft,published,missing" doc:"Its row in the entry's language"`
}

type resolveOut struct {
	Body struct {
		IDs   []string      `json:"ids" doc:"The term ids, in the order of names, each once (at the first name of it): the value of a terms field"`
		Terms []resolvedOut `json:"terms" doc:"The same terms, in the same order"`
	}
}

// registerAPI adds the operations of the admin's term list and picker and of the MCP tools. Any member of the site
// and any token may call them; creating, moving and publishing check the vocabulary's permissions inside (a token's
// class narrows them: a token that may not publish creates drafts).
func (m *Module) registerAPI(api huma.API) {
	access := adminapi.Access{SiteMember: true, Token: adminapi.TokenAllowed}
	tags := []string{"taxonomy"}
	const base = "/modules/taxonomy/{site}/vocabularies/{vocab}"

	adminapi.Register(api, access, huma.Operation{
		OperationID: "taxonomy-tree", Method: http.MethodGet, Path: base + "/tree", Tags: tags,
		Summary: "A vocabulary's terms in tree order (drafts included), with ids, paths and entry counts",
	}, m.treeOp)

	adminapi.Register(api, access, huma.Operation{
		OperationID: "taxonomy-create", Method: http.MethodPost, Path: base + "/terms", Tags: tags,
		Summary:       "Create a term: live when the caller may publish the vocabulary, else a draft",
		DefaultStatus: http.StatusCreated,
	}, m.createOp)

	adminapi.Register(api, access, huma.Operation{
		OperationID: "taxonomy-move", Method: http.MethodPost, Path: base + "/move", Tags: tags,
		Summary: "Put a term under a parent at a place, live at once (needs Edit and Publish); 409 taxonomy.cycle under itself or below",
	}, m.moveOp)

	adminapi.Register(api, access, huma.Operation{
		OperationID: "taxonomy-resolve", Method: http.MethodPost, Path: base + "/resolve", Tags: tags,
		Summary: "Term ids for titles or paths, creating the missing ones unless create is false (then 422 taxonomy.unknown); 409 taxonomy.ambiguous on two matches",
	}, m.resolveOp)
}

func (m *Module) treeOp(ctx context.Context, in *treeIn) (*treeOut, error) {
	s, v, locale, err := m.scope(ctx, in.Vocab, in.Locale)
	if err != nil {
		return nil, err
	}
	out := &treeOut{}
	out.Body.Vocabulary = vocabularyOut{Name: v.Name, Tree: v.Tree, Label: v.Label}
	if out.Body.Vocabulary.Create, err = can(ctx, v.Perms.Create); err != nil {
		return nil, err
	}
	if out.Body.Vocabulary.Publish, err = can(ctx, v.Perms.Publish); err != nil {
		return nil, err
	}
	terms, err := m.Tree(ctx, s.ID, v.Name, locale, false)
	if err != nil {
		return nil, termErr(ctx, "tree", err)
	}
	rows, err := m.content.Collection(v.Type()).List(ctx, s.ID, locale)
	if err != nil {
		return nil, adminapi.Internal(ctx, "list terms", err)
	}
	byDoc := map[string]module.Entry{}
	for _, r := range rows {
		byDoc[r.DocID] = r
	}
	var keep map[string]bool // nil: every term
	if q := strings.TrimSpace(in.Q); q != "" {
		f, err := load(ctx, m.db, s.ID, v, s.DefaultLocale)
		if err != nil {
			return nil, adminapi.Internal(ctx, "tree", err)
		}
		keep = f.matching(q)
	}
	next := map[string]int{} // parent -> the place of its next child
	out.Body.Terms = []treeTermOut{}
	for _, x := range terms {
		pos := next[x.Parent]
		next[x.Parent]++
		if keep != nil && !keep[x.Doc] {
			continue
		}
		r := byDoc[x.Doc]
		langs := make([]adminapi.LangOut, len(r.Languages))
		for i, l := range r.Languages {
			langs[i] = adminapi.LangOut{Locale: l.Locale, ID: l.ID, Status: l.Status, Changed: l.Changed, Outdated: l.Outdated}
		}
		status := r.Status
		if r.ID == "" {
			status = "missing"
		}
		out.Body.Terms = append(out.Body.Terms, treeTermOut{
			Doc: x.Doc, ID: r.ID, Title: x.Title, Slug: x.Slug, Locale: x.Locale, Status: status, Languages: langs,
			Parent: x.Parent, Depth: x.Depth, Pos: pos, Count: x.Count, Children: x.Children, Path: x.Path,
		})
	}
	return out, nil
}

// matching returns the terms whose draft title in any language contains q, case ignored, and their ancestors.
func (f *forest) matching(q string) map[string]bool {
	q = strings.ToLower(q)
	keep := map[string]bool{}
	for _, t := range f.terms {
		for _, r := range t.rows {
			if strings.Contains(strings.ToLower(r.title), q) {
				keep[t.doc] = true
				for _, a := range f.ancestors(t.doc) {
					keep[a] = true
				}
				break
			}
		}
	}
	return keep
}

func (m *Module) createOp(ctx context.Context, in *createIn) (*termOut, error) {
	s, v, locale, err := m.scope(ctx, in.Vocab, in.Body.Locale)
	if err != nil {
		return nil, err
	}
	title := strings.TrimSpace(in.Body.Title)
	if title == "" {
		return nil, adminapi.Error(http.StatusUnprocessableEntity, "invalid_entry", "the term needs a title",
			module.FieldError{Pointer: "/title", Message: "required"})
	}
	if err := need(ctx, v.Perms.Create); err != nil {
		return nil, err
	}
	publish, err := can(ctx, v.Perms.Publish)
	if err != nil {
		return nil, err
	}
	edit, err := can(ctx, v.Perms.Edit)
	if err != nil {
		return nil, err
	}
	u, _ := adminapi.UserFrom(ctx)
	e, err := m.createTerm(ctx, s, v, title, locale, in.Body.Parent, u.ID, liveUnder(in.Body.Parent, publish, edit))
	if err != nil {
		return nil, termErr(ctx, "create term", err)
	}
	f, err := load(ctx, m.db, s.ID, v, s.DefaultLocale)
	if err != nil {
		return nil, adminapi.Internal(ctx, "create term", err)
	}
	out := &termOut{}
	out.Body.Doc, out.Body.ID, out.Body.Title, out.Body.Slug, out.Body.Locale, out.Body.Status =
		e.DocID, e.ID, title, e.Slug, e.Locale, e.Status
	if t, ok := f.terms[e.DocID]; ok {
		out.Body.Parent = t.parent
		if x, ok := f.view(t, locale, false); ok {
			out.Body.Path = x.Path
		}
	}
	return out, nil
}

func (m *Module) moveOp(ctx context.Context, in *moveIn) (*moveOut, error) {
	s, v, _, err := m.scope(ctx, in.Vocab, "")
	if err != nil {
		return nil, err
	}
	// A move changes the live site at once: it needs the right to edit and to publish the vocabulary's terms (a
	// token, MayPublish too).
	if err := need(ctx, v.Perms.Edit); err != nil {
		return nil, err
	}
	if err := need(ctx, v.Perms.Publish); err != nil {
		return nil, err
	}
	pos := -1
	if in.Body.Pos != nil {
		pos = *in.Body.Pos
	}
	b := in.Body
	if err := m.Move(ctx, s.ID, v.Name, b.Doc, b.Parent, pos); err != nil {
		return nil, termErr(ctx, "move term", err)
	}
	level, err := m.Children(ctx, s.ID, v.Name, b.Parent)
	if err != nil {
		return nil, termErr(ctx, "move term", err)
	}
	out := &moveOut{}
	out.Body.Doc, out.Body.Parent = b.Doc, b.Parent
	out.Body.Pos = slices.IndexFunc(level, func(n Node) bool { return n.Doc == b.Doc })
	return out, nil
}

// Limits of a resolve call: names, titles in a path, characters in a name.
const (
	resolveNamesMax    = 50
	resolveSegmentsMax = 10
	resolveNameMax     = 2000
)

func (m *Module) resolveOp(ctx context.Context, in *resolveIn) (*resolveOut, error) {
	s, v, locale, err := m.scope(ctx, in.Vocab, in.Body.Locale)
	if err != nil {
		return nil, err
	}
	names, err := parseNames(in.Body.Names, v.Tree)
	if err != nil {
		return nil, err
	}
	f, err := load(ctx, m.db, s.ID, v, s.DefaultLocale)
	if err != nil {
		return nil, adminapi.Internal(ctx, "resolve terms", err)
	}
	// The plan first, over a copy of the forest: an ambiguous name (also among the terms the call would create) or a
	// refused creation writes nothing.
	_, missingAt, failed, err := planResolve(ctx, f, locale, names)
	if err != nil {
		return nil, resolveErr(ctx, failed, in.Body.Names[failed], err)
	}
	var missing []module.FieldError
	var unknown []string // the missing names, quoted
	for _, i := range missingAt {
		missing = append(missing, module.FieldError{Pointer: fmt.Sprintf("/names/%d", i), Message: "no such term: " + in.Body.Names[i]})
		unknown = append(unknown, strconv.Quote(in.Body.Names[i]))
	}
	publish, edit := false, false
	if len(missing) > 0 {
		// The field does not create terms (x-openholm-terms.create false): the names must all be terms already.
		if in.Body.Create != nil && !*in.Body.Create {
			return nil, adminapi.Error(http.StatusUnprocessableEntity, "taxonomy.unknown",
				fmt.Sprintf("no term is named %s, and the field does not create terms: pick existing ones (taxonomy_terms)", strings.Join(unknown, ", ")),
				missing...)
		}
		ok, err := can(ctx, v.Perms.Create)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, adminapi.Error(http.StatusForbidden, "forbidden", "some terms do not exist and you may not create terms", missing...)
		}
		if publish, err = can(ctx, v.Perms.Publish); err != nil {
			return nil, err
		}
		if edit, err = can(ctx, v.Perms.Edit); err != nil {
			return nil, err
		}
	}
	u, _ := adminapi.UserFrom(ctx)
	rs, docs, failed, err := m.applyResolve(ctx, s, v, f, locale, names, u.ID, func(parent string) bool { return liveUnder(parent, publish, edit) })
	if err != nil {
		// The plan saw no ambiguity: another writer added a namesake meanwhile.
		return nil, resolveErr(ctx, failed, in.Body.Names[failed], err)
	}
	out := &resolveOut{}
	out.Body.IDs = []string{}
	for _, doc := range docs {
		// A terms field holds unique ids (uniqueItems): a term named twice keeps its first place.
		if !slices.Contains(out.Body.IDs, doc) {
			out.Body.IDs = append(out.Body.IDs, doc)
		}
	}
	out.Body.Terms = []resolvedOut{}
	for _, doc := range out.Body.IDs {
		t := rs.f.terms[doc]
		x, _ := rs.f.view(t, locale, false)
		status := "missing"
		if r, ok := t.rows[locale]; ok {
			status = "draft"
			if r.liveSlug != "" {
				status = "published"
			}
		}
		out.Body.Terms = append(out.Body.Terms, resolvedOut{Doc: doc, Title: x.Title, Path: x.Path, Created: rs.created[doc], Status: status})
	}
	return out, nil
}

// parseNames splits the names of a resolve call into titles (a path's in a tree vocabulary), spaces collapsed; 422
// invalid_names past the limits or for an empty title.
func parseNames(in []string, tree bool) ([][]string, error) {
	if len(in) > resolveNamesMax {
		return nil, adminapi.Error(http.StatusUnprocessableEntity, "invalid_names",
			fmt.Sprintf("at most %d names in one call", resolveNamesMax), module.FieldError{Pointer: "/names", Message: "too many names"})
	}
	names := make([][]string, len(in))
	var bad []module.FieldError
	for i, n := range in {
		ptr := fmt.Sprintf("/names/%d", i)
		if utf8.RuneCountInString(n) > resolveNameMax {
			bad = append(bad, module.FieldError{Pointer: ptr, Message: fmt.Sprintf("longer than %d characters", resolveNameMax)})
			continue
		}
		segs := []string{n}
		if tree {
			segs = strings.Split(n, "/")
		}
		if len(segs) > resolveSegmentsMax {
			bad = append(bad, module.FieldError{Pointer: ptr, Message: fmt.Sprintf("a path of at most %d titles", resolveSegmentsMax)})
			continue
		}
		for j, seg := range segs {
			segs[j] = strings.Join(strings.Fields(seg), " ")
			if segs[j] == "" || utf8.RuneCountInString(segs[j]) > 200 {
				bad = append(bad, module.FieldError{Pointer: ptr, Message: "a title of 1 to 200 characters, or titles joined by /"})
				break
			}
		}
		names[i] = segs
	}
	if len(bad) > 0 {
		return nil, adminapi.Error(http.StatusUnprocessableEntity, "invalid_names", "some names are not titles", bad...)
	}
	return names, nil
}

// liveUnder says whether a term created under parent goes live at once: when the caller may publish and, under a
// parent, may also edit (placing a live term in the tree changes the live site, as a move does). Otherwise it is a
// draft, which the site does not show wherever it sits, so a caller with Create alone may still place it.
func liveUnder(parent string, publish, edit bool) bool {
	return publish && (parent == "" || edit)
}

// resolveErr is the answer for an error of name i: 409 taxonomy.ambiguous with the candidates, else as termErr.
func resolveErr(ctx context.Context, i int, name string, err error) error {
	var a *ambiguity
	if !errors.As(err, &a) {
		return termErr(ctx, "resolve terms", err)
	}
	fields := make([]module.FieldError, len(a.cands))
	for j, doc := range a.cands {
		fields[j] = module.FieldError{Pointer: fmt.Sprintf("/names/%d", i), Message: doc + ": " + a.paths[j]}
	}
	msg := fmt.Sprintf("%q matches %d terms (%s): give its path, titles joined by /", name, len(a.cands), strings.Join(a.paths, "; "))
	return adminapi.Error(http.StatusConflict, "taxonomy.ambiguous", msg, fields...)
}

// scope resolves what every operation needs: the site, the vocabulary named vocab (404 when unknown) and the
// language locale (the default one when empty; 422 when not the site's).
func (m *Module) scope(ctx context.Context, vocab, locale string) (site.Site, Vocabulary, string, error) {
	s, _ := adminapi.SiteFrom(ctx)
	v, ok := m.vocabulary(vocab)
	if !ok {
		return s, v, "", adminapi.Error(http.StatusNotFound, "not_found", "no such vocabulary")
	}
	if locale == "" {
		locale = s.DefaultLocale
	}
	if !s.HasLocale(locale) {
		return s, v, "", adminapi.Error(http.StatusUnprocessableEntity, "invalid_locale", "not a language of the site",
			module.FieldError{Pointer: "/locale", Message: "not a language of the site"})
	}
	return s, v, locale, nil
}

// can is adminapi.Can with its failure as the answer.
func can(ctx context.Context, perm string) (bool, error) {
	ok, err := adminapi.Can(ctx, perm)
	if err != nil {
		return false, adminapi.Internal(ctx, "check permission", err)
	}
	return ok, nil
}

// need refuses the call (403 forbidden) unless the caller holds perm on the site.
func need(ctx context.Context, perm string) error {
	ok, err := can(ctx, perm)
	if err != nil {
		return err
	}
	if !ok {
		return adminapi.Error(http.StatusForbidden, "forbidden", "not allowed")
	}
	return nil
}

// termErr is the answer for an error of the taxonomy or content calls.
func termErr(ctx context.Context, what string, err error) error {
	var ve module.ValidationError
	var vp *module.ValidationError
	switch {
	case errors.Is(err, ErrNotFound):
		return adminapi.Error(http.StatusNotFound, "not_found", "no such term")
	case errors.Is(err, ErrCycle):
		return adminapi.Error(http.StatusConflict, "taxonomy.cycle", "a term cannot go under itself or its descendants")
	case errors.Is(err, ErrFlat):
		return adminapi.Error(http.StatusUnprocessableEntity, "taxonomy.flat", "the terms of a flat vocabulary have no parents")
	case errors.As(err, &vp):
		return adminapi.Error(http.StatusUnprocessableEntity, "invalid_entry", "the term is not valid", vp.Errors...)
	case errors.As(err, &ve):
		return adminapi.Error(http.StatusUnprocessableEntity, "invalid_entry", "the term is not valid", ve.Errors...)
	}
	return adminapi.Internal(ctx, what, err)
}
