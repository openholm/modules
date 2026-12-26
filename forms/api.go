package forms

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"openholm.com/core/adminapi"
	"openholm.com/core/site"
)

type siteIn struct {
	Site int64 `path:"site"`
}

type formIn struct {
	Site int64 `path:"site"`
	ID   int64 `path:"id"`
}

// FormBody is the editable part of a form.
type FormBody struct {
	Name           string              `json:"name" doc:"1-80 characters, unique on the site"`
	Fields         []Field             `json:"fields,omitempty" doc:"At most 30; their order is the form's order"`
	Texts          map[string]FormText `json:"texts,omitempty" doc:"Button and success words by language code"`
	NotifyEmails   []string            `json:"notifyEmails,omitempty" doc:"0-5 addresses"`
	TelegramChatID string              `json:"telegramChatId,omitempty" doc:"A chat id or @channel; empty for none"`
}

type createIn struct {
	Site int64 `path:"site"`
	Body struct {
		Name   string `json:"name" doc:"1-80 characters, unique on the site"`
		Preset string `json:"preset" enum:"contact,order,blank" doc:"The fields the form starts with"`
	}
}

type updateIn struct {
	Site int64 `path:"site"`
	ID   int64 `path:"id"`
	Body struct {
		FormBody
		Version string `json:"version" minLength:"1" doc:"The version of the form this edit started from; a stale one answers 409 conflict"`
	}
}

// formView is a form as the API shows it.
type formView struct {
	ID             int64               `json:"id"`
	Name           string              `json:"name"`
	Fields         []Field             `json:"fields"`
	Texts          map[string]FormText `json:"texts"`
	NotifyEmails   []string            `json:"notifyEmails"`
	TelegramChatID string              `json:"telegramChatId"`
	Version        string              `json:"version" doc:"Opaque; send it back with the next save"`
}

// formDetail is one form for the editor.
type formDetail struct {
	formView
	LockedKeys []string  `json:"lockedKeys" doc:"Field keys that appear in a message: they cannot be changed"`
	UsedOn     []PageRef `json:"usedOn" doc:"Published pages with this form"`
	Mail       bool      `json:"mail" doc:"The installation can send e-mail"`
	Telegram   bool      `json:"telegram" doc:"The installation can send Telegram messages"`
	Locales    []string  `json:"locales" doc:"The site's language codes, the default first: the languages the form's texts may have"`
}

type formOut struct{ Body formDetail }

// formRow is one row of the Forms table.
type formRow struct {
	ID             int64     `json:"id"`
	Name           string    `json:"name"`
	Fields         int       `json:"fields" doc:"How many fields"`
	FieldLabels    []string  `json:"fieldLabels" doc:"The fields' labels in the site's default language, in the form's order"`
	Messages       int       `json:"messages" doc:"Messages in the Inbox"`
	Unread         int       `json:"unread"`
	NotifyEmails   []string  `json:"notifyEmails"`
	TelegramChatID string    `json:"telegramChatId"`
	UsedOn         []PageRef `json:"usedOn" doc:"Published pages with this form"`
}

type listOut struct {
	Body struct {
		Forms    []formRow `json:"forms"`
		Mail     bool      `json:"mail" doc:"The installation can send e-mail"`
		Telegram bool      `json:"telegram" doc:"The installation can send Telegram messages"`
	}
}

// nameRow is one form in the picker of the form block.
type nameRow struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

type namesOut struct{ Body []nameRow }

type deleteOut struct {
	Body struct {
		UsedOn []PageRef `json:"usedOn" doc:"Pages the form was on; their form block now renders nothing"`
	}
}

// hasMessagesProblem is the 409 has_messages answer: a problem carrying how many messages hold the form.
type hasMessagesProblem struct {
	*adminapi.Problem
	Messages int `json:"messages" doc:"How many messages are in the Inbox and the Archive of the form"`
}

type retryIn struct {
	Site    int64  `path:"site"`
	ID      int64  `path:"id" doc:"The message id"`
	Channel string `path:"channel" enum:"email,telegram"`
}

type retryOut struct {
	Body struct {
		Status string `json:"status" doc:"The delivery's new status: queued"`
	}
}

// testOut is the result of "Send a test" per channel: "sent", "skipped: <reason>" or "error: <short error>".
type testOut struct {
	Body struct {
		Email    string `json:"email"`
		Telegram string `json:"telegram"`
	}
}

func notFound() error {
	return adminapi.Error(http.StatusNotFound, "not_found", "no such form")
}

func invalid(errs ...FieldError) error {
	return adminapi.Error(http.StatusUnprocessableEntity, "invalid_form", "the form cannot be saved", errs...)
}

func nameTaken() error {
	return invalid(FieldError{Pointer: "/name", Message: "A form with this name already exists"})
}

// storeErr is the API answer for an error of the store.
func storeErr(ctx context.Context, what string, err error) error {
	var has ErrHasMessages
	switch {
	case errors.Is(err, ErrNotFound):
		return notFound()
	case errors.Is(err, ErrConflict):
		return adminapi.Error(http.StatusConflict, "conflict", "the form was changed by someone else: reload it")
	case errors.Is(err, ErrNameTaken):
		return nameTaken()
	case errors.As(err, &has):
		msg := fmt.Sprintf("%d messages: delete them first", has.N)
		if p, ok := adminapi.Error(http.StatusConflict, "has_messages", msg).(*adminapi.Problem); ok {
			return &hasMessagesProblem{Problem: p, Messages: has.N}
		}
		return adminapi.Error(http.StatusConflict, "has_messages", msg)
	}
	return adminapi.Internal(ctx, what, err)
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

func view(f Form) formView {
	return formView{
		ID: f.ID, Name: f.Name, Fields: nonNil(f.Fields), Texts: f.Texts, NotifyEmails: nonNil(f.NotifyEmails),
		TelegramChatID: f.TelegramChatID, Version: f.UpdatedAt,
	}
}

// detail reads what the editor shows beside form f.
func (m *Module) detail(ctx context.Context, s site.Site, f Form) (*formOut, error) {
	locked, err := m.store.LockedKeys(ctx, f.SiteID, f.ID)
	if err != nil {
		return nil, adminapi.Internal(ctx, "locked keys", err)
	}
	used, err := m.store.UsedOn(ctx, f.SiteID, f.ID)
	if err != nil {
		return nil, adminapi.Internal(ctx, "forms used on", err)
	}
	return &formOut{Body: formDetail{
		formView: view(f), LockedKeys: locked, UsedOn: nonNil(used[f.ID]),
		Mail: m.r.Mailer().Configured(), Telegram: m.r.Telegram().Configured(), Locales: localesFirst(s),
	}}, nil
}

// localeCodes are the language codes of site s, the default included.
func localeCodes(s site.Site) []string {
	codes := make([]string, len(s.Locales))
	for i, l := range s.Locales {
		codes[i] = l.Code
	}
	return codes
}

// localesFirst are the language codes of site s with the default first.
func localesFirst(s site.Site) []string {
	codes := localeCodes(s)
	if i := slices.Index(codes, s.DefaultLocale); i > 0 {
		codes = slices.Insert(slices.Delete(codes, i, i+1), 0, s.DefaultLocale)
	}
	return codes
}

// fieldLabels are the labels of f's fields in the language main, a field without one shown by its key.
func fieldLabels(f Form, main string) []string {
	out := make([]string, len(f.Fields))
	for i, fl := range f.Fields {
		if out[i] = strings.TrimSpace(fl.Texts[main].Label); out[i] == "" {
			out[i] = fl.Key
		}
	}
	return out
}

func lockedSet(keys []string) map[string]bool {
	out := make(map[string]bool, len(keys))
	for _, k := range keys {
		out[k] = true
	}
	return out
}

// notifyGuard refuses (403 token_forbidden) a save through an access token that changes who is notified: the e-mail
// addresses (compared as a set, after trim) or the Telegram chat. The caller fills a field the token left out from the
// stored form, so only a present, different value is a change; a browser session is never refused. Whoever controls these addresses reads every message of the form.
func notifyGuard(ctx context.Context, old, next Form) error {
	if _, ok := adminapi.TokenFrom(ctx); !ok {
		return nil
	}
	field := ""
	switch {
	case !sameAddresses(old.NotifyEmails, next.NotifyEmails):
		field = "notifyEmails"
	case strings.TrimSpace(old.TelegramChatID) != strings.TrimSpace(next.TelegramChatID):
		field = "telegramChatId"
	default:
		return nil
	}
	return adminapi.Error(http.StatusForbidden, "token_forbidden", field+" can only be changed in the admin")
}

// sameAddresses reports whether a and b hold the same addresses after trim, in any order (case counts).
func sameAddresses(a, b []string) bool {
	norm := func(in []string) []string {
		out := make([]string, len(in))
		for i, s := range in {
			out[i] = strings.TrimSpace(s)
		}
		slices.Sort(out)
		return out
	}
	return slices.Equal(norm(a), norm(b))
}

// registerAPI adds the form definition operations. A token with the settings grant may list, read, add and save
// forms (but not change who is notified, see notifyGuard); everything else here and in the Inbox is session-only.
func (m *Module) registerAPI(api huma.API) {
	access := adminapi.Access{SitePerm: permManage, Token: adminapi.TokenSettings}
	never := adminapi.Access{SitePerm: permManage, Token: adminapi.TokenNever}
	tags := []string{"forms"}
	const base = "/modules/forms/{site}/forms"

	adminapi.Register(api, access, huma.Operation{
		OperationID: "forms-list", Method: http.MethodGet, Path: base, Tags: tags,
		Summary: "The site's forms with their message counts and the pages they are on",
	}, func(ctx context.Context, _ *siteIn) (*listOut, error) {
		s, _ := adminapi.SiteFrom(ctx)
		forms, err := m.store.List(ctx, s.ID)
		if err != nil {
			return nil, adminapi.Internal(ctx, "list forms", err)
		}
		counts, err := m.store.Counts(ctx, s.ID)
		if err != nil {
			return nil, adminapi.Internal(ctx, "count messages", err)
		}
		used, err := m.store.UsedOn(ctx, s.ID, 0)
		if err != nil {
			return nil, adminapi.Internal(ctx, "forms used on", err)
		}
		out := &listOut{}
		out.Body.Forms = make([]formRow, 0, len(forms))
		for _, f := range forms {
			c := counts[f.ID]
			out.Body.Forms = append(out.Body.Forms, formRow{
				ID: f.ID, Name: f.Name, Fields: len(f.Fields), FieldLabels: fieldLabels(f, s.DefaultLocale), Messages: c.Messages, Unread: c.Unread,
				NotifyEmails: nonNil(f.NotifyEmails), TelegramChatID: f.TelegramChatID, UsedOn: nonNil(used[f.ID]),
			})
		}
		out.Body.Mail, out.Body.Telegram = m.r.Mailer().Configured(), m.r.Telegram().Configured()
		return out, nil
	})

	// The names of the forms are all a page editor needs to pick one in the form block: any member of the site may
	// read them, no token may.
	adminapi.Register(api, adminapi.Access{SiteMember: true, Token: adminapi.TokenNever}, huma.Operation{
		OperationID: "forms-names", Method: http.MethodGet, Path: "/modules/forms/{site}/names", Tags: tags,
		Summary: "The id and name of each of the site's forms, for the form block's picker",
	}, func(ctx context.Context, _ *siteIn) (*namesOut, error) {
		s, _ := adminapi.SiteFrom(ctx)
		forms, err := m.store.List(ctx, s.ID)
		if err != nil {
			return nil, adminapi.Internal(ctx, "list forms", err)
		}
		out := &namesOut{Body: make([]nameRow, 0, len(forms))}
		for _, f := range forms {
			out.Body = append(out.Body, nameRow{ID: f.ID, Name: f.Name})
		}
		return out, nil
	})

	adminapi.Register(api, access, huma.Operation{
		OperationID: "forms-get", Method: http.MethodGet, Path: base + "/{id}", Tags: tags,
		Summary: "One form for the editor",
	}, func(ctx context.Context, in *formIn) (*formOut, error) {
		s, _ := adminapi.SiteFrom(ctx)
		f, err := m.store.Get(ctx, s.ID, in.ID)
		if err != nil {
			return nil, storeErr(ctx, "get form", err)
		}
		return m.detail(ctx, s, f)
	})

	adminapi.Register(api, access, huma.Operation{
		OperationID: "forms-create", Method: http.MethodPost, Path: base, Tags: tags,
		Summary: "Add a form from a preset", DefaultStatus: http.StatusCreated,
	}, func(ctx context.Context, in *createIn) (*formOut, error) {
		s, _ := adminapi.SiteFrom(ctx)
		u, _ := adminapi.UserFrom(ctx)
		codes := localeCodes(s)
		f, ok := FromPreset(in.Body.Preset, strings.TrimSpace(in.Body.Name), codes)
		if !ok {
			return nil, invalid(FieldError{Pointer: "/preset", Message: "Unknown preset"})
		}
		f.SiteID = s.ID
		// A form a person adds notifies the site's contact address, when it has one. A token may rewrite that
		// setting, so a form it adds starts with nobody to notify: recipients are set in the admin.
		if _, byToken := adminapi.TokenFrom(ctx); !byToken {
			if to, _ := m.r.Setting(ctx, s.ID, "contact.email").(string); validEmail(strings.TrimSpace(to)) {
				f.NotifyEmails = []string{strings.TrimSpace(to)}
			}
		}
		if errs := ValidateForm(f, s.DefaultLocale, codes, nil); len(errs) > 0 {
			return nil, invalid(errs...)
		}
		f, err := m.store.Create(ctx, f, u.ID)
		if err != nil {
			return nil, storeErr(ctx, "create form", err)
		}
		return m.detail(ctx, s, f)
	})

	adminapi.Register(api, access, huma.Operation{
		OperationID: "forms-update", Method: http.MethodPut, Path: base + "/{id}", Tags: tags,
		Summary: "Save a form; 409 conflict when it changed since it was read",
	}, func(ctx context.Context, in *updateIn) (*formOut, error) {
		s, _ := adminapi.SiteFrom(ctx)
		u, _ := adminapi.UserFrom(ctx)
		old, err := m.store.Get(ctx, s.ID, in.ID)
		if err != nil {
			return nil, storeErr(ctx, "get form", err)
		}
		if old.UpdatedAt != in.Body.Version {
			return nil, storeErr(ctx, "update form", ErrConflict)
		}
		locked, err := m.store.LockedKeys(ctx, s.ID, in.ID)
		if err != nil {
			return nil, adminapi.Internal(ctx, "locked keys", err)
		}
		b := in.Body
		if _, byToken := adminapi.TokenFrom(ctx); byToken {
			// A token leaving a notify field out (or sending it empty: an omitted string cannot be told from "")
			// keeps the stored value; a different one is refused below. A session's omission still clears it.
			if b.NotifyEmails == nil {
				b.NotifyEmails = old.NotifyEmails
			}
			if strings.TrimSpace(b.TelegramChatID) == "" {
				b.TelegramChatID = old.TelegramChatID
			}
		}
		f := Form{
			ID: in.ID, SiteID: s.ID, Name: strings.TrimSpace(b.Name), Fields: b.Fields, Texts: b.Texts,
			NotifyEmails: b.NotifyEmails, TelegramChatID: strings.TrimSpace(b.TelegramChatID),
		}
		if err := notifyGuard(ctx, old, f); err != nil {
			return nil, err
		}
		if errs := ValidateForm(f, s.DefaultLocale, localeCodes(s), lockedSet(locked)); len(errs) > 0 {
			return nil, invalid(errs...)
		}
		saved, err := m.store.Update(ctx, f, in.Body.Version, u.ID)
		if err != nil {
			return nil, storeErr(ctx, "update form", err)
		}
		return m.detail(ctx, s, saved)
	})

	adminapi.Register(api, never, huma.Operation{
		OperationID: "forms-delete", Method: http.MethodDelete, Path: base + "/{id}", Tags: tags,
		Summary: "Delete a form that holds no messages; answers the pages it was on",
	}, func(ctx context.Context, in *formIn) (*deleteOut, error) {
		s, _ := adminapi.SiteFrom(ctx)
		used, err := m.store.UsedOn(ctx, s.ID, in.ID)
		if err != nil {
			return nil, adminapi.Internal(ctx, "forms used on", err)
		}
		if err := m.store.Delete(ctx, s.ID, in.ID); err != nil {
			return nil, storeErr(ctx, "delete form", err)
		}
		out := &deleteOut{}
		out.Body.UsedOn = nonNil(used[in.ID])
		return out, nil
	})

	adminapi.Register(api, never, huma.Operation{
		OperationID: "forms-test", Method: http.MethodPost, Path: base + "/{id}/test", Tags: tags,
		Summary: "Send a test message to the form's e-mail recipients and Telegram chat; stores nothing",
	}, func(ctx context.Context, in *formIn) (*testOut, error) {
		s, _ := adminapi.SiteFrom(ctx)
		f, err := m.store.Get(ctx, s.ID, in.ID)
		if err != nil {
			return nil, storeErr(ctx, "get form", err)
		}
		n := m.testNotification(ctx, s, f)
		out := &testOut{}
		out.Body.Email = m.testSend(ctx, f, ChannelEmail, n)
		out.Body.Telegram = m.testSend(ctx, f, ChannelTelegram, n)
		return out, nil
	})

	m.registerInbox(api)
	inbox := adminapi.Access{SitePerm: permInbox, Token: adminapi.TokenNever}
	adminapi.Register(api, inbox, huma.Operation{
		OperationID: "forms-delivery-retry", Method: http.MethodPost, Tags: tags,
		Path:    "/modules/forms/{site}/messages/{id}/deliveries/{channel}/retry",
		Summary: "Send a failed notification again; 409 not_failed unless the delivery failed or is stuck in the queue",
	}, func(ctx context.Context, in *retryIn) (*retryOut, error) {
		s, _ := adminapi.SiteFrom(ctx)
		found, retried, err := m.retryDelivery(ctx, s.ID, in.ID, in.Channel)
		switch {
		case err != nil:
			return nil, adminapi.Internal(ctx, "retry delivery", err)
		case !found:
			return nil, adminapi.Error(http.StatusNotFound, "not_found", "no such delivery")
		case !retried:
			return nil, adminapi.Error(http.StatusConflict, "not_failed", "only a failed or stuck delivery can be retried")
		}
		out := &retryOut{}
		out.Body.Status = StatusQueued
		return out, nil
	})
}
