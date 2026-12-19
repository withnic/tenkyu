//go:build windows

package task

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"tenkyu/internal/features/project"
	"tenkyu/internal/features/scan"
	"tenkyu/internal/shared/db"
	"tenkyu/internal/shared/pathguard"
	"tenkyu/internal/shared/safereplace"
	"tenkyu/internal/shared/uncworker"
)

const (
	recoveryDocRel       = "alpha/CORE.md"
	recoveryWSLRoot      = `\\wsl.localhost\Ubuntu\home\dev\tenkyu-root`
	recoveryReplaceLimit = 5 * time.Second
	recoveryReapLimit    = 3 * time.Second
)

// recoveryEnv wires a real SQLite index, scan service, task service, and fake UNC children over one root.
type recoveryEnv struct {
	t         *testing.T
	env       scan.Environment
	srcDir    string
	dbPath    string
	rootPath  pathguard.Path
	config    scan.Config
	opener    *mirrorOpener
	clock     *recoveryClock
	runner    *fakeChildRunner
	db        *db.DB
	scanSvc   *scan.Service
	store     *faultyCommitStore
	writer    *countingWriter
	svc       *Service
	projSvc   *project.Service
	projectID string
	docID     int64

	unreapedMu sync.Mutex
	unreaped   []uncworker.UnreapedRecord

	beforeReplace func() error
}

func newRecoveryEnv(t *testing.T, env scan.Environment, content []byte) *recoveryEnv {
	t.Helper()
	base := t.TempDir()
	srcDir := filepath.Join(base, "src")
	if err := os.MkdirAll(filepath.Join(srcDir, "alpha"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "alpha", ".reifu.jsonc"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, filepath.FromSlash(recoveryDocRel)), content, 0o600); err != nil {
		t.Fatal(err)
	}
	rootRaw := srcDir
	if env == scan.EnvironmentWSL2 {
		rootRaw = recoveryWSLRoot
	}
	rootPath, err := pathguard.ParsePath(rootRaw)
	if err != nil {
		t.Fatal(err)
	}
	cfgJSON := fmt.Sprintf(`{"version":1,"roots":[%q]}`, rootRaw)
	cfg, err := scan.ParseConfig([]byte(cfgJSON))
	if err != nil {
		t.Fatalf("parse config: %v", err)
	}
	e := &recoveryEnv{
		t:        t,
		env:      env,
		srcDir:   srcDir,
		dbPath:   filepath.Join(base, "state", "tenkyu.db"),
		rootPath: rootPath,
		config:   cfg,
		opener:   &mirrorOpener{dir: srcDir},
		clock:    newRecoveryClock(),
		runner:   &fakeChildRunner{dir: srcDir},
	}
	e.open()
	e.scan()
	if err := e.db.SQL().QueryRowContext(context.Background(), `SELECT id, project_id FROM documents WHERE relative_path = 'CORE.md'`).
		Scan(&e.docID, &e.projectID); err != nil {
		t.Fatalf("initial scan did not index CORE.md: %v", err)
	}
	t.Cleanup(func() {
		for _, c := range e.runner.children {
			c.exit()
		}
	})
	return e
}

// open (re)opens the DB and builds fresh services, as an application restart does.
func (e *recoveryEnv) open() {
	t := e.t
	store, err := db.Open(context.Background(), e.dbPath, db.Options{RegisteredRoots: []pathguard.Path{e.rootPath}})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	e.db = store
	t.Cleanup(func() { _ = store.Close() })
	e.scanSvc = scan.NewService(e.config, nil)
	checker := fixedChecker{result: project.EditCapability{Editable: true}}
	starter := NewWorkerStarter(uncworker.ClientOptions{
		Runner:      e.runner,
		Clock:       e.clock,
		ReapTimeout: recoveryReapLimit,
		OnUnreaped: func(rec uncworker.UnreapedRecord) {
			e.unreapedMu.Lock()
			e.unreaped = append(e.unreaped, rec)
			e.unreapedMu.Unlock()
		},
	})
	local := safereplace.Options{BeforeReplace: func() error {
		if e.beforeReplace != nil {
			return e.beforeReplace()
		}
		return nil
	}}
	e.writer = &countingWriter{inner: NewSourceRouterWithOptions(local, starter, SourceRouterOptions{
		Updates:        e.scanSvc.UpdateTracker(),
		Clock:          e.clock,
		ReplaceTimeout: recoveryReplaceLimit,
	})}
	e.store = &faultyCommitStore{DocumentStore: NewSQLiteDocumentStore(store)}
	e.svc = NewService(ServiceOptions{Store: e.store, Writer: e.writer, EditChecker: checker, Locker: e.scanSvc.Locker()})
	e.projSvc = project.NewService(project.NewSQLiteRepository(store), project.ServiceOptions{EditChecker: checker})
}

func (e *recoveryEnv) restart() {
	e.t.Helper()
	if err := e.db.Close(); err != nil {
		e.t.Fatalf("close db: %v", err)
	}
	e.open()
}

func (e *recoveryEnv) scan() scan.ScanResult {
	e.t.Helper()
	res, err := e.scanSvc.RunScan(context.Background(), scan.RunOptions{Opener: e.opener, Store: scan.NewSQLiteIndexStore(e.db)})
	if err != nil {
		e.t.Fatalf("scan: %v", err)
	}
	return res
}

func (e *recoveryEnv) source() []byte {
	e.t.Helper()
	raw, err := os.ReadFile(filepath.Join(e.srcDir, filepath.FromSlash(recoveryDocRel)))
	if err != nil {
		e.t.Fatal(err)
	}
	return raw
}

func (e *recoveryEnv) snapshot() string { return dbSnapshot(e.t, e.db.SQL()) }

func (e *recoveryEnv) pending() bool {
	e.t.Helper()
	var n int
	if err := e.db.SQL().QueryRowContext(context.Background(), `SELECT COUNT(*) FROM pending_updates WHERE document_id = ?`, e.docID).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n == 1
}

func (e *recoveryEnv) indexedRevision() string {
	e.t.Helper()
	var rev string
	if err := e.db.SQL().QueryRowContext(context.Background(), `SELECT revision FROM documents WHERE id = ?`, e.docID).Scan(&rev); err != nil {
		e.t.Fatal(err)
	}
	return rev
}

func (e *recoveryEnv) taskDone(offset int64) bool {
	e.t.Helper()
	var done int
	if err := e.db.SQL().QueryRowContext(context.Background(), `SELECT done FROM tasks WHERE document_id = ? AND marker_offset = ?`, e.docID, offset).Scan(&done); err != nil {
		e.t.Fatal(err)
	}
	return done != 0
}

func (e *recoveryEnv) ftsHits(term string) int {
	e.t.Helper()
	var n int
	if err := e.db.SQL().QueryRowContext(context.Background(), `SELECT COUNT(*) FROM documents_fts WHERE documents_fts MATCH ?`, `"`+term+`"`).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func (e *recoveryEnv) detailPending() bool {
	e.t.Helper()
	detail, err := e.projSvc.GetProjectDetail(context.Background(), e.projectID, "")
	if err != nil {
		e.t.Fatalf("detail: %v", err)
	}
	for _, d := range detail.Documents {
		if d.ID == e.docID {
			return d.UpdatePending
		}
	}
	e.t.Fatal("document missing from detail")
	return false
}

func (e *recoveryEnv) held() bool {
	return e.scanSvc.UpdateTracker().Held(scan.NewDocumentKey(e.projectID, "CORE.md", e.env))
}

func (e *recoveryEnv) assertReconciled(content []byte) {
	e.t.Helper()
	doc := scan.ExtractMarkdown(content)
	if e.pending() || e.detailPending() {
		e.t.Fatal("pending_updates or update_pending remains after reconcile")
	}
	if e.indexedRevision() != doc.Revision {
		e.t.Fatalf("indexed revision = %s, want source revision %s", e.indexedRevision(), doc.Revision)
	}
	for _, task := range doc.Tasks {
		if e.taskDone(task.MarkerOffset) != task.Done {
			e.t.Fatalf("indexed task %d done mismatch with source", task.MarkerOffset)
		}
	}
	if e.ftsHits("recovery-marker") != 1 {
		e.t.Fatal("FTS row missing after reconcile")
	}
}

func assertOutcomeUnknown(t *testing.T, err error) {
	t.Helper()
	if !errors.Is(err, ErrReplaceOutcomeUnknown) {
		t.Fatalf("err = %v, want io_error (replace_outcome_unknown)", err)
	}
}

func setMtime(t *testing.T, path string, mtimeNS int64) {
	t.Helper()
	ts := time.Unix(0, mtimeNS)
	if err := os.Chtimes(path, ts, ts); err != nil {
		t.Fatal(err)
	}
}

func TestTTASK02_LocalSaveFailuresRestartAndForcedReconcile(t *testing.T) {
	cases := []struct {
		name    string
		newline string
	}{
		{name: "LF", newline: "\n"},
		{name: "CRLF", newline: "\r\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			content := []byte(strings.Join([]string{"# recovery-marker", "", "- [ ] first", "- [ ] second", ""}, tc.newline))
			e := newRecoveryEnv(t, scan.EnvironmentWindows, content)
			doc := scan.ExtractMarkdown(content)
			first := taskOffsetByIndex(t, doc, 0)
			second := taskOffsetByIndex(t, doc, 1)

			// Fault before the replace: source, index, and pending stay untouched.
			before := e.snapshot()
			e.beforeReplace = func() error { return errors.New("injected fault before replace") }
			_, err := e.svc.ToggleTask(ctx, ToggleRequest{DocumentID: e.docID, Revision: doc.Revision, MarkerOffset: first, Done: true})
			if err == nil || errors.Is(err, ErrReplaceOutcomeUnknown) || errors.Is(err, ErrSavedPendingIndex) {
				t.Fatalf("pre-save fault err = %v, want plain failure", err)
			}
			e.beforeReplace = nil
			if !bytes.Equal(e.source(), content) || e.snapshot() != before {
				t.Fatal("pre-save fault changed the source or DB")
			}

			// DB fault after the replace: saved_pending_index, one-byte change, pending and old index kept.
			e.store.failCommit.Store(true)
			_, err = e.svc.ToggleTask(ctx, ToggleRequest{DocumentID: e.docID, Revision: doc.Revision, MarkerOffset: first, Done: true})
			e.store.failCommit.Store(false)
			if !errors.Is(err, ErrSavedPendingIndex) {
				t.Fatalf("post-save DB fault err = %v, want saved_pending_index", err)
			}
			saved := e.source()
			assertSingleByteChange(t, content, saved, first, 'x')
			if !e.pending() || e.indexedRevision() != doc.Revision || e.taskDone(first) {
				t.Fatal("post-save DB fault must keep pending and the previous index")
			}
			if !e.detailPending() {
				t.Fatal("detail update_pending = false while pending_updates is set")
			}
			afterFault := e.snapshot()
			calls := e.writer.calls
			_, err = e.svc.ToggleTask(ctx, ToggleRequest{DocumentID: e.docID, Revision: doc.Revision, MarkerOffset: second, Done: true})
			assertConflict(t, err, ConflictUpdatePendingReconcile)
			if e.writer.calls != calls || e.snapshot() != afterFault || !bytes.Equal(e.source(), saved) {
				t.Fatal("pending resend reached the writer or changed state")
			}

			// Restart with the source mtime/size equal to the stale index row; pending alone forces the reparse.
			var storedMtime int64
			if err := e.db.SQL().QueryRowContext(ctx, `SELECT mtime_ns FROM documents WHERE id = ?`, e.docID).Scan(&storedMtime); err != nil {
				t.Fatal(err)
			}
			setMtime(t, filepath.Join(e.srcDir, filepath.FromSlash(recoveryDocRel)), storedMtime)
			e.restart()
			res := e.scan()
			if len(res.Roots) != 1 || res.Roots[0].ReparsedDocs != 1 {
				t.Fatalf("restart scan reparsed %+v, want exactly the pending document", res.Roots)
			}
			e.assertReconciled(saved)

			// The latest revision is accepted again.
			out, err := e.svc.ToggleTask(ctx, ToggleRequest{DocumentID: e.docID, Revision: e.indexedRevision(), MarkerOffset: second, Done: true})
			if err != nil || !out.Changed {
				t.Fatalf("toggle after reconcile: %+v, %v", out, err)
			}
			assertSingleByteChange(t, saved, e.source(), second, 'x')
			if e.pending() || !e.taskDone(second) {
				t.Fatal("toggle after reconcile did not commit")
			}
		})
	}
}

// startStalledToggle runs ToggleTask in the background until the fake child has received the replace.
func (e *recoveryEnv) startStalledToggle(req ToggleRequest, mode childMode) (*fakeChild, chan error) {
	e.t.Helper()
	e.runner.enqueue(mode)
	errCh := make(chan error, 1)
	go func() {
		_, err := e.svc.ToggleTask(context.Background(), req)
		errCh <- err
	}()
	waitUntil(e.t, "replace request", func() bool {
		e.runner.mu.Lock()
		defer e.runner.mu.Unlock()
		return len(e.runner.children) > 0 && len(e.runner.children[len(e.runner.children)-1].replaceSeen) > 0
	})
	child := e.runner.last()
	<-child.replaceSeen
	e.clock.waitTimer(e.t, recoveryReplaceLimit)
	e.clock.Advance(recoveryReplaceLimit)
	return child, errCh
}

func TestTTASK02_WSLReplaceOutcomeUnknown(t *testing.T) {
	content := []byte("# recovery-marker\n\n- [ ] first\r\n- [ ] second\n")
	doc := scan.ExtractMarkdown(content)

	for _, applied := range []bool{true, false} {
		name := "replaced before stall"
		if !applied {
			name = "not replaced before stall"
		}
		t.Run(name, func(t *testing.T) {
			e := newRecoveryEnv(t, scan.EnvironmentWSL2, content)
			first := taskOffsetByIndex(t, doc, 0)
			second := taskOffsetByIndex(t, doc, 1)
			before := e.snapshot()

			child, errCh := e.startStalledToggle(
				ToggleRequest{DocumentID: e.docID, Revision: doc.Revision, MarkerOffset: first, Done: true},
				childMode{stall: true, applyBeforeStall: applied},
			)
			assertOutcomeUnknown(t, <-errCh)
			want := content
			if applied {
				assertSingleByteChange(t, content, e.source(), first, 'x')
				want = e.source()
			} else if !bytes.Equal(e.source(), content) {
				t.Fatal("source changed although the child did not replace")
			}
			if !e.pending() || e.snapshot() != before+fmt.Sprintf("pending|%d\n", e.docID) {
				t.Fatal("unknown outcome must keep pending_updates and leave the index untouched")
			}

			// A success response arriving after the stop is discarded.
			child.releaseLateResponse()
			if err := <-child.lateWritten; err == nil {
				t.Fatal("late response reached an open pipe after the stop")
			}
			if e.snapshot() != before+fmt.Sprintf("pending|%d\n", e.docID) {
				t.Fatal("late response changed the index")
			}
			waitUntil(t, "write hold release", func() bool { return !e.held() })

			// The next scan rereads the source even though mtime and size are unchanged.
			res := e.scan()
			if res.Roots[0].ReparsedDocs != 1 {
				t.Fatalf("scan reparsed %d documents, want the pending one", res.Roots[0].ReparsedDocs)
			}
			e.assertReconciled(want)

			starts := e.runner.starts.Load()
			out, err := e.svc.ToggleTask(context.Background(), ToggleRequest{DocumentID: e.docID, Revision: e.indexedRevision(), MarkerOffset: second, Done: true})
			if err != nil || !out.Changed || e.runner.starts.Load() != starts+1 {
				t.Fatalf("toggle with latest revision: %+v, %v", out, err)
			}
			assertSingleByteChange(t, want, e.source(), second, 'x')
			if e.pending() || !e.taskDone(second) || e.detailPending() {
				t.Fatal("latest-revision toggle did not commit")
			}
		})
	}
}

func TestTTASK02_WSLUnreapedChildHoldsReconcile(t *testing.T) {
	ctx := context.Background()
	content := []byte("# recovery-marker\n\n- [ ] first\n- [ ] second\n")
	doc := scan.ExtractMarkdown(content)
	first := taskOffsetByIndex(t, doc, 0)
	second := taskOffsetByIndex(t, doc, 1)
	e := newRecoveryEnv(t, scan.EnvironmentWSL2, content)

	child, errCh := e.startStalledToggle(
		ToggleRequest{DocumentID: e.docID, Revision: doc.Revision, MarkerOffset: first, Done: true},
		childMode{stall: true, unreapable: true},
	)
	assertOutcomeUnknown(t, <-errCh)
	e.clock.waitTimer(t, recoveryReapLimit)
	e.clock.Advance(recoveryReapLimit)
	waitUntil(t, "unreaped record", func() bool {
		e.unreapedMu.Lock()
		defer e.unreapedMu.Unlock()
		return len(e.unreaped) == 1 && e.unreaped[0].Reason == "replace_timeout"
	})
	if child.isExited() || !e.held() {
		t.Fatal("child should remain unreaped and hold the document")
	}
	held := e.snapshot()

	resendRejected := func(stage string) {
		t.Helper()
		starts := e.runner.starts.Load()
		state := e.snapshot()
		_, err := e.svc.ToggleTask(ctx, ToggleRequest{DocumentID: e.docID, Revision: doc.Revision, MarkerOffset: first, Done: true})
		assertConflict(t, err, ConflictUpdatePendingReconcile)
		if e.runner.starts.Load() != starts {
			t.Fatalf("%s: resend started a replace worker", stage)
		}
		if e.snapshot() != state || !bytes.Equal(e.source(), content) {
			t.Fatalf("%s: resend changed the source or DB", stage)
		}
		if !e.detailPending() {
			t.Fatalf("%s: detail update_pending = false before reconcile", stage)
		}
	}

	// While the child is unreaped, scans keep the index and pending row.
	e.scan()
	if e.snapshot() != held || !e.pending() {
		t.Fatal("scan reconciled a document whose replace worker is unreaped")
	}
	resendRejected("unreaped")

	// Reaped, but the source cannot be read: pending is still kept.
	child.reap()
	waitUntil(t, "write hold release", func() bool { return !e.held() })
	e.opener.setReadFailure(recoveryDocRel, true)
	e.scan()
	if e.snapshot() != held || !e.pending() {
		t.Fatal("failed reread must keep the index and pending row")
	}
	resendRejected("reread failed")

	// Readable again: the scan reconciles from the source and clears pending.
	e.opener.setReadFailure(recoveryDocRel, false)
	res := e.scan()
	if res.Roots[0].ReparsedDocs != 1 {
		t.Fatalf("scan reparsed %d documents, want the pending one", res.Roots[0].ReparsedDocs)
	}
	e.assertReconciled(content)

	out, err := e.svc.ToggleTask(ctx, ToggleRequest{DocumentID: e.docID, Revision: e.indexedRevision(), MarkerOffset: second, Done: true})
	if err != nil || !out.Changed {
		t.Fatalf("toggle with latest revision: %+v, %v", out, err)
	}
	assertSingleByteChange(t, content, e.source(), second, 'x')
	if e.pending() || !e.taskDone(second) || e.detailPending() {
		t.Fatal("latest-revision toggle did not commit")
	}
}
