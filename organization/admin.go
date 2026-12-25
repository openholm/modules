package organization

import (
	"embed"
	"io/fs"
)

// adminDist is the build of the module's admin extension (admin/, built with make admin and committed): the
// opening-hours widget.
//
//go:embed all:admin/dist
var adminDist embed.FS

//go:embed strings/en.json
var stringFiles embed.FS

func adminFiles() (fs.FS, error) { return fs.Sub(adminDist, "admin/dist") }
