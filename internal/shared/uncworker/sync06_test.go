//go:build windows

package uncworker

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"syscall"
	"testing"
	"time"

	"tenkyu/internal/shared/pathguard"
)

func TestTSYNC06_UnitLexicalAndExcludedBranches(t *testing.T) {
	t.Run("rejects unsafe relative paths", func(t *testing.T) {
		badPaths := []string{
			"..",
			"../outside",
			`..\outside`,
			"docs/../../secret.md",
			"a/../b",
			`C:\Windows\win.ini`,
			`\leading`,
			"/leading",
			"bad\x00name",
			"CORE.md:ads",
			"dir./CORE.md",
			"dir /CORE.md",
			"NUL",
			"docs/COM1.md",
			"docs/lpt9.txt",
		}
		for _, p := range badPaths {
			if _, err := ValidateBoundaryRelPath(p, pathguard.EnvironmentWindows); !errors.Is(err, ErrBoundaryDenied) {
				t.Errorf("ValidateBoundaryRelPath(%q) err = %v, want ErrBoundaryDenied", p, err)
			}
		}
	})

	t.Run("rejects all excluded branches with environment case rules", func(t *testing.T) {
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
			if !IsExcludedSegment(branch, pathguard.EnvironmentWindows) {
				t.Errorf("IsExcludedSegment(%q, Windows) = false, want true", branch)
			}
			if !IsExcludedSegment(branch, pathguard.EnvironmentWSL2) {
				t.Errorf("IsExcludedSegment(%q, WSL2) = false, want true", branch)
			}
			for _, rel := range []string{branch, branch + "/file.md", "docs/" + branch + "/nested.md"} {
				if _, err := ValidateBoundaryRelPath(rel, pathguard.EnvironmentWindows); !errors.Is(err, ErrBoundaryDenied) {
					t.Errorf("Windows ValidateBoundaryRelPath(%q) err = %v, want ErrBoundaryDenied", rel, err)
				}
				if _, err := ValidateBoundaryRelPath(rel, pathguard.EnvironmentWSL2); !errors.Is(err, ErrBoundaryDenied) {
					t.Errorf("WSL2 ValidateBoundaryRelPath(%q) err = %v, want ErrBoundaryDenied", rel, err)
				}
			}
		}

		// Windows ignores case for excluded branches; WSL2 preserves case.
		for _, mixed := range []string{".GIT/config", "Node_Modules/pkg/README.md", "docs/BUILD/out.md"} {
			if _, err := ValidateBoundaryRelPath(mixed, pathguard.EnvironmentWindows); !errors.Is(err, ErrBoundaryDenied) {
				t.Errorf("Windows mixed-case ValidateBoundaryRelPath(%q) err = %v, want ErrBoundaryDenied", mixed, err)
			}
		}
		if _, err := ValidateBoundaryRelPath("Build/README.md", pathguard.EnvironmentWSL2); err != nil {
			t.Errorf("WSL2 Build/README.md unexpected err = %v", err)
		}
	})

	t.Run("accepts allowed relative paths", func(t *testing.T) {
		tests := []struct {
			rel  string
			want []string
		}{
			{rel: "", want: []string{}},
			{rel: ".", want: []string{}},
			{rel: "CORE.md", want: []string{"CORE.md"}},
			{rel: "docs/spec.md", want: []string{"docs", "spec.md"}},
			{rel: `docs\sub\note.md`, want: []string{"docs", "sub", "note.md"}},
		}
		for _, tc := range tests {
			got, err := ValidateBoundaryRelPath(tc.rel, pathguard.EnvironmentWindows)
			if err != nil {
				t.Fatalf("ValidateBoundaryRelPath(%q) err = %v", tc.rel, err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("ValidateBoundaryRelPath(%q) = %v, want %v", tc.rel, got, tc.want)
			}
		}
	})
}

func TestTSYNC06_IntegrationAllowedOperations(t *testing.T) {
	base := t.TempDir()
	rootDir := filepath.Join(base, "root")
	outsideDir := filepath.Join(base, "outside")
	docsDir := filepath.Join(rootDir, "docs")
	gitDir := filepath.Join(rootDir, ".git")

	for _, dir := range []string{docsDir, gitDir, outsideDir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	coreContent := "# Core\n- [ ] task one\n"
	specContent := "# Spec\n0123456789\n"
	mustWriteFile(t, filepath.Join(rootDir, "CORE.md"), coreContent)
	mustWriteFile(t, filepath.Join(docsDir, "spec.md"), specContent)
	mustWriteFile(t, filepath.Join(gitDir, "config"), "secret-git-config")
	mustWriteFile(t, filepath.Join(outsideDir, "secret.md"), "outside-secret")
	makeTestJunction(t, filepath.Join(rootDir, "escape_link"), outsideDir)

	var replaceCalled bool
	var capturedTarget VerifiedTarget
	handler := NewFSHandlerWithOptions(FSHandlerOptions{
		queryAttributes: func(VerifiedTarget) (ShareAttributes, error) { return testCandidateAttributes, nil },
		allowlist:       []ShareAttributes{testCandidateAttributes},
		replaceFunc: func(_ context.Context, target VerifiedTarget, req ReplaceRequest) (ReplaceResult, error) {
			replaceCalled = true
			capturedTarget = target
			return ReplaceResult{
				RelPath:  target.RelPath,
				Revision: req.Revision,
				MtimeNS:  target.MtimeNS,
				Size:     target.Size,
			}, nil
		},
	})

	client := startTestWorkerClient(t, rootDir, handler)
	defer func() { _ = client.Close() }()

	if !client.Reached() {
		t.Fatal("expected client.Reached() to be true")
	}

	// List root: allowed entries appear; excluded and junction entries do not.
	var names []string
	err := client.List(context.Background(), "", func(entry ListEntry) error {
		names = append(names, entry.RelPath)
		return nil
	})
	if err != nil {
		t.Fatalf("List root: %v", err)
	}
	sort.Strings(names)
	wantNames := []string{"CORE.md", "docs"}
	if !reflect.DeepEqual(names, wantNames) {
		t.Fatalf("List root entries = %v, want %v", names, wantNames)
	}

	// List nested directory.
	var docEntries []string
	err = client.List(context.Background(), "docs", func(entry ListEntry) error {
		docEntries = append(docEntries, entry.RelPath)
		return nil
	})
	if err != nil {
		t.Fatalf("List docs: %v", err)
	}
	if !reflect.DeepEqual(docEntries, []string{"docs/spec.md"}) {
		t.Fatalf("List docs entries = %v, want [docs/spec.md]", docEntries)
	}

	// Stat allowed file.
	statRes, err := client.Stat(context.Background(), "docs/spec.md")
	if err != nil {
		t.Fatalf("Stat docs/spec.md: %v", err)
	}
	if statRes.IsDir || statRes.Size != int64(len(specContent)) || statRes.MtimeNS == 0 {
		t.Fatalf("unexpected StatResult: %+v", statRes)
	}

	// Read allowed full file.
	readRes, err := client.Read(context.Background(), "CORE.md", 0)
	if err != nil {
		t.Fatalf("Read CORE.md: %v", err)
	}
	decoded, err := base64.StdEncoding.DecodeString(readRes.ContentBase64)
	if err != nil {
		t.Fatalf("decode Base64: %v", err)
	}
	if string(decoded) != coreContent || readRes.Truncated {
		t.Fatalf("Read CORE.md got %q truncated=%v, want %q truncated=false", decoded, readRes.Truncated, coreContent)
	}

	// Read with small maxBytes boundary.
	truncRes, err := client.Read(context.Background(), "docs/spec.md", 6)
	if err != nil {
		t.Fatalf("Read bounded docs/spec.md: %v", err)
	}
	truncBytes, err := base64.StdEncoding.DecodeString(truncRes.ContentBase64)
	if err != nil {
		t.Fatalf("decode truncated Base64: %v", err)
	}
	if string(truncBytes) != specContent[:6] || !truncRes.Truncated {
		t.Fatalf("bounded Read got %q truncated=%v, want %q truncated=true", truncBytes, truncRes.Truncated, specContent[:6])
	}

	// Replace delivers VerifiedTarget contract.
	repRes, err := client.Replace(context.Background(), ReplaceRequest{
		RelPath:      "CORE.md",
		Revision:     "rev-1",
		MarkerOffset: 10,
		Done:         true,
	})
	if err != nil {
		t.Fatalf("Replace CORE.md: %v", err)
	}
	if !replaceCalled || capturedTarget.RelPath != "CORE.md" || capturedTarget.Size != int64(len(coreContent)) {
		t.Fatalf("unexpected Replace target capture: called=%v target=%+v", replaceCalled, capturedTarget)
	}
	if repRes.RelPath != "CORE.md" || repRes.Revision != "rev-1" {
		t.Fatalf("unexpected ReplaceResult: %+v", repRes)
	}

	// Default NewFSHandler uses the empty product allowlist, so local fixtures are never editable.
	defaultClient := startTestWorkerClient(t, rootDir, NewFSHandler())
	defer func() { _ = defaultClient.Close() }()
	_, err = defaultClient.Replace(context.Background(), ReplaceRequest{
		RelPath:      "CORE.md",
		Revision:     "rev-1",
		MarkerOffset: 10,
		Done:         true,
	})
	var protoErr *ProtocolError
	if !errors.As(err, &protoErr) || protoErr.Code != ErrCodeCapabilityDenied {
		t.Fatalf("default Replace err = %v, want capability_denied", err)
	}
	switch ReasonCode(protoErr.Message) {
	case ReasonAttributesUnavailable, ReasonAttributesMissing, ReasonConfigurationNotAllowlisted:
	default:
		t.Fatalf("default Replace reason = %q, want a design 02 §5 attribute or allowlist reason", protoErr.Message)
	}
}

func TestTSYNC06_SecurityBoundaryEnforcement(t *testing.T) {
	t.Run("rejects parent refs excluded branches junctions and symlinks across all ops", func(t *testing.T) {
		base := t.TempDir()
		rootDir := filepath.Join(base, "root")
		outsideDir := filepath.Join(base, "outside")
		insideDir := filepath.Join(rootDir, "inside")
		subDistDir := filepath.Join(rootDir, "sub", "dist")
		gitDir := filepath.Join(rootDir, ".git")
		nmDir := filepath.Join(rootDir, "node_modules", "pkg")

		for _, dir := range []string{outsideDir, insideDir, subDistDir, gitDir, nmDir} {
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		mustWriteFile(t, filepath.Join(outsideDir, "secret.txt"), "outside-secret")
		mustWriteFile(t, filepath.Join(insideDir, "note.md"), "inside-note")
		mustWriteFile(t, filepath.Join(gitDir, "config"), "git-secret")
		mustWriteFile(t, filepath.Join(nmDir, "README.md"), "nm-readme")
		mustWriteFile(t, filepath.Join(subDistDir, "a.md"), "dist-doc")

		makeTestJunction(t, filepath.Join(rootDir, "escape"), outsideDir)
		makeTestJunction(t, filepath.Join(rootDir, "loop"), insideDir)

		blockedTargets := []string{
			"../outside/secret.txt",
			`..\outside\secret.txt`,
			".git/config",
			"node_modules/pkg/README.md",
			"sub/dist/a.md",
			"escape",
			"escape/secret.txt",
			"ESCAPE/secret.txt",
			"loop",
			"loop/note.md",
		}

		// Also verify OS symlinks when the host permits creating them without elevation.
		symFile := filepath.Join(rootDir, "symfile.txt")
		if err := os.Symlink(filepath.Join(outsideDir, "secret.txt"), symFile); err == nil {
			blockedTargets = append(blockedTargets, "symfile.txt")
		}
		symDir := filepath.Join(rootDir, "symdir")
		if err := os.Symlink(outsideDir, symDir); err == nil {
			blockedTargets = append(blockedTargets, "symdir", "symdir/secret.txt")
		}

		client := startTestWorkerClient(t, rootDir, NewFSHandler())
		defer func() { _ = client.Close() }()

		for _, target := range blockedTargets {
			assertBoundaryDeniedAllOps(t, client, target)
		}
	})

	t.Run("rejects root swap to junction after init", func(t *testing.T) {
		base := t.TempDir()
		rootDir := filepath.Join(base, "root")
		oldRootDir := filepath.Join(base, "root_old")
		outsideDir := filepath.Join(base, "outside")
		for _, dir := range []string{rootDir, outsideDir} {
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		mustWriteFile(t, filepath.Join(rootDir, "CORE.md"), "legit")
		mustWriteFile(t, filepath.Join(outsideDir, "CORE.md"), "outside-secret")

		client := startTestWorkerClient(t, rootDir, NewFSHandler())
		defer func() { _ = client.Close() }()

		if _, err := client.Read(context.Background(), "CORE.md", 0); err != nil {
			t.Fatalf("initial Read failed: %v", err)
		}
		if err := os.Rename(rootDir, oldRootDir); err != nil {
			t.Fatalf("rename root: %v", err)
		}
		makeTestJunction(t, rootDir, outsideDir)

		assertBoundaryDeniedAllOps(t, client, "CORE.md")
	})

	t.Run("rejects root swap to new directory after init", func(t *testing.T) {
		base := t.TempDir()
		rootDir := filepath.Join(base, "root")
		oldRootDir := filepath.Join(base, "root_old")
		if err := os.MkdirAll(rootDir, 0o700); err != nil {
			t.Fatal(err)
		}
		mustWriteFile(t, filepath.Join(rootDir, "CORE.md"), "legit")

		client := startTestWorkerClient(t, rootDir, NewFSHandler())
		defer func() { _ = client.Close() }()

		if err := os.Rename(rootDir, oldRootDir); err != nil {
			t.Fatalf("rename root: %v", err)
		}
		if err := os.MkdirAll(rootDir, 0o700); err != nil {
			t.Fatalf("recreate root: %v", err)
		}
		mustWriteFile(t, filepath.Join(rootDir, "CORE.md"), "decoy")

		assertBoundaryDeniedAllOps(t, client, "CORE.md")
	})

	t.Run("rejects intermediate component swap to junction after init", func(t *testing.T) {
		base := t.TempDir()
		rootDir := filepath.Join(base, "root")
		subDir := filepath.Join(rootDir, "sub")
		oldSubDir := filepath.Join(base, "sub_old")
		outsideDir := filepath.Join(base, "outside")
		for _, dir := range []string{subDir, outsideDir} {
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		mustWriteFile(t, filepath.Join(subDir, "note.md"), "legit")
		mustWriteFile(t, filepath.Join(outsideDir, "note.md"), "outside-secret")

		client := startTestWorkerClient(t, rootDir, NewFSHandler())
		defer func() { _ = client.Close() }()

		if _, err := client.Read(context.Background(), "sub/note.md", 0); err != nil {
			t.Fatalf("initial Read sub/note.md failed: %v", err)
		}
		if err := os.Rename(subDir, oldSubDir); err != nil {
			t.Fatalf("rename sub: %v", err)
		}
		makeTestJunction(t, subDir, outsideDir)

		assertBoundaryDeniedAllOps(t, client, "sub/note.md")
	})

	t.Run("rejects TOCTOU intermediate swap before final handle open", func(t *testing.T) {
		base := t.TempDir()
		rootDir := filepath.Join(base, "root")
		subDir := filepath.Join(rootDir, "sub")
		oldSubDir := filepath.Join(base, "sub_old")
		outsideDir := filepath.Join(base, "outside")
		for _, dir := range []string{subDir, outsideDir} {
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		mustWriteFile(t, filepath.Join(subDir, "note.md"), "legit")
		mustWriteFile(t, filepath.Join(outsideDir, "note.md"), "outside-secret")

		swapped := false
		handler := NewFSHandlerWithOptions(FSHandlerOptions{
			beforeFinalOpen: func() {
				if swapped {
					return
				}
				swapped = true
				if err := os.Rename(subDir, oldSubDir); err != nil {
					t.Errorf("TOCTOU rename sub: %v", err)
					return
				}
				if err := createTestJunction(subDir, outsideDir); err != nil {
					t.Errorf("TOCTOU junction: %v", err)
					return
				}
			},
		})
		client := startTestWorkerClient(t, rootDir, handler)
		defer func() { _ = client.Close() }()

		res, err := client.Read(context.Background(), "sub/note.md", 0)
		if !errors.Is(err, ErrBoundaryDenied) {
			t.Fatalf("TOCTOU Read err = %v, want ErrBoundaryDenied", err)
		}
		if res.ContentBase64 != "" {
			t.Fatalf("expected empty content on denied TOCTOU read, got %q", res.ContentBase64)
		}
	})

	t.Run("rejects TOCTOU root swap before final handle open", func(t *testing.T) {
		base := t.TempDir()
		rootDir := filepath.Join(base, "root")
		oldRootDir := filepath.Join(base, "root_old")
		if err := os.MkdirAll(rootDir, 0o700); err != nil {
			t.Fatal(err)
		}
		mustWriteFile(t, filepath.Join(rootDir, "CORE.md"), "legit")

		swapped := false
		handler := NewFSHandlerWithOptions(FSHandlerOptions{
			beforeFinalOpen: func() {
				if swapped {
					return
				}
				swapped = true
				if err := os.Rename(rootDir, oldRootDir); err != nil {
					t.Errorf("TOCTOU rename root: %v", err)
					return
				}
				if err := os.MkdirAll(rootDir, 0o700); err != nil {
					t.Errorf("TOCTOU recreate root: %v", err)
					return
				}
				if err := os.WriteFile(filepath.Join(rootDir, "CORE.md"), []byte("decoy-secret"), 0o600); err != nil {
					t.Errorf("TOCTOU write decoy: %v", err)
					return
				}
			},
		})
		client := startTestWorkerClient(t, rootDir, handler)
		defer func() { _ = client.Close() }()

		res, err := client.Read(context.Background(), "CORE.md", 0)
		if !errors.Is(err, ErrBoundaryDenied) {
			t.Fatalf("TOCTOU root swap Read err = %v, want ErrBoundaryDenied", err)
		}
		if res.ContentBase64 != "" {
			t.Fatalf("expected empty content on denied TOCTOU root swap, got %q", res.ContentBase64)
		}
	})
}

func TestTSYNC06_ReadMaxBytesBoundary(t *testing.T) {
	base := t.TempDir()
	rootDir := filepath.Join(base, "root")
	if err := os.MkdirAll(rootDir, 0o700); err != nil {
		t.Fatal(err)
	}
	exactData := bytes.Repeat([]byte("a"), MaxDocumentBytes)
	overData := bytes.Repeat([]byte("b"), MaxDocumentBytes+64)
	if err := os.WriteFile(filepath.Join(rootDir, "exact.md"), exactData, 0o600); err != nil {
		t.Fatalf("WriteFile(exact.md): %v", err)
	}
	if err := os.WriteFile(filepath.Join(rootDir, "over.md"), overData, 0o600); err != nil {
		t.Fatalf("WriteFile(over.md): %v", err)
	}

	client := startTestWorkerClient(t, rootDir, NewFSHandler())
	defer func() { _ = client.Close() }()

	cases := []struct {
		name      string
		relPath   string
		maxBytes  int64
		wantData  []byte
		wantTrunc bool
	}{
		{
			name:      "exact MaxDocumentBytes on exact file",
			relPath:   "exact.md",
			maxBytes:  MaxDocumentBytes,
			wantData:  exactData,
			wantTrunc: false,
		},
		{
			name:      "exact MaxDocumentBytes on larger file",
			relPath:   "over.md",
			maxBytes:  MaxDocumentBytes,
			wantData:  overData[:MaxDocumentBytes],
			wantTrunc: true,
		},
		{
			name:      "MaxDocumentBytes+1 clamps to MaxDocumentBytes",
			relPath:   "over.md",
			maxBytes:  MaxDocumentBytes + 1,
			wantData:  overData[:MaxDocumentBytes],
			wantTrunc: true,
		},
		{
			name:      "math.MaxInt64 clamps without int64 overflow",
			relPath:   "over.md",
			maxBytes:  math.MaxInt64,
			wantData:  overData[:MaxDocumentBytes],
			wantTrunc: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := client.Read(context.Background(), tc.relPath, tc.maxBytes)
			if err != nil {
				t.Fatalf("Read(%q, %d) err = %v", tc.relPath, tc.maxBytes, err)
			}
			decoded, err := base64.StdEncoding.DecodeString(res.ContentBase64)
			if err != nil {
				t.Fatalf("decode Base64: %v", err)
			}
			if res.Truncated != tc.wantTrunc {
				t.Fatalf("Truncated = %v, want %v", res.Truncated, tc.wantTrunc)
			}
			if !bytes.Equal(decoded, tc.wantData) {
				t.Fatalf("decoded len = %d, want %d", len(decoded), len(tc.wantData))
			}
		})
	}

	// Ensure the worker loop remains healthy after clamped reads.
	statRes, err := client.Stat(context.Background(), "exact.md")
	if err != nil {
		t.Fatalf("follow-up Stat(exact.md) err = %v", err)
	}
	if statRes.Size != MaxDocumentBytes {
		t.Fatalf("follow-up Stat(exact.md) Size = %d, want %d", statRes.Size, MaxDocumentBytes)
	}
}

func startTestWorkerClient(t *testing.T, rootDir string, handler Handler) *Client {
	t.Helper()
	root := mustParseTestRoot(t, rootDir)
	clock := newFakeClock(time.Now())
	runner := newFakeRunner(clock, fakeProcessConfig{handler: handler})
	client, err := StartClient(context.Background(), root, ClientOptions{
		Runner: runner,
		Clock:  clock,
	})
	if err != nil {
		t.Fatalf("StartClient(%q): %v", rootDir, err)
	}
	return client
}

func assertBoundaryDeniedAllOps(t *testing.T, client *Client, relPath string) {
	t.Helper()
	if err := client.List(context.Background(), relPath, func(ListEntry) error {
		t.Fatalf("unexpected List entry emitted for denied path %q", relPath)
		return nil
	}); !errors.Is(err, ErrBoundaryDenied) {
		t.Errorf("List(%q) err = %v, want ErrBoundaryDenied", relPath, err)
	}
	if _, err := client.Stat(context.Background(), relPath); !errors.Is(err, ErrBoundaryDenied) {
		t.Errorf("Stat(%q) err = %v, want ErrBoundaryDenied", relPath, err)
	}
	if res, err := client.Read(context.Background(), relPath, 0); !errors.Is(err, ErrBoundaryDenied) {
		t.Errorf("Read(%q) err = %v, want ErrBoundaryDenied", relPath, err)
	} else if res.ContentBase64 != "" {
		t.Errorf("Read(%q) leaked data %q on boundary denial", relPath, res.ContentBase64)
	}
	if _, err := client.Replace(context.Background(), ReplaceRequest{
		RelPath:      relPath,
		Revision:     "rev-1",
		MarkerOffset: 0,
		Done:         true,
	}); !errors.Is(err, ErrBoundaryDenied) {
		t.Errorf("Replace(%q) err = %v, want ErrBoundaryDenied", relPath, err)
	}
}

func mustWriteFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("WriteFile(%q): %v", path, err)
	}
}

func makeTestJunction(t *testing.T, link, target string) {
	t.Helper()
	if err := createTestJunction(link, target); err != nil {
		t.Fatalf("%v", err)
	}
}

func createTestJunction(link, target string) error {
	cmd := exec.Command("cmd.exe")
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CmdLine: fmt.Sprintf(`cmd.exe /c mklink /J "%s" "%s"`, link, target),
	}
	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("mklink /J %q -> %q: %w\n%s", link, target, err, output)
	}
	return nil
}
