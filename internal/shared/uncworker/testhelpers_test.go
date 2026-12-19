package uncworker

import (
	"bytes"
	"context"
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeClock struct {
	mu      sync.Mutex
	now     time.Time
	timers  []*fakeTimer
	timerCh chan time.Duration
}

func newFakeClock(start time.Time) *fakeClock {
	return &fakeClock{
		now:     start,
		timerCh: make(chan time.Duration, 32),
	}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) NewTimer(d time.Duration) Timer {
	c.mu.Lock()
	ft := &fakeTimer{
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

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	now := c.now
	var toFire []*fakeTimer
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

func (c *fakeClock) WaitForTimer(t *testing.T, want time.Duration) {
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

type fakeTimer struct {
	clock    *fakeClock
	deadline time.Time
	ch       chan time.Time
	stopped  bool
	fired    bool
}

func (t *fakeTimer) C() <-chan time.Time {
	return t.ch
}

func (t *fakeTimer) Stop() bool {
	t.clock.mu.Lock()
	defer t.clock.mu.Unlock()
	wasActive := !t.stopped && !t.fired
	t.stopped = true
	return wasActive
}

// pipeStream is a thread-safe byte stream that supports Close() unblocking Read()
// while allowing a test to attempt delayed writes after Wait() returns.
type pipeStream struct {
	mu     sync.Mutex
	cond   *sync.Cond
	buf    bytes.Buffer
	closed bool
}

func newPipeStream() *pipeStream {
	p := &pipeStream{}
	p.cond = sync.NewCond(&p.mu)
	return p
}

func (p *pipeStream) Read(b []byte) (int, error) {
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

func (p *pipeStream) Write(b []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	n, err := p.buf.Write(b)
	p.cond.Broadcast()
	return n, err
}

func (p *pipeStream) Close() error {
	p.mu.Lock()
	p.closed = true
	p.cond.Broadcast()
	p.mu.Unlock()
	return nil
}

type trackingWriter struct {
	inner  io.WriteCloser
	closed atomic.Bool
}

func (w *trackingWriter) Write(p []byte) (int, error) {
	if w.closed.Load() {
		return 0, io.ErrClosedPipe
	}
	return w.inner.Write(p)
}

func (w *trackingWriter) Close() error {
	w.closed.Store(true)
	return w.inner.Close()
}

type trackingReader struct {
	inner  io.ReadCloser
	closed atomic.Bool
}

func (r *trackingReader) Read(p []byte) (int, error) {
	if r.closed.Load() {
		return 0, io.EOF
	}
	return r.inner.Read(p)
}

func (r *trackingReader) Close() error {
	r.closed.Store(true)
	return r.inner.Close()
}

type fakeProcess struct {
	pid       int
	startedAt time.Time
	stdinW    *trackingWriter
	stdinR    io.ReadCloser
	stdoutW   *pipeStream
	stdoutR   *trackingReader

	assignErr       error
	ignoreTerminate bool

	terminated   atomic.Bool
	killedDirect atomic.Bool
	jobClosed    atomic.Bool
	closed       atomic.Bool

	terminatedCh chan struct{}
	termOnce     sync.Once
	releaseWait  chan struct{}
	releaseOnce  sync.Once
	workerDone   chan struct{}
	waitReturned chan struct{}
	waitOnce     sync.Once
	cancelWorker context.CancelFunc
}

type fakeProcessConfig struct {
	pid             int
	startedAt       time.Time
	assignErr       error
	ignoreTerminate bool
	handler         Handler
	customWorker    func(ctx context.Context, stdin io.Reader, stdout io.Writer)
}

func newFakeProcess(cfg fakeProcessConfig) *fakeProcess {
	stdinR, stdinW := io.Pipe()
	stdoutStream := newPipeStream()
	ctx, cancel := context.WithCancel(context.Background())

	fp := &fakeProcess{
		pid:             cfg.pid,
		startedAt:       cfg.startedAt,
		stdinW:          &trackingWriter{inner: stdinW},
		stdinR:          stdinR,
		stdoutW:         stdoutStream,
		stdoutR:         &trackingReader{inner: stdoutStream},
		assignErr:       cfg.assignErr,
		ignoreTerminate: cfg.ignoreTerminate,
		terminatedCh:    make(chan struct{}),
		releaseWait:     make(chan struct{}),
		workerDone:      make(chan struct{}),
		waitReturned:    make(chan struct{}),
		cancelWorker:    cancel,
	}

	go func() {
		defer close(fp.workerDone)
		if cfg.customWorker != nil {
			cfg.customWorker(ctx, stdinR, stdoutStream)
		} else {
			_ = RunWorker(ctx, stdinR, stdoutStream, cfg.handler)
		}
		_ = stdoutStream.Close()
	}()

	return fp
}

func (p *fakeProcess) PID() int              { return p.pid }
func (p *fakeProcess) StartedAt() time.Time  { return p.startedAt }
func (p *fakeProcess) Stdin() io.WriteCloser { return p.stdinW }
func (p *fakeProcess) Stdout() io.ReadCloser { return p.stdoutR }
func (p *fakeProcess) AssignJob() error      { return p.assignErr }
func (p *fakeProcess) CloseJob() error       { p.jobClosed.Store(true); return nil }
func (p *fakeProcess) Close() error {
	p.closed.Store(true)
	_ = p.stdinW.Close()
	_ = p.stdoutR.Close()
	_ = p.CloseJob()
	return nil
}

func (p *fakeProcess) TerminateJob() error {
	p.terminated.Store(true)
	p.termOnce.Do(func() { close(p.terminatedCh) })
	if p.ignoreTerminate {
		return nil
	}
	p.cancelWorker()
	_ = p.stdinR.Close()
	_ = p.stdoutW.Close()
	p.releaseOnce.Do(func() { close(p.releaseWait) })
	return nil
}

func (p *fakeProcess) KillDirect() error {
	p.killedDirect.Store(true)
	p.cancelWorker()
	_ = p.stdinR.Close()
	_ = p.stdoutW.Close()
	p.releaseOnce.Do(func() { close(p.releaseWait) })
	return nil
}

func (p *fakeProcess) Wait() error {
	if p.ignoreTerminate {
		<-p.releaseWait
	}
	<-p.workerDone
	p.waitOnce.Do(func() { close(p.waitReturned) })
	return nil
}

func (p *fakeProcess) Release() {
	p.cancelWorker()
	_ = p.stdinR.Close()
	_ = p.stdoutW.Close()
	p.releaseOnce.Do(func() { close(p.releaseWait) })
}

type fakeRunner struct {
	mu      sync.Mutex
	nextPID int
	clock   Clock
	queue   []fakeProcessConfig
	started []*fakeProcess
}

func newFakeRunner(clock Clock, configs ...fakeProcessConfig) *fakeRunner {
	return &fakeRunner{
		nextPID: 4000,
		clock:   clock,
		queue:   configs,
	}
}

func (r *fakeRunner) Start(_ string, _ []string) (Process, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.queue) == 0 {
		return nil, errors.New("no fake process configured")
	}
	cfg := r.queue[0]
	r.queue = r.queue[1:]
	if cfg.pid == 0 {
		r.nextPID++
		cfg.pid = r.nextPID
	}
	if cfg.startedAt.IsZero() && r.clock != nil {
		cfg.startedAt = r.clock.Now()
	}
	proc := newFakeProcess(cfg)
	r.started = append(r.started, proc)
	return proc, nil
}
