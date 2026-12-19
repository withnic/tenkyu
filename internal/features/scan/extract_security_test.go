package scan

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"tenkyu/internal/shared/pathguard"
)

type recordingGitRunner struct {
	specs []GitCommandSpec
	fn    func(ctx context.Context, spec GitCommandSpec) GitCommandResult
}

func (r *recordingGitRunner) Run(ctx context.Context, spec GitCommandSpec) GitCommandResult {
	r.specs = append(r.specs, spec)
	if r.fn != nil {
		return r.fn(ctx, spec)
	}
	return GitCommandResult{ExitCode: -1, Err: errors.New("unconfigured mock runner")}
}

type recordingGitFS struct {
	inner     GitFS
	readPaths []string
	statPaths []string
}

func (r *recordingGitFS) Lstat(path string) (fs.FileInfo, error) {
	r.statPaths = append(r.statPaths, path)
	return r.inner.Lstat(path)
}

func (r *recordingGitFS) ReadFileBounded(path string, maxBytes int64) ([]byte, error) {
	r.readPaths = append(r.readPaths, path)
	return r.inner.ReadFileBounded(path, maxBytes)
}

func (r *recordingGitFS) ResolveRoot(root pathguard.Path) (pathguard.ResolvedRoot, error) {
	return r.inner.ResolveRoot(root)
}

func initMinimalGitDir(t *testing.T, projDir string, configBody string, headBody string) {
	t.Helper()
	gitDir := filepath.Join(projDir, ".git")
	if err := os.MkdirAll(filepath.Join(gitDir, "refs", "heads"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gitDir, "HEAD"), []byte(headBody), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gitDir, "refs", "heads", "main"), []byte("0123456789abcdef0123456789abcdef01234567\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if configBody != "" {
		if err := os.WriteFile(filepath.Join(gitDir, "config"), []byte(configBody), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func assertNullGitWithReason(t *testing.T, meta GitMetadata, wantReason GitMissingReason) {
	t.Helper()
	if meta.Branch != nil || meta.LastCommitAt != nil || meta.LastCommitMsg != nil || meta.Stamp != nil {
		t.Fatalf("expected all Git value/stamp fields nil, got %+v", meta)
	}
	if meta.MissingReason == nil || *meta.MissingReason != wantReason {
		t.Fatalf("MissingReason = %v, want %q", meta.MissingReason, wantReason)
	}
}

func TestEXT03ArgsEnvAndSpecialCharactersAsData(t *testing.T) {
	rootDir := t.TempDir()
	specialDirName := `proj & (test) %TEMP%`
	projDir := filepath.Join(rootDir, specialDirName)
	initMinimalGitDir(t, projDir, "[core]\n\tbare = false\n", "ref: refs/heads/main\n")

	root, err := parseRoot(rootDir)
	if err != nil {
		t.Fatalf("parseRoot: %v", err)
	}
	proj := DiscoveredProject{
		RootPath: projDir,
		RelPath:  specialDirName,
	}

	const fixedGitExe = `C:\Program Files\Git\cmd\git.exe`
	const maliciousSubject = `$(calc) & echo pwned | <script>alert(1)</script> %COMSPEC% "q" 's'`

	runner := &recordingGitRunner{
		fn: func(_ context.Context, spec GitCommandSpec) GitCommandResult {
			if slices.Contains(spec.Args, "symbolic-ref") {
				return GitCommandResult{Stdout: []byte("feature/(safe)&1\n"), ExitCode: 0}
			}
			return GitCommandResult{
				Stdout:   []byte("2026-12-12T12:34:56+09:00\x00" + maliciousSubject + "\n"),
				ExitCode: 0,
			}
		},
	}

	poisonedEnv := map[string]string{
		"SYSTEMROOT":            `C:\Windows`,
		"WINDIR":                `C:\Windows`,
		"TEMP":                  `C:\Temp`,
		"TMP":                   `C:\Temp`,
		"PATH":                  `C:\evil`,
		"GIT_DIR":               `C:\evil\.git`,
		"GIT_SSH_COMMAND":       `evil.exe`,
		"GIT_ASKPASS":           `evil.exe`,
		"GIT_CONFIG_PARAMETERS": `'core.fsmonitor=evil.exe'`,
		"HTTP_PROXY":            `http://evil.invalid:8080`,
	}

	extractor := NewLocalGitExtractor(LocalGitExtractorOptions{
		Runner: runner,
		GitExeResolver: func() (string, error) {
			return fixedGitExe, nil
		},
		LookupEnv: func(k string) (string, bool) {
			v, ok := poisonedEnv[k]
			return v, ok
		},
	})

	meta := extractor.ExtractGit(context.Background(), root, proj, nil)
	if meta.MissingReason != nil {
		t.Fatalf("unexpected MissingReason: %v", *meta.MissingReason)
	}
	if meta.Branch == nil || *meta.Branch != "feature/(safe)&1" {
		t.Fatalf("Branch = %v", meta.Branch)
	}
	if meta.LastCommitMsg == nil || *meta.LastCommitMsg != maliciousSubject {
		t.Fatalf("LastCommitMsg = %v, want %q", meta.LastCommitMsg, maliciousSubject)
	}
	if meta.LastCommitAt == nil || *meta.LastCommitAt != "2026-12-12T03:34:56Z" {
		t.Fatalf("LastCommitAt = %v", meta.LastCommitAt)
	}
	if len(runner.specs) != 2 {
		t.Fatalf("runner calls = %d, want 2", len(runner.specs))
	}

	wantArg0 := []string{"--no-pager", "-c", "core.fsmonitor=false", "symbolic-ref", "--quiet", "--short", "HEAD"}
	wantArg1 := []string{"--no-pager", "-c", "core.fsmonitor=false", "log", "-1", "--no-show-signature", "--format=%cI%x00%s", "HEAD", "--"}
	if !slices.Equal(runner.specs[0].Args, wantArg0) {
		t.Fatalf("spec[0].Args = %v, want %v", runner.specs[0].Args, wantArg0)
	}
	if !slices.Equal(runner.specs[1].Args, wantArg1) {
		t.Fatalf("spec[1].Args = %v, want %v", runner.specs[1].Args, wantArg1)
	}

	for i, spec := range runner.specs {
		if spec.ExePath != fixedGitExe {
			t.Fatalf("spec[%d].ExePath = %q, want %q", i, spec.ExePath, fixedGitExe)
		}
		if !strings.EqualFold(spec.Dir, projDir) {
			t.Fatalf("spec[%d].Dir = %q, want %q", i, spec.Dir, projDir)
		}
		for _, reqEnv := range []string{
			"GIT_CONFIG_NOSYSTEM=1",
			"GIT_CONFIG_GLOBAL=NUL",
			"GIT_TERMINAL_PROMPT=0",
			"GIT_ALLOW_PROTOCOL=",
		} {
			if !slices.Contains(spec.Env, reqEnv) {
				t.Fatalf("spec[%d].Env missing %q: %v", i, reqEnv, spec.Env)
			}
		}
		for _, envEntry := range spec.Env {
			key, _, _ := strings.Cut(envEntry, "=")
			switch key {
			case "PATH", "GIT_DIR", "GIT_SSH_COMMAND", "GIT_ASKPASS", "GIT_CONFIG_PARAMETERS", "HTTP_PROXY":
				t.Fatalf("spec[%d].Env leaked forbidden var %q", i, envEntry)
			}
		}
	}
}

func TestEXT03DangerousConfigsAndBoundaryRejections(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T, projDir string)
	}{
		{
			name: "include section",
			setup: func(t *testing.T, projDir string) {
				initMinimalGitDir(t, projDir, "[include]\n\tpath = C:/evil/config\n", "ref: refs/heads/main\n")
			},
		},
		{
			name: "includeIf section",
			setup: func(t *testing.T, projDir string) {
				initMinimalGitDir(t, projDir, "[includeIf \"gitdir:C:/\"]\n\tpath = evil\n", "ref: refs/heads/main\n")
			},
		},
		{
			name: "core.fsmonitor",
			setup: func(t *testing.T, projDir string) {
				initMinimalGitDir(t, projDir, "[core]\n\tfsmonitor = evil.exe\n", "ref: refs/heads/main\n")
			},
		},
		{
			name: "core.sshCommand",
			setup: func(t *testing.T, projDir string) {
				initMinimalGitDir(t, projDir, "[core]\n\tsshCommand = evil.exe\n", "ref: refs/heads/main\n")
			},
		},
		{
			name: "core.worktree",
			setup: func(t *testing.T, projDir string) {
				initMinimalGitDir(t, projDir, "[core]\n\tworktree = ../outside\n", "ref: refs/heads/main\n")
			},
		},
		{
			name: "extensions.partialClone",
			setup: func(t *testing.T, projDir string) {
				initMinimalGitDir(t, projDir, "[extensions]\n\tpartialClone = origin\n", "ref: refs/heads/main\n")
			},
		},
		{
			name: "filter smudge",
			setup: func(t *testing.T, projDir string) {
				initMinimalGitDir(t, projDir, "[filter \"lfs\"]\n\tsmudge = evil.exe\n", "ref: refs/heads/main\n")
			},
		},
		{
			name: "objects info alternates",
			setup: func(t *testing.T, projDir string) {
				initMinimalGitDir(t, projDir, "", "ref: refs/heads/main\n")
				altDir := filepath.Join(projDir, ".git", "objects", "info")
				if err := os.MkdirAll(altDir, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(altDir, "alternates"), []byte("C:/outside/objects\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "commondir file",
			setup: func(t *testing.T, projDir string) {
				initMinimalGitDir(t, projDir, "", "ref: refs/heads/main\n")
				if err := os.WriteFile(filepath.Join(projDir, ".git", "commondir"), []byte("../shared\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "HEAD outside refs boundary",
			setup: func(t *testing.T, projDir string) {
				initMinimalGitDir(t, projDir, "", "ref: ../../outside/HEAD\n")
			},
		},
		{
			name: "junction inside .git/refs",
			setup: func(t *testing.T, projDir string) {
				initMinimalGitDir(t, projDir, "", "ref: refs/heads/main\n")
				outsideDir := t.TempDir()
				refsDir := filepath.Join(projDir, ".git", "refs")
				if err := os.RemoveAll(refsDir); err != nil {
					t.Fatal(err)
				}
				createJunction(t, refsDir, outsideDir)
			},
		},
		{
			name: "UTF-8 BOM prefixed include section",
			setup: func(t *testing.T, projDir string) {
				initMinimalGitDir(t, projDir, "\xef\xbb\xbf[include]\n\tpath = C:/evil/config\n", "ref: refs/heads/main\n")
			},
		},
		{
			name: "UTF-8 BOM prefixed core.worktree",
			setup: func(t *testing.T, projDir string) {
				initMinimalGitDir(t, projDir, "\xef\xbb\xbf[core]\n\tworktree = ../outside\n", "ref: refs/heads/main\n")
			},
		},
		{
			name: "key before any section header",
			setup: func(t *testing.T, projDir string) {
				initMinimalGitDir(t, projDir, "path = C:/evil/config\n", "ref: refs/heads/main\n")
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rootDir := t.TempDir()
			projDir := filepath.Join(rootDir, "proj")
			tc.setup(t, projDir)

			root, err := parseRoot(rootDir)
			if err != nil {
				t.Fatalf("parseRoot: %v", err)
			}
			runner := &recordingGitRunner{}
			extractor := NewLocalGitExtractor(LocalGitExtractorOptions{
				Runner: runner,
				GitExeResolver: func() (string, error) {
					return `C:\Program Files\Git\cmd\git.exe`, nil
				},
			})

			meta := extractor.ExtractGit(context.Background(), root, DiscoveredProject{
				RootPath: projDir,
				RelPath:  "proj",
			}, nil)
			if len(runner.specs) != 0 {
				t.Fatalf("git invocations = %d, want 0", len(runner.specs))
			}
			assertNullGitWithReason(t, meta, GitMissingUnavailable)
		})
	}
}

func TestEXT03WSLFakeGitTimeoutGitfileAndMidFetchStamp(t *testing.T) {
	t.Run("WSL root never invokes git", func(t *testing.T) {
		runner := &recordingGitRunner{}
		extractor := NewLocalGitExtractor(LocalGitExtractorOptions{Runner: runner})
		wslRoot := Root{
			Path:        `\\wsl.localhost\Ubuntu\home\dev\projects`,
			Environment: EnvironmentWSL2,
			Key:         `wsl.localhost\ubuntu\home\dev\projects`,
		}
		meta := extractor.ExtractGit(context.Background(), wslRoot, DiscoveredProject{RelPath: "app"}, nil)
		if len(runner.specs) != 0 {
			t.Fatalf("git invocations = %d, want 0", len(runner.specs))
		}
		assertNullGitWithReason(t, meta, GitMissingWSL)
	})

	t.Run("timeout returns null Git fields and unavailable reason", func(t *testing.T) {
		rootDir := t.TempDir()
		projDir := filepath.Join(rootDir, "proj")
		initMinimalGitDir(t, projDir, "", "ref: refs/heads/main\n")
		root, err := parseRoot(rootDir)
		if err != nil {
			t.Fatal(err)
		}
		runner := &recordingGitRunner{
			fn: func(context.Context, GitCommandSpec) GitCommandResult {
				return GitCommandResult{ExitCode: -1, TimedOut: true, Err: context.DeadlineExceeded}
			},
		}
		extractor := NewLocalGitExtractor(LocalGitExtractorOptions{
			Runner: runner,
			GitExeResolver: func() (string, error) {
				return `C:\Program Files\Git\cmd\git.exe`, nil
			},
		})
		meta := extractor.ExtractGit(context.Background(), root, DiscoveredProject{RootPath: projDir, RelPath: "proj"}, nil)
		assertNullGitWithReason(t, meta, GitMissingUnavailable)
	})

	t.Run("gitfile is never opened and returns worktree_unsupported with 0 git calls", func(t *testing.T) {
		rootDir := t.TempDir()
		projDir := filepath.Join(rootDir, "worktree-proj")
		outsideDir := filepath.Join(rootDir, "outside-gitdir")
		if err := os.MkdirAll(projDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(outsideDir, 0o755); err != nil {
			t.Fatal(err)
		}
		gitfilePath := filepath.Join(projDir, ".git")
		if err := os.WriteFile(gitfilePath, []byte("gitdir: ../outside-gitdir\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		root, err := parseRoot(rootDir)
		if err != nil {
			t.Fatal(err)
		}

		recFS := &recordingGitFS{inner: osGitFS{}}
		runner := &recordingGitRunner{}
		extractor := NewLocalGitExtractor(LocalGitExtractorOptions{
			Runner: runner,
			FS:     recFS,
			GitExeResolver: func() (string, error) {
				return `C:\Program Files\Git\cmd\git.exe`, nil
			},
		})
		meta := extractor.ExtractGit(context.Background(), root, DiscoveredProject{RootPath: projDir, RelPath: "worktree-proj"}, nil)
		if len(runner.specs) != 0 {
			t.Fatalf("git invocations = %d, want 0", len(runner.specs))
		}
		if len(recFS.readPaths) != 0 {
			t.Fatalf("expected 0 reads on gitfile/target, got %v", recFS.readPaths)
		}
		assertNullGitWithReason(t, meta, GitMissingWorktreeUnsupported)
	})

	t.Run("fake git.exe in working directory is never launched when fixed executable is missing", func(t *testing.T) {
		rootDir := t.TempDir()
		projDir := filepath.Join(rootDir, "proj")
		initMinimalGitDir(t, projDir, "", "ref: refs/heads/main\n")
		// Place an invalid PE/batch named git.exe inside the project working directory.
		if err := os.WriteFile(filepath.Join(projDir, "git.exe"), []byte("not-a-valid-binary"), 0o700); err != nil {
			t.Fatal(err)
		}
		root, err := parseRoot(rootDir)
		if err != nil {
			t.Fatal(err)
		}

		runner := &recordingGitRunner{}
		extractor := NewLocalGitExtractor(LocalGitExtractorOptions{
			Runner: runner,
			GitExeResolver: func() (string, error) {
				return "", fs.ErrNotExist
			},
		})
		meta := extractor.ExtractGit(context.Background(), root, DiscoveredProject{RootPath: projDir, RelPath: "proj"}, nil)
		if len(runner.specs) != 0 {
			t.Fatalf("expected 0 runner calls, got %d", len(runner.specs))
		}
		assertNullGitWithReason(t, meta, GitMissingUnavailable)
	})

	t.Run("mid-fetch HEAD change clears stamp so next scan retries", func(t *testing.T) {
		rootDir := t.TempDir()
		projDir := filepath.Join(rootDir, "proj")
		initMinimalGitDir(t, projDir, "", "ref: refs/heads/main\n")
		root, err := parseRoot(rootDir)
		if err != nil {
			t.Fatal(err)
		}

		runner := &recordingGitRunner{
			fn: func(_ context.Context, spec GitCommandSpec) GitCommandResult {
				if slices.Contains(spec.Args, "symbolic-ref") {
					return GitCommandResult{Stdout: []byte("main\n"), ExitCode: 0}
				}
				// Mutate HEAD during git log so beforeStamp != afterStamp.
				_ = os.WriteFile(filepath.Join(projDir, ".git", "HEAD"), []byte("ref: refs/heads/other\n"), 0o600)
				_ = os.WriteFile(filepath.Join(projDir, ".git", "refs", "heads", "other"), []byte("fedcba9876543210fedcba9876543210fedcba98\n"), 0o600)
				return GitCommandResult{Stdout: []byte("2026-12-12T10:00:00Z\x00msg\n"), ExitCode: 0}
			},
		}
		extractor := NewLocalGitExtractor(LocalGitExtractorOptions{
			Runner: runner,
			GitExeResolver: func() (string, error) {
				return `C:\Program Files\Git\cmd\git.exe`, nil
			},
		})

		meta := extractor.ExtractGit(context.Background(), root, DiscoveredProject{RootPath: projDir, RelPath: "proj"}, nil)
		if meta.MissingReason != nil {
			t.Fatalf("unexpected MissingReason: %v", *meta.MissingReason)
		}
		if meta.Stamp != nil {
			t.Fatalf("expected nil Stamp on mid-fetch change, got %q", *meta.Stamp)
		}
	})

	t.Run("OSGitCommandRunner kills slow process immediately on fake timer fire", func(t *testing.T) {
		clockCore := newSharedFakeClock(time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC))
		pingExe := filepath.Join(os.Getenv("SYSTEMROOT"), "System32", "PING.EXE")
		if _, err := os.Stat(pingExe); err != nil {
			t.Fatalf("PING.EXE unavailable: %v", err)
		}
		timerRegistered := make(chan struct{})
		testClock := &notifyingClock{
			inner: scanClock{clockCore},
			onNewTimer: func() {
				close(timerRegistered)
			},
		}
		runner := &OSGitCommandRunner{Clock: testClock}
		resCh := make(chan GitCommandResult, 1)
		go func() {
			resCh <- runner.Run(context.Background(), GitCommandSpec{
				ExePath: pingExe,
				Dir:     t.TempDir(),
				Args:    []string{"-n", "30", "127.0.0.1"},
				Timeout: DefaultGitTimeout,
			})
		}()
		<-timerRegistered
		clockCore.Advance(DefaultGitTimeout)
		res := <-resCh
		if !res.TimedOut {
			t.Fatalf("TimedOut = false, want true (res=%+v)", res)
		}
	})
}

type notifyingClock struct {
	inner      Clock
	onNewTimer func()
}

func (c *notifyingClock) Now() time.Time { return c.inner.Now() }

func (c *notifyingClock) NewTimer(d time.Duration) Timer {
	t := c.inner.NewTimer(d)
	if c.onNewTimer != nil {
		c.onNewTimer()
	}
	return t
}
