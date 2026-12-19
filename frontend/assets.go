//go:build !bindings

package frontend

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var bundle embed.FS

var Assets, _ = fs.Sub(bundle, "dist")
