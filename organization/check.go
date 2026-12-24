package organization

import (
	"fmt"
	"strconv"

	"openholm.com/core/module"
)

const week = 7 * 24 * 60 // minutes

// span is one opening range of an hours row, in minutes of the week from Monday 00:00; end may pass the week's end.
type span struct {
	start, end int
	row        int    // the hours row it came from
	label      string // "Monday 09:00–13:00", for messages
}

// check is what the group's schema cannot say (SettingsGroup.Check): unique location keys, coordinates in pairs, a
// day in every hours row, no overlapping hours within a location (a break between two rows is fine; past-midnight
// hours spill into the next day), exceptions that end after they start and have hours when open.
func check(v map[string]any) []module.FieldError {
	var errs []module.FieldError
	add := func(pointer, msg string) { errs = append(errs, module.FieldError{Pointer: pointer, Message: msg}) }
	locs, _ := v["locations"].([]any)
	seen := map[string]bool{}
	for i, item := range locs {
		l, _ := item.(map[string]any)
		at := fmt.Sprintf("/locations/%d", i)
		if key, _ := l["key"].(string); key != "" {
			if seen[key] {
				add(at+"/key", "used by another location")
			}
			seen[key] = true
		}
		_, hasLat := l["lat"]
		_, hasLng := l["lng"]
		switch {
		case hasLat && !hasLng:
			add(at+"/lng", "set both coordinates, or neither")
		case hasLng && !hasLat:
			add(at+"/lat", "set both coordinates, or neither")
		}
		var spans []span
		rows, _ := l["hours"].([]any)
		for j, r := range rows {
			row, _ := r.(map[string]any)
			rowAt := fmt.Sprintf("%s/hours/%d", at, j)
			ds, _ := row["days"].([]any)
			if len(ds) == 0 {
				add(rowAt+"/days", "choose at least one day")
				continue
			}
			opens, ok1 := minutes(row["opens"])
			closes, ok2 := minutes(row["closes"])
			if !ok1 || !ok2 {
				continue // the schema reports a malformed time
			}
			if opens == closes {
				add(rowAt+"/closes", "the same as the opening time; open all day: 00:00 to 23:59")
				continue
			}
			var mine []span
			for _, d := range ds {
				n := dayIndex(d)
				if n < 0 {
					continue
				}
				end := closes
				if closes < opens {
					end += 24 * 60 // past midnight
				}
				code, _ := d.(string)
				mine = append(mine, span{start: n*24*60 + opens, end: n*24*60 + end, row: j,
					label: fmt.Sprintf("%s %s–%s", dayNames[code], row["opens"], row["closes"])})
			}
			if clash := overlap(spans, mine); clash != "" {
				add(rowAt, "overlaps "+clash)
			}
			spans = append(spans, mine...)
		}
		exs, _ := l["exceptions"].([]any)
		for j, x := range exs {
			ex, _ := x.(map[string]any)
			exAt := fmt.Sprintf("%s/exceptions/%d", at, j)
			from, _ := ex["from"].(string)
			if to, _ := ex["to"].(string); to != "" && from != "" && to < from {
				add(exAt+"/to", "ends before it starts")
			}
			if open, _ := ex["open"].(bool); open {
				o, _ := ex["opens"].(string)
				c, _ := ex["closes"].(string)
				if o == "" || c == "" {
					add(exAt+"/opens", "set the hours, or turn Open off for a closed day")
				}
			}
		}
	}
	return errs
}

// overlap is the label of the first span of earlier that one of mine overlaps, "" for none. Spans are compared on the
// week as a circle, so Sunday night past midnight meets Monday morning.
func overlap(earlier, mine []span) string {
	for _, m := range mine {
		for _, e := range earlier {
			for _, shift := range []int{-week, 0, week} {
				if m.start+shift < e.end && e.start < m.end+shift {
					return e.label
				}
			}
		}
	}
	return ""
}

// minutes is "HH:MM" as minutes after midnight.
func minutes(v any) (int, bool) {
	s, _ := v.(string)
	if len(s) != 5 || s[2] != ':' {
		return 0, false
	}
	h, err1 := strconv.Atoi(s[:2])
	m, err2 := strconv.Atoi(s[3:])
	if err1 != nil || err2 != nil || h > 23 || m > 59 {
		return 0, false
	}
	return h*60 + m, true
}

// dayIndex is the position of a day code in the week (Monday 0), -1 for none.
func dayIndex(v any) int {
	code, _ := v.(string)
	for i, d := range days {
		if d == code {
			return i
		}
	}
	return -1
}
