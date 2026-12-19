package project

import (
	"context"
	"errors"

	"tenkyu/internal/features/scan"
)

// ProjectStatus represents the derived activity/connectivity state of a project.
type ProjectStatus string

const (
	ProjectStatusActive  ProjectStatus = "active"
	ProjectStatusIdle    ProjectStatus = "idle"
	ProjectStatusOffline ProjectStatus = "offline"
)

// ProgressBasis names what progress_percent and status were counted from (spec 004).
type ProgressBasis string

const (
	ProgressBasisPhases ProgressBasis = "phases"
	ProgressBasisTasks  ProgressBasis = "tasks"
)

// EditReasonCode identifies why a document cannot be edited (design 02 §5).
type EditReasonCode string

const (
	EditReasonCapabilityUnchecked         EditReasonCode = "capability_unchecked"
	EditReasonBoundaryCheckFailed         EditReasonCode = "boundary_check_failed"
	EditReasonAttributesUnavailable       EditReasonCode = "attributes_unavailable"
	EditReasonAttributesMissing           EditReasonCode = "attributes_missing"
	EditReasonConfigurationNotAllowlisted EditReasonCode = "configuration_not_allowlisted"
	EditReasonWorktreeReadOnly            EditReasonCode = "worktree_read_only"
)

// EditCapability describes whether a document can be edited and why if not.
type EditCapability struct {
	Editable   bool            `json:"editable"`
	ReasonCode *EditReasonCode `json:"reason_code"`
}

// EditCapabilityTarget identifies the document being checked for edit capability.
type EditCapabilityTarget struct {
	Environment  scan.Environment
	RootPath     string
	ProjectPath  string
	RelativePath string
	DocumentID   int64
}

// EditCapabilityChecker determines document editability and returns a reason code when disabled.
type EditCapabilityChecker interface {
	CheckEditCapability(ctx context.Context, target EditCapabilityTarget) EditCapability
}

// DefaultEditCapabilityChecker is the worker-less fallback (Windows editable, WSL capability_unchecked).
type DefaultEditCapabilityChecker struct{}

// CheckEditCapability returns editable=true for Windows and capability_unchecked for WSL2.
func (DefaultEditCapabilityChecker) CheckEditCapability(_ context.Context, target EditCapabilityTarget) EditCapability {
	switch target.Environment {
	case scan.EnvironmentWindows:
		return EditCapability{Editable: true}
	case scan.EnvironmentWSL2:
		code := EditReasonCapabilityUnchecked
		return EditCapability{Editable: false, ReasonCode: &code}
	default:
		code := EditReasonBoundaryCheckFailed
		return EditCapability{Editable: false, ReasonCode: &code}
	}
}

// DocumentBlockKind identifies a safe rendered Markdown block element.
type DocumentBlockKind string

const (
	BlockKindParagraph DocumentBlockKind = "paragraph"
	BlockKindHeading   DocumentBlockKind = "heading"
	BlockKindListItem  DocumentBlockKind = "list_item"
	BlockKindCode      DocumentBlockKind = "code"
	BlockKindTask      DocumentBlockKind = "task"
	// BlockKindImage carries the alt text in Text and the image to load in ImageID (spec 005).
	BlockKindImage DocumentBlockKind = "image"
)

// DocumentBlock represents one safe Markdown block derived from the document AST.
type DocumentBlock struct {
	Kind         DocumentBlockKind `json:"kind"`
	Text         string            `json:"text"`
	StartLine    int               `json:"start_line"`
	EndLine      int               `json:"end_line"`
	Level        int               `json:"level,omitempty"`
	DocumentID   int64             `json:"document_id,omitempty"`
	Done         *bool             `json:"done,omitempty"`
	MarkerOffset *int64            `json:"marker_offset,omitempty"`
	ImageID      int64             `json:"image_id,omitempty"`
}

// RootSummary summarizes a registered root and its latest scan state.
type RootSummary struct {
	ID          int64            `json:"id"`
	DisplayPath string           `json:"display_path"`
	Environment scan.Environment `json:"environment"`
	ScanState   scan.ScanState   `json:"scan_state"`
}

// ProjectSummary holds aggregated project metadata, progress, and Git info for listing and detail headers.
type ProjectSummary struct {
	ID               string                 `json:"id"`
	RootID           int64                  `json:"root_id"`
	RootPath         string                 `json:"root_path"`
	Environment      scan.Environment       `json:"environment"`
	RootScanState    scan.ScanState         `json:"root_scan_state"`
	Name             string                 `json:"name"`
	Summary          string                 `json:"summary"`
	TechStack        []string               `json:"tech_stack"`
	LastUpdatedAt    *string                `json:"last_updated_at"`
	GitBranch        *string                `json:"git_branch"`
	LastCommitAt     *string                `json:"last_commit_at"`
	LastCommitMsg    *string                `json:"last_commit_msg"`
	GitMissingReason *scan.GitMissingReason `json:"git_missing_reason"`
	CompletedTasks   int                    `json:"completed_tasks"`
	TotalTasks       int                    `json:"total_tasks"`
	PhasesCompleted  *int                   `json:"phases_completed"`
	PhasesTotal      *int                   `json:"phases_total"`
	ProgressBasis    ProgressBasis          `json:"progress_basis"`
	ProgressPercent  *int                   `json:"progress_percent"`
	Status           ProjectStatus          `json:"status"`
	Preset           string                 `json:"preset"`
	OriginURL        *string                `json:"origin_url"`
	OriginLabel      *string                `json:"origin_label"`
	IndexedAt        string                 `json:"indexed_at"`
	WorktreeCount    int                    `json:"worktree_count"`
	IconImageID      *int64                 `json:"icon_image_id"`
	BannerImageID    *int64                 `json:"banner_image_id"`
}

// ProjectList is the response returned by ListProjects.
type ProjectList struct {
	Roots       []RootSummary    `json:"roots"`
	Projects    []ProjectSummary `json:"projects"`
	ConfigError *string          `json:"config_error"`
}

// DocumentDetail holds indexed document metadata, headings, safe blocks, and edit capability.
type DocumentDetail struct {
	ID             int64           `json:"id"`
	ProjectID      string          `json:"project_id"`
	RelativePath   string          `json:"relative_path"`
	Revision       string          `json:"revision"`
	MtimeNS        int64           `json:"mtime_ns"`
	UpdatedAt      string          `json:"updated_at"`
	Headings       []scan.Heading  `json:"headings"`
	Blocks         []DocumentBlock `json:"blocks"`
	Editable       bool            `json:"editable"`
	EditReasonCode *EditReasonCode `json:"edit_reason_code"`
	UpdatePending  bool            `json:"update_pending"`
}

// WorktreeSummary describes one worktree of a project for the detail switcher.
type WorktreeSummary struct {
	Name             string                 `json:"name"`
	HeadBranch       *string                `json:"head_branch"`
	IsRepresentative bool                   `json:"is_representative"`
	CompletedTasks   int                    `json:"completed_tasks"`
	TotalTasks       int                    `json:"total_tasks"`
	PhasesCompleted  *int                   `json:"phases_completed"`
	PhasesTotal      *int                   `json:"phases_total"`
	ProgressBasis    ProgressBasis          `json:"progress_basis"`
	ProgressPercent  *int                   `json:"progress_percent"`
	GitBranch        *string                `json:"git_branch"`
	LastCommitAt     *string                `json:"last_commit_at"`
	LastCommitMsg    *string                `json:"last_commit_msg"`
	GitMissingReason *scan.GitMissingReason `json:"git_missing_reason"`
	IconImageID      *int64                 `json:"icon_image_id"`
	BannerImageID    *int64                 `json:"banner_image_id"`
}

// ProjectDetail holds one project summary, its worktrees, and the shown worktree's documents.
type ProjectDetail struct {
	Project          ProjectSummary    `json:"project"`
	Worktrees        []WorktreeSummary `json:"worktrees"`
	Worktree         string            `json:"worktree"`
	WorktreeFallback bool              `json:"worktree_fallback"`
	Documents        []DocumentDetail  `json:"documents"`
}

// RootRecord represents a persisted root row.
type RootRecord struct {
	ID          int64
	DisplayPath string
	Environment scan.Environment
	ScanState   scan.ScanState
}

// ProjectRecord represents a persisted project row with aggregated document and task stats.
type ProjectRecord struct {
	ID               string
	RootID           int64
	RootDisplayPath  string
	RootPath         string
	Environment      scan.Environment
	RootScanState    scan.ScanState
	Name             string
	Summary          string
	TechStack        []string
	MaxMtimeNS       *int64
	GitBranch        *string
	LastCommitAt     *string
	LastCommitMsg    *string
	GitMissingReason *scan.GitMissingReason
	CompletedTasks   int
	TotalTasks       int
	PhasesCompleted  *int
	PhasesTotal      *int
	Preset           string
	OriginURL        *string
	IndexedAt        string
	// DocumentRootPath is the representative worktree directory that document paths are relative to.
	DocumentRootPath string
	WorktreeCount    int
	IconImageID      *int64
	BannerImageID    *int64
}

// WorktreeRecord represents a persisted worktree row with its task counts.
type WorktreeRecord struct {
	Name             string
	RootPath         string
	HeadBranch       *string
	IsRepresentative bool
	GitBranch        *string
	LastCommitAt     *string
	LastCommitMsg    *string
	GitMissingReason *scan.GitMissingReason
	CompletedTasks   int
	TotalTasks       int
	PhasesCompleted  *int
	PhasesTotal      *int
	IconImageID      *int64
	BannerImageID    *int64
}

// TaskRecord represents a persisted task row belonging to a document.
type TaskRecord struct {
	DocumentID   int64
	MarkerOffset int64
	Label        string
	Done         bool
}

// DocumentRecord represents a persisted document row with its headings, tasks, and pending flag.
type DocumentRecord struct {
	ID            int64
	ProjectID     string
	RelativePath  string
	MtimeNS       int64
	Revision      string
	Body          string
	Headings      []scan.Heading
	Tasks         []TaskRecord
	UpdatePending bool
	// Images maps each indexed worktree-relative image path of the document to its image ID.
	Images map[string]int64
}

// Repository loads indexed roots, projects, and documents from persistent storage.
type Repository interface {
	ListRoots(ctx context.Context) ([]RootRecord, error)
	ListProjects(ctx context.Context) ([]ProjectRecord, error)
	GetProject(ctx context.Context, id string) (ProjectRecord, bool, error)
	ListWorktrees(ctx context.Context, projectID string) ([]WorktreeRecord, error)
	ListProjectDocuments(ctx context.Context, projectID, worktree string) ([]DocumentRecord, error)
}

// BlockParser builds safe document blocks from a stored document's body, tasks and images.
type BlockParser func(doc DocumentRecord) []DocumentBlock

var (
	// ErrInvalidProjectID reports a malformed project identifier at the service boundary.
	ErrInvalidProjectID = errors.New("invalid project id")
	// ErrProjectNotFound reports an unknown or unregistered project identifier.
	ErrProjectNotFound = errors.New("project not found")
)
