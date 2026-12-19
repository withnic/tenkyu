//go:build windows

package safereplace

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"

	"tenkyu/internal/shared/pathguard"
)

const (
	finalPathInitialUnits          = 512
	readChunkBytes                 = 32 * 1024
	tempRandomBytes                = 8
	replaceFileWriteThrough uint32 = 0x00000001
)

var (
	kernel32DLL      = windows.NewLazySystemDLL("kernel32.dll")
	procReplaceFileW = kernel32DLL.NewProc("ReplaceFileW")
)

type fileIdentity struct {
	volumeSerial  uint32
	fileIndexHigh uint32
	fileIndexLow  uint32
}

type verifiedDir struct {
	path     pathguard.Path
	identity fileIdentity
}

type targetSnapshot struct {
	path     pathguard.Path
	identity fileIdentity
	size     int64
	mtimeNS  int64
}

func replaceOS(
	ctx context.Context,
	parsedRoot pathguard.Path,
	components []string,
	expectedRev string,
	markerOffset int64,
	desiredDone bool,
	opts Options,
) (ReplaceResult, error) {
	limit := opts.MaxBytes
	if limit <= 0 || limit > MaxDocumentBytes {
		limit = MaxDocumentBytes
	}

	resolvedRoot, err := pathguard.ResolveRoot(parsedRoot)
	if err != nil {
		return ReplaceResult{}, fmt.Errorf("%w: %v", ErrBoundary, err)
	}
	rootDir, err := verifyRootDir(resolvedRoot)
	if err != nil {
		return ReplaceResult{}, err
	}

	dirs, err := verifyParentChain(rootDir, components[:len(components)-1])
	if err != nil {
		return ReplaceResult{}, err
	}
	parentDir := dirs[len(dirs)-1]

	if opts.BeforeTargetOpen != nil {
		if err := opts.BeforeTargetOpen(); err != nil {
			return ReplaceResult{}, err
		}
	}
	if err := ctx.Err(); err != nil {
		return ReplaceResult{}, err
	}

	if err := reverifyDirChain(dirs); err != nil {
		return ReplaceResult{}, err
	}

	targetName := components[len(components)-1]
	targetPathStr := joinWindowsPath(parentDir.path.Path, targetName)
	expectedTarget, err := pathguard.ParsePath(targetPathStr)
	if err != nil {
		return ReplaceResult{}, fmt.Errorf("%w: %v", ErrBoundary, err)
	}

	targetHandle, snap, err := openTargetForInspect(rootDir, parentDir, expectedTarget)
	if err != nil {
		return ReplaceResult{}, err
	}

	raw, err := readBoundedHandle(targetHandle, limit)
	if err != nil {
		closeHandle(targetHandle)
		return ReplaceResult{}, err
	}

	updated, newRev, changed, err := prepareSingleBytePatch(raw, expectedRev, markerOffset, desiredDone)
	if err != nil {
		closeHandle(targetHandle)
		return ReplaceResult{}, err
	}
	if !changed {
		closeHandle(targetHandle)
		return ReplaceResult{
			Revision: newRev,
			MtimeNS:  snap.mtimeNS,
			Size:     snap.size,
			Changed:  false,
			Content:  raw,
		}, nil
	}

	dacl, hasDACL, isProtected, err := readHandleDACL(targetHandle)
	if err != nil {
		closeHandle(targetHandle)
		return ReplaceResult{}, err
	}

	tempPath, err := writeTempWithDACL(parentDir, updated, dacl, hasDACL, isProtected)
	closeHandle(targetHandle)
	if err != nil {
		return ReplaceResult{}, err
	}

	replaced := false
	defer func() {
		if !replaced {
			_ = os.Remove(tempPath)
		}
	}()

	if opts.BeforeReplace != nil {
		if err := opts.BeforeReplace(); err != nil {
			return ReplaceResult{}, err
		}
	}
	if err := ctx.Err(); err != nil {
		return ReplaceResult{}, err
	}

	if err := reverifyDirChain(dirs); err != nil {
		return ReplaceResult{}, err
	}
	if err := verifyTargetUnchanged(rootDir, parentDir, snap, expectedRev, limit); err != nil {
		return ReplaceResult{}, err
	}

	replaceFn := opts.ReplaceFile
	if replaceFn == nil {
		replaceFn = replaceFileWin32
	}
	if err := replaceFn(snap.path.Path, tempPath); err != nil {
		if opts.ReplaceFile != nil && !errors.Is(err, ErrReplaceFailed) {
			return ReplaceResult{}, fmt.Errorf("%w: %w", ErrReplaceFailed, err)
		}
		return ReplaceResult{}, err
	}
	replaced = true

	newSize, newMtimeNS := readUpdatedMetadata(snap.path.Path, int64(len(updated)), snap.mtimeNS)
	return ReplaceResult{
		Revision: newRev,
		MtimeNS:  newMtimeNS,
		Size:     newSize,
		Changed:  true,
		Content:  updated,
	}, nil
}

func verifyRootDir(resolved pathguard.ResolvedRoot) (verifiedDir, error) {
	h, err := openRawHandle(resolved.Path(), windows.FILE_READ_ATTRIBUTES, shareAll())
	if err != nil {
		return verifiedDir{}, mapBoundaryOrIOError(err)
	}
	defer closeHandle(h)

	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return verifiedDir{}, mapWin32Error(err)
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return verifiedDir{}, fmt.Errorf("%w: root must not be a link or junction", ErrBoundary)
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 {
		return verifiedDir{}, fmt.Errorf("%w: root is not a directory", ErrBoundary)
	}
	finalPath, err := finalPathFromHandle(h)
	if err != nil {
		return verifiedDir{}, err
	}
	if finalPath.Environment != resolved.Root().Environment {
		return verifiedDir{}, fmt.Errorf("%w: root environment changed", ErrBoundary)
	}
	return verifiedDir{
		path: finalPath,
		identity: fileIdentity{
			volumeSerial:  info.VolumeSerialNumber,
			fileIndexHigh: info.FileIndexHigh,
			fileIndexLow:  info.FileIndexLow,
		},
	}, nil
}

func verifyParentChain(rootDir verifiedDir, parentComponents []string) ([]verifiedDir, error) {
	chain := make([]verifiedDir, 0, len(parentComponents)+1)
	chain = append(chain, rootDir)
	curPath := rootDir.path.Path
	for _, component := range parentComponents {
		curPath = joinWindowsPath(curPath, component)
		expected, err := pathguard.ParsePath(curPath)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrBoundary, err)
		}
		dir, err := openVerifiedDir(rootDir, expected)
		if err != nil {
			return nil, err
		}
		chain = append(chain, dir)
	}
	return chain, nil
}

func openVerifiedDir(rootDir verifiedDir, expected pathguard.Path) (verifiedDir, error) {
	h, err := openRawHandle(expected.Path, windows.FILE_READ_ATTRIBUTES, shareAll())
	if err != nil {
		return verifiedDir{}, mapBoundaryOrIOError(err)
	}
	defer closeHandle(h)

	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return verifiedDir{}, mapWin32Error(err)
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return verifiedDir{}, fmt.Errorf("%w: links and junctions are not allowed", ErrBoundary)
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 {
		return verifiedDir{}, fmt.Errorf("%w: intermediate path is not a directory", ErrBoundary)
	}
	if info.VolumeSerialNumber != rootDir.identity.volumeSerial {
		return verifiedDir{}, fmt.Errorf("%w: directory volume mismatch", ErrBoundary)
	}
	actual, err := finalPathFromHandle(h)
	if err != nil {
		return verifiedDir{}, err
	}
	if actual.Environment != rootDir.path.Environment || !rootDir.path.Contains(actual) || !actual.Equal(expected) {
		return verifiedDir{}, fmt.Errorf("%w: directory resolved outside root boundary", ErrBoundary)
	}
	return verifiedDir{
		path: actual,
		identity: fileIdentity{
			volumeSerial:  info.VolumeSerialNumber,
			fileIndexHigh: info.FileIndexHigh,
			fileIndexLow:  info.FileIndexLow,
		},
	}, nil
}

func reverifyDirChain(chain []verifiedDir) error {
	for _, dir := range chain {
		if err := verifyDirIdentity(dir); err != nil {
			return err
		}
	}
	return nil
}

func verifyDirIdentity(dir verifiedDir) error {
	h, err := openRawHandle(dir.path.Path, windows.FILE_READ_ATTRIBUTES, shareAll())
	if err != nil {
		return mapBoundaryOrIOError(err)
	}
	defer closeHandle(h)

	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return mapWin32Error(err)
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return fmt.Errorf("%w: directory replaced by link or junction", ErrBoundary)
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 {
		return fmt.Errorf("%w: directory is no longer a directory", ErrBoundary)
	}
	if info.VolumeSerialNumber != dir.identity.volumeSerial ||
		info.FileIndexHigh != dir.identity.fileIndexHigh ||
		info.FileIndexLow != dir.identity.fileIndexLow {
		return fmt.Errorf("%w: directory identity changed", ErrBoundary)
	}
	actual, err := finalPathFromHandle(h)
	if err != nil {
		return err
	}
	if !dir.path.Equal(actual) {
		return fmt.Errorf("%w: directory final path changed", ErrBoundary)
	}
	return nil
}

func openTargetForInspect(rootDir, parentDir verifiedDir, expected pathguard.Path) (windows.Handle, targetSnapshot, error) {
	desiredAccess := uint32(windows.FILE_READ_DATA | windows.FILE_READ_ATTRIBUTES | windows.READ_CONTROL)
	// Omit write/delete sharing so any open writer fails with ERROR_SHARING_VIOLATION.
	h, err := openRawHandle(expected.Path, desiredAccess, windows.FILE_SHARE_READ)
	if err != nil {
		return 0, targetSnapshot{}, mapWin32Error(err)
	}
	snap, err := inspectTargetHandle(rootDir, parentDir, expected, h)
	if err != nil {
		closeHandle(h)
		return 0, targetSnapshot{}, err
	}
	return h, snap, nil
}

func inspectTargetHandle(rootDir, parentDir verifiedDir, expected pathguard.Path, h windows.Handle) (targetSnapshot, error) {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return targetSnapshot{}, mapWin32Error(err)
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return targetSnapshot{}, fmt.Errorf("%w: links and junctions are not allowed", ErrBoundary)
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 {
		return targetSnapshot{}, fmt.Errorf("%w: target is a directory", ErrInvalidInput)
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_READONLY != 0 {
		return targetSnapshot{}, fmt.Errorf("%w: target file is read-only", ErrPermission)
	}
	if info.VolumeSerialNumber != rootDir.identity.volumeSerial {
		return targetSnapshot{}, fmt.Errorf("%w: target volume mismatch", ErrBoundary)
	}
	if info.NumberOfLinks != 1 {
		return targetSnapshot{}, fmt.Errorf("%w: link count=%d", ErrMultipleLinks, info.NumberOfLinks)
	}
	actual, err := finalPathFromHandle(h)
	if err != nil {
		return targetSnapshot{}, err
	}
	if actual.Environment != rootDir.path.Environment ||
		!rootDir.path.Contains(actual) ||
		!parentDir.path.Contains(actual) ||
		!actual.Equal(expected) {
		return targetSnapshot{}, fmt.Errorf("%w: target resolved outside parent boundary", ErrBoundary)
	}
	size := int64(info.FileSizeHigh)<<32 | int64(info.FileSizeLow)
	return targetSnapshot{
		path: actual,
		identity: fileIdentity{
			volumeSerial:  info.VolumeSerialNumber,
			fileIndexHigh: info.FileIndexHigh,
			fileIndexLow:  info.FileIndexLow,
		},
		size:    size,
		mtimeNS: info.LastWriteTime.Nanoseconds(),
	}, nil
}

func verifyTargetUnchanged(rootDir, parentDir verifiedDir, snap targetSnapshot, expectedRev string, limit int64) error {
	desiredAccess := uint32(windows.FILE_READ_DATA | windows.FILE_READ_ATTRIBUTES)
	h, err := openRawHandle(snap.path.Path, desiredAccess, windows.FILE_SHARE_READ)
	if err != nil {
		if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
			return fmt.Errorf("%w: target disappeared before replace", ErrConflict)
		}
		return mapWin32Error(err)
	}
	defer closeHandle(h)

	current, err := inspectTargetHandle(rootDir, parentDir, snap.path, h)
	if err != nil {
		return err
	}
	if current.identity != snap.identity || current.size != snap.size || current.mtimeNS != snap.mtimeNS {
		return fmt.Errorf("%w: target changed before replace", ErrConflict)
	}
	raw, err := readBoundedHandle(h, limit)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(raw)
	if hex.EncodeToString(sum[:]) != expectedRev {
		return fmt.Errorf("%w: target content changed before replace", ErrConflict)
	}
	return nil
}

func readBoundedHandle(h windows.Handle, limit int64) ([]byte, error) {
	maxRead := limit + 1
	out := make([]byte, 0, minInt64(maxRead, readChunkBytes))
	chunk := make([]byte, readChunkBytes)

	for int64(len(out)) < maxRead {
		remaining := maxRead - int64(len(out))
		want := chunk
		if remaining < int64(len(want)) {
			want = chunk[:remaining]
		}
		var n uint32
		err := windows.ReadFile(h, want, &n, nil)
		if n > 0 {
			out = append(out, want[:n]...)
		}
		if err != nil {
			if errors.Is(err, windows.ERROR_HANDLE_EOF) || errors.Is(err, io.EOF) {
				break
			}
			return nil, mapWin32Error(err)
		}
		if n == 0 {
			break
		}
	}
	if int64(len(out)) > limit {
		return nil, fmt.Errorf("%w: exceeds %d bytes", ErrTooLarge, limit)
	}
	return out, nil
}

func readHandleDACL(h windows.Handle) (*windows.ACL, bool, bool, error) {
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return nil, false, false, mapWin32Error(err)
	}
	ctrl, _, err := sd.Control()
	if err != nil {
		return nil, false, false, mapWin32Error(err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		if errors.Is(err, windows.ERROR_OBJECT_NOT_FOUND) {
			return nil, false, false, nil
		}
		return nil, false, false, mapWin32Error(err)
	}
	isProtected := ctrl&windows.SE_DACL_PROTECTED != 0
	return dacl, true, isProtected, nil
}

func writeTempWithDACL(parentDir verifiedDir, data []byte, dacl *windows.ACL, hasDACL, isProtected bool) (string, error) {
	tempName, err := randomTempName()
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrReplaceFailed, err)
	}
	tempPath := joinWindowsPath(parentDir.path.Path, tempName)
	expectedTemp, err := pathguard.ParsePath(tempPath)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrBoundary, err)
	}

	ptr, err := windows.UTF16PtrFromString(expectedTemp.Path)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	desiredAccess := uint32(windows.GENERIC_WRITE | windows.WRITE_DAC | windows.FILE_READ_ATTRIBUTES)
	flags := uint32(windows.FILE_ATTRIBUTE_NORMAL | windows.FILE_FLAG_OPEN_REPARSE_POINT)
	h, err := windows.CreateFile(ptr, desiredAccess, 0, nil, windows.CREATE_NEW, flags, 0)
	if err != nil {
		return "", mapWin32Error(err)
	}

	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(expectedTemp.Path)
		}
	}()
	defer closeHandle(h)

	if err := verifyTempHandle(parentDir, expectedTemp, h); err != nil {
		return "", err
	}
	if hasDACL {
		secInfo := windows.SECURITY_INFORMATION(windows.DACL_SECURITY_INFORMATION)
		if isProtected {
			secInfo |= windows.PROTECTED_DACL_SECURITY_INFORMATION
		} else {
			secInfo |= windows.UNPROTECTED_DACL_SECURITY_INFORMATION
		}
		if err := windows.SetSecurityInfo(h, windows.SE_FILE_OBJECT, secInfo, nil, nil, dacl, nil); err != nil {
			return "", mapWin32Error(err)
		}
	}
	if err := writeAllHandle(h, data); err != nil {
		return "", err
	}
	if err := windows.FlushFileBuffers(h); err != nil {
		return "", mapWin32Error(err)
	}
	committed = true
	return expectedTemp.Path, nil
}

func verifyTempHandle(parentDir verifiedDir, expected pathguard.Path, h windows.Handle) error {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return mapWin32Error(err)
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return fmt.Errorf("%w: temp file must not be a link", ErrBoundary)
	}
	if info.VolumeSerialNumber != parentDir.identity.volumeSerial {
		return fmt.Errorf("%w: temp file volume mismatch", ErrBoundary)
	}
	actual, err := finalPathFromHandle(h)
	if err != nil {
		return err
	}
	if !parentDir.path.Contains(actual) || !actual.Equal(expected) {
		return fmt.Errorf("%w: temp file resolved outside parent directory", ErrBoundary)
	}
	return nil
}

func writeAllHandle(h windows.Handle, data []byte) error {
	for len(data) > 0 {
		var written uint32
		if err := windows.WriteFile(h, data, &written, nil); err != nil {
			return mapWin32Error(err)
		}
		if written == 0 {
			return fmt.Errorf("%w: short write", ErrReplaceFailed)
		}
		data = data[written:]
	}
	return nil
}

func replaceFileWin32(targetPath, tempPath string) error {
	targetPtr, err := windows.UTF16PtrFromString(targetPath)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	tempPtr, err := windows.UTF16PtrFromString(tempPath)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	r1, _, callErr := procReplaceFileW.Call(
		uintptr(unsafe.Pointer(targetPtr)),
		uintptr(unsafe.Pointer(tempPtr)),
		0,
		uintptr(replaceFileWriteThrough),
		0,
		0,
	)
	if r1 != 0 {
		return nil
	}
	if callErr == nil || callErr == windows.ERROR_SUCCESS {
		return fmt.Errorf("%w: ReplaceFileW failed", ErrReplaceFailed)
	}
	switch {
	case errors.Is(callErr, windows.ERROR_SHARING_VIOLATION):
		return fmt.Errorf("%w: %v", ErrCompetingWriter, callErr)
	case errors.Is(callErr, windows.ERROR_ACCESS_DENIED):
		return fmt.Errorf("%w: %v", ErrPermission, callErr)
	case errors.Is(callErr, windows.ERROR_FILE_NOT_FOUND), errors.Is(callErr, windows.ERROR_PATH_NOT_FOUND):
		return fmt.Errorf("%w: %v", ErrConflict, callErr)
	default:
		return fmt.Errorf("%w: %v", ErrReplaceFailed, callErr)
	}
}

func readUpdatedMetadata(targetPath string, fallbackSize, fallbackMtime int64) (int64, int64) {
	h, err := openRawHandle(targetPath, windows.FILE_READ_ATTRIBUTES, shareAll())
	if err != nil {
		return fallbackSize, fallbackMtime
	}
	defer closeHandle(h)

	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return fallbackSize, fallbackMtime
	}
	size := int64(info.FileSizeHigh)<<32 | int64(info.FileSizeLow)
	return size, info.LastWriteTime.Nanoseconds()
}

func randomTempName() (string, error) {
	var raw [tempRandomBytes]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return ".tenkyu-replace-" + hex.EncodeToString(raw[:]) + ".tmp", nil
}

func shareAll() uint32 {
	return windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE
}

func openRawHandle(path string, desiredAccess, shareMode uint32) (windows.Handle, error) {
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	flags := uint32(windows.FILE_FLAG_BACKUP_SEMANTICS | windows.FILE_FLAG_OPEN_REPARSE_POINT)
	return windows.CreateFile(ptr, desiredAccess, shareMode, nil, windows.OPEN_EXISTING, flags, 0)
}

func closeHandle(h windows.Handle) {
	if h != 0 && h != windows.InvalidHandle {
		_ = windows.CloseHandle(h)
	}
}

func finalPathFromHandle(h windows.Handle) (pathguard.Path, error) {
	buf := make([]uint16, finalPathInitialUnits)
	for {
		n, err := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), 0)
		if err != nil {
			return pathguard.Path{}, mapWin32Error(err)
		}
		if int(n) < len(buf) {
			raw := windows.UTF16ToString(buf[:n])
			parsed, parseErr := pathguard.ParsePath(normalizeFinalPathString(raw))
			if parseErr != nil {
				return pathguard.Path{}, fmt.Errorf("%w: %v", ErrBoundary, parseErr)
			}
			return parsed, nil
		}
		buf = make([]uint16, int(n)+1)
	}
}

func normalizeFinalPathString(raw string) string {
	if rest, ok := strings.CutPrefix(raw, `\\?\UNC\`); ok {
		return `\\` + rest
	}
	if rest, ok := strings.CutPrefix(raw, `\\?\`); ok {
		return rest
	}
	return raw
}

func joinWindowsPath(base, component string) string {
	if strings.HasSuffix(base, `\`) {
		return base + component
	}
	return base + `\` + component
}

func minInt64(a, b int64) int64 {
	if a < b {
		return a
	}
	return b
}

func mapBoundaryOrIOError(err error) error {
	if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
		return fmt.Errorf("%w: %v", ErrBoundary, err)
	}
	return mapWin32Error(err)
}

func mapWin32Error(err error) error {
	switch {
	case errors.Is(err, windows.ERROR_FILE_NOT_FOUND), errors.Is(err, windows.ERROR_PATH_NOT_FOUND):
		return fmt.Errorf("%w: %v", ErrNotFound, err)
	case errors.Is(err, windows.ERROR_SHARING_VIOLATION):
		return fmt.Errorf("%w: %v", ErrCompetingWriter, err)
	case errors.Is(err, windows.ERROR_ACCESS_DENIED):
		return fmt.Errorf("%w: %v", ErrPermission, err)
	default:
		return fmt.Errorf("%w: %v", ErrReplaceFailed, err)
	}
}
