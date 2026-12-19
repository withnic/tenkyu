package presentation

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tenkyu/internal/features/project"
	"tenkyu/internal/features/scan"
	"tenkyu/internal/features/task"
	"tenkyu/internal/shared/db"
	"tenkyu/internal/shared/pathguard"
	"tenkyu/internal/shared/safereplace"
	"tenkyu/internal/shared/uncworker"
)

const (
	wslRootPath    = `\\wsl.localhost\Ubuntu\home\dev\projects`
	wslProjectPath = `\\wsl.localhost\Ubuntu\home\dev\projects\alpha`
	wslProjectID   = "fedcba9876543210fedcba9876543210"
)

// fakeWorkerSession stands in for a UNC worker; Replace writes the local stand-in of the WSL source.
type fakeWorkerSession struct {
	sourcePath string
	replaceErr error
	replaces   *int
}

func (s *fakeWorkerSession) Replace(context.Context, uncworker.ReplaceRequest) (uncworker.ReplaceResult, error) {
	*s.replaces++
	if s.replaceErr != nil {
		return uncworker.ReplaceResult{}, s.replaceErr
	}
	if err := os.WriteFile(s.sourcePath, []byte("overwritten"), 0o600); err != nil {
		return uncworker.ReplaceResult{}, err
	}
	return uncworker.ReplaceResult{Changed: true}, nil
}

func (s *fakeWorkerSession) Read(context.Context, string, int64) (uncworker.ReadResult, error) {
	return uncworker.ReadResult{}, errors.New("not used")
}

func (s *fakeWorkerSession) Close() error { return nil }

type wslTaskEnv struct {
	db         *db.DB
	ipc        *ProjectService
	sourcePath string
	source     []byte
	docID      int64
	doc        scan.ExtractedDocument
	starts     int
	replaces   int
}

func newWSLTaskEnv(t *testing.T, checker project.EditCapabilityChecker, replaceErr error) *wslTaskEnv {
	t.Helper()
	base := t.TempDir()
	root, err := pathguard.ParsePath(wslRootPath)
	if err != nil {
		t.Fatal(err)
	}
	store, err := db.Open(context.Background(), filepath.Join(base, "state", "tenkyu.db"), db.Options{RegisteredRoots: []pathguard.Path{root}})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	env := &wslTaskEnv{db: store, sourcePath: filepath.Join(base, "CORE.md"), source: []byte("# Plan\n\n- [ ] wsl task\n")}
	if err := os.WriteFile(env.sourcePath, env.source, 0o600); err != nil {
		t.Fatal(err)
	}
	env.doc = scan.ExtractMarkdown(env.source)
	ctx := context.Background()
	mustExec(t, store, `INSERT INTO roots (id, path_key, display_path, environment, scan_state) VALUES (1, ?, ?, 'wsl2', 'ready')`, root.Key, root.Path)
	mustExec(t, store, `INSERT INTO projects (id, root_id, path_key, root_path, name, indexed_at) VALUES (?, 1, ?, ?, 'alpha', '2026-12-16T00:00:00Z')`,
		wslProjectID, root.Key+`\alpha`, wslProjectPath)
	mustExec(t, store, `INSERT INTO worktrees (project_id, name, path_key, root_path, is_representative, git_missing_reason) VALUES (?, '', ?, ?, 1, 'wsl')`,
		wslProjectID, root.Key+`\alpha`, wslProjectPath)
	res, err := store.SQL().ExecContext(ctx,
		`INSERT INTO documents (project_id, worktree_id, relative_path, mtime_ns, size, revision, body, headings_json) VALUES (?, (SELECT id FROM worktrees WHERE project_id = ? AND is_representative = 1), 'CORE.md', 1, ?, ?, ?, '[]')`,
		wslProjectID, wslProjectID, len(env.source), env.doc.Revision, env.doc.Body)
	if err != nil {
		t.Fatal(err)
	}
	if env.docID, err = res.LastInsertId(); err != nil {
		t.Fatal(err)
	}
	for _, tk := range env.doc.Tasks {
		mustExec(t, store, `INSERT INTO tasks (document_id, marker_offset, label, done) VALUES (?, ?, ?, 0)`, env.docID, tk.MarkerOffset, tk.Label)
	}

	starter := func(context.Context, pathguard.Path) (task.WorkerSession, error) {
		env.starts++
		return &fakeWorkerSession{sourcePath: env.sourcePath, replaceErr: replaceErr, replaces: &env.replaces}, nil
	}
	taskSvc := task.NewService(task.ServiceOptions{
		Store:       task.NewSQLiteDocumentStore(store),
		Writer:      task.NewSourceRouter(safereplace.Options{}, starter),
		EditChecker: checker,
	})
	projSvc := project.NewService(project.NewSQLiteRepository(store), project.ServiceOptions{EditChecker: checker})
	env.ipc = NewProjectServiceWithTasks(projSvc, taskSvc)
	return env
}

func mustExec(t *testing.T, store *db.DB, query string, args ...any) {
	t.Helper()
	if _, err := store.SQL().ExecContext(context.Background(), query, args...); err != nil {
		t.Fatalf("exec %q: %v", query, err)
	}
}

func dbSnapshot(t *testing.T, store *db.DB) string {
	t.Helper()
	var b strings.Builder
	for _, q := range []string{
		`SELECT id || '|' || relative_path || '|' || mtime_ns || '|' || size || '|' || revision || '|' || body || '|' || headings_json FROM documents ORDER BY id`,
		`SELECT document_id || '|' || marker_offset || '|' || label || '|' || done FROM tasks ORDER BY document_id, marker_offset`,
		`SELECT 'pending|' || document_id FROM pending_updates ORDER BY document_id`,
	} {
		rows, err := store.SQL().QueryContext(context.Background(), q)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				t.Fatal(err)
			}
			b.WriteString(line + "\n")
		}
		_ = rows.Close()
	}
	return b.String()
}

func (env *wslTaskEnv) assertNothingWritten(t *testing.T, beforeDB string) {
	t.Helper()
	if env.replaces != 0 {
		t.Fatalf("worker replace calls = %d, want 0", env.replaces)
	}
	if got, _ := os.ReadFile(env.sourcePath); !bytes.Equal(got, env.source) {
		t.Fatal("source changed")
	}
	if got := dbSnapshot(t, env.db); got != beforeDB {
		t.Fatalf("DB changed:\nbefore:\n%s\nafter:\n%s", beforeDB, got)
	}
}

func TestTTASK04_ToggleTaskWSLCapabilityDenied(t *testing.T) {
	ctx := context.Background()
	reasons := []project.EditReasonCode{
		project.EditReasonCapabilityUnchecked,
		project.EditReasonBoundaryCheckFailed,
		project.EditReasonAttributesUnavailable,
		project.EditReasonAttributesMissing,
		project.EditReasonConfigurationNotAllowlisted,
	}
	for _, reason := range reasons {
		t.Run(string(reason), func(t *testing.T) {
			code := reason
			env := newWSLTaskEnv(t, fixedEditChecker{result: project.EditCapability{Editable: false, ReasonCode: &code}}, nil)
			detail, err := env.ipc.GetProjectDetail(ctx, wslProjectID, "")
			if err != nil {
				t.Fatalf("GetProjectDetail: %v", err)
			}
			shown := detail.Documents[0]
			if shown.Editable || shown.EditReasonCode == nil || *shown.EditReasonCode != reason {
				t.Fatalf("detail editable=%v reason=%v, want %q", shown.Editable, shown.EditReasonCode, reason)
			}
			before := dbSnapshot(t, env.db)

			_, err = env.ipc.ToggleTask(ctx, task.ToggleRequest{
				DocumentID:   env.docID,
				Revision:     shown.Revision,
				MarkerOffset: env.doc.Tasks[0].MarkerOffset,
				Done:         true,
			})
			var ipcErr *IPCError
			if !errors.As(err, &ipcErr) || ipcErr.Code != IPCErrorPermissionDenied || ipcErr.ReasonCode != string(reason) {
				t.Fatalf("err = %v, want permission_denied (%s)", err, reason)
			}
			if env.starts != 0 {
				t.Fatalf("worker started %d times, want 0", env.starts)
			}
			env.assertNothingWritten(t, before)
		})
	}
}

func TestTTASK04_ToggleTaskWSLWorkerCapabilityDenied(t *testing.T) {
	ctx := context.Background()
	workerErr := &uncworker.ProtocolError{Code: uncworker.ErrCodeCapabilityDenied, Message: string(uncworker.ReasonConfigurationNotAllowlisted)}
	env := newWSLTaskEnv(t, fixedEditChecker{result: project.EditCapability{Editable: true}}, workerErr)
	before := dbSnapshot(t, env.db)

	_, err := env.ipc.ToggleTask(ctx, task.ToggleRequest{
		DocumentID:   env.docID,
		Revision:     env.doc.Revision,
		MarkerOffset: env.doc.Tasks[0].MarkerOffset,
		Done:         true,
	})
	var ipcErr *IPCError
	if !errors.As(err, &ipcErr) || ipcErr.Code != IPCErrorPermissionDenied || ipcErr.ReasonCode != string(project.EditReasonConfigurationNotAllowlisted) {
		t.Fatalf("err = %v, want permission_denied (configuration_not_allowlisted)", err)
	}
	if env.replaces != 1 {
		t.Fatalf("worker replace calls = %d, want 1 rejected call", env.replaces)
	}
	env.replaces = 0
	env.assertNothingWritten(t, before)
}

func TestToggleTaskIPCErrorCodes(t *testing.T) {
	ctx := context.Background()
	env := newWSLTaskEnv(t, fixedEditChecker{result: project.EditCapability{Editable: true}}, nil)

	_, err := env.ipc.ToggleTask(ctx, task.ToggleRequest{DocumentID: env.docID, Revision: "bad"})
	var ipcErr *IPCError
	if !errors.As(err, &ipcErr) || ipcErr.Code != IPCErrorInvalidInput {
		t.Fatalf("malformed err = %v, want invalid_input", err)
	}
	_, err = env.ipc.ToggleTask(ctx, task.ToggleRequest{DocumentID: env.docID + 1, Revision: env.doc.Revision})
	if !errors.As(err, &ipcErr) || ipcErr.Code != IPCErrorNotFound {
		t.Fatalf("unknown err = %v, want not_found", err)
	}
	mustExec(t, env.db, `INSERT INTO pending_updates (document_id) VALUES (?)`, env.docID)
	_, err = env.ipc.ToggleTask(ctx, task.ToggleRequest{DocumentID: env.docID, Revision: env.doc.Revision, MarkerOffset: env.doc.Tasks[0].MarkerOffset, Done: true})
	if !errors.As(err, &ipcErr) || ipcErr.Code != IPCErrorConflict || ipcErr.ReasonCode != string(task.ConflictUpdatePendingReconcile) {
		t.Fatalf("pending err = %v, want conflict (update_pending_reconcile)", err)
	}
	if env.starts != 0 {
		t.Fatal("rejected requests started a worker")
	}

	var uninitialized *ProjectService
	if _, err := uninitialized.ToggleTask(ctx, task.ToggleRequest{}); !errors.As(err, &ipcErr) || ipcErr.Code != IPCErrorIOError {
		t.Fatalf("nil service err = %v, want io_error", err)
	}
}
