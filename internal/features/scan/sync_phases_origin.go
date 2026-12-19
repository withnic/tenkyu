package scan

import (
	"context"
	"errors"
	"fmt"
)

// ErrGitConfigAbsent reports that `.git` is not a regular directory or has no config file.
var ErrGitConfigAbsent = errors.New("git config is absent")

// GitConfigReader reads `<relDir>/.git/config` only when `.git` is a regular directory (spec 004).
type GitConfigReader interface {
	ReadGitConfig(ctx context.Context, relDir string) (FileReadResult, error)
}

// readOrigin returns the normalized origin URL; false means the config could not be read and the stored value stays.
func (r *rootSyncRun) readOrigin(dp DiscoveredProject, rep WorktreeDiff) (*string, bool) {
	if r.readUnavailable() {
		return nil, false
	}
	var (
		res     FileReadResult
		err     error
		relPath string
	)
	if dp.Grouped {
		bareRel := ""
		if rep.Discovered != nil {
			bareRel = rep.Discovered.BareRelPath
		}
		if bareRel == "" {
			return nil, true
		}
		relPath = joinRelPath(bareRel, gitConfigFileName)
		res, err = r.reader.ReadFile(r.readCtx, relPath, MaxOriginConfigBytes)
	} else {
		gitReader, ok := r.reader.(GitConfigReader)
		if !ok {
			return nil, false
		}
		relPath = joinRelPath(joinRelPath(dp.RelPath, gitEntryName), gitConfigFileName)
		res, err = gitReader.ReadGitConfig(r.readCtx, dp.RelPath)
		if errors.Is(err, ErrGitConfigAbsent) {
			return nil, true
		}
	}
	if err != nil {
		if r.readCtx.Err() != nil || errors.Is(err, ErrSessionFatal) {
			r.recordReadFailure(relPath, err)
		}
		return nil, false
	}
	if res.Truncated || res.Size > MaxOriginConfigBytes || int64(len(res.Data)) > MaxOriginConfigBytes {
		return nil, true
	}
	url, ok := ParseOriginFromGitConfig(res.Data)
	if !ok {
		return nil, true
	}
	return &url, true
}

// worktreePhases counts phases and re-reads completed.json only when its stamp changed (spec 004).
func (r *rootSyncRun) worktreePhases(dp DiscoveredProject, wt DiscoveredWorktree, existing *StoredWorktree) StoredPhases {
	env := r.discovery.Root.Environment
	if len(wt.PhaseNames) == 0 {
		return StoredPhases{}
	}
	total := CountPhases(wt.PhaseNames, env)
	stamp := FormatPhasesStamp(wt.PhasesCompleted, wt.PhaseNames, env)
	if existing != nil && existing.Phases.Stamp != nil && *existing.Phases.Stamp == stamp && existing.Phases.Completed != nil {
		completed := *existing.Phases.Completed
		return StoredPhases{Total: &total, Completed: &completed, Stamp: &stamp}
	}
	zero := 0
	if wt.PhasesCompleted == nil {
		return StoredPhases{Total: &total, Completed: &zero, Stamp: &stamp}
	}
	// Without a fresh read the previous count is kept and the nil stamp forces a re-read next time.
	kept := StoredPhases{Total: &total, Completed: &zero}
	if existing != nil && existing.Phases.Completed != nil {
		completed := min(*existing.Phases.Completed, total)
		kept.Completed = &completed
	}
	if r.readUnavailable() {
		return kept
	}
	relPath := wt.PhasesCompleted.RootRelPath
	res, err := r.reader.ReadFile(r.readCtx, relPath, MaxPhasesCompletedBytes)
	if err != nil {
		r.recordReadFailure(relPath, err)
		return kept
	}
	completed := 0
	if res.Truncated || res.Size > MaxPhasesCompletedBytes {
		err = fmt.Errorf("%w: exceeds %d bytes", errPhasesCompletedInvalid, MaxPhasesCompletedBytes)
	} else {
		completed, err = CountCompletedPhases(wt.PhaseNames, res.Data, env)
	}
	if err != nil {
		r.result.Warnings = append(r.result.Warnings, DiscoveryWarning{
			Kind:           WarningPhasesCompletedInvalid,
			ProjectID:      dp.ID,
			ProjectRelPath: wt.RelPath,
			RelativePath:   joinRelPath(PhasesDirRelPath, PhasesCompletedFileName),
			Count:          1,
			Limit:          MaxPhasesCompletedBytes,
			Message:        fmt.Sprintf("completed.json is counted as 0 completed phases: %v", err),
		})
		completed = 0
	}
	return StoredPhases{Total: &total, Completed: &completed, Stamp: &stamp}
}
