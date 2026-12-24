package organization

import (
	"testing"
	"time"
)

// SetNow sets the module's clock to at for the test.
func SetNow(t *testing.T, at time.Time) {
	t.Helper()
	prev := now
	now = func() time.Time { return at }
	t.Cleanup(func() { now = prev })
}
