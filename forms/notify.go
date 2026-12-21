package forms

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/uptrace/bun"

	"openholm.com/core/jobs"
	"openholm.com/core/notify"
	"openholm.com/core/site"
	"openholm.com/core/theme"
)

// Notification channels and delivery statuses.
const (
	ChannelEmail    = "email"
	ChannelTelegram = "telegram"

	StatusQueued  = "queued"
	StatusSent    = "sent"
	StatusFailed  = "failed"
	StatusSkipped = "skipped"
)

const (
	jobNotify = "forms.notify"
	// maxErrorLen caps a delivery's last_error.
	maxErrorLen = 200
	// sendTimeout is how long a test send waits for one channel.
	sendTimeout = 15 * time.Second
	// telegramMax keeps a message under Telegram's limit of 4096 UTF-16 code units.
	telegramMax = 4000
	// timeLayout is the time shown in a notification, in the site's time zone.
	timeLayout = "YYYY-MM-DD HH:mm"
)

// Reasons a channel is skipped.
const (
	reasonNoSMTP      = "SMTP is not configured"
	reasonNoRecipient = "No e-mail recipients on this form"
	reasonNoBot       = "Telegram is not configured"
	reasonNoChat      = "No chat id on this form"
)

// notifyPayload is the payload of a forms.notify job: ids only, never a field value.
type notifyPayload struct {
	Submission int64  `json:"submission"`
	Channel    string `json:"channel"`
}

func dedupeKey(submission int64, channel string) string {
	return strconv.FormatInt(submission, 10) + ":" + channel
}

// mailer and telegram are the installation's senders (a test replaces them).
func (m *Module) mailer() notify.Mailer {
	if m.mail != nil {
		return m.mail
	}
	return m.r.Mailer()
}

func (m *Module) telegram() notify.Telegram {
	if m.tg != nil {
		return m.tg
	}
	return m.r.Telegram()
}

// skipReason says why a channel of form f gets no message; "" when it does.
func (m *Module) skipReason(f Form, channel string) string {
	switch channel {
	case ChannelEmail:
		switch {
		case !m.mailer().Configured():
			return reasonNoSMTP
		case len(f.NotifyEmails) == 0:
			return reasonNoRecipient
		}
	case ChannelTelegram:
		switch {
		case !m.telegram().Configured():
			return reasonNoBot
		case f.TelegramChatID == "":
			return reasonNoChat
		}
	}
	return ""
}

// notifyInTx queues the notifications of an Inbox message in the transaction that stores it: one delivery row per
// channel, and a forms.notify job for each channel that can send. Nothing is sent here.
func (m *Module) notifyInTx(ctx context.Context, tx bun.Tx, f Form, id int64) error {
	now := stamp(m.now())
	for _, ch := range []string{ChannelEmail, ChannelTelegram} {
		status, reason := StatusQueued, ""
		if r := m.skipReason(f, ch); r != "" {
			status, reason = StatusSkipped, r
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO forms_deliveries (submission_id, channel, status, attempts, last_error, updated_at) VALUES (?, ?, ?, 0, ?, ?)`,
			id, ch, status, reason, now); err != nil {
			return err
		}
		if status != StatusQueued {
			continue
		}
		if err := m.r.Enqueue(ctx, tx, jobNotify, f.SiteID, notifyPayload{Submission: id, Channel: ch}, dedupeKey(id, ch)); err != nil {
			return err
		}
	}
	return nil
}

// stored is a message as the notification needs it.
type stored struct {
	ID        int64
	SiteID    int64
	FormID    int64
	PagePath  string
	CreatedAt time.Time
	Data      []Value
}

// loadStored reads message id; sql.ErrNoRows when it is gone.
func (m *Module) loadStored(ctx context.Context, id int64) (stored, error) {
	var s stored
	var data, at string
	err := m.db.QueryRowContext(ctx,
		`SELECT id, site_id, form_id, page_path, data, created_at FROM forms_submissions WHERE id = ?`, id).
		Scan(&s.ID, &s.SiteID, &s.FormID, &s.PagePath, &data, &at)
	if err != nil {
		return stored{}, err
	}
	if err := json.Unmarshal([]byte(data), &s.Data); err != nil {
		return stored{}, fmt.Errorf("forms: message %d: %w", id, err)
	}
	if s.CreatedAt, err = time.Parse(stampLayout, at); err != nil {
		return stored{}, fmt.Errorf("forms: message %d: %w", id, err)
	}
	return s, nil
}

// notification is what one message sends: the same text on every channel.
type notification struct {
	Subject string
	ReplyTo string
	Text    string
}

// sender is who sent the message: the first short text value, else the e-mail address, else "Someone".
func sender(data []Value) string {
	for _, t := range []string{TypeText, TypeEmail} {
		for _, v := range data {
			if v.Type == t && strings.TrimSpace(v.Value) != "" {
				return oneLine(v.Value, 80)
			}
		}
	}
	return "Someone"
}

// lineBreaks are the characters a mail client or Telegram may show as a line break, besides "\n".
var lineBreaks = strings.NewReplacer("\r\n", "\n", "\r", "\n", "\v", "\n", "\f", "\n", "\u0085", "\n", "\u2028", "\n", "\u2029", "\n")

// cleanText makes every line break of s a "\n" and drops the other control characters (a tab stays).
func cleanText(s string) string {
	return strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && unicode.IsControl(r) {
			return -1
		}
		return r
	}, lineBreaks.Replace(s))
}

// oneLine joins the words of s with single spaces and cuts it to n characters.
func oneLine(s string, n int) string {
	s = strings.Join(strings.Fields(cleanText(s)), " ")
	if utf8.RuneCountInString(s) > n {
		s = string([]rune(s)[:n-1]) + "…"
	}
	return s
}

// firstEmail is the value of the first e-mail field that has one: the address a reply goes to.
func firstEmail(data []Value) string {
	for _, v := range data {
		if v.Type == TypeEmail && strings.TrimSpace(v.Value) != "" {
			return strings.TrimSpace(v.Value)
		}
	}
	return ""
}

// siteTime is t as "YYYY-MM-DD HH:mm" in the time zone of the site's settings (UTC when unset).
func (m *Module) siteTime(ctx context.Context, siteID int64, t time.Time) string {
	tz, _ := m.r.Setting(ctx, siteID, "general.timeZone").(string)
	return theme.FormatDate(t, timeLayout, theme.Location(tz))
}

// build writes the notification of message s of form f on site st.
func (m *Module) build(ctx context.Context, st site.Site, f Form, s stored) notification {
	var b strings.Builder
	for _, v := range s.Data {
		// Lines after the first are indented, so a value cannot pass for a "Page:" or a link line of ours.
		line := cleanText(v.Label) + ": " + cleanText(v.Value)
		b.WriteString(strings.TrimRight(strings.ReplaceAll(line, "\n", "\n    "), " "))
		b.WriteString("\n")
	}
	b.WriteString("\nPage: " + site.Origin(cmp.Or(st.PrimaryHost, st.Host), "") + s.PagePath + "\n")
	b.WriteString("Time: " + m.siteTime(ctx, st.ID, s.CreatedAt) + "\n")
	// The site goes with the link: the admin opens the Inbox of the site it last showed otherwise.
	if u := m.r.AdminURL(fmt.Sprintf("/inbox?site=%d&m=%d", st.ID, s.ID)); u != "" {
		b.WriteString("Open in the admin: " + u + "\n")
	}
	return notification{
		Subject: fmt.Sprintf("[%s] %s — %s", st.Name, f.Name, sender(s.Data)),
		ReplyTo: firstEmail(s.Data),
		Text:    b.String(),
	}
}

// send delivers n on channel to the recipients of form f.
func (m *Module) send(ctx context.Context, f Form, channel string, n notification) error {
	switch channel {
	case ChannelEmail:
		return m.mailer().Send(ctx, notify.Mail{To: f.NotifyEmails, ReplyTo: n.ReplyTo, Subject: n.Subject, Text: n.Text})
	case ChannelTelegram:
		return m.telegram().Send(ctx, f.TelegramChatID, telegramText(n.Subject+"\n\n"+n.Text))
	}
	return fmt.Errorf("forms: unknown channel %q", channel)
}

// telegramText is text cut to telegramMax UTF-16 code units, the unit of Telegram's limit (an emoji counts two).
func telegramText(text string) string {
	if len(utf16.Encode([]rune(text))) <= telegramMax {
		return text
	}
	n := 0
	for i, r := range text {
		w := utf16.RuneLen(r)
		if n+w > telegramMax-1 { // room for the "…"
			return text[:i] + "…"
		}
		n += w
	}
	return text
}

// shortError is err on one line, at most maxErrorLen characters, safe to keep and show.
func shortError(err error) string { return oneLine(err.Error(), maxErrorLen) }

// notifyJob is the forms.notify job: it sends one channel of one message and records the attempt on the delivery.
// A message that is gone, or a delivery that is sent or skipped, ends the job quietly; a failed delivery runs again (the
// Background jobs screen's Retry).
func (m *Module) notifyJob(ctx context.Context, j jobs.Job) error {
	var p notifyPayload
	if err := json.Unmarshal(j.Payload, &p); err != nil || (p.Channel != ChannelEmail && p.Channel != ChannelTelegram) {
		return nil // nothing a retry could fix
	}
	var status string
	err := m.db.QueryRowContext(ctx, `SELECT status FROM forms_deliveries WHERE submission_id = ? AND channel = ?`,
		p.Submission, p.Channel).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && status != StatusQueued && status != StatusFailed) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("forms: read delivery: %w", err)
	}
	s, err := m.loadStored(ctx, p.Submission)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	f, err := m.store.Get(ctx, s.SiteID, s.FormID)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	st, err := m.r.Sites().ByID(ctx, s.SiteID)
	if err != nil {
		return fmt.Errorf("forms: read site: %w", err)
	}
	if reason := m.skipReason(f, p.Channel); reason != "" && reason != reasonNoSMTP && reason != reasonNoBot {
		// The recipients were removed since the message came in.
		return m.setDelivery(ctx, p, StatusSkipped, reason, false)
	}
	sendErr := m.send(ctx, f, p.Channel, m.build(ctx, st, f, s))
	if sendErr == nil {
		return m.setDelivery(ctx, p, StatusSent, "", true)
	}
	next := StatusQueued
	if j.Attempt >= jobs.MaxAttempts() {
		next = StatusFailed
	}
	if err := m.setDelivery(ctx, p, next, shortError(sendErr), true); err != nil {
		return err
	}
	return fmt.Errorf("forms: send %s: %s", p.Channel, shortError(sendErr))
}

// setDelivery records an outcome on a delivery; counted adds an attempt.
func (m *Module) setDelivery(ctx context.Context, p notifyPayload, status, lastError string, counted bool) error {
	n := 0
	if counted {
		n = 1
	}
	_, err := m.db.ExecContext(ctx,
		`UPDATE forms_deliveries SET status = ?, last_error = ?, attempts = attempts + ?, updated_at = ?
		 WHERE submission_id = ? AND channel = ?`,
		status, lastError, n, stamp(m.now()), p.Submission, p.Channel)
	if err != nil {
		return fmt.Errorf("forms: write delivery: %w", err)
	}
	return nil
}

// retryDelivery sends delivery channel of message id of site siteID again. found is false when the message or the
// channel is unknown; retried is false when the delivery is neither failed nor stuck (queued with no queued or
// running forms.notify job behind it: the server died on the last run, or the module was off when the job came up).
func (m *Module) retryDelivery(ctx context.Context, siteID, id int64, channel string) (found, retried bool, err error) {
	err = m.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var status string
		err := tx.QueryRowContext(ctx,
			`SELECT d.status FROM forms_deliveries d JOIN forms_submissions s ON s.id = d.submission_id
			 WHERE s.site_id = ? AND d.submission_id = ? AND d.channel = ?`, siteID, id, channel).Scan(&status)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		found = true
		if ok, err := retryable(ctx, tx, status, id, channel); err != nil || !ok {
			return err
		}
		retried = true
		if _, err := tx.ExecContext(ctx,
			`UPDATE forms_deliveries SET status = 'queued', last_error = '', updated_at = ? WHERE submission_id = ? AND channel = ?`,
			stamp(m.now()), id, channel); err != nil {
			return err
		}
		return m.r.Enqueue(ctx, tx, jobNotify, siteID, notifyPayload{Submission: id, Channel: channel}, dedupeKey(id, channel))
	})
	return found, retried, err
}

// retryable tells whether delivery channel of message id, in status, would be sent again by a Retry: a failed one, or
// a queued one with no queued or running forms.notify job behind it (stuck). One waiting for its next try is not.
func retryable(ctx context.Context, q bun.IDB, status string, id int64, channel string) (bool, error) {
	switch status {
	case StatusFailed:
		return true, nil
	case StatusQueued:
		var live int
		if err := q.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM core_jobs WHERE name = ? AND dedupe = ? AND status IN ('queued', 'running')`,
			jobNotify, dedupeKey(id, channel)).Scan(&live); err != nil {
			return false, err
		}
		return live == 0, nil
	}
	return false, nil
}

// testSend is the outcome of a test send on one channel: "sent", "skipped: <reason>" or "error: <short error>".
func (m *Module) testSend(ctx context.Context, f Form, channel string, n notification) string {
	if r := m.skipReason(f, channel); r != "" {
		return "skipped: " + r
	}
	ctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	if err := m.send(ctx, f, channel, n); err != nil {
		return "error: " + shortError(err)
	}
	return "sent"
}

// testNotification is the message "Send a test" delivers: no field values, nothing stored.
func (m *Module) testNotification(ctx context.Context, st site.Site, f Form) notification {
	var b strings.Builder
	b.WriteString("This is a test from the form editor. Nobody sent it.\n\n")
	b.WriteString("A real message lists each field here as \"Label: value\", then the page, the time and a link to the message in the admin.\n\n")
	b.WriteString("Time: " + m.siteTime(ctx, st.ID, m.now()) + "\n")
	return notification{Subject: fmt.Sprintf("[%s] %s — test", st.Name, f.Name), Text: b.String()}
}
