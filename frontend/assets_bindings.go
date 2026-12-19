//go:build bindings

package frontend

import "io/fs"

// Assets lets binding generation scan the entry point before Vite builds dist.
var Assets fs.FS
