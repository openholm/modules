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
	errs = hours(`{"days":["mo"],"opens":"00:00","closes":"00:00"}`)
	if got := errAt(errs, "/locations/0/hours/0/closes"); got != "the same as the opening time; open all day: 00:00 to 23:59" {
		t.Errorf("equal times: %v", errs)
	}
	errs = hours(`{"days":[],"opens":"09:00","closes":"18:00"}`)
	if got := errAt(errs, "/locations/0/hours/0/days"); got != "choose at least one day" {
		t.Errorf("no day: %v", errs)
	}
}

func TestCheckExceptions(t *testing.T) {
	errs := check(value(t, `{"locations":[{"key":"a","exceptions":[{"from":"2027-01-02","to":"2027-01-01"}]}]}`))
	if got := errAt(errs, "/locations/0/exceptions/0/to"); got != "ends before it starts" {
		t.Errorf("to before from: %v", errs)
	}
	errs = check(value(t, `{"locations":[{"key":"a","exceptions":[{"from":"2027-01-01","open":true,"opens":"","closes":""}]}]}`))
	if got := errAt(errs, "/locations/0/exceptions/0/opens"); got != "set the hours, or turn Open off for a closed day" {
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
	if errs := check(value(t, `{"locations":[{"key":"a","lat":50.45,"lng":30.52,"exceptions":[{"from":"2027-01-01","to":"","open":true,"opens":"10:00","closes":"14:00"}]}]}`)); len(errs) != 0 {
		t.Errorf("valid: %v", errs)
	}
}

// An exception without "open" is a closed day: the admin's switch starts off, and nothing asks for hours.
func TestCheckExceptionDefaultsClosed(t *testing.T) {
	if errs := check(value(t, `{"locations":[{"key":"a","exceptions":[{"from":"2027-01-01"}]}]}`)); len(errs) != 0 {
		t.Errorf("closed day: %v", errs)
	}
	o := resolve(getter(t, `{"locations":[{"key":"a","exceptions":[{"from":"2027-01-01"},{"from":"2027-01-02","open":true,"opens":"10:00","closes":"14:00"}]}]}`, ""),
		"en", "en", day("2027-01-01"), enDay)
	ex := o.Location("a").Exceptions
	if len(ex) != 2 || !ex[0].Closed || ex[1].Closed || ex[1].Time != "10:00–14:00" {
		t.Errorf("exceptions = %+v", ex)
	}
}
