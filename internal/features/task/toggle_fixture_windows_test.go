//go:build windows

package task

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"

	"tenkyu/internal/features/project"
	"tenkyu/internal/features/scan"
	"tenkyu/internal/shared/db"
	"tenkyu/internal/shared/pathguard"
	"tenkyu/internal/shared/safereplace"
)

const fixtureProjectID = "0123456789abcdef0123456789abcdef"

// countingWriter counts WriteTask calls and completed source replacements (writes).
type countingWriter struct {
	inner  SourceWriter
	calls  int
	writes int
}

func (w *countingWriter) WriteTask(ctx context.Context, target WriteTarget) (ReplaceOutcome, error) {
	w.calls++
	out, err := w.inner.WriteTask(ctx, target)
	if err == nil && out.Changed {
		w.writes++
	}
	return out, err
}

type fixedChecker struct {
	result project.EditCapability
}

func (c fixedChecker) CheckEditCapability(context.Context, project.EditCapabilityTarget) project.EditCapability {
	return c.result
}

type toggleFixture struct {
	t                *testing.T
	db               *db.DB
	rootDir          string
	projDir          string
	writer           *countingWriter
	svc              *Service
	projSvc          *project.Service
	beforeTargetOpen func() error
	beforeReplace    func() error
}

func newToggleFixture(t *testing.T, checker project.EditCapabilityChecker) *toggleFixture {
	t.Helper()
	base := t.TempDir()
	rootDir := filepath.Join(base, "root")
	projDir := filepath.Join(rootDir, "alpha")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	rootPath, err := pathguard.ParsePath(rootDir)
	if err != nil {
		t.Fatal(err)
	}
	store, err := db.Open(context.Background(), filepath.Join(base, "state", "tenkyu.db"), db.Options{
		RegisteredRoots: []pathguard.Path{rootPath},
	})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	f := &toggleFixture{t: t, db: store, rootDir: rootDir, projDir: projDir}
	opts := safereplace.Options{
		BeforeTargetOpen: func() error {
			if f.beforeTargetOpen != nil {
				return f.beforeTargetOpen()
			}
			return nil
		},
		BeforeReplace: func() error {
			if f.beforeReplace != nil {
				return f.beforeReplace()
			}
			return nil
		},
	}
	f.writer = &countingWriter{inner: NewSourceRouter(opts, nil)}
	f.svc = NewService(ServiceOptions{
		Store:       NewSQLiteDocumentStore(store),
		Writer:      f.writer,
		EditChecker: checker,
		Locker:      scan.NewDocumentLocker(),
	})
	f.projSvc = project.NewService(project.NewSQLiteRepository(store), project.ServiceOptions{EditChecker: checker})

	f.exec(`INSERT INTO roots (id, path_key, display_path, environment, scan_state) VALUES (1, ?, ?, 'windows', 'ready')`,
		rootPath.Key, rootPath.Path)
	f.exec(`INSERT INTO projects (id, root_id, path_key, root_path, name, indexed_at) VALUES (?, 1, ?, ?, 'alpha', '2026-12-16T00:00:00Z')`,
		fixtureProjectID, strings.ToLower(projDir), projDir)
	f.exec(`INSERT INTO worktrees (project_id, name, path_key, root_path, is_representative) VALUES (?, '', ?, ?, 1)`,
		fixtureProjectID, strings.ToLower(projDir), projDir)
	return f
}

func (f *toggleFixture) exec(query string, args ...any) {
	f.t.Helper()
	if _, err := f.db.SQL().ExecContext(context.Background(), query, args...); err != nil {
		f.t.Fatalf("exec %q: %v", query, err)
	}
}

// addDocument writes content under the project and indexes it the same way a scan would.
func (f *toggleFixture) addDocument(rel string, content []byte) (int64, scan.ExtractedDocument) {
	f.t.Helper()
	path := filepath.Join(f.projDir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(path, content, 0o600); err != nil {
		f.t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		f.t.Fatal(err)
	}
	doc := scan.ExtractMarkdown(content)
	headings, err := json.Marshal(doc.Headings)
	if err != nil {
		f.t.Fatal(err)
	}
	res, err := f.db.SQL().ExecContext(context.Background(),
		`INSERT INTO documents (project_id, worktree_id, relative_path, mtime_ns, size, revision, body, headings_json) VALUES (?, (SELECT id FROM worktrees WHERE project_id = ? AND is_representative = 1), ?, ?, ?, ?, ?, ?)`,
		fixtureProjectID, fixtureProjectID, rel, info.ModTime().UnixNano(), info.Size(), doc.Revision, doc.Body, string(headings))
	if err != nil {
		f.t.Fatal(err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		f.t.Fatal(err)
	}
	for _, task := range doc.Tasks {
		done := 0
		if task.Done {
			done = 1
		}
		f.exec(`INSERT INTO tasks (document_id, marker_offset, label, done) VALUES (?, ?, ?, ?)`, id, task.MarkerOffset, task.Label, done)
	}
	return id, doc
}

func (f *toggleFixture) path(rel string) string {
	return filepath.Join(f.projDir, filepath.FromSlash(rel))
}

func (f *toggleFixture) readFile(rel string) []byte {
	f.t.Helper()
	raw, err := os.ReadFile(f.path(rel))
	if err != nil {
		f.t.Fatal(err)
	}
	return raw
}

// snapshot serializes documents, tasks, and pending_updates for unchanged-state comparisons.
func (f *toggleFixture) snapshot() string {
	f.t.Helper()
	var b strings.Builder
	queries := []string{
		`SELECT id || '|' || relative_path || '|' || mtime_ns || '|' || size || '|' || revision || '|' || body || '|' || headings_json FROM documents ORDER BY id`,
		`SELECT document_id || '|' || marker_offset || '|' || label || '|' || done FROM tasks ORDER BY document_id, marker_offset`,
		`SELECT 'pending|' || document_id FROM pending_updates ORDER BY document_id`,
	}
	for _, q := range queries {
		rows, err := f.db.SQL().QueryContext(context.Background(), q)
		if err != nil {
			f.t.Fatal(err)
		}
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				f.t.Fatal(err)
			}
			b.WriteString(line)
			b.WriteByte('\n')
		}
		if err := rows.Err(); err != nil {
			f.t.Fatal(err)
		}
		_ = rows.Close()
	}
	return b.String()
}

func (f *toggleFixture) pendingCount() int {
	f.t.Helper()
	var n int
	if err := f.db.SQL().QueryRowContext(context.Background(), `SELECT COUNT(*) FROM pending_updates`).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

func (f *toggleFixture) assertFTSIntact() {
	f.t.Helper()
	if _, err := f.db.SQL().ExecContext(context.Background(), `INSERT INTO documents_fts(documents_fts) VALUES('integrity-check')`); err != nil {
		f.t.Fatalf("fts integrity-check: %v", err)
	}
}

func (f *toggleFixture) indexedTask(docID, offset int64) (bool, bool) {
	f.t.Helper()
	var done int
	err := f.db.SQL().QueryRowContext(context.Background(),
		`SELECT done FROM tasks WHERE document_id = ? AND marker_offset = ?`, docID, offset).Scan(&done)
	if err != nil {
		return false, false
	}
	return done != 0, true
}

func taskOffsetByIndex(t *testing.T, doc scan.ExtractedDocument, idx int) int64 {
	t.Helper()
	if idx >= len(doc.Tasks) {
		t.Fatalf("document has %d tasks, want index %d", len(doc.Tasks), idx)
	}
	return doc.Tasks[idx].MarkerOffset
}

func assertConflict(t *testing.T, err error, reason ConflictReason) {
	t.Helper()
	var conflict *ConflictError
	if !errors.As(err, &conflict) {
		t.Fatalf("err = %v, want ConflictError", err)
	}
	if conflict.Reason != reason {
		t.Fatalf("conflict reason = %q, want %q", conflict.Reason, reason)
	}
}

func assertPermission(t *testing.T, err error, reason project.EditReasonCode) {
	t.Helper()
	var perm *PermissionError
	if !errors.As(err, &perm) {
		t.Fatalf("err = %v, want PermissionError", err)
	}
	if perm.Reason != reason {
		t.Fatalf("permission reason = %q, want %q", perm.Reason, reason)
	}
}

func assertSingleByteChange(t *testing.T, before, after []byte, offset int64, want byte) {
	t.Helper()
	if len(before) != len(after) {
		t.Fatalf("length changed: %d -> %d", len(before), len(after))
	}
	for i := range before {
		if before[i] == after[i] {
			continue
		}
		if int64(i) != offset || after[i] != want {
			t.Fatalf("unexpected change at %d: %q -> %q (want only %q at %d)", i, before[i], after[i], want, offset)
		}
	}
	if after[offset] != want {
		t.Fatalf("byte at %d = %q, want %q", offset, after[offset], want)
	}
}

func applyProtectedDACL(t *testing.T, path string) string {
	t.Helper()
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;FA;;;" + user.User.Sid.String() + ")(A;;FR;;;AU)")
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	secInfo := windows.SECURITY_INFORMATION(windows.DACL_SECURITY_INFORMATION | windows.PROTECTED_DACL_SECURITY_INFORMATION)
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, secInfo, nil, nil, dacl, nil); err != nil {
		t.Fatal(err)
	}
	return readDACL(t, path)
}

func readDACL(t *testing.T, path string) string {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	return sd.String()
}

func openWriterHandle(t *testing.T, path string) windows.Handle {
	t.Helper()
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	share := uint32(windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE)
	h, err := windows.CreateFile(ptr, windows.GENERIC_WRITE, share, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func closeTestHandle(h windows.Handle) {
	_ = windows.CloseHandle(h)
}
