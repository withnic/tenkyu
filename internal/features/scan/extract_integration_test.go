package scan

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"tenkyu/internal/shared/uncworker"
)

type countingGitRunner struct {
	inner GitCommandRunner
	calls atomic.Int32
}

func (c *countingGitRunner) Run(ctx context.Context, spec GitCommandSpec) GitCommandResult {
	c.calls.Add(1)
	return c.inner.Run(ctx, spec)
}

func runTestGit(t *testing.T, gitExe, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command(gitExe, args...)
	cmd.Dir = dir
	cmd.Env = []string{
		"SYSTEMROOT=" + os.Getenv("SYSTEMROOT"),
		"WINDIR=" + os.Getenv("WINDIR"),
		"TEMP=" + os.Getenv("TEMP"),
		"TMP=" + os.Getenv("TMP"),
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=NUL",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_AUTHOR_NAME=tenkyu-test",
		"GIT_AUTHOR_EMAIL=you@example.com",
		"GIT_COMMITTER_NAME=tenkyu-test",
		"GIT_COMMITTER_EMAIL=you@example.com",
		"GIT_AUTHOR_DATE=2026-12-12T10:00:00+09:00",
		"GIT_COMMITTER_DATE=2026-12-12T10:00:00+09:00",
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
}

func TestEXT02LocalExtractionAndGitLifecycle(t *testing.T) {
	gitExe, err := DefaultGitExePath()
	if err != nil {
		t.Fatalf("DefaultGitExePath: %v", err)
	}

	rootDir := t.TempDir()
	projName := "sample-proj"
	writeTestFile(t, rootDir, projName+"/.reifu.jsonc", `{"project":{"name":"天球サンプル"},"workflow":{"stack":["Go"]}}`)
	writeTestFile(t, rootDir, projName+"/BASE.md", "# 概要\n\n基盤となる仕様です。\n")
	writeTestFile(t, rootDir, projName+"/README.md", "# README\n\n無視される概要。\n")
	writeTestFile(t, rootDir, projName+"/docs/01_plan.md", "# 計画\n\n- [ ] 実装する\n")
	writeTestFile(t, rootDir, projName+"/go.mod", "module example.com/sample\n")

	projDir := filepath.Join(rootDir, projName)
	runTestGit(t, gitExe, projDir, "init", "-b", "main")
	runTestGit(t, gitExe, projDir, "add", ".")
	runTestGit(t, gitExe, projDir, "commit", "-m", "初回コミット: 仕様追加")

	root, err := parseRoot(rootDir)
	if err != nil {
		t.Fatalf("parseRoot: %v", err)
	}
	opener := NewFSRootOpener(FSRootOpenerOptions{})
	discovery := DiscoverRoot(context.Background(), root, opener, DiscoverOptions{})
	if discovery.State != ScanStateReady || len(discovery.Projects) != 1 {
		t.Fatalf("discovery = %+v", discovery)
	}
	proj := discovery.Projects[0]

	session, err := opener.OpenRoot(context.Background(), root)
	if err != nil {
		t.Fatalf("OpenRoot: %v", err)
	}
	defer func() { _ = session.Close(false, "") }()

	runner := &countingGitRunner{inner: &OSGitCommandRunner{}}
	extractor := NewLocalGitExtractor(LocalGitExtractorOptions{
		Runner: runner,
		GitExeResolver: func() (string, error) {
			return gitExe, nil
		},
	})

	extracted, err := ExtractProject(context.Background(), root, proj, session, extractor, nil)
	if err != nil {
		t.Fatalf("ExtractProject: %v", err)
	}
	if extracted.Metadata.Name != "天球サンプル" {
		t.Fatalf("Name = %q", extracted.Metadata.Name)
	}
	if extracted.Metadata.Summary != "基盤となる仕様です。" {
		t.Fatalf("Summary = %q", extracted.Metadata.Summary)
	}
	if !slices.Equal(extracted.Metadata.TechStack, []string{"Go"}) {
		t.Fatalf("TechStack = %v", extracted.Metadata.TechStack)
	}
	if len(extracted.Documents) != 3 {
		t.Fatalf("Documents len = %d, want 3", len(extracted.Documents))
	}

	gitMeta := extracted.Metadata.Git
	if gitMeta.MissingReason != nil {
		t.Fatalf("unexpected MissingReason: %v", *gitMeta.MissingReason)
	}
	if gitMeta.Branch == nil || *gitMeta.Branch != "main" {
		t.Fatalf("Branch = %v, want main", gitMeta.Branch)
	}
	if gitMeta.LastCommitAt == nil || *gitMeta.LastCommitAt != "2026-12-12T01:00:00Z" {
		t.Fatalf("LastCommitAt = %v, want 2026-12-12T01:00:00Z", gitMeta.LastCommitAt)
	}
	if gitMeta.LastCommitMsg == nil || *gitMeta.LastCommitMsg != "初回コミット: 仕様追加" {
		t.Fatalf("LastCommitMsg = %v", gitMeta.LastCommitMsg)
	}
	if gitMeta.Stamp == nil || *gitMeta.Stamp == "" {
		t.Fatal("expected non-empty git_stamp")
	}

	// Unchanged git_stamp must reuse previous values with 0 Git invocations.
	callsBeforeCache := runner.calls.Load()
	cachedExtracted, err := ExtractProject(context.Background(), root, proj, session, extractor, &gitMeta)
	if err != nil {
		t.Fatalf("ExtractProject cached: %v", err)
	}
	if runner.calls.Load() != callsBeforeCache {
		t.Fatalf("expected 0 git calls on matching stamp, got %d", runner.calls.Load()-callsBeforeCache)
	}
	if cachedExtracted.Metadata.Git.Branch == nil || *cachedExtracted.Metadata.Git.Branch != "main" {
		t.Fatalf("cached Branch = %v", cachedExtracted.Metadata.Git.Branch)
	}

	// Detached HEAD keeps timestamp and subject while setting Branch to nil.
	runTestGit(t, gitExe, projDir, "commit", "--allow-empty", "-m", "detached target")
	runTestGit(t, gitExe, projDir, "checkout", "--detach", "HEAD")

	detachedExtracted, err := ExtractProject(context.Background(), root, proj, session, extractor, &gitMeta)
	if err != nil {
		t.Fatalf("ExtractProject detached: %v", err)
	}
	detachedGit := detachedExtracted.Metadata.Git
	if detachedGit.MissingReason != nil {
		t.Fatalf("detached MissingReason = %v, want nil", *detachedGit.MissingReason)
	}
	if detachedGit.Branch != nil {
		t.Fatalf("detached Branch = %q, want nil", *detachedGit.Branch)
	}
	if detachedGit.LastCommitAt == nil || *detachedGit.LastCommitAt != "2026-12-12T01:00:00Z" {
		t.Fatalf("detached LastCommitAt = %v", detachedGit.LastCommitAt)
	}
	if detachedGit.LastCommitMsg == nil || *detachedGit.LastCommitMsg != "detached target" {
		t.Fatalf("detached LastCommitMsg = %v", detachedGit.LastCommitMsg)
	}
	if detachedGit.Stamp == nil {
		t.Fatal("detached Stamp = nil, want non-nil")
	}
}

func TestEXT02UninitializedAndAbsentGitStillReturnDocuments(t *testing.T) {
	rootDir := t.TempDir()
	writeTestFile(t, rootDir, "no-git/.reifu.jsonc", `{}`)
	writeTestFile(t, rootDir, "no-git/README.md", "# Title\n\nNo git summary.\n\n- [ ] item\n")
	writeTestFile(t, rootDir, "no-git/package.json", `{}`)

	root, err := parseRoot(rootDir)
	if err != nil {
		t.Fatalf("parseRoot: %v", err)
	}
	opener := NewFSRootOpener(FSRootOpenerOptions{})
	discovery := DiscoverRoot(context.Background(), root, opener, DiscoverOptions{})
	proj := discovery.Projects[0]

	session, err := opener.OpenRoot(context.Background(), root)
	if err != nil {
		t.Fatalf("OpenRoot: %v", err)
	}
	defer func() { _ = session.Close(false, "") }()

	runner := &countingGitRunner{inner: &OSGitCommandRunner{}}
	extractor := NewLocalGitExtractor(LocalGitExtractorOptions{Runner: runner})

	extracted, err := ExtractProject(context.Background(), root, proj, session, extractor, nil)
	if err != nil {
		t.Fatalf("ExtractProject uninitialized: %v", err)
	}
	if runner.calls.Load() != 0 {
		t.Fatalf("git calls = %d, want 0 for uninitialized repo", runner.calls.Load())
	}
	if extracted.Metadata.Git.MissingReason == nil || *extracted.Metadata.Git.MissingReason != GitMissingUninitialized {
		t.Fatalf("MissingReason = %v, want %q", extracted.Metadata.Git.MissingReason, GitMissingUninitialized)
	}
	if extracted.Metadata.Summary != "No git summary." || len(extracted.Documents) != 1 || len(extracted.Documents[0].Extracted.Tasks) != 1 {
		t.Fatalf("unexpected document extraction: %+v", extracted)
	}

	// Simulate an initialized repo when fixed git.exe is absent.
	if err := os.MkdirAll(filepath.Join(rootDir, "no-git", ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, rootDir, "no-git/.git/HEAD", "ref: refs/heads/main\n")

	absentExtractor := NewLocalGitExtractor(LocalGitExtractorOptions{
		Runner: runner,
		GitExeResolver: func() (string, error) {
			return "", fs.ErrNotExist
		},
	})
	absentExtracted, err := ExtractProject(context.Background(), root, proj, session, absentExtractor, nil)
	if err != nil {
		t.Fatalf("ExtractProject absent git: %v", err)
	}
	if runner.calls.Load() != 0 {
		t.Fatalf("git calls = %d, want 0 when git.exe absent", runner.calls.Load())
	}
	if absentExtracted.Metadata.Git.MissingReason == nil || *absentExtracted.Metadata.Git.MissingReason != GitMissingUnavailable {
		t.Fatalf("MissingReason = %v, want %q", absentExtracted.Metadata.Git.MissingReason, GitMissingUnavailable)
	}
	if len(absentExtracted.Documents) != 1 {
		t.Fatalf("Documents len = %d, want 1", len(absentExtracted.Documents))
	}
}

func TestEXT02WSLWorkerReadsAndMarksGitMissingWSL(t *testing.T) {
	wslFixture := t.TempDir()
	writeTestFile(t, wslFixture, "wsl-proj/.reifu.jsonc", `{"project":{"name":"wsl-demo"}}`)
	writeTestFile(t, wslFixture, "wsl-proj/README.md", "# WSL\n\nUNC worker text.\n\n- [x] done item\n")
	writeTestFile(t, wslFixture, "wsl-proj/go.mod", "module example.com/wsl\n")

	clockCore := newSharedFakeClock(time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC))
	wslUNC := `\\wsl.localhost\Ubuntu\home\dev\projects`
	runner := newMemRunner(clockCore, memProcessConfig{
		handler: &wslFixtureHandler{
			inner:   uncworker.NewFSHandler(),
			rootMap: map[string]string{`wsl.localhost\ubuntu\home\dev\projects`: wslFixture},
		},
	})

	root, err := parseRoot(wslUNC)
	if err != nil {
		t.Fatalf("parseRoot: %v", err)
	}
	opener := NewFSRootOpener(FSRootOpenerOptions{
		WorkerOptions: uncworker.ClientOptions{
			Runner: runner,
			Clock:  workerClock{clockCore},
		},
	})

	session, err := opener.OpenRoot(context.Background(), root)
	if err != nil {
		t.Fatalf("OpenRoot WSL: %v", err)
	}
	defer func() { _ = session.Close(false, "") }()

	// Verify discovery + worker-backed FileReader + GitMissingWSL together.
	parsedProj := DiscoveredProject{
		ID:            ProjectID(EnvironmentWSL2, root.Key+`\wsl-proj`),
		RootPath:      root.Path + `\wsl-proj`,
		PathKey:       root.Key + `\wsl-proj`,
		RelPath:       "wsl-proj",
		ManifestFiles: []string{"go.mod"},
		Documents: []DiscoveredDocument{{
			RelativePath: "README.md",
			RootRelPath:  "wsl-proj/README.md",
		}},
	}
	gitRunner := &countingGitRunner{inner: &OSGitCommandRunner{}}
	extractor := NewLocalGitExtractor(LocalGitExtractorOptions{Runner: gitRunner})

	extracted, err := ExtractProject(context.Background(), root, parsedProj, session, extractor, nil)
	if err != nil {
		t.Fatalf("ExtractProject WSL: %v", err)
	}
	if gitRunner.calls.Load() != 0 {
		t.Fatalf("WSL git calls = %d, want 0", gitRunner.calls.Load())
	}
	if extracted.Metadata.Name != "wsl-demo" || extracted.Metadata.Summary != "UNC worker text." {
		t.Fatalf("WSL metadata = %+v", extracted.Metadata)
	}
	if extracted.Metadata.Git.MissingReason == nil || *extracted.Metadata.Git.MissingReason != GitMissingWSL {
		t.Fatalf("WSL MissingReason = %v, want %q", extracted.Metadata.Git.MissingReason, GitMissingWSL)
	}
	if len(extracted.Documents) != 1 || len(extracted.Documents[0].Extracted.Tasks) != 1 || !extracted.Documents[0].Extracted.Tasks[0].Done {
		t.Fatalf("WSL documents = %+v", extracted.Documents)
	}
	if _, err := session.ReadFile(context.Background(), "../escape.md", MaxDocumentBytes); !errors.Is(err, ErrBoundary) {
		t.Fatalf("ReadFile traversal error = %v, want ErrBoundary", err)
	}
}
