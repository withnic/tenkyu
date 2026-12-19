package scan

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestSYNC01DiffAndDeletableScope(t *testing.T) {
	t.Run("NeedsReindex table", func(t *testing.T) {
		discovered := DiscoveredDocument{
			ProjectID:    "p1",
			RelativePath: "docs/spec.md",
			Size:         128,
			MtimeNS:      1000,
		}
		cases := []struct {
			name       string
			existing   *StoredDocument
			wantReidx  bool
			wantReason string
		}{
			{
				name:       "new document",
				existing:   nil,
				wantReidx:  true,
				wantReason: "new",
			},
			{
				name: "unchanged mtime and size",
				existing: &StoredDocument{
					ID:           1,
					RelativePath: "docs/spec.md",
					MtimeNS:      1000,
					Size:         128,
				},
				wantReidx:  false,
				wantReason: "unchanged",
			},
			{
				name: "pending update forces reindex even when mtime and size match",
				existing: &StoredDocument{
					ID:            1,
					RelativePath:  "docs/spec.md",
					MtimeNS:       1000,
					Size:          128,
					PendingUpdate: true,
				},
				wantReidx:  true,
				wantReason: "pending_update",
			},
			{
				name: "mtime changed",
				existing: &StoredDocument{
					ID:           1,
					RelativePath: "docs/spec.md",
					MtimeNS:      999,
					Size:         128,
				},
				wantReidx:  true,
				wantReason: "mtime_changed",
			},
			{
				name: "size changed",
				existing: &StoredDocument{
					ID:           1,
					RelativePath: "docs/spec.md",
					MtimeNS:      1000,
					Size:         129,
				},
				wantReidx:  true,
				wantReason: "size_changed",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				gotReidx, gotReason := NeedsReindex(discovered, tc.existing)
				if gotReidx != tc.wantReidx || gotReason != tc.wantReason {
					t.Fatalf("NeedsReindex() = (%v, %q), want (%v, %q)", gotReidx, gotReason, tc.wantReidx, tc.wantReason)
				}
			})
		}
	})

	t.Run("IsDirDeletable table", func(t *testing.T) {
		winRoot := Root{Path: `D:\work`, Environment: EnvironmentWindows, Key: `d:\work`}
		wslRoot := Root{Path: `\\wsl.localhost\Ubuntu\home\dev\work`, Environment: EnvironmentWSL2, Key: `\\wsl.localhost\ubuntu\home\dev\work`}

		cases := []struct {
			name      string
			relDir    string
			discovery RootDiscovery
			want      bool
		}{
			{
				name:   "offline root never allows deletion",
				relDir: "projA/docs",
				discovery: RootDiscovery{
					Root:    winRoot,
					State:   ScanStateOffline,
					Reached: false,
				},
				want: false,
			},
			{
				name:   "ready root allows deletion everywhere",
				relDir: "projA/docs",
				discovery: RootDiscovery{
					Root:          winRoot,
					State:         ScanStateReady,
					Reached:       true,
					CompletedDirs: []string{""},
				},
				want: true,
			},
			{
				name:   "partial localized ReadDir failure allows completed sibling",
				relDir: "projA/docs",
				discovery: RootDiscovery{
					Root:           winRoot,
					State:          ScanStatePartial,
					Reached:        true,
					CompletedDirs:  []string{"", "projA", "projA/docs"},
					IncompleteDirs: []string{"projB"},
					Failures:       []DiscoveryFailure{{Scope: "projB", Kind: FailureReadDir}},
				},
				want: true,
			},
			{
				name:   "partial localized ReadDir failure allows deleted child under completed parent",
				relDir: "projA/docs/removed",
				discovery: RootDiscovery{
					Root:           winRoot,
					State:          ScanStatePartial,
					Reached:        true,
					CompletedDirs:  []string{"", "projA", "projA/docs"},
					IncompleteDirs: []string{"projB"},
					Failures:       []DiscoveryFailure{{Scope: "projB", Kind: FailureReadDir}},
				},
				want: true,
			},
			{
				name:   "partial localized ReadDir failure protects failed directory",
				relDir: "projB",
				discovery: RootDiscovery{
					Root:           winRoot,
					State:          ScanStatePartial,
					Reached:        true,
					CompletedDirs:  []string{"", "projA", "projA/docs"},
					IncompleteDirs: []string{"projB"},
					Failures:       []DiscoveryFailure{{Scope: "projB", Kind: FailureReadDir}},
				},
				want: false,
			},
			{
				name:   "partial localized ReadDir failure protects descendants of failed directory",
				relDir: "projB/docs/deep",
				discovery: RootDiscovery{
					Root:           winRoot,
					State:          ScanStatePartial,
					Reached:        true,
					CompletedDirs:  []string{"", "projA", "projA/docs"},
					IncompleteDirs: []string{"projB"},
					Failures:       []DiscoveryFailure{{Scope: "projB", Kind: FailureReadDir}},
				},
				want: false,
			},
			{
				name:   "timeout protects queued incomplete dirs while allowing completed dirs",
				relDir: "projC/docs",
				discovery: RootDiscovery{
					Root:           winRoot,
					State:          ScanStatePartial,
					Reached:        true,
					CompletedDirs:  []string{"", "projA", "projA/docs"},
					IncompleteDirs: []string{"projB", "projC"},
					Failures:       []DiscoveryFailure{{Scope: "projB", Kind: FailureTimeout}},
				},
				want: false,
			},
			{
				name:   "timeout without IncompleteDirs fails closed for non-completed dir",
				relDir: "projC/docs",
				discovery: RootDiscovery{
					Root:          winRoot,
					State:         ScanStatePartial,
					Reached:       true,
					CompletedDirs: []string{"", "projA"},
					Failures:      []DiscoveryFailure{{Scope: "projB", Kind: FailureTimeout}},
				},
				want: false,
			},
			{
				name:   "timeout without IncompleteDirs allows explicitly completed dir",
				relDir: "projA",
				discovery: RootDiscovery{
					Root:          winRoot,
					State:         ScanStatePartial,
					Reached:       true,
					CompletedDirs: []string{"", "projA"},
					Failures:      []DiscoveryFailure{{Scope: "projB", Kind: FailureTimeout}},
				},
				want: true,
			},
			{
				name:   "windows matches completed and incomplete case-insensitively",
				relDir: "ProjB/Docs",
				discovery: RootDiscovery{
					Root:           winRoot,
					State:          ScanStatePartial,
					Reached:        true,
					CompletedDirs:  []string{"", "proja"},
					IncompleteDirs: []string{"projb"},
					Failures:       []DiscoveryFailure{{Scope: "projb", Kind: FailureReadDir}},
				},
				want: false,
			},
			{
				name:   "wsl2 preserves case when matching incomplete scope",
				relDir: "ProjB/Docs",
				discovery: RootDiscovery{
					Root:           wslRoot,
					State:          ScanStatePartial,
					Reached:        true,
					CompletedDirs:  []string{""},
					IncompleteDirs: []string{"projb"},
					Failures:       []DiscoveryFailure{{Scope: "projb", Kind: FailureReadDir}},
				},
				want: true,
			},
			{
				name:   "dir in both CompletedDirs and IncompleteDirs fails closed",
				relDir: "projB",
				discovery: RootDiscovery{
					Root:           winRoot,
					State:          ScanStatePartial,
					Reached:        true,
					CompletedDirs:  []string{"", "projB"},
					IncompleteDirs: []string{"projB"},
				},
				want: false,
			},
			{
				name:   "dir in both CompletedDirs and Failures scope fails closed",
				relDir: "projB",
				discovery: RootDiscovery{
					Root:          winRoot,
					State:         ScanStatePartial,
					Reached:       true,
					CompletedDirs: []string{"", "projB"},
					Failures:      []DiscoveryFailure{{Scope: "projB", Kind: FailureReadDir}},
				},
				want: false,
			},
			{
				name:   "completed child under incomplete ancestor fails closed",
				relDir: "projB/docs",
				discovery: RootDiscovery{
					Root:           winRoot,
					State:          ScanStatePartial,
					Reached:        true,
					CompletedDirs:  []string{"", "projB/docs"},
					IncompleteDirs: []string{"projB"},
				},
				want: false,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if got := IsDirDeletable(tc.relDir, tc.discovery); got != tc.want {
					t.Fatalf("IsDirDeletable(%q) = %v, want %v", tc.relDir, got, tc.want)
				}
			})
		}
	})

	t.Run("PlanRootSync handles ready partial and offline roots", func(t *testing.T) {
		winRoot := Root{Path: `D:\work`, Environment: EnvironmentWindows, Key: `d:\work`}
		projAPath, projAKey := ProjectPathAndKey(winRoot, "projA")
		projAID := ProjectID(EnvironmentWindows, projAKey)
		_, projBKey := ProjectPathAndKey(winRoot, "projB")
		projBID := ProjectID(EnvironmentWindows, projBKey)
		_, projCKey := ProjectPathAndKey(winRoot, "projC")
		projCID := ProjectID(EnvironmentWindows, projCKey)

		snapshot := StoredRootSnapshot{
			Exists: true,
			Root:   winRoot,
			Projects: []StoredProject{
				{
					ID:       projAID,
					PathKey:  projAKey,
					RootPath: projAPath,
					Worktrees: []StoredWorktree{{
						ID:               1,
						PathKey:          projAKey,
						RootPath:         projAPath,
						IsRepresentative: true,
						Documents: []StoredDocument{
							{ID: 1, ProjectID: projAID, RelativePath: "README.md", MtimeNS: 100, Size: 50},
							{ID: 2, ProjectID: projAID, RelativePath: "docs/changed.md", MtimeNS: 100, Size: 50},
							{ID: 3, ProjectID: projAID, RelativePath: "docs/deleted.md", MtimeNS: 100, Size: 50},
						},
					}},
				},
				{
					ID:      projBID,
					PathKey: projBKey,
				},
				{
					ID:      projCID,
					PathKey: projCKey,
				},
			},
		}

		offlinePlan := PlanRootSync(RootDiscovery{Root: winRoot, State: ScanStateOffline, Reached: false}, snapshot)
		if offlinePlan.Reached || offlinePlan.State != ScanStateOffline || len(offlinePlan.Projects) != 0 {
			t.Fatalf("offlinePlan = %+v", offlinePlan)
		}

		discovery := RootDiscovery{
			Root:    winRoot,
			State:   ScanStatePartial,
			Reached: true,
			Projects: []DiscoveredProject{
				{
					ID:       projAID,
					RootPath: projAPath,
					PathKey:  projAKey,
					RelPath:  "projA",
					Documents: []DiscoveredDocument{
						{ProjectID: projAID, RelativePath: "README.md", MtimeNS: 100, Size: 50},
						{ProjectID: projAID, RelativePath: "docs/changed.md", MtimeNS: 200, Size: 55},
						{ProjectID: projAID, RelativePath: "docs/new.md", MtimeNS: 300, Size: 60},
					},
				},
			},
			CompletedDirs:  []string{"", "projA", "projA/docs"},
			IncompleteDirs: []string{"projB"},
			Failures:       []DiscoveryFailure{{Scope: "projB", Kind: FailureReadDir}},
		}

		plan := PlanRootSync(discovery, snapshot)
		if len(plan.Projects) != 2 {
			t.Fatalf("len(plan.Projects) = %d, want 2 (projA update + projC delete, projB preserved)", len(plan.Projects))
		}
		if plan.Projects[0].ProjectID != projAID || plan.Projects[0].Delete {
			t.Fatalf("plan.Projects[0] = %+v", plan.Projects[0])
		}
		actions := make(map[string]DocumentAction)
		if len(plan.Projects[0].Worktrees) != 1 {
			t.Fatalf("worktrees = %+v, want the single unnamed worktree", plan.Projects[0].Worktrees)
		}
		for _, d := range plan.Projects[0].Worktrees[0].Documents {
			actions[d.RelativePath] = d.Action
		}
		if actions["README.md"] != DocumentActionKeep ||
			actions["docs/changed.md"] != DocumentActionReindex ||
			actions["docs/new.md"] != DocumentActionReindex ||
			actions["docs/deleted.md"] != DocumentActionDelete {
			t.Fatalf("unexpected actions: %+v", actions)
		}
		if plan.Projects[1].ProjectID != projCID || !plan.Projects[1].Delete {
			t.Fatalf("plan.Projects[1] = %+v, want projCID Delete=true", plan.Projects[1])
		}
	})

	t.Run("DocumentLocker serializes per document and orders LockMany", func(t *testing.T) {
		locker := NewDocumentLocker()
		k1 := DocumentKey{ProjectID: "p1", RelativePath: "a.md"}
		k2 := DocumentKey{ProjectID: "p1", RelativePath: "b.md"}

		var active atomic.Int32
		var maxActive atomic.Int32
		var wg sync.WaitGroup
		for range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				unlock := locker.Lock(k1)
				cur := active.Add(1)
				for {
					prev := maxActive.Load()
					if cur <= prev || maxActive.CompareAndSwap(prev, cur) {
						break
					}
				}
				time.Sleep(time.Millisecond)
				active.Add(-1)
				unlock()
				unlock()
			}()
		}
		wg.Wait()
		if maxActive.Load() != 1 {
			t.Fatalf("max concurrent holders for same key = %d, want 1", maxActive.Load())
		}

		// Opposite key orders in LockMany must not deadlock.
		var manyWG sync.WaitGroup
		for i := range 10 {
			manyWG.Add(1)
			go func(idx int) {
				defer manyWG.Done()
				keys := []DocumentKey{k1, k2, k1}
				if idx%2 == 1 {
					keys = []DocumentKey{k2, k1}
				}
				unlock := locker.LockMany(keys)
				unlock()
			}(i)
		}
		manyWG.Wait()

		locker.mu.Lock()
		remaining := len(locker.entries)
		locker.mu.Unlock()
		if remaining != 0 {
			t.Fatalf("locker leaked %d entries after unlock", remaining)
		}
	})

	t.Run("NewDocumentKey normalizes per environment", func(t *testing.T) {
		winA := NewDocumentKey("p1", "Docs/README.md", EnvironmentWindows)
		winB := NewDocumentKey("p1", `docs\readme.md`, EnvironmentWindows)
		if winA != winB {
			t.Fatalf("Windows DocumentKey mismatch: %+v vs %+v", winA, winB)
		}
		wslA := NewDocumentKey("p1", "Docs/README.md", EnvironmentWSL2)
		wslB := NewDocumentKey("p1", "docs/readme.md", EnvironmentWSL2)
		if wslA == wslB {
			t.Fatalf("WSL2 DocumentKey unexpectedly folded case: %+v", wslA)
		}
	})
}
