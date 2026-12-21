package forms

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"openholm.com/core/module"
	"openholm.com/core/rendercache"
	"openholm.com/core/site"
	"openholm.com/modules/blocks"
)

// blockType is the type of the form block.
const blockType = "form"

// blockSchema is the data of the form block: the id of one of the site's forms; the admin shows a select of them.
const blockSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["form"],
  "properties": {
    "form": {"type": "integer", "minimum": 1, "title": "Form", "x-openholm-widget": "form"}
  }
}`

// Block states, the template's .Data.status.
const (
	stateForm    = "form"    // the form to fill
	stateSent    = "sent"    // the form's success text, after a send
	stateDeleted = "deleted" // the form is gone: nothing, "Form deleted" in a preview
	stateOff     = "off"     // the module is off on the site: nothing
)

// FormView is the form block as its template sees it (.Data.form).
type FormView struct {
	ID          string // the form element's id, "form-<id>": the address of the answer ends with "#form-<id>"
	Action      string // where it posts
	Page        string // the page's public path (_page)
	Token       string
	Honeypot    string // the hidden field's name
	Button      string
	Success     string
	Again       string // after a send: the page without ?sent, at the form
	AgainText   string
	ErrorsTitle string
	Notice      string // a problem of the whole form (the page was open too long, too many messages)
	Errors      []ErrorLink
	Fields      []FieldView
}

// ErrorLink is one line of the error summary: a link to the field and its message.
type ErrorLink struct{ Href, Text string }

// FieldView is one field of a FormView.
type FieldView struct {
	Key, Type, ID string
	Input         string // the input's type attribute: text, email, tel, number, date; "" for the others
	Autocomplete  string
	Label, Help   string
	Placeholder   string
	Required      bool
	MaxLength     int
	Min, Max      string
	Step          string
	Value         string
	Options       []OptionView // select, radio, checkbox
	Group         bool         // radio and checkbox: a fieldset of inputs
	InputRequired bool         // the browser's required: one radio of the group, a single consent box
	Error         string
	HelpID        string
	ErrorID       string
	DescribedBy   string // the ids of the help and the error
}

// OptionView is one option of a field.
type OptionView struct {
	ID, InputID, Label string
	Chosen             bool
}

// submitState is what a failed POST hands the page it re-renders (Registrar.Rerender): the visitor's values and
// the errors, of form FormID.
type submitState struct {
	FormID int64
	Values map[string][]string
	Errors map[string]valueError
	Notice string // public string key of a problem of the whole form
	// Issued is when the visitor's token was issued (zero for a bad one): the fresh token keeps it, so fixing a
	// value quickly is not "sent too fast".
	Issued time.Time
}

// defineBlock adds the form block to the blocks module.
func (m *Module) defineBlock(b *blocks.Module) error {
	return b.Define(blocks.Def{Type: blockType, Label: "Form", Icon: "text-cursor-input", Schema: []byte(blockSchema), Owner: "forms", Prepare: m.prepare})
}

// prepare turns the block data into the template's; see formData.
func (m *Module) prepare(ctx context.Context, data map[string]any) (map[string]any, error) {
	id, _ := data["form"].(float64)
	return m.formData(ctx, int64(id))
}

// BlockView is the form block of form formID as a template sees it, for a block of another module that shows a form
// inside itself (the intro block of the sections module): its template prints the view with renderBlock. The page is
// not cached, as with a form block. UsedOn must know the type of such a block, or its messages are refused.
func (m *Module) BlockView(ctx context.Context, formID int64) (blocks.View, error) {
	data, err := m.formData(ctx, formID)
	if err != nil {
		return blocks.View{}, err
	}
	return blocks.View{Type: blockType, Data: data}, nil
}

// formData is what the form block's template sees: the form of the request's site in the request's language, with
// a fresh token, or its success text after a send, or the visitor's values and errors on a re-render. A page with
// a form is never stored in the render cache.
func (m *Module) formData(ctx context.Context, id int64) (map[string]any, error) {
	rendercache.NoStore(ctx)
	s, ok := site.FromContext(ctx)
	if !ok {
		return map[string]any{"status": stateOff}, nil
	}
	if on, err := m.r.Sites().ModuleOn(ctx, s.ID, "forms"); err != nil || !on {
		return map[string]any{"status": stateOff}, err
	}
	f, err := m.store.Get(ctx, s.ID, id)
	if errors.Is(err, ErrNotFound) {
		return map[string]any{"status": stateDeleted}, nil
	}
	if err != nil {
		return nil, err
	}
	locale := site.LocaleFrom(ctx)
	v := m.view(ctx, s, f, locale)
	st, _ := module.RerenderState(ctx).(*submitState)
	if st != nil && st.FormID != f.ID {
		st = nil // another form of the page was sent
	}
	req := module.RequestFrom(ctx)
	if st == nil && req != nil && req.URL.Query().Get("sent") == strconv.FormatInt(f.ID, 10) {
		v.Again = site.PublicURL(s, locale, req.URL.Path, false) + "#" + v.ID
		v.AgainText = module.Text(ctx, "forms.sendAnother")
		return map[string]any{"status": stateSent, "form": v}, nil
	}
	if req != nil {
		v.Page = site.PublicURL(s, locale, req.URL.Path, false)
	}
	if st != nil {
		m.applyState(ctx, &v, st)
	}
	return map[string]any{"status": stateForm, "form": v}, nil
}

// view builds the form f for locale: texts fall back to the site's default language, then (button, success) to the
// module's strings.
func (m *Module) view(ctx context.Context, s site.Site, f Form, locale string) FormView {
	base := "form-" + strconv.FormatInt(f.ID, 10)
	text := func(pick func(FormText) string, key string) string {
		if t := pick(f.Texts[locale]); t != "" {
			return t
		}
		if t := pick(f.Texts[s.DefaultLocale]); t != "" {
			return t
		}
		return module.Text(ctx, key)
	}
	v := FormView{
		ID:          base,
		Action:      "/_forms/" + strconv.FormatInt(f.ID, 10) + "#" + base, // a re-rendered page (422, 429) opens at the form
		Token:       m.token(f.ID, m.now()),
		Honeypot:    honeypotName(f),
		Button:      text(func(t FormText) string { return t.Button }, "forms.send"),
		Success:     text(func(t FormText) string { return t.Success }, "forms.sent"),
		ErrorsTitle: module.Text(ctx, "forms.errorsTitle"),
	}
	for _, fl := range f.Fields {
		v.Fields = append(v.Fields, fieldView(fl, base, locale, s.DefaultLocale))
	}
	return v
}

func fieldView(fl Field, base, locale, def string) FieldView {
	t, d := fl.Texts[locale], fl.Texts[def]
	fv := FieldView{
		Key: fl.Key, Type: fl.Type, ID: base + "-" + fl.Key,
		Label:       pick(t.Label, d.Label),
		Help:        pick(t.Help, d.Help),
		Placeholder: pick(t.Placeholder, d.Placeholder),
		Required:    fl.Required,
		MaxLength:   fl.MaxLen(),
	}
	switch fl.Type {
	case TypeText:
		fv.Input = "text"
		if fl.Key == "name" {
			fv.Autocomplete = "name"
		}
	case TypeEmail:
		fv.Input, fv.Autocomplete, fv.MaxLength = "email", "email", maxEmailLen
	case TypePhone:
		fv.Input, fv.Autocomplete = "tel", "tel"
	case TypeNumber:
		fv.Input, fv.Step = "number", "any"
		fv.Min, fv.Max = number(fl.Min), number(fl.Max)
		if fl.Step != nil {
			fv.Step = number(fl.Step)
		}
	case TypeDate:
		fv.Input, fv.Min, fv.Max = "date", fl.MinDate, fl.MaxDate
	case TypeRadio, TypeCheckbox:
		fv.Group = true
		fv.InputRequired = fl.Required && (fl.Type == TypeRadio || len(fl.Options) == 1)
	}
	for _, o := range fl.Options {
		fv.Options = append(fv.Options, OptionView{ID: o.ID, InputID: fv.ID + "-" + o.ID, Label: pick(o.Labels[locale], o.Labels[def])})
	}
	if fv.Help != "" {
		fv.HelpID = fv.ID + "-help"
	}
	fv.DescribedBy = fv.HelpID
	return fv
}

// applyState puts the visitor's values and the errors of st into v.
func (m *Module) applyState(ctx context.Context, v *FormView, st *submitState) {
	if st.Notice != "" {
		v.Notice = module.Text(ctx, st.Notice)
	}
	if !st.Issued.IsZero() {
		v.Token = m.token(st.FormID, st.Issued)
	}
	for i := range v.Fields {
		fv := &v.Fields[i]
		vals := st.Values[fv.Key]
		if fv.Options != nil {
			for j := range fv.Options {
				for _, x := range vals {
					if x == fv.Options[j].ID {
						fv.Options[j].Chosen = true
					}
				}
			}
		} else if len(vals) > 0 {
			fv.Value = vals[0]
		}
		e, bad := st.Errors[fv.Key]
		if !bad {
			continue
		}
		fv.Error = module.Text(ctx, e.Key)
		if e.Count > 0 {
			fv.Error = strings.ReplaceAll(fv.Error, "{{.Count}}", strconv.Itoa(e.Count))
		}
		fv.ErrorID = fv.ID + "-error"
		fv.DescribedBy = strings.TrimSpace(fv.HelpID + " " + fv.ErrorID)
		href := "#" + fv.ID
		if fv.Group && len(fv.Options) > 0 {
			href = "#" + fv.Options[0].InputID // focus lands on the first choice
		}
		v.Errors = append(v.Errors, ErrorLink{Href: href, Text: fv.Label + ": " + fv.Error})
	}
}

// honeypotNames are the hidden field's names, the first one no field of the form has: robots fill a "website".
var honeypotNames = []string{"website", "url", "homepage", "web_address"}

func honeypotName(f Form) string {
	for _, n := range honeypotNames {
		if !hasKey(f, n) {
			return n
		}
	}
	return "_hp" // a key never starts with "_"
}

func hasKey(f Form, key string) bool {
	for _, fl := range f.Fields {
		if fl.Key == key {
			return true
		}
	}
	return false
}

func pick(s, fallback string) string {
	if s != "" {
		return s
	}
	return fallback
}

func number(p *float64) string {
	if p == nil {
		return ""
	}
	return strconv.FormatFloat(*p, 'f', -1, 64)
}

// token is the token of form id issued at t. Without the key (the database failed) it is empty: a form shown so can
// not be sent, and the visitor is told to reload, instead of a token that anyone could forge.
func (m *Module) token(id int64, t time.Time) string {
	key, err := m.tokenKey()
	if err != nil {
		slog.Error("forms: no token key; forms cannot be sent", "err", err)
		return ""
	}
	return Issue(key, id, t)
}
