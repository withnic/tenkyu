package scan

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
)

const projectIDHexBytes = 16

var excludedBranchNames = map[string]struct{}{
	".git":         {},
	"node_modules": {},
	"target":       {},
	"dist":         {},
	"build":        {},
	"vendor":       {},
	"third_party":  {},
	"gopath":       {},
	"GOPATH":       {},
	".venv":        {},
	"__pycache__":  {},
}

var allowedRootDocs = []string{
	"CORE.md",
	"BASE.md",
	"SPEC.md",
	"README.md",
}

// IsExcludedBranch reports whether a single directory or file segment is excluded from traversal.
func IsExcludedBranch(name string, env Environment) bool {
	key := name
	if env != EnvironmentWSL2 {
		key = strings.ToLower(name)
	}
	_, excluded := excludedBranchNames[key]
	return excluded
}

// IsProjectMarker reports whether name is a project marker file (.reifu.jsonc).
func IsProjectMarker(name string, env Environment) bool {
	if env != EnvironmentWSL2 {
		return strings.EqualFold(name, ProjectMarkerFile)
	}
	return name == ProjectMarkerFile
}

// IsAllowedProjectDoc reports whether relPath inside a project is an indexable Markdown path.
func IsAllowedProjectDoc(relPath string, env Environment) bool {
	norm := normalizeRelPath(relPath)
	if norm == "" {
		return false
	}
	parts := strings.Split(norm, "/")
	for _, seg := range parts {
		if seg == "" || seg == "." || seg == ".." || IsExcludedBranch(seg, env) {
			return false
		}
	}
	if len(parts) == 1 {
		for _, allowed := range allowedRootDocs {
			if matchSegment(parts[0], allowed, env) {
				return true
			}
		}
		return false
	}
	if !matchSegment(parts[0], DocsDirName, env) {
		return false
	}
	last := parts[len(parts)-1]
	return hasMarkdownExt(last, env)
}

func matchSegment(actual, target string, env Environment) bool {
	if env != EnvironmentWSL2 {
		return strings.EqualFold(actual, target)
	}
	return actual == target
}

func hasMarkdownExt(name string, env Environment) bool {
	const ext = ".md"
	if len(name) <= len(ext) {
		return false
	}
	suffix := name[len(name)-len(ext):]
	if env != EnvironmentWSL2 {
		return strings.EqualFold(suffix, ext)
	}
	return suffix == ext
}

// ProjectPathAndKey computes the display path and environment-specific comparison key for relDir.
func ProjectPathAndKey(root Root, relDir string) (string, string) {
	norm := normalizeRelPath(relDir)
	if norm == "" {
		return root.Path, root.Key
	}
	winRel := strings.ReplaceAll(norm, "/", `\`)
	rootPath := joinBackslash(root.Path, winRel)
	keyRel := winRel
	if root.Environment != EnvironmentWSL2 {
		keyRel = strings.ToLower(winRel)
	}
	pathKey := joinBackslash(root.Key, keyRel)
	return rootPath, pathKey
}

// ProjectID returns the 32-hex-character SHA-256 prefix of the environment and pathKey.
func ProjectID(env Environment, pathKey string) string {
	sum := sha256.Sum256([]byte(string(env) + "\x00" + pathKey))
	return hex.EncodeToString(sum[:projectIDHexBytes])
}

type projectBucket struct {
	project       DiscoveredProject
	worktreeName  string
	candidates    []DiscoveredDocument
	manifestSet   map[string]struct{}
	manifestFiles []string
	phaseNames    []string
	phasesDone    *DiscoveredFile
	imageFiles    map[string]string
}

// ClassifyEntries groups files into their nearest discovered projects and applies document limits.
func ClassifyEntries(root Root, markerDirs []string, files []DiscoveredFile) ([]DiscoveredProject, []DiscoveryWarning) {
	return classifyEntriesWithGroups(root, markerDirs, files, nil)
}

// classifyEntriesWithGroups merges the worktrees of each group into one project; other markers stay standalone.
func classifyEntriesWithGroups(root Root, markerDirs []string, files []DiscoveredFile, groups []WorktreeGroup) ([]DiscoveredProject, []DiscoveryWarning) {
	env := root.Environment
	byDirKey := make(map[string]*projectBucket)
	var keys []string
	for _, rawDir := range markerDirs {
		norm := normalizeRelPath(rawDir)
		if hasInvalidOrExcludedSegment(norm, env) {
			continue
		}
		dirKey := relPathKey(norm, env)
		if _, exists := byDirKey[dirKey]; exists {
			continue
		}
		rootPath, pathKey := ProjectPathAndKey(root, norm)
		bucket := &projectBucket{
			project: DiscoveredProject{
				ID:       ProjectID(env, pathKey),
				RootPath: rootPath,
				PathKey:  pathKey,
				RelPath:  norm,
			},
		}
		byDirKey[dirKey] = bucket
		keys = append(keys, dirKey)
	}
	if len(keys) == 0 {
		return nil, nil
	}

	grouped := make(map[string]struct{})
	type groupEntry struct {
		project DiscoveredProject
		group   WorktreeGroup
	}
	var groupEntries []groupEntry
	for _, group := range groups {
		parentRoot, parentKey := ProjectPathAndKey(root, group.ParentRelPath)
		proj := DiscoveredProject{
			ID:       ProjectID(env, parentKey),
			RootPath: parentRoot,
			PathKey:  parentKey,
			RelPath:  normalizeRelPath(group.ParentRelPath),
			Grouped:  true,
		}
		kept := group
		kept.Worktrees = nil
		for i, wt := range group.Worktrees {
			bucket, ok := byDirKey[relPathKey(normalizeRelPath(wt.RelPath), env)]
			if !ok {
				continue
			}
			bucket.project.ID = proj.ID
			bucket.worktreeName = wt.Name
			if i == group.Representative {
				kept.Representative = len(kept.Worktrees)
			}
			kept.Worktrees = append(kept.Worktrees, wt)
			grouped[relPathKey(normalizeRelPath(wt.RelPath), env)] = struct{}{}
		}
		if len(kept.Worktrees) == 0 {
			continue
		}
		grouped[relPathKey(proj.RelPath, env)] = struct{}{}
		groupEntries = append(groupEntries, groupEntry{project: proj, group: kept})
	}

	assignCandidateFiles(root, files, byDirKey)

	var projects []DiscoveredProject
	var warnings []DiscoveryWarning
	for _, key := range keys {
		if _, ok := grouped[key]; ok {
			continue
		}
		bucket := byDirKey[key]
		wt, wtWarnings := finalizeWorktreeBucket(bucket)
		wt.IsRepresentative = true
		projects = append(projects, withRepresentative(bucket.project, []DiscoveredWorktree{wt}))
		warnings = append(warnings, wtWarnings...)
	}
	for _, entry := range groupEntries {
		worktrees := make([]DiscoveredWorktree, 0, len(entry.group.Worktrees))
		for i, info := range entry.group.Worktrees {
			bucket := byDirKey[relPathKey(normalizeRelPath(info.RelPath), env)]
			wt, wtWarnings := finalizeWorktreeBucket(bucket)
			wt.Name = info.Name
			wt.Head = info.Head
			wt.HeadBranch = info.HeadBranch
			wt.GitDirRelPath = info.GitDirRelPath
			wt.BareRelPath = entry.group.BareRelPath
			wt.IsRepresentative = i == entry.group.Representative
			worktrees = append(worktrees, wt)
			warnings = append(warnings, wtWarnings...)
		}
		projects = append(projects, withRepresentative(entry.project, worktrees))
	}
	sort.Slice(projects, func(i, j int) bool {
		return projects[i].PathKey < projects[j].PathKey
	})
	return projects, warnings
}

func withRepresentative(proj DiscoveredProject, worktrees []DiscoveredWorktree) DiscoveredProject {
	proj.Worktrees = worktrees
	if rep, ok := proj.Representative(); ok {
		proj.Documents = rep.Documents
		proj.ManifestFiles = rep.ManifestFiles
		proj.OversizedCount = rep.OversizedCount
		proj.OverLimitCount = rep.OverLimitCount
	}
	return proj
}

func assignCandidateFiles(root Root, files []DiscoveredFile, byDirKey map[string]*projectBucket) {
	for _, file := range files {
		norm := normalizeRelPath(file.RootRelPath)
		if norm == "" || hasInvalidOrExcludedSegment(norm, root.Environment) {
			continue
		}
		bucket := findNearestProject(norm, root.Environment, byDirKey)
		if bucket == nil {
			continue
		}
		relToProj := norm
		if bucket.project.RelPath != "" {
			relToProj = norm[len(bucket.project.RelPath)+1:]
		}
		if !strings.Contains(relToProj, "/") {
			if _, ok := KnownManifestTag(relToProj, root.Environment); ok {
				if bucket.manifestSet == nil {
					bucket.manifestSet = make(map[string]struct{})
				}
				key := relPathKey(relToProj, root.Environment)
				if _, seen := bucket.manifestSet[key]; !seen {
					bucket.manifestSet[key] = struct{}{}
					bucket.manifestFiles = append(bucket.manifestFiles, relToProj)
				}
			}
		}
		if IsImageFileName(relToProj) {
			if bucket.imageFiles == nil {
				bucket.imageFiles = make(map[string]string)
			}
			bucket.imageFiles[relPathKey(relToProj, root.Environment)] = relToProj
			continue
		}
		if name, ok := PhaseNameFromPath(relToProj, root.Environment); ok {
			bucket.phaseNames = append(bucket.phaseNames, name)
			continue
		}
		if IsPhasesCompletedPath(relToProj, root.Environment) {
			done := file
			bucket.phasesDone = &done
			continue
		}
		if !IsAllowedProjectDoc(relToProj, root.Environment) {
			continue
		}
		bucket.candidates = append(bucket.candidates, DiscoveredDocument{
			ProjectID:      bucket.project.ID,
			WorktreeName:   bucket.worktreeName,
			ProjectRelPath: bucket.project.RelPath,
			RelativePath:   relToProj,
			RootRelPath:    norm,
			Size:           file.Size,
			MtimeNS:        file.MtimeNS,
		})
	}
}

func findNearestProject(fileRel string, env Environment, byDirKey map[string]*projectBucket) *projectBucket {
	dir := parentRelDir(fileRel)
	for {
		if bucket, ok := byDirKey[relPathKey(dir, env)]; ok {
			return bucket
		}
		if dir == "" {
			return nil
		}
		dir = parentRelDir(dir)
	}
}

// finalizeWorktreeBucket applies MaxDocumentBytes and MaxDocumentsPerProject to one worktree.
func finalizeWorktreeBucket(bucket *projectBucket) (DiscoveredWorktree, []DiscoveryWarning) {
	proj := bucket.project
	wt := DiscoveredWorktree{
		Name:     bucket.worktreeName,
		RelPath:  proj.RelPath,
		RootPath: proj.RootPath,
		PathKey:  proj.PathKey,
	}
	if len(bucket.manifestFiles) > 0 {
		wt.ManifestFiles = append([]string(nil), bucket.manifestFiles...)
		sort.Strings(wt.ManifestFiles)
	}
	wt.ImageFiles = bucket.imageFiles
	if len(bucket.phaseNames) > 0 {
		wt.PhaseNames = append([]string(nil), bucket.phaseNames...)
		sort.Strings(wt.PhaseNames)
		wt.PhasesCompleted = bucket.phasesDone
	}
	sort.Slice(bucket.candidates, func(i, j int) bool {
		if bucket.candidates[i].RelativePath != bucket.candidates[j].RelativePath {
			return bucket.candidates[i].RelativePath < bucket.candidates[j].RelativePath
		}
		return bucket.candidates[i].RootRelPath < bucket.candidates[j].RootRelPath
	})

	var warnings []DiscoveryWarning
	withinSize := make([]DiscoveredDocument, 0, len(bucket.candidates))
	for _, doc := range bucket.candidates {
		if doc.Size > MaxDocumentBytes {
			wt.OversizedCount++
			warnings = append(warnings, DiscoveryWarning{
				Kind:           WarningDocumentTooLarge,
				ProjectID:      proj.ID,
				ProjectRelPath: proj.RelPath,
				RelativePath:   doc.RelativePath,
				Count:          1,
				Limit:          MaxDocumentBytes,
				Message:        fmt.Sprintf("document %q exceeds %d bytes (%d)", doc.RelativePath, MaxDocumentBytes, doc.Size),
			})
			continue
		}
		withinSize = append(withinSize, doc)
	}

	if len(withinSize) > MaxDocumentsPerProject {
		wt.OverLimitCount = len(withinSize) - MaxDocumentsPerProject
		wt.Documents = append([]DiscoveredDocument(nil), withinSize[:MaxDocumentsPerProject]...)
		warnings = append(warnings, DiscoveryWarning{
			Kind:           WarningDocumentLimitExceeded,
			ProjectID:      proj.ID,
			ProjectRelPath: proj.RelPath,
			Count:          wt.OverLimitCount,
			Limit:          MaxDocumentsPerProject,
			Message:        fmt.Sprintf("project %q has %d eligible documents exceeding limit %d", proj.RelPath, len(withinSize), MaxDocumentsPerProject),
		})
	} else {
		wt.Documents = withinSize
	}
	return wt, warnings
}

// DiscoverRoots enumerates each registered root sequentially until parentCtx is cancelled.
func DiscoverRoots(parentCtx context.Context, roots []Root, opener RootOpener, opts DiscoverOptions) []RootDiscovery {
	results := make([]RootDiscovery, 0, len(roots))
	for _, root := range roots {
		if parentCtx.Err() != nil {
			break
		}
		results = append(results, DiscoverRoot(parentCtx, root, opener, opts))
	}
	return results
}

// DiscoverRoot enumerates one registered root under RootScanTimeout and returns its outcome.
func DiscoverRoot(parentCtx context.Context, root Root, opener RootOpener, opts DiscoverOptions) RootDiscovery {
	clock := opts.Clock
	if clock == nil {
		clock = RealClock{}
	}
	rootTimeout := opts.RootTimeout
	if rootTimeout <= 0 {
		rootTimeout = DefaultRootScanTimeout
	}
	if opener == nil {
		return offlineResult(root, FailureUnreachable, errors.New("root opener is nil"))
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
		return offlineResult(root, classifyFailure(parentCtx, rootCtx, err, FailureUnreachable), err)
	}

	discovery, aborted, abortReason := discoverRootWithSession(parentCtx, rootCtx, root, session)
	_ = session.Close(aborted, abortReason)
	return discovery
}

func discoverRootWithSession(
	parentCtx context.Context,
	rootCtx context.Context,
	root Root,
	session RootSession,
) (RootDiscovery, bool, string) {
	aborted := false
	abortReason := ""
	layout := newWorktreeLayout()
	markerDirs, files, completedDirs, incompleteDirs, failures := walkRootSession(parentCtx, rootCtx, root, session, layout, &aborted, &abortReason)
	grouping := groupWorktrees(parentCtx, rootCtx, root, session, markerDirs, layout)
	if len(grouping.failures) > 0 {
		failures = append(failures, grouping.failures...)
		incompleteDirs = append(incompleteDirs, grouping.incomplete...)
		if !aborted {
			aborted = true
			abortReason = string(grouping.failures[0].Kind)
		}
	}
	if len(grouping.dropDirs) > 0 {
		kept := markerDirs[:0:0]
		for _, dir := range markerDirs {
			if _, drop := grouping.dropDirs[relPathKey(normalizeRelPath(dir), root.Environment)]; !drop {
				kept = append(kept, dir)
			}
		}
		markerDirs = kept
	}

	projects, warnings := classifyEntriesWithGroups(root, markerDirs, files, grouping.groups)
	state := ScanStateReady
	if len(failures) > 0 || len(warnings) > 0 {
		state = ScanStatePartial
	}
	return RootDiscovery{
		Root:           root,
		State:          state,
		Reached:        true,
		Projects:       projects,
		CompletedDirs:  completedDirs,
		IncompleteDirs: incompleteDirs,
		Failures:       failures,
		Warnings:       warnings,
	}, aborted, abortReason
}

func walkRootSession(
	parentCtx context.Context,
	rootCtx context.Context,
	root Root,
	session RootSession,
	layout *WorktreeLayout,
	aborted *bool,
	abortReason *string,
) ([]string, []DiscoveredFile, []string, []string, []DiscoveryFailure) {
	queue := []string{""}
	queued := map[string]struct{}{"": {}}
	var markerDirs []string
	var files []DiscoveredFile
	var completedDirs []string
	var incompleteDirs []string
	var failures []DiscoveryFailure

	for len(queue) > 0 {
		relDir := queue[0]
		queue = queue[1:]

		if rootCtx.Err() != nil {
			kind := classifyFailure(parentCtx, rootCtx, context.Cause(rootCtx), FailureCancelled)
			failures = append(failures, DiscoveryFailure{
				Scope:   relDir,
				Kind:    kind,
				Message: context.Cause(rootCtx).Error(),
				Err:     context.Cause(rootCtx),
			})
			incompleteDirs = append(incompleteDirs, relDir)
			incompleteDirs = append(incompleteDirs, queue...)
			*aborted = true
			*abortReason = string(kind)
			break
		}

		entries, err := session.ListDir(rootCtx, relDir)
		if err != nil {
			kind := classifyFailure(parentCtx, rootCtx, err, FailureReadDir)
			failures = append(failures, DiscoveryFailure{
				Scope:   relDir,
				Kind:    kind,
				Message: err.Error(),
				Err:     err,
			})
			incompleteDirs = append(incompleteDirs, relDir)
			if rootCtx.Err() != nil || errors.Is(err, ErrSessionFatal) {
				incompleteDirs = append(incompleteDirs, queue...)
				*aborted = true
				*abortReason = string(kind)
				break
			}
			continue
		}

		completedDirs = append(completedDirs, relDir)
		sort.Slice(entries, func(i, j int) bool {
			return entries[i].Name < entries[j].Name
		})

		for _, entry := range entries {
			if entry.Name == "" || entry.Name == "." || entry.Name == ".." {
				continue
			}
			if layout.observe(relDir, entry, root.Environment) {
				continue
			}
			if entry.IsLink || IsExcludedBranch(entry.Name, root.Environment) {
				continue
			}
			childRel := joinRelPath(relDir, entry.Name)
			if entry.IsDir {
				childKey := relPathKey(childRel, root.Environment)
				if _, seen := queued[childKey]; !seen {
					queued[childKey] = struct{}{}
					queue = append(queue, childRel)
				}
				continue
			}
			if IsProjectMarker(entry.Name, root.Environment) {
				markerDirs = append(markerDirs, relDir)
				continue
			}
			files = append(files, DiscoveredFile{
				RootRelPath: childRel,
				Size:        entry.Size,
				MtimeNS:     entry.MtimeNS,
			})
		}
	}
	return markerDirs, files, completedDirs, incompleteDirs, failures
}

func offlineResult(root Root, kind FailureKind, err error) RootDiscovery {
	return RootDiscovery{
		Root:    root,
		State:   ScanStateOffline,
		Reached: false,
		Failures: []DiscoveryFailure{{
			Scope:   "",
			Kind:    kind,
			Message: err.Error(),
			Err:     err,
		}},
	}
}

func classifyFailure(parentCtx, rootCtx context.Context, err error, fallback FailureKind) FailureKind {
	if errors.Is(context.Cause(rootCtx), ErrRootTimeout) || errors.Is(err, ErrRootTimeout) {
		return FailureTimeout
	}
	if parentCtx.Err() != nil || errors.Is(err, context.Canceled) {
		return FailureCancelled
	}
	if errors.Is(err, ErrBoundary) {
		return FailureBoundary
	}
	if errors.Is(err, ErrSessionFatal) {
		return FailureIO
	}
	return fallback
}

func normalizeRelPath(rel string) string {
	norm := strings.ReplaceAll(rel, `\`, "/")
	norm = strings.Trim(norm, "/")
	if norm == "." {
		return ""
	}
	return norm
}

func relPathKey(norm string, env Environment) string {
	if env != EnvironmentWSL2 {
		return strings.ToLower(norm)
	}
	return norm
}

func hasInvalidOrExcludedSegment(norm string, env Environment) bool {
	if norm == "" {
		return false
	}
	for _, seg := range strings.Split(norm, "/") {
		if seg == "" || seg == "." || seg == ".." || IsExcludedBranch(seg, env) {
			return true
		}
	}
	return false
}

func parentRelDir(norm string) string {
	idx := strings.LastIndexByte(norm, '/')
	if idx < 0 {
		return ""
	}
	return norm[:idx]
}

func joinRelPath(base, name string) string {
	if base == "" {
		return name
	}
	return base + "/" + name
}

func joinBackslash(base, rest string) string {
	if rest == "" {
		return base
	}
	if strings.HasSuffix(base, `\`) {
		return base + rest
	}
	return base + `\` + rest
}
