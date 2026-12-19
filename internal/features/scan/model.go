// Package scan holds the scan domain rules and data.
package scan

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Environment identifies the OS that hosts a registered root.
type Environment string

const (
	EnvironmentWindows Environment = "windows"
	EnvironmentWSL2    Environment = "wsl2"

	// ConfigVersion is the only config.jsonc schema version understood by this build.
	ConfigVersion = 1

	// MaxDocumentBytes bounds indexed document size (1 MiB, inclusive).
	MaxDocumentBytes int64 = 1 * 1024 * 1024
	// MaxDocumentsPerProject bounds indexed documents per project (inclusive).
	MaxDocumentsPerProject = 1000
	// DefaultRootScanTimeout bounds each registered root scan (ADR-006).
	DefaultRootScanTimeout = 30 * time.Second
	// DefaultGitTimeout bounds each git.exe invocation (ADR-005).
	DefaultGitTimeout = 2 * time.Second
	// MaxGitOutputBytes caps stdout/stderr captured from git.exe.
	MaxGitOutputBytes int64 = 64 * 1024
	// MaxGitConfigBytes caps .git/config reads during safety inspection.
	MaxGitConfigBytes int64 = 1 * 1024 * 1024
	// MaxGitHeadBytes caps .git/HEAD reads during stamp inspection.
	MaxGitHeadBytes int64 = 4 * 1024
	// MaxWorktreeGitPathFileBytes caps `<gitdir>/gitdir` and `commondir` reads (ADR-012).
	MaxWorktreeGitPathFileBytes int64 = 4 * 1024

	// ProjectMarkerFile identifies a project root directory.
	ProjectMarkerFile = ".reifu.jsonc"
	// DocsDirName names the allowed Markdown documentation subtree in a project.
	DocsDirName = "docs"
)

// ScanState records the completion outcome of discovering a registered root.
type ScanState string

const (
	ScanStateReady   ScanState = "ready"
	ScanStateOffline ScanState = "offline"
	ScanStatePartial ScanState = "partial"
)

// FailureKind classifies discovery I/O and boundary errors.
type FailureKind string

const (
	FailureUnreachable FailureKind = "unreachable"
	FailureReadDir     FailureKind = "read_dir"
	FailureTimeout     FailureKind = "timeout"
	FailureCancelled   FailureKind = "cancelled"
	FailureBoundary    FailureKind = "boundary"
	FailureIO          FailureKind = "io"
)

// WarningKind classifies non-fatal project document limits.
type WarningKind string

const (
	WarningDocumentTooLarge      WarningKind = "document_too_large"
	WarningDocumentLimitExceeded WarningKind = "document_limit_exceeded"
	// WarningPhasesCompletedInvalid reports a completed.json counted as zero completions (spec 004).
	WarningPhasesCompletedInvalid WarningKind = "phases_completed_invalid"
)

var (
	// ErrSessionFatal marks unrecoverable session/worker failures that stop enumerating a root.
	ErrSessionFatal = errors.New("fatal root session error")
	// ErrRootTimeout marks per-root timeout cancellation.
	ErrRootTimeout = errors.New("root scan timed out")
	// ErrBoundary marks boundary or link violations during enumeration.
	ErrBoundary = errors.New("boundary violation")
	// ErrDocumentTooLarge reports that a read exceeded MaxDocumentBytes.
	ErrDocumentTooLarge = errors.New("document exceeds maximum size")
	// ErrProjectIDCollision reports two distinct paths hashing to the same project ID.
	ErrProjectIDCollision = errors.New("project ID collision with different path")
)

// Timer represents a single cancellable timeout channel.
type Timer interface {
	C() <-chan time.Time
	Stop() bool
}

// Clock abstracts time and timers so discovery timeouts are testable.
type Clock interface {
	Now() time.Time
	NewTimer(d time.Duration) Timer
}

// RealClock delegates time operations to the standard time package.
type RealClock struct{}

// Now returns the current wall-clock time.
func (RealClock) Now() time.Time {
	return time.Now()
}

// NewTimer creates a standard time.Timer wrapped for Timer.
func (RealClock) NewTimer(d time.Duration) Timer {
	return &realTimer{t: time.NewTimer(d)}
}

type realTimer struct {
	t *time.Timer
}

func (r *realTimer) C() <-chan time.Time {
	return r.t.C
}

func (r *realTimer) Stop() bool {
	return r.t.Stop()
}

// DirEntry is a single directory entry reported by a RootSession.
type DirEntry struct {
	Name    string
	IsDir   bool
	IsLink  bool
	Size    int64
	MtimeNS int64
}

// FileReadResult holds bounded bytes read from a single project file.
type FileReadResult struct {
	Data      []byte
	Size      int64
	MtimeNS   int64
	Truncated bool
}

// FileReader reads bounded file bytes relative to a scan root.
type FileReader interface {
	ReadFile(ctx context.Context, relPath string, maxBytes int64) (FileReadResult, error)
}

// RootSession abstracts directory enumeration and reading inside one resolved scan root.
type RootSession interface {
	ListDir(ctx context.Context, relDir string) ([]DirEntry, error)
	FileReader
	Close(abort bool, reason string) error
}

// ImageReader reads one image of up to MaxImageBytes inside the root boundary; Truncated means larger (ADR-014).
type ImageReader interface {
	ReadImage(ctx context.Context, relPath string) (FileReadResult, error)
}

// RootOpener opens a RootSession and verifies root reachability.
type RootOpener interface {
	OpenRoot(ctx context.Context, root Root) (RootSession, error)
}

// DiscoveredFile represents a non-directory file seen during enumeration.
type DiscoveredFile struct {
	RootRelPath string
	Size        int64
	MtimeNS     int64
}

// DiscoveredDocument is an allowed Markdown candidate assigned to its nearest project worktree.
// ProjectRelPath is the worktree directory and RelativePath is relative to it.
type DiscoveredDocument struct {
	ProjectID      string
	WorktreeName   string
	ProjectRelPath string
	RelativePath   string
	RootRelPath    string
	Size           int64
	MtimeNS        int64
}

// DiscoveredWorktree is one worktree of a project; a standalone project has one unnamed worktree.
type DiscoveredWorktree struct {
	Name             string
	RelPath          string
	RootPath         string
	PathKey          string
	Head             string
	HeadBranch       *string
	GitDirRelPath    string
	BareRelPath      string
	IsRepresentative bool
	Documents        []DiscoveredDocument
	ManifestFiles    []string
	OversizedCount   int
	OverLimitCount   int
	// PhaseNames and PhasesCompleted come from the enumeration of `prompts/phases/` (spec 004).
	PhaseNames      []string
	PhasesCompleted *DiscoveredFile
	// ImageFiles maps relPathKey to the worktree-relative path of each enumerated image (spec 005).
	ImageFiles map[string]string
}

// DiscoveredProject holds a discovered project and its worktrees (spec 003).
// Documents, ManifestFiles and the counts mirror the representative worktree.
type DiscoveredProject struct {
	ID             string
	RootPath       string
	PathKey        string
	RelPath        string
	Grouped        bool
	Worktrees      []DiscoveredWorktree
	Documents      []DiscoveredDocument
	ManifestFiles  []string
	OversizedCount int
	OverLimitCount int
}

// Representative returns the representative worktree, or false when the project has none.
func (p DiscoveredProject) Representative() (DiscoveredWorktree, bool) {
	for _, wt := range p.Worktrees {
		if wt.IsRepresentative {
			return wt, true
		}
	}
	return DiscoveredWorktree{}, false
}

// DiscoveryFailure records an enumeration failure and its affected directory scope.
type DiscoveryFailure struct {
	Scope   string
	Kind    FailureKind
	Message string
	Err     error
}

// DiscoveryWarning records a document limit or size exclusion warning.
type DiscoveryWarning struct {
	Kind           WarningKind
	ProjectID      string
	ProjectRelPath string
	RelativePath   string
	Count          int
	Limit          int64
	Message        string
}

// RootDiscovery reports the discovery outcome for one registered root.
type RootDiscovery struct {
	Root           Root
	State          ScanState
	Reached        bool
	Projects       []DiscoveredProject
	CompletedDirs  []string
	IncompleteDirs []string
	Failures       []DiscoveryFailure
	Warnings       []DiscoveryWarning
}

// DiscoverOptions configures root discovery timeouts and clocks.
type DiscoverOptions struct {
	Clock       Clock
	RootTimeout time.Duration
}

// Heading describes a Markdown heading with its 1-based line in the document body.
type Heading struct {
	Order int    `json:"order"`
	Level int    `json:"level"`
	Text  string `json:"text"`
	Line  int    `json:"line"`
}

// ExtractedTask describes a Markdown task list item and its raw byte checkbox offset.
type ExtractedTask struct {
	MarkerOffset int64
	Label        string
	Done         bool
	Line         int
}

// ExtractedDocument holds parsed Markdown metadata, body lines, headings, and tasks.
type ExtractedDocument struct {
	Revision  string
	Body      string
	BodyLines []string
	Headings  []Heading
	Tasks     []ExtractedTask
	Summary   string
	// ImageDestinations lists Markdown image destinations in document order (spec 005).
	ImageDestinations []string
}

// ReifuProjectMeta holds project fields read from .reifu.jsonc.
type ReifuProjectMeta struct {
	Name   string
	Stack  []string
	Preset string
}

// GitMissingReason classifies why Git metadata is unavailable for a project.
type GitMissingReason string

const (
	GitMissingWorktreeUnsupported GitMissingReason = "worktree_unsupported"
	GitMissingUninitialized       GitMissingReason = "uninitialized"
	GitMissingWSL                 GitMissingReason = "wsl"
	GitMissingUnavailable         GitMissingReason = "unavailable"
)

// GitMetadata holds extracted Git metadata or its structured missing reason.
type GitMetadata struct {
	Branch        *string
	LastCommitAt  *string
	LastCommitMsg *string
	MissingReason *GitMissingReason
	Stamp         *string
}

// ProjectMetadata holds aggregated project summary, tech stack, and Git metadata.
type ProjectMetadata struct {
	Name      string
	Summary   string
	TechStack []string
	Preset    string
	Git       GitMetadata
}

// ExtractedProjectDocument pairs a discovered document candidate with extracted content.
type ExtractedProjectDocument struct {
	Discovered DiscoveredDocument
	Extracted  ExtractedDocument
}

// ExtractedProject holds extracted metadata and documents for a discovered project.
type ExtractedProject struct {
	Project   DiscoveredProject
	Metadata  ProjectMetadata
	Documents []ExtractedProjectDocument
	Warnings  []DiscoveryWarning
}

// GitExtractor retrieves Git metadata for a discovered project.
type GitExtractor interface {
	ExtractGit(ctx context.Context, root Root, project DiscoveredProject, previous *GitMetadata) GitMetadata
}

// GitExtractStats records the number of Git subprocess invocations performed.
type GitExtractStats struct {
	Invocations int
}

// InstrumentedGitExtractor retrieves Git metadata along with subprocess invocation counts.
type InstrumentedGitExtractor interface {
	GitExtractor
	ExtractGitWithStats(ctx context.Context, root Root, project DiscoveredProject, previous *GitMetadata) (GitMetadata, GitExtractStats)
}

// WorktreeGitExtractor retrieves ADR-012 Git metadata for one worktree of a bare layout.
type WorktreeGitExtractor interface {
	ExtractWorktreeGitWithStats(ctx context.Context, root Root, worktree DiscoveredWorktree, previous *GitMetadata) (GitMetadata, GitExtractStats)
}

// ConfigLoader loads and validates the current configuration snapshot.
type ConfigLoader func() (Config, error)

// ScanMetrics captures M-SCAN timing, reparse count, and per-project Git invocation counts.
type ScanMetrics struct {
	StartedAt               time.Time
	CommittedAt             time.Time
	Duration                time.Duration
	ReparsedDocs            int
	GitInvocationsTotal     int
	GitInvocationsByProject map[string]int
}

// ScanMetricEvent reports a scan lifecycle measurement point for M-SCAN.
type ScanMetricEvent struct {
	Event                   string
	Timestamp               time.Time
	Duration                time.Duration
	ReparsedDocs            int
	GitInvocationsTotal     int
	GitInvocationsByProject map[string]int
}

// ScanResult summarizes a complete or coalesced multi-root scan run.
type ScanResult struct {
	Roots          []RootSyncResult
	DeletedRoots   int64
	Metrics        ScanMetrics
	Joined         bool
	ConfigReloaded bool
}

// RunOptions configures dependencies and hooks for a coordinated scan run.
type RunOptions struct {
	ConfigLoader  ConfigLoader
	Opener        RootOpener
	Store         IndexStore
	Discover      DiscoverOptions
	Sync          SyncOptions
	OnMetricEvent func(ScanMetricEvent)
}

// ConfigErrorKind classifies configuration failures.
type ConfigErrorKind string

const (
	ConfigErrorSyntax      ConfigErrorKind = "syntax"
	ConfigErrorVersion     ConfigErrorKind = "version"
	ConfigErrorInvalidRoot ConfigErrorKind = "invalid_root"
	ConfigErrorDuplicate   ConfigErrorKind = "duplicate_root"
	ConfigErrorContainment ConfigErrorKind = "contained_root"
	ConfigErrorHayate      ConfigErrorKind = "hayate"
)

// ConfigError reports why a configuration snapshot was rejected.
type ConfigError struct {
	Kind       ConfigErrorKind
	Path       string
	OtherPath  string
	Index      int
	OtherIndex int
	Err        error
}

func (e *ConfigError) Error() string {
	switch e.Kind {
	case ConfigErrorVersion:
		return fmt.Sprintf("unsupported config version: %v", e.Err)
	case ConfigErrorInvalidRoot:
		return fmt.Sprintf("invalid root %q: %v", e.Path, e.Err)
	case ConfigErrorDuplicate:
		return fmt.Sprintf("duplicate roots %q and %q", e.Path, e.OtherPath)
	case ConfigErrorContainment:
		return fmt.Sprintf("root %q contains or is contained by %q", e.Path, e.OtherPath)
	case ConfigErrorHayate:
		return fmt.Sprintf("invalid hayate settings %q: %v", e.Path, e.Err)
	default:
		return fmt.Sprintf("invalid config: %v", e.Err)
	}
}

// Unwrap returns the underlying cause.
func (e *ConfigError) Unwrap() error {
	return e.Err
}

// Config is a validated snapshot of config.jsonc.
type Config struct {
	Version int
	Roots   []Root
}

// Root is a validated scan root. Key follows the environment-specific
// comparison rules in docs/design/02_data_modeling.md.
type Root struct {
	Path        string
	Environment Environment
	Key         string
}

// RootParser converts a raw config root into a validated Root.
type RootParser func(raw string) (Root, error)

// NewConfig validates the schema version and root list. Parsing of each root
// is delegated so the comparison rules stay independent from path syntax.
func NewConfig(version int, rawRoots []string, parse RootParser) (Config, error) {
	if version != ConfigVersion {
		return Config{}, &ConfigError{
			Kind:       ConfigErrorVersion,
			Index:      -1,
			OtherIndex: -1,
			Err:        fmt.Errorf("got %d, want %d", version, ConfigVersion),
		}
	}
	config := Config{Version: version, Roots: make([]Root, 0, len(rawRoots))}
	for index, raw := range rawRoots {
		root, err := parse(raw)
		if err != nil {
			return Config{}, &ConfigError{
				Kind:       ConfigErrorInvalidRoot,
				Path:       raw,
				Index:      index,
				OtherIndex: -1,
				Err:        err,
			}
		}
		for otherIndex, other := range config.Roots {
			kind := ConfigErrorContainment
			if root.Equal(other) {
				kind = ConfigErrorDuplicate
			}
			if kind == ConfigErrorDuplicate || root.Contains(other) || other.Contains(root) {
				return Config{}, &ConfigError{
					Kind:       kind,
					Path:       root.Path,
					OtherPath:  other.Path,
					Index:      index,
					OtherIndex: otherIndex,
					Err:        fmt.Errorf("root %q conflicts with root %q", root.Path, other.Path),
				}
			}
		}
		config.Roots = append(config.Roots, root)
	}
	return config, nil
}

// Equal reports whether two roots identify the same location.
func (r Root) Equal(other Root) bool {
	return r.Environment == other.Environment && r.Key == other.Key
}

// Contains reports whether other is the same root or lies below r.
func (r Root) Contains(other Root) bool {
	return r.Environment == other.Environment && keyContains(r.Key, other.Key)
}

func keyContains(parent, child string) bool {
	if parent == child {
		return true
	}
	if !strings.HasPrefix(child, parent) {
		return false
	}
	if strings.HasSuffix(parent, `\`) {
		return true
	}
	return child[len(parent)] == '\\'
}
