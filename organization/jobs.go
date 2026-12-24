package organization

import (
	"context"
	"sync"
	"time"

	"openholm.com/core/events"
	"openholm.com/core/jobs"
	"openholm.com/core/site"
)

// jobDeps is what the rollover job reads and announces, from the registrar (tests give their own).
type jobDeps struct {
	sites   func(ctx context.Context) ([]site.Site, error)
	on      func(ctx context.Context, siteID int64) bool
	setting func(ctx context.Context, siteID int64, key string) any
	publish func(ctx context.Context, e events.Event)
}

// rolloverState is the last local date the job saw per site, in memory: after a restart the first run takes yesterday
// as the last one (one harmless extra cache drop at worst).
type rolloverState struct {
	mu   sync.Mutex
	seen map[int64]time.Time
}

// rollover is the hourly job: when a site's local date has moved on and an exception of one of its locations ended
// since the last date it saw, it announces the organization settings as changed, which drops the site's render cache,
// so the ended exception leaves its pages and JSON-LD. Nothing is written.
func (m *Module) rollover(ctx context.Context) error {
	sites, err := m.deps.sites(ctx)
	if err != nil {
		return err
	}
	m.state.mu.Lock()
	defer m.state.mu.Unlock()
	if m.state.seen == nil {
		m.state.seen = map[int64]time.Time{}
	}
	for _, s := range sites {
		if !m.deps.on(ctx, s.ID) {
			continue
		}
		today := siteToday(now(), str(m.deps.setting(ctx, s.ID, "general.timeZone")))
		last, known := m.state.seen[s.ID]
		m.state.seen[s.ID] = today
		if known && !last.Before(today) {
			continue
		}
		since := today.AddDate(0, 0, -1)
		if known {
			since = last
		}
		if endedBetween(m.deps.setting(ctx, s.ID, "organization.locations"), since, today) {
			m.deps.publish(ctx, events.Event{Name: events.SettingsChanged, SiteID: s.ID, Group: "organization"})
		}
	}
	return nil
}

// endedBetween reports whether an exception of the locations value ends on a day from since up to, not including, today.
func endedBetween(v any, since, today time.Time) bool {
	locs, _ := v.([]any)
	for _, item := range locs {
		m, _ := item.(map[string]any)
		exs, _ := m["exceptions"].([]any)
		for _, x := range exs {
			ex, _ := x.(map[string]any)
			end := str(ex["to"])
			if end == "" {
				end = str(ex["from"])
			}
			d, err := time.ParseInLocation(time.DateOnly, end, today.Location())
			if err == nil && !d.Before(since) && d.Before(today) {
				return true
			}
		}
	}
	return false
}

// rolloverJob is the job's Run.
func (m *Module) rolloverJob(ctx context.Context, _ jobs.Job) error { return m.rollover(ctx) }
