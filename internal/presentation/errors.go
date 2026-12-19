package presentation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"tenkyu/internal/features/project"
	"tenkyu/internal/features/scan"
	"tenkyu/internal/features/search"
	"tenkyu/internal/features/task"
)

// ReasonReplaceOutcomeUnknown accompanies io_error when the replace result could not be confirmed (design 02 §5).
const ReasonReplaceOutcomeUnknown = "replace_outcome_unknown"

// IPCErrorCode classifies structured IPC errors returned to the frontend (design 02 §5).
type IPCErrorCode string

const (
	IPCErrorInvalidInput      IPCErrorCode = "invalid_input"
	IPCErrorNotFound          IPCErrorCode = "not_found"
	IPCErrorOffline           IPCErrorCode = "offline"
	IPCErrorConflict          IPCErrorCode = "conflict"
	IPCErrorPermissionDenied  IPCErrorCode = "permission_denied"
	IPCErrorIOError           IPCErrorCode = "io_error"
	IPCErrorSavedPendingIndex IPCErrorCode = "saved_pending_index"
)

// IPCError carries a machine-readable error code, optional reason code, and message.
type IPCError struct {
	Code       IPCErrorCode `json:"code"`
	ReasonCode string       `json:"reason_code,omitempty"`
	Message    string       `json:"message"`
	// Detail names the path the UI should show, such as the conflicting root.
	Detail string `json:"detail,omitempty"`
}

// Error formats the structured IPC error for logs and Go callers.
func (e *IPCError) Error() string {
	if e == nil {
		return ""
	}
	if e.ReasonCode != "" {
		return fmt.Sprintf("%s (%s): %s", e.Code, e.ReasonCode, e.Message)
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

// MarshalIPCError serializes IPCError values for Wails application.Options.MarshalError.
func MarshalIPCError(err error) []byte {
	if err == nil {
		return nil
	}
	var ipcErr *IPCError
	if !errors.As(err, &ipcErr) {
		ipcErr = &IPCError{
			Code:    IPCErrorIOError,
			Message: err.Error(),
		}
	}
	data, marshalErr := json.Marshal(ipcErr)
	if marshalErr != nil {
		return nil
	}
	return data
}

func mapProjectError(err error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, project.ErrInvalidProjectID):
		return &IPCError{Code: IPCErrorInvalidInput, Message: err.Error()}
	case errors.Is(err, project.ErrProjectNotFound), errors.Is(err, project.ErrOriginNotFound):
		return &IPCError{Code: IPCErrorNotFound, Message: err.Error()}
	case errors.Is(err, project.ErrInvalidOriginURL):
		return &IPCError{Code: IPCErrorInvalidInput, Message: err.Error()}
	default:
		return &IPCError{Code: IPCErrorIOError, Message: err.Error()}
	}
}

func mapScanError(err error) error {
	if err == nil {
		return nil
	}
	var cfgErr *scan.ConfigError
	if errors.As(err, &cfgErr) {
		return &IPCError{
			Code:       IPCErrorInvalidInput,
			ReasonCode: string(cfgErr.Kind),
			Message:    cfgErr.Error(),
		}
	}
	if errors.Is(err, context.Canceled) {
		return &IPCError{
			Code:       IPCErrorIOError,
			ReasonCode: string(scan.FailureCancelled),
			Message:    err.Error(),
		}
	}
	return &IPCError{Code: IPCErrorIOError, Message: err.Error()}
}

func mapSearchError(err error) error {
	if err == nil {
		return nil
	}
	var qErr *search.QueryError
	if errors.As(err, &qErr) {
		return &IPCError{
			Code:       IPCErrorInvalidInput,
			ReasonCode: string(qErr.Reason),
			Message:    qErr.Error(),
		}
	}
	if errors.Is(err, search.ErrInvalidQuery) {
		return &IPCError{Code: IPCErrorInvalidInput, Message: err.Error()}
	}
	return &IPCError{Code: IPCErrorIOError, Message: "search failed"}
}

func mapTaskError(err error) error {
	if err == nil {
		return nil
	}
	var permErr *task.PermissionError
	if errors.As(err, &permErr) {
		return &IPCError{Code: IPCErrorPermissionDenied, ReasonCode: string(permErr.Reason), Message: err.Error()}
	}
	var conflictErr *task.ConflictError
	if errors.As(err, &conflictErr) {
		return &IPCError{Code: IPCErrorConflict, ReasonCode: string(conflictErr.Reason), Message: err.Error()}
	}
	switch {
	case errors.Is(err, task.ErrInvalidToggle):
		return &IPCError{Code: IPCErrorInvalidInput, Message: err.Error()}
	case errors.Is(err, task.ErrDocumentNotFound):
		return &IPCError{Code: IPCErrorNotFound, Message: err.Error()}
	case errors.Is(err, task.ErrSavedPendingIndex):
		return &IPCError{Code: IPCErrorSavedPendingIndex, Message: err.Error()}
	case errors.Is(err, task.ErrReplaceOutcomeUnknown):
		return &IPCError{Code: IPCErrorIOError, ReasonCode: ReasonReplaceOutcomeUnknown, Message: err.Error()}
	default:
		return &IPCError{Code: IPCErrorIOError, Message: err.Error()}
	}
}
