package uncworker

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"tenkyu/internal/shared/pathguard"
)

type stubHandler struct {
	initFn    func(ctx context.Context, root pathguard.Path) (InitResult, error)
	listFn    func(ctx context.Context, relPath string, emit func(ListEntry) error) error
	statFn    func(ctx context.Context, relPath string) (StatResult, error)
	readFn    func(ctx context.Context, relPath string, maxBytes int64) (ReadResult, error)
	replaceFn func(ctx context.Context, req ReplaceRequest) (ReplaceResult, error)
}

func (h *stubHandler) Init(ctx context.Context, root pathguard.Path) (InitResult, error) {
	if h.initFn != nil {
		return h.initFn(ctx, root)
	}
	return InitResult{Root: root.Path, ResolvedRoot: root.Path}, nil
}

func (h *stubHandler) List(ctx context.Context, relPath string, emit func(ListEntry) error) error {
	if h.listFn != nil {
		return h.listFn(ctx, relPath, emit)
	}
	return nil
}

func (h *stubHandler) Stat(ctx context.Context, relPath string) (StatResult, error) {
	if h.statFn != nil {
		return h.statFn(ctx, relPath)
	}
	return StatResult{RelPath: relPath}, nil
}

func (h *stubHandler) Read(ctx context.Context, relPath string, maxBytes int64) (ReadResult, error) {
	if h.readFn != nil {
		return h.readFn(ctx, relPath, maxBytes)
	}
	return ReadResult{RelPath: relPath}, nil
}

func (h *stubHandler) Replace(ctx context.Context, req ReplaceRequest) (ReplaceResult, error) {
	if h.replaceFn != nil {
		return h.replaceFn(ctx, req)
	}
	return ReplaceResult{RelPath: req.RelPath}, nil
}

type mockReceiver struct {
	mu      sync.Mutex
	entries map[string][]ListEntry
}

func newMockReceiver() *mockReceiver {
	return &mockReceiver{entries: make(map[string][]ListEntry)}
}

func (r *mockReceiver) Add(rootKey string, entry ListEntry) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.entries[rootKey] = append(r.entries[rootKey], entry)
}

func (r *mockReceiver) Snapshot(rootKey string) []ListEntry {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]ListEntry, len(r.entries[rootKey]))
	copy(out, r.entries[rootKey])
	return out
}

func mustParseTestRoot(t *testing.T, raw string) pathguard.Path {
	t.Helper()
	p, err := pathguard.ParsePath(raw)
	if err != nil {
		t.Fatalf("ParsePath(%q): %v", raw, err)
	}
	return p
}

func TestTSYNC04_RootTimeoutPartialAndNextRoot(t *testing.T) {
	clock := newFakeClock(time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC))
	root1 := mustParseTestRoot(t, `\\wsl.localhost\Ubuntu\home\dev\root1`)
	root2 := mustParseTestRoot(t, `\\wsl.localhost\Ubuntu\home\dev\root2`)

	receiver := newMockReceiver()
	firstEntryArrived := make(chan struct{})
	var entryOnce sync.Once
	blockRoot1 := make(chan struct{})

	runner := newFakeRunner(
		clock,
		fakeProcessConfig{
			handler: &stubHandler{
				listFn: func(ctx context.Context, _ string, emit func(ListEntry) error) error {
					if err := emit(ListEntry{Name: "CORE.md", RelPath: "CORE.md", Size: 128}); err != nil {
						return err
					}
					select {
					case <-ctx.Done():
						return ctx.Err()
					case <-blockRoot1:
						return nil
					}
				},
			},
		},
		fakeProcessConfig{
			handler: &stubHandler{
				listFn: func(_ context.Context, _ string, emit func(ListEntry) error) error {
					return emit(ListEntry{Name: "README.md", RelPath: "README.md", Size: 64})
				},
			},
		},
	)

	resultsCh := make(chan []RootResult, 1)
	go func() {
		results := RunRoots(context.Background(), []pathguard.Path{root1, root2}, ScanOptions{
			ClientOptions: ClientOptions{
				Runner: runner,
				Clock:  clock,
			},
			RootTimeout: DefaultRootScanTimeout,
		}, func(ctx context.Context, client *Client) error {
			return client.List(ctx, "", func(entry ListEntry) error {
				receiver.Add(client.proc.StartedAt().String()+":"+entry.RelPath, entry)
				receiver.Add("all", entry)
				if entry.RelPath == "CORE.md" {
					entryOnce.Do(func() { close(firstEntryArrived) })
				}
				return nil
			})
		})
		resultsCh <- results
	}()

	clock.WaitForTimer(t, DefaultRootScanTimeout)
	<-firstEntryArrived

	// Advance fake clock to trigger Root 1's 30s timeout while FS is blocked.
	clock.Advance(DefaultRootScanTimeout)

	results := <-resultsCh
	close(blockRoot1)

	if len(results) != 2 {
		t.Fatalf("got %d results, want 2", len(results))
	}
	if results[0].State != ScanStatePartial {
		t.Fatalf("root1 state = %q, want %q (err=%v)", results[0].State, ScanStatePartial, results[0].Err)
	}
	if results[1].State != ScanStateReady {
		t.Fatalf("root2 state = %q, want %q (err=%v)", results[1].State, ScanStateReady, results[1].Err)
	}
	if !runner.started[0].terminated.Load() || !runner.started[0].jobClosed.Load() {
		t.Fatalf("root1 worker was not terminated and reaped")
	}

	gotEntries := receiver.Snapshot("all")
	if len(gotEntries) != 2 || gotEntries[0].RelPath != "CORE.md" || gotEntries[1].RelPath != "README.md" {
		t.Fatalf("unexpected retained entries: %+v", gotEntries)
	}
}

func TestTSYNC04_RootTimeoutBeforeInitIsOffline(t *testing.T) {
	clock := newFakeClock(time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC))
	root1 := mustParseTestRoot(t, `\\wsl.localhost\Ubuntu\home\dev\offline`)
	root2 := mustParseTestRoot(t, `\\wsl.localhost\Ubuntu\home\dev\online`)

	initEntered := make(chan struct{})
	runner := newFakeRunner(
		clock,
		fakeProcessConfig{
			handler: &stubHandler{
				initFn: func(ctx context.Context, _ pathguard.Path) (InitResult, error) {
					close(initEntered)
					<-ctx.Done()
					return InitResult{}, ctx.Err()
				},
			},
		},
		fakeProcessConfig{
			handler: &stubHandler{},
		},
	)

	resultsCh := make(chan []RootResult, 1)
	go func() {
		resultsCh <- RunRoots(context.Background(), []pathguard.Path{root1, root2}, ScanOptions{
			ClientOptions: ClientOptions{Runner: runner, Clock: clock},
			RootTimeout:   DefaultRootScanTimeout,
		}, func(context.Context, *Client) error {
			return nil
		})
	}()

	clock.WaitForTimer(t, DefaultRootScanTimeout)
	<-initEntered
	clock.Advance(DefaultRootScanTimeout)

	results := <-resultsCh
	if len(results) != 2 {
		t.Fatalf("got %d results, want 2", len(results))
	}
	if results[0].State != ScanStateOffline {
		t.Fatalf("root1 state = %q, want %q", results[0].State, ScanStateOffline)
	}
	if results[1].State != ScanStateReady {
		t.Fatalf("root2 state = %q, want %q", results[1].State, ScanStateReady)
	}
}

func TestTSYNC04_ParentCancelStopsAllRoots(t *testing.T) {
	clock := newFakeClock(time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC))
	root1 := mustParseTestRoot(t, `\\wsl.localhost\Ubuntu\home\dev\root1`)
	root2 := mustParseTestRoot(t, `\\wsl.localhost\Ubuntu\home\dev\root2`)

	parentCtx, parentCancel := context.WithCancel(context.Background())
	listEntered := make(chan struct{})

	runner := newFakeRunner(
		clock,
		fakeProcessConfig{
			handler: &stubHandler{
				listFn: func(ctx context.Context, _ string, _ func(ListEntry) error) error {
					close(listEntered)
					<-ctx.Done()
					return ctx.Err()
				},
			},
		},
		fakeProcessConfig{handler: &stubHandler{}},
	)

	resultsCh := make(chan []RootResult, 1)
	go func() {
		resultsCh <- RunRoots(parentCtx, []pathguard.Path{root1, root2}, ScanOptions{
			ClientOptions: ClientOptions{Runner: runner, Clock: clock},
		}, func(ctx context.Context, client *Client) error {
			return client.List(ctx, "", nil)
		})
	}()

	<-listEntered
	parentCancel()

	results := <-resultsCh
	if len(results) != 1 {
		t.Fatalf("expected scan to stop after parent cancel, got %d results", len(results))
	}
	if len(runner.started) != 1 {
		t.Fatalf("expected root2 worker not to start, started %d", len(runner.started))
	}
	if !runner.started[0].terminated.Load() || !runner.started[0].jobClosed.Load() {
		t.Fatalf("expected root1 worker to be terminated and closed")
	}
}

func TestTSYNC04_CancelDuringAwaitDiscardsDelayedResponseAfterWait(t *testing.T) {
	clock := newFakeClock(time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC))
	root := mustParseTestRoot(t, `\\wsl.localhost\Ubuntu\home\dev\root1`)

	receiver := newMockReceiver()
	readEntered := make(chan struct{})
	runner := newFakeRunner(clock, fakeProcessConfig{
		handler: &stubHandler{
			listFn: func(ctx context.Context, _ string, _ func(ListEntry) error) error {
				close(readEntered)
				<-ctx.Done()
				return ctx.Err()
			},
		},
	})

	ctx, cancel := context.WithCancel(context.Background())
	client, err := StartClient(context.Background(), root, ClientOptions{
		Runner: runner,
		Clock:  clock,
	})
	if err != nil {
		t.Fatalf("StartClient: %v", err)
	}

	errCh := make(chan error, 1)
	go func() {
		errCh <- client.List(ctx, "", func(entry ListEntry) error {
			receiver.Add("root1", entry)
			return nil
		})
	}()

	<-readEntered
	cancel()

	listErr := <-errCh
	if !errors.Is(listErr, context.Canceled) {
		t.Fatalf("List err = %v, want context.Canceled", listErr)
	}

	// Ensure Wait completed, then inject a late response frame into stdout.
	<-runner.started[0].waitReturned
	latePayload, _ := json.Marshal(ListEntry{Name: "LATE.md", RelPath: "LATE.md", Size: 999})
	lateLine, _ := json.Marshal(Response{ID: "req-2", Data: latePayload})
	_, _ = runner.started[0].stdoutW.Write(append(lateLine, '\n'))

	if got := receiver.Snapshot("root1"); len(got) != 0 {
		t.Fatalf("delayed response after Wait leaked into receiver: %+v", got)
	}
}

func TestTSYNC04_UnreapedChildTimeoutProceedsAndDiscardsLateResponses(t *testing.T) {
	runCase := func(t *testing.T, cancelParent bool) {
		t.Helper()
		clock := newFakeClock(time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC))
		root1 := mustParseTestRoot(t, `\\wsl.localhost\Ubuntu\home\dev\stuck`)
		root2 := mustParseTestRoot(t, `\\wsl.localhost\Ubuntu\home\dev\next`)

		receiver := newMockReceiver()
		listEntered := make(chan struct{})

		var mu sync.Mutex
		var unreaped []UnreapedRecord

		runner := newFakeRunner(
			clock,
			fakeProcessConfig{
				pid:             7777,
				ignoreTerminate: true,
				handler: &stubHandler{
					listFn: func(ctx context.Context, _ string, _ func(ListEntry) error) error {
						close(listEntered)
						<-ctx.Done()
						return ctx.Err()
					},
				},
			},
			fakeProcessConfig{
				handler: &stubHandler{
					listFn: func(_ context.Context, _ string, emit func(ListEntry) error) error {
						return emit(ListEntry{Name: "NEXT.md", RelPath: "NEXT.md", Size: 42})
					},
				},
			},
		)

		parentCtx, parentCancel := context.WithCancel(context.Background())
		defer parentCancel()

		resultsCh := make(chan []RootResult, 1)
		go func() {
			resultsCh <- RunRoots(parentCtx, []pathguard.Path{root1, root2}, ScanOptions{
				ClientOptions: ClientOptions{
					Runner:      runner,
					Clock:       clock,
					ReapTimeout: DefaultWorkerReapTimeout,
					OnUnreaped: func(rec UnreapedRecord) {
						mu.Lock()
						unreaped = append(unreaped, rec)
						mu.Unlock()
					},
				},
				RootTimeout: DefaultRootScanTimeout,
			}, func(ctx context.Context, client *Client) error {
				return client.List(ctx, "", func(entry ListEntry) error {
					receiver.Add("entries", entry)
					return nil
				})
			})
		}()

		clock.WaitForTimer(t, DefaultRootScanTimeout)
		<-listEntered

		if cancelParent {
			parentCancel()
		} else {
			clock.Advance(DefaultRootScanTimeout)
		}

		// Child ignores TerminateJob; wait for the 3s WorkerReapTimeout timer, then advance 3s.
		<-runner.started[0].terminatedCh
		clock.WaitForTimer(t, DefaultWorkerReapTimeout)
		clock.Advance(DefaultWorkerReapTimeout)

		results := <-resultsCh

		mu.Lock()
		gotUnreaped := append([]UnreapedRecord(nil), unreaped...)
		mu.Unlock()
		if len(gotUnreaped) != 1 {
			t.Fatalf("got %d unreaped records, want 1", len(gotUnreaped))
		}
		if gotUnreaped[0].PID != 7777 || gotUnreaped[0].Elapsed < DefaultWorkerReapTimeout || gotUnreaped[0].Reason == "" {
			t.Fatalf("unexpected unreaped record: %+v", gotUnreaped[0])
		}
		if !runner.started[0].jobClosed.Load() {
			t.Fatalf("expected Job handle to be closed on reap timeout")
		}

		// Inject delayed response from the stuck child after reap timeout.
		latePayload, _ := json.Marshal(ListEntry{Name: "STUCK_LATE.md", RelPath: "STUCK_LATE.md", Size: 10})
		lateLine, _ := json.Marshal(Response{ID: "req-2", Data: latePayload})
		_, _ = runner.started[0].stdoutW.Write(append(lateLine, '\n'))

		if cancelParent {
			if len(results) != 1 || len(runner.started) != 1 {
				t.Fatalf("parent cancel should exit without starting root2: results=%d started=%d", len(results), len(runner.started))
			}
			if got := receiver.Snapshot("entries"); len(got) != 0 {
				t.Fatalf("delayed response leaked into receiver: %+v", got)
			}
		} else {
			if len(results) != 2 || results[0].State != ScanStatePartial || results[1].State != ScanStateReady {
				t.Fatalf("unexpected results: %+v", results)
			}
			got := receiver.Snapshot("entries")
			if len(got) != 1 || got[0].RelPath != "NEXT.md" {
				t.Fatalf("expected only NEXT.md in receiver, got %+v", got)
			}
		}

		// Release background goroutine for clean test teardown.
		runner.started[0].Release()
		<-runner.started[0].waitReturned
	}

	t.Run("root timeout proceeds to next root", func(t *testing.T) {
		runCase(t, false)
	})
	t.Run("parent cancel exits scan", func(t *testing.T) {
		runCase(t, true)
	})
}

func TestTSYNC04_ListCancelRejectsEndFrame(t *testing.T) {
	for i := 0; i < 20; i++ {
		clock := newFakeClock(time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC))
		root := mustParseTestRoot(t, `\\wsl.localhost\Ubuntu\home\dev\root1`)

		runner := newFakeRunner(clock, fakeProcessConfig{
			handler: &stubHandler{
				listFn: func(_ context.Context, _ string, emit func(ListEntry) error) error {
					return emit(ListEntry{Name: "A.md", RelPath: "A.md", Size: 1})
				},
			},
		})

		client, err := StartClient(context.Background(), root, ClientOptions{
			Runner: runner,
			Clock:  clock,
		})
		if err != nil {
			t.Fatalf("StartClient: %v", err)
		}

		ctx, cancel := context.WithCancel(context.Background())
		err = client.List(ctx, "", func(ListEntry) error {
			cancel()
			return nil
		})
		if !errors.Is(err, context.Canceled) {
			_ = client.Abort("cleanup")
			t.Fatalf("iter %d: List err = %v, want context.Canceled", i, err)
		}
		if !runner.started[0].terminated.Load() || !runner.started[0].jobClosed.Load() {
			t.Fatalf("iter %d: expected worker to be aborted on cancel", i)
		}
	}
}

func TestTSYNC04_ListCallbackErrorAbortsClient(t *testing.T) {
	clock := newFakeClock(time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC))
	root := mustParseTestRoot(t, `\\wsl.localhost\Ubuntu\home\dev\root1`)
	callbackErr := errors.New("stop listing")

	runner := newFakeRunner(clock, fakeProcessConfig{
		handler: &stubHandler{
			listFn: func(_ context.Context, _ string, emit func(ListEntry) error) error {
				if err := emit(ListEntry{Name: "A.md", RelPath: "A.md", Size: 1}); err != nil {
					return err
				}
				return emit(ListEntry{Name: "B.md", RelPath: "B.md", Size: 2})
			},
		},
	})

	client, err := StartClient(context.Background(), root, ClientOptions{
		Runner: runner,
		Clock:  clock,
	})
	if err != nil {
		t.Fatalf("StartClient: %v", err)
	}
	defer func() { _ = client.Abort("cleanup") }()

	err = client.List(context.Background(), "", func(ListEntry) error {
		return callbackErr
	})
	if !errors.Is(err, callbackErr) {
		t.Fatalf("List err = %v, want %v", err, callbackErr)
	}
	if !runner.started[0].terminated.Load() || !runner.started[0].jobClosed.Load() {
		t.Fatalf("expected worker to be aborted on callback error")
	}
	if _, statErr := client.Stat(context.Background(), "B.md"); !errors.Is(statErr, ErrWorkerClosed) {
		t.Fatalf("subsequent Stat err = %v, want ErrWorkerClosed", statErr)
	}
}
