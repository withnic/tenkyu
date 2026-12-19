package uncworker

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"tenkyu/internal/shared/pathguard"
)

// Handler executes validated worker operations once a root boundary is wired.
type Handler interface {
	Init(ctx context.Context, root pathguard.Path) (InitResult, error)
	List(ctx context.Context, relPath string, emit func(ListEntry) error) error
	Stat(ctx context.Context, relPath string) (StatResult, error)
	Read(ctx context.Context, relPath string, maxBytes int64) (ReadResult, error)
	Replace(ctx context.Context, req ReplaceRequest) (ReplaceResult, error)
}

// GitFileHandler is implemented by handlers that can read the `.git` file of a worktree directory.
type GitFileHandler interface {
	ReadGitFile(ctx context.Context, relDir string) (ReadResult, error)
}

// GitConfigHandler is implemented by handlers that can read `.git/config` of a repository directory.
type GitConfigHandler interface {
	ReadGitConfig(ctx context.Context, relDir string) (ReadResult, error)
}

// ImageHandler is implemented by handlers that can read one image up to MaxImageBytes.
type ImageHandler interface {
	ReadImage(ctx context.Context, relPath string) (ImageReadResult, error)
}

type rejectHandler struct{}

// NewRejectHandler returns a Handler that refuses all operations until boundary checks are connected.
func NewRejectHandler() Handler {
	return rejectHandler{}
}

func boundaryUnconfiguredError() error {
	return &ProtocolError{
		Code:    ErrCodeBoundaryUnconfigured,
		Message: "boundary check is not connected",
	}
}

func (rejectHandler) Init(context.Context, pathguard.Path) (InitResult, error) {
	return InitResult{}, boundaryUnconfiguredError()
}

func (rejectHandler) List(context.Context, string, func(ListEntry) error) error {
	return boundaryUnconfiguredError()
}

func (rejectHandler) Stat(context.Context, string) (StatResult, error) {
	return StatResult{}, boundaryUnconfiguredError()
}

func (rejectHandler) Read(context.Context, string, int64) (ReadResult, error) {
	return ReadResult{}, boundaryUnconfiguredError()
}

func (rejectHandler) Replace(context.Context, ReplaceRequest) (ReplaceResult, error) {
	return ReplaceResult{}, boundaryUnconfiguredError()
}

// RunWorker runs the child JSON Lines dispatch loop over stdin and stdout.
func RunWorker(ctx context.Context, stdin io.Reader, stdout io.Writer, handler Handler) error {
	if handler == nil {
		handler = NewRejectHandler()
	}
	br := bufio.NewReaderSize(stdin, MaxLineBytes)
	initialized := false

	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		line, err := readLineLimited(br, MaxLineBytes)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			if errors.Is(err, ErrLineTooLong) {
				_ = writeErrorResponse(stdout, "", ErrCodeInvalidRequest, err.Error())
			}
			return err
		}
		var req Request
		if err := json.Unmarshal(line, &req); err != nil {
			_ = writeErrorResponse(stdout, "", ErrCodeInvalidRequest, fmt.Sprintf("invalid json: %v", err))
			return fmt.Errorf("%w: %v", ErrProtocol, err)
		}
		if req.ID == "" {
			_ = writeErrorResponse(stdout, "", ErrCodeInvalidRequest, "missing request id")
			return fmt.Errorf("%w: missing request id", ErrProtocol)
		}
		if !initialized {
			if req.Op != OpInit {
				_ = writeErrorResponse(stdout, req.ID, ErrCodeNotInitialized, "init is required before operations")
				return ErrNotInitialized
			}
			parsedRoot, err := pathguard.ParsePath(req.Root)
			if err != nil {
				_ = writeErrorResponse(stdout, req.ID, ErrCodeBoundaryDenied, err.Error())
				continue
			}
			res, err := handler.Init(ctx, parsedRoot)
			if err != nil {
				_ = writeMappedError(stdout, req.ID, err)
				continue
			}
			initialized = true
			if err := writeDataResponse(stdout, req.ID, res, true); err != nil {
				return err
			}
			continue
		}

		if err := dispatchRequest(ctx, stdout, handler, req); err != nil {
			return err
		}
	}
}

func dispatchRequest(ctx context.Context, stdout io.Writer, handler Handler, req Request) error {
	switch req.Op {
	case OpInit:
		return writeErrorResponse(stdout, req.ID, ErrCodeInvalidRequest, "worker already initialized")
	case OpList:
		if err := ValidateRelativePath(req.RelPath); err != nil {
			return writeErrorResponse(stdout, req.ID, ErrCodeBoundaryDenied, err.Error())
		}
		err := handler.List(ctx, req.RelPath, func(entry ListEntry) error {
			return writeDataResponse(stdout, req.ID, entry, false)
		})
		if err != nil {
			return writeMappedError(stdout, req.ID, err)
		}
		return writeLineLimited(stdout, Response{ID: req.ID, End: true}, MaxLineBytes)
	case OpStat:
		if err := ValidateRelativePath(req.RelPath); err != nil {
			return writeErrorResponse(stdout, req.ID, ErrCodeBoundaryDenied, err.Error())
		}
		res, err := handler.Stat(ctx, req.RelPath)
		if err != nil {
			return writeMappedError(stdout, req.ID, err)
		}
		return writeDataResponse(stdout, req.ID, res, true)
	case OpRead:
		if err := ValidateRelativePath(req.RelPath); err != nil {
			return writeErrorResponse(stdout, req.ID, ErrCodeBoundaryDenied, err.Error())
		}
		res, err := handler.Read(ctx, req.RelPath, req.MaxBytes)
		if err != nil {
			return writeMappedError(stdout, req.ID, err)
		}
		return writeDataResponse(stdout, req.ID, res, true)
	case OpReadGitFile:
		if err := ValidateRelativePath(req.RelPath); err != nil {
			return writeErrorResponse(stdout, req.ID, ErrCodeBoundaryDenied, err.Error())
		}
		gitHandler, ok := handler.(GitFileHandler)
		if !ok {
			return writeErrorResponse(stdout, req.ID, ErrCodeBoundaryUnconfigured, "git file read is not supported")
		}
		res, err := gitHandler.ReadGitFile(ctx, req.RelPath)
		if err != nil {
			return writeMappedError(stdout, req.ID, err)
		}
		return writeDataResponse(stdout, req.ID, res, true)
	case OpReadGitConfig:
		if err := ValidateRelativePath(req.RelPath); err != nil {
			return writeErrorResponse(stdout, req.ID, ErrCodeBoundaryDenied, err.Error())
		}
		configHandler, ok := handler.(GitConfigHandler)
		if !ok {
			return writeErrorResponse(stdout, req.ID, ErrCodeBoundaryUnconfigured, "git config read is not supported")
		}
		res, err := configHandler.ReadGitConfig(ctx, req.RelPath)
		if err != nil {
			return writeMappedError(stdout, req.ID, err)
		}
		return writeDataResponse(stdout, req.ID, res, true)
	case OpReadImage:
		if err := ValidateRelativePath(req.RelPath); err != nil {
			return writeErrorResponse(stdout, req.ID, ErrCodeBoundaryDenied, err.Error())
		}
		imageHandler, ok := handler.(ImageHandler)
		if !ok {
			return writeErrorResponse(stdout, req.ID, ErrCodeBoundaryUnconfigured, "image read is not supported")
		}
		res, err := imageHandler.ReadImage(ctx, req.RelPath)
		if err != nil {
			return writeMappedError(stdout, req.ID, err)
		}
		return writeImageChunks(stdout, req.ID, res)
	case OpReplace:
		if err := ValidateRelativePath(req.RelPath); err != nil {
			return writeErrorResponse(stdout, req.ID, ErrCodeBoundaryDenied, err.Error())
		}
		if req.Done == nil {
			return writeErrorResponse(stdout, req.ID, ErrCodeInvalidRequest, "missing done flag")
		}
		res, err := handler.Replace(ctx, ReplaceRequest{
			RelPath:      req.RelPath,
			Revision:     req.Revision,
			MarkerOffset: req.MarkerOffset,
			Done:         *req.Done,
		})
		if err != nil {
			return writeMappedError(stdout, req.ID, err)
		}
		return writeDataResponse(stdout, req.ID, res, true)
	default:
		_ = writeErrorResponse(stdout, req.ID, ErrCodeUnknownOp, fmt.Sprintf("unknown operation %q", req.Op))
		return fmt.Errorf("%w: %s", ErrUnknownOp, req.Op)
	}
}

// writeImageChunks sends the image as Base64 chunk frames and ends with a metadata frame.
func writeImageChunks(w io.Writer, id string, res ImageReadResult) error {
	data := res.Data
	if len(data) > MaxImageBytes {
		data = data[:MaxImageBytes]
	}
	for start := 0; start < len(data); start += ImageChunkBytes {
		end := min(start+ImageChunkBytes, len(data))
		chunk := ReadResult{ContentBase64: base64.StdEncoding.EncodeToString(data[start:end])}
		if err := writeDataResponse(w, id, chunk, false); err != nil {
			return err
		}
	}
	return writeDataResponse(w, id, ReadResult{Size: res.Size, MtimeNS: res.MtimeNS, Truncated: res.Truncated}, true)
}

func writeDataResponse(w io.Writer, id string, payload any, end bool) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return writeLineLimited(w, Response{
		ID:   id,
		Data: raw,
		End:  end,
	}, MaxLineBytes)
}

func writeMappedError(w io.Writer, id string, err error) error {
	var protoErr *ProtocolError
	if errors.As(err, &protoErr) {
		return writeErrorResponse(w, id, protoErr.Code, protoErr.Message)
	}
	return writeErrorResponse(w, id, ErrCodeIOError, err.Error())
}

func writeErrorResponse(w io.Writer, id string, code ErrorCode, msg string) error {
	return writeLineLimited(w, Response{
		ID: id,
		Error: &ProtocolError{
			Code:    code,
			Message: msg,
		},
	}, MaxLineBytes)
}

// ValidateRelativePath checks lexical path safety for a worker-relative target.
func ValidateRelativePath(rel string) error {
	if strings.ContainsRune(rel, '\x00') {
		return fmt.Errorf("%w: NUL byte", pathguard.ErrInvalidPath)
	}
	normalized := strings.ReplaceAll(rel, "/", "\\")
	if strings.HasPrefix(normalized, `\`) || (len(normalized) >= 2 && normalized[1] == ':') {
		return fmt.Errorf("%w: %s", pathguard.ErrOutsideRoot, rel)
	}
	for _, component := range strings.Split(normalized, `\`) {
		if component == "" || component == "." {
			continue
		}
		if component == ".." {
			return fmt.Errorf("%w: %s", pathguard.ErrParentReference, rel)
		}
		if strings.HasSuffix(component, " ") || strings.HasSuffix(component, ".") {
			return fmt.Errorf("%w: trailing dot or space in %q", pathguard.ErrInvalidPath, component)
		}
		if strings.Contains(component, ":") {
			return fmt.Errorf("%w: %s", pathguard.ErrAlternateStream, component)
		}
		if isReservedDeviceName(component) {
			return fmt.Errorf("%w: %s", pathguard.ErrDeviceName, component)
		}
	}
	return nil
}

func isReservedDeviceName(component string) bool {
	base := component
	if index := strings.IndexByte(base, '.'); index >= 0 {
		base = base[:index]
	}
	base = strings.TrimRight(base, " ")
	switch strings.ToUpper(base) {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
		return true
	}
	upper := strings.ToUpper(base)
	for _, prefix := range []string{"COM", "LPT"} {
		if suffix, ok := strings.CutPrefix(upper, prefix); ok {
			switch suffix {
			case "1", "2", "3", "4", "5", "6", "7", "8", "9", "¹", "²", "³":
				return true
			}
		}
	}
	return false
}
