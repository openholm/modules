package organization

import (
	"testing"
	"time"
)

func TestHoursDisplay(t *testing.T) {
	get := getter(t, `{"locations":[{"key":"a","hours":[
		{"days":["mo","tu","we","th","fr"],"opens":"09:00","closes":"18:00"},
		{"days":["sa"],"opens":"10:00","closes":"15:00"}]}]}`, "")
	rows := resolve(get, "en", "en", day("2027-01-01"), enDay).Location("a").Hours
	want := []HoursRow{{Days: "Mon–Fri", Time: "09:00–18:00"}, {Days: "Sat", Time: "10:00–15:00"}, {Days: "Sun", Closed: true}}
	if len(rows) != len(want) {
		t.Fatalf("rows = %+v", rows)
	}
	for i, w := range want {
		if rows[i].Days != w.Days || rows[i].Time != w.Time || rows[i].Closed != w.Closed {
			t.Errorf("row %d = %+v, want %+v", i, rows[i], w)
		}
	}
	if len(rows[0].Ranges) != 1 || rows[0].Ranges[0] != (Range{Opens: "09:00", Closes: "18:00"}) {
		t.Errorf("Ranges = %+v", rows[0].Ranges)
	}

	get = getter(t, `{"locations":[{"key":"a","hours":[
		{"days":["mo"],"opens":"14:00","closes":"18:00"},
		{"days":["mo","tu","we","th","fr"],"opens":"09:00","closes":"13:00"},
		{"days":["tu","we","th","fr"],"opens":"14:00","closes":"18:00"},
		{"days":["sa","su"],"opens":"10:00","closes":"15:00"}]}]}`, "")
	rows = resolve(get, "en", "en", day("2027-01-01"), enDay).Location("a").Hours
	if len(rows) != 2 || rows[0].Days != "Mon–Fri" || rows[0].Time != "09:00–13:00, 14:00–18:00" || len(rows[0].Ranges) != 2 ||
		rows[1].Days != "Sat–Sun" || rows[1].Time != "10:00–15:00" {
		t.Errorf("rows with a lunch break = %+v", rows)
	}

	get = getter(t, `{"locations":[{"key":"a","hours":[
		{"days":["mo"],"opens":"09:00","closes":"13:00"},{"days":["mo"],"opens":"14:00","closes":"18:00"},
		{"days":["tu","we"],"opens":"09:00","closes":"18:00"}]}]}`, "")
	rows = resolve(get, "en", "en", day("2027-01-01"), enDay).Location("a").Hours
	if len(rows) != 3 || rows[0].Days != "Mon" || rows[1].Days != "Tue–Wed" || rows[2].Days != "Thu–Sun" || !rows[2].Closed {
		t.Errorf("rows = %+v", rows)
	}

	if rows := resolve(getter(t, `{"locations":[{"key":"a"}]}`, ""), "en", "en", day("2027-01-01"), enDay).Location("a").Hours; rows != nil {
		t.Errorf("no hours set: rows = %+v, want none", rows)
	}
}

func TestExceptionsBySiteTimeZone(t *testing.T) {
	get := getter(t, `{"locations":[{"key":"a","exceptions":[
		{"from":"2027-01-01","to":"","note":{"en":"New Year"}},
		{"from":"2026-12-31","to":"2026-12-31","open":true,"opens":"10:00","closes":"14:00"}]}]}`, "")
	l := resolve(get, "en", "en", day("2027-01-01"), enDay).Location("a")
	if len(l.Exceptions) != 1 || !l.Exceptions[0].Closed || l.Exceptions[0].Note != "New Year" || !l.Exceptions[0].From.Equal(day("2027-01-01")) ||
		!l.Exceptions[0].To.Equal(day("2027-01-01")) {
		t.Errorf("on 2027-01-01: %+v", l.Exceptions)
	}
	if l := resolve(get, "en", "en", day("2027-01-02"), enDay).Location("a"); len(l.Exceptions) != 0 {
		t.Errorf("on 2027-01-02: %+v", l.Exceptions)
	}
	l = resolve(get, "en", "en", day("2026-12-31"), enDay).Location("a")
	if len(l.Exceptions) != 2 || l.Exceptions[0].Time != "10:00–14:00" || l.Exceptions[0].Closed {
		t.Errorf("on 2026-12-31, nearest first: %+v", l.Exceptions)
	}

	many := `{"locations":[{"key":"a","exceptions":[`
	for i, d := range []string{"2027-01-07", "2027-01-03", "2027-01-05", "2027-01-02", "2027-01-06", "2027-01-04", "2027-01-08"} {
		if i > 0 {
			many += ","
		}
		many += `{"from":"` + d + `"}`
	}
	many += `]}]}`
	l = resolve(getter(t, many, ""), "en", "en", day("2027-01-01"), enDay).Location("a")
	if len(l.Exceptions) != 5 || !l.Exceptions[0].From.Equal(day("2027-01-02")) || !l.Exceptions[4].From.Equal(day("2027-01-06")) {
		t.Errorf("7 exceptions: %+v", l.Exceptions)
	}
	if len(l.upcoming) != 7 {
		t.Errorf("upcoming = %d, want all 7 for the JSON-LD", len(l.upcoming))
	}
}

// siteToday is the date in the site's time zone, at midnight there: 2027-01-01 23:30 in Kyiv is 21:30 UTC.
func TestSiteToday(t *testing.T) {
	at := day("2027-01-01").Add(21*time.Hour + 30*time.Minute)
	date := func(d time.Time) string { return d.Format(time.DateOnly) + " " + d.Location().String() }
	if got := date(siteToday(at, "Europe/Kyiv")); got != "2027-01-01 Europe/Kyiv" {
		t.Errorf("Kyiv = %v", got)
	}
	if got := date(siteToday(at.Add(time.Hour), "Europe/Kyiv")); got != "2027-01-02 Europe/Kyiv" {
		t.Errorf("Kyiv after midnight = %v", got)
	}
	if got := date(siteToday(at.Add(time.Hour), "Mars/Base")); got != "2027-01-01 UTC" {
		t.Errorf("bad zone = %v, want UTC", got)
	}
}

// Exception dates are days of the site's time zone: a theme that formats them in that zone (View.Date) prints the
// saved day, also west of UTC.
func TestExceptionDateInSiteZone(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	get := getter(t, `{"locations":[{"key":"a","exceptions":[{"from":"2027-01-01","to":"2027-01-02"}]}]}`, "")
	today := siteToday(time.Date(2026, 12, 30, 12, 0, 0, 0, ny), "America/New_York")
	ex := resolve(get, "en", "en", today, enDay).Location("a").Exceptions
	if len(ex) != 1 || ex[0].From.In(ny).Format(time.DateOnly) != "2027-01-01" || ex[0].To.In(ny).Format(time.DateOnly) != "2027-01-02" {
		t.Errorf("exceptions = %+v", ex)
	}
	// Still shown on its last day in New York, gone the next.
	if ex := resolve(get, "en", "en", siteToday(time.Date(2027, 1, 2, 23, 0, 0, 0, ny), "America/New_York"), enDay).Location("a").Exceptions; len(ex) != 1 {
		t.Errorf("on its last day: %+v", ex)
	}
	if ex := resolve(get, "en", "en", siteToday(time.Date(2027, 1, 3, 0, 30, 0, 0, ny), "America/New_York"), enDay).Location("a").Exceptions; len(ex) != 0 {
		t.Errorf("the day after: %+v", ex)
	}
}
