package scan

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"tenkyu/internal/shared/pathguard"
	"tenkyu/internal/shared/uncworker"
)

func TestDISC03NoOpenInExcludedSensitiveOrLinkedTargets(t *testing.T) {
	rootDir := t.TempDir()
	outsideDir := t.TempDir()

	writeTestFile(t, outsideDir, ".reifu.jsonc", "{}")
	writeTestFile(t, outsideDir, "README.md", "# outside secret")
	writeTestFile(t, outsideDir, "docs/escape.md", "# escaped")

	writeTestFile(t, rootDir, ".reifu.jsonc", "{}")
	writeTestFile(t, rootDir, "README.md", "# root")
	writeTestFile(t, rootDir, "docs/guide.md", "# guide")

	// Sensitive regions that must never be opened or indexed.
	writeTestFile(t, rootDir, ".env", "SECRET=1")
	writeTestFile(t, rootDir, ".env.local", "TOKEN=2")
	writeTestFile(t, rootDir, "secrets/.env", "API_KEY=3")
	writeTestFile(t, rootDir, "secrets/credentials.json", "{}")
	writeTestFile(t, rootDir, "proj/.reifu.jsonc", "{}")
	writeTestFile(t, rootDir, "proj/.env", "PROJ_SECRET=4")
	writeTestFile(t, rootDir, "proj/SPEC.md", "# spec")

	// Excluded branches containing decoy projects and Markdown files.
	excluded := []string{
		".git",
		"node_modules",
		"target",
		"dist",
		"build",
		"vendor",
		"third_party",
		"GOPATH",
		".venv",
		"__pycache__",
	}
	for _, branch := range excluded {
		writeTestFile(t, rootDir, branch+"/.reifu.jsonc", "{}")
		writeTestFile(t, rootDir, branch+"/README.md", "# excluded")
		writeTestFile(t, rootDir, branch+"/docs/hidden.md", "# hidden")
	}

	// Junctions pointing outside the root boundary.
	createJunction(t, filepath.Join(rootDir, "escape_junction"), outsideDir)
	createJunction(t, filepath.Join(rootDir, "docs", "escape_docs"), outsideDir)

	// Optional symlink if the OS user has symlink privilege.
	symlinkOutside := filepath.Join(rootDir, "escape_symlink")
	_ = os.Symlink(outsideDir, symlinkOutside)

	t.Run("Windows local discovery never visits excluded branches or links", func(t *testing.T) {
		recFS := &recordingLocalFS{}
		opener := NewFSRootOpener(FSRootOpenerOptions{LocalFS: recFS})
		root := mustRoot(t, rootDir)

		res := DiscoverRoot(context.Background(), root, opener, DiscoverOptions{})
		if res.State != ScanStateReady {
			t.Fatalf("state = %s, failures = %+v", res.State, res.Failures)
		}

		// Verify only root and proj were discovered.
		if len(res.Projects) != 2 {
			t.Fatalf("got %d projects, want 2: %+v", len(res.Projects), res.Projects)
		}
		for _, p := range res.Projects {
			if p.RelPath == "escape_junction" || slices.Contains(excluded, p.RelPath) {
				t.Fatalf("forbidden project discovered: %+v", p)
			}
			for _, d := range p.Documents {
				if strings.Contains(d.RelativePath, ".env") ||
					strings.Contains(d.RelativePath, "escape") ||
					strings.Contains(d.RelativePath, "hidden") {
					t.Fatalf("forbidden document discovered: %+v", d)
				}
			}
		}

		// Verify ReadDir was never invoked on excluded branches, junctions, symlinks, or outsideDir.
		for _, visited := range recFS.ReadDirs() {
			lower := strings.ToLower(visited)
			if strings.Contains(lower, strings.ToLower(outsideDir)) {
				t.Fatalf("ReadDir escaped to outsideDir: %q", visited)
			}
			for _, branch := range excluded {
				if strings.Contains(lower, strings.ToLower(string(filepath.Separator)+branch)) {
					t.Fatalf("ReadDir entered excluded branch %q: %q", branch, visited)
				}
			}
			if strings.Contains(lower, "escape_junction") ||
				strings.Contains(lower, "escape_docs") ||
				strings.Contains(lower, "escape_symlink") {
				t.Fatalf("ReadDir followed link/junction: %q", visited)
			}
		}

		// Direct boundary checks on session must also reject excluded branches, parent refs, and junctions.
		session, err := opener.OpenRoot(context.Background(), root)
		if err != nil {
			t.Fatalf("OpenRoot: %v", err)
		}
		defer func() { _ = session.Close(false, "") }()

		beforeCount := len(recFS.ReadDirs())
		for _, badRel := range []string{".git", "node_modules", "../outside", "escape_junction", "docs/escape_docs"} {
			if _, err := session.ListDir(context.Background(), badRel); !errors.Is(err, ErrBoundary) {
				t.Fatalf("ListDir(%q) error = %v, want ErrBoundary", badRel, err)
			}
		}
		if len(recFS.ReadDirs()) != beforeCount {
			t.Fatalf("ListDir touched FS on boundary violations: %v", recFS.ReadDirs()[beforeCount:])
		}
	})

	t.Run("Simulated WSL2 worker never opens files or lists excluded/linked paths", func(t *testing.T) {
		clockCore := newSharedFakeClock(time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC))
		var mu sync.Mutex
		var workerCalls []string
		var nonListOps []string

		runner := newMemRunner(clockCore, memProcessConfig{
			handler: &wslFixtureHandler{
				inner:   uncworker.NewFSHandler(),
				rootMap: map[string]string{`wsl.localhost\ubuntu\home\dev\sec`: rootDir},
				onAnyCall: func(op, relPath string) {
					mu.Lock()
					defer mu.Unlock()
					workerCalls = append(workerCalls, op+":"+relPath)
					if op == "read" || op == "stat" || op == "replace" {
						nonListOps = append(nonListOps, op+":"+relPath)
					}
				},
			},
		})
		opener := NewFSRootOpener(FSRootOpenerOptions{
			WorkerOptions: uncworker.ClientOptions{
				Runner: runner,
				Clock:  workerClock{clockCore},
			},
		})
		root := mustRoot(t, `\\wsl.localhost\Ubuntu\home\dev\sec`)
		res := DiscoverRoot(context.Background(), root, opener, DiscoverOptions{Clock: scanClock{clockCore}})
		if res.State != ScanStateReady {
			t.Fatalf("wsl state = %s, failures = %+v", res.State, res.Failures)
		}
		if len(res.Projects) != 2 {
			t.Fatalf("wsl got %d projects, want 2: %+v", len(res.Projects), res.Projects)
		}

		mu.Lock()
		defer mu.Unlock()
		if len(nonListOps) != 0 {
			t.Fatalf("worker performed file-open/stat/replace ops during discovery: %v", nonListOps)
		}
		for _, call := range workerCalls {
			for _, branch := range excluded {
				if strings.Contains(call, ":"+branch) || strings.Contains(call, "/"+branch) {
					t.Fatalf("worker listed excluded branch %q: %v", branch, call)
				}
			}
			if strings.Contains(call, "escape_junction") ||
				strings.Contains(call, "escape_docs") ||
				strings.Contains(call, "escape_symlink") {
				t.Fatalf("worker listed link/junction: %v", call)
			}
		}
	})
}

type recordingLocalFS struct {
	mu       sync.Mutex
	readDirs []string
}

func (r *recordingLocalFS) ResolveRoot(root pathguard.Path) (pathguard.ResolvedRoot, error) {
	return pathguard.ResolveRoot(root)
}

func (r *recordingLocalFS) ReadDir(dirPath string) ([]fs.DirEntry, error) {
	r.mu.Lock()
	r.readDirs = append(r.readDirs, dirPath)
	r.mu.Unlock()
	return os.ReadDir(dirPath)
}

func (r *recordingLocalFS) ReadDirs() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.readDirs...)
}

func createJunction(t *testing.T, linkPath, targetPath string) {
	t.Helper()
	if runtime.GOOS != "windows" {
		if err := os.Symlink(targetPath, linkPath); err != nil {
			t.Fatalf("Symlink(%q -> %q): %v", linkPath, targetPath, err)
		}
		return
	}
	cmd := exec.Command("cmd", "/c", "mklink", "/J", linkPath, targetPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("mklink /J %q %q failed: %v (%s)", linkPath, targetPath, err, strings.TrimSpace(string(out)))
	}
	t.Cleanup(func() {
		_ = os.Remove(linkPath)
	})
}
