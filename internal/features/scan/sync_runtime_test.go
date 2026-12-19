package scan

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"tenkyu/internal/shared/pathguard"
	"tenkyu/internal/shared/uncworker"
)

func TestSYNC02bRuntimeControlAndRecovery(t *testing.T) {
	t.Run("lifecycle unchanged modify delete single-project git update disconnect recovery and M-SCAN metrics", func(t *testing.T) {
		ctx := context.Background()
		rootDir := t.TempDir()
		projADir := filepath.Join(rootDir, "projA")
		projBDir := filepath.Join(rootDir, "projB")

		writeTestFile(t, projADir, ".reifu.jsonc", `{"project":{"name":"projA"}}`)
		writeTestFile(t, projADir, "README.md", "# A\n\nAlphaInitToken\n\n- [ ] TaskA1\n")
		writeTestFile(t, projADir, "docs/old.md", "# Old\n\nOldDocToken\n\n- [ ] OldTask\n")
		initFakeGitDir(t, projADir, "main", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\n", "logA0\n")

		writeTestFile(t, projBDir, ".reifu.jsonc", `{"project":{"name":"projB"}}`)
		writeTestFile(t, projBDir, "README.md", "# B\n\nBetaInitToken\n\n- [ ] TaskB1\n")
		initFakeGitDir(t, projBDir, "main", "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb\n", "logB0\n")

		cfgPath := filepath.Join(t.TempDir(), "config.jsonc")
		writeConfigFile(t, cfgPath, []string{rootDir})

		store := openTestIndexStore(t)
		root := mustParseTestRoot(t, rootDir)
		projAID := ProjectID(EnvironmentWindows, projectPathKey(t, root, "projA"))
		projBID := ProjectID(EnvironmentWindows, projectPathKey(t, root, "projB"))

		gitRunner := newScriptedGitRunner()
		gitRunner.SetRepo(projADir, "main", "2026-12-13T01:00:00Z", "commit A1")
		gitRunner.SetRepo(projBDir, "main", "2026-12-13T01:00:00Z", "commit B1")

		gitExtractor := NewLocalGitExtractor(LocalGitExtractorOptions{
			Runner:         gitRunner,
			GitExeResolver: func() (string, error) { return `C:\Program Files\Git\cmd\git.exe`, nil },
		})

		clock := newSharedFakeClock(time.Date(2026, 12, 13, 8, 0, 0, 0, time.UTC))
		var parseCalls atomic.Int32
		var metricEvents []ScanMetricEvent
		var muEvents sync.Mutex

		var reachable atomic.Bool
		reachable.Store(true)
		baseOpener := NewFSRootOpener(FSRootOpenerOptions{})
		opener := RootOpenerFunc(func(ctx context.Context, r Root) (RootSession, error) {
			if !reachable.Load() {
				return nil, fs.ErrNotExist
			}
			clock.Advance(25 * time.Millisecond)
			return baseOpener.OpenRoot(ctx, r)
		})

		svc := NewService(Config{}, nil)
		runOpts := func() RunOptions {
			return RunOptions{
				ConfigLoader: NewFileConfigLoader(cfgPath),
				Opener:       opener,
				Store:        store,
				Discover:     DiscoverOptions{Clock: scanClock{clock}},
				Sync: SyncOptions{
					Clock:        scanClock{clock},
					GitExtractor: gitExtractor,
					ParseDoc: func(raw []byte) ExtractedDocument {
						parseCalls.Add(1)
						return ExtractMarkdown(raw)
					},
				},
				OnMetricEvent: func(ev ScanMetricEvent) {
					muEvents.Lock()
					metricEvents = append(metricEvents, ev)
					muEvents.Unlock()
				},
			}
		}

		// 1. Initial scan indexes all 3 docs and runs Git for both projects.
		res1, err := svc.RunScan(ctx, runOpts())
		if err != nil {
			t.Fatalf("initial RunScan: %v", err)
		}
		if len(res1.Roots) != 1 || res1.Roots[0].State != ScanStateReady {
			t.Fatalf("res1.Roots = %+v", res1.Roots)
		}
		if res1.Metrics.ReparsedDocs != 3 || parseCalls.Load() != 3 {
			t.Fatalf("initial reparse=%d parseCalls=%d, want 3", res1.Metrics.ReparsedDocs, parseCalls.Load())
		}
		if res1.Metrics.GitInvocationsTotal != 4 ||
			res1.Metrics.GitInvocationsByProject[projAID] != 2 ||
			res1.Metrics.GitInvocationsByProject[projBID] != 2 {
			t.Fatalf("initial git metrics = %+v", res1.Metrics)
		}
		if res1.Metrics.Duration != 25*time.Millisecond {
			t.Fatalf("res1.Metrics.Duration = %v, want 25ms", res1.Metrics.Duration)
		}
		assertDBCount(t, store.db.SQL(), "documents", 3)
		assertDBCount(t, store.db.SQL(), "tasks", 3)
		assertFTSMatches(t, store.db.SQL(), "AlphaInitToken", 1)
		assertFTSMatches(t, store.db.SQL(), "OldDocToken", 1)
		assertFTSMatches(t, store.db.SQL(), "BetaInitToken", 1)
		assertProjectGitRow(t, store.db.SQL(), projAID, "commit A1", true, "")
		assertProjectGitRow(t, store.db.SQL(), projBID, "commit B1", true, "")

		// 2. Unchanged scan causes 0 reparses and 0 Git invocations.
		res2, err := svc.RunScan(ctx, runOpts())
		if err != nil {
			t.Fatalf("unchanged RunScan: %v", err)
		}
		if res2.Metrics.ReparsedDocs != 0 || parseCalls.Load() != 3 || res2.Metrics.GitInvocationsTotal != 0 {
			t.Fatalf("unchanged res2 = %+v parseCalls=%d", res2.Metrics, parseCalls.Load())
		}
		if gitRunner.Calls(projADir) != 2 || gitRunner.TotalCalls() != 4 {
			t.Fatalf("gitRunner calls projA=%d total=%d, want 2/4", gitRunner.Calls(projADir), gitRunner.TotalCalls())
		}

		// 3. Modify 1 doc, delete 1 doc, and update ref on projA only.
		writeTestFileWithMtime(t, filepath.Join(projADir, "README.md"), "# A\n\nAlphaUpdatedToken\n\n- [x] TaskA1\n", time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC))
		if err := os.Remove(filepath.Join(projADir, "docs", "old.md")); err != nil {
			t.Fatalf("remove old.md: %v", err)
		}
		updateFakeGitRef(t, projADir, "main", "1111111111111111111111111111111111111111\n", "logA1-updated\n")
		gitRunner.SetRepo(projADir, "main", "2026-12-13T09:00:00Z", "commit A2")

		res3, err := svc.RunScan(ctx, runOpts())
		if err != nil {
			t.Fatalf("modify/delete RunScan: %v", err)
		}
		if res3.Metrics.ReparsedDocs != 1 || res3.Roots[0].DeletedDocs != 1 || parseCalls.Load() != 4 {
			t.Fatalf("res3 = %+v parseCalls=%d", res3, parseCalls.Load())
		}
		if res3.Metrics.GitInvocationsTotal != 2 ||
			res3.Metrics.GitInvocationsByProject[projAID] != 2 ||
			res3.Metrics.GitInvocationsByProject[projBID] != 0 {
			t.Fatalf("res3 git metrics = %+v", res3.Metrics)
		}
		assertDBCount(t, store.db.SQL(), "documents", 2)
		assertDBCount(t, store.db.SQL(), "tasks", 2)
		assertFTSMatches(t, store.db.SQL(), "AlphaUpdatedToken", 1)
		assertFTSMatches(t, store.db.SQL(), "AlphaInitToken", 0)
		assertFTSMatches(t, store.db.SQL(), "OldDocToken", 0)
		assertRowPresence(t, store.db.SQL(), "tasks", "label = 'OldTask'", 0)
		assertProjectGitRow(t, store.db.SQL(), projAID, "commit A2", true, "")
		assertProjectGitRow(t, store.db.SQL(), projBID, "commit B1", true, "")

		// 4. Disconnect marks root offline and preserves all existing rows and FTS hits.
		reachable.Store(false)
		res4, err := svc.RunScan(ctx, runOpts())
		if err != nil {
			t.Fatalf("disconnect RunScan: %v", err)
		}
		if res4.Roots[0].State != ScanStateOffline || res4.Roots[0].Reached || res4.Metrics.GitInvocationsTotal != 0 {
			t.Fatalf("disconnect res4 = %+v", res4.Roots[0])
		}
		assertRootScanState(t, store.db.SQL(), root.Key, "offline")
		assertDBCount(t, store.db.SQL(), "documents", 2)
		assertDBCount(t, store.db.SQL(), "tasks", 2)
		assertFTSMatches(t, store.db.SQL(), "AlphaUpdatedToken", 1)
		assertFTSMatches(t, store.db.SQL(), "BetaInitToken", 1)

		// 5. Recovery restores ready state and syncs only newly modified doc.
		reachable.Store(true)
		writeTestFileWithMtime(t, filepath.Join(projBDir, "README.md"), "# B\n\nBetaRecoveredToken\n\n- [x] TaskB1\n", time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC))

		res5, err := svc.RunScan(ctx, runOpts())
		if err != nil {
			t.Fatalf("recovery RunScan: %v", err)
		}
		if res5.Roots[0].State != ScanStateReady || res5.Metrics.ReparsedDocs != 1 || parseCalls.Load() != 5 {
			t.Fatalf("recovery res5 = %+v parseCalls=%d", res5, parseCalls.Load())
		}
		assertRootScanState(t, store.db.SQL(), root.Key, "ready")
		assertFTSMatches(t, store.db.SQL(), "BetaRecoveredToken", 1)
		assertFTSMatches(t, store.db.SQL(), "BetaInitToken", 0)
		assertFTSMatches(t, store.db.SQL(), "AlphaUpdatedToken", 1)

		muEvents.Lock()
		defer muEvents.Unlock()
		if len(metricEvents) != 10 {
			t.Fatalf("metricEvents len = %d, want 10 (5 start + 5 commit)", len(metricEvents))
		}
		if metricEvents[0].Event != "scan_start" || metricEvents[1].Event != "scan_commit" {
			t.Fatalf("unexpected initial metric events: %+v", metricEvents[:2])
		}
	})

	t.Run("git stamp mutated mid-fetch and transient git failure reset stamp to null then recover on next scan", func(t *testing.T) {
		ctx := context.Background()

		t.Run("ref mutated during git fetch", func(t *testing.T) {
			rootDir := t.TempDir()
			projDir := filepath.Join(rootDir, "proj")
			writeTestFile(t, projDir, ".reifu.jsonc", `{"project":{"name":"proj"}}`)
			writeTestFile(t, projDir, "README.md", "# Proj\n\nStampRaceToken\n")
			initFakeGitDir(t, projDir, "main", "1111111111111111111111111111111111111111\n", "log0\n")

			store := openTestIndexStore(t)
			root := mustParseTestRoot(t, rootDir)
			projID := ProjectID(EnvironmentWindows, projectPathKey(t, root, "proj"))

			gitRunner := newScriptedGitRunner()
			gitRunner.SetRepo(projDir, "main", "2026-12-13T01:00:00Z", "commit 1")
			extractor := NewLocalGitExtractor(LocalGitExtractorOptions{
				Runner:         gitRunner,
				GitExeResolver: func() (string, error) { return `C:\Program Files\Git\cmd\git.exe`, nil },
			})
			svc := NewService(NewConfigNoErr(t, []string{rootDir}), nil)
			opts := RunOptions{
				Opener: NewFSRootOpener(FSRootOpenerOptions{}),
				Store:  store,
				Sync:   SyncOptions{GitExtractor: extractor},
			}

			// Initial scan commits valid non-null git_stamp.
			if _, err := svc.RunScan(ctx, opts); err != nil {
				t.Fatalf("initial RunScan: %v", err)
			}
			assertProjectGitRow(t, store.db.SQL(), projID, "commit 1", true, "")

			// Trigger ref update and mutate ref mid-fetch so afterStamp != beforeStamp.
			updateFakeGitRef(t, projDir, "main", "2222222222222222222222222222222222222222\n", "log1\n")
			gitRunner.SetRepo(projDir, "main", "2026-12-13T02:00:00Z", "commit 2")
			gitRunner.SetHook(projDir, func() {
				updateFakeGitRef(t, projDir, "main", "3333333333333333333333333333333333333333-concurrent\n", "log2-concurrent\n")
			})

			res2, err := svc.RunScan(ctx, opts)
			if err != nil {
				t.Fatalf("mid-fetch mutation RunScan: %v", err)
			}
			if res2.Metrics.GitInvocationsByProject[projID] != 2 {
				t.Fatalf("git invocations during mutation = %d, want 2", res2.Metrics.GitInvocationsByProject[projID])
			}
			assertProjectGitRow(t, store.db.SQL(), projID, "commit 2", false, "")

			// Next scan without concurrent mutation must re-fetch and finalize stamp.
			gitRunner.SetHook(projDir, nil)
			gitRunner.SetRepo(projDir, "main", "2026-12-13T03:00:00Z", "commit 3")
			res3, err := svc.RunScan(ctx, opts)
			if err != nil {
				t.Fatalf("recovery RunScan: %v", err)
			}
			if res3.Metrics.GitInvocationsByProject[projID] != 2 {
				t.Fatalf("git invocations on recovery = %d, want 2", res3.Metrics.GitInvocationsByProject[projID])
			}
			assertProjectGitRow(t, store.db.SQL(), projID, "commit 3", true, "")

			// Subsequent unchanged scan invokes Git 0 times.
			res4, err := svc.RunScan(ctx, opts)
			if err != nil {
				t.Fatalf("unchanged RunScan: %v", err)
			}
			if res4.Metrics.GitInvocationsTotal != 0 {
				t.Fatalf("git invocations after stabilized stamp = %d, want 0", res4.Metrics.GitInvocationsTotal)
			}
		})

		t.Run("transient git failure", func(t *testing.T) {
			rootDir := t.TempDir()
			projDir := filepath.Join(rootDir, "proj")
			writeTestFile(t, projDir, ".reifu.jsonc", `{"project":{"name":"proj"}}`)
			writeTestFile(t, projDir, "README.md", "# Proj\n\nGitTransientToken\n")
			initFakeGitDir(t, projDir, "main", "1111111111111111111111111111111111111111\n", "log0\n")

			store := openTestIndexStore(t)
			root := mustParseTestRoot(t, rootDir)
			projID := ProjectID(EnvironmentWindows, projectPathKey(t, root, "proj"))

			gitRunner := newScriptedGitRunner()
			gitRunner.SetRepo(projDir, "main", "2026-12-13T01:00:00Z", "commit 1")
			extractor := NewLocalGitExtractor(LocalGitExtractorOptions{
				Runner:         gitRunner,
				GitExeResolver: func() (string, error) { return `C:\Program Files\Git\cmd\git.exe`, nil },
			})
			svc := NewService(NewConfigNoErr(t, []string{rootDir}), nil)
			opts := RunOptions{
				Opener: NewFSRootOpener(FSRootOpenerOptions{}),
				Store:  store,
				Sync:   SyncOptions{GitExtractor: extractor},
			}

			if _, err := svc.RunScan(ctx, opts); err != nil {
				t.Fatalf("initial RunScan: %v", err)
			}
			assertProjectGitRow(t, store.db.SQL(), projID, "commit 1", true, "")

			// Update ref and inject transient failure in Git runner.
			updateFakeGitRef(t, projDir, "main", "2222222222222222222222222222222222222222\n", "log1\n")
			gitRunner.SetFailure(projDir, GitCommandResult{ExitCode: -1, TimedOut: true, Err: context.DeadlineExceeded})

			res2, err := svc.RunScan(ctx, opts)
			if err != nil {
				t.Fatalf("transient failure RunScan: %v", err)
			}
			if res2.Metrics.GitInvocationsByProject[projID] == 0 {
				t.Fatalf("expected git attempt before transient failure")
			}
			assertProjectGitRow(t, store.db.SQL(), projID, "", false, string(GitMissingUnavailable))

			// Clear failure and run next scan -> values and stamp are re-established.
			gitRunner.SetFailure(projDir, GitCommandResult{})
			gitRunner.SetRepo(projDir, "main", "2026-12-13T02:00:00Z", "commit 2")
			res3, err := svc.RunScan(ctx, opts)
			if err != nil {
				t.Fatalf("recovery RunScan: %v", err)
			}
			if res3.Metrics.GitInvocationsByProject[projID] != 2 {
				t.Fatalf("git invocations on recovery = %d, want 2", res3.Metrics.GitInvocationsByProject[projID])
			}
			assertProjectGitRow(t, store.db.SQL(), projID, "commit 2", true, "")

			res4, err := svc.RunScan(ctx, opts)
			if err != nil {
				t.Fatalf("unchanged RunScan: %v", err)
			}
			if res4.Metrics.GitInvocationsTotal != 0 {
				t.Fatalf("git invocations after recovery = %d, want 0", res4.Metrics.GitInvocationsTotal)
			}
		})
	})

	t.Run("04a UNC worker reachability and directory end timeouts preserve offline and partial scope and sync next root", func(t *testing.T) {
		ctx := context.Background()
		wslRoot1Str := `\\wsl.localhost\Ubuntu\home\dev\root1`
		wslRoot2Str := `\\wsl.localhost\Ubuntu\home\dev\root2`
		wslRoot1 := mustParseTestRoot(t, wslRoot1Str)
		wslRoot2 := mustParseTestRoot(t, wslRoot2Str)

		store := openTestIndexStore(t)
		clock := newSharedFakeClock(time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC))

		// Seed initial ready state for both WSL2 roots via real 04a worker pipe.
		seedRunner := newFakeUNCRunner(
			clock,
			fakeWorkerSpec{handler: newSeedRoot1Handler()},
			fakeWorkerSpec{handler: newSeedRoot2Handler("TokenRoot2Seed", "Task2C", false)},
		)
		opener := func(r uncworker.Runner) *FSRootOpener {
			return NewFSRootOpener(FSRootOpenerOptions{
				WorkerOptions: uncworker.ClientOptions{
					Runner:      r,
					Clock:       workerClock{clock},
					ReapTimeout: 3 * time.Second,
				},
			})
		}

		svc := NewService(NewConfigNoErr(t, []string{wslRoot1Str, wslRoot2Str}), nil)
		seedRes, err := svc.RunScan(ctx, RunOptions{
			Opener:   opener(seedRunner),
			Store:    store,
			Discover: DiscoverOptions{Clock: scanClock{clock}, RootTimeout: 30 * time.Second},
			Sync:     SyncOptions{Clock: scanClock{clock}},
		})
		if err != nil {
			t.Fatalf("seed RunScan: %v", err)
		}
		if len(seedRes.Roots) != 2 || seedRes.Roots[0].State != ScanStateReady || seedRes.Roots[1].State != ScanStateReady {
			t.Fatalf("seedRes = %+v", seedRes.Roots)
		}
		assertDBCount(t, store.db.SQL(), "documents", 5)
		assertDBCount(t, store.db.SQL(), "tasks", 5)
		assertFTSMatches(t, store.db.SQL(), "TokenRoot1A", 1)
		assertFTSMatches(t, store.db.SQL(), "TokenDocA", 1)
		assertFTSMatches(t, store.db.SQL(), "TokenRoot1B", 1)
		assertFTSMatches(t, store.db.SQL(), "TokenDocB", 1)
		assertFTSMatches(t, store.db.SQL(), "TokenRoot2Seed", 1)

		// Case 1: Timeout BEFORE reachability notification (Init blocks).
		initEntered := make(chan struct{})
		preTimeoutRunner := newFakeUNCRunner(
			clock,
			fakeWorkerSpec{
				handler: &stubUNCHandler{
					initFn: func(ctx context.Context, _ pathguard.Path) (uncworker.InitResult, error) {
						close(initEntered)
						<-ctx.Done()
						return uncworker.InitResult{}, ctx.Err()
					},
				},
			},
			fakeWorkerSpec{
				handler: newSeedRoot2Handler("TokenRoot2AfterOffline", "Task2CAfterOffline", true),
			},
		)

		scanDone := make(chan struct {
			res ScanResult
			err error
		}, 1)
		go func() {
			res, err := svc.RunScan(ctx, RunOptions{
				Opener:   opener(preTimeoutRunner),
				Store:    store,
				Discover: DiscoverOptions{Clock: scanClock{clock}, RootTimeout: 30 * time.Second},
				Sync:     SyncOptions{Clock: scanClock{clock}},
			})
			scanDone <- struct {
				res ScanResult
				err error
			}{res: res, err: err}
		}()

		<-initEntered
		clock.WaitForTimer(t, 30*time.Second)
		clock.Advance(30 * time.Second)

		out1 := <-scanDone
		if out1.err != nil {
			t.Fatalf("pre-reachability timeout RunScan: %v", out1.err)
		}
		if len(out1.res.Roots) != 2 {
			t.Fatalf("out1.res.Roots len = %d, want 2", len(out1.res.Roots))
		}
		if out1.res.Roots[0].State != ScanStateOffline || out1.res.Roots[0].Reached {
			t.Fatalf("root1 pre-reachability = %+v, want offline", out1.res.Roots[0])
		}
		if len(out1.res.Roots[0].Failures) == 0 || out1.res.Roots[0].Failures[0].Kind != FailureTimeout {
			t.Fatalf("root1 failures = %+v, want timeout", out1.res.Roots[0].Failures)
		}
		if out1.res.Roots[1].State != ScanStateReady || !out1.res.Roots[1].Reached {
			t.Fatalf("root2 after pre-reachability timeout = %+v, want ready", out1.res.Roots[1])
		}
		assertRootScanState(t, store.db.SQL(), wslRoot1.Key, "offline")
		assertRootScanState(t, store.db.SQL(), wslRoot2.Key, "ready")
		// All root1 rows preserved; root2 updated.
		assertDBCount(t, store.db.SQL(), "documents", 5)
		assertDBCount(t, store.db.SQL(), "tasks", 5)
		assertFTSMatches(t, store.db.SQL(), "TokenRoot1A", 1)
		assertFTSMatches(t, store.db.SQL(), "TokenDocA", 1)
		assertFTSMatches(t, store.db.SQL(), "TokenRoot1B", 1)
		assertFTSMatches(t, store.db.SQL(), "TokenDocB", 1)
		assertFTSMatches(t, store.db.SQL(), "TokenRoot2AfterOffline", 1)
		assertFTSMatches(t, store.db.SQL(), "TokenRoot2Seed", 0)
		assertRowPresence(t, store.db.SQL(), "tasks", "label = 'Task2CAfterOffline'", 1)

		// Case 2: Timeout MID-ENUMERATION after directory end for "a" & "a/docs", blocking on "b/projB".
		projBEntered := make(chan struct{})
		midHandler := newMidEnumerationTimeoutHandler(projBEntered)
		midTimeoutRunner := newFakeUNCRunner(
			clock,
			fakeWorkerSpec{handler: midHandler},
			fakeWorkerSpec{
				handler: newSeedRoot2Handler("TokenRoot2AfterPartial", "Task2CAfterPartial", false),
			},
		)

		scanDone2 := make(chan struct {
			res ScanResult
			err error
		}, 1)
		go func() {
			res, err := svc.RunScan(ctx, RunOptions{
				Opener:   opener(midTimeoutRunner),
				Store:    store,
				Discover: DiscoverOptions{Clock: scanClock{clock}, RootTimeout: 30 * time.Second},
				Sync:     SyncOptions{Clock: scanClock{clock}},
			})
			scanDone2 <- struct {
				res ScanResult
				err error
			}{res: res, err: err}
		}()

		<-projBEntered
		clock.WaitForTimer(t, 30*time.Second)
		clock.Advance(30 * time.Second)

		out2 := <-scanDone2
		if out2.err != nil {
			t.Fatalf("mid-enumeration timeout RunScan: %v", out2.err)
		}
		if len(out2.res.Roots) != 2 {
			t.Fatalf("out2.res.Roots len = %d, want 2", len(out2.res.Roots))
		}
		if out2.res.Roots[0].State != ScanStatePartial || !out2.res.Roots[0].Reached {
			t.Fatalf("root1 mid-enumeration = %+v, want partial", out2.res.Roots[0])
		}
		if out2.res.Roots[1].State != ScanStateReady || !out2.res.Roots[1].Reached {
			t.Fatalf("root2 after partial = %+v, want ready", out2.res.Roots[1])
		}
		assertRootScanState(t, store.db.SQL(), wslRoot1.Key, "partial")
		assertRootScanState(t, store.db.SQL(), wslRoot2.Key, "ready")

		// Only disappeared a/README.md in end-completed scope "a" is deleted; a/docs/a.md and incomplete b/projB/* remain.
		assertDBCount(t, store.db.SQL(), "documents", 4)
		assertDBCount(t, store.db.SQL(), "tasks", 4)
		assertRowPresence(t, store.db.SQL(), "documents", "relative_path = 'README.md' AND body LIKE '%TokenRoot1A%'", 0)
		assertRowPresence(t, store.db.SQL(), "tasks", "label = 'Task1A'", 0)
		assertFTSMatches(t, store.db.SQL(), "TokenRoot1A", 0)

		assertFTSMatches(t, store.db.SQL(), "TokenDocA", 1)
		assertRowPresence(t, store.db.SQL(), "tasks", "label = 'TaskDocA'", 1)
		assertFTSMatches(t, store.db.SQL(), "TokenRoot1B", 1)
		assertRowPresence(t, store.db.SQL(), "tasks", "label = 'Task1B'", 1)
		assertFTSMatches(t, store.db.SQL(), "TokenDocB", 1)
		assertRowPresence(t, store.db.SQL(), "tasks", "label = 'TaskDocB'", 1)

		assertFTSMatches(t, store.db.SQL(), "TokenRoot2AfterPartial", 1)
		assertRowPresence(t, store.db.SQL(), "tasks", "label = 'Task2CAfterPartial'", 1)
	})

	t.Run("coalescing config reload and parent context cancel", func(t *testing.T) {
		ctx := context.Background()
		root1Dir := t.TempDir()
		root2Dir := t.TempDir()
		writeTestFile(t, root1Dir, ".reifu.jsonc", `{"project":{"name":"r1"}}`)
		writeTestFile(t, root1Dir, "README.md", "# R1\n\nRootOneToken\n\n- [ ] TaskR1\n")
		writeTestFile(t, root2Dir, ".reifu.jsonc", `{"project":{"name":"r2"}}`)
		writeTestFile(t, root2Dir, "README.md", "# R2\n\nRootTwoToken\n\n- [ ] TaskR2\n")

		cfgPath := filepath.Join(t.TempDir(), "config.jsonc")
		writeConfigFile(t, cfgPath, []string{root1Dir, root2Dir})
		store := openTestIndexStore(t)
		svc := NewService(Config{}, nil)

		// 1. Coalescing: concurrent startup + manual scan share one loader & root scan.
		var loaderCalls atomic.Int32
		var openCalls atomic.Int32
		firstEntered := make(chan struct{})
		releaseFirst := make(chan struct{})
		var enterOnce sync.Once
		baseOpener := NewFSRootOpener(FSRootOpenerOptions{})

		coalesceOpener := RootOpenerFunc(func(ctx context.Context, r Root) (RootSession, error) {
			openCalls.Add(1)
			enterOnce.Do(func() {
				close(firstEntered)
				<-releaseFirst
			})
			return baseOpener.OpenRoot(ctx, r)
		})

		loader := func() (Config, error) {
			loaderCalls.Add(1)
			return Load(cfgPath)
		}

		type scanOutcome struct {
			res ScanResult
			err error
		}
		ch1 := make(chan scanOutcome, 1)
		ch2 := make(chan scanOutcome, 1)

		go func() {
			r, err := svc.RunScan(ctx, RunOptions{
				ConfigLoader: loader,
				Opener:       coalesceOpener,
				Store:        store,
			})
			ch1 <- scanOutcome{res: r, err: err}
		}()

		<-firstEntered
		svc.runMu.Lock()
		active := svc.activeRun
		svc.runMu.Unlock()
		if active == nil {
			t.Fatalf("expected activeRun to be set while first scan is in progress")
		}

		go func() {
			r, err := svc.RunScan(ctx, RunOptions{
				ConfigLoader: loader,
				Opener:       coalesceOpener,
				Store:        store,
			})
			ch2 <- scanOutcome{res: r, err: err}
		}()

		select {
		case <-active.joined:
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for second scan to join activeRun")
		}
		close(releaseFirst)

		o1 := <-ch1
		o2 := <-ch2
		if o1.err != nil || o2.err != nil {
			t.Fatalf("coalesced errors: o1=%v o2=%v", o1.err, o2.err)
		}
		if o1.res.Joined {
			t.Fatalf("primary scan unexpectedly marked Joined=true")
		}
		if !o2.res.Joined {
			t.Fatalf("concurrent scan did not coalesce (Joined=false)")
		}
		if loaderCalls.Load() != 1 || openCalls.Load() != 2 {
			t.Fatalf("loaderCalls=%d (want 1) openCalls=%d (want 2)", loaderCalls.Load(), openCalls.Load())
		}
		assertDBCount(t, store.db.SQL(), "documents", 2)

		// 2. Invalid reloaded config disables scan/edit and preserves DB; valid reload removes unregistered root.
		if err := os.WriteFile(cfgPath, []byte(`{invalid jsonc`), 0o600); err != nil {
			t.Fatalf("write invalid config: %v", err)
		}
		_, err := svc.RunScan(ctx, RunOptions{
			ConfigLoader: NewFileConfigLoader(cfgPath),
			Opener:       baseOpener,
			Store:        store,
		})
		if err == nil {
			t.Fatalf("expected error on invalid config reload")
		}
		if svc.ScanAllowed() || svc.EditAllowed() {
			t.Fatalf("expected scan/edit disabled after invalid config")
		}
		assertDBCount(t, store.db.SQL(), "documents", 2)
		assertFTSMatches(t, store.db.SQL(), "RootTwoToken", 1)

		writeConfigFile(t, cfgPath, []string{root1Dir})
		reloadRes, err := svc.RunScan(ctx, RunOptions{
			ConfigLoader: NewFileConfigLoader(cfgPath),
			Opener:       baseOpener,
			Store:        store,
		})
		if err != nil {
			t.Fatalf("valid reload RunScan: %v", err)
		}
		if !reloadRes.ConfigReloaded || reloadRes.DeletedRoots != 1 {
			t.Fatalf("reloadRes = %+v, want ConfigReloaded=true DeletedRoots=1", reloadRes)
		}
		if !svc.ScanAllowed() || !svc.EditAllowed() {
			t.Fatalf("expected scan/edit re-enabled after valid config reload")
		}
		assertDBCount(t, store.db.SQL(), "documents", 1)
		assertFTSMatches(t, store.db.SQL(), "RootOneToken", 1)
		assertFTSMatches(t, store.db.SQL(), "RootTwoToken", 0)

		// 3. Parent context cancellation aborts UNC worker child and stops before second root.
		wsl1 := `\\wsl.localhost\Ubuntu\home\dev\cancel1`
		wsl2 := `\\wsl.localhost\Ubuntu\home\dev\cancel2`
		clock := newSharedFakeClock(time.Date(2026, 12, 13, 14, 0, 0, 0, time.UTC))
		listEntered := make(chan struct{})
		cancelRunner := newFakeUNCRunner(
			clock,
			fakeWorkerSpec{
				handler: &stubUNCHandler{
					listFn: func(ctx context.Context, _ string, _ func(uncworker.ListEntry) error) error {
						close(listEntered)
						<-ctx.Done()
						return ctx.Err()
					},
				},
			},
			fakeWorkerSpec{
				handler: newSeedRoot2Handler("ShouldNotRun", "NeverTask", false),
			},
		)

		cancelSvc := NewService(NewConfigNoErr(t, []string{wsl1, wsl2}), nil)
		cancelStore := openTestIndexStore(t)
		parentCtx, parentCancel := context.WithCancel(context.Background())

		cancelDone := make(chan error, 1)
		go func() {
			_, err := cancelSvc.RunScan(parentCtx, RunOptions{
				Opener: NewFSRootOpener(FSRootOpenerOptions{
					WorkerOptions: uncworker.ClientOptions{
						Runner:      cancelRunner,
						Clock:       workerClock{clock},
						ReapTimeout: 3 * time.Second,
					},
				}),
				Store:    cancelStore,
				Discover: DiscoverOptions{Clock: scanClock{clock}, RootTimeout: 30 * time.Second},
				Sync:     SyncOptions{Clock: scanClock{clock}},
			})
			cancelDone <- err
		}()

		<-listEntered
		parentCancel()

		cancelErr := <-cancelDone
		if !errors.Is(cancelErr, context.Canceled) {
			t.Fatalf("parent cancel RunScan err = %v, want context.Canceled", cancelErr)
		}
		if cancelRunner.StartedCount() != 1 {
			t.Fatalf("started %d UNC workers, want 1 (second root must not start)", cancelRunner.StartedCount())
		}
		proc := cancelRunner.Started(0)
		select {
		case <-proc.workerDone:
		case <-time.After(2 * time.Second):
			t.Fatalf("UNC worker did not stop on parent cancel")
		}
		assertDBCount(t, cancelStore.db.SQL(), "roots", 0)
		assertDBCount(t, cancelStore.db.SQL(), "documents", 0)
	})

	t.Run("root timeout during git extraction marks partial and preserves previous git metadata", func(t *testing.T) {
		ctx := context.Background()
		rootDir := t.TempDir()
		projDir := filepath.Join(rootDir, "projA")
		writeTestFile(t, projDir, ".reifu.jsonc", `{"project":{"name":"projA"}}`)
		writeTestFile(t, projDir, "README.md", "# A\n\nGitTimeoutToken\n")
		initFakeGitDir(t, projDir, "main", "1111111111111111111111111111111111111111\n", "log0\n")

		store := openTestIndexStore(t)
		root := mustParseTestRoot(t, rootDir)
		projID := ProjectID(EnvironmentWindows, projectPathKey(t, root, "projA"))

		gitRunner := newScriptedGitRunner()
		gitRunner.SetRepo(projDir, "main", "2026-12-13T01:00:00Z", "commit 1")
		extractor := NewLocalGitExtractor(LocalGitExtractorOptions{
			Runner:         gitRunner,
			GitExeResolver: func() (string, error) { return `C:\Program Files\Git\cmd\git.exe`, nil },
		})

		clock := newSharedFakeClock(time.Date(2026, 12, 13, 15, 0, 0, 0, time.UTC))
		svc := NewService(NewConfigNoErr(t, []string{rootDir}), nil)
		baseOpts := RunOptions{
			Opener:   NewFSRootOpener(FSRootOpenerOptions{}),
			Store:    store,
			Discover: DiscoverOptions{Clock: scanClock{clock}, RootTimeout: 30 * time.Second},
			Sync:     SyncOptions{Clock: scanClock{clock}, GitExtractor: extractor},
		}

		seedRes, err := svc.RunScan(ctx, baseOpts)
		if err != nil {
			t.Fatalf("initial RunScan: %v", err)
		}
		if len(seedRes.Roots) != 1 || seedRes.Roots[0].State != ScanStateReady {
			t.Fatalf("seedRes.Roots = %+v", seedRes.Roots)
		}
		assertProjectGitRow(t, store.db.SQL(), projID, "commit 1", true, "")

		// Trigger ref update and block inside git extraction until RootScanTimeout cancels ctx.
		updateFakeGitRef(t, projDir, "main", "2222222222222222222222222222222222222222\n", "log1\n")
		gitEntered := make(chan struct{})
		var enterOnce sync.Once
		gitRunner.SetCtxHook(projDir, func(runCtx context.Context) *GitCommandResult {
			enterOnce.Do(func() { close(gitEntered) })
			<-runCtx.Done()
			return &GitCommandResult{ExitCode: -1, TimedOut: true, Err: runCtx.Err()}
		})

		scanDone := make(chan struct {
			res ScanResult
			err error
		}, 1)
		go func() {
			r, err := svc.RunScan(ctx, baseOpts)
			scanDone <- struct {
				res ScanResult
				err error
			}{res: r, err: err}
		}()

		<-gitEntered
		clock.WaitForTimer(t, 30*time.Second)
		clock.Advance(30 * time.Second)

		out := <-scanDone
		if out.err != nil {
			t.Fatalf("timeout during git extraction RunScan: %v", out.err)
		}
		if len(out.res.Roots) != 1 {
			t.Fatalf("out.res.Roots len = %d, want 1", len(out.res.Roots))
		}
		if out.res.Roots[0].State != ScanStatePartial || !out.res.Roots[0].Reached {
			t.Fatalf("root state = %+v, want partial and reached", out.res.Roots[0])
		}
		hasTimeoutFailure := false
		for _, f := range out.res.Roots[0].Failures {
			if f.Kind == FailureTimeout {
				hasTimeoutFailure = true
				break
			}
		}
		if !hasTimeoutFailure {
			t.Fatalf("expected FailureTimeout in root failures, got %+v", out.res.Roots[0].Failures)
		}
		assertRootScanState(t, store.db.SQL(), root.Key, "partial")
		assertProjectGitRow(t, store.db.SQL(), projID, "commit 1", true, "")

		// Next scan succeeds and updates git metadata to commit 2.
		gitRunner.SetCtxHook(projDir, nil)
		gitRunner.SetRepo(projDir, "main", "2026-12-13T02:00:00Z", "commit 2")
		recRes, err := svc.RunScan(ctx, baseOpts)
		if err != nil {
			t.Fatalf("recovery RunScan: %v", err)
		}
		if len(recRes.Roots) != 1 || recRes.Roots[0].State != ScanStateReady {
			t.Fatalf("recRes.Roots = %+v, want ready", recRes.Roots)
		}
		assertRootScanState(t, store.db.SQL(), root.Key, "ready")
		assertProjectGitRow(t, store.db.SQL(), projID, "commit 2", true, "")
	})
}

type RootOpenerFunc func(ctx context.Context, root Root) (RootSession, error)

func (f RootOpenerFunc) OpenRoot(ctx context.Context, root Root) (RootSession, error) {
	return f(ctx, root)
}

func NewConfigNoErr(t *testing.T, rawRoots []string) Config {
	t.Helper()
	cfg, err := NewConfig(ConfigVersion, rawRoots, parseRoot)
	if err != nil {
		t.Fatalf("NewConfig(%v): %v", rawRoots, err)
	}
	return cfg
}

func writeConfigFile(t *testing.T, path string, roots []string) {
	t.Helper()
	quoted := make([]string, len(roots))
	for i, r := range roots {
		quoted[i] = `"` + strings.ReplaceAll(r, `\`, `\\`) + `"`
	}
	content := fmt.Sprintf("{\"version\":1,\"roots\":[%s]}\n", strings.Join(quoted, ","))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("WriteFile(%q): %v", path, err)
	}
}

func projectPathKey(t *testing.T, root Root, rel string) string {
	t.Helper()
	_, key := ProjectPathAndKey(root, rel)
	return key
}

func initFakeGitDir(t *testing.T, projDir, branch, refContent, logContent string) {
	t.Helper()
	gitDir := filepath.Join(projDir, ".git")
	writeTestFile(t, gitDir, "HEAD", fmt.Sprintf("ref: refs/heads/%s\n", branch))
	writeTestFile(t, gitDir, "config", "[core]\n\trepositoryformatversion = 0\n")
	writeTestFile(t, gitDir, filepath.Join("refs", "heads", branch), refContent)
	writeTestFile(t, gitDir, filepath.Join("logs", "HEAD"), logContent)
}

func updateFakeGitRef(t *testing.T, projDir, branch, refContent, logContent string) {
	t.Helper()
	gitDir := filepath.Join(projDir, ".git")
	mtime := time.Now().Add(time.Second)
	writeTestFileWithMtime(t, filepath.Join(gitDir, "refs", "heads", branch), refContent, mtime)
	writeTestFileWithMtime(t, filepath.Join(gitDir, "logs", "HEAD"), logContent, mtime)
}

func assertRootScanState(t *testing.T, sqlDB *sql.DB, rootKey, wantState string) {
	t.Helper()
	var got string
	if err := sqlDB.QueryRow(`SELECT scan_state FROM roots WHERE path_key = ?`, rootKey).Scan(&got); err != nil {
		t.Fatalf("query root scan_state(%q): %v", rootKey, err)
	}
	if got != wantState {
		t.Fatalf("roots.scan_state(%q) = %q, want %q", rootKey, got, wantState)
	}
}

func assertProjectGitRow(t *testing.T, sqlDB *sql.DB, projectID, wantMsg string, wantNonNullStamp bool, wantMissingReason string) {
	t.Helper()
	var (
		msg           sql.NullString
		missingReason sql.NullString
		stamp         sql.NullString
	)
	if err := sqlDB.QueryRow(
		`SELECT last_commit_msg, git_missing_reason, git_stamp FROM worktrees WHERE project_id = ? AND is_representative = 1`,
		projectID,
	).Scan(&msg, &missingReason, &stamp); err != nil {
		t.Fatalf("query project git(%q): %v", projectID, err)
	}
	if wantMsg != "" && (!msg.Valid || msg.String != wantMsg) {
		t.Fatalf("project %q last_commit_msg = %+v, want %q", projectID, msg, wantMsg)
	}
	if stamp.Valid != wantNonNullStamp {
		t.Fatalf("project %q git_stamp valid = %v, want %v (value=%q)", projectID, stamp.Valid, wantNonNullStamp, stamp.String)
	}
	if wantMissingReason == "" && missingReason.Valid {
		t.Fatalf("project %q git_missing_reason = %q, want NULL", projectID, missingReason.String)
	}
	if wantMissingReason != "" && (!missingReason.Valid || missingReason.String != wantMissingReason) {
		t.Fatalf("project %q git_missing_reason = %+v, want %q", projectID, missingReason, wantMissingReason)
	}
}

type scriptedGitRepo struct {
	branch   string
	commitAt string
	subject  string
	failure  *GitCommandResult
	hook     func()
	ctxHook  func(context.Context) *GitCommandResult
}

type scriptedGitRunner struct {
	mu    sync.Mutex
	repos map[string]*scriptedGitRepo
	calls map[string]int
	total int
}

func newScriptedGitRunner() *scriptedGitRunner {
	return &scriptedGitRunner{
		repos: make(map[string]*scriptedGitRepo),
		calls: make(map[string]int),
	}
}

func (r *scriptedGitRunner) SetRepo(dir, branch, commitAt, subject string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	key := strings.ToLower(filepath.Clean(dir))
	entry := r.repos[key]
	if entry == nil {
		entry = &scriptedGitRepo{}
		r.repos[key] = entry
	}
	entry.branch = branch
	entry.commitAt = commitAt
	entry.subject = subject
}

func (r *scriptedGitRunner) SetFailure(dir string, res GitCommandResult) {
	r.mu.Lock()
	defer r.mu.Unlock()
	key := strings.ToLower(filepath.Clean(dir))
	entry := r.repos[key]
	if entry == nil {
		entry = &scriptedGitRepo{}
		r.repos[key] = entry
	}
	if res.Err == nil && !res.TimedOut && res.ExitCode == 0 {
		entry.failure = nil
		return
	}
	copyRes := res
	entry.failure = &copyRes
}

func (r *scriptedGitRunner) SetHook(dir string, hook func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	key := strings.ToLower(filepath.Clean(dir))
	entry := r.repos[key]
	if entry == nil {
		entry = &scriptedGitRepo{}
		r.repos[key] = entry
	}
	entry.hook = hook
}

func (r *scriptedGitRunner) SetCtxHook(dir string, hook func(context.Context) *GitCommandResult) {
	r.mu.Lock()
	defer r.mu.Unlock()
	key := strings.ToLower(filepath.Clean(dir))
	entry := r.repos[key]
	if entry == nil {
		entry = &scriptedGitRepo{}
		r.repos[key] = entry
	}
	entry.ctxHook = hook
}

func (r *scriptedGitRunner) Calls(dir string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls[strings.ToLower(filepath.Clean(dir))]
}

func (r *scriptedGitRunner) TotalCalls() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.total
}

func (r *scriptedGitRunner) Run(ctx context.Context, spec GitCommandSpec) GitCommandResult {
	r.mu.Lock()
	key := strings.ToLower(filepath.Clean(spec.Dir))
	r.calls[key]++
	r.total++
	entry := r.repos[key]
	var (
		branch   string
		commitAt string
		subject  string
		failure  *GitCommandResult
		hook     func()
		ctxHook  func(context.Context) *GitCommandResult
	)
	if entry != nil {
		branch = entry.branch
		commitAt = entry.commitAt
		subject = entry.subject
		failure = entry.failure
		hook = entry.hook
		ctxHook = entry.ctxHook
	}
	r.mu.Unlock()

	if hook != nil {
		hook()
	}
	if ctxHook != nil {
		if res := ctxHook(ctx); res != nil {
			return *res
		}
	}
	if failure != nil {
		return *failure
	}
	for _, arg := range spec.Args {
		if arg == "symbolic-ref" {
			return GitCommandResult{Stdout: []byte(branch + "\n"), ExitCode: 0}
		}
		if arg == "log" {
			return GitCommandResult{Stdout: []byte(commitAt + "\x00" + subject + "\n"), ExitCode: 0}
		}
	}
	return GitCommandResult{ExitCode: 1}
}

type fakeWorkerSpec struct {
	handler uncworker.Handler
}

type fakeUNCRunner struct {
	mu      sync.Mutex
	nextPID int
	clock   *sharedFakeClock
	queue   []fakeWorkerSpec
	started []*memProcess
}

func newFakeUNCRunner(clock *sharedFakeClock, specs ...fakeWorkerSpec) *fakeUNCRunner {
	return &fakeUNCRunner{
		nextPID: 5000,
		clock:   clock,
		queue:   specs,
	}
}

func (r *fakeUNCRunner) Start(string, []string) (uncworker.Process, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.queue) == 0 {
		return nil, errors.New("no fake UNC worker configured")
	}
	spec := r.queue[0]
	r.queue = r.queue[1:]
	r.nextPID++
	proc := newMemProcess(memProcessConfig{pid: r.nextPID, handler: spec.handler}, r.clock.Now())
	r.started = append(r.started, proc)
	return proc, nil
}

func (r *fakeUNCRunner) StartedCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.started)
}

func (r *fakeUNCRunner) Started(i int) *memProcess {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.started[i]
}

type stubUNCHandler struct {
	initFn    func(ctx context.Context, root pathguard.Path) (uncworker.InitResult, error)
	listFn    func(ctx context.Context, relPath string, emit func(uncworker.ListEntry) error) error
	statFn    func(ctx context.Context, relPath string) (uncworker.StatResult, error)
	readFn    func(ctx context.Context, relPath string, maxBytes int64) (uncworker.ReadResult, error)
	replaceFn func(ctx context.Context, req uncworker.ReplaceRequest) (uncworker.ReplaceResult, error)
}

func (h *stubUNCHandler) Init(ctx context.Context, root pathguard.Path) (uncworker.InitResult, error) {
	if h.initFn != nil {
		return h.initFn(ctx, root)
	}
	return uncworker.InitResult{Root: root.Path, ResolvedRoot: root.Path}, nil
}

func (h *stubUNCHandler) List(ctx context.Context, relPath string, emit func(uncworker.ListEntry) error) error {
	if h.listFn != nil {
		return h.listFn(ctx, relPath, emit)
	}
	return nil
}

func (h *stubUNCHandler) Stat(ctx context.Context, relPath string) (uncworker.StatResult, error) {
	if h.statFn != nil {
		return h.statFn(ctx, relPath)
	}
	return uncworker.StatResult{RelPath: relPath}, nil
}

func (h *stubUNCHandler) Read(ctx context.Context, relPath string, maxBytes int64) (uncworker.ReadResult, error) {
	if h.readFn != nil {
		return h.readFn(ctx, relPath, maxBytes)
	}
	return uncworker.ReadResult{RelPath: relPath}, nil
}

func (h *stubUNCHandler) Replace(ctx context.Context, req uncworker.ReplaceRequest) (uncworker.ReplaceResult, error) {
	if h.replaceFn != nil {
		return h.replaceFn(ctx, req)
	}
	return uncworker.ReplaceResult{RelPath: req.RelPath}, nil
}

func newSeedRoot1Handler() uncworker.Handler {
	files := map[string]string{
		"a/.reifu.jsonc":       `{"project":{"name":"projA"}}`,
		"a/README.md":          "# A\n\nTokenRoot1A\n\n- [ ] Task1A\n",
		"a/docs/a.md":          "# DocA\n\nTokenDocA\n\n- [ ] TaskDocA\n",
		"b/projB/.reifu.jsonc": `{"project":{"name":"projB"}}`,
		"b/projB/README.md":    "# B\n\nTokenRoot1B\n\n- [ ] Task1B\n",
		"b/projB/docs/b.md":    "# DocB\n\nTokenDocB\n\n- [ ] TaskDocB\n",
	}
	dirs := map[string][]uncworker.ListEntry{
		"": {
			{Name: "a", RelPath: "a", IsDir: true},
			{Name: "b", RelPath: "b", IsDir: true},
		},
		"a": {
			{Name: ".reifu.jsonc", RelPath: "a/.reifu.jsonc", Size: int64(len(files["a/.reifu.jsonc"])), MtimeNS: 100},
			{Name: "README.md", RelPath: "a/README.md", Size: int64(len(files["a/README.md"])), MtimeNS: 100},
			{Name: "docs", RelPath: "a/docs", IsDir: true},
		},
		"a/docs": {
			{Name: "a.md", RelPath: "a/docs/a.md", Size: int64(len(files["a/docs/a.md"])), MtimeNS: 100},
		},
		"b": {
			{Name: "projB", RelPath: "b/projB", IsDir: true},
		},
		"b/projB": {
			{Name: ".reifu.jsonc", RelPath: "b/projB/.reifu.jsonc", Size: int64(len(files["b/projB/.reifu.jsonc"])), MtimeNS: 100},
			{Name: "README.md", RelPath: "b/projB/README.md", Size: int64(len(files["b/projB/README.md"])), MtimeNS: 100},
			{Name: "docs", RelPath: "b/projB/docs", IsDir: true},
		},
		"b/projB/docs": {
			{Name: "b.md", RelPath: "b/projB/docs/b.md", Size: int64(len(files["b/projB/docs/b.md"])), MtimeNS: 100},
		},
	}
	return newMapUNCHandler(dirs, files)
}

func newMidEnumerationTimeoutHandler(projBEntered chan struct{}) uncworker.Handler {
	files := map[string]string{
		"a/.reifu.jsonc": `{"project":{"name":"projA"}}`,
		"a/docs/a.md":    "# DocA\n\nTokenDocA\n\n- [ ] TaskDocA\n",
	}
	dirs := map[string][]uncworker.ListEntry{
		"": {
			{Name: "a", RelPath: "a", IsDir: true},
			{Name: "b", RelPath: "b", IsDir: true},
		},
		// a/README.md removed in this completed scope, while a/docs/a.md stays.
		"a": {
			{Name: ".reifu.jsonc", RelPath: "a/.reifu.jsonc", Size: int64(len(files["a/.reifu.jsonc"])), MtimeNS: 100},
			{Name: "docs", RelPath: "a/docs", IsDir: true},
		},
		"a/docs": {
			{Name: "a.md", RelPath: "a/docs/a.md", Size: int64(len(files["a/docs/a.md"])), MtimeNS: 100},
		},
		"b": {
			{Name: "projB", RelPath: "b/projB", IsDir: true},
		},
	}
	base := newMapUNCHandler(dirs, files)
	var enterOnce sync.Once
	return &stubUNCHandler{
		initFn: base.Init,
		readFn: base.Read,
		listFn: func(ctx context.Context, relPath string, emit func(uncworker.ListEntry) error) error {
			if relPath == "b/projB" {
				enterOnce.Do(func() { close(projBEntered) })
				<-ctx.Done()
				return ctx.Err()
			}
			return base.List(ctx, relPath, emit)
		},
	}
}

func newSeedRoot2Handler(token, taskLabel string, done bool) uncworker.Handler {
	mark := " "
	if done {
		mark = "x"
	}
	readme := fmt.Sprintf("# C\n\n%s\n\n- [%s] %s\n", token, mark, taskLabel)
	files := map[string]string{
		"projC/.reifu.jsonc": `{"project":{"name":"projC"}}`,
		"projC/README.md":    readme,
	}
	var mtime int64 = 100
	if token != "TokenRoot2Seed" {
		mtime = 200
	}
	dirs := map[string][]uncworker.ListEntry{
		"": {
			{Name: "projC", RelPath: "projC", IsDir: true},
		},
		"projC": {
			{Name: ".reifu.jsonc", RelPath: "projC/.reifu.jsonc", Size: int64(len(files["projC/.reifu.jsonc"])), MtimeNS: mtime},
			{Name: "README.md", RelPath: "projC/README.md", Size: int64(len(readme)), MtimeNS: mtime},
		},
	}
	return newMapUNCHandler(dirs, files)
}

func newMapUNCHandler(dirs map[string][]uncworker.ListEntry, files map[string]string) *stubUNCHandler {
	return &stubUNCHandler{
		listFn: func(_ context.Context, relPath string, emit func(uncworker.ListEntry) error) error {
			for _, entry := range dirs[relPath] {
				if err := emit(entry); err != nil {
					return err
				}
			}
			return nil
		},
		readFn: func(_ context.Context, relPath string, maxBytes int64) (uncworker.ReadResult, error) {
			content, ok := files[relPath]
			if !ok {
				return uncworker.ReadResult{}, &uncworker.ProtocolError{
					Code:    uncworker.ErrCodeNotFound,
					Message: "not found",
				}
			}
			raw := []byte(content)
			if maxBytes > 0 && int64(len(raw)) > maxBytes {
				return uncworker.ReadResult{}, &uncworker.ProtocolError{
					Code:    uncworker.ErrCodeTooLarge,
					Message: "too large",
				}
			}
			return uncworker.ReadResult{
				RelPath:       relPath,
				ContentBase64: base64.StdEncoding.EncodeToString(raw),
				Size:          int64(len(raw)),
				MtimeNS:       100,
			}, nil
		},
	}
}
