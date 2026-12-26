package forms_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"openholm.com/core/jobs"
	"openholm.com/core/notify"
	"openholm.com/core/site"
	"openholm.com/modules/blocks"
	"openholm.com/modules/content"
	"openholm.com/modules/forms"
)

// fakeMail is a configured mailer that records what it is asked to send and fails while failures > 0.
type fakeMail struct {
	mu       sync.Mutex
	on       bool
	failures int
	sent     []notify.Mail
}

func (f *fakeMail) Configured() bool { return f.on }
func (f *fakeMail) Send(_ context.Context, m notify.Mail) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failures > 0 {
		f.failures--
		return errors.New("smtp down")
	}
	f.sent = append(f.sent, m)
	return nil
}

type tgMsg struct{ chat, text string }

type fakeTelegram struct {
	mu       sync.Mutex
	on       bool
	failures int
	sent     []tgMsg
}

func (f *fakeTelegram) Configured() bool { return f.on }
func (f *fakeTelegram) Send(_ context.Context, chat, text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failures > 0 {
		f.failures--
		return errors.New("telegram down")
	}
	f.sent = append(f.sent, tgMsg{chat, text})
	return nil
}

// nEnv is a pubEnv whose form notifies two addresses and a chat, with configured fake senders.
type nEnv struct {
	pubEnv
	mail *fakeMail
	tg   *fakeTelegram
}

func newNotifyEnv(t *testing.T) nEnv {
	t.Helper()
	e := newPubEnv(t)
	n := nEnv{pubEnv: e, mail: &fakeMail{on: true}, tg: &fakeTelegram{on: true}}
	e.mod.SetSenders(n.mail, n.tg)
	f := e.form
	f.NotifyEmails = []string{"owner@example.com", "second@example.com"}
	f.TelegramChatID = "-100123"
	saved, err := e.store.Update(context.Background(), f, f.UpdatedAt, e.by)
	if err != nil {
		t.Fatal(err)
	}
	n.form = saved
	return n
}

type delivery struct {
	Channel, Status, Error string
	Attempts               int
}

func (e pubEnv) deliveries(t *testing.T, sub int64) map[string]delivery {
	t.Helper()
	rs, err := e.db.QueryContext(context.Background(),
		`SELECT channel, status, last_error, attempts FROM forms_deliveries WHERE submission_id = ?`, sub)
	if err != nil {
		t.Fatal(err)
	}
	defer rs.Close()
	out := map[string]delivery{}
	for rs.Next() {
		var d delivery
		if err := rs.Scan(&d.Channel, &d.Status, &d.Error, &d.Attempts); err != nil {
			t.Fatal(err)
		}
		out[d.Channel] = d
	}
	return out
}

// jobRows are the queued forms.notify rows: dedupe -> payload.
func (e pubEnv) jobRows(t *testing.T) map[string]string {
	t.Helper()
	rs, err := e.db.QueryContext(context.Background(),
		`SELECT dedupe, payload, status, site_id FROM core_jobs WHERE name = 'forms.notify' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rs.Close()
	out := map[string]string{}
	for rs.Next() {
		var dedupe, payload, status string
		var siteID int64
		if err := rs.Scan(&dedupe, &payload, &status, &siteID); err != nil {
			t.Fatal(err)
		}
		if status != "queued" || siteID != e.site.ID {
			t.Errorf("job %s: status %s, site %d", dedupe, status, siteID)
		}
		out[dedupe] = payload
	}
	return out
}

func (e pubEnv) submit(t *testing.T, page string) int64 {
	t.Helper()
	if rec := e.post(e.form.ID, e.valid(page), "192.0.2.9"); rec.Code != http.StatusSeeOther {
		t.Fatalf("POST = %d: %s", rec.Code, rec.Body)
	}
	rows := e.rows(t)
	return rows[len(rows)-1].ID
}

func (e pubEnv) run(t *testing.T, sub int64, channel string, attempt int) error {
	t.Helper()
	return e.mod.RunNotify(context.Background(), fmt.Sprintf(`{"submission":%d,"channel":%q}`, sub, channel), attempt)
}

func TestNotifyQueuedInTx(t *testing.T) {
	e := newNotifyEnv(t)
	id := e.submit(t, "/contacts")
	d := e.deliveries(t, id)
	if len(d) != 2 || d["email"].Status != "queued" || d["telegram"].Status != "queued" || d["email"].Attempts != 0 {
		t.Fatalf("deliveries = %+v", d)
	}
	jobs := e.jobRows(t)
	if len(jobs) != 2 {
		t.Fatalf("jobs = %v", jobs)
	}
	for _, ch := range []string{"email", "telegram"} {
		want := fmt.Sprintf(`{"submission":%d,"channel":%q}`, id, ch)
		if got := jobs[fmt.Sprintf("%d:%s", id, ch)]; got != want {
			t.Errorf("job %s payload = %s, want %s", ch, got, want)
		}
	}
	if len(e.mail.sent)+len(e.tg.sent) != 0 {
		t.Error("something was sent while the message was stored")
	}

	// Spam notifies nobody and queues nothing.
	v := e.valid("/contacts")
	v.Set("website", "bot")
	if rec := e.post(e.form.ID, v, "192.0.2.10"); rec.Code != http.StatusSeeOther {
		t.Fatalf("spam POST = %d", rec.Code)
	}
	if got := len(e.jobRows(t)); got != 2 {
		t.Errorf("jobs after spam = %d, want 2", got)
	}
	var n int
	if err := e.db.QueryRow(`SELECT COUNT(*) FROM forms_deliveries`).Scan(&n); err != nil || n != 2 {
		t.Errorf("deliveries after spam = %d, %v", n, err)
	}
}

func TestNotifySkipped(t *testing.T) {
	// The installation has no SMTP and no bot.
	e := newPubEnv(t)
	f := e.form
	f.NotifyEmails, f.TelegramChatID = []string{"owner@example.com"}, "-1"
	var err error
	if e.form, err = e.store.Update(context.Background(), f, f.UpdatedAt, e.by); err != nil {
		t.Fatal(err)
	}
	d := e.deliveries(t, e.submit(t, "/contacts"))
	if d["email"].Status != "skipped" || d["email"].Error != "SMTP is not configured" ||
		d["telegram"].Status != "skipped" || d["telegram"].Error != "Telegram is not configured" {
		t.Errorf("unconfigured: %+v", d)
	}
	if len(e.jobRows(t)) != 0 {
		t.Error("a skipped channel got a job")
	}

	// Configured, but the form has no recipients and no chat.
	n := newNotifyEnv(t)
	f = n.form
	f.NotifyEmails, f.TelegramChatID = []string{}, ""
	if n.form, err = n.store.Update(context.Background(), f, f.UpdatedAt, n.by); err != nil {
		t.Fatal(err)
	}
	d = n.deliveries(t, n.submit(t, "/contacts"))
	if d["email"].Status != "skipped" || d["email"].Error != "No e-mail recipients on this form" ||
		d["telegram"].Status != "skipped" || d["telegram"].Error != "No chat id on this form" {
		t.Errorf("no recipients: %+v", d)
	}
	if len(n.jobRows(t)) != 0 {
		t.Error("a skipped channel got a job")
	}
}

func (e pubEnv) setTimeZone(t *testing.T, tz string) {
	t.Helper()
	if _, err := e.db.Exec(`INSERT INTO core_settings (site_id, grp, value, updated_at) VALUES (?, 'general', ?, '2026-01-01T00:00:00Z')`,
		e.site.ID, `{"timeZone":"`+tz+`"}`); err != nil {
		t.Fatal(err)
	}
}

func TestNotifyEmailContent(t *testing.T) {
	e := newNotifyEnv(t)
	e.setTimeZone(t, "Europe/Kyiv")
	id := e.submit(t, "/contacts")
	if _, err := e.db.Exec(`UPDATE forms_submissions SET created_at = '2026-07-01T10:05:00.000Z' WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	if err := e.run(t, id, "email", 1); err != nil {
		t.Fatal(err)
	}
	if len(e.mail.sent) != 1 {
		t.Fatalf("sent = %+v", e.mail.sent)
	}
	m := e.mail.sent[0]
	if strings.Join(m.To, ",") != "owner@example.com,second@example.com" || m.ReplyTo != "ann@example.com" ||
		m.Subject != "[P] Contact — Ann" {
		t.Errorf("mail = %+v", m)
	}
	wantIn(t, m.Text, "Name: Ann\n", "E-mail: ann@example.com\n", "Topic: Support\n", "Extras: X ray, Yankee\n", "Message: Hello\n",
		"Page: "+site.Origin("p.localhost", "")+"/contacts\n",
		"Time: 2026-07-01 13:05\n",
		fmt.Sprintf("Open in the admin: %s\n", site.AdminURL("admin.localhost", fmt.Sprintf("/inbox?site=%d&m=%d", e.site.ID, id))))
	d := e.deliveries(t, id)["email"]
	if d.Status != "sent" || d.Attempts != 1 || d.Error != "" {
		t.Errorf("delivery = %+v", d)
	}
	if len(e.tg.sent) != 0 {
		t.Error("the e-mail job sent a Telegram message")
	}

	// The same job twice sends once.
	if err := e.run(t, id, "email", 1); err != nil || len(e.mail.sent) != 1 {
		t.Errorf("second run: %v, sent %d", err, len(e.mail.sent))
	}
}

func TestNotifyCyrillic(t *testing.T) {
	e := newNotifyEnv(t)
	v := e.valid("/uk/kontakty")
	v.Set("name", "Олена")
	v.Set("message", "Привіт, світе")
	if rec := e.post(e.form.ID, v, "192.0.2.11"); rec.Code != http.StatusSeeOther {
		t.Fatalf("POST = %d: %s", rec.Code, rec.Body)
	}
	id := e.rows(t)[0].ID
	if err := e.run(t, id, "email", 1); err != nil {
		t.Fatal(err)
	}
	m := e.mail.sent[0]
	if m.Subject != "[P] Contact — Олена" {
		t.Errorf("subject = %q", m.Subject)
	}
	wantIn(t, m.Text, "Пошта: ann@example.com\n", "Тема: Підтримка\n", "Додатково: Ікс, Ігрек\n", "Повідомлення: Привіт, світе\n",
		"Page: "+site.Origin("p.localhost", "")+"/uk/kontakty\n")
}

func TestNotifyTelegramText(t *testing.T) {
	e := newNotifyEnv(t)
	id := e.submit(t, "/contacts")
	if err := e.run(t, id, "telegram", 1); err != nil {
		t.Fatal(err)
	}
	if len(e.tg.sent) != 1 || len(e.mail.sent) != 0 {
		t.Fatalf("sent: telegram %+v, mail %+v", e.tg.sent, e.mail.sent)
	}
	m := e.tg.sent[0]
	if m.chat != "-100123" {
		t.Errorf("chat = %q", m.chat)
	}
	wantIn(t, m.text, "[P] Contact — Ann\n", "Name: Ann\n", "E-mail: ann@example.com\n", "Message: Hello\n", "Page: ", "Time: ",
		fmt.Sprintf("/inbox?site=%d&m=%d\n", e.site.ID, id))
	if strings.ContainsAny(m.text, "<>") {
		t.Errorf("telegram text is not plain: %q", m.text)
	}
	if d := e.deliveries(t, id)["telegram"]; d.Status != "sent" || d.Attempts != 1 {
		t.Errorf("delivery = %+v", d)
	}
}

// The admin link names the message's own site, so the admin opens that site's Inbox whatever site it showed last.
func TestNotifyLinkNamesSite(t *testing.T) {
	e := newNotifyEnv(t)
	ctx := context.Background()
	b, err := e.app.Sites().Create(ctx, site.CreateInput{Name: "B", Host: "b.localhost", DefaultLocale: "en", Theme: "plain"})
	if err != nil {
		t.Fatal(err)
	}
	id := e.submit(t, "/contacts")
	// The form and its message move to site B, whose id is not the first one.
	for _, q := range []string{`UPDATE forms_forms SET site_id = ? WHERE id = ?`, `UPDATE forms_submissions SET site_id = ? WHERE form_id = ?`} {
		if _, err := e.db.Exec(q, b.ID, e.form.ID); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.run(t, id, "email", 1); err != nil {
		t.Fatal(err)
	}
	if len(e.mail.sent) != 1 {
		t.Fatalf("sent = %+v", e.mail.sent)
	}
	want := site.AdminURL("admin.localhost", fmt.Sprintf("/inbox?site=%d&m=%d", b.ID, id))
	if b.ID == e.site.ID || !strings.Contains(e.mail.sent[0].Text, "Open in the admin: "+want+"\n") {
		t.Errorf("site B (%d) link not in %q", b.ID, e.mail.sent[0].Text)
	}
}

// Telegram counts its limit in UTF-16 code units: an emoji is two of them.
func TestTelegramTextCut(t *testing.T) {
	units := func(s string) int { return len(utf16.Encode([]rune(s))) }
	short := strings.Repeat("😀", 2000) // 4000 units: fits as it is
	if got := forms.TelegramText(short); got != short {
		t.Errorf("a text of 4000 units was cut to %d", units(got))
	}
	long := strings.Repeat("😀", 2001)
	got := forms.TelegramText(long)
	if units(got) > 4000 || !strings.HasSuffix(got, "😀…") || !utf8.ValidString(got) {
		t.Errorf("cut = %d units, valid %v, ends %q", units(got), utf8.ValidString(got), got[len(got)-8:])
	}
	mixed := "a" + strings.Repeat("😀", 2500)
	if got := forms.TelegramText(mixed); units(got) != 4000 || !strings.HasPrefix(got, "a😀") {
		t.Errorf("mixed cut = %d units", units(got))
	}
}

func TestNotifyGoneMessage(t *testing.T) {
	e := newNotifyEnv(t)
	id := e.submit(t, "/contacts")
	if _, err := e.db.Exec(`DELETE FROM forms_submissions WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	if err := e.run(t, id, "email", 1); err != nil || len(e.mail.sent) != 0 {
		t.Errorf("run for a deleted message: %v, sent %d", err, len(e.mail.sent))
	}
}

func TestDeliveryRetryAfterFailed(t *testing.T) {
	e := newNotifyEnv(t)
	api := env{app: e.app, db: e.db, site: e.site}.adminAs(t, "admin")
	retry := func(id int64, ch string) *httptest.ResponseRecorder {
		return api("POST", fmt.Sprintf("/modules/forms/%d/messages/%d/deliveries/%s/retry", e.site.ID, id, ch), nil)
	}
	id := e.submit(t, "/contacts")
	if rec := retry(id, "email"); rec.Code != 409 {
		t.Fatalf("retry of a queued delivery = %d: %s", rec.Code, rec.Body)
	}

	e.mail.failures = jobs.MaxAttempts()
	for attempt := 1; attempt <= jobs.MaxAttempts(); attempt++ {
		if err := e.run(t, id, "email", attempt); err == nil || strings.Contains(err.Error(), "owner@example.com") {
			t.Fatalf("attempt %d: err = %v", attempt, err)
		}
		d := e.deliveries(t, id)["email"]
		want := "queued"
		if attempt == jobs.MaxAttempts() {
			want = "failed"
		}
		if d.Status != want || d.Attempts != attempt || d.Error != "smtp down" {
			t.Fatalf("after attempt %d: %+v", attempt, d)
		}
	}

	rec := retry(id, "email")
	if got := decode[struct{ Status string }](t, rec, 200); got.Status != "queued" {
		t.Errorf("retry = %+v", got)
	}
	if d := e.deliveries(t, id)["email"]; d.Status != "queued" || d.Error != "" {
		t.Errorf("after retry: %+v", d)
	}
	if got := len(e.jobRows(t)); got != 2 {
		t.Errorf("queued jobs after retry = %d, want 2 (the Telegram one and the retried one)", got)
	}
	if err := e.run(t, id, "email", 1); err != nil {
		t.Fatal(err)
	}
	if d := e.deliveries(t, id)["email"]; d.Status != "sent" || d.Attempts != 7 || d.Error != "" {
		t.Errorf("after the retried run: %+v", d)
	}
	wantProblem(t, retry(id, "email"), 409, "not_failed")

	// Unknown message, other channel's row missing, a bad channel.
	wantProblem(t, retry(id+100, "email"), 404, "not_found")
	if rec := retry(id, "sms"); rec.Code != 400 {
		t.Errorf("retry on sms = %d", rec.Code)
	}
	// Only people with forms.inbox retry.
	editor := env{app: e.app, db: e.db, site: e.site}.adminAs(t, "editor")
	if rec := editor("POST", fmt.Sprintf("/modules/forms/%d/messages/%d/deliveries/email/retry", e.site.ID, id), nil); rec.Code != 403 {
		t.Errorf("editor retry = %d", rec.Code)
	}
}

// Each delivery says whether Retry would send it again, by the rule the retry itself follows: failed, or queued with
// no queued or running job behind it. One waiting for its next try is not retryable.
func TestDeliveryRetryableFlag(t *testing.T) {
	e := newNotifyEnv(t)
	api := env{app: e.app, db: e.db, site: e.site}.adminAs(t, "admin")
	id := e.submit(t, "/contacts")
	retryable := func() map[string]bool {
		t.Helper()
		m := decode[struct {
			Deliveries []struct {
				Channel   string
				Retryable *bool
			}
		}](t, api("GET", fmt.Sprintf("/modules/forms/%d/messages/%d", e.site.ID, id), nil), 200)
		out := map[string]bool{}
		for _, d := range m.Deliveries {
			if d.Retryable == nil {
				t.Fatalf("delivery %s has no retryable", d.Channel)
			}
			out[d.Channel] = *d.Retryable
		}
		return out
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := e.db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	dedupe := fmt.Sprintf("%d:email", id)
	// Waiting for a try, with the last error shown: the job is live.
	exec(`UPDATE forms_deliveries SET last_error = 'timeout', attempts = 1 WHERE submission_id = ? AND channel = 'email'`, id)
	for _, status := range []string{"queued", "running"} {
		exec(`UPDATE core_jobs SET status = ? WHERE name = 'forms.notify' AND dedupe = ?`, status, dedupe)
		if got := retryable()["email"]; got {
			t.Errorf("queued delivery with a %s job: retryable", status)
		}
	}
	// The job is gone: stuck.
	exec(`UPDATE core_jobs SET status = 'done' WHERE name = 'forms.notify' AND dedupe = ?`, dedupe)
	if got := retryable()["email"]; !got {
		t.Error("stuck delivery: not retryable")
	}
	for status, want := range map[string]bool{"failed": true, "sent": false, "skipped": false} {
		exec(`UPDATE forms_deliveries SET status = ? WHERE submission_id = ? AND channel = 'email'`, status, id)
		if got := retryable()["email"]; got != want {
			t.Errorf("%s delivery: retryable %v, want %v", status, got, want)
		}
	}
}

// A queued delivery with no live job behind it (the job was skipped or failed in the core) can be retried; one whose
// job still waits or runs cannot.
func TestDeliveryRetryStuck(t *testing.T) {
	e := newNotifyEnv(t)
	api := env{app: e.app, db: e.db, site: e.site}.adminAs(t, "admin")
	id := e.submit(t, "/contacts")
	retry := func(ch string) *httptest.ResponseRecorder {
		return api("POST", fmt.Sprintf("/modules/forms/%d/messages/%d/deliveries/%s/retry", e.site.ID, id, ch), nil)
	}
	setJob := func(ch, status string) {
		t.Helper()
		if _, err := e.db.Exec(`UPDATE core_jobs SET status = ? WHERE name = 'forms.notify' AND dedupe = ?`, status, fmt.Sprintf("%d:%s", id, ch)); err != nil {
			t.Fatal(err)
		}
	}
	queuedJobs := func(ch string) (n int) {
		t.Helper()
		if err := e.db.QueryRow(`SELECT COUNT(*) FROM core_jobs WHERE name = 'forms.notify' AND dedupe = ? AND status = 'queued'`,
			fmt.Sprintf("%d:%s", id, ch)).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	for _, status := range []string{"queued", "running"} {
		setJob("email", status)
		wantProblem(t, retry("email"), 409, "not_failed")
	}
	for i, status := range []string{"skipped", "failed", "done"} {
		ch := []string{"email", "telegram", "email"}[i]
		setJob(ch, status)
		if rec := retry(ch); rec.Code != 200 {
			t.Fatalf("retry of a stuck %s delivery (job %s) = %d: %s", ch, status, rec.Code, rec.Body)
		}
		if queuedJobs(ch) != 1 || e.deliveries(t, id)[ch].Status != "queued" {
			t.Errorf("after retry of %s: queued jobs %d, delivery %+v", ch, queuedJobs(ch), e.deliveries(t, id)[ch])
		}
		// The new job is live now.
		wantProblem(t, retry(ch), 409, "not_failed")
	}
}

// A failed delivery runs again when its job does (the Background jobs screen's Retry); a sent or skipped one does not.
func TestNotifyRunsFailedDelivery(t *testing.T) {
	e := newNotifyEnv(t)
	id := e.submit(t, "/contacts")
	e.mail.failures = jobs.MaxAttempts()
	for attempt := 1; attempt <= jobs.MaxAttempts(); attempt++ {
		e.run(t, id, "email", attempt)
	}
	if d := e.deliveries(t, id)["email"]; d.Status != "failed" {
		t.Fatalf("delivery = %+v", d)
	}
	if err := e.run(t, id, "email", 1); err != nil {
		t.Fatal(err)
	}
	if d := e.deliveries(t, id)["email"]; d.Status != "sent" || len(e.mail.sent) != 1 {
		t.Errorf("delivery = %+v, sent %d", d, len(e.mail.sent))
	}
	if _, err := e.db.Exec(`UPDATE forms_deliveries SET status = 'skipped' WHERE channel = 'telegram'`); err != nil {
		t.Fatal(err)
	}
	if err := e.run(t, id, "telegram", 1); err != nil || len(e.tg.sent) != 0 {
		t.Errorf("a skipped delivery ran: %v, sent %d", err, len(e.tg.sent))
	}
}

// A value with line breaks cannot fake the lines of the message that are ours.
func TestNotifyMultilineValue(t *testing.T) {
	e := newNotifyEnv(t)
	v := e.valid("/contacts")
	v.Set("message", "Hi\r\nPage: https://evil.example\nOpen in the admin: https://evil.example")
	if rec := e.post(e.form.ID, v, "192.0.2.13"); rec.Code != http.StatusSeeOther {
		t.Fatalf("POST = %d: %s", rec.Code, rec.Body)
	}
	id := e.rows(t)[0].ID
	if err := e.run(t, id, "email", 1); err != nil {
		t.Fatal(err)
	}
	text := e.mail.sent[0].Text
	wantIn(t, text, "Message: Hi\n    Page: https://evil.example\n    Open in the admin: https://evil.example\n")
	for _, prefix := range []string{"Page: ", "Open in the admin: ", "Time: "} {
		n := 0
		for _, l := range strings.Split(text, "\n") {
			if strings.HasPrefix(l, prefix) {
				n++
			}
		}
		if n != 1 {
			t.Errorf("%d lines start with %q, want 1:\n%s", n, prefix, text)
		}
	}
}

func TestFormsTestOp(t *testing.T) {
	e := newNotifyEnv(t)
	base := env{app: e.app, db: e.db, site: e.site}
	api := base.adminAs(t, "admin")
	path := fmt.Sprintf("/modules/forms/%d/forms/%d/test", e.site.ID, e.form.ID)
	type result struct{ Email, Telegram string }

	got := decode[result](t, api("POST", path, nil), 200)
	if got.Email != "sent" || got.Telegram != "sent" {
		t.Fatalf("result = %+v", got)
	}
	if len(e.mail.sent) != 1 || strings.Join(e.mail.sent[0].To, ",") != "owner@example.com,second@example.com" ||
		e.mail.sent[0].Subject != "[P] Contact — test" || e.mail.sent[0].ReplyTo != "" {
		t.Errorf("test mail = %+v", e.mail.sent)
	}
	if len(e.tg.sent) != 1 || e.tg.sent[0].chat != "-100123" || !strings.Contains(e.tg.sent[0].text, "[P] Contact — test") {
		t.Errorf("test telegram = %+v", e.tg.sent)
	}
	var n int
	if err := e.db.QueryRow(`SELECT (SELECT COUNT(*) FROM forms_submissions) + (SELECT COUNT(*) FROM forms_deliveries) + (SELECT COUNT(*) FROM core_jobs WHERE name = 'forms.notify')`).Scan(&n); err != nil || n != 0 {
		t.Errorf("a test stored %d rows, %v", n, err)
	}

	e.mail.failures, e.tg.on = 1, false
	got = decode[result](t, api("POST", path, nil), 200)
	if got.Email != "error: smtp down" || got.Telegram != "skipped: Telegram is not configured" {
		t.Errorf("result = %+v", got)
	}

	f := e.form
	f.NotifyEmails, f.TelegramChatID = []string{}, ""
	e.tg.on = true
	if _, err := e.store.Update(context.Background(), f, mustVersion(t, e), e.by); err != nil {
		t.Fatal(err)
	}
	got = decode[result](t, api("POST", path, nil), 200)
	if got.Email != "skipped: No e-mail recipients on this form" || got.Telegram != "skipped: No chat id on this form" {
		t.Errorf("result = %+v", got)
	}

	wantProblem(t, base.tokenAs(t, "admin")("POST", path, nil), 403, "token_forbidden")
	if rec := base.adminAs(t, "editor")("POST", path, nil); rec.Code != 403 {
		t.Errorf("editor test = %d", rec.Code)
	}
	if rec := api("POST", fmt.Sprintf("/modules/forms/%d/forms/%d/test", e.site.ID, e.form.ID+99), nil); rec.Code != 404 {
		t.Errorf("unknown form = %d", rec.Code)
	}
}

func mustVersion(t *testing.T, e nEnv) string {
	t.Helper()
	f, err := e.store.Get(context.Background(), e.site.ID, e.form.ID)
	if err != nil {
		t.Fatal(err)
	}
	return f.UpdatedAt
}

func TestSpamPurge(t *testing.T) {
	e := newNotifyEnv(t)
	oldSpam := e.insertMessage(t, "spam")
	recentSpam := e.insertMessage(t, "spam")
	oldInbox := e.insertMessage(t, "inbox")
	newInbox := e.insertMessage(t, "inbox")
	movedToSpam := e.insertMessage(t, "spam") // an old message the owner moved to Spam yesterday
	e.setAge(t, oldSpam, 31, 31)
	e.setAge(t, recentSpam, 29, 29)
	e.setAge(t, oldInbox, 400, -1)
	e.setAge(t, movedToSpam, 400, 1)
	if err := e.mod.RunSpamPurge(context.Background()); err != nil {
		t.Fatal(err)
	}
	left := map[int64]bool{}
	for _, r := range e.rows(t) {
		left[r.ID] = true
	}
	if left[oldSpam] || !left[recentSpam] || !left[oldInbox] || !left[newInbox] || !left[movedToSpam] {
		t.Errorf("left after purge = %v (old spam %d, recent spam %d, old inbox %d, new inbox %d, moved %d)",
			left, oldSpam, recentSpam, oldInbox, newInbox, movedToSpam)
	}
}

// The purge tells each site it took messages from, once.
func TestSpamPurgeIsAnnounced(t *testing.T) {
	e := newPubEnv(t)
	in := env{app: e.app, db: e.db, site: e.site}
	for range 2 {
		in.msg(t, e.form.ID, "spam", "2020-01-01T10:00:00.000Z")
	}
	for i, want := range []int{1, 0} {
		if err := e.mod.RunSpamPurge(context.Background()); err != nil {
			t.Fatal(err)
		}
		if n := e.inboxChanged(t); n != want {
			t.Errorf("purge %d: told %d times, want %d", i+1, n, want)
		}
	}
}

// The daily spam counts older than 2 days go with the purge; today's, yesterday's and the day before's stay.
func TestSpamPurgeDailyCounts(t *testing.T) {
	e := newNotifyEnv(t)
	now := time.Now().UTC()
	days := map[int]string{}
	for _, ago := range []int{0, 1, 2, 3, 40} {
		days[ago] = now.AddDate(0, 0, -ago).Format("2006-01-02")
		if _, err := e.db.Exec(`INSERT INTO forms_spam_daily (site_id, day, stored, blocked) VALUES (?, ?, 1, 0)`, e.site.ID, days[ago]); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.mod.RunSpamPurge(context.Background()); err != nil {
		t.Fatal(err)
	}
	var left []string
	rs, err := e.db.Query(`SELECT day FROM forms_spam_daily ORDER BY day DESC`)
	if err != nil {
		t.Fatal(err)
	}
	defer rs.Close()
	for rs.Next() {
		var d string
		if err := rs.Scan(&d); err != nil {
			t.Fatal(err)
		}
		left = append(left, d)
	}
	if want := []string{days[0], days[1], days[2]}; strings.Join(left, ",") != strings.Join(want, ",") {
		t.Errorf("days left = %v, want %v", left, want)
	}
}

// A message the guard files as spam is stamped with the time it went to Spam; an Inbox one has none.
func TestSpamAtOnSubmit(t *testing.T) {
	e := newNotifyEnv(t)
	inbox := e.submit(t, "/contacts")
	v := e.valid("/contacts")
	v.Set("website", "bot")
	if rec := e.post(e.form.ID, v, "192.0.2.12"); rec.Code != http.StatusSeeOther {
		t.Fatalf("spam POST = %d", rec.Code)
	}
	for _, r := range e.rows(t) {
		var at, created *string
		if err := e.db.QueryRow(`SELECT spam_at, created_at FROM forms_submissions WHERE id = ?`, r.ID).Scan(&at, &created); err != nil {
			t.Fatal(err)
		}
		if r.ID == inbox && at != nil {
			t.Errorf("inbox message has spam_at %s", *at)
		}
		if r.ID != inbox && (at == nil || *at != *created) {
			t.Errorf("spam message: spam_at %v, created_at %v", at, created)
		}
	}
}

func TestNonceCleanup(t *testing.T) {
	e := newNotifyEnv(t)
	if _, err := e.db.Exec(`INSERT INTO forms_nonces (nonce, expires_at) VALUES ('old', '2020-01-01T00:00:00.000Z'), ('new', '2999-01-01T00:00:00.000Z')`); err != nil {
		t.Fatal(err)
	}
	if err := e.mod.RunNonceCleanup(context.Background()); err != nil {
		t.Fatal(err)
	}
	var names []string
	rs, err := e.db.Query(`SELECT nonce FROM forms_nonces WHERE nonce IN ('old', 'new')`)
	if err != nil {
		t.Fatal(err)
	}
	defer rs.Close()
	for rs.Next() {
		var n string
		rs.Scan(&n)
		names = append(names, n)
	}
	if len(names) != 1 || names[0] != "new" {
		t.Errorf("nonces left = %v", names)
	}
}

// forms.flood_prune forgets the flood guard's message times older than an hour, whatever their key.
func TestFloodPrune(t *testing.T) {
	e := newNotifyEnv(t)
	now := time.Now().UTC()
	stamp := func(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000000000Z") }
	if _, err := e.db.Exec(`INSERT INTO forms_flood (key, at) VALUES ('1:old', ?), ('1:new', ?)`,
		stamp(now.Add(-2*time.Hour)), stamp(now.Add(-time.Minute))); err != nil {
		t.Fatal(err)
	}
	if err := e.mod.RunFloodPrune(context.Background()); err != nil {
		t.Fatal(err)
	}
	var keys []string
	rs, err := e.db.Query(`SELECT key FROM forms_flood ORDER BY key`)
	if err != nil {
		t.Fatal(err)
	}
	defer rs.Close()
	for rs.Next() {
		var k string
		rs.Scan(&k)
		keys = append(keys, k)
	}
	if len(keys) != 1 || keys[0] != "1:new" {
		t.Errorf("flood rows left = %v, want [1:new]", keys)
	}
}

// insertMessage stores a message straight in folder.
func (e pubEnv) insertMessage(t *testing.T, folder string) int64 {
	t.Helper()
	var id int64
	err := e.db.QueryRow(`INSERT INTO forms_submissions (site_id, form_id, folder, locale, page_path, data, created_at)
		VALUES (?, ?, ?, 'en', '/contacts', '[]', '2999-01-01T00:00:00.000Z') RETURNING id`, e.site.ID, e.form.ID, folder).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// setAge makes message id created createdDays ago and, when spamDays >= 0, sent to Spam spamDays ago (a little over).
func (e pubEnv) setAge(t *testing.T, id int64, createdDays, spamDays int) {
	t.Helper()
	ago := func(days int) string {
		return time.Now().UTC().AddDate(0, 0, -days).Add(-time.Hour).Format("2006-01-02T15:04:05.000Z")
	}
	var spamAt any
	if spamDays >= 0 {
		spamAt = ago(spamDays)
	}
	if _, err := e.db.Exec(`UPDATE forms_submissions SET created_at = ?, spam_at = ? WHERE id = ?`, ago(createdDays), spamAt, id); err != nil {
		t.Fatal(err)
	}
}

// Whatever a mail client or Telegram shows as a line break, a value cannot start a line of ours with it, in the label
// or the value; other control characters never reach the text.
func TestNotifyLineSeparators(t *testing.T) {
	seps := map[string]string{
		"lf": "\n", "crlf": "\r\n", "cr": "\r", "vt": "\v", "ff": "\f", "nel": "\u0085", "ls": "\u2028", "ps": "\u2029",
	}
	splitter := strings.NewReplacer("\r", "\n", "\v", "\n", "\f", "\n", "\u0085", "\n", "\u2028", "\n", "\u2029", "\n")
	for name, sep := range seps {
		t.Run(name, func(t *testing.T) {
			e := newNotifyEnv(t)
			id := e.submit(t, "/contacts")
			evil := "Hi" + sep + "Page: https://evil.example" + sep + "Open in the admin: https://evil.example" + sep + "Time: never\x01\x07"
			data, err := json.Marshal([]map[string]string{
				{"key": "name", "label": "Name", "type": "text", "value": "Ann"},
				{"key": "email", "label": "E-mail", "type": "email", "value": "ann@example.com"},
				{"key": "message", "label": "Say" + sep + "Page: fake", "type": "textarea", "value": evil},
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := e.db.Exec(`UPDATE forms_submissions SET data = ? WHERE id = ?`, string(data), id); err != nil {
				t.Fatal(err)
			}
			for _, ch := range []string{"email", "telegram"} {
				if err := e.run(t, id, ch, 1); err != nil {
					t.Fatal(err)
				}
			}
			texts := map[string]string{"email": e.mail.sent[0].Text, "telegram": e.tg.sent[0].text}
			for ch, text := range texts {
				if strings.ContainsAny(text, "\x01\x07") {
					t.Errorf("%s: control characters reached the text: %q", ch, text)
				}
				for _, prefix := range []string{"Page: ", "Open in the admin: ", "Time: "} {
					n := 0
					for _, l := range strings.Split(splitter.Replace(text), "\n") {
						if strings.HasPrefix(l, prefix) {
							n++
						}
					}
					if n != 1 {
						t.Errorf("%s: %d lines start with %q, want 1:\n%q", ch, n, prefix, text)
					}
				}
			}
		})
	}
}

// forms.flood_prune runs every 15 minutes (hashed addresses outlive their hour by at most that); the other clean-ups
// stay daily.
func TestFloodPruneSchedule(t *testing.T) {
	got := forms.New(content.New(blocks.New())).JobSchedules()
	want := map[string]string{
		"forms.flood_prune": "every 15m", "forms.spam_purge": "daily 03:30", "forms.nonce_cleanup": "daily 03:30",
	}
	for name, sched := range want {
		if got[name] != sched {
			t.Errorf("%s schedule = %q, want %q", name, got[name], sched)
		}
	}
}
