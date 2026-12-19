//go:build !windows

package safereplace

import (
	"context"

	"tenkyu/internal/shared/pathguard"
)

func replaceOS(
	_ context.Context,
	_ pathguard.Path,
	_ []string,
	_ string,
	_ int64,
	_ bool,
	_ Options,
) (ReplaceResult, error) {
	return ReplaceResult{}, ErrUnsupported
}
