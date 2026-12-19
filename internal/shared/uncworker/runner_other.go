//go:build !windows

package uncworker

import "errors"

var errUnsupportedPlatform = errors.New("uncworker OS runner is only supported on windows")

type unsupportedRunner struct{}

// NewOSRunner returns a stub Runner on non-Windows platforms.
func NewOSRunner(Clock) Runner {
	return unsupportedRunner{}
}

func (unsupportedRunner) Start(string, []string) (Process, error) {
	return nil, errUnsupportedPlatform
}
