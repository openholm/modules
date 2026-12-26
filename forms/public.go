package forms

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/uptrace/bun"

	"openholm.com/core/adminapi"
	"openholm.com/core/events"
	"openholm.com/core/site"
)

// maxBody is the largest form POST read.
const maxBody = 64 << 10

// EventSubmitted is published after a message is stored in the Inbox: Doc is the form id, Entry the message id. It
// carries no field values.
const EventSubmitted = "forms.submitted"

// EventChanged is published after the messages of a site changed another way: one was read, moved or deleted, or spam
// came or went. It names the site alone; the open admin tabs follow it.
const EventChanged = "forms.changed"

// inboxChanged announces EventChanged. Call it after the change committed.
func (m *Module) inboxChanged(ctx context.Context, siteID int64) {
	m.r.Publish(ctx, events.Event{Name: EventChanged, SiteID: siteID})
}

// submit is POST /_forms/{id}: it checks the message and stores it, answering 303 to the page with ?sent=<form id>
// (spam and a repeated send get the same answer); a value to correct or an expired token re-renders the page with
// 422, a flood with 429. An unknown form answers 404, a _page that is not a page of the site holding the form 400.
func (m *Module) submit(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	s, ok := site.FromContext(ctx)
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if !ok || err != nil || id < 1 {
		m.r.Renderer().NotFound(w, r)
		return
	}
	f, err := m.store.Get(ctx, s.ID, id)
	if errors.Is(err, ErrNotFound) {
		m.r.Renderer().NotFound(w, r)
		return
	}
	if err != nil {
		m.fail(w, r, "load form", err)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	if err := r.ParseForm(); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			http.Error(w, "the message is too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	page := r.PostForm.Get("_page")
	locale, ok, err := m.pageLocale(ctx, s, f.ID, page)
	if err != nil {
		m.fail(w, r, "find page", err)
		return
	}
	if !ok {
		http.Error(w, "this page holds no such form", http.StatusBadRequest)
		return
	}

	now := m.now()
	values := readValues(f, r.PostForm)
	state := &submitState{FormID: f.ID, Values: values, Errors: map[string]valueError{}}
	key, err := m.tokenKey()
	if err != nil {
		m.fail(w, r, "token key", err)
		return
	}
	issued, nonce, err := Check(key, r.PostForm.Get("_token"), f.ID, now)
	if err != nil {
		state.Notice = msgExpired
		m.rerender(w, r, page, http.StatusUnprocessableEntity, state)
		return
	}
	state.Issued = issued
	if state.Errors = validateValues(f, values); len(state.Errors) > 0 {
		m.rerender(w, r, page, http.StatusUnprocessableEntity, state)
		return
	}
	var all []string
	for _, vs := range values {
		all = append(all, vs...)
	}
	verdict := m.guard.Judge(s.ID, adminapi.ClientIP(r), issued, now, r.PostForm.Get(honeypotName(f)), all)
	if verdict.Drop {
		state.Notice = msgTooMany
		m.rerender(w, r, page, http.StatusTooManyRequests, state)
		return
	}

	sub := Submission{SiteID: s.ID, FormID: f.ID, Folder: FolderInbox, Locale: locale, PagePath: page,
		Data: snapshot(f, values, locale, s.DefaultLocale)}
	if verdict.Spam {
		sub.Folder, sub.SpamReason = FolderSpam, verdict.Reason
	}
	outcome, subID, err := m.store.Submit(ctx, sub, nonce, issued.Add(tokenTTL), now,
		func(ctx context.Context, tx bun.Tx, id int64) error { return m.notifyInTx(ctx, tx, f, id) })
	if err != nil {
		m.fail(w, r, "store message", err)
		return
	}
	if outcome == Stored && sub.Folder == FolderSpam {
		m.inboxChanged(ctx, s.ID)
	}
	if outcome == Stored && sub.Folder == FolderInbox {
		m.r.Publish(ctx, events.Event{Name: EventSubmitted, SiteID: s.ID, Type: "forms.form",
			Doc: strconv.FormatInt(f.ID, 10), Entry: strconv.FormatInt(subID, 10), Locale: locale})
	}
	fid := strconv.FormatInt(f.ID, 10)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Location", page+"?sent="+fid+"#form-"+fid) // page is one of the site's own paths
	w.WriteHeader(http.StatusSeeOther)
}

// rerender answers with the page at path showing the form of st with its values and errors.
func (m *Module) rerender(w http.ResponseWriter, r *http.Request, path string, status int, st *submitState) {
	if !m.r.Rerender(w, r, path, status, st) {
		http.Error(w, "this page holds no such form", http.StatusBadRequest)
	}
}

// pageLocale finds the live page of s at the public path page holding form formID and returns its language; ok is
// false when there is none. Pages count as the forms' "used on" list has them: published, with a
// top-level block that shows the form.
func (m *Module) pageLocale(ctx context.Context, s site.Site, formID int64, page string) (locale string, ok bool, err error) {
	if page == "" || !strings.HasPrefix(page, "/") {
		return "", false, nil
	}
	used, err := m.store.UsedOn(ctx, s.ID, formID)
	if err != nil {
		return "", false, err
	}
	for _, ref := range used[formID] {
		p := m.content.Path(ref.Type, ref.Slug)
		if p != "" && s.HasLocale(ref.Locale) && site.PublicURL(s, ref.Locale, p, false) == page {
			return ref.Locale, true, nil
		}
	}
	return "", false, nil
}

// snapshot is the message's data: every field of f with its label in locale (else the site's default language) and
// the value sent, the labels of the chosen options for select, radio and checkbox.
func snapshot(f Form, values map[string][]string, locale, def string) []Value {
	out := make([]Value, 0, len(f.Fields))
	for _, fl := range f.Fields {
		fv := Value{Key: fl.Key, Type: fl.Type, Label: pick(fl.Texts[locale].Label, fl.Texts[def].Label)}
		vs := values[fl.Key]
		if hasOptions(fl.Type) {
			var labels []string
			for _, o := range fl.Options {
				for _, v := range vs {
					if v == o.ID {
						labels = append(labels, pick(o.Labels[locale], o.Labels[def]))
						break
					}
				}
			}
			fv.Value = strings.Join(labels, ", ")
		} else if len(vs) > 0 {
			fv.Value = vs[0]
		}
		out = append(out, fv)
	}
	return out
}

// fail logs err (never a visitor's values) and answers 500.
func (m *Module) fail(w http.ResponseWriter, r *http.Request, what string, err error) {
	slog.ErrorContext(r.Context(), "forms: "+what, "err", err)
	http.Error(w, "internal error", http.StatusInternalServerError)
}
