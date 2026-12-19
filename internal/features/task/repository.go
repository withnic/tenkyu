package task

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"tenkyu/internal/features/project"
	"tenkyu/internal/features/scan"
	"tenkyu/internal/shared/db"
	"tenkyu/internal/shared/pathguard"
	"tenkyu/internal/shared/safereplace"
	"tenkyu/internal/shared/uncworker"
)

// LocalReplacer performs document-serialized single-byte updates on Windows local files.
type LocalReplacer struct {
	locker *scan.DocumentLocker
	opts   safereplace.Options
}

// NewLocalReplacer constructs a LocalReplacer using locker and safereplace options.
func NewLocalReplacer(locker *scan.DocumentLocker, opts safereplace.Options) *LocalReplacer {
	return &LocalReplacer{
		locker: locker,
		opts:   opts,
	}
}

// ReplaceLocal acquires the per-document lock and delegates to safereplace.
func (r *LocalReplacer) ReplaceLocal(ctx context.Context, input ReplaceInput) (ReplaceOutcome, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return ReplaceOutcome{}, err
	}
	if err := ValidateReplaceInput(input); err != nil {
		return ReplaceOutcome{}, err
	}
	parsedRoot, err := pathguard.ParsePath(input.RootPath)
	if err != nil {
		return ReplaceOutcome{}, fmt.Errorf("%w: %v", safereplace.ErrBoundary, err)
	}
	if parsedRoot.Environment != pathguard.EnvironmentWindows {
		return ReplaceOutcome{}, fmt.Errorf("%w: non-windows root %q", safereplace.ErrUnsupported, input.RootPath)
	}

	if r != nil && r.locker != nil {
		unlock := r.locker.Lock(scan.NewWorktreeDocumentKey(input.ProjectID, input.Worktree, input.RelativePath, scan.EnvironmentWindows))
		defer unlock()
	}

	var opts safereplace.Options
	if r != nil {
		opts = r.opts
	}
	res, err := safereplace.ReplaceWithOptions(ctx, safereplace.ReplaceRequest{
		Root:             parsedRoot,
		RelPath:          input.RelativePath,
		ExpectedRevision: input.ExpectedRevision,
		MarkerOffset:     input.MarkerOffset,
		Done:             input.Done,
	}, opts)
	if err != nil {
		return ReplaceOutcome{}, err
	}
	return ReplaceOutcome{
		Revision: res.Revision,
		MtimeNS:  res.MtimeNS,
		Size:     res.Size,
		Changed:  res.Changed,
		Content:  res.Content,
	}, nil
}

// SQLiteDocumentStore reads document ownership and commits task updates in the SQLite index.
type SQLiteDocumentStore struct {
	db *db.DB
}

// NewSQLiteDocumentStore constructs a store backed by database.
func NewSQLiteDocumentStore(database *db.DB) *SQLiteDocumentStore {
	return &SQLiteDocumentStore{db: database}
}

func (s *SQLiteDocumentStore) sqlDB() (*sql.DB, error) {
	if s == nil || s.db == nil || s.db.SQL() == nil {
		return nil, errors.New("database is not initialized")
	}
	return s.db.SQL(), nil
}

// LoadDocument returns the document with its root, project, pending flag, and indexed tasks.
func (s *SQLiteDocumentStore) LoadDocument(ctx context.Context, documentID int64) (DocumentState, bool, error) {
	sqlDB, err := s.sqlDB()
	if err != nil {
		return DocumentState{}, false, err
	}
	var (
		state   DocumentState
		envStr  string
		pending int
		repInt  int
	)
	err = sqlDB.QueryRowContext(ctx,
		`SELECT d.id, d.project_id, w.name, r.environment, r.display_path, w.root_path, d.relative_path, d.revision,
		        CASE WHEN pu.document_id IS NOT NULL THEN 1 ELSE 0 END, w.is_representative
		 FROM documents d
		 JOIN worktrees w ON w.id = d.worktree_id AND w.project_id = d.project_id
		 JOIN projects p ON p.id = d.project_id
		 JOIN roots r ON r.id = p.root_id
		 LEFT JOIN pending_updates pu ON pu.document_id = d.id
		 WHERE d.id = ?`, documentID,
	).Scan(&state.ID, &state.ProjectID, &state.Worktree, &envStr, &state.RootPath, &state.ProjectPath, &state.RelativePath, &state.Revision, &pending, &repInt)
	if errors.Is(err, sql.ErrNoRows) {
		return DocumentState{}, false, nil
	}
	if err != nil {
		return DocumentState{}, false, err
	}
	state.Environment = scan.Environment(envStr)
	state.Pending = pending != 0
	state.NonRepresentative = repInt == 0

	rows, err := sqlDB.QueryContext(ctx,
		`SELECT marker_offset, done FROM tasks WHERE document_id = ? ORDER BY marker_offset ASC`, documentID)
	if err != nil {
		return DocumentState{}, false, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var (
			ts      TaskState
			doneInt int
		)
		if err := rows.Scan(&ts.MarkerOffset, &doneInt); err != nil {
			return DocumentState{}, false, err
		}
		ts.Done = doneInt != 0
		state.Tasks = append(state.Tasks, ts)
	}
	if err := rows.Err(); err != nil {
		return DocumentState{}, false, err
	}
	return state, true, nil
}

// MarkPending records the document in pending_updates before the source is replaced.
func (s *SQLiteDocumentStore) MarkPending(ctx context.Context, documentID int64) error {
	sqlDB, err := s.sqlDB()
	if err != nil {
		return err
	}
	_, err = sqlDB.ExecContext(ctx, `INSERT INTO pending_updates (document_id) VALUES (?)`, documentID)
	return err
}

// ClearPending removes the pending mark after a write that did not change the source.
func (s *SQLiteDocumentStore) ClearPending(ctx context.Context, documentID int64) error {
	sqlDB, err := s.sqlDB()
	if err != nil {
		return err
	}
	_, err = sqlDB.ExecContext(ctx, `DELETE FROM pending_updates WHERE document_id = ?`, documentID)
	return err
}

// CommitReindex updates the document, tasks, and FTS (via triggers) and clears pending in one transaction.
func (s *SQLiteDocumentStore) CommitReindex(ctx context.Context, commit ReindexCommit) error {
	if s == nil || s.db == nil {
		return errors.New("database is not initialized")
	}
	headingsJSON := "[]"
	if len(commit.Document.Headings) > 0 {
		raw, err := json.Marshal(commit.Document.Headings)
		if err != nil {
			return err
		}
		headingsJSON = string(raw)
	}
	return s.db.WithTx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			`UPDATE documents SET mtime_ns = ?, size = ?, revision = ?, body = ?, headings_json = ?
			 WHERE id = ? AND project_id = ? AND relative_path = ?`,
			commit.MtimeNS, commit.Size, commit.Document.Revision, commit.Document.Body, headingsJSON,
			commit.DocumentID, commit.ProjectID, commit.RelativePath,
		)
		if err != nil {
			return err
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if affected != 1 {
			return fmt.Errorf("document %d no longer matches its project and path", commit.DocumentID)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM tasks WHERE document_id = ?`, commit.DocumentID); err != nil {
			return err
		}
		for _, t := range commit.Document.Tasks {
			doneVal := 0
			if t.Done {
				doneVal = 1
			}
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO tasks (document_id, marker_offset, label, done) VALUES (?, ?, ?, ?)`,
				commit.DocumentID, t.MarkerOffset, t.Label, doneVal,
			); err != nil {
				return err
			}
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM pending_updates WHERE document_id = ?`, commit.DocumentID)
		return err
	})
}

// WorkerSession is the subset of a UNC worker client used for one WSL task write.
type WorkerSession interface {
	Replace(ctx context.Context, req uncworker.ReplaceRequest) (uncworker.ReplaceResult, error)
	Read(ctx context.Context, relPath string, maxBytes int64) (uncworker.ReadResult, error)
	Close() error
}

// WorkerStarter starts a UNC worker fixed to root.
type WorkerStarter func(ctx context.Context, root pathguard.Path) (WorkerSession, error)

// NewWorkerStarter starts real UNC worker processes with opts (ADR-006).
func NewWorkerStarter(opts uncworker.ClientOptions) WorkerStarter {
	return func(ctx context.Context, root pathguard.Path) (WorkerSession, error) {
		return uncworker.StartClient(ctx, root, opts)
	}
}

// DefaultWSLReplaceTimeout bounds one WSL replace and its reread before the worker is stopped (ADR-007).
const DefaultWSLReplaceTimeout = 30 * time.Second

// abortableSession is implemented by worker sessions that can be stopped and report reaping.
type abortableSession interface {
	Abort(reason string) error
	Exited() <-chan struct{}
}

// SourceRouterOptions configures write tracking and the WSL replace deadline.
type SourceRouterOptions struct {
	Updates        *scan.UpdateTracker
	Clock          uncworker.Clock
	ReplaceTimeout time.Duration
}

// SourceRouter writes Windows documents locally and WSL documents through a UNC worker.
type SourceRouter struct {
	local          *LocalReplacer
	startWorker    WorkerStarter
	updates        *scan.UpdateTracker
	clock          uncworker.Clock
	replaceTimeout time.Duration
}

// NewSourceRouter constructs a SourceRouter; the caller's Service holds the document lock.
func NewSourceRouter(localOpts safereplace.Options, startWorker WorkerStarter) *SourceRouter {
	return NewSourceRouterWithOptions(localOpts, startWorker, SourceRouterOptions{})
}

// NewSourceRouterWithOptions constructs a SourceRouter with write tracking and an injectable clock.
func NewSourceRouterWithOptions(localOpts safereplace.Options, startWorker WorkerStarter, opts SourceRouterOptions) *SourceRouter {
	clock := opts.Clock
	if clock == nil {
		clock = uncworker.RealClock{}
	}
	timeout := opts.ReplaceTimeout
	if timeout <= 0 {
		timeout = DefaultWSLReplaceTimeout
	}
	return &SourceRouter{
		local:          NewLocalReplacer(nil, localOpts),
		startWorker:    startWorker,
		updates:        opts.Updates,
		clock:          clock,
		replaceTimeout: timeout,
	}
}

// WriteTask resolves the registered-root-relative path and replaces one checkbox byte.
func (r *SourceRouter) WriteTask(ctx context.Context, target WriteTarget) (ReplaceOutcome, error) {
	root, relPath, err := resolveWriteTarget(target)
	if err != nil {
		return ReplaceOutcome{}, &PermissionError{Reason: project.EditReasonBoundaryCheckFailed}
	}
	release := r.updates.BeginWrite(scan.NewWorktreeDocumentKey(target.ProjectID, target.Worktree, target.RelativePath, target.Environment))
	switch {
	case target.Environment == scan.EnvironmentWindows && root.Environment == pathguard.EnvironmentWindows:
		defer release(nil)
		out, err := r.local.ReplaceLocal(ctx, ReplaceInput{
			ProjectID:        target.ProjectID,
			Worktree:         target.Worktree,
			RootPath:         root.Path,
			Environment:      scan.EnvironmentWindows,
			RelativePath:     relPath,
			ExpectedRevision: target.ExpectedRevision,
			MarkerOffset:     target.MarkerOffset,
			Done:             target.Done,
		})
		if err != nil {
			return ReplaceOutcome{}, mapLocalWriteError(err)
		}
		return out, nil
	case target.Environment == scan.EnvironmentWSL2 && root.Environment == pathguard.EnvironmentWSL2:
		return r.writeWSL(ctx, root, relPath, target, release)
	default:
		release(nil)
		return ReplaceOutcome{}, &PermissionError{Reason: project.EditReasonBoundaryCheckFailed}
	}
}

func (r *SourceRouter) writeWSL(
	ctx context.Context,
	root pathguard.Path,
	relPath string,
	target WriteTarget,
	release func(<-chan struct{}),
) (ReplaceOutcome, error) {
	if r.startWorker == nil {
		release(nil)
		return ReplaceOutcome{}, &PermissionError{Reason: project.EditReasonCapabilityUnchecked}
	}
	session, err := r.startWorker(ctx, root)
	if err != nil {
		release(nil)
		if code, ok := uncworker.CapabilityReason(err); ok {
			return ReplaceOutcome{}, &PermissionError{Reason: project.EditReasonCode(code)}
		}
		return ReplaceOutcome{}, fmt.Errorf("start unc worker: %w", err)
	}
	abortable, _ := session.(abortableSession)
	var exited <-chan struct{}
	if abortable != nil {
		exited = abortable.Exited()
	}
	// Scans keep this document's index and pending row until the worker is reaped (design 02 §4).
	defer func() {
		_ = session.Close()
		release(exited)
	}()

	opCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stopWatch := r.watchDeadline(session, abortable, cancel)
	defer stopWatch()

	res, err := session.Replace(opCtx, uncworker.ReplaceRequest{
		RelPath:      relPath,
		Revision:     target.ExpectedRevision,
		MarkerOffset: target.MarkerOffset,
		Done:         target.Done,
	})
	if err != nil {
		return ReplaceOutcome{}, mapWorkerWriteError(err)
	}
	out := ReplaceOutcome{Revision: res.Revision, MtimeNS: res.MtimeNS, Size: res.Size, Changed: res.Changed}
	read, err := session.Read(opCtx, relPath, safereplace.MaxDocumentBytes)
	if err != nil || read.Truncated {
		return out, nil
	}
	content, err := base64.StdEncoding.DecodeString(read.ContentBase64)
	if err != nil {
		return out, nil
	}
	out.Content = content
	out.MtimeNS = read.MtimeNS
	out.Size = read.Size
	return out, nil
}

// watchDeadline stops the worker when the replace deadline passes; late responses are then discarded.
func (r *SourceRouter) watchDeadline(session WorkerSession, abortable abortableSession, cancel context.CancelFunc) func() {
	timer := r.clock.NewTimer(r.replaceTimeout)
	done := make(chan struct{})
	go func() {
		select {
		case <-timer.C():
			if abortable != nil {
				_ = abortable.Abort("replace_timeout")
			} else {
				cancel()
				_ = session.Close()
			}
		case <-done:
		}
	}()
	return func() {
		timer.Stop()
		close(done)
	}
}

func resolveWriteTarget(target WriteTarget) (pathguard.Path, string, error) {
	root, err := pathguard.ParsePath(target.RootPath)
	if err != nil {
		return pathguard.Path{}, "", err
	}
	projectPath, err := pathguard.ParsePath(target.ProjectPath)
	if err != nil {
		return pathguard.Path{}, "", err
	}
	if root.Environment != projectPath.Environment || !root.Contains(projectPath) {
		return pathguard.Path{}, "", errors.New("project is outside its root")
	}
	rootParts := splitPathComponents(root.Path)
	projectParts := splitPathComponents(projectPath.Path)
	docParts := splitPathComponents(target.RelativePath)
	if len(docParts) == 0 || len(projectParts) < len(rootParts) {
		return pathguard.Path{}, "", errors.New("empty document path")
	}
	rel := append(append([]string{}, projectParts[len(rootParts):]...), docParts...)
	return root, strings.Join(rel, `\`), nil
}

func splitPathComponents(p string) []string {
	parts := strings.FieldsFunc(p, func(r rune) bool { return r == '\\' || r == '/' })
	return parts
}

func mapLocalWriteError(err error) error {
	switch {
	case errors.Is(err, safereplace.ErrReplaceFailed):
		return fmt.Errorf("%w: %v", ErrReplaceOutcomeUnknown, err)
	case errors.Is(err, safereplace.ErrConflict),
		errors.Is(err, safereplace.ErrCompetingWriter),
		errors.Is(err, safereplace.ErrNotFound):
		return &ConflictError{Detail: err.Error()}
	case errors.Is(err, safereplace.ErrBoundary), errors.Is(err, safereplace.ErrMultipleLinks):
		return &PermissionError{Reason: project.EditReasonBoundaryCheckFailed}
	default:
		return err
	}
}

func mapWorkerWriteError(err error) error {
	if code, ok := uncworker.CapabilityReason(err); ok {
		return &PermissionError{Reason: project.EditReasonCode(code)}
	}
	var protoErr *uncworker.ProtocolError
	if !errors.As(err, &protoErr) {
		return fmt.Errorf("%w: %v", ErrReplaceOutcomeUnknown, err)
	}
	switch protoErr.Code {
	case uncworker.ErrCodeConflict, uncworker.ErrCodeNotFound:
		return &ConflictError{Detail: protoErr.Message}
	case uncworker.ErrCodeIOError:
		return fmt.Errorf("%w: %v", ErrReplaceOutcomeUnknown, err)
	default:
		return err
	}
}
