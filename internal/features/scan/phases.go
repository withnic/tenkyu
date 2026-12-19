package scan

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"
)

const (
	// PhasesDirRelPath is the reifu phase directory inside a worktree (spec 004).
	PhasesDirRelPath = "prompts/phases"
	// PhasesCompletedFileName records which phases reifu has completed.
	PhasesCompletedFileName = "completed.json"
	// MaxPhasesCompletedBytes bounds completed.json reads (spec 004).
	MaxPhasesCompletedBytes int64 = 1 * 1024 * 1024

	phasesCompletedVersion = 1
	phaseStatusCompleted   = "completed"
	phaseReadmeName        = "README.md"
	phaseFileExt           = ".md"
	phasesStampNoFile      = "none"
)

var errPhasesCompletedInvalid = errors.New("invalid completed.json")

// PhaseProgress is the phase count of one worktree; Total 0 means the worktree has no phases.
type PhaseProgress struct {
	Total     int
	Completed int
}

// PhaseNameFromPath returns the phase name of `prompts/phases/<name>.md` (README.md excluded).
func PhaseNameFromPath(relToProject string, env Environment) (string, bool) {
	dir := parentRelDir(relToProject)
	name := baseRelName(relToProject)
	if relPathKey(dir, env) != relPathKey(PhasesDirRelPath, env) || matchSegment(name, phaseReadmeName, env) || !hasMarkdownExt(name, env) {
		return "", false
	}
	return name[:len(name)-len(phaseFileExt)], true
}

// IsPhasesCompletedPath reports whether relToProject is `prompts/phases/completed.json`.
func IsPhasesCompletedPath(relToProject string, env Environment) bool {
	return relPathKey(relToProject, env) == relPathKey(joinRelPath(PhasesDirRelPath, PhasesCompletedFileName), env)
}

type completedPhasesFile struct {
	Version *int                      `json:"version"`
	Phases  map[string]completedPhase `json:"phases"`
}

type completedPhase struct {
	Status string `json:"status"`
}

// CountCompletedPhases counts phase names marked completed in completed.json; a malformed file returns 0 and an error.
func CountCompletedPhases(phaseNames []string, raw []byte, env Environment) (int, error) {
	if int64(len(raw)) > MaxPhasesCompletedBytes {
		return 0, fmt.Errorf("%w: exceeds %d bytes", errPhasesCompletedInvalid, MaxPhasesCompletedBytes)
	}
	raw = bytes.TrimPrefix(raw, utf8BOM)
	if !utf8.Valid(raw) {
		return 0, fmt.Errorf("%w: not UTF-8", errPhasesCompletedInvalid)
	}
	var parsed completedPhasesFile
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return 0, fmt.Errorf("%w: %v", errPhasesCompletedInvalid, err)
	}
	if parsed.Version == nil || *parsed.Version != phasesCompletedVersion {
		return 0, fmt.Errorf("%w: unsupported version", errPhasesCompletedInvalid)
	}
	done := make(map[string]struct{}, len(parsed.Phases))
	for name, phase := range parsed.Phases {
		if phase.Status == phaseStatusCompleted {
			done[relPathKey(name, env)] = struct{}{}
		}
	}
	count := 0
	for _, key := range phaseNameKeys(phaseNames, env) {
		if _, ok := done[key]; ok {
			count++
		}
	}
	return count, nil
}

// FormatPhasesStamp combines completed.json's mtime and size with the phase name set so either change triggers a re-read.
func FormatPhasesStamp(completed *DiscoveredFile, phaseNames []string, env Environment) string {
	sum := sha256.Sum256([]byte(strings.Join(phaseNameKeys(phaseNames, env), "\x00")))
	file := phasesStampNoFile
	if completed != nil {
		file = fmt.Sprintf("%d:%d", completed.MtimeNS, completed.Size)
	}
	return file + "|" + hex.EncodeToString(sum[:])
}

func phaseNameKeys(names []string, env Environment) []string {
	seen := make(map[string]struct{}, len(names))
	keys := make([]string, 0, len(names))
	for _, name := range names {
		key := relPathKey(name, env)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// CountPhases returns the number of distinct phase names under the environment's case rules.
func CountPhases(phaseNames []string, env Environment) int {
	return len(phaseNameKeys(phaseNames, env))
}
