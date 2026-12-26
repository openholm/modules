package forms

import (
	"context"
	"fmt"
	"slices"

	"openholm.com/core/jobs"
	"openholm.com/core/module"
)

// spamDays is how long a message stays in the Spam folder.
const spamDays = 30

// defineJobs adds the module's jobs: the notifications (queued with each Inbox message), two daily clean-ups and the
// flood counts' prune every 15 minutes.
// Their labels on the Background jobs screen are the forms.job.* strings.
func (m *Module) defineJobs(r module.Registrar) {
	r.Job(jobs.Def{Name: jobNotify, Run: m.notifyJob})
	r.Job(jobs.Def{Name: "forms.spam_purge", Schedule: "daily 03:30", Run: m.spamPurge})
	r.Job(jobs.Def{Name: "forms.nonce_cleanup", Schedule: "daily 03:30", Run: m.nonceCleanup})
	r.Job(jobs.Def{Name: "forms.flood_prune", Schedule: "every 15m", Run: m.floodPrune})
}

// spamPurge deletes the messages that went to the Spam folder more than 30 days ago (spam_at); the Inbox and the
// Archive are never touched.
// It also forgets the daily spam counts older than 2 days: only today's is ever read.
func (m *Module) spamPurge(ctx context.Context, _ jobs.Job) error {
	now := m.now()
	var sites []int64
	if err := m.db.NewRaw(`DELETE FROM forms_submissions WHERE folder = 'spam' AND spam_at < ? RETURNING site_id`,
		stamp(now.AddDate(0, 0, -spamDays))).Scan(ctx, &sites); err != nil {
		return fmt.Errorf("forms: purge spam: %w", err)
	}
	slices.Sort(sites)
	for _, id := range slices.Compact(sites) {
		m.inboxChanged(ctx, id)
	}
	if _, err := m.db.ExecContext(ctx, `DELETE FROM forms_spam_daily WHERE day < ?`,
		now.UTC().AddDate(0, 0, -2).Format("2006-01-02")); err != nil {
		return fmt.Errorf("forms: purge spam counts: %w", err)
	}
	return nil
}

// nonceCleanup forgets the form tokens that have expired.
func (m *Module) nonceCleanup(ctx context.Context, _ jobs.Job) error {
	if _, err := m.db.ExecContext(ctx, `DELETE FROM forms_nonces WHERE expires_at < ?`, stamp(m.now())); err != nil {
		return fmt.Errorf("forms: clean nonces: %w", err)
	}
	return nil
}

// floodPrune forgets the flood guard's message times older than its window (forms_flood): they count for nothing, and
// a later message drops them too, but only when one comes. The keys are hashes of addresses; run every 15 minutes, no
// row outlives its window by more than that, nor sits in the daily backups.
func (m *Module) floodPrune(ctx context.Context, _ jobs.Job) error {
	old := m.now().Add(-floodWindow).UTC().Format(floodStamp)
	if _, err := m.db.ExecContext(ctx, `DELETE FROM forms_flood WHERE at < ?`, old); err != nil {
		return fmt.Errorf("forms: prune flood counts: %w", err)
	}
	return nil
}
