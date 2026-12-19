//go:build windows

package uncworker

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf16"

	"golang.org/x/sys/windows"

	"tenkyu/internal/shared/pathguard"
)

const (
	dirInfoBufferBytes         = 64 * 1024
	maxDirInfoBufferBytes      = 1024 * 1024
	fileFullDirInfoHeaderBytes = 68
	finalPathInitialUnits      = 512
	readChunkBytes             = 32 * 1024
	volumeNameBufferUnits      = 64
	utf16UnitBytes             = 2

	remoteProtocolInfoBytes        = 116
	remoteProtocolOffsetProtocol   = 4
	remoteProtocolOffsetMajor      = 8
	remoteProtocolOffsetMinor      = 10
	remoteProtocolOffsetRevision   = 12
	remoteProtocolProviderTemplate = "wnnc:0x%08x"

	dirInfoOffsetNext          = 0
	dirInfoOffsetLastWriteLow  = 24
	dirInfoOffsetLastWriteHigh = 28
	dirInfoOffsetEndOfFile     = 40
	dirInfoOffsetAttributes    = 56
	dirInfoOffsetNameLength    = 60
)

type fixedRoot struct {
	resolved      pathguard.ResolvedRoot
	finalPath     pathguard.Path
	volumeSerial  uint32
	fileIndexHigh uint32
	fileIndexLow  uint32
}

type verifiedHandleInfo struct {
	FinalPath pathguard.Path
	IsDir     bool
	Size      int64
	MtimeNS   int64
}

type verifiedHandle = windows.Handle

func initFixedRoot(root pathguard.Path) (*fixedRoot, error) {
	resolved, err := pathguard.ResolveRoot(root)
	if err != nil {
		return nil, &ProtocolError{Code: ErrCodeBoundaryDenied, Message: err.Error()}
	}
	h, err := openRawHandle(resolved.Path(), windows.FILE_READ_ATTRIBUTES)
	if err != nil {
		return nil, mapWin32Error(err)
	}
	defer closeVerifiedHandle(h)

	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return nil, mapWin32Error(err)
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return nil, &ProtocolError{Code: ErrCodeBoundaryDenied, Message: "root must not be a link or junction"}
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 {
		return nil, &ProtocolError{Code: ErrCodeBoundaryDenied, Message: "root is not a directory"}
	}
	finalPath, err := finalPathFromHandle(h)
	if err != nil {
		return nil, err
	}
	if finalPath.Environment != resolved.Root().Environment {
		return nil, &ProtocolError{Code: ErrCodeBoundaryDenied, Message: "root environment changed"}
	}
	return &fixedRoot{
		resolved:      resolved,
		finalPath:     finalPath,
		volumeSerial:  info.VolumeSerialNumber,
		fileIndexHigh: info.FileIndexHigh,
		fileIndexLow:  info.FileIndexLow,
	}, nil
}

func verifyRootIdentity(fr *fixedRoot) error {
	h, err := openRawHandle(fr.finalPath.Path, windows.FILE_READ_ATTRIBUTES)
	if err != nil {
		if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
			return &ProtocolError{Code: ErrCodeBoundaryDenied, Message: "root identity missing"}
		}
		return mapWin32Error(err)
	}
	defer closeVerifiedHandle(h)

	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return mapWin32Error(err)
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return &ProtocolError{Code: ErrCodeBoundaryDenied, Message: "root replaced by link or junction"}
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 {
		return &ProtocolError{Code: ErrCodeBoundaryDenied, Message: "root is no longer a directory"}
	}
	if info.VolumeSerialNumber != fr.volumeSerial ||
		info.FileIndexHigh != fr.fileIndexHigh ||
		info.FileIndexLow != fr.fileIndexLow {
		return &ProtocolError{Code: ErrCodeBoundaryDenied, Message: "root directory identity changed"}
	}
	actual, err := finalPathFromHandle(h)
	if err != nil {
		return err
	}
	if !fr.finalPath.Equal(actual) {
		return &ProtocolError{Code: ErrCodeBoundaryDenied, Message: "root final path changed"}
	}
	return nil
}

func openVerifiedDirHandle(fr *fixedRoot, components []string, beforeFinalOpen func()) (verifiedHandle, verifiedHandleInfo, error) {
	return openVerifiedHandle(fr, components, windows.FILE_LIST_DIRECTORY|windows.FILE_READ_ATTRIBUTES, beforeFinalOpen)
}

func openVerifiedStatHandle(fr *fixedRoot, components []string, beforeFinalOpen func()) (verifiedHandle, verifiedHandleInfo, error) {
	return openVerifiedHandle(fr, components, windows.FILE_READ_ATTRIBUTES, beforeFinalOpen)
}

func openVerifiedReadHandle(fr *fixedRoot, components []string, beforeFinalOpen func()) (verifiedHandle, verifiedHandleInfo, error) {
	return openVerifiedHandle(fr, components, windows.FILE_READ_DATA|windows.FILE_READ_ATTRIBUTES, beforeFinalOpen)
}

func openVerifiedHandle(fr *fixedRoot, components []string, desiredAccess uint32, beforeFinalOpen func()) (verifiedHandle, verifiedHandleInfo, error) {
	if err := verifyRootIdentity(fr); err != nil {
		return 0, verifiedHandleInfo{}, err
	}

	curPath := fr.finalPath.Path
	for i := 0; i+1 < len(components); i++ {
		curPath = joinWindowsPath(curPath, components[i])
		if err := verifyIntermediateDir(fr, curPath); err != nil {
			return 0, verifiedHandleInfo{}, err
		}
	}

	if beforeFinalOpen != nil {
		beforeFinalOpen()
	}

	targetPath := fr.finalPath.Path
	if len(components) > 0 {
		targetPath = joinWindowsPath(curPath, components[len(components)-1])
	}
	expected, err := pathguard.ParsePath(targetPath)
	if err != nil {
		return 0, verifiedHandleInfo{}, &ProtocolError{Code: ErrCodeBoundaryDenied, Message: err.Error()}
	}

	h, err := openRawHandle(targetPath, desiredAccess)
	if err != nil {
		return 0, verifiedHandleInfo{}, mapWin32Error(err)
	}
	info, err := inspectOpenedHandle(fr, h, expected, len(components) == 0)
	if err != nil {
		closeVerifiedHandle(h)
		return 0, verifiedHandleInfo{}, err
	}
	// Re-check root after opening the target handle to catch concurrent root swaps.
	if err := verifyRootIdentity(fr); err != nil {
		closeVerifiedHandle(h)
		return 0, verifiedHandleInfo{}, err
	}
	return h, info, nil
}

func verifyIntermediateDir(fr *fixedRoot, dirPath string) error {
	expected, err := pathguard.ParsePath(dirPath)
	if err != nil {
		return &ProtocolError{Code: ErrCodeBoundaryDenied, Message: err.Error()}
	}
	h, err := openRawHandle(dirPath, windows.FILE_READ_ATTRIBUTES)
	if err != nil {
		return mapWin32Error(err)
	}
	defer closeVerifiedHandle(h)

	info, err := inspectOpenedHandle(fr, h, expected, false)
	if err != nil {
		return err
	}
	if !info.IsDir {
		return &ProtocolError{Code: ErrCodeBoundaryDenied, Message: "intermediate path is not a directory"}
	}
	return nil
}

func inspectOpenedHandle(fr *fixedRoot, h windows.Handle, expected pathguard.Path, isRoot bool) (verifiedHandleInfo, error) {
	var fileInfo windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &fileInfo); err != nil {
		return verifiedHandleInfo{}, mapWin32Error(err)
	}
	if fileInfo.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return verifiedHandleInfo{}, &ProtocolError{Code: ErrCodeBoundaryDenied, Message: "links and junctions are not allowed"}
	}
	if fileInfo.VolumeSerialNumber != fr.volumeSerial {
		return verifiedHandleInfo{}, &ProtocolError{Code: ErrCodeBoundaryDenied, Message: "volume mismatch"}
	}
	if isRoot && (fileInfo.FileIndexHigh != fr.fileIndexHigh || fileInfo.FileIndexLow != fr.fileIndexLow) {
		return verifiedHandleInfo{}, &ProtocolError{Code: ErrCodeBoundaryDenied, Message: "root directory identity changed"}
	}
	actual, err := finalPathFromHandle(h)
	if err != nil {
		return verifiedHandleInfo{}, err
	}
	if actual.Environment != fr.finalPath.Environment || !fr.finalPath.Contains(actual) || !actual.Equal(expected) {
		return verifiedHandleInfo{}, &ProtocolError{Code: ErrCodeBoundaryDenied, Message: "handle resolved outside root boundary"}
	}

	isDir := fileInfo.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0
	var size int64
	if !isDir {
		size = int64(fileInfo.FileSizeHigh)<<32 | int64(fileInfo.FileSizeLow)
	}
	return verifiedHandleInfo{
		FinalPath: actual,
		IsDir:     isDir,
		Size:      size,
		MtimeNS:   fileInfo.LastWriteTime.Nanoseconds(),
	}, nil
}

func openRawHandle(path string, desiredAccess uint32) (windows.Handle, error) {
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	shareMode := uint32(windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE)
	flags := uint32(windows.FILE_FLAG_BACKUP_SEMANTICS | windows.FILE_FLAG_OPEN_REPARSE_POINT)
	return windows.CreateFile(ptr, desiredAccess, shareMode, nil, windows.OPEN_EXISTING, flags, 0)
}

func closeVerifiedHandle(h verifiedHandle) {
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
				return pathguard.Path{}, &ProtocolError{Code: ErrCodeBoundaryDenied, Message: parseErr.Error()}
			}
			return parsed, nil
		}
		buf = make([]uint16, int(n)+1)
	}
}

func listDirHandle(ctx context.Context, h verifiedHandle, relPrefix string, env pathguard.Environment, emit func(ListEntry) error) error {
	buf := make([]byte, dirInfoBufferBytes)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := windows.GetFileInformationByHandleEx(h, windows.FileFullDirectoryInfo, &buf[0], uint32(len(buf)))
		if err != nil {
			if errors.Is(err, windows.ERROR_NO_MORE_FILES) {
				return nil
			}
			if (errors.Is(err, windows.ERROR_MORE_DATA) || errors.Is(err, windows.ERROR_INSUFFICIENT_BUFFER)) && len(buf) < maxDirInfoBufferBytes {
				buf = make([]byte, len(buf)*2)
				continue
			}
			return mapWin32Error(err)
		}
		if err := emitDirEntries(ctx, buf, relPrefix, env, emit); err != nil {
			return err
		}
	}
}

func emitDirEntries(ctx context.Context, buf []byte, relPrefix string, env pathguard.Environment, emit func(ListEntry) error) error {
	offset := 0
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if offset+fileFullDirInfoHeaderBytes > len(buf) {
			return &ProtocolError{Code: ErrCodeIOError, Message: "truncated directory entry buffer"}
		}
		nextOffset := binary.LittleEndian.Uint32(buf[offset+dirInfoOffsetNext : offset+dirInfoOffsetNext+4])
		nameLen := binary.LittleEndian.Uint32(buf[offset+dirInfoOffsetNameLength : offset+dirInfoOffsetNameLength+4])
		nameStart := offset + fileFullDirInfoHeaderBytes
		nameEnd := nameStart + int(nameLen)
		if nameLen%utf16UnitBytes != 0 || nameEnd > len(buf) {
			return &ProtocolError{Code: ErrCodeIOError, Message: "invalid directory entry name length"}
		}

		name := decodeUTF16LE(buf[nameStart:nameEnd])
		if name != "." && name != ".." {
			attrs := binary.LittleEndian.Uint32(buf[offset+dirInfoOffsetAttributes : offset+dirInfoOffsetAttributes+4])
			if attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT == 0 &&
				!IsExcludedSegment(name, env) &&
				ValidateRelativePath(name) == nil {
				ft := windows.Filetime{
					LowDateTime:  binary.LittleEndian.Uint32(buf[offset+dirInfoOffsetLastWriteLow : offset+dirInfoOffsetLastWriteLow+4]),
					HighDateTime: binary.LittleEndian.Uint32(buf[offset+dirInfoOffsetLastWriteHigh : offset+dirInfoOffsetLastWriteHigh+4]),
				}
				isDir := attrs&windows.FILE_ATTRIBUTE_DIRECTORY != 0
				var size int64
				if !isDir {
					size = int64(binary.LittleEndian.Uint64(buf[offset+dirInfoOffsetEndOfFile : offset+dirInfoOffsetEndOfFile+8]))
				}
				entryRel := name
				if relPrefix != "" {
					entryRel = relPrefix + "/" + name
				}
				if emit != nil {
					if err := emit(ListEntry{
						Name:    name,
						RelPath: entryRel,
						IsDir:   isDir,
						Size:    size,
						MtimeNS: ft.Nanoseconds(),
					}); err != nil {
						return err
					}
				}
			}
		}

		if nextOffset == 0 {
			return nil
		}
		offset += int(nextOffset)
	}
}

func readFileHandle(h verifiedHandle, limit int64) ([]byte, bool, error) {
	if limit <= 0 || limit > MaxDocumentBytes {
		limit = MaxDocumentBytes
	}
	return readFileHandleUpTo(h, limit)
}

// readFileHandleUpTo reads limit+1 bytes at most; callers bound limit themselves.
func readFileHandleUpTo(h verifiedHandle, limit int64) ([]byte, bool, error) {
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
			return nil, false, mapWin32Error(err)
		}
		if n == 0 {
			break
		}
	}
	if int64(len(out)) > limit {
		return out[:limit], true, nil
	}
	return out, false, nil
}

func queryVolumeFileSystem(h verifiedHandle) string {
	var fsName [volumeNameBufferUnits]uint16
	err := windows.GetVolumeInformationByHandle(h, nil, 0, nil, nil, nil, &fsName[0], uint32(len(fsName)))
	if err != nil {
		return ""
	}
	return windows.UTF16ToString(fsName[:])
}

// queryShareAttributes reads the remote protocol and file system name from a read-only handle.
func queryShareAttributes(h verifiedHandle) (ShareAttributes, error) {
	var info [remoteProtocolInfoBytes]byte
	if err := windows.GetFileInformationByHandleEx(h, windows.FileRemoteProtocolInfo, &info[0], uint32(len(info))); err != nil {
		return ShareAttributes{}, fmt.Errorf("%w: remote protocol: %v", errAttributesUnavailable, err)
	}
	var fsName [volumeNameBufferUnits]uint16
	if err := windows.GetVolumeInformationByHandle(h, nil, 0, nil, nil, nil, &fsName[0], uint32(len(fsName))); err != nil {
		return ShareAttributes{}, fmt.Errorf("%w: volume: %v", errAttributesUnavailable, err)
	}
	attrs := ShareAttributes{FileSystem: windows.UTF16ToString(fsName[:])}
	if protocol := binary.LittleEndian.Uint32(info[remoteProtocolOffsetProtocol:]); protocol != 0 {
		attrs.Provider = fmt.Sprintf(remoteProtocolProviderTemplate, protocol)
		attrs.ProviderVersion = fmt.Sprintf("%d.%d.%d",
			binary.LittleEndian.Uint16(info[remoteProtocolOffsetMajor:]),
			binary.LittleEndian.Uint16(info[remoteProtocolOffsetMinor:]),
			binary.LittleEndian.Uint16(info[remoteProtocolOffsetRevision:]))
	}
	return attrs, nil
}

func decodeUTF16LE(raw []byte) string {
	units := make([]uint16, len(raw)/utf16UnitBytes)
	for i := range units {
		units[i] = binary.LittleEndian.Uint16(raw[i*utf16UnitBytes : (i+1)*utf16UnitBytes])
	}
	return string(utf16.Decode(units))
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

func mapWin32Error(err error) error {
	switch {
	case errors.Is(err, windows.ERROR_FILE_NOT_FOUND), errors.Is(err, windows.ERROR_PATH_NOT_FOUND):
		return &ProtocolError{Code: ErrCodeNotFound, Message: err.Error()}
	case errors.Is(err, windows.ERROR_ACCESS_DENIED):
		return &ProtocolError{Code: ErrCodePermissionDenied, Message: err.Error()}
	default:
		return &ProtocolError{Code: ErrCodeIOError, Message: fmt.Sprintf("windows io error: %v", err)}
	}
}
