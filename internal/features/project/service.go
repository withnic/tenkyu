package project

import (
	"context"
	"errors"
	"math"
	"sort"
	"strings"
	"time"

	"tenkyu/internal/features/scan"
)

const (
	projectIDHexLen = 32
	percentScale    = 100
)

// ServiceOptions configures dependencies for the project query service.
type ServiceOptions struct {
	EditChecker         EditCapabilityChecker
	ParseBlocks         BlockParser
	ConfigErrorProvider func() error
	ImageLocator        ImageLocator
	ImageReader         ImageFileReader
}

// Service implements project listing and document detail retrieval rules.
type Service struct {
	repo                Repository
	editChecker         EditCapabilityChecker
	parseBlocks         BlockParser
	configErrorProvider func() error
	imageLocator        ImageLocator
	imageReader         ImageFileReader
}

// NewService constructs a project Service with default capability checker and block parser when omitted.
func NewService(repo Repository, opts ServiceOptions) *Service {
	checker := opts.EditChecker
	if checker == nil {
		checker = DefaultEditCapabilityChecker{}
	}
	parser := opts.ParseBlocks
	if parser == nil {
		parser = ParseDocumentBlocks
	}
	return &Service{
		repo:                repo,
		editChecker:         checker,
		parseBlocks:         parser,
		configErrorProvider: opts.ConfigErrorProvider,
		imageLocator:        opts.ImageLocator,
		imageReader:         opts.ImageReader,
	}
}

// ValidateProjectID enforces the 32-character lowercase hex format of project IDs.
func ValidateProjectID(id string) error {
	if len(id) != projectIDHexLen {
		return ErrInvalidProjectID
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		isDigit := c >= '0' && c <= '9'
		isHexLower := c >= 'a' && c <= 'f'
		if !isDigit && !isHexLower {
			return ErrInvalidProjectID
		}
	}
	return nil
}

// ComputeProgress clamps counts and rounds task completion percentage to the nearest integer.
func ComputeProgress(completed, total int) (int, int, *int) {
	if total <= 0 {
		return 0, 0, nil
	}
	if completed < 0 {
		completed = 0
	}
	if completed > total {
		completed = total
	}
	pct := int(math.Round(float64(completed) * percentScale / float64(total)))
	return completed, total, &pct
}

// ProgressCounts is the basis-selected progress of a project or worktree (spec 004).
type ProgressCounts struct {
	Basis           ProgressBasis
	Completed       int
	Total           int
	Percent         *int
	PhasesCompleted *int
	PhasesTotal     *int
}

// SelectProgress counts phases when the worktree has any and tasks otherwise (design 02 §3).
func SelectProgress(phasesCompleted, phasesTotal *int, tasksCompleted, tasksTotal int) ProgressCounts {
	if phasesTotal != nil && *phasesTotal > 0 {
		done := 0
		if phasesCompleted != nil {
			done = *phasesCompleted
		}
		completed, total, pct := ComputeProgress(done, *phasesTotal)
		return ProgressCounts{
			Basis: ProgressBasisPhases, Completed: completed, Total: total, Percent: pct,
			PhasesCompleted: &completed, PhasesTotal: &total,
		}
	}
	completed, total, pct := ComputeProgress(tasksCompleted, tasksTotal)
	return ProgressCounts{Basis: ProgressBasisTasks, Completed: completed, Total: total, Percent: pct}
}

// ComputeStatus derives project status with offline taking precedence over active and idle.
func ComputeStatus(rootState scan.ScanState, completed, total int) ProjectStatus {
	if rootState == scan.ScanStateOffline {
		return ProjectStatusOffline
	}
	if total > completed {
		return ProjectStatusActive
	}
	return ProjectStatusIdle
}

// NormalizeTechStack trims, deduplicates, and sorts technology tags alphabetically.
func NormalizeTechStack(tags []string) []string {
	if len(tags) == 0 {
		return []string{}
	}
	seen := make(map[string]struct{}, len(tags))
	out := make([]string, 0, len(tags))
	for _, tag := range tags {
		trimmed := strings.TrimSpace(tag)
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	sort.Strings(out)
	return out
}

// BuildProjectSummary converts a persisted ProjectRecord into an API-ready ProjectSummary.
func BuildProjectSummary(rec ProjectRecord) ProjectSummary {
	completed, total, _ := ComputeProgress(rec.CompletedTasks, rec.TotalTasks)
	progress := SelectProgress(rec.PhasesCompleted, rec.PhasesTotal, rec.CompletedTasks, rec.TotalTasks)
	status := ComputeStatus(rec.RootScanState, progress.Completed, progress.Total)
	stack := NormalizeTechStack(rec.TechStack)

	var lastUpdatedAt *string
	if rec.MaxMtimeNS != nil {
		formatted := time.Unix(0, *rec.MaxMtimeNS).UTC().Format(time.RFC3339)
		lastUpdatedAt = &formatted
	}

	gitBranch, lastCommitAt, lastCommitMsg, missingReason := normalizeGitFields(rec)

	return ProjectSummary{
		ID:               rec.ID,
		RootID:           rec.RootID,
		RootPath:         rec.RootPath,
		Environment:      rec.Environment,
		RootScanState:    rec.RootScanState,
		Name:             rec.Name,
		Summary:          rec.Summary,
		TechStack:        stack,
		LastUpdatedAt:    lastUpdatedAt,
		GitBranch:        gitBranch,
		LastCommitAt:     lastCommitAt,
		LastCommitMsg:    lastCommitMsg,
		GitMissingReason: missingReason,
		CompletedTasks:   completed,
		TotalTasks:       total,
		PhasesCompleted:  progress.PhasesCompleted,
		PhasesTotal:      progress.PhasesTotal,
		ProgressBasis:    progress.Basis,
		ProgressPercent:  progress.Percent,
		Status:           status,
		Preset:           rec.Preset,
		OriginURL:        validOriginURL(rec.OriginURL),
		OriginLabel:      OriginLabel(rec.OriginURL),
		IndexedAt:        rec.IndexedAt,
		WorktreeCount:    rec.WorktreeCount,
		IconImageID:      cloneInt64Ptr(rec.IconImageID),
		BannerImageID:    cloneInt64Ptr(rec.BannerImageID),
	}
}

func normalizeGitFields(rec ProjectRecord) (*string, *string, *string, *scan.GitMissingReason) {
	if rec.Environment == scan.EnvironmentWSL2 {
		reason := scan.GitMissingWSL
		return nil, nil, nil, &reason
	}
	if rec.GitMissingReason != nil {
		reason := *rec.GitMissingReason
		return nil, nil, nil, &reason
	}
	return cloneStrPtr(rec.GitBranch), cloneStrPtr(rec.LastCommitAt), cloneStrPtr(rec.LastCommitMsg), nil
}

func cloneStrPtr(p *string) *string {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

// ListProjects returns all indexed roots and summarized projects ordered by name and ID.
func (s *Service) ListProjects(ctx context.Context) (ProjectList, error) {
	if s == nil || s.repo == nil {
		return ProjectList{}, errors.New("project service is not initialized")
	}
	rootRecords, err := s.repo.ListRoots(ctx)
	if err != nil {
		return ProjectList{}, err
	}
	projectRecords, err := s.repo.ListProjects(ctx)
	if err != nil {
		return ProjectList{}, err
	}

	roots := make([]RootSummary, 0, len(rootRecords))
	for _, r := range rootRecords {
		roots = append(roots, RootSummary(r))
	}

	projects := make([]ProjectSummary, 0, len(projectRecords))
	for _, p := range projectRecords {
		projects = append(projects, BuildProjectSummary(p))
	}
	sort.Slice(projects, func(i, j int) bool {
		li := strings.ToLower(projects[i].Name)
		lj := strings.ToLower(projects[j].Name)
		if li != lj {
			return li < lj
		}
		if projects[i].Name != projects[j].Name {
			return projects[i].Name < projects[j].Name
		}
		return projects[i].ID < projects[j].ID
	})

	var configErr *string
	if s.configErrorProvider != nil {
		if err := s.configErrorProvider(); err != nil {
			msg := err.Error()
			configErr = &msg
		}
	}

	return ProjectList{
		Roots:       roots,
		Projects:    projects,
		ConfigError: configErr,
	}, nil
}

// GetProjectDetail returns the named worktree's documents; an empty or unknown name shows the representative.
func (s *Service) GetProjectDetail(ctx context.Context, id, worktree string) (ProjectDetail, error) {
	if s == nil || s.repo == nil {
		return ProjectDetail{}, errors.New("project service is not initialized")
	}
	if err := ValidateProjectID(id); err != nil {
		return ProjectDetail{}, err
	}
	projRec, found, err := s.repo.GetProject(ctx, id)
	if err != nil {
		return ProjectDetail{}, err
	}
	if !found {
		return ProjectDetail{}, ErrProjectNotFound
	}
	wtRecords, err := s.repo.ListWorktrees(ctx, id)
	if err != nil {
		return ProjectDetail{}, err
	}
	shown, fallback := selectWorktree(wtRecords, worktree)

	docRecords, err := s.repo.ListProjectDocuments(ctx, id, shown.Name)
	if err != nil {
		return ProjectDetail{}, err
	}
	docRoot := shown.RootPath
	if docRoot == "" {
		docRoot = documentRootPath(projRec)
	}

	docs := make([]DocumentDetail, 0, len(docRecords))
	for _, doc := range docRecords {
		headings := doc.Headings
		if headings == nil {
			headings = []scan.Heading{}
		}
		blocks := s.parseBlocks(doc)
		if blocks == nil {
			blocks = []DocumentBlock{}
		}
		capRes := deniedCapability(EditReasonWorktreeReadOnly)
		if shown.IsRepresentative {
			capRes = s.editChecker.CheckEditCapability(ctx, EditCapabilityTarget{
				Environment:  projRec.Environment,
				RootPath:     projRec.RootDisplayPath,
				ProjectPath:  docRoot,
				RelativePath: doc.RelativePath,
				DocumentID:   doc.ID,
			})
		}
		reason := capRes.ReasonCode
		if capRes.Editable {
			reason = nil
		}
		docs = append(docs, DocumentDetail{
			ID:             doc.ID,
			ProjectID:      doc.ProjectID,
			RelativePath:   doc.RelativePath,
			Revision:       doc.Revision,
			MtimeNS:        doc.MtimeNS,
			UpdatedAt:      time.Unix(0, doc.MtimeNS).UTC().Format(time.RFC3339),
			Headings:       headings,
			Blocks:         blocks,
			Editable:       capRes.Editable,
			EditReasonCode: reason,
			UpdatePending:  doc.UpdatePending,
		})
	}

	worktrees := make([]WorktreeSummary, 0, len(wtRecords))
	for _, wt := range wtRecords {
		worktrees = append(worktrees, buildWorktreeSummary(projRec.Environment, wt))
	}

	return ProjectDetail{
		Project:          BuildProjectSummary(projRec),
		Worktrees:        worktrees,
		Worktree:         shown.Name,
		WorktreeFallback: fallback,
		Documents:        docs,
	}, nil
}

// selectWorktree matches requested exactly against stored names, falling back to the representative (spec 003).
func selectWorktree(records []WorktreeRecord, requested string) (WorktreeRecord, bool) {
	var rep WorktreeRecord
	hasRep := false
	for _, wt := range records {
		if requested != "" && wt.Name == requested {
			return wt, false
		}
		if wt.IsRepresentative && !hasRep {
			rep = wt
			hasRep = true
		}
	}
	if !hasRep {
		rep = WorktreeRecord{IsRepresentative: true}
	}
	return rep, requested != ""
}

func buildWorktreeSummary(env scan.Environment, wt WorktreeRecord) WorktreeSummary {
	completed, total, _ := ComputeProgress(wt.CompletedTasks, wt.TotalTasks)
	progress := SelectProgress(wt.PhasesCompleted, wt.PhasesTotal, wt.CompletedTasks, wt.TotalTasks)
	gitBranch, commitAt, commitMsg, missing := normalizeGitFields(ProjectRecord{
		Environment:      env,
		GitBranch:        wt.GitBranch,
		LastCommitAt:     wt.LastCommitAt,
		LastCommitMsg:    wt.LastCommitMsg,
		GitMissingReason: wt.GitMissingReason,
	})
	return WorktreeSummary{
		Name:             wt.Name,
		HeadBranch:       cloneStrPtr(wt.HeadBranch),
		IsRepresentative: wt.IsRepresentative,
		CompletedTasks:   completed,
		TotalTasks:       total,
		PhasesCompleted:  progress.PhasesCompleted,
		PhasesTotal:      progress.PhasesTotal,
		ProgressBasis:    progress.Basis,
		ProgressPercent:  progress.Percent,
		GitBranch:        gitBranch,
		LastCommitAt:     commitAt,
		LastCommitMsg:    commitMsg,
		GitMissingReason: missing,
		IconImageID:      cloneInt64Ptr(wt.IconImageID),
		BannerImageID:    cloneInt64Ptr(wt.BannerImageID),
	}
}

func cloneInt64Ptr(p *int64) *int64 {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func documentRootPath(rec ProjectRecord) string {
	if rec.DocumentRootPath != "" {
		return rec.DocumentRootPath
	}
	return rec.RootPath
}
