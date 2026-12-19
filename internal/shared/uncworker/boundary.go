package uncworker

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"sync"

	"tenkyu/internal/shared/pathguard"
	"tenkyu/internal/shared/safereplace"
)

const (
	gitFileName   = ".git"
	gitConfigName = "config"
)

var excludedBranches = map[string]struct{}{
	".git":         {},
	"node_modules": {},
	"target":       {},
	"dist":         {},
	"build":        {},
	"vendor":       {},
	"third_party":  {},
	"gopath":       {},
	"GOPATH":       {},
	".venv":        {},
	"__pycache__":  {},
}

// VerifiedTarget describes a handle-verified filesystem target inside the fixed root.
type VerifiedTarget struct {
	Root         pathguard.ResolvedRoot
	RelPath      string
	AbsolutePath string
	FinalPath    pathguard.Path
	IsDir        bool
	Size         int64
	MtimeNS      int64
}

// FSHandlerOptions holds package-internal test hooks; the product build sets none (ADR-004).
type FSHandlerOptions struct {
	beforeFinalOpen func()
	queryAttributes AttributeQuery
	allowlist       []ShareAttributes
	replaceFunc     func(ctx context.Context, target VerifiedTarget, req ReplaceRequest) (ReplaceResult, error)
	replaceOptions  safereplace.Options
}

// FSHandler implements worker operations confined to a handle-fixed root boundary.
type FSHandler struct {
	mu    sync.Mutex
	fixed *fixedRoot
	opts  FSHandlerOptions
}

// NewFSHandler returns an FSHandler with default options.
func NewFSHandler() *FSHandler {
	return &FSHandler{}
}

// NewFSHandlerWithOptions returns an FSHandler configured with opts.
func NewFSHandlerWithOptions(opts FSHandlerOptions) *FSHandler {
	return &FSHandler{opts: opts}
}

// IsExcludedSegment reports whether a single path segment belongs to an excluded branch.
func IsExcludedSegment(name string, env pathguard.Environment) bool {
	key := name
	if env != pathguard.EnvironmentWSL2 {
		key = strings.ToLower(name)
	}
	_, excluded := excludedBranches[key]
	return excluded
}

// ValidateBoundaryRelPath validates lexical safety and excluded branches for a relative path.
func ValidateBoundaryRelPath(rel string, env pathguard.Environment) ([]string, error) {
	if err := ValidateRelativePath(rel); err != nil {
		return nil, &ProtocolError{Code: ErrCodeBoundaryDenied, Message: err.Error()}
	}
	normalized := strings.ReplaceAll(rel, "/", "\\")
	raw := strings.Split(normalized, `\`)
	components := make([]string, 0, len(raw))
	for _, component := range raw {
		if component == "" || component == "." {
			continue
		}
		if IsExcludedSegment(component, env) {
			return nil, &ProtocolError{
				Code:    ErrCodeBoundaryDenied,
				Message: fmt.Sprintf("excluded branch %q", component),
			}
		}
		components = append(components, component)
	}
	return components, nil
}

// Init resolves and fixes the on-disk identity of root for subsequent worker calls.
func (h *FSHandler) Init(ctx context.Context, root pathguard.Path) (InitResult, error) {
	if err := ctx.Err(); err != nil {
		return InitResult{}, err
	}
	fr, err := initFixedRoot(root)
	if err != nil {
		return InitResult{}, err
	}
	h.mu.Lock()
	h.fixed = fr
	h.mu.Unlock()
	return InitResult{
		Root:         fr.resolved.Root().Path,
		ResolvedRoot: fr.finalPath.Path,
	}, nil
}

// List streams verified directory entries under relPath, skipping links and excluded branches.
func (h *FSHandler) List(ctx context.Context, relPath string, emit func(ListEntry) error) error {
	fr, components, err := h.prepare(ctx, relPath)
	if err != nil {
		return err
	}
	handle, info, err := openVerifiedDirHandle(fr, components, h.opts.beforeFinalOpen)
	if err != nil {
		return err
	}
	defer closeVerifiedHandle(handle)

	if !info.IsDir {
		return &ProtocolError{Code: ErrCodeInvalidRequest, Message: "list target is not a directory"}
	}
	return listDirHandle(ctx, handle, strings.Join(components, "/"), fr.finalPath.Environment, emit)
}

// Stat returns metadata and volume attributes for a boundary-verified target.
func (h *FSHandler) Stat(ctx context.Context, relPath string) (StatResult, error) {
	fr, components, err := h.prepare(ctx, relPath)
	if err != nil {
		return StatResult{}, err
	}
	handle, info, err := openVerifiedStatHandle(fr, components, h.opts.beforeFinalOpen)
	if err != nil {
		return StatResult{}, err
	}
	defer closeVerifiedHandle(handle)

	res := StatResult{
		RelPath:    strings.Join(components, "/"),
		IsDir:      info.IsDir,
		Size:       info.Size,
		MtimeNS:    info.MtimeNS,
		FileSystem: queryVolumeFileSystem(handle),
	}
	if !info.IsDir {
		capability := h.checkCapability(handle, newVerifiedTarget(fr, components, info))
		res.Capability = &capability
	}
	return res, nil
}

// Read returns up to maxBytes of a boundary-verified file encoded as Base64.
func (h *FSHandler) Read(ctx context.Context, relPath string, maxBytes int64) (ReadResult, error) {
	fr, components, err := h.prepare(ctx, relPath)
	if err != nil {
		return ReadResult{}, err
	}
	handle, info, err := openVerifiedReadHandle(fr, components, h.opts.beforeFinalOpen)
	if err != nil {
		return ReadResult{}, err
	}
	defer closeVerifiedHandle(handle)

	if info.IsDir {
		return ReadResult{}, &ProtocolError{Code: ErrCodeInvalidRequest, Message: "read target is a directory"}
	}
	limit := maxBytes
	if limit <= 0 || limit > MaxDocumentBytes {
		limit = MaxDocumentBytes
	}
	data, truncated, err := readFileHandle(handle, limit)
	if err != nil {
		return ReadResult{}, err
	}
	return ReadResult{
		RelPath:       strings.Join(components, "/"),
		ContentBase64: base64.StdEncoding.EncodeToString(data),
		Size:          info.Size,
		MtimeNS:       info.MtimeNS,
		Truncated:     truncated,
	}, nil
}

// ReadImage reads one regular file up to MaxImageBytes inside the fixed root (spec 005).
func (h *FSHandler) ReadImage(ctx context.Context, relPath string) (ImageReadResult, error) {
	fr, components, err := h.prepare(ctx, relPath)
	if err != nil {
		return ImageReadResult{}, err
	}
	handle, info, err := openVerifiedReadHandle(fr, components, h.opts.beforeFinalOpen)
	if err != nil {
		return ImageReadResult{}, err
	}
	defer closeVerifiedHandle(handle)

	if info.IsDir {
		return ImageReadResult{}, &ProtocolError{Code: ErrCodeInvalidRequest, Message: "read target is a directory"}
	}
	data, truncated, err := readFileHandleUpTo(handle, MaxImageBytes)
	if err != nil {
		return ImageReadResult{}, err
	}
	return ImageReadResult{Data: data, Size: info.Size, MtimeNS: info.MtimeNS, Truncated: truncated}, nil
}

// ReadGitFile reads the regular `.git` file under relDir up to MaxGitFileBytes; the gitdir it names is not opened.
func (h *FSHandler) ReadGitFile(ctx context.Context, relDir string) (ReadResult, error) {
	fr, components, err := h.prepare(ctx, relDir)
	if err != nil {
		return ReadResult{}, err
	}
	if len(components) == 0 {
		return ReadResult{}, &ProtocolError{Code: ErrCodeBoundaryDenied, Message: "git file directory is the root"}
	}
	components = append(components, gitFileName)
	handle, info, err := openVerifiedReadHandle(fr, components, h.opts.beforeFinalOpen)
	if err != nil {
		return ReadResult{}, err
	}
	defer closeVerifiedHandle(handle)

	if info.IsDir {
		return ReadResult{}, &ProtocolError{Code: ErrCodeInvalidRequest, Message: "git file is a directory"}
	}
	if info.Size > MaxGitFileBytes {
		return ReadResult{RelPath: strings.Join(components, "/"), Size: info.Size, MtimeNS: info.MtimeNS, Truncated: true}, nil
	}
	data, truncated, err := readFileHandle(handle, MaxGitFileBytes)
	if err != nil {
		return ReadResult{}, err
	}
	return ReadResult{
		RelPath:       strings.Join(components, "/"),
		ContentBase64: base64.StdEncoding.EncodeToString(data),
		Size:          info.Size,
		MtimeNS:       info.MtimeNS,
		Truncated:     truncated,
	}, nil
}

// ReadGitConfig reads `<relDir>/.git/config` up to MaxGitConfigBytes; a `.git` that is not a regular directory is not_found.
func (h *FSHandler) ReadGitConfig(ctx context.Context, relDir string) (ReadResult, error) {
	fr, components, err := h.prepare(ctx, relDir)
	if err != nil {
		return ReadResult{}, err
	}
	gitDir := append(append([]string(nil), components...), gitFileName)
	dirHandle, dirInfo, err := openVerifiedStatHandle(fr, gitDir, h.opts.beforeFinalOpen)
	if err != nil {
		return ReadResult{}, err
	}
	closeVerifiedHandle(dirHandle)
	if !dirInfo.IsDir {
		return ReadResult{}, &ProtocolError{Code: ErrCodeNotFound, Message: "git directory not found"}
	}
	configPath := append(gitDir, gitConfigName)
	handle, info, err := openVerifiedReadHandle(fr, configPath, h.opts.beforeFinalOpen)
	if err != nil {
		return ReadResult{}, err
	}
	defer closeVerifiedHandle(handle)
	if info.IsDir {
		return ReadResult{}, &ProtocolError{Code: ErrCodeNotFound, Message: "git config not found"}
	}
	rel := strings.Join(configPath, "/")
	if info.Size > MaxGitConfigBytes {
		return ReadResult{RelPath: rel, Size: info.Size, MtimeNS: info.MtimeNS, Truncated: true}, nil
	}
	data, truncated, err := readFileHandle(handle, MaxGitConfigBytes)
	if err != nil {
		return ReadResult{}, err
	}
	return ReadResult{
		RelPath:       rel,
		ContentBase64: base64.StdEncoding.EncodeToString(data),
		Size:          info.Size,
		MtimeNS:       info.MtimeNS,
		Truncated:     truncated,
	}, nil
}

// Replace re-checks boundary and capability, then delegates the byte update to safereplace.
func (h *FSHandler) Replace(ctx context.Context, req ReplaceRequest) (ReplaceResult, error) {
	fr, components, err := h.prepare(ctx, req.RelPath)
	if err != nil {
		return ReplaceResult{}, err
	}
	handle, info, err := openVerifiedStatHandle(fr, components, h.opts.beforeFinalOpen)
	if err != nil {
		return ReplaceResult{}, err
	}
	target := newVerifiedTarget(fr, components, info)
	capability := Capability{}
	if !info.IsDir {
		capability = h.checkCapability(handle, target)
	}
	closeVerifiedHandle(handle)

	if info.IsDir {
		return ReplaceResult{}, &ProtocolError{Code: ErrCodeInvalidRequest, Message: "replace target is a directory"}
	}
	if !capability.Editable {
		return ReplaceResult{}, capabilityDeniedError(capability.ReasonCode)
	}
	if h.opts.replaceFunc != nil {
		return h.opts.replaceFunc(ctx, target, req)
	}
	res, err := safereplace.ReplaceWithOptions(ctx, safereplace.ReplaceRequest{
		Root:             fr.resolved.Root(),
		RelPath:          strings.Join(components, `\`),
		ExpectedRevision: req.Revision,
		MarkerOffset:     req.MarkerOffset,
		Done:             req.Done,
	}, h.opts.replaceOptions)
	if err != nil {
		return ReplaceResult{}, mapSafeReplaceError(err)
	}
	return ReplaceResult{
		RelPath:  target.RelPath,
		Revision: res.Revision,
		MtimeNS:  res.MtimeNS,
		Size:     res.Size,
		Changed:  res.Changed,
	}, nil
}

func (h *FSHandler) checkCapability(handle verifiedHandle, target VerifiedTarget) Capability {
	var attrs ShareAttributes
	var err error
	if h.opts.queryAttributes != nil {
		attrs, err = h.opts.queryAttributes(target)
	} else {
		attrs, err = queryShareAttributes(handle)
	}
	allowlist := productAllowlist
	if h.opts.allowlist != nil {
		allowlist = h.opts.allowlist
	}
	return evaluateCapability(attrs, err, allowlist)
}

func newVerifiedTarget(fr *fixedRoot, components []string, info verifiedHandleInfo) VerifiedTarget {
	return VerifiedTarget{
		Root:         fr.resolved,
		RelPath:      strings.Join(components, "/"),
		AbsolutePath: info.FinalPath.Path,
		FinalPath:    info.FinalPath,
		IsDir:        info.IsDir,
		Size:         info.Size,
		MtimeNS:      info.MtimeNS,
	}
}

func mapSafeReplaceError(err error) error {
	code := ErrCodeIOError
	switch {
	case errors.Is(err, safereplace.ErrInvalidInput):
		code = ErrCodeInvalidRequest
	case errors.Is(err, safereplace.ErrBoundary), errors.Is(err, safereplace.ErrMultipleLinks):
		code = ErrCodeBoundaryDenied
	case errors.Is(err, safereplace.ErrNotFound):
		code = ErrCodeNotFound
	case errors.Is(err, safereplace.ErrPermission):
		code = ErrCodePermissionDenied
	case errors.Is(err, safereplace.ErrConflict), errors.Is(err, safereplace.ErrCompetingWriter):
		code = ErrCodeConflict
	case errors.Is(err, safereplace.ErrTooLarge):
		code = ErrCodeTooLarge
	}
	return &ProtocolError{Code: code, Message: err.Error()}
}

func (h *FSHandler) prepare(ctx context.Context, relPath string) (*fixedRoot, []string, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	h.mu.Lock()
	fr := h.fixed
	h.mu.Unlock()
	if fr == nil {
		return nil, nil, &ProtocolError{
			Code:    ErrCodeNotInitialized,
			Message: "worker not initialized",
		}
	}
	components, err := ValidateBoundaryRelPath(relPath, fr.finalPath.Environment)
	if err != nil {
		return nil, nil, err
	}
	return fr, components, nil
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
