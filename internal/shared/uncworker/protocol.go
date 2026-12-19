// Package uncworker isolates UNC filesystem operations in a hidden child process.
package uncworker

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

const (
	// WorkerArg switches cmd/tenkyu into the hidden UNC worker mode.
	WorkerArg = "--unc-worker"
	// MaxLineBytes bounds a single JSON Lines message exchanged over stdio pipes.
	MaxLineBytes = 2 * 1024 * 1024
	// MaxDocumentBytes is the default 1 MiB document read limit.
	MaxDocumentBytes = 1 * 1024 * 1024
	// DefaultRootScanTimeout bounds each registered root scan (ADR-006).
	DefaultRootScanTimeout = 30 * time.Second
	// DefaultWorkerReapTimeout bounds child stop and reap waiting (ADR-006).
	DefaultWorkerReapTimeout = 3 * time.Second
)

// Op identifies a worker protocol operation.
type Op string

const (
	OpInit    Op = "init"
	OpList    Op = "list"
	OpStat    Op = "stat"
	OpRead    Op = "read"
	OpReplace Op = "replace"
	// OpReadGitFile reads only the `.git` file directly under rel_path (spec 003).
	OpReadGitFile Op = "read_git_file"
	// OpReadGitConfig reads only `.git/config` under rel_path when `.git` is a regular directory (spec 004).
	OpReadGitConfig Op = "read_git_config"
	// OpReadImage streams one image in chunks because it can exceed MaxLineBytes (spec 005).
	OpReadImage Op = "read_image"
)

// MaxImageBytes bounds OpReadImage reads (spec 005, ADR-014).
const MaxImageBytes = 5 * 1024 * 1024

// ImageChunkBytes keeps each Base64 chunk frame of OpReadImage below MaxLineBytes.
const ImageChunkBytes = 1024 * 1024

// MaxGitFileBytes bounds OpReadGitFile reads (spec 003).
const MaxGitFileBytes = 1024

// MaxGitConfigBytes bounds OpReadGitConfig reads (spec 004).
const MaxGitConfigBytes = 64 * 1024

// ErrorCode classifies protocol and worker operation failures.
type ErrorCode string

const (
	ErrCodeInvalidRequest       ErrorCode = "invalid_request"
	ErrCodeNotInitialized       ErrorCode = "not_initialized"
	ErrCodeUnknownOp            ErrorCode = "unknown_op"
	ErrCodeBoundaryUnconfigured ErrorCode = "boundary_unconfigured"
	ErrCodeBoundaryDenied       ErrorCode = "boundary_denied"
	ErrCodeNotFound             ErrorCode = "not_found"
	ErrCodePermissionDenied     ErrorCode = "permission_denied"
	ErrCodeIOError              ErrorCode = "io_error"
	ErrCodeConflict             ErrorCode = "conflict"
	ErrCodeTooLarge             ErrorCode = "too_large"
	ErrCodeCapabilityDenied     ErrorCode = "capability_denied"
)

// ScanState records the outcome of scanning a root with a worker.
type ScanState string

const (
	ScanStateReady   ScanState = "ready"
	ScanStateOffline ScanState = "offline"
	ScanStatePartial ScanState = "partial"
)

var (
	ErrLineTooLong          = errors.New("protocol line exceeds 2 MiB")
	ErrProtocol             = errors.New("protocol error")
	ErrIDMismatch           = errors.New("response id mismatch")
	ErrUnexpectedEOF        = errors.New("unexpected eof on worker pipe")
	ErrUnknownOp            = errors.New("unknown worker operation")
	ErrNotInitialized       = errors.New("worker not initialized")
	ErrBoundaryUnconfigured = errors.New("worker boundary check not connected")
	ErrJobAssignFailed      = errors.New("failed to assign worker to job object")
	ErrWorkerClosed         = errors.New("worker client closed")
	ErrRootTimeout          = errors.New("root scan timed out")
	ErrBoundaryDenied       = errors.New("path denied by worker boundary")
)

// ProtocolError represents a structured error returned over the worker pipe.
type ProtocolError struct {
	Code    ErrorCode `json:"code"`
	Message string    `json:"message"`
}

// Error formats the protocol error code and message.
func (e *ProtocolError) Error() string {
	if e == nil {
		return ""
	}
	if e.Message == "" {
		return string(e.Code)
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

// Unwrap maps well-known protocol error codes to sentinel errors.
func (e *ProtocolError) Unwrap() error {
	if e == nil {
		return nil
	}
	switch e.Code {
	case ErrCodeNotInitialized:
		return ErrNotInitialized
	case ErrCodeUnknownOp:
		return ErrUnknownOp
	case ErrCodeBoundaryUnconfigured:
		return ErrBoundaryUnconfigured
	case ErrCodeBoundaryDenied:
		return ErrBoundaryDenied
	default:
		return nil
	}
}

// Request is a single parent-to-worker JSON Lines command.
type Request struct {
	ID           string `json:"id"`
	Op           Op     `json:"op"`
	Root         string `json:"root,omitempty"`
	RelPath      string `json:"rel_path,omitempty"`
	MaxBytes     int64  `json:"max_bytes,omitempty"`
	Revision     string `json:"revision,omitempty"`
	MarkerOffset int64  `json:"marker_offset,omitempty"`
	Done         *bool  `json:"done,omitempty"`
}

// Response is a single worker-to-parent JSON Lines reply frame.
type Response struct {
	ID    string          `json:"id"`
	Data  json.RawMessage `json:"data,omitempty"`
	End   bool            `json:"end,omitempty"`
	Error *ProtocolError  `json:"error,omitempty"`
}

// InitResult reports the fixed root confirmed by the child on init.
type InitResult struct {
	Root         string `json:"root"`
	ResolvedRoot string `json:"resolved_root"`
}

// ListEntry describes one directory entry streamed from OpList.
type ListEntry struct {
	Name    string `json:"name"`
	RelPath string `json:"rel_path"`
	IsDir   bool   `json:"is_dir"`
	Size    int64  `json:"size"`
	MtimeNS int64  `json:"mtime_ns"`
}

// StatResult describes metadata and attributes returned by OpStat.
type StatResult struct {
	RelPath    string            `json:"rel_path"`
	IsDir      bool              `json:"is_dir"`
	Size       int64             `json:"size"`
	MtimeNS    int64             `json:"mtime_ns"`
	FileSystem string            `json:"file_system,omitempty"`
	Attributes map[string]string `json:"attributes,omitempty"`
	Capability *Capability       `json:"capability,omitempty"`
}

// ReadResult holds bounded file bytes returned by OpRead as Base64.
type ReadResult struct {
	RelPath       string `json:"rel_path"`
	ContentBase64 string `json:"content_base64"`
	Size          int64  `json:"size"`
	MtimeNS       int64  `json:"mtime_ns"`
	Truncated     bool   `json:"truncated"`
}

// ImageReadResult holds the bytes of one image read by OpReadImage; Truncated means over MaxImageBytes.
type ImageReadResult struct {
	Data      []byte
	Size      int64
	MtimeNS   int64
	Truncated bool
}

// ReplaceRequest carries the parameters for a single-byte task check update.
type ReplaceRequest struct {
	RelPath      string `json:"rel_path"`
	Revision     string `json:"revision"`
	MarkerOffset int64  `json:"marker_offset"`
	Done         bool   `json:"done"`
}

// ReplaceResult reports the updated file identity after OpReplace succeeds.
type ReplaceResult struct {
	RelPath  string `json:"rel_path"`
	Revision string `json:"revision"`
	MtimeNS  int64  `json:"mtime_ns"`
	Size     int64  `json:"size"`
	Changed  bool   `json:"changed"`
}

// UnreapedRecord captures diagnostic details when a child outlives WorkerReapTimeout.
type UnreapedRecord struct {
	PID       int
	StartedAt time.Time
	Reason    string
	Elapsed   time.Duration
}
