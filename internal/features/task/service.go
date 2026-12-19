package task

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"tenkyu/internal/features/project"
	"tenkyu/internal/features/scan"
)

// ValidateReplaceInput verifies required fields and invariants before I/O.
func ValidateReplaceInput(input ReplaceInput) error {
	if strings.TrimSpace(input.ProjectID) == "" {
		return fmt.Errorf("%w: empty project id", ErrInvalidReplaceInput)
	}
	if strings.TrimSpace(input.RootPath) == "" {
		return fmt.Errorf("%w: empty root path", ErrInvalidReplaceInput)
	}
	if input.Environment != "" && input.Environment != scan.EnvironmentWindows {
		return fmt.Errorf("%w: unsupported local environment %q", ErrInvalidReplaceInput, input.Environment)
	}
	if strings.TrimSpace(input.RelativePath) == "" {
		return fmt.Errorf("%w: empty relative path", ErrInvalidReplaceInput)
	}
	if strings.TrimSpace(input.ExpectedRevision) == "" {
		return fmt.Errorf("%w: empty expected revision", ErrInvalidReplaceInput)
	}
	if input.MarkerOffset < 0 {
		return fmt.Errorf("%w: negative marker offset", ErrInvalidReplaceInput)
	}
	return nil
}

const revisionHexLen = 64

// ServiceOptions wires the index store, source writer, shared capability checker, and document locker.
type ServiceOptions struct {
	Store       DocumentStore
	Writer      SourceWriter
	EditChecker project.EditCapabilityChecker
	Locker      *scan.DocumentLocker
}

// Service applies ToggleTask under the per-document lock shared with scans.
type Service struct {
	store   DocumentStore
	writer  SourceWriter
	checker project.EditCapabilityChecker
	locker  *scan.DocumentLocker
}

// NewService constructs a task Service, defaulting the checker and locker when omitted.
func NewService(opts ServiceOptions) *Service {
	checker := opts.EditChecker
	if checker == nil {
		checker = project.DefaultEditCapabilityChecker{}
	}
	locker := opts.Locker
	if locker == nil {
		locker = scan.NewDocumentLocker()
	}
	return &Service{store: opts.Store, writer: opts.Writer, checker: checker, locker: locker}
}

// ValidateToggleRequest checks the request shape and returns it with a lowercase revision.
func ValidateToggleRequest(req ToggleRequest) (ToggleRequest, error) {
	if req.DocumentID <= 0 {
		return ToggleRequest{}, fmt.Errorf("%w: document id must be positive", ErrInvalidToggle)
	}
	if req.MarkerOffset < 0 {
		return ToggleRequest{}, fmt.Errorf("%w: negative marker offset", ErrInvalidToggle)
	}
	rev := strings.ToLower(req.Revision)
	if len(rev) != revisionHexLen {
		return ToggleRequest{}, fmt.Errorf("%w: malformed revision", ErrInvalidToggle)
	}
	for i := 0; i < len(rev); i++ {
		c := rev[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return ToggleRequest{}, fmt.Errorf("%w: malformed revision", ErrInvalidToggle)
		}
	}
	req.Revision = rev
	return req, nil
}

// ToggleTask verifies ownership, pending state, capability, revision, and marker, then writes and reindexes.
func (s *Service) ToggleTask(ctx context.Context, req ToggleRequest) (ToggleResult, error) {
	if s == nil || s.store == nil || s.writer == nil {
		return ToggleResult{}, errors.New("task service is not initialized")
	}
	req, err := ValidateToggleRequest(req)
	if err != nil {
		return ToggleResult{}, err
	}
	initial, found, err := s.store.LoadDocument(ctx, req.DocumentID)
	if err != nil {
		return ToggleResult{}, err
	}
	if !found {
		return ToggleResult{}, ErrDocumentNotFound
	}
	key := scan.NewWorktreeDocumentKey(initial.ProjectID, initial.Worktree, initial.RelativePath, initial.Environment)
	unlock := s.locker.Lock(key)
	defer unlock()

	current, found, err := s.store.LoadDocument(ctx, req.DocumentID)
	if err != nil {
		return ToggleResult{}, err
	}
	if !found {
		return ToggleResult{}, ErrDocumentNotFound
	}
	if scan.NewWorktreeDocumentKey(current.ProjectID, current.Worktree, current.RelativePath, current.Environment) != key {
		return ToggleResult{}, &ConflictError{Detail: "document moved while waiting for lock"}
	}
	if current.NonRepresentative {
		return ToggleResult{}, &PermissionError{Reason: project.EditReasonWorktreeReadOnly}
	}
	if current.Pending {
		return ToggleResult{}, &ConflictError{Reason: ConflictUpdatePendingReconcile, Detail: "document awaits reconciliation"}
	}
	if err := s.checkCapability(ctx, current); err != nil {
		return ToggleResult{}, err
	}
	if current.Revision != req.Revision {
		return ToggleResult{}, &ConflictError{Detail: "stale revision"}
	}
	if !hasTask(current.Tasks, req.MarkerOffset) {
		return ToggleResult{}, &ConflictError{Detail: "no indexed task at marker offset"}
	}

	if err := s.store.MarkPending(ctx, current.ID); err != nil {
		return ToggleResult{}, err
	}
	out, err := s.writer.WriteTask(ctx, WriteTarget{
		Environment:      current.Environment,
		RootPath:         current.RootPath,
		ProjectID:        current.ProjectID,
		Worktree:         current.Worktree,
		ProjectPath:      current.ProjectPath,
		RelativePath:     current.RelativePath,
		ExpectedRevision: req.Revision,
		MarkerOffset:     req.MarkerOffset,
		Done:             req.Done,
	})
	if err != nil {
		if errors.Is(err, ErrReplaceOutcomeUnknown) {
			return ToggleResult{}, err
		}
		if clearErr := s.store.ClearPending(context.WithoutCancel(ctx), current.ID); clearErr != nil {
			return ToggleResult{}, fmt.Errorf("clear pending after rejected write: %w", clearErr)
		}
		return ToggleResult{}, err
	}

	result := ToggleResult{
		DocumentID:   current.ID,
		Revision:     out.Revision,
		MarkerOffset: req.MarkerOffset,
		Done:         req.Done,
		Changed:      out.Changed,
	}
	if !out.Changed && out.Revision == current.Revision {
		if err := s.store.ClearPending(context.WithoutCancel(ctx), current.ID); err != nil {
			return ToggleResult{}, fmt.Errorf("clear pending after no-op write: %w", err)
		}
		return result, nil
	}
	doc := scan.ExtractMarkdown(out.Content)
	if doc.Revision != out.Revision {
		return ToggleResult{}, fmt.Errorf("%w: reread content does not match saved revision", ErrSavedPendingIndex)
	}
	if err := s.store.CommitReindex(context.WithoutCancel(ctx), ReindexCommit{
		DocumentID:   current.ID,
		ProjectID:    current.ProjectID,
		RelativePath: current.RelativePath,
		MtimeNS:      out.MtimeNS,
		Size:         out.Size,
		Document:     doc,
	}); err != nil {
		return ToggleResult{}, fmt.Errorf("%w: %v", ErrSavedPendingIndex, err)
	}
	return result, nil
}

func (s *Service) checkCapability(ctx context.Context, doc DocumentState) error {
	capRes := s.checker.CheckEditCapability(ctx, project.EditCapabilityTarget{
		Environment:  doc.Environment,
		RootPath:     doc.RootPath,
		ProjectPath:  doc.ProjectPath,
		RelativePath: doc.RelativePath,
		DocumentID:   doc.ID,
	})
	if capRes.Editable {
		return nil
	}
	reason := project.EditReasonBoundaryCheckFailed
	if capRes.ReasonCode != nil {
		reason = *capRes.ReasonCode
	}
	return &PermissionError{Reason: reason}
}

func hasTask(tasks []TaskState, offset int64) bool {
	for _, t := range tasks {
		if t.MarkerOffset == offset {
			return true
		}
	}
	return false
}
