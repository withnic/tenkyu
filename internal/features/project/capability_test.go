package project

import (
	"context"
	"errors"
	"testing"

	"tenkyu/internal/features/scan"
	"tenkyu/internal/shared/pathguard"
	"tenkyu/internal/shared/uncworker"
)

func TestTWRITE03_WorkerEditCapabilityCheckerMapsWorkerReasons(t *testing.T) {
	const (
		wslRoot    = `\\wsl.localhost\Ubuntu\home\dev\projects`
		wslProject = `\\WSL.localhost\ubuntu\home\dev\projects\Alpha`
	)
	capability := func(editable bool, code uncworker.ReasonCode) *uncworker.Capability {
		return &uncworker.Capability{Editable: editable, ReasonCode: code}
	}
	cases := []struct {
		name     string
		stat     uncworker.StatResult
		err      error
		editable bool
		want     EditReasonCode
	}{
		{name: "allowlisted", stat: uncworker.StatResult{Capability: capability(true, "")}, editable: true},
		{name: "attributes unavailable", stat: uncworker.StatResult{Capability: capability(false, uncworker.ReasonAttributesUnavailable)}, want: EditReasonAttributesUnavailable},
		{name: "attributes missing", stat: uncworker.StatResult{Capability: capability(false, uncworker.ReasonAttributesMissing)}, want: EditReasonAttributesMissing},
		{name: "not allowlisted", stat: uncworker.StatResult{Capability: capability(false, uncworker.ReasonConfigurationNotAllowlisted)}, want: EditReasonConfigurationNotAllowlisted},
		{name: "worker boundary denied", err: &uncworker.ProtocolError{Code: uncworker.ErrCodeBoundaryDenied}, want: EditReasonBoundaryCheckFailed},
		{name: "worker start failure", err: errors.New("spawn failed"), want: EditReasonBoundaryCheckFailed},
		{name: "no capability in stat", stat: uncworker.StatResult{}, want: EditReasonBoundaryCheckFailed},
		{name: "unknown worker reason", stat: uncworker.StatResult{Capability: capability(false, "future_reason")}, want: EditReasonBoundaryCheckFailed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var gotRoot pathguard.Path
			var gotRel string
			checker := &WorkerEditCapabilityChecker{probe: func(_ context.Context, root pathguard.Path, rel string) (uncworker.StatResult, error) {
				gotRoot, gotRel = root, rel
				return tc.stat, tc.err
			}}
			res := checker.CheckEditCapability(context.Background(), EditCapabilityTarget{
				Environment:  scan.EnvironmentWSL2,
				RootPath:     wslRoot,
				ProjectPath:  wslProject,
				RelativePath: "docs/Plan.md",
			})
			if gotRoot.Path != wslRoot || gotRel != `Alpha\docs\Plan.md` {
				t.Fatalf("probe target = (%q, %q), want registered root and case-preserved relative path", gotRoot.Path, gotRel)
			}
			if res.Editable != tc.editable {
				t.Fatalf("editable = %v, want %v", res.Editable, tc.editable)
			}
			switch {
			case tc.editable && res.ReasonCode != nil:
				t.Fatalf("reason = %v, want nil", *res.ReasonCode)
			case !tc.editable && (res.ReasonCode == nil || *res.ReasonCode != tc.want):
				t.Fatalf("reason = %v, want %q", res.ReasonCode, tc.want)
			}
		})
	}
}

func TestTWRITE03_WorkerEditCapabilityCheckerBoundaryWithoutProbe(t *testing.T) {
	probes := 0
	checker := &WorkerEditCapabilityChecker{probe: func(context.Context, pathguard.Path, string) (uncworker.StatResult, error) {
		probes++
		return uncworker.StatResult{Capability: &uncworker.Capability{Editable: true}}, nil
	}}
	for _, target := range []EditCapabilityTarget{
		{Environment: scan.EnvironmentWSL2, RootPath: `\\wsl.localhost\Ubuntu\home\a`, ProjectPath: `\\wsl.localhost\Ubuntu\home\b`, RelativePath: "CORE.md"},
		{Environment: scan.EnvironmentWSL2, RootPath: `\\server\share`, ProjectPath: `\\server\share\p`, RelativePath: "CORE.md"},
		{Environment: scan.EnvironmentWSL2, RootPath: `\\wsl.localhost\Ubuntu\home\a`, ProjectPath: `\\wsl.localhost\Ubuntu\home\a`, RelativePath: " "},
	} {
		res := checker.CheckEditCapability(context.Background(), target)
		if res.Editable || res.ReasonCode == nil || *res.ReasonCode != EditReasonBoundaryCheckFailed {
			t.Fatalf("target %+v = %+v, want boundary_check_failed", target, res)
		}
	}
	if probes != 0 {
		t.Fatalf("probes = %d, want 0 for lexically rejected targets", probes)
	}
	win := checker.CheckEditCapability(context.Background(), EditCapabilityTarget{Environment: scan.EnvironmentWindows, RootPath: `C:\p`, ProjectPath: `C:\p`, RelativePath: "CORE.md"})
	if !win.Editable || probes != 0 {
		t.Fatalf("windows capability = %+v probes=%d, want editable without worker", win, probes)
	}
}
