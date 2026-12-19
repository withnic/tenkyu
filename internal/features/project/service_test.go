package project

import (
	"context"
	"strings"
	"testing"
	"time"

	"tenkyu/internal/features/scan"
)

type stubRepo struct {
	roots    []RootRecord
	projects []ProjectRecord
	docs     map[string][]DocumentRecord
}

func (r *stubRepo) ListRoots(context.Context) ([]RootRecord, error) {
	return r.roots, nil
}

func (r *stubRepo) ListProjects(context.Context) ([]ProjectRecord, error) {
	return r.projects, nil
}

func (r *stubRepo) GetProject(_ context.Context, id string) (ProjectRecord, bool, error) {
	for _, p := range r.projects {
		if p.ID == id {
			return p, true, nil
		}
	}
	return ProjectRecord{}, false, nil
}

func (r *stubRepo) ListWorktrees(context.Context, string) ([]WorktreeRecord, error) {
	return []WorktreeRecord{{IsRepresentative: true}}, nil
}

func (r *stubRepo) ListProjectDocuments(_ context.Context, projectID, _ string) ([]DocumentRecord, error) {
	return r.docs[projectID], nil
}

func intPtr(v int) *int                                        { return &v }
func int64Ptr(v int64) *int64                                  { return &v }
func strPtr(v string) *string                                  { return &v }
func reasonPtr(v scan.GitMissingReason) *scan.GitMissingReason { return &v }

func TestTProj01_ProgressStatusAndGitMissingReason(t *testing.T) {
	t.Run("progress rounding, zero tasks, and clamping", func(t *testing.T) {
		tests := []struct {
			name          string
			completed     int
			total         int
			wantCompleted int
			wantTotal     int
			wantPct       *int
		}{
			{name: "zero tasks", completed: 0, total: 0, wantCompleted: 0, wantTotal: 0, wantPct: nil},
			{name: "one third rounds down", completed: 1, total: 3, wantCompleted: 1, wantTotal: 3, wantPct: intPtr(33)},
			{name: "two thirds rounds up", completed: 2, total: 3, wantCompleted: 2, wantTotal: 3, wantPct: intPtr(67)},
			{name: "half rounds up", completed: 1, total: 2, wantCompleted: 1, wantTotal: 2, wantPct: intPtr(50)},
			{name: "all done", completed: 4, total: 4, wantCompleted: 4, wantTotal: 4, wantPct: intPtr(100)},
			{name: "clamps negative and overflow", completed: 5, total: 3, wantCompleted: 3, wantTotal: 3, wantPct: intPtr(100)},
			{name: "clamps negative", completed: -2, total: 4, wantCompleted: 0, wantTotal: 4, wantPct: intPtr(0)},
		}
		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				gotDone, gotTotal, gotPct := ComputeProgress(tc.completed, tc.total)
				if gotDone != tc.wantCompleted || gotTotal != tc.wantTotal {
					t.Fatalf("counts = (%d,%d), want (%d,%d)", gotDone, gotTotal, tc.wantCompleted, tc.wantTotal)
				}
				switch {
				case tc.wantPct == nil && gotPct != nil:
					t.Fatalf("pct = %d, want nil", *gotPct)
				case tc.wantPct != nil && (gotPct == nil || *gotPct != *tc.wantPct):
					t.Fatalf("pct = %v, want %d", gotPct, *tc.wantPct)
				}
			})
		}
	})

	t.Run("offline status priority over active and idle", func(t *testing.T) {
		if got := ComputeStatus(scan.ScanStateOffline, 0, 5); got != ProjectStatusOffline {
			t.Fatalf("offline with open tasks = %q, want %q", got, ProjectStatusOffline)
		}
		if got := ComputeStatus(scan.ScanStateOffline, 0, 0); got != ProjectStatusOffline {
			t.Fatalf("offline with zero tasks = %q, want %q", got, ProjectStatusOffline)
		}
		if got := ComputeStatus(scan.ScanStateReady, 2, 5); got != ProjectStatusActive {
			t.Fatalf("ready with open tasks = %q, want %q", got, ProjectStatusActive)
		}
		if got := ComputeStatus(scan.ScanStatePartial, 1, 2); got != ProjectStatusActive {
			t.Fatalf("partial with open tasks = %q, want %q", got, ProjectStatusActive)
		}
		if got := ComputeStatus(scan.ScanStateReady, 3, 3); got != ProjectStatusIdle {
			t.Fatalf("ready all done = %q, want %q", got, ProjectStatusIdle)
		}
		if got := ComputeStatus(scan.ScanStateReady, 0, 0); got != ProjectStatusIdle {
			t.Fatalf("ready zero tasks = %q, want %q", got, ProjectStatusIdle)
		}
	})

	t.Run("distinguishes worktree_unsupported, uninitialized, wsl, unavailable, and detached HEAD", func(t *testing.T) {
		idWorktree := strings.Repeat("1", 32)
		idUninit := strings.Repeat("2", 32)
		idDetached := strings.Repeat("3", 32)
		idWSL := strings.Repeat("4", 32)
		idUnavailable := strings.Repeat("5", 32)

		ts := time.Date(2026, 12, 13, 9, 30, 0, 0, time.UTC).UnixNano()
		repo := &stubRepo{
			roots: []RootRecord{
				{ID: 1, DisplayPath: `D:\projects`, Environment: scan.EnvironmentWindows, ScanState: scan.ScanStateReady},
				{ID: 2, DisplayPath: `\\wsl.localhost\Ubuntu\home\dev`, Environment: scan.EnvironmentWSL2, ScanState: scan.ScanStateOffline},
			},
			projects: []ProjectRecord{
				{
					ID:               idWorktree,
					RootID:           1,
					RootPath:         `D:\projects\wt`,
					Environment:      scan.EnvironmentWindows,
					RootScanState:    scan.ScanStateReady,
					Name:             "AlphaWorktree",
					TechStack:        []string{"TypeScript", "Go", "Go", " "},
					MaxMtimeNS:       int64Ptr(ts),
					GitMissingReason: reasonPtr(scan.GitMissingWorktreeUnsupported),
					CompletedTasks:   1,
					TotalTasks:       2,
					IndexedAt:        "2026-12-13T09:30:00Z",
				},
				{
					ID:               idUninit,
					RootID:           1,
					RootPath:         `D:\projects\uninit`,
					Environment:      scan.EnvironmentWindows,
					RootScanState:    scan.ScanStateReady,
					Name:             "BetaUninit",
					GitMissingReason: reasonPtr(scan.GitMissingUninitialized),
					CompletedTasks:   0,
					TotalTasks:       0,
					IndexedAt:        "2026-12-13T09:30:00Z",
				},
				{
					ID:            idDetached,
					RootID:        1,
					RootPath:      `D:\projects\detached`,
					Environment:   scan.EnvironmentWindows,
					RootScanState: scan.ScanStateReady,
					Name:          "GammaDetached",
					GitBranch:     nil,
					LastCommitAt:  strPtr("2026-12-12T10:00:00Z"),
					LastCommitMsg: strPtr("detached commit"),
					IndexedAt:     "2026-12-13T09:30:00Z",
				},
				{
					ID:             idWSL,
					RootID:         2,
					RootPath:       `\\wsl.localhost\Ubuntu\home\dev\wslproj`,
					Environment:    scan.EnvironmentWSL2,
					RootScanState:  scan.ScanStateOffline,
					Name:           "DeltaWSL",
					GitBranch:      strPtr("main"),
					CompletedTasks: 1,
					TotalTasks:     4,
					IndexedAt:      "2026-12-13T09:30:00Z",
				},
				{
					ID:               idUnavailable,
					RootID:           1,
					RootPath:         `D:\projects\unavail`,
					Environment:      scan.EnvironmentWindows,
					RootScanState:    scan.ScanStateReady,
					Name:             "EpsilonUnavailable",
					GitMissingReason: reasonPtr(scan.GitMissingUnavailable),
					IndexedAt:        "2026-12-13T09:30:00Z",
				},
			},
		}

		svc := NewService(repo, ServiceOptions{})
		list, err := svc.ListProjects(context.Background())
		if err != nil {
			t.Fatalf("ListProjects: %v", err)
		}
		if len(list.Projects) != 5 {
			t.Fatalf("projects len = %d, want 5", len(list.Projects))
		}

		byID := make(map[string]ProjectSummary, len(list.Projects))
		for _, p := range list.Projects {
			byID[p.ID] = p
		}

		wt := byID[idWorktree]
		if wt.GitMissingReason == nil || *wt.GitMissingReason != scan.GitMissingWorktreeUnsupported {
			t.Fatalf("worktree git_missing_reason = %v, want %q", wt.GitMissingReason, scan.GitMissingWorktreeUnsupported)
		}
		if wt.LastUpdatedAt == nil || *wt.LastUpdatedAt != "2026-12-13T09:30:00Z" {
			t.Fatalf("last_updated_at = %v, want 2026-12-13T09:30:00Z", wt.LastUpdatedAt)
		}
		if len(wt.TechStack) != 2 || wt.TechStack[0] != "Go" || wt.TechStack[1] != "TypeScript" {
			t.Fatalf("tech_stack = %v, want [Go TypeScript]", wt.TechStack)
		}

		uninit := byID[idUninit]
		if uninit.GitMissingReason == nil || *uninit.GitMissingReason != scan.GitMissingUninitialized {
			t.Fatalf("uninit git_missing_reason = %v, want %q", uninit.GitMissingReason, scan.GitMissingUninitialized)
		}
		if uninit.ProgressPercent != nil || uninit.Status != ProjectStatusIdle {
			t.Fatalf("zero-task project = (pct=%v, status=%q), want (nil, idle)", uninit.ProgressPercent, uninit.Status)
		}
		if uninit.LastUpdatedAt != nil {
			t.Fatalf("no-doc project last_updated_at = %v, want nil", uninit.LastUpdatedAt)
		}

		detached := byID[idDetached]
		if detached.GitMissingReason != nil || detached.GitBranch != nil {
			t.Fatalf("detached HEAD = (reason=%v, branch=%v), want (nil, nil)", detached.GitMissingReason, detached.GitBranch)
		}
		if detached.LastCommitAt == nil || *detached.LastCommitAt != "2026-12-12T10:00:00Z" {
			t.Fatalf("detached last_commit_at = %v", detached.LastCommitAt)
		}
		if detached.LastCommitMsg == nil || *detached.LastCommitMsg != "detached commit" {
			t.Fatalf("detached last_commit_msg = %v", detached.LastCommitMsg)
		}

		wsl := byID[idWSL]
		if wsl.Status != ProjectStatusOffline {
			t.Fatalf("wsl offline status = %q, want offline", wsl.Status)
		}
		if wsl.GitMissingReason == nil || *wsl.GitMissingReason != scan.GitMissingWSL {
			t.Fatalf("wsl git_missing_reason = %v, want wsl", wsl.GitMissingReason)
		}
		if wsl.GitBranch != nil || wsl.LastCommitAt != nil || wsl.LastCommitMsg != nil {
			t.Fatalf("wsl git fields must be nil, got branch=%v", wsl.GitBranch)
		}

		unavail := byID[idUnavailable]
		if unavail.GitMissingReason == nil || *unavail.GitMissingReason != scan.GitMissingUnavailable {
			t.Fatalf("unavailable git_missing_reason = %v, want unavailable", unavail.GitMissingReason)
		}
	})

	t.Run("default edit capability checker returns capability_unchecked for WSL2", func(t *testing.T) {
		checker := DefaultEditCapabilityChecker{}
		winCap := checker.CheckEditCapability(context.Background(), EditCapabilityTarget{
			Environment: scan.EnvironmentWindows,
		})
		if !winCap.Editable || winCap.ReasonCode != nil {
			t.Fatalf("windows cap = %+v, want editable=true reason=nil", winCap)
		}
		wslCap := checker.CheckEditCapability(context.Background(), EditCapabilityTarget{
			Environment: scan.EnvironmentWSL2,
		})
		if wslCap.Editable || wslCap.ReasonCode == nil || *wslCap.ReasonCode != EditReasonCapabilityUnchecked {
			t.Fatalf("wsl cap = %+v, want editable=false reason=capability_unchecked", wslCap)
		}
	})
}

func TestPhaseProgressSummary(t *testing.T) {
	t.Run("phases decide progress and status when present", func(t *testing.T) {
		rec := ProjectRecord{
			RootScanState: scan.ScanStateReady, CompletedTasks: 21, TotalTasks: 33,
			PhasesCompleted: intPtr(25), PhasesTotal: intPtr(25),
			Preset: "minimal", OriginURL: strPtr("https://github.com/acme/demo"),
		}
		got := BuildProjectSummary(rec)
		if got.ProgressBasis != ProgressBasisPhases || got.PhasesCompleted == nil || *got.PhasesCompleted != 25 ||
			got.PhasesTotal == nil || *got.PhasesTotal != 25 || got.ProgressPercent == nil || *got.ProgressPercent != 100 {
			t.Fatalf("summary = %+v, want phases 25/25 100%%", got)
		}
		if got.Status != ProjectStatusIdle {
			t.Fatalf("status = %s, want idle with all phases completed and open tasks", got.Status)
		}
		if got.CompletedTasks != 21 || got.TotalTasks != 33 {
			t.Fatalf("task counts = %d/%d, want 21/33 kept", got.CompletedTasks, got.TotalTasks)
		}
		if got.Preset != "minimal" || got.OriginURL == nil || *got.OriginURL != "https://github.com/acme/demo" {
			t.Fatalf("preset/origin = %q/%v", got.Preset, got.OriginURL)
		}

		rec.PhasesCompleted = intPtr(3)
		if got := BuildProjectSummary(rec); got.Status != ProjectStatusActive || *got.ProgressPercent != 12 {
			t.Fatalf("partial phases = %s %d%%, want active 12%%", got.Status, *got.ProgressPercent)
		}
		rec.RootScanState = scan.ScanStateOffline
		if got := BuildProjectSummary(rec); got.Status != ProjectStatusOffline {
			t.Fatalf("offline status = %s", got.Status)
		}
	})

	t.Run("no phases falls back to tasks", func(t *testing.T) {
		got := BuildProjectSummary(ProjectRecord{RootScanState: scan.ScanStateReady, CompletedTasks: 21, TotalTasks: 33})
		if got.ProgressBasis != ProgressBasisTasks || got.PhasesTotal != nil || got.PhasesCompleted != nil ||
			*got.ProgressPercent != 64 || got.Status != ProjectStatusActive || got.OriginURL != nil || got.Preset != "" {
			t.Fatalf("summary = %+v, want tasks 21/33 64%% active", got)
		}
	})

	t.Run("worktree summary counts its own phases", func(t *testing.T) {
		wt := buildWorktreeSummary(scan.EnvironmentWindows, WorktreeRecord{
			Name: "feat", CompletedTasks: 1, TotalTasks: 4, PhasesCompleted: intPtr(1), PhasesTotal: intPtr(2),
		})
		if wt.ProgressBasis != ProgressBasisPhases || *wt.ProgressPercent != 50 || *wt.PhasesTotal != 2 {
			t.Fatalf("worktree = %+v, want phases 1/2", wt)
		}
		wt = buildWorktreeSummary(scan.EnvironmentWindows, WorktreeRecord{Name: "x", CompletedTasks: 1, TotalTasks: 4})
		if wt.ProgressBasis != ProgressBasisTasks || *wt.ProgressPercent != 25 {
			t.Fatalf("worktree = %+v, want tasks 1/4", wt)
		}
	})
}
