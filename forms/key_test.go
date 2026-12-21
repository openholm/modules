package forms_test

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

// A form shown by the release that kept forms.key as a file is still accepted after the move into the database: the
// token was signed with the file's key, which the first start imported.
func TestFormsKeyImportedFromFile(t *testing.T) {
	dir := t.TempDir()
	fileKey := bytes.Repeat([]byte{8}, 32)
	if err := os.WriteFile(filepath.Join(dir, "forms.key"), fileKey, 0o600); err != nil {
		t.Fatal(err)
	}
	e := newPubEnvIn(t, dir)
	if !bytes.Equal(e.key, fileKey) {
		t.Fatalf("the key in use = %x, want the file's %x", e.key, fileKey)
	}
	// The form page of the new release issues tokens with the database key, which is the file's.
	page := e.get("/contacts")
	if page.Code != http.StatusOK {
		t.Fatalf("GET = %d", page.Code)
	}
	v := e.valid("/contacts")
	v.Set("_token", tokenOf(t, page.Body.String()))
	if rec := e.post(e.form.ID, v, "192.0.2.1"); rec.Code != http.StatusSeeOther {
		t.Fatalf("POST with a fresh token = %d: %s", rec.Code, rec.Body)
	}
	// And a token signed by the old release with the file's key.
	if rec := e.post(e.form.ID, e.valid("/contacts"), "192.0.2.2"); rec.Code != http.StatusSeeOther {
		t.Fatalf("POST with an old token = %d: %s", rec.Code, rec.Body)
	}
	var stored []byte
	if err := e.db.QueryRowContext(context.Background(), "SELECT value FROM core_secrets WHERE name = 'forms.key'").Scan(&stored); err != nil ||
		!bytes.Equal(stored, fileKey) {
		t.Errorf("core_secrets forms.key = %x, %v", stored, err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "forms.key")); err != nil || !bytes.Equal(b, fileKey) {
		t.Errorf("forms.key file changed or went: %v", err)
	}
}
