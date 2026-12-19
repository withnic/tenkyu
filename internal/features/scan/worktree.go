package scan

import (
	"context"
	"errors"
	"sort"
	"strings"
)

const (
	gitEntryName     = ".git"
	bareRepoDirName  = ".bare"
	worktreesDirName = "worktrees"
	gitHeadFileName  = "HEAD"
	gitdirLinePrefix = "gitdir:"
	gitHeadsRefRoot  = "refs/heads/"
	uncPathPrefix    = `\\`

	// MaxWorktreeGitFileBytes bounds the `.git` file of a worktree (spec 003).
	MaxWorktreeGitFileBytes int64 = 1024
	// MaxWorktreeHeadBytes bounds `.bare/HEAD` and `.bare/worktrees/<name>/HEAD` (spec 003).
	MaxWorktreeHeadBytes int64 = 256
)

// representativeFallbackNames are tried in order when no worktree checks out the default branch.
var representativeFallbackNames = []string{"main", "master"}

// GitFileReader reads the `.git` file directly under relDir without opening what it points to.
type GitFileReader interface {
	ReadGitFile(ctx context.Context, relDir string) (FileReadResult, error)
}

// WorktreeLayout records bare layout parents (directories holding a real `.bare` directory).
type WorktreeLayout struct {
	bareParents map[string]bareParent
}

type bareParent struct {
	relDir   string
	bareName string
}

func newWorktreeLayout() *WorktreeLayout {
	return &WorktreeLayout{bareParents: make(map[string]bareParent)}
}

// observe records a `.bare` directory and reports whether the entry must not be enumerated.
func (l *WorktreeLayout) observe(relDir string, entry DirEntry, env Environment) bool {
	if l == nil || entry.IsLink || !entry.IsDir || !matchSegment(entry.Name, bareRepoDirName, env) {
		return false
	}
	norm := normalizeRelPath(relDir)
	l.bareParents[relPathKey(norm, env)] = bareParent{relDir: norm, bareName: entry.Name}
	return true
}

// WorktreeInfo is a worktree of a bare layout confirmed by its `.git` file and HEAD.
type WorktreeInfo struct {
	Name          string
	RelPath       string
	GitDirRelPath string
	Head          string
	HeadBranch    *string
}

// WorktreeGroup holds the worktrees of one bare layout parent, sorted by name.
type WorktreeGroup struct {
	ParentRelPath  string
	BareRelPath    string
	BareHead       string
	Worktrees      []WorktreeInfo
	Representative int
}

type worktreeGrouping struct {
	groups     []WorktreeGroup
	dropDirs   map[string]struct{}
	failures   []DiscoveryFailure
	incomplete []string
}

// groupWorktrees confirms the worktrees of each bare parent by reading only bounded `.git` and HEAD files.
func groupWorktrees(parentCtx, ctx context.Context, root Root, session RootSession, markerDirs []string, layout *WorktreeLayout) worktreeGrouping {
	out := worktreeGrouping{dropDirs: make(map[string]struct{})}
	if layout == nil || len(layout.bareParents) == 0 || session == nil {
		return out
	}
	env := root.Environment
	children := make(map[string][]string)
	for _, raw := range markerDirs {
		norm := normalizeRelPath(raw)
		if norm == "" {
			continue
		}
		parentKey := relPathKey(parentRelDir(norm), env)
		if _, ok := layout.bareParents[parentKey]; ok {
			children[parentKey] = append(children[parentKey], norm)
		}
	}
	parentKeys := make([]string, 0, len(layout.bareParents))
	for key := range layout.bareParents {
		parentKeys = append(parentKeys, key)
	}
	sort.Strings(parentKeys)

	gitReader, _ := session.(GitFileReader)
	for _, parentKey := range parentKeys {
		parent := layout.bareParents[parentKey]
		candidates := children[parentKey]
		if len(candidates) == 0 || gitReader == nil {
			continue
		}
		sort.Slice(candidates, func(i, j int) bool { return baseRelName(candidates[i]) < baseRelName(candidates[j]) })
		bareRel := joinRelPath(parent.relDir, parent.bareName)
		group := WorktreeGroup{ParentRelPath: parent.relDir, BareRelPath: bareRel}
		aborted := false
		for _, dir := range candidates {
			info, err := confirmWorktree(ctx, root, session, gitReader, bareRel, dir)
			if err != nil {
				aborted = true
				break
			}
			if info != nil {
				group.Worktrees = append(group.Worktrees, *info)
			}
		}
		if !aborted && len(group.Worktrees) > 0 {
			head, err := readBoundedSmallFile(ctx, session, joinRelPath(bareRel, gitHeadFileName), MaxWorktreeHeadBytes)
			if err != nil && ctx.Err() != nil {
				aborted = true
			}
			group.BareHead = head
		}
		if aborted {
			cause := context.Cause(ctx)
			if cause == nil {
				cause = ctx.Err()
			}
			out.failures = append(out.failures, DiscoveryFailure{
				Scope:   parent.relDir,
				Kind:    classifyFailure(parentCtx, ctx, cause, FailureTimeout),
				Message: cause.Error(),
				Err:     cause,
			})
			out.incomplete = append(out.incomplete, parent.relDir)
			out.dropDirs[parentKey] = struct{}{}
			for _, dir := range candidates {
				out.dropDirs[relPathKey(dir, env)] = struct{}{}
			}
			continue
		}
		if len(group.Worktrees) == 0 {
			continue
		}
		group.Representative = chooseRepresentative(group.Worktrees, group.BareHead, env)
		out.groups = append(out.groups, group)
	}
	return out
}

// confirmWorktree returns nil when dir is not a worktree of bareRel and an error only on context cancellation.
func confirmWorktree(ctx context.Context, root Root, session RootSession, gitReader GitFileReader, bareRel, dir string) (*WorktreeInfo, error) {
	res, err := gitReader.ReadGitFile(ctx, dir)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, nil
	}
	if res.Truncated || res.Size > MaxWorktreeGitFileBytes || int64(len(res.Data)) > MaxWorktreeGitFileBytes {
		return nil, nil
	}
	target, ok := parseGitdirLine(res.Data)
	if !ok {
		return nil, nil
	}
	name := baseRelName(dir)
	gitDirRel := joinRelPath(joinRelPath(bareRel, worktreesDirName), name)
	if !gitdirPointsTo(root, dir, target, gitDirRel) {
		return nil, nil
	}
	head, err := readBoundedSmallFile(ctx, session, joinRelPath(gitDirRel, gitHeadFileName), MaxWorktreeHeadBytes)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, nil
	}
	return &WorktreeInfo{
		Name:          name,
		RelPath:       dir,
		GitDirRelPath: gitDirRel,
		Head:          head,
		HeadBranch:    WorktreeBranchFromHead([]byte(head)),
	}, nil
}

var errSmallFileTooLarge = errors.New("file exceeds bounded read size")

func readBoundedSmallFile(ctx context.Context, reader FileReader, relPath string, limit int64) (string, error) {
	res, err := reader.ReadFile(ctx, relPath, limit)
	if err != nil {
		return "", err
	}
	if res.Truncated || res.Size > limit || int64(len(res.Data)) > limit {
		return "", errSmallFileTooLarge
	}
	return string(res.Data), nil
}

// parseGitdirLine accepts exactly one `gitdir: <path>` line with an optional trailing newline.
func parseGitdirLine(data []byte) (string, bool) {
	text := strings.TrimPrefix(string(data), string(utf8BOM))
	text = strings.TrimSuffix(text, "\n")
	text = strings.TrimSuffix(text, "\r")
	if strings.ContainsAny(text, "\r\n\x00") || !strings.HasPrefix(text, gitdirLinePrefix) {
		return "", false
	}
	target := strings.TrimSpace(text[len(gitdirLinePrefix):])
	return target, target != ""
}

// gitdirPointsTo compares the gitdir target with wantRel in root-relative space; the target is never opened.
func gitdirPointsTo(root Root, worktreeRel, target, wantRel string) bool {
	resolved, ok := resolveGitdirRel(root, worktreeRel, target)
	if !ok {
		return false
	}
	return relPathKey(resolved, root.Environment) == relPathKey(normalizeRelPath(wantRel), root.Environment)
}

func resolveGitdirRel(root Root, worktreeRel, target string) (string, bool) {
	if root.Environment == EnvironmentWSL2 {
		if strings.ContainsRune(target, '\\') {
			return "", false
		}
		if strings.HasPrefix(target, "/") {
			linuxRoot, ok := wslLinuxRoot(root.Path)
			if !ok {
				return "", false
			}
			rest, ok := cutAbsPrefix(target, linuxRoot, false)
			if !ok {
				return "", false
			}
			return cleanRelSegments(rest)
		}
		return cleanRelSegments(joinRelPath(worktreeRel, target))
	}
	slashed := strings.ReplaceAll(target, `\`, "/")
	if isWindowsAbsSlashed(slashed) {
		rootSlashed := strings.TrimRight(strings.ReplaceAll(root.Path, `\`, "/"), "/")
		rest, ok := cutAbsPrefix(slashed, rootSlashed, true)
		if !ok {
			return "", false
		}
		return cleanRelSegments(rest)
	}
	if strings.HasPrefix(slashed, "/") || strings.ContainsRune(slashed, ':') {
		return "", false
	}
	return cleanRelSegments(joinRelPath(worktreeRel, slashed))
}

func isWindowsAbsSlashed(p string) bool {
	if strings.HasPrefix(p, "//") {
		return true
	}
	return len(p) >= 3 && p[1] == ':' && p[2] == '/'
}

// cutAbsPrefix returns the part of abs below prefix (both slash separated).
func cutAbsPrefix(abs, prefix string, foldCase bool) (string, bool) {
	if prefix == "" || prefix == "/" {
		return strings.TrimPrefix(abs, "/"), strings.HasPrefix(abs, "/")
	}
	want := prefix + "/"
	if len(abs) < len(want) {
		return "", false
	}
	head := abs[:len(want)]
	if foldCase {
		if !strings.EqualFold(head, want) {
			return "", false
		}
	} else if head != want {
		return "", false
	}
	return abs[len(want):], true
}

// wslLinuxRoot drops `\\<server>\<distro>` from a WSL UNC root and returns the Linux absolute path.
func wslLinuxRoot(rootPath string) (string, bool) {
	rest, ok := strings.CutPrefix(rootPath, uncPathPrefix)
	if !ok {
		return "", false
	}
	parts := strings.Split(strings.Trim(rest, `\`), `\`)
	const uncHostAndDistro = 2
	if len(parts) < uncHostAndDistro {
		return "", false
	}
	return "/" + strings.Join(parts[uncHostAndDistro:], "/"), true
}

func cleanRelSegments(p string) (string, bool) {
	var out []string
	for _, seg := range strings.Split(p, "/") {
		switch seg {
		case "", ".":
			continue
		case "..":
			if len(out) == 0 {
				return "", false
			}
			out = out[:len(out)-1]
		default:
			out = append(out, seg)
		}
	}
	return strings.Join(out, "/"), true
}

// WorktreeBranchFromHead returns the branch of a `ref: refs/heads/<x>` HEAD, or nil otherwise.
func WorktreeBranchFromHead(data []byte) *string {
	if int64(len(data)) > MaxWorktreeHeadBytes {
		return nil
	}
	ref, symbolic, ok := ParseGitHeadRef(string(data))
	if !symbolic || !ok || !strings.HasPrefix(ref, gitHeadsRefRoot) {
		return nil
	}
	branch := strings.TrimPrefix(ref, gitHeadsRefRoot)
	if branch == "" {
		return nil
	}
	return &branch
}

// chooseRepresentative picks the default-branch worktree, then main, master, then the first by name.
func chooseRepresentative(worktrees []WorktreeInfo, bareHead string, env Environment) int {
	if branch := WorktreeBranchFromHead([]byte(bareHead)); branch != nil {
		for i, wt := range worktrees {
			if wt.HeadBranch != nil && *wt.HeadBranch == *branch {
				return i
			}
		}
	}
	for _, want := range representativeFallbackNames {
		for i, wt := range worktrees {
			if matchSegment(wt.Name, want, env) {
				return i
			}
		}
	}
	return 0
}

// WorktreeGitFacts are the files ADR-012 inspects before Git may run in a bare layout worktree.
type WorktreeGitFacts struct {
	WorktreeRelPath       string
	GitDirRelPath         string
	BareRelPath           string
	GitFile               []byte
	BackRef               []byte
	CommonDir             []byte
	BareConfig            []byte
	BareConfigPresent     bool
	WorktreeConfig        []byte
	WorktreeConfigPresent bool
	HasLink               bool
	HasAlternates         bool
}

// IsWorktreeGitSafe applies the ADR-012 conditions; every path is compared in root-relative space and never opened.
func IsWorktreeGitSafe(root Root, f WorktreeGitFacts) bool {
	if f.HasLink || f.HasAlternates || !f.BareConfigPresent {
		return false
	}
	env := root.Environment
	wt := normalizeRelPath(f.WorktreeRelPath)
	gitDir := normalizeRelPath(f.GitDirRelPath)
	bare := normalizeRelPath(f.BareRelPath)
	if wt == "" || gitDir == "" || bare == "" || !matchSegment(baseRelName(bare), bareRepoDirName, env) {
		return false
	}
	if relPathKey(parentRelDir(bare), env) != relPathKey(parentRelDir(wt), env) {
		return false
	}
	wantGitDir := joinRelPath(joinRelPath(bare, worktreesDirName), baseRelName(wt))
	if relPathKey(gitDir, env) != relPathKey(wantGitDir, env) {
		return false
	}
	target, ok := parseGitdirLine(f.GitFile)
	if !ok || !gitdirPointsTo(root, wt, target, gitDir) {
		return false
	}
	back, ok := parseSinglePathLine(f.BackRef)
	if !ok || !gitdirPointsTo(root, gitDir, back, joinRelPath(wt, gitEntryName)) {
		return false
	}
	common, ok := parseSinglePathLine(f.CommonDir)
	if !ok || !gitdirPointsTo(root, gitDir, common, bare) {
		return false
	}
	if !IsGitConfigSafe(f.BareConfig) {
		return false
	}
	return !f.WorktreeConfigPresent || IsGitConfigSafe(f.WorktreeConfig)
}

// parseSinglePathLine accepts one non-empty path line such as `<gitdir>/gitdir` or `commondir`.
func parseSinglePathLine(data []byte) (string, bool) {
	text := strings.TrimPrefix(string(data), string(utf8BOM))
	text = strings.TrimSuffix(text, "\n")
	text = strings.TrimSuffix(text, "\r")
	if strings.ContainsAny(text, "\r\n\x00") {
		return "", false
	}
	text = strings.TrimSpace(text)
	return text, text != ""
}

func baseRelName(norm string) string {
	if idx := strings.LastIndexByte(norm, '/'); idx >= 0 {
		return norm[idx+1:]
	}
	return norm
}
