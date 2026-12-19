//go:build !windows

package pathguard

import "io/fs"

func hasReparsePoint(fs.FileInfo) bool {
	return false
}
