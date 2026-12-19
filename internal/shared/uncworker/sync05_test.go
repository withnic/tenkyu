package uncworker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"tenkyu/internal/shared/pathguard"
)

func TestTSYNC05_ProtocolSecurityRejections(t *testing.T) {
	t.Run("rejects unknown operation on worker", func(t *testing.T) {
		root := mustParseTestRoot(t, `\\wsl.localhost\Ubuntu\home\dev\proj`)
		clock := newFakeClock(time.Now())
		runner := newFakeRunner(clock, fakeProcessConfig{handler: &stubHandler{}})

		client, err := StartClient(context.Background(), root, ClientOptions{
			Runner: runner,
			Clock:  clock,
		})
		if err != nil {
			t.Fatalf("StartClient: %v", err)
		}
		defer func() { _ = client.Close() }()

		_, err = client.SendRaw(context.Background(), Request{Op: Op("exec_shell")})
		if !errors.Is(err, ErrUnknownOp) {
			t.Fatalf("got err = %v, want ErrUnknownOp", err)
		}
	})

	t.Run("rejects line exceeding 2 MiB on worker and client", func(t *testing.T) {
		// Worker reading > 2 MiB request line.
		oversizedReq := `{"id":"1","op":"init","root":"` + strings.Repeat("a", MaxLineBytes) + `"}` + "\n"
		var out bytes.Buffer
		err := RunWorker(context.Background(), strings.NewReader(oversizedReq), &out, &stubHandler{})
		if !errors.Is(err, ErrLineTooLong) {
			t.Fatalf("RunWorker oversized err = %v, want ErrLineTooLong", err)
		}

		// Client reading > 2 MiB response line.
		clock := newFakeClock(time.Now())
		root := mustParseTestRoot(t, `\\wsl.localhost\Ubuntu\home\dev\proj`)
		runner := newFakeRunner(clock, fakeProcessConfig{
			customWorker: func(_ context.Context, stdin io.Reader, stdout io.Writer) {
				buf := make([]byte, 4096)
				n, _ := stdin.Read(buf)
				var req Request
				_ = json.Unmarshal(bytes.TrimSpace(buf[:n]), &req)
				_ = writeDataResponse(stdout, req.ID, InitResult{Root: req.Root, ResolvedRoot: req.Root}, true)

				n, _ = stdin.Read(buf)
				_ = json.Unmarshal(bytes.TrimSpace(buf[:n]), &req)
				huge := `{"id":"` + req.ID + `","end":true,"data":{"rel_path":"` + strings.Repeat("x", MaxLineBytes) + `"}}` + "\n"
				_, _ = stdout.Write([]byte(huge))
			},
		})
		client, err := StartClient(context.Background(), root, ClientOptions{Runner: runner, Clock: clock})
		if err != nil {
			t.Fatalf("StartClient: %v", err)
		}
		defer func() { _ = client.Abort("cleanup") }()

		_, err = client.Stat(context.Background(), "CORE.md")
		if !errors.Is(err, ErrLineTooLong) {
			t.Fatalf("client Stat oversized err = %v, want ErrLineTooLong", err)
		}
	})

	t.Run("rejects response id mismatch", func(t *testing.T) {
		clock := newFakeClock(time.Now())
		root := mustParseTestRoot(t, `\\wsl.localhost\Ubuntu\home\dev\proj`)
		runner := newFakeRunner(clock, fakeProcessConfig{
			customWorker: func(_ context.Context, stdin io.Reader, stdout io.Writer) {
				buf := make([]byte, 4096)
				n, _ := stdin.Read(buf)
				var req Request
				_ = json.Unmarshal(bytes.TrimSpace(buf[:n]), &req)
				_ = writeDataResponse(stdout, req.ID, InitResult{Root: req.Root, ResolvedRoot: req.Root}, true)

				n, _ = stdin.Read(buf)
				_ = json.Unmarshal(bytes.TrimSpace(buf[:n]), &req)
				_ = writeDataResponse(stdout, "wrong-id", StatResult{RelPath: "CORE.md"}, true)
			},
		})

		client, err := StartClient(context.Background(), root, ClientOptions{Runner: runner, Clock: clock})
		if err != nil {
			t.Fatalf("StartClient: %v", err)
		}
		defer func() { _ = client.Abort("cleanup") }()

		_, err = client.Stat(context.Background(), "CORE.md")
		if !errors.Is(err, ErrIDMismatch) {
			t.Fatalf("Stat err = %v, want ErrIDMismatch", err)
		}
	})

	t.Run("rejects unexpected EOF mid-line and mid-stream", func(t *testing.T) {
		// Mid-line EOF on worker.
		err := RunWorker(context.Background(), strings.NewReader(`{"id":"1","op":"init"`), &bytes.Buffer{}, &stubHandler{})
		if !errors.Is(err, ErrUnexpectedEOF) {
			t.Fatalf("worker partial line err = %v, want ErrUnexpectedEOF", err)
		}

		// Mid-stream EOF before end frame on client List.
		clock := newFakeClock(time.Now())
		root := mustParseTestRoot(t, `\\wsl.localhost\Ubuntu\home\dev\proj`)
		runner := newFakeRunner(clock, fakeProcessConfig{
			customWorker: func(_ context.Context, stdin io.Reader, stdout io.Writer) {
				buf := make([]byte, 4096)
				n, _ := stdin.Read(buf)
				var req Request
				_ = json.Unmarshal(bytes.TrimSpace(buf[:n]), &req)
				_ = writeDataResponse(stdout, req.ID, InitResult{Root: req.Root, ResolvedRoot: req.Root}, true)

				n, _ = stdin.Read(buf)
				_ = json.Unmarshal(bytes.TrimSpace(buf[:n]), &req)
				_ = writeDataResponse(stdout, req.ID, ListEntry{Name: "CORE.md", RelPath: "CORE.md"}, false)
				// Exit without writing End: true.
			},
		})
		client, err := StartClient(context.Background(), root, ClientOptions{Runner: runner, Clock: clock})
		if err != nil {
			t.Fatalf("StartClient: %v", err)
		}
		defer func() { _ = client.Abort("cleanup") }()

		err = client.List(context.Background(), "", nil)
		if !errors.Is(err, ErrUnexpectedEOF) {
			t.Fatalf("client List unexpected EOF err = %v, want ErrUnexpectedEOF", err)
		}
	})

	t.Run("rejects operations before init with zero FS calls", func(t *testing.T) {
		var fsCalls atomic.Int32
		handler := &stubHandler{
			initFn: func(context.Context, pathguard.Path) (InitResult, error) {
				fsCalls.Add(1)
				return InitResult{}, nil
			},
			listFn: func(context.Context, string, func(ListEntry) error) error {
				fsCalls.Add(1)
				return nil
			},
			statFn: func(context.Context, string) (StatResult, error) {
				fsCalls.Add(1)
				return StatResult{}, nil
			},
			readFn: func(context.Context, string, int64) (ReadResult, error) {
				fsCalls.Add(1)
				return ReadResult{}, nil
			},
			replaceFn: func(context.Context, ReplaceRequest) (ReplaceResult, error) {
				fsCalls.Add(1)
				return ReplaceResult{}, nil
			},
		}

		for _, op := range []Op{OpList, OpStat, OpRead, OpReplace} {
			var out bytes.Buffer
			reqLine, _ := json.Marshal(Request{ID: "req-1", Op: op, RelPath: "CORE.md"})
			err := RunWorker(context.Background(), bytes.NewReader(append(reqLine, '\n')), &out, handler)
			if !errors.Is(err, ErrNotInitialized) {
				t.Fatalf("op %s before init: got err=%v, want ErrNotInitialized", op, err)
			}
			var resp Response
			if err := json.Unmarshal(bytes.TrimSpace(out.Bytes()), &resp); err != nil {
				t.Fatalf("unmarshal response for %s: %v", op, err)
			}
			if resp.Error == nil || resp.Error.Code != ErrCodeNotInitialized {
				t.Fatalf("op %s before init response error = %+v, want %s", op, resp.Error, ErrCodeNotInitialized)
			}
		}
		if fsCalls.Load() != 0 {
			t.Fatalf("expected 0 FS calls before init, got %d", fsCalls.Load())
		}
	})

	t.Run("rejects all operations when boundary handler is unconfigured", func(t *testing.T) {
		root := mustParseTestRoot(t, `\\wsl.localhost\Ubuntu\home\dev\proj`)
		reqLine, _ := json.Marshal(Request{ID: "init-1", Op: OpInit, Root: root.Path})
		var out bytes.Buffer
		err := RunWorker(context.Background(), bytes.NewReader(append(reqLine, '\n')), &out, nil)
		if err != nil {
			t.Fatalf("RunWorker returned unexpected loop error: %v", err)
		}
		var resp Response
		if err := json.Unmarshal(bytes.TrimSpace(out.Bytes()), &resp); err != nil {
			t.Fatalf("unmarshal response: %v", err)
		}
		if resp.Error == nil || resp.Error.Code != ErrCodeBoundaryUnconfigured {
			t.Fatalf("response error = %+v, want %s", resp.Error, ErrCodeBoundaryUnconfigured)
		}
	})
}

type countingReader struct {
	r     io.Reader
	count *atomic.Int32
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	if n > 0 {
		c.count.Add(int32(n))
	}
	return n, err
}

func TestTSYNC05_JobAssignFailureStopsDirectlyAndReapsAllHandles(t *testing.T) {
	clock := newFakeClock(time.Now())
	root := mustParseTestRoot(t, `\\wsl.localhost\Ubuntu\home\dev\proj`)

	var fsCalls atomic.Int32
	var receivedBytes atomic.Int32
	handler := &stubHandler{
		initFn: func(context.Context, pathguard.Path) (InitResult, error) {
			fsCalls.Add(1)
			return InitResult{}, nil
		},
	}
	runner := newFakeRunner(clock, fakeProcessConfig{
		assignErr: errors.New("access denied"),
		customWorker: func(ctx context.Context, stdin io.Reader, stdout io.Writer) {
			_ = RunWorker(ctx, &countingReader{r: stdin, count: &receivedBytes}, stdout, handler)
		},
	})

	_, err := StartClient(context.Background(), root, ClientOptions{
		Runner:      runner,
		Clock:       clock,
		ReapTimeout: DefaultWorkerReapTimeout,
	})
	if !errors.Is(err, ErrJobAssignFailed) {
		t.Fatalf("StartClient err = %v, want ErrJobAssignFailed", err)
	}

	proc := runner.started[0]
	if receivedBytes.Load() != 0 {
		t.Fatalf("expected 0 init bytes sent after Job failure, got %d", receivedBytes.Load())
	}
	if fsCalls.Load() != 0 {
		t.Fatalf("expected 0 FS operations after Job failure, got %d", fsCalls.Load())
	}
	if !proc.killedDirect.Load() {
		t.Fatalf("expected KillDirect to be called on Job assignment failure")
	}
	if !proc.stdinW.closed.Load() || !proc.stdoutR.closed.Load() {
		t.Fatalf("expected stdin and stdout pipes to be closed")
	}
	if !proc.jobClosed.Load() || !proc.closed.Load() {
		t.Fatalf("expected Job and process handles to be closed")
	}
	<-proc.waitReturned
}
