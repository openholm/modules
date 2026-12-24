package organization

import (
	"slices"
	"strings"
	"time"
)

// hoursSpecs reads the hours rows of a location.
func hoursSpecs(v any) []hoursSpec {
	list, _ := v.([]any)
	var out []hoursSpec
	for _, item := range list {
		m, _ := item.(map[string]any)
		var ds []string
		raw, _ := m["days"].([]any)
		for _, d := range raw {
			if dayIndex(d) >= 0 {
				ds = append(ds, d.(string))
			}
		}
		_, ok1 := minutes(m["opens"])
		_, ok2 := minutes(m["closes"])
		if len(ds) == 0 || !ok1 || !ok2 {
			continue
		}
		out = append(out, hoursSpec{days: ds, opens: m["opens"].(string), closes: m["closes"].(string)})
	}
	return out
}

// displayHours are the display rows of the week: each day's ranges, sorted by opening time, then consecutive days with
// the same ranges merged ("Mon–Fri"); days without ranges are closed rows. nil when rows is empty.
func displayHours(rows []hoursSpec, dayName func(string) string) []HoursRow {
	if len(rows) == 0 {
		return nil
	}
	perDay := make([][]Range, len(days))
	for _, r := range rows {
		for _, d := range r.days {
			i := dayIndex(d)
			perDay[i] = append(perDay[i], Range{Opens: r.opens, Closes: r.closes})
		}
	}
	for i := range perDay {
		slices.SortFunc(perDay[i], func(a, b Range) int { return strings.Compare(a.Opens, b.Opens) })
	}
	var out []HoursRow
	for i := 0; i < len(days); {
		j := i
		for j+1 < len(days) && slices.Equal(perDay[j+1], perDay[i]) {
			j++
		}
		label := dayName(days[i])
		if j > i {
			label += "–" + dayName(days[j])
		}
		row := HoursRow{Days: label, Closed: len(perDay[i]) == 0, Ranges: perDay[i]}
		var times []string
		for _, r := range perDay[i] {
			times = append(times, r.Opens+"–"+r.Closes)
		}
		row.Time = strings.Join(times, ", ")
		out = append(out, row)
		i = j + 1
	}
	return out
}

// exceptions are the exceptions of a location that have not ended by today, nearest first; their dates are midnight in
// today's location (the site's zone).
func exceptions(v any, today time.Time, tr func(any) string) []Exception {
	list, _ := v.([]any)
	var out []Exception
	for _, item := range list {
		m, _ := item.(map[string]any)
		from, err := time.ParseInLocation(time.DateOnly, str(m["from"]), today.Location())
		if err != nil {
			continue
		}
		to := from
		if s := str(m["to"]); s != "" {
			if to, err = time.ParseInLocation(time.DateOnly, s, today.Location()); err != nil || to.Before(from) {
				to = from
			}
		}
		if to.Before(today) {
			continue
		}
		// A day is closed unless the exception is open with other hours ("open" absent: closed).
		open, _ := m["open"].(bool)
		ex := Exception{From: from, To: to, Closed: !open, Note: tr(m["note"])}
		if open {
			o, c := str(m["opens"]), str(m["closes"])
			if o == "" || c == "" {
				ex.Closed = true // the check refuses this; read it as closed rather than as no hours
			} else {
				ex.Time = o + "–" + c
			}
		}
		out = append(out, ex)
	}
	slices.SortStableFunc(out, func(a, b Exception) int { return a.From.Compare(b.From) })
	return out
}
