package scan

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"tenkyu/internal/shared/pathguard"
	"tenkyu/internal/shared/uncworker"
)

func TestDISC02WindowsAndSimulatedWSL2Discovery(t *testing.T) {
	t.Run("healthy Windows and simulated WSL2 roots via Service.Discover", func(t *testing.T) {
		winDir := t.TempDir()
		writeTestFile(t, winDir, ".reifu.jsonc", "{}")
		writeTestFile(t, winDir, "CORE.md", "# core")
		writeTestFile(t, winDir, "subproj/.reifu.jsonc", "{}")
		writeTestFile(t, winDir, "subproj/docs/intro.md", "# intro")

		wslFixture := t.TempDir()
		writeTestFile(t, wslFixture, "app/.reifu.jsonc", "{}")
		writeTestFile(t, wslFixture, "app/README.md", "# wsl readme")
		writeTestFile(t, wslFixture, "app/docs/nested/spec.md", "# spec")

		clockCore := newSharedFakeClock(time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC))
		wslUNC := `\\wsl.localhost\Ubuntu\home\dev\projects`
		runner := newMemRunner(clockCore, memProcessConfig{
			handler: &wslFixtureHandler{
				inner:   uncworker.NewFSHandler(),
				rootMap: map[string]string{`wsl.localhost\ubuntu\home\dev\projects`: wslFixture},
			},
		})

		cfg, err := NewConfig(ConfigVersion, []string{winDir, wslUNC}, parseRoot)
		if err != nil {
			t.Fatalf("NewConfig: %v", err)
		}
		svc := NewService(cfg, nil)
		opener := NewFSRootOpener(FSRootOpenerOptions{
			WorkerOptions: uncworker.ClientOptions{
				Runner: runner,
				Clock:  workerClock{clockCore},
			},
		})

		results, err := svc.Discover(context.Background(), opener, DiscoverOptions{
			Clock: scanClock{clockCore},
		})
		if err != nil {
			t.Fatalf("Discover: %v", err)
		}
		if len(results) != 2 {
			t.Fatalf("got %d root results, want 2", len(results))
		}

		if results[0].State != ScanStateReady || !results[0].Reached || len(results[0].Projects) != 2 {
			t.Fatalf("windows result = %+v", results[0])
		}
		if !slices.Contains(results[0].CompletedDirs, "") || !slices.Contains(results[0].CompletedDirs, "subproj") {
			t.Fatalf("windows CompletedDirs = %v", results[0].CompletedDirs)
		}

		if results[1].State != ScanStateReady || !results[1].Reached || len(results[1].Projects) != 1 {
			t.Fatalf("wsl result = %+v", results[1])
		}
		assertDocPaths(t, results[1].Projects[0], []string{"README.md", "docs/nested/spec.md"})
		if !slices.Contains(results[1].CompletedDirs, "app/docs/nested") {
			t.Fatalf("wsl CompletedDirs = %v", results[1].CompletedDirs)
		}
	})

	t.Run("offline Windows and WSL2 init failure and pre-init timeout still scan next root", func(t *testing.T) {
		missingWin := filepath.Join(t.TempDir(), "does-not-exist")
		healthyWin := t.TempDir()
		writeTestFile(t, healthyWin, "ok/.reifu.jsonc", "{}")
		writeTestFile(t, healthyWin, "ok/README.md", "# ok")

		clockCore := newSharedFakeClock(time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC))
		initEntered := make(chan struct{})
		releaseInit := make(chan struct{})

		runner := newMemRunner(clockCore,
			// 1st WSL2 root: init returns permission_denied (offline)
			memProcessConfig{
				handler: &wslFixtureHandler{
					initErr: &uncworker.ProtocolError{Code: uncworker.ErrCodePermissionDenied, Message: "distro offline"},
				},
			},
			// 2nd WSL2 root: blocks on init until RootTimeout fires
			memProcessConfig{
				handler: &wslFixtureHandler{
					onInit: func() {
						close(initEntered)
						<-releaseInit
					},
				},
			},
		)

		opener := NewFSRootOpener(FSRootOpenerOptions{
			WorkerOptions: uncworker.ClientOptions{
				Runner: runner,
				Clock:  workerClock{clockCore},
			},
		})

		roots := []Root{
			mustRoot(t, missingWin),
			mustRoot(t, `\\wsl.localhost\Ubuntu\home\dev\offline`),
			mustRoot(t, `\\wsl.localhost\Ubuntu\home\dev\slowinit`),
			mustRoot(t, healthyWin),
		}

		done := make(chan []RootDiscovery, 1)
		go func() {
			done <- DiscoverRoots(context.Background(), roots, opener, DiscoverOptions{
				Clock:       scanClock{clockCore},
				RootTimeout: 30 * time.Second,
			})
		}()

		<-initEntered
		clockCore.WaitForTimer(t, 30*time.Second)
		clockCore.Advance(30 * time.Second)
		close(releaseInit)

		results := <-done
		if len(results) != 4 {
			t.Fatalf("got %d results, want 4", len(results))
		}
		for i := 0; i < 3; i++ {
			if results[i].State != ScanStateOffline || results[i].Reached {
				t.Fatalf("root[%d] = state:%s reached:%v, want offline/false", i, results[i].State, results[i].Reached)
			}
			if len(results[i].Failures) == 0 || results[i].Failures[0].Scope != "" {
				t.Fatalf("root[%d] failures = %+v, want scope \"\"", i, results[i].Failures)
			}
		}
		if results[2].Failures[0].Kind != FailureTimeout {
			t.Fatalf("slowinit failure kind = %s, want timeout", results[2].Failures[0].Kind)
		}
		if results[3].State != ScanStateReady || !results[3].Reached || len(results[3].Projects) != 1 {
			t.Fatalf("healthy follow-up root = %+v", results[3])
		}
	})

	t.Run("partial failures on Windows ReadDir, WSL2 List error, and WSL2 mid-scan timeout", func(t *testing.T) {
		winDir := t.TempDir()
		writeTestFile(t, winDir, "good/.reifu.jsonc", "{}")
		writeTestFile(t, winDir, "good/README.md", "# good")
		writeTestFile(t, winDir, "broken/.reifu.jsonc", "{}")
		writeTestFile(t, winDir, "broken/README.md", "# broken")

		wslPartialDir := t.TempDir()
		writeTestFile(t, wslPartialDir, "okproj/.reifu.jsonc", "{}")
		writeTestFile(t, wslPartialDir, "okproj/SPEC.md", "# spec")
		writeTestFile(t, wslPartialDir, "restricted/.reifu.jsonc", "{}")

		wslTimeoutDir := t.TempDir()
		writeTestFile(t, wslTimeoutDir, "fast/.reifu.jsonc", "{}")
		writeTestFile(t, wslTimeoutDir, "fast/CORE.md", "# fast")
		writeTestFile(t, wslTimeoutDir, "slow/.reifu.jsonc", "{}")
		writeTestFile(t, wslTimeoutDir, "slow/README.md", "# slow")

		clockCore := newSharedFakeClock(time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC))
		slowEntered := make(chan struct{})
		releaseSlow := make(chan struct{})

		runner := newMemRunner(clockCore,
			memProcessConfig{
				handler: &wslFixtureHandler{
					inner:   uncworker.NewFSHandler(),
					rootMap: map[string]string{`wsl.localhost\ubuntu\home\dev\partial`: wslPartialDir},
					listErrors: map[string]error{
						"restricted": &uncworker.ProtocolError{Code: uncworker.ErrCodePermissionDenied, Message: "eacces"},
					},
				},
			},
			memProcessConfig{
				handler: &wslFixtureHandler{
					inner:   uncworker.NewFSHandler(),
					rootMap: map[string]string{`wsl.localhost\ubuntu\home\dev\timeout`: wslTimeoutDir},
					onList: func(relPath string) {
						if relPath == "slow" {
							close(slowEntered)
							<-releaseSlow
						}
					},
				},
			},
		)

		faultyWinFS := &faultInjectLocalFS{
			failSuffix: string(filepath.Separator) + "broken",
			err:        errors.New("injected readdir failure"),
		}
		opener := NewFSRootOpener(FSRootOpenerOptions{
			LocalFS: faultyWinFS,
			WorkerOptions: uncworker.ClientOptions{
				Runner: runner,
				Clock:  workerClock{clockCore},
			},
		})

		roots := []Root{
			mustRoot(t, winDir),
			mustRoot(t, `\\wsl.localhost\Ubuntu\home\dev\partial`),
			mustRoot(t, `\\wsl.localhost\Ubuntu\home\dev\timeout`),
		}

		done := make(chan []RootDiscovery, 1)
		go func() {
			done <- DiscoverRoots(context.Background(), roots, opener, DiscoverOptions{
				Clock:       scanClock{clockCore},
				RootTimeout: 30 * time.Second,
			})
		}()

		<-slowEntered
		clockCore.WaitForTimer(t, 30*time.Second)
		clockCore.Advance(30 * time.Second)
		close(releaseSlow)

		results := <-done
		if len(results) != 3 {
			t.Fatalf("got %d results, want 3", len(results))
		}

		// Windows partial: good discovered, broken failed & omitted from CompletedDirs.
		if results[0].State != ScanStatePartial || !results[0].Reached {
			t.Fatalf("win partial = %+v", results[0])
		}
		if len(results[0].Failures) != 1 || results[0].Failures[0].Scope != "broken" {
			t.Fatalf("win failures = %+v", results[0].Failures)
		}
		if slices.Contains(results[0].CompletedDirs, "broken") || !slices.Contains(results[0].CompletedDirs, "good") {
			t.Fatalf("win CompletedDirs = %v", results[0].CompletedDirs)
		}
		if len(results[0].Projects) != 1 || results[0].Projects[0].RelPath != "good" {
			t.Fatalf("win projects = %+v", results[0].Projects)
		}

		// WSL2 partial error: okproj discovered, restricted recorded in Failures and excluded from CompletedDirs.
		if results[1].State != ScanStatePartial || !results[1].Reached {
			t.Fatalf("wsl partial = %+v", results[1])
		}
		if len(results[1].Failures) != 1 || results[1].Failures[0].Scope != "restricted" {
			t.Fatalf("wsl partial failures = %+v", results[1].Failures)
		}
		if slices.Contains(results[1].CompletedDirs, "restricted") || !slices.Contains(results[1].CompletedDirs, "okproj") {
			t.Fatalf("wsl partial CompletedDirs = %v", results[1].CompletedDirs)
		}
		if len(results[1].Projects) != 1 || results[1].Projects[0].RelPath != "okproj" {
			t.Fatalf("wsl partial projects = %+v", results[1].Projects)
		}

		// WSL2 mid-scan timeout: fast completed (received end), slow failed with timeout and omitted from CompletedDirs.
		if results[2].State != ScanStatePartial || !results[2].Reached {
			t.Fatalf("wsl timeout = %+v", results[2])
		}
		if len(results[2].Failures) != 1 || results[2].Failures[0].Scope != "slow" || results[2].Failures[0].Kind != FailureTimeout {
			t.Fatalf("wsl timeout failures = %+v", results[2].Failures)
		}
		if !slices.Contains(results[2].CompletedDirs, "") || !slices.Contains(results[2].CompletedDirs, "fast") {
			t.Fatalf("wsl timeout CompletedDirs = %v", results[2].CompletedDirs)
		}
		if slices.Contains(results[2].CompletedDirs, "slow") {
			t.Fatalf("timed-out dir must not be in CompletedDirs: %v", results[2].CompletedDirs)
		}
		if len(results[2].Projects) != 1 || results[2].Projects[0].RelPath != "fast" {
			t.Fatalf("wsl timeout projects = %+v", results[2].Projects)
		}
	})
}

type faultInjectLocalFS struct {
	failSuffix string
	err        error
}

func (f *faultInjectLocalFS) ResolveRoot(root pathguard.Path) (pathguard.ResolvedRoot, error) {
	return pathguard.ResolveRoot(root)
}

func (f *faultInjectLocalFS) ReadDir(dirPath string) ([]fs.DirEntry, error) {
	if f.failSuffix != "" && strings.HasSuffix(strings.ToLower(dirPath), strings.ToLower(f.failSuffix)) {
		return nil, f.err
	}
	return os.ReadDir(dirPath)
}

type wslFixtureHandler struct {
	inner      uncworker.Handler
	rootMap    map[string]string
	initErr    error
	onInit     func()
	listErrors map[string]error
	onList     func(relPath string)
	onAnyCall  func(op string, relPath string)
}

func (h *wslFixtureHandler) Init(ctx context.Context, root pathguard.Path) (uncworker.InitResult, error) {
	if h.onAnyCall != nil {
		h.onAnyCall("init", root.Path)
	}
	if h.onInit != nil {
		h.onInit()
	}
	if h.initErr != nil {
		return uncworker.InitResult{}, h.initErr
	}
	mappedDir, ok := h.rootMap[root.Key]
	if !ok {
		return uncworker.InitResult{}, &uncworker.ProtocolError{Code: uncworker.ErrCodeNotFound, Message: "unmapped wsl fixture"}
	}
	mapped, err := pathguard.ParsePath(mappedDir)
	if err != nil {
		return uncworker.InitResult{}, err
	}
	return h.inner.Init(ctx, mapped)
}

func (h *wslFixtureHandler) List(ctx context.Context, relPath string, emit func(uncworker.ListEntry) error) error {
	if h.onAnyCall != nil {
		h.onAnyCall("list", relPath)
	}
	if h.onList != nil {
		h.onList(relPath)
	}
	if err, ok := h.listErrors[relPath]; ok {
		return err
	}
	return h.inner.List(ctx, relPath, emit)
}

func (h *wslFixtureHandler) Stat(ctx context.Context, relPath string) (uncworker.StatResult, error) {
	if h.onAnyCall != nil {
		h.onAnyCall("stat", relPath)
	}
	return h.inner.Stat(ctx, relPath)
}

func (h *wslFixtureHandler) Read(ctx context.Context, relPath string, maxBytes int64) (uncworker.ReadResult, error) {
	if h.onAnyCall != nil {
		h.onAnyCall("read", relPath)
	}
	return h.inner.Read(ctx, relPath, maxBytes)
}

func (h *wslFixtureHandler) Replace(ctx context.Context, req uncworker.ReplaceRequest) (uncworker.ReplaceResult, error) {
	if h.onAnyCall != nil {
		h.onAnyCall("replace", req.RelPath)
	}
	return h.inner.Replace(ctx, req)
}

func mustRoot(t *testing.T, raw string) Root {
	t.Helper()
	root, err := parseRoot(raw)
	if err != nil {
		t.Fatalf("parseRoot(%q): %v", raw, err)
	}
	return root
}

func writeTestFile(t *testing.T, base, rel, content string) {
	t.Helper()
	full := filepath.Join(base, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

type sharedFakeClock struct {
	mu      sync.Mutex
	now     time.Time
	timers  []*sharedFakeTimer
	timerCh chan time.Duration
}

func newSharedFakeClock(start time.Time) *sharedFakeClock {
	return &sharedFakeClock{
		now:     start,
		timerCh: make(chan time.Duration, 32),
	}
}

func (c *sharedFakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *sharedFakeClock) newTimer(d time.Duration) *sharedFakeTimer {
	c.mu.Lock()
	ft := &sharedFakeTimer{
		clock:    c,
		deadline: c.now.Add(d),
		ch:       make(chan time.Time, 1),
	}
	if d <= 0 {
		ft.fired = true
		ft.ch <- c.now
	} else {
		c.timers = append(c.timers, ft)
	}
	c.mu.Unlock()

	select {
	case c.timerCh <- d:
	default:
	}
	return ft
}

func (c *sharedFakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	now := c.now
	var toFire []*sharedFakeTimer
	for _, ft := range c.timers {
		if !ft.stopped && !ft.fired && !ft.deadline.After(now) {
			ft.fired = true
			toFire = append(toFire, ft)
		}
	}
	c.mu.Unlock()

	for _, ft := range toFire {
		ft.ch <- now
	}
}

func (c *sharedFakeClock) WaitForTimer(t *testing.T, want time.Duration) {
	t.Helper()
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	for {
		select {
		case got := <-c.timerCh:
			if got == want {
				return
			}
		case <-deadline.C:
			t.Fatalf("timed out waiting for timer %v", want)
		}
	}
}

type sharedFakeTimer struct {
	clock    *sharedFakeClock
	deadline time.Time
	ch       chan time.Time
	stopped  bool
	fired    bool
}

func (t *sharedFakeTimer) C() <-chan time.Time {
	return t.ch
}

func (t *sharedFakeTimer) Stop() bool {
	t.clock.mu.Lock()
	defer t.clock.mu.Unlock()
	wasActive := !t.stopped && !t.fired
	t.stopped = true
	return wasActive
}

type scanClock struct{ *sharedFakeClock }

func (c scanClock) NewTimer(d time.Duration) Timer {
	return c.newTimer(d)
}

type workerClock struct{ *sharedFakeClock }

func (c workerClock) NewTimer(d time.Duration) uncworker.Timer {
	return c.newTimer(d)
}

type memPipeStream struct {
	mu     sync.Mutex
	cond   *sync.Cond
	buf    bytes.Buffer
	closed bool
}

func newMemPipeStream() *memPipeStream {
	p := &memPipeStream{}
	p.cond = sync.NewCond(&p.mu)
	return p
}

func (p *memPipeStream) Read(b []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for p.buf.Len() == 0 && !p.closed {
		p.cond.Wait()
	}
	if p.buf.Len() > 0 {
		return p.buf.Read(b)
	}
	return 0, io.EOF
}

func (p *memPipeStream) Write(b []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	n, err := p.buf.Write(b)
	p.cond.Broadcast()
	return n, err
}

func (p *memPipeStream) Close() error {
	p.mu.Lock()
	p.closed = true
	p.cond.Broadcast()
	p.mu.Unlock()
	return nil
}

type memWriteCloser struct {
	inner  io.WriteCloser
	closed atomic.Bool
}

func (w *memWriteCloser) Write(p []byte) (int, error) {
	if w.closed.Load() {
		return 0, io.ErrClosedPipe
	}
	return w.inner.Write(p)
}

func (w *memWriteCloser) Close() error {
	w.closed.Store(true)
	return w.inner.Close()
}

type memReadCloser struct {
	inner  io.ReadCloser
	closed atomic.Bool
}

func (r *memReadCloser) Read(p []byte) (int, error) {
	if r.closed.Load() {
		return 0, io.EOF
	}
	return r.inner.Read(p)
}

func (r *memReadCloser) Close() error {
	r.closed.Store(true)
	return r.inner.Close()
}

type memProcessConfig struct {
	pid     int
	handler uncworker.Handler
}

type memProcess struct {
	pid        int
	startedAt  time.Time
	stdinW     *memWriteCloser
	stdinR     io.ReadCloser
	stdoutW    *memPipeStream
	stdoutR    *memReadCloser
	workerDone chan struct{}
	cancel     context.CancelFunc
}

func newMemProcess(cfg memProcessConfig, now time.Time) *memProcess {
	stdinR, stdinW := io.Pipe()
	stdoutStream := newMemPipeStream()
	ctx, cancel := context.WithCancel(context.Background())

	mp := &memProcess{
		pid:        cfg.pid,
		startedAt:  now,
		stdinW:     &memWriteCloser{inner: stdinW},
		stdinR:     stdinR,
		stdoutW:    stdoutStream,
		stdoutR:    &memReadCloser{inner: stdoutStream},
		workerDone: make(chan struct{}),
		cancel:     cancel,
	}
	go func() {
		defer close(mp.workerDone)
		_ = uncworker.RunWorker(ctx, stdinR, stdoutStream, cfg.handler)
		_ = stdoutStream.Close()
	}()
	return mp
}

func (p *memProcess) PID() int              { return p.pid }
func (p *memProcess) StartedAt() time.Time  { return p.startedAt }
func (p *memProcess) Stdin() io.WriteCloser { return p.stdinW }
func (p *memProcess) Stdout() io.ReadCloser { return p.stdoutR }
func (p *memProcess) AssignJob() error      { return nil }
func (p *memProcess) CloseJob() error       { return nil }
func (p *memProcess) TerminateJob() error {
	p.cancel()
	_ = p.stdinR.Close()
	_ = p.stdoutW.Close()
	return nil
}
func (p *memProcess) KillDirect() error { return p.TerminateJob() }
func (p *memProcess) Wait() error       { <-p.workerDone; return nil }
func (p *memProcess) Close() error {
	_ = p.stdinW.Close()
	_ = p.stdoutR.Close()
	return nil
}

type memRunner struct {
	mu      sync.Mutex
	nextPID int
	clock   *sharedFakeClock
	queue   []memProcessConfig
}

func newMemRunner(clock *sharedFakeClock, configs ...memProcessConfig) *memRunner {
	return &memRunner{
		nextPID: 7000,
		clock:   clock,
		queue:   configs,
	}
}

func (r *memRunner) Start(_ string, _ []string) (uncworker.Process, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.queue) == 0 {
		return nil, errors.New("no memProcess configured")
	}
	cfg := r.queue[0]
	r.queue = r.queue[1:]
	if cfg.pid == 0 {
		r.nextPID++
		cfg.pid = r.nextPID
	}
	now := time.Time{}
	if r.clock != nil {
		now = r.clock.Now()
	}
	return newMemProcess(cfg, now), nil
}
