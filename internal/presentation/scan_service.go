package presentation

import (
	"context"

	"tenkyu/internal/features/scan"
)

// ScanTrigger executes or coalesces a manual rescan and returns its summary.
type ScanTrigger interface {
	TriggerScan(ctx context.Context) (scan.ScanResult, error)
}

// ScanFailureDTO summarizes a non-fatal root discovery failure for the UI.
type ScanFailureDTO struct {
	Scope   string           `json:"scope"`
	Kind    scan.FailureKind `json:"kind"`
	Message string           `json:"message"`
}

// ScanWarningDTO summarizes a document count or size warning for the UI.
type ScanWarningDTO struct {
	Kind           scan.WarningKind `json:"kind"`
	ProjectID      string           `json:"project_id"`
	ProjectRelPath string           `json:"project_rel_path"`
	RelativePath   string           `json:"relative_path"`
	Count          int              `json:"count"`
	Limit          int64            `json:"limit"`
	Message        string           `json:"message"`
}

// RootScanResultDTO reports the synchronization outcome of one registered root.
type RootScanResultDTO struct {
	DisplayPath     string           `json:"display_path"`
	Environment     scan.Environment `json:"environment"`
	State           scan.ScanState   `json:"state"`
	Reached         bool             `json:"reached"`
	ReparsedDocs    int              `json:"reparsed_docs"`
	DeletedDocs     int              `json:"deleted_docs"`
	DeletedProjects int              `json:"deleted_projects"`
	Failures        []ScanFailureDTO `json:"failures"`
	Warnings        []ScanWarningDTO `json:"warnings"`
}

// TriggerScanResult reports the completion summary of TriggerScan.
type TriggerScanResult struct {
	Roots          []RootScanResultDTO `json:"roots"`
	DeletedRoots   int64               `json:"deleted_roots"`
	ReparsedDocs   int                 `json:"reparsed_docs"`
	DurationMS     int64               `json:"duration_ms"`
	Joined         bool                `json:"joined"`
	ConfigReloaded bool                `json:"config_reloaded"`
}

// ScanService exposes manual rescan IPC methods to Wails.
type ScanService struct {
	trigger ScanTrigger
}

// NewScanService creates a ScanService backed by trigger.
func NewScanService(trigger ScanTrigger) *ScanService {
	return &ScanService{trigger: trigger}
}

// TriggerScan triggers or joins an incremental scan and returns per-root results.
func (s *ScanService) TriggerScan(ctx context.Context) (TriggerScanResult, error) {
	if s == nil || s.trigger == nil {
		return TriggerScanResult{}, &IPCError{
			Code:    IPCErrorIOError,
			Message: "scan service is not initialized",
		}
	}
	res, err := s.trigger.TriggerScan(ctx)
	if err != nil {
		return TriggerScanResult{}, mapScanError(err)
	}
	return toTriggerScanResult(res), nil
}

func toTriggerScanResult(res scan.ScanResult) TriggerScanResult {
	roots := make([]RootScanResultDTO, 0, len(res.Roots))
	for _, r := range res.Roots {
		failures := make([]ScanFailureDTO, 0, len(r.Failures))
		for _, f := range r.Failures {
			failures = append(failures, ScanFailureDTO{
				Scope:   f.Scope,
				Kind:    f.Kind,
				Message: f.Message,
			})
		}
		warnings := make([]ScanWarningDTO, 0, len(r.Warnings))
		for _, w := range r.Warnings {
			warnings = append(warnings, ScanWarningDTO{
				Kind:           w.Kind,
				ProjectID:      w.ProjectID,
				ProjectRelPath: w.ProjectRelPath,
				RelativePath:   w.RelativePath,
				Count:          w.Count,
				Limit:          w.Limit,
				Message:        w.Message,
			})
		}
		roots = append(roots, RootScanResultDTO{
			DisplayPath:     r.Root.Path,
			Environment:     r.Root.Environment,
			State:           r.State,
			Reached:         r.Reached,
			ReparsedDocs:    r.ReparsedDocs,
			DeletedDocs:     r.DeletedDocs,
			DeletedProjects: r.DeletedProjects,
			Failures:        failures,
			Warnings:        warnings,
		})
	}
	return TriggerScanResult{
		Roots:          roots,
		DeletedRoots:   res.DeletedRoots,
		ReparsedDocs:   res.Metrics.ReparsedDocs,
		DurationMS:     res.Metrics.Duration.Milliseconds(),
		Joined:         res.Joined,
		ConfigReloaded: res.ConfigReloaded,
	}
}
