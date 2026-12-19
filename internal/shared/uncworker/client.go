package uncworker

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"time"

	"tenkyu/internal/shared/pathguard"
)

// ClientOptions configures how a parent spawns, supervises, and reaps a worker.
type ClientOptions struct {
	Runner      Runner
	Clock       Clock
	ExePath     string
	ReapTimeout time.Duration
	OnUnreaped  func(UnreapedRecord)
}

// ScanOptions configures multi-root worker execution with per-root timeouts.
type ScanOptions struct {
	ClientOptions
	RootTimeout time.Duration
}

// RootResult records the outcome of scanning one registered root.
type RootResult struct {
	Root  pathguard.Path
	State ScanState
	Err   error
}

type frame struct {
	resp Response
	err  error
}

// Client manages a single worker child process over JSON Lines stdio pipes.
type Client struct {
	proc        Process
	clock       Clock
	reapTimeout time.Duration
	onUnreaped  func(UnreapedRecord)

	opMu    sync.Mutex
	stateMu sync.RWMutex
	closed  bool
	reached bool

	seq      atomic.Uint64
	stopCh   chan struct{}
	frames   chan frame
	waitDone chan struct{}
	readDone chan struct{}

	stopOnce  sync.Once
	abortOnce sync.Once
	closeOnce sync.Once
}

// StartClient starts a worker, registers it in a kill-on-close Job Object, and sends init.
func StartClient(ctx context.Context, root pathguard.Path, opts ClientOptions) (*Client, error) {
	parsedRoot, err := pathguard.ParsePath(root.Path)
	if err != nil {
		return nil, err
	}
	clock := opts.Clock
	if clock == nil {
		clock = RealClock{}
	}
	runner := opts.Runner
	if runner == nil {
		runner = NewOSRunner(clock)
	}
	reapTimeout := opts.ReapTimeout
	if reapTimeout <= 0 {
		reapTimeout = DefaultWorkerReapTimeout
	}

	proc, err := runner.Start(opts.ExePath, []string{WorkerArg})
	if err != nil {
		return nil, err
	}
	// Bind to the Job Object immediately after Start and before sending init.
	if err := proc.AssignJob(); err != nil {
		cleanupUnassignedProcess(proc, clock, reapTimeout, opts.OnUnreaped)
		return nil, fmt.Errorf("%w: %v", ErrJobAssignFailed, err)
	}

	c := &Client{
		proc:        proc,
		clock:       clock,
		reapTimeout: reapTimeout,
		onUnreaped:  opts.OnUnreaped,
		stopCh:      make(chan struct{}),
		frames:      make(chan frame),
		waitDone:    make(chan struct{}),
		readDone:    make(chan struct{}),
	}
	c.startLoops()

	if err := c.init(ctx, parsedRoot.Path); err != nil {
		_ = c.Abort(abortReason(ctx, "init_failed"))
		return nil, err
	}
	c.stateMu.Lock()
	c.reached = true
	c.stateMu.Unlock()
	return c, nil
}

func cleanupUnassignedProcess(proc Process, clock Clock, reapTimeout time.Duration, onUnreaped func(UnreapedRecord)) {
	stopStart := clock.Now()
	if stdin := proc.Stdin(); stdin != nil {
		_ = stdin.Close()
	}
	_ = proc.KillDirect()
	if stdout := proc.Stdout(); stdout != nil {
		_ = stdout.Close()
	}
	waitDone := make(chan struct{})
	go func() {
		_ = proc.Wait()
		close(waitDone)
	}()

	timer := clock.NewTimer(reapTimeout)
	select {
	case <-waitDone:
		timer.Stop()
		_ = proc.CloseJob()
		_ = proc.Close()
	case <-timer.C():
		if onUnreaped != nil {
			onUnreaped(UnreapedRecord{
				PID:       proc.PID(),
				StartedAt: proc.StartedAt(),
				Reason:    "job_assign_failed",
				Elapsed:   clock.Now().Sub(stopStart),
			})
		}
		_ = proc.CloseJob()
		go func() {
			<-waitDone
			_ = proc.Close()
		}()
	}
}

func (c *Client) startLoops() {
	go func() {
		_ = c.proc.Wait()
		close(c.waitDone)
	}()
	go func() {
		defer close(c.readDone)
		defer close(c.frames)
		br := bufio.NewReaderSize(c.proc.Stdout(), MaxLineBytes)
		for {
			line, err := readLineLimited(br, MaxLineBytes)
			if err != nil {
				c.sendFrame(frame{err: err})
				return
			}
			var resp Response
			if err := json.Unmarshal(line, &resp); err != nil {
				c.sendFrame(frame{err: fmt.Errorf("%w: %v", ErrProtocol, err)})
				return
			}
			if !c.sendFrame(frame{resp: resp}) {
				return
			}
		}
	}()
}

func (c *Client) sendFrame(f frame) bool {
	select {
	case <-c.stopCh:
		return false
	case c.frames <- f:
		return true
	}
}

// Exited is closed once the child process has been reaped by Wait.
func (c *Client) Exited() <-chan struct{} {
	return c.waitDone
}

// Reached reports whether the child confirmed root reachability during init.
func (c *Client) Reached() bool {
	c.stateMu.RLock()
	defer c.stateMu.RUnlock()
	return c.reached
}

func (c *Client) isClosed() bool {
	c.stateMu.RLock()
	defer c.stateMu.RUnlock()
	return c.closed
}

func (c *Client) markStopped() {
	c.stopOnce.Do(func() {
		c.stateMu.Lock()
		c.closed = true
		c.stateMu.Unlock()
		close(c.stopCh)
	})
}

func (c *Client) nextID() string {
	return fmt.Sprintf("req-%d", c.seq.Add(1))
}

func (c *Client) init(ctx context.Context, rootPath string) error {
	var res InitResult
	return c.callUnary(ctx, Request{Op: OpInit, Root: rootPath}, &res)
}

// List streams directory entries for relPath until end or cancellation.
func (c *Client) List(ctx context.Context, relPath string, onEntry func(ListEntry) error) error {
	c.opMu.Lock()
	defer c.opMu.Unlock()

	if err := c.checkReady(ctx); err != nil {
		return err
	}
	req := Request{
		ID:      c.nextID(),
		Op:      OpList,
		RelPath: relPath,
	}
	if err := writeLineLimited(c.proc.Stdin(), req, MaxLineBytes); err != nil {
		_ = c.Abort("write_error")
		return err
	}

	for {
		f, err := c.readNextFrame(ctx)
		if err != nil {
			return err
		}
		if f.resp.ID != req.ID {
			_ = c.Abort("id_mismatch")
			return fmt.Errorf("%w: got %q, want %q", ErrIDMismatch, f.resp.ID, req.ID)
		}
		if f.resp.Error != nil {
			return f.resp.Error
		}
		// Discard late frames (including empty End) if cancellation or abort happened concurrently.
		if ctx.Err() != nil || c.isClosed() {
			if ctx.Err() != nil {
				_ = c.Abort(abortReason(ctx, "cancelled"))
				return ctx.Err()
			}
			return ErrWorkerClosed
		}
		if len(f.resp.Data) > 0 {
			var entry ListEntry
			if err := json.Unmarshal(f.resp.Data, &entry); err != nil {
				_ = c.Abort("invalid_payload")
				return fmt.Errorf("%w: %v", ErrProtocol, err)
			}
			if onEntry != nil {
				if err := onEntry(entry); err != nil {
					_ = c.Abort("callback_error")
					return err
				}
			}
		}
		if f.resp.End {
			return nil
		}
	}
}

// Stat queries metadata and filesystem attributes for relPath.
func (c *Client) Stat(ctx context.Context, relPath string) (StatResult, error) {
	var res StatResult
	err := c.callUnary(ctx, Request{Op: OpStat, RelPath: relPath}, &res)
	return res, err
}

// Read retrieves bounded file bytes for relPath.
func (c *Client) Read(ctx context.Context, relPath string, maxBytes int64) (ReadResult, error) {
	var res ReadResult
	err := c.callUnary(ctx, Request{Op: OpRead, RelPath: relPath, MaxBytes: maxBytes}, &res)
	return res, err
}

// ReadImage collects the chunk frames of one image read up to MaxImageBytes.
func (c *Client) ReadImage(ctx context.Context, relPath string) (ImageReadResult, error) {
	c.opMu.Lock()
	defer c.opMu.Unlock()

	if err := c.checkReady(ctx); err != nil {
		return ImageReadResult{}, err
	}
	req := Request{ID: c.nextID(), Op: OpReadImage, RelPath: relPath}
	if err := writeLineLimited(c.proc.Stdin(), req, MaxLineBytes); err != nil {
		_ = c.Abort("write_error")
		return ImageReadResult{}, err
	}
	var data []byte
	for {
		f, err := c.readNextFrame(ctx)
		if err != nil {
			return ImageReadResult{}, err
		}
		if f.resp.ID != req.ID {
			_ = c.Abort("id_mismatch")
			return ImageReadResult{}, fmt.Errorf("%w: got %q, want %q", ErrIDMismatch, f.resp.ID, req.ID)
		}
		if f.resp.Error != nil {
			return ImageReadResult{}, f.resp.Error
		}
		if ctx.Err() != nil || c.isClosed() {
			if ctx.Err() != nil {
				_ = c.Abort(abortReason(ctx, "cancelled"))
				return ImageReadResult{}, ctx.Err()
			}
			return ImageReadResult{}, ErrWorkerClosed
		}
		var part ReadResult
		if len(f.resp.Data) > 0 {
			if err := json.Unmarshal(f.resp.Data, &part); err != nil {
				_ = c.Abort("invalid_payload")
				return ImageReadResult{}, fmt.Errorf("%w: %v", ErrProtocol, err)
			}
		}
		if f.resp.End {
			return ImageReadResult{Data: data, Size: part.Size, MtimeNS: part.MtimeNS, Truncated: part.Truncated}, nil
		}
		chunk, err := base64.StdEncoding.DecodeString(part.ContentBase64)
		if err != nil || len(data)+len(chunk) > MaxImageBytes {
			_ = c.Abort("invalid_payload")
			return ImageReadResult{}, fmt.Errorf("%w: invalid image chunk", ErrProtocol)
		}
		data = append(data, chunk...)
	}
}

// ReadGitFile retrieves the bounded `.git` file directly under relDir.
func (c *Client) ReadGitFile(ctx context.Context, relDir string) (ReadResult, error) {
	var res ReadResult
	err := c.callUnary(ctx, Request{Op: OpReadGitFile, RelPath: relDir}, &res)
	return res, err
}

// ReadGitConfig retrieves the bounded `.git/config` under relDir when `.git` is a regular directory.
func (c *Client) ReadGitConfig(ctx context.Context, relDir string) (ReadResult, error) {
	var res ReadResult
	err := c.callUnary(ctx, Request{Op: OpReadGitConfig, RelPath: relDir}, &res)
	return res, err
}

// Replace performs a single-byte task check replacement inside the worker.
func (c *Client) Replace(ctx context.Context, req ReplaceRequest) (ReplaceResult, error) {
	var res ReplaceResult
	done := req.Done
	err := c.callUnary(ctx, Request{
		Op:           OpReplace,
		RelPath:      req.RelPath,
		Revision:     req.Revision,
		MarkerOffset: req.MarkerOffset,
		Done:         &done,
	}, &res)
	return res, err
}

// SendRaw writes an arbitrary Request frame for protocol validation tests.
func (c *Client) SendRaw(ctx context.Context, req Request) (Response, error) {
	c.opMu.Lock()
	defer c.opMu.Unlock()

	if err := c.checkReady(ctx); err != nil {
		return Response{}, err
	}
	if req.ID == "" {
		req.ID = c.nextID()
	}
	if err := writeLineLimited(c.proc.Stdin(), req, MaxLineBytes); err != nil {
		_ = c.Abort("write_error")
		return Response{}, err
	}
	f, err := c.readNextFrame(ctx)
	if err != nil {
		return Response{}, err
	}
	if f.resp.ID != req.ID {
		_ = c.Abort("id_mismatch")
		return Response{}, fmt.Errorf("%w: got %q, want %q", ErrIDMismatch, f.resp.ID, req.ID)
	}
	if f.resp.Error != nil {
		return f.resp, f.resp.Error
	}
	return f.resp, nil
}

func (c *Client) callUnary(ctx context.Context, req Request, out any) error {
	c.opMu.Lock()
	defer c.opMu.Unlock()

	if err := c.checkReady(ctx); err != nil {
		return err
	}
	req.ID = c.nextID()
	if err := writeLineLimited(c.proc.Stdin(), req, MaxLineBytes); err != nil {
		_ = c.Abort("write_error")
		return err
	}
	f, err := c.readNextFrame(ctx)
	if err != nil {
		return err
	}
	if f.resp.ID != req.ID {
		_ = c.Abort("id_mismatch")
		return fmt.Errorf("%w: got %q, want %q", ErrIDMismatch, f.resp.ID, req.ID)
	}
	if f.resp.Error != nil {
		return f.resp.Error
	}
	if !f.resp.End {
		_ = c.Abort("missing_end")
		return fmt.Errorf("%w: expected end frame", ErrProtocol)
	}
	if ctx.Err() != nil || c.isClosed() {
		if ctx.Err() != nil {
			_ = c.Abort(abortReason(ctx, "cancelled"))
			return ctx.Err()
		}
		return ErrWorkerClosed
	}
	if out != nil && len(f.resp.Data) > 0 {
		if err := json.Unmarshal(f.resp.Data, out); err != nil {
			_ = c.Abort("invalid_payload")
			return fmt.Errorf("%w: %v", ErrProtocol, err)
		}
	}
	return nil
}

func (c *Client) checkReady(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		_ = c.Abort(abortReason(ctx, "cancelled"))
		return err
	}
	if c.isClosed() {
		return ErrWorkerClosed
	}
	return nil
}

func (c *Client) readNextFrame(ctx context.Context) (frame, error) {
	select {
	case <-ctx.Done():
		_ = c.Abort(abortReason(ctx, "cancelled"))
		return frame{}, ctx.Err()
	case <-c.stopCh:
		return frame{}, ErrWorkerClosed
	case f, ok := <-c.frames:
		if !ok {
			_ = c.Abort("unexpected_eof")
			return frame{}, ErrUnexpectedEOF
		}
		if f.err != nil {
			if errors.Is(f.err, io.EOF) {
				_ = c.Abort("unexpected_eof")
				return frame{}, ErrUnexpectedEOF
			}
			_ = c.Abort("read_error")
			return frame{}, f.err
		}
		return f, nil
	}
}

// Close shuts down the worker gracefully by closing stdin, escalating to Abort on timeout.
func (c *Client) Close() error {
	var closeErr error
	c.closeOnce.Do(func() {
		if c.isClosed() {
			return
		}
		c.markStopped()
		if stdin := c.proc.Stdin(); stdin != nil {
			_ = stdin.Close()
		}
		timer := c.clock.NewTimer(c.reapTimeout)
		waitDone := c.waitDone
		readDone := c.readDone
		for waitDone != nil || readDone != nil {
			select {
			case <-waitDone:
				waitDone = nil
			case <-readDone:
				readDone = nil
			case <-timer.C():
				closeErr = c.Abort("close_timeout")
				return
			}
		}
		timer.Stop()
		closeErr = c.proc.Close()
	})
	return closeErr
}

// Abort immediately terminates the worker Job and waits up to WorkerReapTimeout to reap handles.
func (c *Client) Abort(reason string) error {
	var abortErr error
	c.abortOnce.Do(func() {
		c.markStopped()
		stopStart := c.clock.Now()

		closePipesDone := make(chan struct{})
		go func() {
			defer close(closePipesDone)
			if stdin := c.proc.Stdin(); stdin != nil {
				_ = stdin.Close()
			}
			if stdout := c.proc.Stdout(); stdout != nil {
				_ = stdout.Close()
			}
		}()

		if err := c.proc.TerminateJob(); err != nil {
			abortErr = err
		}

		timer := c.clock.NewTimer(c.reapTimeout)
		waitDone := c.waitDone
		readDone := c.readDone
		pipesDone := closePipesDone
		for waitDone != nil || readDone != nil || pipesDone != nil {
			select {
			case <-waitDone:
				waitDone = nil
			case <-readDone:
				readDone = nil
			case <-pipesDone:
				pipesDone = nil
			case <-timer.C():
				if c.onUnreaped != nil {
					c.onUnreaped(UnreapedRecord{
						PID:       c.proc.PID(),
						StartedAt: c.proc.StartedAt(),
						Reason:    reason,
						Elapsed:   c.clock.Now().Sub(stopStart),
					})
				}
				_ = c.proc.CloseJob()
				// Defer final handle close until any remaining OS waits settle.
				go func(w, r, p chan struct{}) {
					if w != nil {
						<-w
					}
					if r != nil {
						<-r
					}
					if p != nil {
						<-p
					}
					_ = c.proc.Close()
				}(waitDone, readDone, pipesDone)
				return
			}
		}
		timer.Stop()
		if err := c.proc.CloseJob(); err != nil && abortErr == nil {
			abortErr = err
		}
		if err := c.proc.Close(); err != nil && abortErr == nil {
			abortErr = err
		}
	})
	return abortErr
}

func abortReason(ctx context.Context, fallback string) string {
	if errors.Is(context.Cause(ctx), ErrRootTimeout) {
		return "root_timeout"
	}
	if ctx.Err() != nil {
		return "context_cancelled"
	}
	return fallback
}

// RunRoots executes fn against one isolated worker per root under RootScanTimeout and parentCtx.
func RunRoots(
	parentCtx context.Context,
	roots []pathguard.Path,
	opts ScanOptions,
	fn func(ctx context.Context, client *Client) error,
) []RootResult {
	clock := opts.Clock
	if clock == nil {
		clock = RealClock{}
		opts.Clock = clock
	}
	rootTimeout := opts.RootTimeout
	if rootTimeout <= 0 {
		rootTimeout = DefaultRootScanTimeout
	}

	results := make([]RootResult, 0, len(roots))
	for _, root := range roots {
		if parentCtx.Err() != nil {
			break
		}
		result := runOneRoot(parentCtx, root, opts, clock, rootTimeout, fn)
		results = append(results, result)
		if parentCtx.Err() != nil {
			break
		}
	}
	return results
}

func runOneRoot(
	parentCtx context.Context,
	root pathguard.Path,
	opts ScanOptions,
	clock Clock,
	rootTimeout time.Duration,
	fn func(ctx context.Context, client *Client) error,
) RootResult {
	rootCtx, rootCancel := context.WithCancelCause(parentCtx)
	timer := clock.NewTimer(rootTimeout)
	timerStop := make(chan struct{})
	timerDone := make(chan struct{})
	go func() {
		defer close(timerDone)
		select {
		case <-timer.C():
			rootCancel(ErrRootTimeout)
		case <-timerStop:
			timer.Stop()
		}
	}()
	defer func() {
		close(timerStop)
		<-timerDone
		rootCancel(nil)
	}()

	client, err := StartClient(rootCtx, root, opts.ClientOptions)
	if err != nil {
		return RootResult{Root: root, State: ScanStateOffline, Err: err}
	}

	var fnErr error
	if fn != nil {
		fnErr = fn(rootCtx, client)
	}
	if fnErr == nil && rootCtx.Err() == nil {
		_ = client.Close()
		return RootResult{Root: root, State: ScanStateReady}
	}

	_ = client.Abort(abortReason(rootCtx, "scan_error"))
	if fnErr == nil {
		fnErr = context.Cause(rootCtx)
	}
	return RootResult{Root: root, State: ScanStatePartial, Err: fnErr}
}
