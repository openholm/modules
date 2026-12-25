package organization_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The hours of a location are drawn by the module's own widget: the settings schema names it, the manifest lists the
// module's admin extension with its strings, and the admin host serves the bundle.
func TestHoursWidget(t *testing.T) {
	e := newEnv(t)
	adminGet := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Host = "admin.localhost"
		req.AddCookie(&http.Cookie{Name: "openholm_session", Value: e.token})
		rec := httptest.NewRecorder()
		e.app.Handler().ServeHTTP(rec, req)
		return rec
	}
	rec := adminGet(fmt.Sprintf("/api/v1/sites/%d/manifest", e.site.ID))
	if rec.Code != http.StatusOK {
		t.Fatalf("manifest = %d %s", rec.Code, rec.Body)
	}
	var m struct {
		Extensions map[string]struct {
			Entry string
			CSS   []string
		}
		Strings map[string]string
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	ext, ok := m.Extensions["organization"]
	if !ok || !strings.HasPrefix(ext.Entry, "/assets/ext/organization/assets/") || len(ext.CSS) != 1 {
		t.Fatalf("extension = %+v (%v)", ext, ok)
	}
	if m.Strings["organization.hours.copyMonday"] != "Copy Monday to weekdays" {
		t.Errorf("strings = %v", m.Strings["organization.hours.copyMonday"])
	}
	for _, url := range append([]string{ext.Entry}, ext.CSS...) {
		if rec := adminGet(url); rec.Code != http.StatusOK || rec.Body.Len() == 0 {
			t.Errorf("GET %s = %d", url, rec.Code)
		}
	}

	rec = adminGet(fmt.Sprintf("/api/v1/sites/%d/settings", e.site.ID))
	if !strings.Contains(rec.Body.String(), `"x-openholm-widget":"organization.hours"`) {
		t.Errorf("the settings schema does not name the hours widget: %.300s", rec.Body)
	}
}
