package organization

import (
	"context"
	"testing"
	"time"

	"openholm.com/core/events"
	"openholm.com/core/site"
)

func TestRollover(t *testing.T) {
	values := map[int64]string{
		1: `[{"key":"a","exceptions":[{"from":"2027-01-01","closed":true}]}]`,
		2: `[{"key":"a","exceptions":[{"from":"2027-01-05","closed":true}]}]`,
	}
	var got []events.Event
	m := &Module{}
	m.deps = jobDeps{
		sites: func(context.Context) ([]site.Site, error) { return []site.Site{{ID: 1}, {ID: 2}}, nil },
		on:    func(context.Context, int64) bool { return true },
		setting: func(_ context.Context, id int64, key string) any {
			switch key {
			case "general.timeZone":
				return "Europe/Kyiv"
			case "organization.locations":
				return getter(t, `{"locations":`+values[id]+`}`, "")("organization.locations")
			}
			return nil
		},
		publish: func(_ context.Context, e events.Event) { got = append(got, e) },
	}
	run := func(at time.Time) {
		t.Helper()
		SetNow(t, at)
		if err := m.rollover(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	kyiv, _ := time.LoadLocation("Europe/Kyiv")
	run(time.Date(2027, 1, 1, 23, 10, 0, 0, kyiv)) // first run: remembers 2027-01-01, nothing ended yesterday
	if len(got) != 0 {
		t.Fatalf("first run published %v", got)
	}
	run(time.Date(2027, 1, 2, 0, 10, 0, 0, kyiv)) // the exception of site 1 ended on 2027-01-01
	if len(got) != 1 || got[0].Name != events.SettingsChanged || got[0].SiteID != 1 || got[0].Group != "organization" {
		t.Fatalf("after midnight: %v", got)
	}
	run(time.Date(2027, 1, 2, 1, 10, 0, 0, kyiv)) // same day: nothing more
	if len(got) != 1 {
		t.Errorf("second run of the day: %v", got)
	}
}
