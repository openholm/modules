package forms

import (
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Public string keys of the visitor-facing errors (i18n/*.json).
const (
	msgRequired = "forms.required"
	msgEmail    = "forms.email"
	msgPhone    = "forms.phone"
	msgNumber   = "forms.number"
	msgDate     = "forms.date"
	msgOption   = "forms.option"
	msgTooLong  = "forms.tooLong"
	msgExpired  = "forms.expired"
	msgTooMany  = "forms.tooMany"
)

// valueError is a refused value: the public string key of the message and, for msgTooLong, the limit.
type valueError struct {
	Key   string
	Count int
}

// readValues takes the values of f's fields from a posted form, trimmed, line breaks as "\n": one value per field,
// the chosen option ids for a checkbox. Keys the form does not have are left out.
func readValues(f Form, post url.Values) map[string][]string {
	out := make(map[string][]string, len(f.Fields))
	for _, fl := range f.Fields {
		var vs []string
		for _, v := range post[fl.Key] {
			v = strings.TrimSpace(strings.ReplaceAll(v, "\r\n", "\n"))
			if v != "" {
				vs = append(vs, v)
			}
		}
		if fl.Type != TypeCheckbox && len(vs) > 1 {
			vs = vs[:1]
		}
		out[fl.Key] = vs
	}
	return out
}

// validateValues checks values (readValues) against f's fields and returns the refused ones by field key. The server
// check is the one that counts; the browser's attributes are only a help.
func validateValues(f Form, values map[string][]string) map[string]valueError {
	errs := map[string]valueError{}
	for _, fl := range f.Fields {
		vs := values[fl.Key]
		if len(vs) == 0 {
			if fl.Required {
				errs[fl.Key] = valueError{Key: msgRequired}
			}
			continue
		}
		if e, bad := checkValue(fl, vs); bad {
			errs[fl.Key] = e
		}
	}
	return errs
}

// checkValue checks the non-empty values vs of field fl.
func checkValue(fl Field, vs []string) (valueError, bool) {
	v := vs[0]
	if n := fl.MaxLen(); n > 0 && utf8.RuneCountInString(v) > n {
		return valueError{Key: msgTooLong, Count: n}, true
	}
	switch fl.Type {
	case TypeEmail:
		if !validEmail(v) {
			return valueError{Key: msgEmail}, true
		}
	case TypePhone:
		if !validPhone(v) {
			return valueError{Key: msgPhone}, true
		}
	case TypeNumber:
		if !validNumber(fl, v) {
			return valueError{Key: msgNumber}, true
		}
	case TypeDate:
		d, ok := parseDate(v)
		lo, _ := parseDate(fl.MinDate)
		hi, _ := parseDate(fl.MaxDate)
		if !ok || (fl.MinDate != "" && d.Before(lo)) || (fl.MaxDate != "" && d.After(hi)) {
			return valueError{Key: msgDate}, true
		}
	case TypeSelect, TypeRadio, TypeCheckbox:
		for _, x := range vs {
			if !slices.ContainsFunc(fl.Options, func(o Option) bool { return o.ID == x }) {
				return valueError{Key: msgOption}, true
			}
		}
	}
	return valueError{}, false
}

// validPhone accepts digits, spaces and +()-. with 6 to 20 digits.
func validPhone(v string) bool {
	digits := 0
	for _, r := range v {
		switch {
		case r >= '0' && r <= '9':
			digits++
		case strings.ContainsRune(" +()-.", r):
		default:
			return false
		}
	}
	return digits >= 6 && digits <= 20
}

// validNumber accepts a finite number within the field's min and max, on its step (counted from min, else 0).
func validNumber(fl Field, v string) bool {
	n, err := strconv.ParseFloat(v, 64)
	if err != nil || math.IsInf(n, 0) || math.IsNaN(n) {
		return false
	}
	if (fl.Min != nil && n < *fl.Min) || (fl.Max != nil && n > *fl.Max) {
		return false
	}
	if fl.Step != nil && *fl.Step > 0 {
		base := 0.0
		if fl.Min != nil {
			base = *fl.Min
		}
		q := (n - base) / *fl.Step
		if math.Abs(q-math.Round(q)) > 1e-9*math.Max(1, math.Abs(q)) {
			return false
		}
	}
	return true
}
