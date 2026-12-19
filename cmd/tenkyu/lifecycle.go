package main

import (
	"context"
	"errors"
	"sync"

	"tenkyu/internal/features/scan"
)

type appLifecycle struct {
	parentCtx    context.Context
	cancel       context.CancelFunc
	runScan      func(ctx context.Context) (scan.ScanResult, error)
	onScanError  func(error)
	mu           sync.Mutex
	shuttingDown bool
	wg           sync.WaitGroup
	shutdownOnce sync.Once
}

func newAppLifecycle(
	parent context.Context,
	runScan func(ctx context.Context) (scan.ScanResult, error),
	onScanError func(error),
) *appLifecycle {
	if parent == nil {
		parent = context.Background()
	}
	parentCtx, cancel := context.WithCancel(parent)
	return &appLifecycle{
		parentCtx:   parentCtx,
		cancel:      cancel,
		runScan:     runScan,
		onScanError: onScanError,
	}
}

// StartStartupScan launches the initial incremental scan in the background.
func (l *appLifecycle) StartStartupScan() {
	if l == nil || l.runScan == nil {
		return
	}
	l.mu.Lock()
	if l.shuttingDown {
		l.mu.Unlock()
		return
	}
	l.wg.Add(1)
	l.mu.Unlock()

	go func() {
		defer l.wg.Done()
		if _, err := l.runScan(l.parentCtx); err != nil && !errors.Is(err, context.Canceled) {
			if l.onScanError != nil {
				l.onScanError(err)
			}
		}
	}()
}

// TriggerScan executes or coalesces a scan under the application parent context.
func (l *appLifecycle) TriggerScan(ctx context.Context) (scan.ScanResult, error) {
	if l == nil || l.runScan == nil {
		return scan.ScanResult{}, errors.New("scan lifecycle is not initialized")
	}
	if err := ctx.Err(); err != nil {
		return scan.ScanResult{}, err
	}
	l.mu.Lock()
	if l.shuttingDown {
		l.mu.Unlock()
		return scan.ScanResult{}, context.Canceled
	}
	l.wg.Add(1)
	l.mu.Unlock()
	defer l.wg.Done()

	return l.runScan(l.parentCtx)
}

// HandleWindowClosing cancels active scans and waits for child cleanup on window close.
func (l *appLifecycle) HandleWindowClosing() {
	l.Shutdown()
}

// Shutdown cancels the parent context once and waits for active scans to finish.
func (l *appLifecycle) Shutdown() {
	if l == nil {
		return
	}
	l.shutdownOnce.Do(func() {
		l.mu.Lock()
		l.shuttingDown = true
		l.mu.Unlock()
		l.cancel()
		l.wg.Wait()
	})
}
