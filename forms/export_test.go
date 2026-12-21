package forms

import (
	"context"

	"openholm.com/core/jobs"
	"openholm.com/core/module"
	"openholm.com/core/notify"
)

// jobsCapture is a Registrar that only collects the jobs it is given.
type jobsCapture struct {
	module.Registrar
	defs []jobs.Def
}

func (c *jobsCapture) Job(d jobs.Def) { c.defs = append(c.defs, d) }

// JobSchedules are the schedules of the module's jobs by name.
func (m *Module) JobSchedules() map[string]string {
	c := &jobsCapture{}
	m.defineJobs(c)
	out := map[string]string{}
	for _, d := range c.defs {
		out[d.Name] = d.Schedule
	}
	return out
}

// SetSenders replaces the installation's mailer and Telegram sender for a test.
func (m *Module) SetSenders(mail notify.Mailer, tg notify.Telegram) { m.mail, m.tg = mail, tg }

// RunNotify runs a forms.notify job as its attempt-th run.
func (m *Module) RunNotify(ctx context.Context, payload string, attempt int) error {
	return m.notifyJob(ctx, jobs.Job{Name: jobNotify, Payload: []byte(payload), Attempt: attempt})
}

// RunSpamPurge and RunNonceCleanup run the daily jobs.
func (m *Module) RunSpamPurge(ctx context.Context) error { return m.spamPurge(ctx, jobs.Job{}) }

func (m *Module) RunNonceCleanup(ctx context.Context) error { return m.nonceCleanup(ctx, jobs.Job{}) }

// RunFloodPrune runs forms.flood_prune.
func (m *Module) RunFloodPrune(ctx context.Context) error { return m.floodPrune(ctx, jobs.Job{}) }

// TelegramText is the cut of a Telegram notification.
var TelegramText = telegramText
