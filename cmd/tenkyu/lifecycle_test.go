package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"tenkyu/internal/features/scan"
	"tenkyu/internal/shared/uncworker"
)

type dualFakeClock struct {
	mu      sync.Mutex
	now     time.Time
	timers  []*dualFakeTimer
	timerCh chan time.Duration
}

func newDualFakeClock(start time.Time) *dualFakeClock {
	return &dualFakeClock{
		now:     start,
		timerCh: make(chan time.Duration, 32),
	}
}

func (c *dualFakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *dualFakeClock) NewTimer(d time.Duration) uncworker.Timer {
	return c.newTimer(d)
}

func (c *dualFakeClock) newScanTimer(d time.Duration) scan.Timer {
	return c.newTimer(d)
}

func (c *dualFakeClock) newTimer(d time.Duration) *dualFakeTimer {
	c.mu.Lock()
	ft := &dualFakeTimer{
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

func (c *dualFakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	now := c.now
	var toFire []*dualFakeTimer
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

func (c *dualFakeClock) WaitForTimer(t *testing.T, want time.Duration) {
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

type scanClockAdapter struct {
	c *dualFakeClock
}

func (a scanClockAdapter) Now() time.Time { return a.c.Now() }

func (a scanClockAdapter) NewTimer(d time.Duration) scan.Timer { return a.c.newScanTimer(d) }

type dualFakeTimer struct {
	clock    *dualFakeClock
	deadline time.Time
	ch       chan time.Time
	stopped  bool
	fired    bool
}

func (t *dualFakeTimer) C() <-chan time.Time { return t.ch }

func (t *dualFakeTimer) Stop() bool {
	t.clock.mu.Lock()
	defer t.clock.mu.Unlock()
	wasActive := !t.stopped && !t.fired
	t.stopped = true
	return wasActive
}

type blockingPipe struct {
	mu     sync.Mutex
	cond   *sync.Cond
	buf    bytes.Buffer
	closed bool
}

func newBlockingPipe() *blockingPipe {
	p := &blockingPipe{}
	p.cond = sync.NewCond(&p.mu)
	return p
}

func (p *blockingPipe) Write(data []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return 0, io.ErrClosedPipe
	}
	n, err := p.buf.Write(data)
	p.cond.Broadcast()
	return n, err
}

func (p *blockingPipe) Read(dst []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for p.buf.Len() == 0 && !p.closed {
		p.cond.Wait()
	}
	if p.buf.Len() == 0 && p.closed {
		return 0, io.EOF
	}
	return p.buf.Read(dst)
}

func (p *blockingPipe) Close() error {
	p.mu.Lock()
	p.closed = true
	p.cond.Broadcast()
	p.mu.Unlock()
	return nil
}

type fakeWorkerProcess struct {
	pid         int
	startedAt   time.Time
	stdin       *blockingPipe
	stdout      *blockingPipe
	waitRelease chan struct{}
	hangWait    bool

	terminateCalled atomic.Bool
	waitReturned    atomic.Bool
	closeJobCalled  atomic.Bool
	closeCalled     atomic.Bool
	listReceived    chan struct{}
	listOnce        sync.Once
}

func newFakeWorkerProcess(pid int, startedAt time.Time, hangWait bool) *fakeWorkerProcess {
	proc := &fakeWorkerProcess{
		pid:          pid,
		startedAt:    startedAt,
		stdin:        newBlockingPipe(),
		stdout:       newBlockingPipe(),
		waitRelease:  make(chan struct{}),
		hangWait:     hangWait,
		listReceived: make(chan struct{}),
	}
	go proc.serve()
	return proc
}

func (p *fakeWorkerProcess) serve() {
	scanner := bufio.NewScanner(p.stdin)
	for scanner.Scan() {
		var req uncworker.Request
		if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
			continue
		}
		switch req.Op {
		case uncworker.OpInit:
			data, _ := json.Marshal(uncworker.InitResult{Root: req.Root, ResolvedRoot: req.Root})
			resp, _ := json.Marshal(uncworker.Response{ID: req.ID, Data: data, End: true})
			_, _ = p.stdout.Write(append(resp, '\n'))
		case uncworker.OpList:
			p.listOnce.Do(func() { close(p.listReceived) })
		}
	}
}

func (p *fakeWorkerProcess) PID() int              { return p.pid }
func (p *fakeWorkerProcess) StartedAt() time.Time  { return p.startedAt }
func (p *fakeWorkerProcess) Stdin() io.WriteCloser { return p.stdin }
func (p *fakeWorkerProcess) Stdout() io.ReadCloser { return p.stdout }
func (p *fakeWorkerProcess) AssignJob() error      { return nil }

func (p *fakeWorkerProcess) TerminateJob() error {
	p.terminateCalled.Store(true)
	if !p.hangWait {
		select {
		case <-p.waitRelease:
		default:
			close(p.waitRelease)
		}
	}
	return nil
}

func (p *fakeWorkerProcess) KillDirect() error {
	return p.TerminateJob()
}

func (p *fakeWorkerProcess) Wait() error {
	<-p.waitRelease
	p.waitReturned.Store(true)
	return nil
}

func (p *fakeWorkerProcess) CloseJob() error {
	p.closeJobCalled.Store(true)
	return nil
}

func (p *fakeWorkerProcess) Close() error {
	p.closeCalled.Store(true)
	return nil
}

func (p *fakeWorkerProcess) releaseHang() {
	select {
	case <-p.waitRelease:
	default:
		close(p.waitRelease)
	}
}

type fakeWorkerRunner struct {
	mu       sync.Mutex
	hangWait bool
	clock    uncworker.Clock
	procs    []*fakeWorkerProcess
	spawned  chan *fakeWorkerProcess
}

func (r *fakeWorkerRunner) Start(string, []string) (uncworker.Process, error) {
	r.mu.Lock()
	pid := 4000 + len(r.procs)
	proc := newFakeWorkerProcess(pid, r.clock.Now(), r.hangWait)
	r.procs = append(r.procs, proc)
	r.mu.Unlock()
	if r.spawned != nil {
		r.spawned <- proc
	}
	return proc, nil
}

type blockingGitRunner struct {
	started chan struct{}
	once    sync.Once
	stopped atomic.Bool
	waited  atomic.Bool
}

func (g *blockingGitRunner) Run(ctx context.Context, _ scan.GitCommandSpec) scan.GitCommandResult {
	g.once.Do(func() { close(g.started) })
	<-ctx.Done()
	g.stopped.Store(true)
	g.waited.Store(true)
	return scan.GitCommandResult{ExitCode: -1, Err: ctx.Err()}
}

type writeCountingStore struct {
	mu                 sync.Mutex
	closedWindowAt     bool
	writesDuringRun    int
	writesAfterClosing int
}

func (s *writeCountingStore) markWindowClosed() {
	s.mu.Lock()
	s.closedWindowAt = true
	s.mu.Unlock()
}

func (s *writeCountingStore) recordWrite() {
	s.mu.Lock()
	if s.closedWindowAt {
		s.writesAfterClosing++
	} else {
		s.writesDuringRun++
	}
	s.mu.Unlock()
}

func (s *writeCountingStore) LoadRootSnapshot(_ context.Context, root scan.Root) (scan.StoredRootSnapshot, error) {
	return scan.StoredRootSnapshot{Root: root}, nil
}

func (s *writeCountingStore) CommitRoot(context.Context, scan.RootCommit) error {
	s.recordWrite()
	return nil
}

func (s *writeCountingStore) ListDocumentKeysForUnregisteredRoots(context.Context, []string) ([]scan.DocumentKey, error) {
	return nil, nil
}

func (s *writeCountingStore) DeleteUnregisteredRoots(context.Context, []string) (int64, error) {
	s.recordWrite()
	return 0, nil
}

func TestTProj04_WindowClosingStopsScanAndChildren(t *testing.T) {
	t.Run("cancels scan context, stops and waits Git child, and records zero writes after close", func(t *testing.T) {
		rootDir := t.TempDir()
		projDir := filepath.Join(rootDir, "winproj")
		if err := os.MkdirAll(filepath.Join(projDir, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(projDir, ".reifu.jsonc"), []byte(`{"project":{"name":"WinProj"}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(projDir, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		cfg, err := scan.NewConfig(scan.ConfigVersion, []string{rootDir}, func(raw string) (scan.Root, error) {
			return scan.Root{Path: raw, Environment: scan.EnvironmentWindows, Key: raw}, nil
		})
		if err != nil {
			t.Fatal(err)
		}

		gitRunner := &blockingGitRunner{started: make(chan struct{})}
		gitExtractor := scan.NewLocalGitExtractor(scan.LocalGitExtractorOptions{
			Runner:         gitRunner,
			GitExeResolver: func() (string, error) { return `C:\Program Files\Git\cmd\git.exe`, nil },
			LookupEnv:      func(string) (string, bool) { return "", false },
		})
		store := &writeCountingStore{}
		scanSvc := scan.NewService(cfg, nil)

		var observedCtx context.Context
		lifecycle := newAppLifecycle(context.Background(), func(ctx context.Context) (scan.ScanResult, error) {
			observedCtx = ctx
			return scanSvc.RunScan(ctx, scan.RunOptions{
				Opener: scan.NewFSRootOpener(scan.FSRootOpenerOptions{}),
				Store:  store,
				Sync:   scan.SyncOptions{GitExtractor: gitExtractor},
			})
		}, nil)

		lifecycle.StartStartupScan()
		<-gitRunner.started

		store.markWindowClosed()
		lifecycle.HandleWindowClosing()

		select {
		case <-observedCtx.Done():
		default:
			t.Fatal("scan context was not cancelled by HandleWindowClosing")
		}
		if !gitRunner.stopped.Load() || !gitRunner.waited.Load() {
			t.Fatalf("git child stopped=%v waited=%v, want both true", gitRunner.stopped.Load(), gitRunner.waited.Load())
		}
		if store.writesAfterClosing != 0 {
			t.Fatalf("writes after window close = %d, want 0", store.writesAfterClosing)
		}
	})

	t.Run("stops and waits responsive UNC FS worker on window close", func(t *testing.T) {
		clk := newDualFakeClock(time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC))
		runner := &fakeWorkerRunner{
			hangWait: false,
			clock:    clk,
			spawned:  make(chan *fakeWorkerProcess, 1),
		}
		wslRoot := scan.Root{
			Path:        `\\wsl.localhost\Ubuntu\home\dev\proj`,
			Environment: scan.EnvironmentWSL2,
			Key:         `\\wsl.localhost\ubuntu\home\dev\proj`,
		}
		cfg := scan.Config{Version: scan.ConfigVersion, Roots: []scan.Root{wslRoot}}
		store := &writeCountingStore{}
		scanSvc := scan.NewService(cfg, nil)

		opener := scan.NewFSRootOpener(scan.FSRootOpenerOptions{
			WorkerOptions: uncworker.ClientOptions{
				Runner:  runner,
				Clock:   clk,
				ExePath: `C:\tenkyu\tenkyu.exe`,
			},
		})
		var observedCtx context.Context
		lifecycle := newAppLifecycle(context.Background(), func(ctx context.Context) (scan.ScanResult, error) {
			observedCtx = ctx
			return scanSvc.RunScan(ctx, scan.RunOptions{
				Opener:   opener,
				Store:    store,
				Discover: scan.DiscoverOptions{Clock: scanClockAdapter{c: clk}},
			})
		}, nil)

		lifecycle.StartStartupScan()
		proc := <-runner.spawned
		<-proc.listReceived

		store.markWindowClosed()
		lifecycle.HandleWindowClosing()

		select {
		case <-observedCtx.Done():
		default:
			t.Fatal("scan context was not cancelled by HandleWindowClosing")
		}
		if !proc.terminateCalled.Load() || !proc.waitReturned.Load() || !proc.closeJobCalled.Load() {
			t.Fatalf("fs worker terminate=%v wait=%v closeJob=%v, want all true",
				proc.terminateCalled.Load(), proc.waitReturned.Load(), proc.closeJobCalled.Load())
		}
		if store.writesAfterClosing != 0 {
			t.Fatalf("writes after window close = %d, want 0", store.writesAfterClosing)
		}
	})
}

func TestTProj04_WindowClosingReapTimeoutWithFakeClock(t *testing.T) {
	clk := newDualFakeClock(time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC))
	runner := &fakeWorkerRunner{
		hangWait: true,
		clock:    clk,
		spawned:  make(chan *fakeWorkerProcess, 1),
	}

	var (
		mu       sync.Mutex
		unreaped []uncworker.UnreapedRecord
	)
	wslRoot := scan.Root{
		Path:        `\\wsl.localhost\Ubuntu\home\dev\proj`,
		Environment: scan.EnvironmentWSL2,
		Key:         `\\wsl.localhost\ubuntu\home\dev\proj`,
	}
	cfg := scan.Config{Version: scan.ConfigVersion, Roots: []scan.Root{wslRoot}}
	store := &writeCountingStore{}
	scanSvc := scan.NewService(cfg, nil)

	opener := scan.NewFSRootOpener(scan.FSRootOpenerOptions{
		WorkerOptions: uncworker.ClientOptions{
			Runner:  runner,
			Clock:   clk,
			ExePath: `C:\tenkyu\tenkyu.exe`,
			OnUnreaped: func(rec uncworker.UnreapedRecord) {
				mu.Lock()
				unreaped = append(unreaped, rec)
				mu.Unlock()
			},
		},
	})
	lifecycle := newAppLifecycle(context.Background(), func(ctx context.Context) (scan.ScanResult, error) {
		return scanSvc.RunScan(ctx, scan.RunOptions{
			Opener:   opener,
			Store:    store,
			Discover: scan.DiscoverOptions{Clock: scanClockAdapter{c: clk}},
		})
	}, nil)

	lifecycle.StartStartupScan()
	proc := <-runner.spawned
	t.Cleanup(proc.releaseHang)
	<-proc.listReceived

	store.markWindowClosed()
	closeDone := make(chan struct{})
	go func() {
		lifecycle.HandleWindowClosing()
		close(closeDone)
	}()

	clk.WaitForTimer(t, uncworker.DefaultWorkerReapTimeout)
	select {
	case <-closeDone:
		t.Fatal("HandleWindowClosing returned before 3s reap timeout")
	default:
	}

	clk.Advance(uncworker.DefaultWorkerReapTimeout)

	select {
	case <-closeDone:
	case <-time.After(3 * time.Second):
		t.Fatal("HandleWindowClosing did not return after 3s fake clock advance")
	}

	if !proc.terminateCalled.Load() {
		t.Fatal("TerminateJob was not called")
	}
	if !proc.closeJobCalled.Load() {
		t.Fatal("CloseJob was not called after reap timeout")
	}
	if proc.waitReturned.Load() {
		t.Fatal("expected hung worker Wait to still be blocked at timeout return")
	}

	mu.Lock()
	records := append([]uncworker.UnreapedRecord(nil), unreaped...)
	mu.Unlock()
	if len(records) != 1 {
		t.Fatalf("unreaped records = %d, want 1", len(records))
	}
	if records[0].PID != proc.PID() || records[0].Elapsed != uncworker.DefaultWorkerReapTimeout {
		t.Fatalf("unreaped record = %+v, want pid=%d elapsed=%v", records[0], proc.PID(), uncworker.DefaultWorkerReapTimeout)
	}
	if store.writesAfterClosing != 0 {
		t.Fatalf("writes after window close = %d, want 0", store.writesAfterClosing)
	}
}
