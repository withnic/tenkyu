// Package task implements task checkbox state updates on source Markdown files.
package task

import (
	"context"
	"errors"
	"fmt"

	"tenkyu/internal/features/project"
	"tenkyu/internal/features/scan"
)

// ErrInvalidReplaceInput reports malformed task replacement inputs.
var ErrInvalidReplaceInput = errors.New("invalid task replace input")

// ReplaceInput identifies the target document, expected revision, and desired state.
type ReplaceInput struct {
	ProjectID        string
	Worktree         string
	RootPath         string
	Environment      scan.Environment
	RelativePath     string
	ExpectedRevision string
	MarkerOffset     int64
	Done             bool
}

// ReplaceOutcome describes the updated file revision and metadata after replacement.
type ReplaceOutcome struct {
	Revision string
	MtimeNS  int64
	Size     int64
	Changed  bool
	Content  []byte
}

// DocumentReplacer updates a single checkbox byte in a local source document.
type DocumentReplacer interface {
	ReplaceLocal(ctx context.Context, input ReplaceInput) (ReplaceOutcome, error)
}

// ToggleRequest is the IPC write request: document ID, displayed revision, marker offset, and desired done.
type ToggleRequest struct {
	DocumentID   int64  `json:"document_id"`
	Revision     string `json:"revision"`
	MarkerOffset int64  `json:"marker_offset"`
	Done         bool   `json:"done"`
}

// ToggleResult reports the committed document revision and task state after ToggleTask.
type ToggleResult struct {
	DocumentID   int64  `json:"document_id"`
	Revision     string `json:"revision"`
	MarkerOffset int64  `json:"marker_offset"`
	Done         bool   `json:"done"`
	Changed      bool   `json:"changed"`
}

// ConflictReason narrows a conflict response; empty means a stale revision or task mismatch.
type ConflictReason string

// ConflictUpdatePendingReconcile rejects edits while pending_updates holds the document (design 02 §4).
const ConflictUpdatePendingReconcile ConflictReason = "update_pending_reconcile"

var (
	// ErrInvalidToggle reports a malformed ToggleTask request.
	ErrInvalidToggle = errors.New("invalid toggle request")
	// ErrDocumentNotFound reports an unknown document ID.
	ErrDocumentNotFound = errors.New("document not found")
	// ErrSavedPendingIndex reports that the source was saved but the index commit did not complete.
	ErrSavedPendingIndex = errors.New("saved but index update is pending")
	// ErrReplaceOutcomeUnknown marks replace failures where the source may or may not have changed.
	ErrReplaceOutcomeUnknown = errors.New("replace outcome unknown")
)

// ConflictError rejects a toggle without changing the source or index.
type ConflictError struct {
	Reason ConflictReason
	Detail string
}

func (e *ConflictError) Error() string {
	if e.Reason != "" {
		return fmt.Sprintf("conflict (%s): %s", e.Reason, e.Detail)
	}
	return "conflict: " + e.Detail
}

// PermissionError rejects a toggle by edit capability with the design 02 §5 reason code.
type PermissionError struct {
	Reason project.EditReasonCode
}

func (e *PermissionError) Error() string {
	return "permission denied: " + string(e.Reason)
}

// TaskState is one indexed task marker of a document.
type TaskState struct {
	MarkerOffset int64
	Done         bool
}

// DocumentState is the indexed state of a document together with its owning root and project.
type DocumentState struct {
	ID           int64
	ProjectID    string
	Worktree     string
	Environment  scan.Environment
	RootPath     string
	ProjectPath  string
	RelativePath string
	Revision     string
	Pending      bool
	// NonRepresentative marks documents of a worktree other than the representative (spec 003, read-only).
	NonRepresentative bool
	Tasks             []TaskState
}

// WriteTarget is the verified request handed to the source writer.
type WriteTarget struct {
	Environment      scan.Environment
	RootPath         string
	ProjectID        string
	Worktree         string
	ProjectPath      string
	RelativePath     string
	ExpectedRevision string
	MarkerOffset     int64
	Done             bool
}

// ReindexCommit carries the reparsed document to commit together with clearing pending_updates.
type ReindexCommit struct {
	DocumentID   int64
	ProjectID    string
	RelativePath string
	MtimeNS      int64
	Size         int64
	Document     scan.ExtractedDocument
}

// DocumentStore loads document state and commits task updates in the index.
type DocumentStore interface {
	LoadDocument(ctx context.Context, documentID int64) (DocumentState, bool, error)
	MarkPending(ctx context.Context, documentID int64) error
	ClearPending(ctx context.Context, documentID int64) error
	CommitReindex(ctx context.Context, commit ReindexCommit) error
}

// SourceWriter replaces one checkbox byte in the source; unknown outcomes wrap ErrReplaceOutcomeUnknown.
type SourceWriter interface {
	WriteTask(ctx context.Context, target WriteTarget) (ReplaceOutcome, error)
}
