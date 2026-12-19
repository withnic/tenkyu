package scan

import (
	"context"
	"errors"
	"sync"
)

// Service holds the validated configuration snapshot, scan coordination, and document lock table.
type Service struct {
	mu        sync.RWMutex
	config    Config
	configErr error
	locker    *DocumentLocker
	updates   *UpdateTracker

	runMu     sync.Mutex
	activeRun *activeScan
}

type activeScan struct {
	done   chan struct{}
	joined chan struct{}
	result ScanResult
	err    error
}

// NewService builds a scan service. A configuration error disables scanning
// and editing while leaving existing indexed data readable.
func NewService(config Config, configErr error) *Service {
	return &Service{
		config:    cloneConfig(config),
		configErr: configErr,
		locker:    NewDocumentLocker(),
		updates:   NewUpdateTracker(),
	}
}

func cloneConfig(config Config) Config {
	copied := config
	copied.Roots = append([]Root(nil), config.Roots...)
	return copied
}

// Config returns a copy of the validated configuration snapshot.
func (s *Service) Config() Config {
	if s == nil {
		return Config{}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return cloneConfig(s.config)
}

// ConfigError returns the reason scanning is disabled, if any.
func (s *Service) ConfigError() error {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.configErr
}

// ScanAllowed reports whether startup and manual scans may run.
func (s *Service) ScanAllowed() bool {
	if s == nil {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.configErr == nil
}

// EditAllowed reports whether task editing may run under the current configuration.
func (s *Service) EditAllowed() bool {
	if s == nil {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.configErr == nil
}

// Locker returns the shared per-document update lock manager.
func (s *Service) Locker() *DocumentLocker {
	if s == nil {
		return nil
	}
	return s.locker
}

// UpdateTracker returns the shared tracker of in-flight and unreaped source writes.
func (s *Service) UpdateTracker() *UpdateTracker {
	if s == nil {
		return nil
	}
	return s.updates
}

// ApplyConfig applies a reloaded config snapshot, removing unregistered roots only when valid.
func (s *Service) ApplyConfig(ctx context.Context, cfg Config, cfgErr error, store IndexStore) (int64, error) {
	if s == nil {
		return 0, errors.New("scan service is nil")
	}
	if cfgErr != nil {
		s.mu.Lock()
		s.configErr = cfgErr
		s.mu.Unlock()
		return 0, nil
	}

	var deleted int64
	if store != nil {
		activeKeys := make([]string, len(cfg.Roots))
		for i, r := range cfg.Roots {
			activeKeys[i] = r.Key
		}
		docKeys, err := store.ListDocumentKeysForUnregisteredRoots(ctx, activeKeys)
		if err != nil {
			return 0, err
		}
		unlock := s.locker.LockMany(docKeys)
		deleted, err = store.DeleteUnregisteredRoots(ctx, activeKeys)
		unlock()
		if err != nil {
			return 0, err
		}
	}

	s.mu.Lock()
	s.config = cloneConfig(cfg)
	s.configErr = nil
	s.mu.Unlock()
	return deleted, nil
}

// Discover enumerates all configured roots when scanning is allowed.
func (s *Service) Discover(ctx context.Context, opener RootOpener, opts DiscoverOptions) ([]RootDiscovery, error) {
	if !s.ScanAllowed() {
		if err := s.ConfigError(); err != nil {
			return nil, err
		}
		return nil, errors.New("scan is disabled")
	}
	return DiscoverRoots(ctx, s.Config().Roots, opener, opts), nil
}

// SyncConfiguredRoots discovers and commits index updates for all configured roots.
func (s *Service) SyncConfiguredRoots(
	ctx context.Context,
	opener RootOpener,
	store IndexStore,
	discoverOpts DiscoverOptions,
	syncOpts SyncOptions,
) ([]RootSyncResult, error) {
	if !s.ScanAllowed() {
		if err := s.ConfigError(); err != nil {
			return nil, err
		}
		return nil, errors.New("scan is disabled")
	}
	if syncOpts.Locker == nil {
		syncOpts.Locker = s.locker
	}
	if syncOpts.Updates == nil {
		syncOpts.Updates = s.updates
	}
	roots := s.Config().Roots
	results := make([]RootSyncResult, 0, len(roots))
	for _, root := range roots {
		if err := ctx.Err(); err != nil {
			return results, err
		}
		res, err := DiscoverAndSyncRoot(ctx, root, opener, store, discoverOpts, syncOpts)
		if err != nil {
			return results, err
		}
		results = append(results, res)
	}
	return results, nil
}

// RunScan coalesces concurrent scan requests, reloads config, syncs roots, and emits M-SCAN metrics.
func (s *Service) RunScan(ctx context.Context, opts RunOptions) (ScanResult, error) {
	if s == nil {
		return ScanResult{}, errors.New("scan service is nil")
	}

	s.runMu.Lock()
	if s.activeRun != nil {
		run := s.activeRun
		select {
		case run.joined <- struct{}{}:
		default:
		}
		s.runMu.Unlock()
		select {
		case <-run.done:
			res := cloneScanResult(run.result)
			res.Joined = true
			return res, run.err
		case <-ctx.Done():
			return ScanResult{}, ctx.Err()
		}
	}
	run := &activeScan{
		done:   make(chan struct{}),
		joined: make(chan struct{}, 1),
	}
	s.activeRun = run
	s.runMu.Unlock()

	var (
		res ScanResult
		err error
	)
	defer func() {
		s.runMu.Lock()
		run.result = cloneScanResult(res)
		run.err = err
		if s.activeRun == run {
			s.activeRun = nil
		}
		s.runMu.Unlock()
		close(run.done)
	}()

	res, err = s.executeScan(ctx, opts)
	return cloneScanResult(res), err
}

func (s *Service) executeScan(ctx context.Context, opts RunOptions) (ScanResult, error) {
	clock := opts.Discover.Clock
	if clock == nil {
		clock = opts.Sync.Clock
	}
	if clock == nil {
		clock = RealClock{}
	}
	opts.Discover.Clock = clock
	opts.Sync.Clock = clock

	startedAt := clock.Now()
	if opts.OnMetricEvent != nil {
		opts.OnMetricEvent(ScanMetricEvent{
			Event:     "scan_start",
			Timestamp: startedAt,
		})
	}

	var (
		deletedRoots   int64
		configReloaded bool
	)
	if opts.ConfigLoader != nil {
		configReloaded = true
		cfg, cfgErr := opts.ConfigLoader()
		var applyErr error
		deletedRoots, applyErr = s.ApplyConfig(ctx, cfg, cfgErr, opts.Store)
		if applyErr != nil {
			return ScanResult{ConfigReloaded: true}, applyErr
		}
		if cfgErr != nil {
			return ScanResult{ConfigReloaded: true}, cfgErr
		}
	}

	if !s.ScanAllowed() {
		if err := s.ConfigError(); err != nil {
			return ScanResult{DeletedRoots: deletedRoots, ConfigReloaded: configReloaded}, err
		}
		return ScanResult{DeletedRoots: deletedRoots, ConfigReloaded: configReloaded}, errors.New("scan is disabled")
	}

	if opts.Sync.Locker == nil {
		opts.Sync.Locker = s.locker
	}
	if opts.Sync.Updates == nil {
		opts.Sync.Updates = s.updates
	}

	roots := s.Config().Roots
	results := make([]RootSyncResult, 0, len(roots))
	gitByProject := make(map[string]int)
	reparsedDocs := 0
	gitTotal := 0

	for _, root := range roots {
		if err := ctx.Err(); err != nil {
			return ScanResult{
				Roots:          results,
				DeletedRoots:   deletedRoots,
				ConfigReloaded: configReloaded,
			}, err
		}
		res, err := DiscoverAndSyncRoot(ctx, root, opts.Opener, opts.Store, opts.Discover, opts.Sync)
		if err != nil {
			return ScanResult{
				Roots:          results,
				DeletedRoots:   deletedRoots,
				ConfigReloaded: configReloaded,
			}, err
		}
		results = append(results, res)
		reparsedDocs += res.ReparsedDocs
		gitTotal += res.GitInvocationsTotal
		for projID, count := range res.GitInvocationsByProject {
			gitByProject[projID] += count
		}
	}

	committedAt := clock.Now()
	duration := committedAt.Sub(startedAt)
	metrics := ScanMetrics{
		StartedAt:               startedAt,
		CommittedAt:             committedAt,
		Duration:                duration,
		ReparsedDocs:            reparsedDocs,
		GitInvocationsTotal:     gitTotal,
		GitInvocationsByProject: gitByProject,
	}
	if opts.OnMetricEvent != nil {
		opts.OnMetricEvent(ScanMetricEvent{
			Event:                   "scan_commit",
			Timestamp:               committedAt,
			Duration:                duration,
			ReparsedDocs:            reparsedDocs,
			GitInvocationsTotal:     gitTotal,
			GitInvocationsByProject: cloneIntMap(gitByProject),
		})
	}

	return ScanResult{
		Roots:          results,
		DeletedRoots:   deletedRoots,
		Metrics:        metrics,
		ConfigReloaded: configReloaded,
	}, nil
}

func cloneScanResult(in ScanResult) ScanResult {
	out := in
	if in.Roots != nil {
		out.Roots = make([]RootSyncResult, len(in.Roots))
		for i, r := range in.Roots {
			cloned := r
			cloned.GitInvocationsByProject = cloneIntMap(r.GitInvocationsByProject)
			cloned.Failures = append([]DiscoveryFailure(nil), r.Failures...)
			cloned.Warnings = append([]DiscoveryWarning(nil), r.Warnings...)
			out.Roots[i] = cloned
		}
	}
	out.Metrics.GitInvocationsByProject = cloneIntMap(in.Metrics.GitInvocationsByProject)
	return out
}

func cloneIntMap(in map[string]int) map[string]int {
	if in == nil {
		return nil
	}
	out := make(map[string]int, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
