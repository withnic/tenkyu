package scan

import (
	"errors"
	"fmt"
)

// RootSource identifies which settings file contributed a root (ADR-011).
type RootSource string

const (
	RootSourceConfig RootSource = "config"
	RootSourceHayate RootSource = "hayate"
)

// HayateState reports how the hayate settings file was read.
type HayateState string

const (
	HayateStateLoaded  HayateState = "loaded"
	HayateStateMissing HayateState = "missing"
	HayateStateError   HayateState = "error"
)

// HayateExclusionReason classifies why a single hayate root entry was not used.
type HayateExclusionReason string

const (
	HayateExcludedInvalidEntry  HayateExclusionReason = "invalid_entry"
	HayateExcludedUnknownEnv    HayateExclusionReason = "unknown_env"
	HayateExcludedMissingPath   HayateExclusionReason = "missing_path"
	HayateExcludedMissingDistro HayateExclusionReason = "missing_distro"
	HayateExcludedInvalidDistro HayateExclusionReason = "invalid_distro"
	HayateExcludedWSLNotAbs     HayateExclusionReason = "wsl_path_not_absolute"
	HayateExcludedNoHome        HayateExclusionReason = "home_unavailable"
	HayateExcludedInvalidPath   HayateExclusionReason = "invalid_path"
)

// HayateExclusion records one unused hayate entry. Number is 1-based.
type HayateExclusion struct {
	Number int
	Reason HayateExclusionReason
	Detail string
}

// HayateRoots is the outcome of reading the hayate settings file.
type HayateRoots struct {
	Path     string
	State    HayateState
	Roots    []Root
	Excluded []HayateExclusion
	Err      error
}

// RootEntry is one root shown on the settings screen. CoveredBy is set when
// another root already scans this location.
type RootEntry struct {
	Root      Root
	Source    RootSource
	CoveredBy *Root
}

// Scanned reports whether the entry is part of the scan snapshot.
func (e RootEntry) Scanned() bool {
	return e.CoveredBy == nil
}

// RootSettings is the merged view of config.jsonc and hayate roots.
type RootSettings struct {
	ConfigPath string
	Revision   string
	RawRoots   []string
	Config     Config
	ConfigErr  error
	Hayate     HayateRoots
	Entries    []RootEntry
}

// NewRootSettings merges a config snapshot with hayate roots.
func NewRootSettings(config Config, configErr error, hayate HayateRoots) RootSettings {
	settings := RootSettings{Config: cloneConfig(config), ConfigErr: configErr, Hayate: hayate}
	if configErr == nil {
		settings.Entries = MergeRoots(config.Roots, hayate.Roots)
	}
	return settings
}

// ScanConfig returns the scan snapshot, or the error that must stop scanning.
func (s RootSettings) ScanConfig() (Config, error) {
	if s.ConfigErr != nil {
		return Config{}, s.ConfigErr
	}
	if s.Hayate.State == HayateStateError {
		return Config{}, &ConfigError{
			Kind:       ConfigErrorHayate,
			Path:       s.Hayate.Path,
			Index:      -1,
			OtherIndex: -1,
			Err:        s.Hayate.Err,
		}
	}
	roots := make([]Root, 0, len(s.Entries))
	for _, entry := range s.Entries {
		if entry.Scanned() {
			roots = append(roots, entry.Root)
		}
	}
	return Config{Version: s.Config.Version, Roots: roots}, nil
}

// MergeRoots unions config and hayate roots. Duplicates keep the earlier
// (config first) root and contained roots point at their outermost container.
func MergeRoots(configRoots, hayateRoots []Root) []RootEntry {
	entries := make([]RootEntry, 0, len(configRoots)+len(hayateRoots))
	for _, root := range configRoots {
		entries = append(entries, RootEntry{Root: root, Source: RootSourceConfig})
	}
	for _, root := range hayateRoots {
		entries = append(entries, RootEntry{Root: root, Source: RootSourceHayate})
	}
	for i := range entries {
		outer := -1
		for j := range entries {
			if i == j || !entries[j].Root.Contains(entries[i].Root) {
				continue
			}
			if entries[j].Root.Equal(entries[i].Root) && j > i {
				continue
			}
			if outer < 0 || len(entries[j].Root.Key) < len(entries[outer].Root.Key) ||
				(len(entries[j].Root.Key) == len(entries[outer].Root.Key) && j < outer) {
				outer = j
			}
		}
		if outer >= 0 {
			covered := entries[outer].Root
			entries[i].CoveredBy = &covered
		}
	}
	return entries
}

// RootEditKind classifies rejected settings edits for the IPC layer.
type RootEditKind string

const (
	RootEditInvalidInput RootEditKind = "invalid_input"
	RootEditNotFound     RootEditKind = "not_found"
	RootEditConflict     RootEditKind = "conflict"
)

// RootEditReason details why an edit was rejected.
type RootEditReason string

const (
	RootEditReasonInvalidPath   RootEditReason = "invalid_path"
	RootEditReasonDuplicate     RootEditReason = "duplicate_root"
	RootEditReasonContainment   RootEditReason = "contained_root"
	RootEditReasonHayateCovered RootEditReason = "hayate_root"
	RootEditReasonNotRegistered RootEditReason = "not_registered"
	RootEditReasonRevision      RootEditReason = "revision_mismatch"
)

// RootEditError reports a rejected add or remove request.
type RootEditError struct {
	Kind      RootEditKind
	Reason    RootEditReason
	Path      string
	OtherPath string
	Err       error
}

func (e *RootEditError) Error() string {
	switch e.Reason {
	case RootEditReasonInvalidPath:
		return fmt.Sprintf("invalid root %q: %v", e.Path, e.Err)
	case RootEditReasonDuplicate:
		return fmt.Sprintf("root %q is already registered as %q", e.Path, e.OtherPath)
	case RootEditReasonContainment:
		return fmt.Sprintf("root %q contains or is contained by %q", e.Path, e.OtherPath)
	case RootEditReasonHayateCovered:
		return fmt.Sprintf("root %q is already scanned by hayate root %q", e.Path, e.OtherPath)
	case RootEditReasonNotRegistered:
		return fmt.Sprintf("root %q is not registered in config", e.Path)
	case RootEditReasonRevision:
		return "config changed since it was read; reload settings"
	default:
		return fmt.Sprintf("root edit rejected: %v", e.Err)
	}
}

// Unwrap returns the underlying cause.
func (e *RootEditError) Unwrap() error {
	return e.Err
}

// ErrRootEditRejected is wrapped by every RootEditError cause for errors.Is checks.
var ErrRootEditRejected = errors.New("root edit rejected")

func editError(kind RootEditKind, reason RootEditReason, path, other string, cause error) error {
	if cause == nil {
		cause = ErrRootEditRejected
	}
	return &RootEditError{Kind: kind, Reason: reason, Path: path, OtherPath: other, Err: cause}
}

// PlanAddRoot validates a new config root against config and hayate roots
// and returns the new raw root list.
func PlanAddRoot(settings RootSettings, raw string, parse RootParser) ([]string, error) {
	if settings.ConfigErr != nil {
		return nil, settings.ConfigErr
	}
	candidate, err := parse(raw)
	if err != nil {
		return nil, editError(RootEditInvalidInput, RootEditReasonInvalidPath, raw, "", err)
	}
	for _, other := range settings.Config.Roots {
		if candidate.Equal(other) {
			return nil, editError(RootEditInvalidInput, RootEditReasonDuplicate, candidate.Path, other.Path, nil)
		}
		if candidate.Contains(other) || other.Contains(candidate) {
			return nil, editError(RootEditInvalidInput, RootEditReasonContainment, candidate.Path, other.Path, nil)
		}
	}
	for _, other := range settings.Hayate.Roots {
		if other.Contains(candidate) {
			return nil, editError(RootEditInvalidInput, RootEditReasonHayateCovered, candidate.Path, other.Path, nil)
		}
	}
	next := append([]string(nil), settings.RawRoots...)
	return append(next, candidate.Path), nil
}

// PlanRemoveRoot finds a config root equal to raw and returns the remaining raw roots.
func PlanRemoveRoot(settings RootSettings, raw string, parse RootParser) ([]string, error) {
	if settings.ConfigErr != nil {
		return nil, settings.ConfigErr
	}
	target, err := parse(raw)
	if err != nil {
		return nil, editError(RootEditInvalidInput, RootEditReasonInvalidPath, raw, "", err)
	}
	for index, root := range settings.Config.Roots {
		if !root.Equal(target) {
			continue
		}
		next := make([]string, 0, len(settings.RawRoots))
		next = append(next, settings.RawRoots[:index]...)
		return append(next, settings.RawRoots[index+1:]...), nil
	}
	return nil, editError(RootEditNotFound, RootEditReasonNotRegistered, target.Path, "", nil)
}

// CheckRevision rejects edits made against a stale config read.
func CheckRevision(settings RootSettings, revision string) error {
	if settings.Revision != revision {
		return editError(RootEditConflict, RootEditReasonRevision, settings.ConfigPath, "", nil)
	}
	return nil
}
