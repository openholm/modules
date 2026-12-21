package migrations_test

import (
	"testing"

	"openholm.com/core/migrate"
	"openholm.com/modules/taxonomy/migrations"
)

// Every SQLite migration from the Postgres baseline on has its Postgres twin.
func TestMigrationParity(t *testing.T) {
	if err := migrate.CheckParity(migrations.FS); err != nil {
		t.Fatal(err)
	}
}
