package scan

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSYNC03FailurePreservationAndRootRemoval(t *testing.T) {
	ctx := context.Background()

	t.Run("partial failure preserves failed scope index while updating completed scope", func(t *testing.T) {
		rootDir := t.TempDir()
		writeTestFile(t, rootDir, "proj_ok/.reifu.jsonc", `{"project":{"name":"ok"}}`)
		writeTestFile(t, rootDir, "proj_ok/docs/keep.md", "# Keep\n\nOkKeepToken\n\n- [ ] KeepTask\n")
		writeTestFile(t, rootDir, "proj_ok/docs/remove.md", "# Remove\n\nOkRemoveToken\n\n- [ ] RemoveTask\n")
		writeTestFile(t, rootDir, "proj_fail/.reifu.jsonc", `{"project":{"name":"fail"}}`)
		writeTestFile(t, rootDir, "proj_fail/docs/protected.md", "# Protected\n\nProtectedToken\n\n- [ ] ProtectedTask\n")

		store := openTestIndexStore(t)
		root := mustParseTestRoot(t, rootDir)
		baseOpener := NewFSRootOpener(FSRootOpenerOptions{})
		clock := &steppingFakeClock{now: time.Date(2026, 12, 13, 6, 0, 0, 0, time.UTC)}

		res1, err := DiscoverAndSyncRoot(ctx, root, baseOpener, store, DiscoverOptions{Clock: clock}, SyncOptions{Clock: clock})
		if err != nil {
			t.Fatalf("initial sync: %v", err)
		}
		if res1.State != ScanStateReady {
			t.Fatalf("res1.State = %s, want ready", res1.State)
		}
		assertDBCount(t, store.db.SQL(), "documents", 3)
		assertFTSMatches(t, store.db.SQL(), "ProtectedToken", 1)

		if err := os.Remove(filepath.Join(rootDir, "proj_ok", "docs", "remove.md")); err != nil {
			t.Fatalf("remove proj_ok/docs/remove.md: %v", err)
		}

		failingOpener := &faultInjectingOpener{
			inner: baseOpener,
			listOverride: func(relDir string) ([]DirEntry, error, bool) {
				if strings.EqualFold(relDir, "proj_fail") {
					return nil, errors.New("simulated directory read failure"), true
				}
				return nil, nil, false
			},
		}

		res2, err := DiscoverAndSyncRoot(ctx, root, failingOpener, store, DiscoverOptions{Clock: clock}, SyncOptions{Clock: clock})
		if err != nil {
			t.Fatalf("partial sync: %v", err)
		}
		if res2.State != ScanStatePartial || res2.DeletedDocs != 1 {
			t.Fatalf("res2 = %+v, want partial and DeletedDocs=1", res2)
		}

		assertRowPresence(t, store.db.SQL(), "documents", "relative_path = 'docs/remove.md'", 0)
		assertFTSMatches(t, store.db.SQL(), "OkRemoveToken", 0)
		assertRowPresence(t, store.db.SQL(), "documents", "relative_path = 'docs/keep.md'", 1)
		assertFTSMatches(t, store.db.SQL(), "OkKeepToken", 1)

		// Failed directory preserves its project, document, task, and FTS entry.
		assertDBCount(t, store.db.SQL(), "projects", 2)
		assertRowPresence(t, store.db.SQL(), "documents", "relative_path = 'docs/protected.md'", 1)
		assertRowPresence(t, store.db.SQL(), "tasks", "label = 'ProtectedTask'", 1)
		assertFTSMatches(t, store.db.SQL(), "ProtectedToken", 1)
	})

	t.Run("broken config preserves existing index and stops scan and edit", func(t *testing.T) {
		rootDir := t.TempDir()
		writeTestFile(t, rootDir, ".reifu.jsonc", `{"project":{"name":"keep"}}`)
		writeTestFile(t, rootDir, "README.md", "# Keep\n\nBrokenConfigToken\n\n- [ ] KeepTask\n")

		store := openTestIndexStore(t)
		validCfg, err := NewConfig(ConfigVersion, []string{rootDir}, parseRoot)
		if err != nil {
			t.Fatalf("NewConfig: %v", err)
		}
		svc := NewService(Config{}, nil)
		if _, err := svc.ApplyConfig(ctx, validCfg, nil, store); err != nil {
			t.Fatalf("ApplyConfig valid: %v", err)
		}
		opener := NewFSRootOpener(FSRootOpenerOptions{})
		clock := &steppingFakeClock{now: time.Date(2026, 12, 13, 7, 0, 0, 0, time.UTC)}
		if _, err := svc.SyncConfiguredRoots(ctx, opener, store, DiscoverOptions{Clock: clock}, SyncOptions{Clock: clock}); err != nil {
			t.Fatalf("SyncConfiguredRoots: %v", err)
		}
		assertDBCount(t, store.db.SQL(), "roots", 1)
		assertDBCount(t, store.db.SQL(), "projects", 1)
		assertDBCount(t, store.db.SQL(), "documents", 1)
		assertDBCount(t, store.db.SQL(), "tasks", 1)
		assertFTSMatches(t, store.db.SQL(), "BrokenConfigToken", 1)

		badCases := []struct {
			name string
			raw  string
		}{
			{name: "syntax error", raw: `{"version":1,"roots":[`},
			{name: "unknown version", raw: `{"version":99,"roots":[]}`},
			{name: "overlapping roots", raw: `{"version":1,"roots":["D:\\a","D:\\a\\b"]}`},
		}
		for _, tc := range badCases {
			t.Run(tc.name, func(t *testing.T) {
				badCfg, badErr := ParseConfig([]byte(tc.raw))
				if badErr == nil {
					t.Fatalf("expected ParseConfig error for %s", tc.name)
				}
				deleted, err := svc.ApplyConfig(ctx, badCfg, badErr, store)
				if err != nil || deleted != 0 {
					t.Fatalf("ApplyConfig(bad) = (%d, %v), want (0, nil)", deleted, err)
				}
				if svc.ScanAllowed() {
					t.Fatalf("ScanAllowed() = true after broken config")
				}
				if svc.EditAllowed() {
					t.Fatalf("EditAllowed() = true after broken config")
				}
				if _, err := svc.Discover(ctx, opener, DiscoverOptions{}); err == nil {
					t.Fatalf("Discover succeeded with broken config")
				}
				if _, err := svc.SyncConfiguredRoots(ctx, opener, store, DiscoverOptions{}, SyncOptions{}); err == nil {
					t.Fatalf("SyncConfiguredRoots succeeded with broken config")
				}

				assertDBCount(t, store.db.SQL(), "roots", 1)
				assertDBCount(t, store.db.SQL(), "projects", 1)
				assertDBCount(t, store.db.SQL(), "documents", 1)
				assertDBCount(t, store.db.SQL(), "tasks", 1)
				assertFTSMatches(t, store.db.SQL(), "BrokenConfigToken", 1)
			})
		}
	})

	t.Run("removing root from valid config deletes only its index and preserves source files and other roots", func(t *testing.T) {
		rootADir := t.TempDir()
		rootBDir := t.TempDir()

		markerA := `{"project":{"name":"projA"}}`
		docA := "# RootA\n\nRootAOnlyToken\n\n- [ ] RootATask\n"
		writeTestFile(t, rootADir, ".reifu.jsonc", markerA)
		writeTestFile(t, rootADir, "CORE.md", docA)

		writeTestFile(t, rootBDir, ".reifu.jsonc", `{"project":{"name":"projB"}}`)
		writeTestFile(t, rootBDir, "README.md", "# RootB\n\nRootBOnlyToken\n\n- [ ] RootBTask\n")

		store := openTestIndexStore(t)
		cfgBoth, err := NewConfig(ConfigVersion, []string{rootADir, rootBDir}, parseRoot)
		if err != nil {
			t.Fatalf("NewConfig both: %v", err)
		}
		svc := NewService(Config{}, nil)
		if _, err := svc.ApplyConfig(ctx, cfgBoth, nil, store); err != nil {
			t.Fatalf("ApplyConfig both: %v", err)
		}

		opener := NewFSRootOpener(FSRootOpenerOptions{})
		clock := &steppingFakeClock{now: time.Date(2026, 12, 13, 8, 0, 0, 0, time.UTC)}
		if _, err := svc.SyncConfiguredRoots(ctx, opener, store, DiscoverOptions{Clock: clock}, SyncOptions{Clock: clock}); err != nil {
			t.Fatalf("SyncConfiguredRoots both: %v", err)
		}
		assertDBCount(t, store.db.SQL(), "roots", 2)
		assertDBCount(t, store.db.SQL(), "projects", 2)
		assertDBCount(t, store.db.SQL(), "documents", 2)
		assertDBCount(t, store.db.SQL(), "tasks", 2)
		assertFTSMatches(t, store.db.SQL(), "RootAOnlyToken", 1)
		assertFTSMatches(t, store.db.SQL(), "RootBOnlyToken", 1)

		// Unregister rootA while keeping rootB.
		cfgOnlyB, err := NewConfig(ConfigVersion, []string{rootBDir}, parseRoot)
		if err != nil {
			t.Fatalf("NewConfig onlyB: %v", err)
		}
		deleted, err := svc.ApplyConfig(ctx, cfgOnlyB, nil, store)
		if err != nil {
			t.Fatalf("ApplyConfig onlyB: %v", err)
		}
		if deleted != 1 {
			t.Fatalf("deleted roots = %d, want 1", deleted)
		}

		assertDBCount(t, store.db.SQL(), "roots", 1)
		assertDBCount(t, store.db.SQL(), "projects", 1)
		assertDBCount(t, store.db.SQL(), "documents", 1)
		assertDBCount(t, store.db.SQL(), "tasks", 1)
		assertFTSMatches(t, store.db.SQL(), "RootAOnlyToken", 0)
		assertFTSMatches(t, store.db.SQL(), "RootBOnlyToken", 1)

		// Original files on disk under unregistered rootA must remain intact.
		gotMarker, err := os.ReadFile(filepath.Join(rootADir, ".reifu.jsonc"))
		if err != nil || string(gotMarker) != markerA {
			t.Fatalf("rootA .reifu.jsonc = (%q, %v), want %q", string(gotMarker), err, markerA)
		}
		gotDoc, err := os.ReadFile(filepath.Join(rootADir, "CORE.md"))
		if err != nil || string(gotDoc) != docA {
			t.Fatalf("rootA CORE.md = (%q, %v), want %q", string(gotDoc), err, docA)
		}
	})

	t.Run("reifu.jsonc read failure and read-phase timeout preserve project metadata and classify abortReason", func(t *testing.T) {
		rootDir := t.TempDir()
		writeTestFile(t, rootDir, ".reifu.jsonc", `{"project":{"name":"custom-name"},"workflow":{"stack":["Rust","Tauri"]}}`)
		writeTestFile(t, rootDir, "go.mod", "module example.com/preserve\n")
		writeTestFile(t, rootDir, "README.md", "# Custom\n\nMetaPreserveToken\n\n- [ ] MetaTask\n")

		store := openTestIndexStore(t)
		root := mustParseTestRoot(t, rootDir)
		baseOpener := NewFSRootOpener(FSRootOpenerOptions{})
		clock := &steppingFakeClock{now: time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC)}

		branch := "feature/keep"
		commitAt := "2026-12-13T00:00:00Z"
		commitMsg := "keep commit"
		stamp := "stamp-v1"
		gitExtractor := &stubGitExtractor{
			meta: GitMetadata{
				Branch:        &branch,
				LastCommitAt:  &commitAt,
				LastCommitMsg: &commitMsg,
				Stamp:         &stamp,
			},
		}

		res1, err := DiscoverAndSyncRoot(
			ctx,
			root,
			baseOpener,
			store,
			DiscoverOptions{Clock: clock},
			SyncOptions{Clock: clock, GitExtractor: gitExtractor},
		)
		if err != nil {
			t.Fatalf("initial sync: %v", err)
		}
		if res1.State != ScanStateReady {
			t.Fatalf("res1.State = %s, want ready", res1.State)
		}

		assertProjectMeta := func(t *testing.T) {
			t.Helper()
			var (
				name          string
				techStack     string
				gitBranch     sql.NullString
				missingReason sql.NullString
			)
			if err := store.db.SQL().QueryRowContext(
				ctx,
				`SELECT p.name, p.tech_stack, w.git_branch, w.git_missing_reason
				 FROM projects p JOIN worktrees w ON w.project_id = p.id AND w.is_representative = 1 LIMIT 1`,
			).Scan(&name, &techStack, &gitBranch, &missingReason); err != nil {
				t.Fatalf("query project: %v", err)
			}
			if name != "custom-name" {
				t.Fatalf("project name = %q, want %q", name, "custom-name")
			}
			if techStack != `["Go","Rust","Tauri"]` {
				t.Fatalf("project tech_stack = %q, want %q", techStack, `["Go","Rust","Tauri"]`)
			}
			if !gitBranch.Valid || gitBranch.String != "feature/keep" || missingReason.Valid {
				t.Fatalf("project git = (%v, %v), want branch=%q missingReason=NULL", gitBranch, missingReason, "feature/keep")
			}
		}
		assertProjectMeta(t)

		// 1. .reifu.jsonc read I/O failure records DiscoveryFailure and preserves Name and TechStack.
		reifuFailOpener := &faultInjectingOpener{
			inner: baseOpener,
			readOverride: func(relPath string) (FileReadResult, error, bool) {
				if strings.EqualFold(relPath, ".reifu.jsonc") {
					return FileReadResult{}, errors.New("simulated reifu read I/O failure"), true
				}
				return FileReadResult{}, nil, false
			},
		}
		res2, err := DiscoverAndSyncRoot(
			ctx,
			root,
			reifuFailOpener,
			store,
			DiscoverOptions{Clock: clock},
			SyncOptions{Clock: clock, GitExtractor: gitExtractor},
		)
		if err != nil {
			t.Fatalf("reifu failure sync: %v", err)
		}
		if res2.State != ScanStatePartial || len(res2.Failures) != 1 || res2.Failures[0].Scope != ".reifu.jsonc" {
			t.Fatalf("res2 = %+v, want partial with .reifu.jsonc failure", res2)
		}
		assertProjectMeta(t)

		// 2. RootScanTimeout during ReadFile preserves Name, TechStack, and Git, and aborts session with "timeout".
		writeTestFileWithMtime(
			t,
			filepath.Join(rootDir, "README.md"),
			"# Updated\n\nShouldNotCommit\n",
			time.Date(2026, 12, 13, 9, 5, 0, 0, time.UTC),
		)
		timeoutClock := newControllableClock(time.Date(2026, 12, 13, 9, 10, 0, 0, time.UTC))
		timeoutOpener := &timeoutRecordingOpener{
			inner: baseOpener,
			onRead: func(readCtx context.Context, relPath string) (FileReadResult, error, bool) {
				if strings.EqualFold(relPath, "README.md") {
					timeoutClock.Fire()
					<-readCtx.Done()
					return FileReadResult{}, readCtx.Err(), true
				}
				return FileReadResult{}, nil, false
			},
		}
		res3, err := DiscoverAndSyncRoot(
			ctx,
			root,
			timeoutOpener,
			store,
			DiscoverOptions{Clock: timeoutClock, RootTimeout: time.Second},
			SyncOptions{Clock: timeoutClock, GitExtractor: gitExtractor},
		)
		if err != nil {
			t.Fatalf("timeout sync: %v", err)
		}
		if res3.State != ScanStatePartial {
			t.Fatalf("res3.State = %s, want partial", res3.State)
		}
		if !timeoutOpener.closed || !timeoutOpener.aborted || timeoutOpener.abortReason != string(FailureTimeout) {
			t.Fatalf("session.Close = (closed=%v, aborted=%v, reason=%q), want (true, true, %q)",
				timeoutOpener.closed, timeoutOpener.aborted, timeoutOpener.abortReason, FailureTimeout)
		}
		assertProjectMeta(t)
		assertFTSMatches(t, store.db.SQL(), "MetaPreserveToken", 1)
		assertFTSMatches(t, store.db.SQL(), "ShouldNotCommit", 0)
	})
}

type stubGitExtractor struct {
	meta GitMetadata
}

func (s *stubGitExtractor) ExtractGit(context.Context, Root, DiscoveredProject, *GitMetadata) GitMetadata {
	return CloneGitMetadata(s.meta)
}

type controllableClock struct {
	now time.Time
	ch  chan time.Time
}

func newControllableClock(now time.Time) *controllableClock {
	return &controllableClock{
		now: now,
		ch:  make(chan time.Time, 1),
	}
}

func (c *controllableClock) Now() time.Time { return c.now }

func (c *controllableClock) NewTimer(time.Duration) Timer {
	return &controllableTimer{ch: c.ch}
}

func (c *controllableClock) Fire() {
	select {
	case c.ch <- c.now:
	default:
	}
}

type controllableTimer struct {
	ch chan time.Time
}

func (t *controllableTimer) C() <-chan time.Time { return t.ch }
func (t *controllableTimer) Stop() bool          { return true }

type timeoutRecordingOpener struct {
	inner       RootOpener
	onRead      func(ctx context.Context, relPath string) (FileReadResult, error, bool)
	closed      bool
	aborted     bool
	abortReason string
}

func (o *timeoutRecordingOpener) OpenRoot(ctx context.Context, root Root) (RootSession, error) {
	sess, err := o.inner.OpenRoot(ctx, root)
	if err != nil {
		return nil, err
	}
	return &timeoutRecordingSession{inner: sess, owner: o}, nil
}

type timeoutRecordingSession struct {
	inner RootSession
	owner *timeoutRecordingOpener
}

func (s *timeoutRecordingSession) ListDir(ctx context.Context, relDir string) ([]DirEntry, error) {
	return s.inner.ListDir(ctx, relDir)
}

func (s *timeoutRecordingSession) ReadFile(ctx context.Context, relPath string, maxBytes int64) (FileReadResult, error) {
	if s.owner.onRead != nil {
		if res, err, handled := s.owner.onRead(ctx, relPath); handled {
			return res, err
		}
	}
	return s.inner.ReadFile(ctx, relPath, maxBytes)
}

func (s *timeoutRecordingSession) Close(abort bool, reason string) error {
	s.owner.closed = true
	s.owner.aborted = abort
	s.owner.abortReason = reason
	return s.inner.Close(abort, reason)
}
