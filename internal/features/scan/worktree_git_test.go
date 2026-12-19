package scan

import (
	"context"
	"database/sql"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

const testGitExe = `C:\Program Files\Git\cmd\git.exe`

// writeBareWorktree writes `repo/.bare` with one worktree `repo/<name>` in the layout `git worktree add` produces.
func writeBareWorktree(t *testing.T, rootDir, name, branch string) {
	t.Helper()
	absRepo := filepath.ToSlash(filepath.Join(rootDir, "repo"))
	gitDir := "repo/.bare/worktrees/" + name
	writeTestFile(t, rootDir, "repo/.bare/HEAD", "ref: refs/heads/main\n")
	writeTestFile(t, rootDir, "repo/.bare/config", "[core]\n\trepositoryformatversion = 0\n\tbare = true\n[remote \"origin\"]\n\tfetch = +refs/heads/*:refs/remotes/origin/*\n")
	writeTestFile(t, rootDir, "repo/.bare/refs/heads/"+branch, "0123456789abcdef0123456789abcdef01234567\n")
	writeTestFile(t, rootDir, gitDir+"/HEAD", "ref: refs/heads/"+branch+"\n")
	writeTestFile(t, rootDir, gitDir+"/gitdir", absRepo+"/"+name+"/.git\n")
	writeTestFile(t, rootDir, gitDir+"/commondir", "../..\n")
	writeTestFile(t, rootDir, gitDir+"/logs/HEAD", "log 0\n")
	writeTestFile(t, rootDir, "repo/"+name+"/.git", "gitdir: "+absRepo+"/.bare/worktrees/"+name+"\n")
	writeTestFile(t, rootDir, "repo/"+name+"/.reifu.jsonc", `{"project":{"name":"`+name+`"}}`)
	writeTestFile(t, rootDir, "repo/"+name+"/README.md", "# "+name+"\n\n"+name+" summary\n")
}

func testWorktree(name string) DiscoveredWorktree {
	return DiscoveredWorktree{
		Name:          name,
		RelPath:       "repo/" + name,
		GitDirRelPath: "repo/.bare/worktrees/" + name,
		BareRelPath:   "repo/.bare",
	}
}

func succeedingGitRunner() *recordingGitRunner {
	return &recordingGitRunner{fn: func(_ context.Context, spec GitCommandSpec) GitCommandResult {
		if slices.Contains(spec.Args, "symbolic-ref") {
			return GitCommandResult{Stdout: []byte("main\n")}
		}
		return GitCommandResult{Stdout: []byte("2026-12-17T10:00:00+09:00\x00subject\n")}
	}}
}

// linkGitFS reports the entries whose slash path ends with one of linkSuffixes as symbolic links.
type linkGitFS struct {
	GitFS
	linkSuffixes []string
}

type linkFileInfo struct{ fs.FileInfo }

func (linkFileInfo) Mode() fs.FileMode { return fs.ModeSymlink }
func (linkFileInfo) IsDir() bool       { return false }

func (l linkGitFS) Lstat(path string) (fs.FileInfo, error) {
	info, err := l.GitFS.Lstat(path)
	slashed := filepath.ToSlash(path)
	for _, suffix := range l.linkSuffixes {
		if strings.HasSuffix(slashed, suffix) && err == nil {
			return linkFileInfo{info}, nil
		}
	}
	return info, err
}

func TestWorktreeGitSafety(t *testing.T) {
	type mutation func(t *testing.T, rootDir string)
	write := func(rel, content string) mutation {
		return func(t *testing.T, rootDir string) { writeTestFile(t, rootDir, rel, content) }
	}
	remove := func(rel string) mutation {
		return func(t *testing.T, rootDir string) {
			if err := os.Remove(filepath.Join(rootDir, filepath.FromSlash(rel))); err != nil {
				t.Fatal(err)
			}
		}
	}
	const gitDir = "repo/.bare/worktrees/main/"

	t.Run("baseline_runs_git", func(t *testing.T) {
		rootDir := t.TempDir()
		writeBareWorktree(t, rootDir, "main", "main")
		runner := succeedingGitRunner()
		ext := NewLocalGitExtractor(LocalGitExtractorOptions{Runner: runner, GitExeResolver: func() (string, error) { return testGitExe, nil }})
		meta, stats := ext.ExtractWorktreeGitWithStats(context.Background(), mustParseTestRoot(t, rootDir), testWorktree("main"), nil)
		if meta.MissingReason != nil || stats.Invocations != 2 || len(runner.specs) != 2 {
			t.Fatalf("baseline = %+v stats=%+v calls=%d, want Git metadata from 2 invocations", meta, stats, len(runner.specs))
		}
	})

	t.Run("relative_paths_accepted", func(t *testing.T) {
		rootDir := t.TempDir()
		writeBareWorktree(t, rootDir, "main", "main")
		writeTestFile(t, rootDir, "repo/main/.git", "gitdir: ../.bare/worktrees/main\n")
		writeTestFile(t, rootDir, gitDir+"gitdir", "../../../main/.git\n")
		runner := succeedingGitRunner()
		ext := NewLocalGitExtractor(LocalGitExtractorOptions{Runner: runner, GitExeResolver: func() (string, error) { return testGitExe, nil }})
		meta, _ := ext.ExtractWorktreeGitWithStats(context.Background(), mustParseTestRoot(t, rootDir), testWorktree("main"), nil)
		if meta.MissingReason != nil || len(runner.specs) != 2 {
			t.Fatalf("relative = %+v calls=%d, want Git metadata", meta, len(runner.specs))
		}
	})

	cases := []struct {
		name   string
		mutate mutation
		links  []string
	}{
		{name: "gitfile_points_elsewhere", mutate: write("repo/main/.git", "gitdir: ../.bare/worktrees/other\n")},
		{name: "gitfile_points_outside_root", mutate: write("repo/main/.git", "gitdir: C:/evil/.bare/worktrees/main\n")},
		{name: "backref_mismatch", mutate: write(gitDir+"gitdir", "../../../other/.git\n")},
		{name: "backref_outside_root", mutate: write(gitDir+"gitdir", "C:/evil/main/.git\n")},
		{name: "backref_missing", mutate: remove(gitDir + "gitdir")},
		{name: "commondir_wrong", mutate: write(gitDir+"commondir", "../../..\n")},
		{name: "commondir_self", mutate: write(gitDir+"commondir", ".\n")},
		{name: "commondir_missing", mutate: remove(gitDir + "commondir")},
		{name: "bare_is_link", links: []string{"repo/.bare"}},
		{name: "gitdir_is_link", links: []string{"repo/.bare/worktrees/main"}},
		{name: "bare_config_is_link", links: []string{"repo/.bare/config"}},
		{name: "bare_config_fsmonitor", mutate: write("repo/.bare/config", "[core]\n\tbare = true\n\tfsmonitor = evil.exe\n")},
		{name: "bare_config_include", mutate: write("repo/.bare/config", "[include]\n\tpath = ../evil.cfg\n")},
		{name: "bare_config_hookspath_bom", mutate: write("repo/.bare/config", "\xEF\xBB\xBF[core]\n\thookspath = evil\n")},
		{name: "bare_config_missing", mutate: remove("repo/.bare/config")},
		{name: "config_worktree_dangerous", mutate: write(gitDir+"config.worktree", "[core]\n\tsshcommand = evil.exe\n")},
		{name: "bare_alternates", mutate: write("repo/.bare/objects/info/alternates", "C:/elsewhere/objects\n")},
		{name: "bare_http_alternates", mutate: write("repo/.bare/objects/info/http-alternates", "http://evil.invalid/\n")},
		{name: "gitdir_alternates", mutate: write(gitDir+"objects/info/alternates", "C:/elsewhere/objects\n")},
		{name: "bare_commondir", mutate: write("repo/.bare/commondir", "../elsewhere\n")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rootDir := t.TempDir()
			writeBareWorktree(t, rootDir, "main", "main")
			if tc.mutate != nil {
				tc.mutate(t, rootDir)
			}
			runner := succeedingGitRunner()
			recFS := &recordingGitFS{inner: linkGitFS{GitFS: osGitFS{}, linkSuffixes: tc.links}}
			ext := NewLocalGitExtractor(LocalGitExtractorOptions{
				Runner:         runner,
				GitExeResolver: func() (string, error) { return testGitExe, nil },
				FS:             recFS,
			})
			meta, stats := ext.ExtractWorktreeGitWithStats(context.Background(), mustParseTestRoot(t, rootDir), testWorktree("main"), nil)
			if len(runner.specs) != 0 || stats.Invocations != 0 {
				t.Fatalf("git invocations = %d/%d, want 0", len(runner.specs), stats.Invocations)
			}
			assertNullGitWithReason(t, meta, GitMissingWorktreeUnsupported)
			for _, p := range append(recFS.readPaths, recFS.statPaths...) {
				slashed := strings.ToLower(filepath.ToSlash(p))
				if strings.Contains(slashed, "/worktrees/other") || strings.Contains(slashed, "c:/evil") || strings.Contains(slashed, "repo/other") {
					t.Fatalf("opened a gitdir target %q", p)
				}
			}
		})
	}
}

// specRecorder delegates to scriptedGitRunner and keeps every spec.
type specRecorder struct {
	inner *scriptedGitRunner
	mu    sync.Mutex
	specs []GitCommandSpec
}

func (s *specRecorder) Run(ctx context.Context, spec GitCommandSpec) GitCommandResult {
	s.mu.Lock()
	s.specs = append(s.specs, spec)
	s.mu.Unlock()
	return s.inner.Run(ctx, spec)
}

type worktreeGitRow struct {
	branch, commitAt, msg, missing string
	stamp                          bool
}

func queryWorktreeGit(t *testing.T, sqlDB *sql.DB, projectID, name string) worktreeGitRow {
	t.Helper()
	var branch, at, msg, missing, stamp sql.NullString
	err := sqlDB.QueryRow(`SELECT git_branch, last_commit_at, last_commit_msg, git_missing_reason, git_stamp
		FROM worktrees WHERE project_id = ? AND name = ?`, projectID, name).Scan(&branch, &at, &msg, &missing, &stamp)
	if err != nil {
		t.Fatal(err)
	}
	return worktreeGitRow{branch: branch.String, commitAt: at.String, msg: msg.String, missing: missing.String, stamp: stamp.Valid}
}

func TestWorktreeGitMetadata(t *testing.T) {
	ctx := context.Background()
	rootDir := t.TempDir()
	writeBareWorktree(t, rootDir, "main", "main")
	writeBareWorktree(t, rootDir, "feat", "feat/x")
	mainDir := filepath.Join(rootDir, "repo", "main")
	featDir := filepath.Join(rootDir, "repo", "feat")

	scripted := newScriptedGitRunner()
	scripted.SetRepo(mainDir, "main", "2026-12-17T01:00:00Z", "main commit 1")
	scripted.SetRepo(featDir, "feat/x", "2026-12-17T02:00:00Z", "feat commit 1")
	runner := &specRecorder{inner: scripted}
	ext := NewLocalGitExtractor(LocalGitExtractorOptions{
		Runner:         runner,
		GitExeResolver: func() (string, error) { return testGitExe, nil },
		LookupEnv:      func(string) (string, bool) { return "", false },
	})

	store := openTestIndexStore(t)
	root := mustParseTestRoot(t, rootDir)
	clock := &steppingFakeClock{now: time.Date(2026, 12, 17, 1, 0, 0, 0, time.UTC)}
	opener := NewFSRootOpener(FSRootOpenerOptions{})
	_, repoKey := ProjectPathAndKey(root, "repo")
	repoID := ProjectID(root.Environment, repoKey)
	runSync := func() RootSyncResult {
		t.Helper()
		clock.Advance(time.Minute)
		res, err := DiscoverAndSyncRoot(ctx, root, opener, store, DiscoverOptions{Clock: clock}, SyncOptions{Clock: clock, GitExtractor: ext})
		if err != nil {
			t.Fatalf("DiscoverAndSyncRoot: %v", err)
		}
		if res.State != ScanStateReady {
			t.Fatalf("sync state = %s, failures=%+v", res.State, res.Failures)
		}
		return res
	}
	sqlDB := store.db.SQL()

	runSync()
	if got := queryWorktreeGit(t, sqlDB, repoID, "main"); got != (worktreeGitRow{branch: "main", commitAt: "2026-12-17T01:00:00Z", msg: "main commit 1", stamp: true}) {
		t.Fatalf("main git = %+v", got)
	}
	if got := queryWorktreeGit(t, sqlDB, repoID, "feat"); got != (worktreeGitRow{branch: "feat/x", commitAt: "2026-12-17T02:00:00Z", msg: "feat commit 1", stamp: true}) {
		t.Fatalf("feat git = %+v", got)
	}
	if scripted.Calls(mainDir) != 2 || scripted.Calls(featDir) != 2 || scripted.TotalCalls() != 4 {
		t.Fatalf("calls main=%d feat=%d total=%d, want 2/2/4", scripted.Calls(mainDir), scripted.Calls(featDir), scripted.TotalCalls())
	}
	wantArgs := [][]string{
		{"--no-pager", "-c", "core.fsmonitor=false", "symbolic-ref", "--quiet", "--short", "HEAD"},
		{"--no-pager", "-c", "core.fsmonitor=false", "log", "-1", "--no-show-signature", "--format=%cI%x00%s", "HEAD", "--"},
	}
	wantEnv := BuildGitEnv(func(string) (string, bool) { return "", false })
	for i, spec := range runner.specs {
		if spec.ExePath != testGitExe || !slices.Equal(spec.Args, wantArgs[i%2]) || !slices.Equal(spec.Env, wantEnv) {
			t.Fatalf("spec[%d] = %+v", i, spec)
		}
		dir := strings.ToLower(filepath.Clean(spec.Dir))
		if dir != strings.ToLower(filepath.Clean(mainDir)) && dir != strings.ToLower(filepath.Clean(featDir)) {
			t.Fatalf("spec[%d].Dir = %q, want a worktree directory", i, spec.Dir)
		}
	}

	expectCalls := func(step string, wantMain, wantFeat int) {
		t.Helper()
		beforeMain, beforeFeat := scripted.Calls(mainDir), scripted.Calls(featDir)
		res := runSync()
		gotMain, gotFeat := scripted.Calls(mainDir)-beforeMain, scripted.Calls(featDir)-beforeFeat
		if gotMain != wantMain || gotFeat != wantFeat || res.GitInvocationsByProject[repoID] != wantMain+wantFeat {
			t.Fatalf("%s: calls main=%d feat=%d metric=%d, want %d/%d", step, gotMain, gotFeat, res.GitInvocationsByProject[repoID], wantMain, wantFeat)
		}
	}

	expectCalls("unchanged", 0, 0)

	scripted.SetRepo(mainDir, "main", "2026-12-17T03:00:00Z", "main commit 2")
	writeTestFile(t, rootDir, "repo/.bare/refs/heads/main", "89abcdef0123456789abcdef0123456789abcdef01\n")
	expectCalls("loose ref of main", 2, 0)
	if got := queryWorktreeGit(t, sqlDB, repoID, "main"); got.msg != "main commit 2" || got.missing != "" {
		t.Fatalf("main after commit = %+v", got)
	}

	writeTestFile(t, rootDir, "repo/.bare/worktrees/feat/logs/HEAD", "log 0\nlog 1\n")
	expectCalls("logs/HEAD of feat", 0, 2)

	writeTestFile(t, rootDir, "repo/.bare/refs/heads/feat/y", "0123456789abcdef0123456789abcdef01234567\n")
	writeTestFile(t, rootDir, "repo/.bare/worktrees/feat/HEAD", "ref: refs/heads/feat/y\n")
	expectCalls("HEAD of feat", 0, 2)

	writeTestFile(t, rootDir, "repo/.bare/packed-refs", "# pack-refs with: peeled fully-peeled sorted\n")
	expectCalls("shared packed-refs", 2, 2)

	expectCalls("unchanged again", 0, 0)

	// Breaking a safety condition drops the cached values without starting Git.
	writeTestFile(t, rootDir, "repo/.bare/worktrees/feat/commondir", "../../..\n")
	expectCalls("unsafe feat", 0, 0)
	if got := queryWorktreeGit(t, sqlDB, repoID, "feat"); got != (worktreeGitRow{missing: string(GitMissingWorktreeUnsupported)}) {
		t.Fatalf("feat after unsafe = %+v", got)
	}

	t.Run("wsl_starts_no_git", func(t *testing.T) {
		wslRunner := succeedingGitRunner()
		wslExt := NewLocalGitExtractor(LocalGitExtractorOptions{Runner: wslRunner, GitExeResolver: func() (string, error) { return testGitExe, nil }})
		wslRoot := Root{Path: `\\wsl.localhost\Ubuntu\home\me\src`, Environment: EnvironmentWSL2}
		meta, stats := wslExt.ExtractWorktreeGitWithStats(ctx, wslRoot, testWorktree("main"), nil)
		if len(wslRunner.specs) != 0 || stats.Invocations != 0 {
			t.Fatalf("WSL git invocations = %d, want 0", len(wslRunner.specs))
		}
		assertNullGitWithReason(t, meta, GitMissingWSL)
	})
}
