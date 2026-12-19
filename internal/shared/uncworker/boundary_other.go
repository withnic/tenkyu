//go:build !windows

package uncworker

import (
	"context"

	"tenkyu/internal/shared/pathguard"
)

type fixedRoot struct {
	resolved  pathguard.ResolvedRoot
	finalPath pathguard.Path
}

type verifiedHandleInfo struct {
	FinalPath pathguard.Path
	IsDir     bool
	Size      int64
	MtimeNS   int64
}

type verifiedHandle struct{}

func initFixedRoot(pathguard.Path) (*fixedRoot, error) {
	return nil, boundaryUnconfiguredError()
}

func openVerifiedDirHandle(*fixedRoot, []string, func()) (verifiedHandle, verifiedHandleInfo, error) {
	return verifiedHandle{}, verifiedHandleInfo{}, boundaryUnconfiguredError()
}

func openVerifiedStatHandle(*fixedRoot, []string, func()) (verifiedHandle, verifiedHandleInfo, error) {
	return verifiedHandle{}, verifiedHandleInfo{}, boundaryUnconfiguredError()
}

func openVerifiedReadHandle(*fixedRoot, []string, func()) (verifiedHandle, verifiedHandleInfo, error) {
	return verifiedHandle{}, verifiedHandleInfo{}, boundaryUnconfiguredError()
}

func closeVerifiedHandle(verifiedHandle) {}

func listDirHandle(context.Context, verifiedHandle, string, pathguard.Environment, func(ListEntry) error) error {
	return boundaryUnconfiguredError()
}

func readFileHandleUpTo(verifiedHandle, int64) ([]byte, bool, error) {
	return nil, false, boundaryUnconfiguredError()
}

func readFileHandle(verifiedHandle, int64) ([]byte, bool, error) {
	return nil, false, boundaryUnconfiguredError()
}

func queryVolumeFileSystem(verifiedHandle) string {
	return ""
}

func queryShareAttributes(verifiedHandle) (ShareAttributes, error) {
	return ShareAttributes{}, errAttributesUnavailable
}
