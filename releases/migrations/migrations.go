// Package migrations embeds the releases module's SQL migrations.
package migrations

import (
	"embed"
	"io/fs"
)

//go:embed sqlite/*.sql postgres/*.sql
var files embed.FS

// FS holds the goose SQL files per dialect, in sqlite/ and postgres/, as Registrar.Migrations takes them.
var FS fs.FS = files
