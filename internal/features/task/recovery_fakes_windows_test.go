//go:build windows

package task

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"tenkyu/internal/features/scan"
	"tenkyu/internal/shared/uncworker"
)

const waitLimit = 5 * time.Second

func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(waitLimit)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

// recoveryClock is a fake uncworker.Clock whose timers fire only on Advance.
type recoveryClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*recoveryTimer
}

type recoveryTimer struct {
	clock   *recoveryClock
	c       chan time.Time
	at      time.Time
	d       time.Duration
	stopped bool
	fired   bool
}

func newRecoveryClock() *recoveryClock {
	return &recoveryClock{now: time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)}
}

func (c *recoveryClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *recoveryClock) NewTimer(d time.Duration) uncworker.Timer {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := &recoveryTimer{clock: c, c: make(chan time.Time, 1), at: c.now.Add(d), d: d}
	c.timers = append(c.timers, t)
	return t
}

func (c *recoveryClock) activeTimers(d time.Duration) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, t := range c.timers {
		if !t.stopped && !t.fired && t.d == d {
			n++
		}
	}
	return n
}

func (c *recoveryClock) waitTimer(t *testing.T, d time.Duration) {
	t.Helper()
	waitUntil(t, fmt.Sprintf("timer %s", d), func() bool { return c.activeTimers(d) > 0 })
}

func (c *recoveryClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
	for _, t := range c.timers {
		if t.stopped || t.fired || t.at.After(c.now) {
			continue
		}
		t.fired = true
		t.c <- c.now
	}
}

func (t *recoveryTimer) C() <-chan time.Time { return t.c }

func (t *recoveryTimer) Stop() bool {
	t.clock.mu.Lock()
	defer t.clock.mu.Unlock()
	active := !t.stopped && !t.fired
	t.stopped = true
	return active
}

// childMode controls how the fake UNC child answers a replace request.
type childMode struct {
	stall            bool
	applyBeforeStall bool
	unreapable       bool
}

// fakeChild is an in-memory UNC worker serving the JSON Lines protocol over a local mirror of the WSL root.
type fakeChild struct {
	dir         string
	mode        childMode
	stdinR      *io.PipeReader
	stdinW      *io.PipeWriter
	stdoutR     *io.PipeReader
	stdoutW     *io.PipeWriter
	exited      chan struct{}
	exitOnce    sync.Once
	replaceSeen chan struct{}
	late        chan struct{}
	lateWritten chan error
}

func newFakeChild(dir string, mode childMode) *fakeChild {
	c := &fakeChild{
		dir:         dir,
		mode:        mode,
		exited:      make(chan struct{}),
		replaceSeen: make(chan struct{}, 1),
		late:        make(chan struct{}),
		lateWritten: make(chan error, 1),
	}
	c.stdinR, c.stdinW = io.Pipe()
	c.stdoutR, c.stdoutW = io.Pipe()
	go c.serve()
	return c
}

func (c *fakeChild) PID() int              { return 4242 }
func (c *fakeChild) StartedAt() time.Time  { return time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC) }
func (c *fakeChild) Stdin() io.WriteCloser { return c.stdinW }
func (c *fakeChild) Stdout() io.ReadCloser { return c.stdoutR }
func (c *fakeChild) AssignJob() error      { return nil }
func (c *fakeChild) CloseJob() error       { return nil }
func (c *fakeChild) Close() error          { return nil }
func (c *fakeChild) Wait() error           { <-c.exited; return nil }
func (c *fakeChild) TerminateJob() error   { c.stopByJob(); return nil }
func (c *fakeChild) KillDirect() error     { c.stopByJob(); return nil }
func (c *fakeChild) releaseLateResponse()  { close(c.late) }
func (c *fakeChild) isExited() bool        { return chanClosed(c.exited) }
func (c *fakeChild) reap()                 { c.exit() }
func (c *fakeChild) stopByJob() {
	if !c.mode.unreapable {
		c.exit()
	}
}
func chanClosed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

func (c *fakeChild) exit() {
	c.exitOnce.Do(func() {
		_ = c.stdoutW.Close()
		_ = c.stdinR.Close()
		close(c.exited)
	})
}

func (c *fakeChild) serve() {
	scanner := bufio.NewScanner(c.stdinR)
	scanner.Buffer(make([]byte, 0, 64*1024), uncworker.MaxLineBytes)
	for scanner.Scan() {
		var req uncworker.Request
		if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
			return
		}
		switch req.Op {
		case uncworker.OpInit:
			_ = c.reply(req.ID, uncworker.InitResult{Root: req.Root, ResolvedRoot: req.Root}, nil)
		case uncworker.OpReplace:
			if c.mode.stall {
				var res uncworker.ReplaceResult
				if c.mode.applyBeforeStall {
					res, _ = c.applyReplace(req, true)
				}
				c.replaceSeen <- struct{}{}
				<-c.late
				c.lateWritten <- c.reply(req.ID, res, nil)
				return
			}
			c.replaceSeen <- struct{}{}
			res, perr := c.applyReplace(req, false)
			if perr != nil {
				_ = c.reply(req.ID, nil, perr)
			} else {
				_ = c.reply(req.ID, res, nil)
			}
		case uncworker.OpRead:
			data, perr := c.read(req.RelPath)
			_ = c.reply(req.ID, data, perr)
		default:
			_ = c.reply(req.ID, nil, &uncworker.ProtocolError{Code: uncworker.ErrCodeUnknownOp})
		}
	}
	if !c.mode.unreapable {
		c.exit()
	}
}

func (c *fakeChild) reply(id string, data any, perr *uncworker.ProtocolError) error {
	resp := uncworker.Response{ID: id, End: true, Error: perr}
	if perr == nil && data != nil {
		raw, err := json.Marshal(data)
		if err != nil {
			return err
		}
		resp.Data = raw
	}
	line, err := json.Marshal(resp)
	if err != nil {
		return err
	}
	_, err = c.stdoutW.Write(append(line, '\n'))
	return err
}

func (c *fakeChild) applyReplace(req uncworker.Request, keepMtime bool) (uncworker.ReplaceResult, *uncworker.ProtocolError) {
	path := filepath.Join(c.dir, req.RelPath)
	info, err := os.Stat(path)
	if err != nil {
		return uncworker.ReplaceResult{}, &uncworker.ProtocolError{Code: uncworker.ErrCodeNotFound}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return uncworker.ReplaceResult{}, &uncworker.ProtocolError{Code: uncworker.ErrCodeIOError}
	}
	if scan.ExtractMarkdown(data).Revision != req.Revision || req.MarkerOffset >= int64(len(data)) {
		return uncworker.ReplaceResult{}, &uncworker.ProtocolError{Code: uncworker.ErrCodeConflict, Message: "revision mismatch"}
	}
	mark := byte(' ')
	if req.Done != nil && *req.Done {
		mark = 'x'
	}
	data[req.MarkerOffset] = mark
	if err := os.WriteFile(path, data, info.Mode().Perm()); err != nil {
		return uncworker.ReplaceResult{}, &uncworker.ProtocolError{Code: uncworker.ErrCodeIOError}
	}
	if keepMtime {
		if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
			return uncworker.ReplaceResult{}, &uncworker.ProtocolError{Code: uncworker.ErrCodeIOError}
		}
	}
	after, err := os.Stat(path)
	if err != nil {
		return uncworker.ReplaceResult{}, &uncworker.ProtocolError{Code: uncworker.ErrCodeIOError}
	}
	return uncworker.ReplaceResult{
		RelPath:  req.RelPath,
		Revision: scan.ExtractMarkdown(data).Revision,
		MtimeNS:  after.ModTime().UnixNano(),
		Size:     after.Size(),
		Changed:  true,
	}, nil
}

func (c *fakeChild) read(rel string) (any, *uncworker.ProtocolError) {
	path := filepath.Join(c.dir, rel)
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, &uncworker.ProtocolError{Code: uncworker.ErrCodeIOError}
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, &uncworker.ProtocolError{Code: uncworker.ErrCodeIOError}
	}
	return uncworker.ReadResult{
		RelPath:       rel,
		ContentBase64: base64.StdEncoding.EncodeToString(data),
		Size:          info.Size(),
		MtimeNS:       info.ModTime().UnixNano(),
	}, nil
}

// fakeChildRunner hands out queued children in order and counts starts.
type fakeChildRunner struct {
	mu       sync.Mutex
	dir      string
	queue    []childMode
	children []*fakeChild
	starts   atomic.Int32
}

func (r *fakeChildRunner) enqueue(mode childMode) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.queue = append(r.queue, mode)
}

func (r *fakeChildRunner) Start(string, []string) (uncworker.Process, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.starts.Add(1)
	mode := childMode{}
	if len(r.queue) > 0 {
		mode = r.queue[0]
		r.queue = r.queue[1:]
	}
	child := newFakeChild(r.dir, mode)
	r.children = append(r.children, child)
	return child, nil
}

func (r *fakeChildRunner) last() *fakeChild {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.children[len(r.children)-1]
}

// mirrorOpener serves a scan root from a local directory, standing in for both NTFS and the WSL UNC share.
type mirrorOpener struct {
	dir      string
	mu       sync.Mutex
	failRead map[string]bool
}

func (o *mirrorOpener) setReadFailure(rel string, fail bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.failRead == nil {
		o.failRead = make(map[string]bool)
	}
	o.failRead[strings.ToLower(filepath.ToSlash(rel))] = fail
}

func (o *mirrorOpener) OpenRoot(context.Context, scan.Root) (scan.RootSession, error) {
	return &mirrorSession{opener: o}, nil
}

type mirrorSession struct {
	opener *mirrorOpener
}

func (s *mirrorSession) ListDir(_ context.Context, relDir string) ([]scan.DirEntry, error) {
	entries, err := os.ReadDir(filepath.Join(s.opener.dir, relDir))
	if err != nil {
		return nil, err
	}
	out := make([]scan.DirEntry, 0, len(entries))
	for _, e := range entries {
		info, err := e.Info()
		if err != nil {
			return nil, err
		}
		de := scan.DirEntry{Name: e.Name(), IsDir: e.IsDir()}
		if !e.IsDir() {
			de.Size = info.Size()
			de.MtimeNS = info.ModTime().UnixNano()
		}
		out = append(out, de)
	}
	return out, nil
}

func (s *mirrorSession) ReadFile(_ context.Context, relPath string, _ int64) (scan.FileReadResult, error) {
	s.opener.mu.Lock()
	fail := s.opener.failRead[strings.ToLower(filepath.ToSlash(relPath))]
	s.opener.mu.Unlock()
	if fail {
		return scan.FileReadResult{}, errors.New("injected source read failure")
	}
	path := filepath.Join(s.opener.dir, relPath)
	data, err := os.ReadFile(path)
	if err != nil {
		return scan.FileReadResult{}, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return scan.FileReadResult{}, err
	}
	return scan.FileReadResult{Data: data, Size: info.Size(), MtimeNS: info.ModTime().UnixNano()}, nil
}

func (s *mirrorSession) Close(bool, string) error { return nil }

// faultyCommitStore fails CommitReindex while failCommit is set, simulating a DB fault after the save.
type faultyCommitStore struct {
	DocumentStore
	failCommit atomic.Bool
}

func (s *faultyCommitStore) CommitReindex(ctx context.Context, commit ReindexCommit) error {
	if s.failCommit.Load() {
		return errors.New("injected index commit failure")
	}
	return s.DocumentStore.CommitReindex(ctx, commit)
}

func dbSnapshot(t *testing.T, sqlDB *sql.DB) string {
	t.Helper()
	var b strings.Builder
	queries := []string{
		`SELECT id || '|' || relative_path || '|' || mtime_ns || '|' || size || '|' || revision || '|' || body || '|' || headings_json FROM documents ORDER BY id`,
		`SELECT document_id || '|' || marker_offset || '|' || label || '|' || done FROM tasks ORDER BY document_id, marker_offset`,
		`SELECT 'pending|' || document_id FROM pending_updates ORDER BY document_id`,
	}
	for _, q := range queries {
		rows, err := sqlDB.QueryContext(context.Background(), q)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				t.Fatal(err)
			}
			b.WriteString(line)
			b.WriteByte('\n')
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		_ = rows.Close()
	}
	return b.String()
}
