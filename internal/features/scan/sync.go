package scan

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// DocumentKey uniquely identifies an indexed document for per-document locking.
type DocumentKey struct {
	ProjectID    string
	Worktree     string
	RelativePath string
}

// NewDocumentKey normalizes a lock key for a document of a standalone project's unnamed worktree.
func NewDocumentKey(projectID, relativePath string, env Environment) DocumentKey {
	return NewWorktreeDocumentKey(projectID, "", relativePath, env)
}

// NewWorktreeDocumentKey normalizes a document lock key for the worktree and root environment.
func NewWorktreeDocumentKey(projectID, worktree, relativePath string, env Environment) DocumentKey {
	return DocumentKey{
		ProjectID:    projectID,
		Worktree:     relPathKey(worktree, env),
		RelativePath: relPathKey(normalizeRelPath(relativePath), env),
	}
}

type docLockEntry struct {
	mu   sync.Mutex
	refs int
}

// DocumentLocker serializes scan commits and task edits per document.
type DocumentLocker struct {
	mu      sync.Mutex
	entries map[DocumentKey]*docLockEntry
}

// NewDocumentLocker creates an empty per-document lock table.
func NewDocumentLocker() *DocumentLocker {
	return &DocumentLocker{
		entries: make(map[DocumentKey]*docLockEntry),
	}
}

// Lock acquires exclusive access for key and returns an idempotent unlock callback.
func (l *DocumentLocker) Lock(key DocumentKey) func() {
	return l.LockMany([]DocumentKey{key})
}

// LockMany acquires locks for keys in deterministic order to prevent deadlocks.
func (l *DocumentLocker) LockMany(keys []DocumentKey) func() {
	if l == nil || len(keys) == 0 {
		return func() {}
	}
	sorted := make([]DocumentKey, len(keys))
	copy(sorted, keys)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].ProjectID != sorted[j].ProjectID {
			return sorted[i].ProjectID < sorted[j].ProjectID
		}
		if sorted[i].Worktree != sorted[j].Worktree {
			return sorted[i].Worktree < sorted[j].Worktree
		}
		return sorted[i].RelativePath < sorted[j].RelativePath
	})

	unique := make([]DocumentKey, 0, len(sorted))
	for _, k := range sorted {
		if len(unique) > 0 && unique[len(unique)-1] == k {
			continue
		}
		unique = append(unique, k)
	}

	acquired := make([]*docLockEntry, 0, len(unique))
	l.mu.Lock()
	if l.entries == nil {
		l.entries = make(map[DocumentKey]*docLockEntry)
	}
	for _, k := range unique {
		entry := l.entries[k]
		if entry == nil {
			entry = &docLockEntry{}
			l.entries[k] = entry
		}
		entry.refs++
		acquired = append(acquired, entry)
	}
	l.mu.Unlock()

	for _, entry := range acquired {
		entry.mu.Lock()
	}

	var once sync.Once
	return func() {
		once.Do(func() {
			for i := len(acquired) - 1; i >= 0; i-- {
				acquired[i].mu.Unlock()
			}
			l.mu.Lock()
			for i, k := range unique {
				entry := acquired[i]
				entry.refs--
				if entry.refs == 0 && l.entries[k] == entry {
					delete(l.entries, k)
				}
			}
			l.mu.Unlock()
		})
	}
}

// UpdateTracker records source writes per document so scans skip in-flight or unreaped writers (design 02 §4).
type UpdateTracker struct {
	mu    sync.Mutex
	gens  map[DocumentKey]uint64
	holds map[DocumentKey]int
}

// NewUpdateTracker creates an empty tracker.
func NewUpdateTracker() *UpdateTracker {
	return &UpdateTracker{gens: make(map[DocumentKey]uint64), holds: make(map[DocumentKey]int)}
}

// BeginWrite holds key until the returned release runs and, when exited is non-nil, until exited closes.
func (t *UpdateTracker) BeginWrite(key DocumentKey) func(exited <-chan struct{}) {
	if t == nil {
		return func(<-chan struct{}) {}
	}
	t.mu.Lock()
	t.ensure()
	t.gens[key]++
	t.holds[key]++
	t.mu.Unlock()
	var once sync.Once
	finish := func() {
		t.mu.Lock()
		t.gens[key]++
		t.holds[key]--
		if t.holds[key] <= 0 {
			delete(t.holds, key)
		}
		t.mu.Unlock()
	}
	return func(exited <-chan struct{}) {
		once.Do(func() {
			if exited == nil {
				finish()
				return
			}
			select {
			case <-exited:
				finish()
			default:
				go func() {
					<-exited
					finish()
				}()
			}
		})
	}
}

// Generation returns a counter that changes whenever a write on key starts or finishes.
func (t *UpdateTracker) Generation(key DocumentKey) uint64 {
	if t == nil {
		return 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.gens[key]
}

// Held reports whether a writer on key is running or its worker has not been reaped.
func (t *UpdateTracker) Held(key DocumentKey) bool {
	if t == nil {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.holds[key] > 0
}

// Stable reports whether key is not held and no write started or finished since gen was read.
func (t *UpdateTracker) Stable(key DocumentKey, gen uint64) bool {
	if t == nil {
		return true
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.holds[key] == 0 && t.gens[key] == gen
}

func (t *UpdateTracker) ensure() {
	if t.gens == nil {
		t.gens = make(map[DocumentKey]uint64)
	}
	if t.holds == nil {
		t.holds = make(map[DocumentKey]int)
	}
}

// StoredDocument represents a persisted document row loaded from the index store.
type StoredDocument struct {
	ID            int64
	ProjectID     string
	RelativePath  string
	MtimeNS       int64
	Size          int64
	Revision      string
	Body          string
	PendingUpdate bool
}

// StoredWorktree represents a persisted worktree row and its documents.
type StoredWorktree struct {
	ID               int64
	Name             string
	PathKey          string
	RootPath         string
	HeadBranch       *string
	IsRepresentative bool
	Git              GitMetadata
	Phases           StoredPhases
	Documents        []StoredDocument
}

// StoredPhases is the phase count of a worktree row; nil Total means the worktree has no phases.
type StoredPhases struct {
	Total     *int
	Completed *int
	Stamp     *string
}

// StoredProject represents a persisted project row and its worktrees.
type StoredProject struct {
	ID        string
	PathKey   string
	RootPath  string
	Name      string
	Summary   string
	TechStack []string
	Preset    string
	OriginURL *string
	IndexedAt string
	Worktrees []StoredWorktree
}

// Representative returns the stored representative worktree, or nil when none is marked.
func (p *StoredProject) Representative() *StoredWorktree {
	for i := range p.Worktrees {
		if p.Worktrees[i].IsRepresentative {
			return &p.Worktrees[i]
		}
	}
	return nil
}

// StoredRootSnapshot holds the indexed state of one registered root.
type StoredRootSnapshot struct {
	Exists   bool
	ID       int64
	Root     Root
	State    ScanState
	Projects []StoredProject
}

// DocumentAction classifies the sync decision for one document.
type DocumentAction string

const (
	DocumentActionKeep    DocumentAction = "keep"
	DocumentActionReindex DocumentAction = "reindex"
	DocumentActionDelete  DocumentAction = "delete"
)

// DocumentDiff records the planned sync action and reason for a document.
type DocumentDiff struct {
	RelativePath string
	Action       DocumentAction
	Reason       string
	Discovered   *DiscoveredDocument
	Existing     *StoredDocument
}

// WorktreeDiff records the planned sync actions for a discovered or missing worktree.
type WorktreeDiff struct {
	Name       string
	RelPath    string
	Delete     bool
	Discovered *DiscoveredWorktree
	Existing   *StoredWorktree
	Documents  []DocumentDiff
}

// ProjectDiff records the planned sync actions for a discovered or missing project.
type ProjectDiff struct {
	ProjectID  string
	RelPath    string
	Delete     bool
	Discovered *DiscoveredProject
	Existing   *StoredProject
	Worktrees  []WorktreeDiff
}

// RootSyncPlan describes all document and project changes planned for a root.
type RootSyncPlan struct {
	Root     Root
	State    ScanState
	Reached  bool
	Projects []ProjectDiff
}

// UpsertDocumentInput carries parsed document data to persist in the index.
type UpsertDocumentInput struct {
	ExistingID   int64
	RelativePath string
	MtimeNS      int64
	Size         int64
	Revision     string
	Body         string
	Headings     []Heading
	Tasks        []ExtractedTask
	ClearPending bool
	// Images are the document's local image paths in order (spec 005).
	Images []string
}

// WorktreeCommit carries the worktree row and its document changes; Git is written to the worktree row.
type WorktreeCommit struct {
	ExistingID        int64
	Name              string
	PathKey           string
	RootPath          string
	HeadBranch        *string
	IsRepresentative  bool
	Git               GitMetadata
	Phases            StoredPhases
	UpsertDocuments   []UpsertDocumentInput
	DeleteDocumentIDs []int64
	// IconRelPath and BannerRelPath are worktree-relative image paths; empty means none (spec 005).
	IconRelPath   string
	BannerRelPath string
}

// ProjectCommit carries all atomic updates and deletions for one project.
type ProjectCommit struct {
	ID                string
	PathKey           string
	RootPath          string
	Name              string
	Summary           string
	TechStack         []string
	Preset            string
	OriginURL         *string
	IndexedAt         string
	Worktrees         []WorktreeCommit
	DeleteWorktreeIDs []int64
}

// RootCommit carries the atomic index changes for one registered root.
type RootCommit struct {
	Root             Root
	State            ScanState
	Reached          bool
	UpsertProjects   []ProjectCommit
	DeleteProjectIDs []string
}

// IndexStore abstracts index snapshot loading, atomic commit, and root removal.
type IndexStore interface {
	LoadRootSnapshot(ctx context.Context, root Root) (StoredRootSnapshot, error)
	CommitRoot(ctx context.Context, commit RootCommit) error
	ListDocumentKeysForUnregisteredRoots(ctx context.Context, activeRootKeys []string) ([]DocumentKey, error)
	DeleteUnregisteredRoots(ctx context.Context, activeRootKeys []string) (int64, error)
}

// MarkdownParser extracts headings, tasks, and summary from Markdown bytes.
type MarkdownParser func(raw []byte) ExtractedDocument

// SyncOptions configures dependencies for incremental root synchronization.
type SyncOptions struct {
	Clock        Clock
	GitExtractor GitExtractor
	ParseDoc     MarkdownParser
	Locker       *DocumentLocker
	Updates      *UpdateTracker
}

// RootSyncResult summarizes the outcome of synchronizing one registered root.
type RootSyncResult struct {
	Root                    Root
	State                   ScanState
	Reached                 bool
	ReparsedDocs            int
	DeletedDocs             int
	DeletedProjects         int
	GitInvocationsTotal     int
	GitInvocationsByProject map[string]int
	Failures                []DiscoveryFailure
	Warnings                []DiscoveryWarning
}

// NeedsReindex reports whether a discovered document differs from its stored row.
func NeedsReindex(discovered DiscoveredDocument, existing *StoredDocument) (bool, string) {
	if existing == nil {
		return true, "new"
	}
	if existing.PendingUpdate {
		return true, "pending_update"
	}
	if existing.MtimeNS != discovered.MtimeNS {
		return true, "mtime_changed"
	}
	if existing.Size != discovered.Size {
		return true, "size_changed"
	}
	return false, "unchanged"
}

// IsDirDeletable reports whether missing entries under relDir were completely enumerated.
func IsDirDeletable(relDir string, discovery RootDiscovery) bool {
	if !discovery.Reached {
		return false
	}
	env := discovery.Root.Environment
	norm := normalizeRelPath(relDir)

	incompleteSet := make(map[string]struct{}, len(discovery.IncompleteDirs)+len(discovery.Failures))
	for _, dir := range discovery.IncompleteDirs {
		incompleteSet[relPathKey(normalizeRelPath(dir), env)] = struct{}{}
	}
	for _, f := range discovery.Failures {
		incompleteSet[relPathKey(normalizeRelPath(f.Scope), env)] = struct{}{}
	}

	cur := norm
	for {
		if _, blocked := incompleteSet[relPathKey(cur, env)]; blocked {
			return false
		}
		if cur == "" {
			break
		}
		cur = parentRelDir(cur)
	}

	if len(discovery.Failures) == 0 && len(discovery.IncompleteDirs) == 0 && discovery.State == ScanStateReady {
		return true
	}

	completedSet := make(map[string]struct{}, len(discovery.CompletedDirs))
	for _, dir := range discovery.CompletedDirs {
		completedSet[relPathKey(normalizeRelPath(dir), env)] = struct{}{}
	}
	if _, ok := completedSet[relPathKey(norm, env)]; ok {
		return true
	}

	if len(discovery.IncompleteDirs) == 0 {
		for _, f := range discovery.Failures {
			switch f.Kind {
			case FailureTimeout, FailureCancelled, FailureIO:
				return false
			}
		}
	}

	cur = norm
	for {
		if _, ok := completedSet[relPathKey(cur, env)]; ok {
			return true
		}
		if cur == "" {
			break
		}
		cur = parentRelDir(cur)
	}
	return false
}

// PlanRootSync computes per-project, per-worktree and per-document sync actions from discovery and snapshot.
func PlanRootSync(discovery RootDiscovery, snapshot StoredRootSnapshot) RootSyncPlan {
	if !discovery.Reached {
		return RootSyncPlan{
			Root:    discovery.Root,
			State:   ScanStateOffline,
			Reached: false,
		}
	}
	env := discovery.Root.Environment

	existingByID := make(map[string]*StoredProject, len(snapshot.Projects))
	for i := range snapshot.Projects {
		p := &snapshot.Projects[i]
		existingByID[p.ID] = p
	}

	seenProjects := make(map[string]struct{}, len(discovery.Projects))
	projectDiffs := make([]ProjectDiff, 0, len(discovery.Projects)+len(snapshot.Projects))

	for i := range discovery.Projects {
		dp := discovery.Projects[i]
		seenProjects[dp.ID] = struct{}{}
		existingProj := existingByID[dp.ID]

		existingWorktrees := make(map[string]*StoredWorktree)
		if existingProj != nil {
			for j := range existingProj.Worktrees {
				ew := &existingProj.Worktrees[j]
				existingWorktrees[relPathKey(ew.Name, env)] = ew
			}
		}

		worktrees := ProjectWorktrees(dp)
		seenWorktrees := make(map[string]struct{}, len(worktrees))
		wtDiffs := make([]WorktreeDiff, 0, len(worktrees)+len(existingWorktrees))
		for j := range worktrees {
			wt := worktrees[j]
			nameKey := relPathKey(wt.Name, env)
			seenWorktrees[nameKey] = struct{}{}
			existingWt := existingWorktrees[nameKey]
			wtDiffs = append(wtDiffs, WorktreeDiff{
				Name:       wt.Name,
				RelPath:    wt.RelPath,
				Discovered: &wt,
				Existing:   existingWt,
				Documents:  planWorktreeDocuments(wt, existingWt, discovery),
			})
		}

		if existingProj != nil {
			var missing []*StoredWorktree
			for j := range existingProj.Worktrees {
				ew := &existingProj.Worktrees[j]
				if _, seen := seenWorktrees[relPathKey(ew.Name, env)]; !seen {
					missing = append(missing, ew)
				}
			}
			sort.Slice(missing, func(a, b int) bool { return missing[a].Name < missing[b].Name })
			for _, ew := range missing {
				relPath, ok := projectRelPathFromRootKey(discovery.Root.Key, ew.PathKey)
				if !ok || !IsDirDeletable(relPath, discovery) {
					continue
				}
				wtDiffs = append(wtDiffs, WorktreeDiff{
					Name:     ew.Name,
					RelPath:  relPath,
					Delete:   true,
					Existing: ew,
				})
			}
		}

		dpCopy := dp
		projectDiffs = append(projectDiffs, ProjectDiff{
			ProjectID:  dp.ID,
			RelPath:    dp.RelPath,
			Discovered: &dpCopy,
			Existing:   existingProj,
			Worktrees:  wtDiffs,
		})
	}

	var missingProjects []StoredProject
	for _, ep := range snapshot.Projects {
		if _, seen := seenProjects[ep.ID]; !seen {
			missingProjects = append(missingProjects, ep)
		}
	}
	sort.Slice(missingProjects, func(i, j int) bool {
		return missingProjects[i].PathKey < missingProjects[j].PathKey
	})
	for i := range missingProjects {
		ep := missingProjects[i]
		relPath, ok := projectRelPathFromRootKey(discovery.Root.Key, ep.PathKey)
		if !ok || !IsDirDeletable(relPath, discovery) {
			continue
		}
		epCopy := ep
		projectDiffs = append(projectDiffs, ProjectDiff{
			ProjectID: ep.ID,
			RelPath:   relPath,
			Delete:    true,
			Existing:  &epCopy,
		})
	}

	return RootSyncPlan{
		Root:     discovery.Root,
		State:    discovery.State,
		Reached:  true,
		Projects: projectDiffs,
	}
}

func planWorktreeDocuments(wt DiscoveredWorktree, existingWt *StoredWorktree, discovery RootDiscovery) []DocumentDiff {
	env := discovery.Root.Environment
	existingDocs := make(map[string]*StoredDocument)
	if existingWt != nil {
		for j := range existingWt.Documents {
			doc := &existingWt.Documents[j]
			existingDocs[relPathKey(doc.RelativePath, env)] = doc
		}
	}

	seenDocs := make(map[string]struct{}, len(wt.Documents))
	docDiffs := make([]DocumentDiff, 0, len(wt.Documents)+len(existingDocs))
	for j := range wt.Documents {
		dd := wt.Documents[j]
		docKey := relPathKey(dd.RelativePath, env)
		seenDocs[docKey] = struct{}{}
		exDoc := existingDocs[docKey]
		reindex, reason := NeedsReindex(dd, exDoc)
		action := DocumentActionKeep
		if reindex {
			action = DocumentActionReindex
		}
		ddCopy := dd
		docDiffs = append(docDiffs, DocumentDiff{
			RelativePath: dd.RelativePath,
			Action:       action,
			Reason:       reason,
			Discovered:   &ddCopy,
			Existing:     exDoc,
		})
	}

	if existingWt != nil {
		var missing []*StoredDocument
		for j := range existingWt.Documents {
			ed := &existingWt.Documents[j]
			if _, seen := seenDocs[relPathKey(ed.RelativePath, env)]; !seen {
				missing = append(missing, ed)
			}
		}
		sort.Slice(missing, func(a, b int) bool {
			return missing[a].RelativePath < missing[b].RelativePath
		})
		for _, ed := range missing {
			docDir := joinRelPath(wt.RelPath, parentRelDir(ed.RelativePath))
			action := DocumentActionKeep
			reason := "incomplete_scope"
			if IsDirDeletable(docDir, discovery) {
				action = DocumentActionDelete
				reason = "missing_or_excluded"
			}
			docDiffs = append(docDiffs, DocumentDiff{
				RelativePath: ed.RelativePath,
				Action:       action,
				Reason:       reason,
				Existing:     ed,
			})
		}
	}
	return docDiffs
}

// ProjectWorktrees returns the project's worktrees, treating a project without any as one unnamed worktree.
func ProjectWorktrees(dp DiscoveredProject) []DiscoveredWorktree {
	if len(dp.Worktrees) > 0 {
		return dp.Worktrees
	}
	return []DiscoveredWorktree{{
		RelPath:          dp.RelPath,
		RootPath:         dp.RootPath,
		PathKey:          dp.PathKey,
		IsRepresentative: true,
		Documents:        dp.Documents,
		ManifestFiles:    dp.ManifestFiles,
		OversizedCount:   dp.OversizedCount,
		OverLimitCount:   dp.OverLimitCount,
	}}
}

func projectRelPathFromRootKey(rootKey, projKey string) (string, bool) {
	if projKey == rootKey {
		return "", true
	}
	if !strings.HasPrefix(projKey, rootKey) {
		return "", false
	}
	rest := projKey[len(rootKey):]
	if !strings.HasSuffix(rootKey, `\`) {
		if !strings.HasPrefix(rest, `\`) {
			return "", false
		}
		rest = rest[1:]
	}
	return normalizeRelPath(rest), true
}

// SyncRoot executes diff reads, extraction, locking, and atomic commit for one root.
func SyncRoot(
	ctx context.Context,
	discovery RootDiscovery,
	reader FileReader,
	store IndexStore,
	opts SyncOptions,
) (RootSyncResult, error) {
	res, _, err := syncRootWithCommitCtx(ctx, ctx, discovery, reader, store, opts)
	return res, err
}

func syncRootWithCommitCtx(
	readCtx context.Context,
	commitCtx context.Context,
	discovery RootDiscovery,
	reader FileReader,
	store IndexStore,
	opts SyncOptions,
) (RootSyncResult, bool, error) {
	if store == nil {
		return RootSyncResult{}, false, errors.New("index store is nil")
	}
	clock := opts.Clock
	if clock == nil {
		clock = RealClock{}
	}
	parseDoc := opts.ParseDoc
	if parseDoc == nil {
		parseDoc = ExtractMarkdown
	}

	if !discovery.Reached {
		if err := commitCtx.Err(); err != nil {
			return RootSyncResult{}, false, err
		}
		commit := RootCommit{
			Root:    discovery.Root,
			State:   ScanStateOffline,
			Reached: false,
		}
		if err := store.CommitRoot(commitCtx, commit); err != nil {
			return RootSyncResult{}, false, err
		}
		return RootSyncResult{
			Root:     discovery.Root,
			State:    ScanStateOffline,
			Reached:  false,
			Failures: append([]DiscoveryFailure(nil), discovery.Failures...),
			Warnings: append([]DiscoveryWarning(nil), discovery.Warnings...),
		}, false, nil
	}

	snapshot, err := store.LoadRootSnapshot(commitCtx, discovery.Root)
	if err != nil {
		return RootSyncResult{}, false, err
	}
	plan := PlanRootSync(discovery, snapshot)

	result := RootSyncResult{
		Root:                    discovery.Root,
		State:                   discovery.State,
		Reached:                 true,
		GitInvocationsByProject: make(map[string]int),
		Failures:                append([]DiscoveryFailure(nil), discovery.Failures...),
		Warnings:                append([]DiscoveryWarning(nil), discovery.Warnings...),
	}
	commit := RootCommit{
		Root:    discovery.Root,
		State:   discovery.State,
		Reached: true,
	}

	run := &rootSyncRun{
		readCtx:   readCtx,
		commitCtx: commitCtx,
		discovery: discovery,
		reader:    reader,
		opts:      opts,
		parseDoc:  parseDoc,
		clock:     clock,
		result:    &result,
		commit:    &commit,
	}
	for _, projDiff := range plan.Projects {
		run.syncProject(projDiff)
	}

	if opts.Locker != nil && len(run.affectedKeys) > 0 {
		unlock := opts.Locker.LockMany(run.affectedKeys)
		defer unlock()
	}
	dropUnstableUpserts(&commit, run.upsertGuards, opts.Updates)
	if err := commitCtx.Err(); err != nil {
		return RootSyncResult{}, run.readFatal, err
	}
	if err := store.CommitRoot(commitCtx, commit); err != nil {
		return RootSyncResult{}, run.readFatal, err
	}
	return result, run.readFatal, nil
}

type rootSyncRun struct {
	readCtx      context.Context
	commitCtx    context.Context
	discovery    RootDiscovery
	reader       FileReader
	opts         SyncOptions
	parseDoc     MarkdownParser
	clock        Clock
	result       *RootSyncResult
	commit       *RootCommit
	affectedKeys []DocumentKey
	upsertGuards []upsertGuard
	readFatal    bool
}

type worktreeSummaries struct {
	changed   bool
	reindexed map[string]string
	failed    map[string]struct{}
}

func (r *rootSyncRun) markPartial() {
	r.commit.State = ScanStatePartial
	r.result.State = ScanStatePartial
}

func (r *rootSyncRun) readUnavailable() bool {
	if r.reader == nil || r.readFatal || r.readCtx.Err() != nil {
		if r.readCtx.Err() != nil {
			r.readFatal = true
			r.markPartial()
		}
		return true
	}
	return false
}

func (r *rootSyncRun) recordReadFailure(scope string, err error) {
	r.markPartial()
	r.result.Failures = append(r.result.Failures, DiscoveryFailure{
		Scope:   scope,
		Kind:    classifyFailure(r.commitCtx, r.readCtx, err, FailureIO),
		Message: err.Error(),
		Err:     err,
	})
	if r.readCtx.Err() != nil || errors.Is(err, ErrSessionFatal) {
		r.readFatal = true
	}
}

func (r *rootSyncRun) syncProject(projDiff ProjectDiff) {
	env := r.discovery.Root.Environment
	if projDiff.Delete {
		r.commit.DeleteProjectIDs = append(r.commit.DeleteProjectIDs, projDiff.ProjectID)
		r.result.DeletedProjects++
		if projDiff.Existing != nil {
			for _, wt := range projDiff.Existing.Worktrees {
				for _, doc := range wt.Documents {
					r.affectedKeys = append(r.affectedKeys, NewWorktreeDocumentKey(projDiff.ProjectID, wt.Name, doc.RelativePath, env))
				}
			}
		}
		return
	}

	dp := *projDiff.Discovered
	repIdx := representativeDiffIndex(projDiff.Worktrees)
	var repDiff WorktreeDiff
	if repIdx >= 0 {
		repDiff = projDiff.Worktrees[repIdx]
	}
	reifuMeta, reifuReadFailed := r.readReifuMeta(joinRelPath(repDiff.RelPath, ProjectMarkerFile))

	projCommit := ProjectCommit{
		ID:        dp.ID,
		PathKey:   dp.PathKey,
		RootPath:  dp.RootPath,
		IndexedAt: r.clock.Now().UTC().Format(time.RFC3339),
	}
	projectIndex := len(r.commit.UpsertProjects)
	repSums := worktreeSummaries{reindexed: map[string]string{}, failed: map[string]struct{}{}}
	var repGit GitMetadata
	for i, wtDiff := range projDiff.Worktrees {
		if wtDiff.Delete {
			if wtDiff.Existing != nil {
				projCommit.DeleteWorktreeIDs = append(projCommit.DeleteWorktreeIDs, wtDiff.Existing.ID)
				for _, doc := range wtDiff.Existing.Documents {
					r.affectedKeys = append(r.affectedKeys, NewWorktreeDocumentKey(dp.ID, wtDiff.Existing.Name, doc.RelativePath, env))
					r.result.DeletedDocs++
				}
			}
			continue
		}
		wtCommit, sums := r.syncWorktree(dp, wtDiff, projectIndex, len(projCommit.Worktrees))
		wtCommit.Git = r.worktreeGit(dp, wtDiff)
		if i == repIdx {
			repSums = sums
			repGit = wtCommit.Git
		}
		projCommit.Worktrees = append(projCommit.Worktrees, wtCommit)
	}

	summaryChanged := projDiff.Existing == nil || repSums.changed || representativeChanged(projDiff.Existing, repDiff, env)
	baseSummary, readmeSummary := resolveProjectSummaries(env, repDiff.Documents, projDiff.Existing, summaryChanged, repSums.reindexed, repSums.failed)

	meta := BuildProjectMetadata(dp, reifuMeta, baseSummary, readmeSummary, repGit)
	if reifuReadFailed && projDiff.Existing != nil {
		meta.Name = projDiff.Existing.Name
		meta.TechStack = append([]string(nil), projDiff.Existing.TechStack...)
		meta.Preset = projDiff.Existing.Preset
	}
	origin, originRead := r.readOrigin(dp, repDiff)
	if !originRead && projDiff.Existing != nil {
		origin = cloneStringPtr(projDiff.Existing.OriginURL)
	}
	projCommit.Name = meta.Name
	projCommit.Summary = meta.Summary
	projCommit.TechStack = meta.TechStack
	projCommit.Preset = meta.Preset
	projCommit.OriginURL = origin
	r.commit.UpsertProjects = append(r.commit.UpsertProjects, projCommit)
}

func representativeDiffIndex(diffs []WorktreeDiff) int {
	first := -1
	for i, d := range diffs {
		if d.Delete || d.Discovered == nil {
			continue
		}
		if d.Discovered.IsRepresentative {
			return i
		}
		if first < 0 {
			first = i
		}
	}
	return first
}

func representativeChanged(existing *StoredProject, repDiff WorktreeDiff, env Environment) bool {
	if existing == nil {
		return true
	}
	rep := existing.Representative()
	return rep == nil || relPathKey(rep.Name, env) != relPathKey(repDiff.Name, env)
}

func (r *rootSyncRun) readReifuMeta(markerRel string) (*ReifuProjectMeta, bool) {
	if r.readUnavailable() {
		return nil, true
	}
	res, err := r.reader.ReadFile(r.readCtx, markerRel, MaxDocumentBytes)
	if err != nil {
		r.recordReadFailure(markerRel, err)
		return nil, true
	}
	if res.Truncated {
		r.markPartial()
		return nil, true
	}
	if parsed, err := ParseReifuMetadata(res.Data); err == nil {
		return &parsed, false
	}
	return nil, false
}

func (r *rootSyncRun) syncWorktree(dp DiscoveredProject, wtDiff WorktreeDiff, projectIndex, worktreeIndex int) (WorktreeCommit, worktreeSummaries) {
	env := r.discovery.Root.Environment
	wt := *wtDiff.Discovered
	wtCommit := WorktreeCommit{
		Name:             wt.Name,
		PathKey:          wt.PathKey,
		RootPath:         wt.RootPath,
		HeadBranch:       cloneStringPtr(wt.HeadBranch),
		IsRepresentative: wt.IsRepresentative,
	}
	if wtDiff.Existing != nil {
		wtCommit.ExistingID = wtDiff.Existing.ID
	}
	wtCommit.Phases = r.worktreePhases(dp, wt, wtDiff.Existing)
	wtCommit.IconRelPath = SelectIcon(wt.ImageFiles, env)
	sums := worktreeSummaries{reindexed: map[string]string{}, failed: map[string]struct{}{}}
	var readmeImages []string
	readmeParsed := false

	for _, docDiff := range wtDiff.Documents {
		isSummaryFile := matchSegment(docDiff.RelativePath, "BASE.md", env) ||
			matchSegment(docDiff.RelativePath, "README.md", env)
		docKey := relPathKey(docDiff.RelativePath, env)
		lockKey := NewWorktreeDocumentKey(dp.ID, wt.Name, docDiff.RelativePath, env)

		switch docDiff.Action {
		case DocumentActionDelete:
			if docDiff.Existing != nil {
				wtCommit.DeleteDocumentIDs = append(wtCommit.DeleteDocumentIDs, docDiff.Existing.ID)
				r.affectedKeys = append(r.affectedKeys, lockKey)
				r.result.DeletedDocs++
			}
			if isSummaryFile {
				sums.changed = true
			}
		case DocumentActionKeep:
			// Unchanged or non-deletable missing document: leave existing row untouched.
		case DocumentActionReindex:
			if r.opts.Updates.Held(lockKey) {
				sums.failed[docKey] = struct{}{}
				continue
			}
			updateGen := r.opts.Updates.Generation(lockKey)
			if r.readUnavailable() {
				sums.failed[docKey] = struct{}{}
				continue
			}
			res, err := r.reader.ReadFile(r.readCtx, docDiff.Discovered.RootRelPath, MaxDocumentBytes)
			if err != nil {
				r.recordReadFailure(docDiff.Discovered.RootRelPath, err)
				sums.failed[docKey] = struct{}{}
				continue
			}
			if res.Truncated || res.Size > MaxDocumentBytes {
				r.markPartial()
				r.result.Warnings = append(r.result.Warnings, DiscoveryWarning{
					Kind:           WarningDocumentTooLarge,
					ProjectID:      dp.ID,
					ProjectRelPath: wt.RelPath,
					RelativePath:   docDiff.RelativePath,
					Count:          1,
					Limit:          MaxDocumentBytes,
					Message:        fmt.Sprintf("document %q exceeds %d bytes", docDiff.RelativePath, MaxDocumentBytes),
				})
				if docDiff.Existing != nil {
					wtCommit.DeleteDocumentIDs = append(wtCommit.DeleteDocumentIDs, docDiff.Existing.ID)
					r.affectedKeys = append(r.affectedKeys, lockKey)
					r.result.DeletedDocs++
				}
				if isSummaryFile {
					sums.changed = true
				}
				continue
			}

			extracted := r.parseDoc(res.Data)
			r.result.ReparsedDocs++
			effectiveSize := res.Size
			if effectiveSize == 0 && len(res.Data) > 0 {
				effectiveSize = docDiff.Discovered.Size
			}
			effectiveMtime := res.MtimeNS
			if effectiveMtime == 0 {
				effectiveMtime = docDiff.Discovered.MtimeNS
			}

			var existingID int64
			if docDiff.Existing != nil {
				existingID = docDiff.Existing.ID
			}
			wtCommit.UpsertDocuments = append(wtCommit.UpsertDocuments, UpsertDocumentInput{
				ExistingID:   existingID,
				RelativePath: docDiff.RelativePath,
				MtimeNS:      effectiveMtime,
				Size:         effectiveSize,
				Revision:     extracted.Revision,
				Body:         extracted.Body,
				Headings:     extracted.Headings,
				Tasks:        extracted.Tasks,
				ClearPending: docDiff.Existing != nil && docDiff.Existing.PendingUpdate,
				Images:       ResolveDocumentImages(docDiff.RelativePath, extracted.ImageDestinations),
			})
			if matchSegment(docDiff.RelativePath, readmeFileName, env) {
				readmeImages = wtCommit.UpsertDocuments[len(wtCommit.UpsertDocuments)-1].Images
				readmeParsed = true
			}
			r.upsertGuards = append(r.upsertGuards, upsertGuard{
				projectIndex:  projectIndex,
				worktreeIndex: worktreeIndex,
				relativePath:  docDiff.RelativePath,
				key:           lockKey,
				gen:           updateGen,
			})
			r.affectedKeys = append(r.affectedKeys, lockKey)
			if isSummaryFile {
				sums.changed = true
				sums.reindexed[docKey] = extracted.Summary
			}
		}
	}
	if !readmeParsed {
		readmeImages = storedReadmeImages(wtDiff.Documents, env)
	}
	wtCommit.BannerRelPath = SelectBanner(readmeImages, wt.ImageFiles, env)
	return wtCommit, sums
}

// storedReadmeImages reads the banner candidates from the indexed README body when it was not reparsed.
func storedReadmeImages(docs []DocumentDiff, env Environment) []string {
	for _, docDiff := range docs {
		if docDiff.Action == DocumentActionDelete || docDiff.Existing == nil ||
			!matchSegment(docDiff.RelativePath, readmeFileName, env) {
			continue
		}
		extracted := ExtractMarkdown([]byte(docDiff.Existing.Body))
		return ResolveDocumentImages(docDiff.RelativePath, extracted.ImageDestinations)
	}
	return nil
}

// worktreeGit uses ADR-005 for standalone projects and ADR-012 for worktrees of a bare layout.
func (r *rootSyncRun) worktreeGit(dp DiscoveredProject, wtDiff WorktreeDiff) GitMetadata {
	env := r.discovery.Root.Environment
	if _, exists := r.result.GitInvocationsByProject[dp.ID]; !exists {
		r.result.GitInvocationsByProject[dp.ID] = 0
	}
	var wtExtractor WorktreeGitExtractor
	if dp.Grouped {
		if env == EnvironmentWSL2 {
			return MissingGitMetadata(GitMissingWSL)
		}
		ext, ok := r.opts.GitExtractor.(WorktreeGitExtractor)
		if !ok || wtDiff.Discovered == nil {
			return MissingGitMetadata(GitMissingWorktreeUnsupported)
		}
		wtExtractor = ext
	}

	var prevGit *GitMetadata
	if wtDiff.Existing != nil {
		g := CloneGitMetadata(wtDiff.Existing.Git)
		prevGit = &g
	}
	fallback := func() GitMetadata {
		if prevGit != nil {
			return *prevGit
		}
		if env == EnvironmentWSL2 {
			return MissingGitMetadata(GitMissingWSL)
		}
		return MissingGitMetadata(GitMissingUnavailable)
	}
	if r.opts.GitExtractor == nil {
		if env == EnvironmentWSL2 {
			return MissingGitMetadata(GitMissingWSL)
		}
		return MissingGitMetadata(GitMissingUnavailable)
	}
	if r.readFatal || r.readCtx.Err() != nil {
		r.markPartial()
		if r.readCtx.Err() != nil {
			r.readFatal = true
		}
		return fallback()
	}

	var gitMeta GitMetadata
	if wtExtractor != nil {
		var stats GitExtractStats
		gitMeta, stats = wtExtractor.ExtractWorktreeGitWithStats(r.readCtx, r.discovery.Root, *wtDiff.Discovered, prevGit)
		r.result.GitInvocationsByProject[dp.ID] += stats.Invocations
		r.result.GitInvocationsTotal += stats.Invocations
	} else if inst, ok := r.opts.GitExtractor.(InstrumentedGitExtractor); ok {
		var stats GitExtractStats
		gitMeta, stats = inst.ExtractGitWithStats(r.readCtx, r.discovery.Root, dp, prevGit)
		r.result.GitInvocationsByProject[dp.ID] += stats.Invocations
		r.result.GitInvocationsTotal += stats.Invocations
	} else {
		gitMeta = r.opts.GitExtractor.ExtractGit(r.readCtx, r.discovery.Root, dp, prevGit)
	}
	if r.readCtx.Err() != nil {
		r.readFatal = true
		r.markPartial()
		cause := context.Cause(r.readCtx)
		if cause == nil {
			cause = r.readCtx.Err()
		}
		r.result.Failures = append(r.result.Failures, DiscoveryFailure{
			Scope:   dp.RelPath,
			Kind:    classifyFailure(r.commitCtx, r.readCtx, cause, FailureTimeout),
			Message: cause.Error(),
			Err:     cause,
		})
		return fallback()
	}
	return gitMeta
}

type upsertGuard struct {
	projectIndex  int
	worktreeIndex int
	relativePath  string
	key           DocumentKey
	gen           uint64
}

// dropUnstableUpserts keeps the stored row and pending mark of documents written during this scan.
func dropUnstableUpserts(commit *RootCommit, guards []upsertGuard, updates *UpdateTracker) {
	if updates == nil {
		return
	}
	for _, g := range guards {
		if updates.Stable(g.key, g.gen) || g.projectIndex >= len(commit.UpsertProjects) {
			continue
		}
		proj := &commit.UpsertProjects[g.projectIndex]
		if g.worktreeIndex >= len(proj.Worktrees) {
			continue
		}
		wt := &proj.Worktrees[g.worktreeIndex]
		kept := wt.UpsertDocuments[:0]
		for _, doc := range wt.UpsertDocuments {
			if doc.RelativePath != g.relativePath {
				kept = append(kept, doc)
			}
		}
		wt.UpsertDocuments = kept
	}
}

func resolveProjectSummaries(
	env Environment,
	docs []DocumentDiff,
	existing *StoredProject,
	summaryChanged bool,
	reindexedSummaries map[string]string,
	failedDocKeys map[string]struct{},
) (string, string) {
	if !summaryChanged && existing != nil {
		return existing.Summary, ""
	}
	var baseSummary, readmeSummary string
	for _, docDiff := range docs {
		isBase := matchSegment(docDiff.RelativePath, "BASE.md", env)
		isReadme := matchSegment(docDiff.RelativePath, "README.md", env)
		if !isBase && !isReadme {
			continue
		}
		docKey := relPathKey(docDiff.RelativePath, env)
		var val string
		if s, ok := reindexedSummaries[docKey]; ok {
			val = s
		} else if docDiff.Existing != nil && (docDiff.Action == DocumentActionKeep || containsKey(failedDocKeys, docKey)) {
			// Fallback uses ExtractMarkdown directly so parseDoc counters only count newly parsed files.
			val = ExtractMarkdown([]byte(docDiff.Existing.Body)).Summary
		}
		if isBase {
			baseSummary = val
		} else {
			readmeSummary = val
		}
	}
	return baseSummary, readmeSummary
}

func containsKey(m map[string]struct{}, key string) bool {
	_, ok := m[key]
	return ok
}

// DiscoverAndSyncRoot runs discovery and incremental sync under RootScanTimeout for one root.
func DiscoverAndSyncRoot(
	parentCtx context.Context,
	root Root,
	opener RootOpener,
	store IndexStore,
	discoverOpts DiscoverOptions,
	syncOpts SyncOptions,
) (RootSyncResult, error) {
	if err := parentCtx.Err(); err != nil {
		return RootSyncResult{}, err
	}
	clock := discoverOpts.Clock
	if clock == nil {
		clock = syncOpts.Clock
	}
	if clock == nil {
		clock = RealClock{}
	}
	if syncOpts.Clock == nil {
		syncOpts.Clock = clock
	}
	rootTimeout := discoverOpts.RootTimeout
	if rootTimeout <= 0 {
		rootTimeout = DefaultRootScanTimeout
	}
	if opener == nil {
		discovery := offlineResult(root, FailureUnreachable, errors.New("root opener is nil"))
		res, _, err := syncRootWithCommitCtx(parentCtx, parentCtx, discovery, nil, store, syncOpts)
		return res, err
	}

	rootCtx, rootCancel := context.WithCancelCause(parentCtx)
	timer := clock.NewTimer(rootTimeout)
	timerStop := make(chan struct{})
	timerDone := make(chan struct{})
	go func() {
		defer close(timerDone)
		select {
		case <-timer.C():
			rootCancel(ErrRootTimeout)
		case <-timerStop:
			timer.Stop()
		}
	}()
	defer func() {
		close(timerStop)
		<-timerDone
		rootCancel(nil)
	}()

	session, err := opener.OpenRoot(rootCtx, root)
	if err != nil {
		discovery := offlineResult(root, classifyFailure(parentCtx, rootCtx, err, FailureUnreachable), err)
		res, _, syncErr := syncRootWithCommitCtx(rootCtx, parentCtx, discovery, nil, store, syncOpts)
		return res, syncErr
	}

	discovery, aborted, abortReason := discoverRootWithSession(parentCtx, rootCtx, root, session)
	res, readFatal, syncErr := syncRootWithCommitCtx(rootCtx, parentCtx, discovery, session, store, syncOpts)
	if (readFatal || parentCtx.Err() != nil) && !aborted {
		aborted = true
		abortReason = string(classifyFailure(parentCtx, rootCtx, context.Cause(rootCtx), FailureIO))
	}
	_ = session.Close(aborted, abortReason)
	return res, syncErr
}
