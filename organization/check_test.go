package organization

import (
	"encoding/json"
	"strings"
	"testing"

	"openholm.com/core/module"
)

// value decodes a settings value the way the settings store hands it to Check (numbers as json.Number).
func value(t *testing.T, s string) map[string]any {
	t.Helper()
	d := json.NewDecoder(strings.NewReader(s))
	d.UseNumber()
	var v map[string]any
	if err := d.Decode(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

// errAt is the message of the error at pointer, "" when there is none.
func errAt(errs []module.FieldError, pointer string) string {
	for _, e := range errs {
		if e.Pointer == pointer {
			return e.Message
		}
	}
	return ""
}

func TestCheckKeys(t *testing.T) {
	errs := check(value(t, `{"locations":[{"key":"a"},{"key":"a"}]}`))
	if got := errAt(errs, "/locations/1/key"); got != "used by another location" {
		t.Errorf("errors = %v", errs)
	}
	if errs := check(value(t, `{"locations":[{"key":"a"},{"key":"b"}]}`)); len(errs) != 0 {
		t.Errorf("distinct keys: %v", errs)
	}
}

func TestCheckHours(t *testing.T) {
	hours := func(rows string) []module.FieldError {
		return check(value(t, `{"locations":[{"key":"a","hours":[`+rows+`]}]}`))
	}
	if errs := hours(`{"days":["mo"],"opens":"09:00","closes":"13:00"},{"days":["mo"],"opens":"14:00","closes":"18:00"}`); len(errs) != 0 {
		t.Errorf("lunch break: %v", errs)
	}
	errs := hours(`{"days":["mo"],"opens":"09:00","closes":"13:00"},{"days":["mo"],"opens":"12:00","closes":"15:00"}`)
	if got := errAt(errs, "/locations/0/hours/1"); got != "overlaps Monday 09:00–13:00" {
		t.Errorf("overlap: %v", errs)
	}
	errs = hours(`{"days":["fr"],"opens":"22:00","closes":"02:00"},{"days":["sa"],"opens":"01:00","closes":"05:00"}`)
	if got := errAt(errs, "/locations/0/hours/1"); got != "overlaps Friday 22:00–02:00" {
		t.Errorf("past midnight into Saturday: %v", errs)
	}
	errs = hours(`{"days":["su"],"opens":"22:00","closes":"02:00"},{"days":["mo"],"opens":"01:00","closes":"05:00"}`)
	if got := errAt(errs, "/locations/0/hours/1"); got != "overlaps Sunday 22:00–02:00" {
		t.Errorf("Sunday night into Monday: %v", errs)
	}
	if errs := hours(`{"days":["fr"],"opens":"22:00","closes":"02:00"}`); len(errs) != 0 {
		t.Errorf("past midnight alone: %v", errs)
	}
	errs = hours(`{"days":[],"opens":"09:00","closes":"18:00"}`)
	if got := errAt(errs, "/locations/0/hours/0/days"); got != "choose at least one day" {
		t.Errorf("no day: %v", errs)
	}
}

func TestCheckExceptions(t *testing.T) {
	errs := check(value(t, `{"locations":[{"key":"a","exceptions":[{"from":"2027-01-02","to":"2027-01-01","closed":true}]}]}`))
	if got := errAt(errs, "/locations/0/exceptions/0/to"); got != "ends before it starts" {
		t.Errorf("to before from: %v", errs)
	}
	errs = check(value(t, `{"locations":[{"key":"a","exceptions":[{"from":"2027-01-01","closed":false,"opens":"","closes":""}]}]}`))
	if got := errAt(errs, "/locations/0/exceptions/0/opens"); got != "set the hours, or mark the day closed" {
		t.Errorf("open without times: %v", errs)
	}
	errs = check(value(t, `{"locations":[{"key":"a","lat":50.45}]}`))
	if got := errAt(errs, "/locations/0/lng"); got != "set both coordinates, or neither" {
		t.Errorf("lat without lng: %v", errs)
	}
	errs = check(value(t, `{"locations":[{"key":"a","lng":30.52}]}`))
	if got := errAt(errs, "/locations/0/lat"); got != "set both coordinates, or neither" {
		t.Errorf("lng without lat: %v", errs)
	}
	if errs := check(value(t, `{"locations":[{"key":"a","lat":50.45,"lng":30.52,"exceptions":[{"from":"2027-01-01","to":"","closed":false,"opens":"10:00","closes":"14:00"}]}]}`)); len(errs) != 0 {
		t.Errorf("valid: %v", errs)
	}
}
