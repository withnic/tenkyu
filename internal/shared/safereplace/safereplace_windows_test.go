//go:build windows

package safereplace

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"

	"tenkyu/internal/shared/pathguard"
)

func TestTWRITE01_WindowsLocalReplaceAndFailureRecovery(t *testing.T) {
	ctx := context.Background()

	t.Run("LF document toggles single byte and preserves ACL", func(t *testing.T) {
		rootDir := t.TempDir()
		docsDir := filepath.Join(rootDir, "docs")
		if err := os.MkdirAll(docsDir, 0o755); err != nil {
			t.Fatal(err)
		}
		targetPath := filepath.Join(docsDir, "spec.md")
		initial := []byte("# Title\n\n- [ ] first task\n- [x] second task\n")
		if err := os.WriteFile(targetPath, initial, 0o600); err != nil {
			t.Fatal(err)
		}
		wantSDDL := applyCustomProtectedDACL(t, targetPath)
		offset := int64(bytes.Index(initial, []byte("[ ]")) + 1)

		root, err := pathguard.ParsePath(rootDir)
		if err != nil {
			t.Fatal(err)
		}

		res, err := Replace(ctx, ReplaceRequest{
			Root:             root,
			RelPath:          "docs/spec.md",
			ExpectedRevision: sha256Hex(initial),
			MarkerOffset:     offset,
			Done:             true,
		})
		if err != nil {
			t.Fatalf("Replace(true) failed: %v", err)
		}
		if !res.Changed {
			t.Fatalf("expected Changed=true")
		}

		afterTrue, err := os.ReadFile(targetPath)
		if err != nil {
			t.Fatal(err)
		}
		assertSingleByteDiff(t, initial, afterTrue, offset, 'x')
		if res.Revision != sha256Hex(afterTrue) {
			t.Fatalf("revision mismatch: got %s want %s", res.Revision, sha256Hex(afterTrue))
		}
		if gotSDDL := readDACLSDDL(t, targetPath); gotSDDL != wantSDDL {
			t.Fatalf("DACL changed: got %s want %s", gotSDDL, wantSDDL)
		}
		assertNoTempFiles(t, docsDir)

		res2, err := Replace(ctx, ReplaceRequest{
			Root:             root,
			RelPath:          "docs/spec.md",
			ExpectedRevision: res.Revision,
			MarkerOffset:     offset,
			Done:             false,
		})
		if err != nil {
			t.Fatalf("Replace(false) failed: %v", err)
		}
		if !res2.Changed {
			t.Fatalf("expected Changed=true on untoggle")
		}
		afterFalse, err := os.ReadFile(targetPath)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(afterFalse, initial) {
			t.Fatalf("untoggle did not restore exact original bytes")
		}
		if gotSDDL := readDACLSDDL(t, targetPath); gotSDDL != wantSDDL {
			t.Fatalf("DACL changed after untoggle: got %s want %s", gotSDDL, wantSDDL)
		}
		assertNoTempFiles(t, docsDir)
	})

	t.Run("CRLF document toggles single byte and preserves CRLF and ACL", func(t *testing.T) {
		rootDir := t.TempDir()
		targetPath := filepath.Join(rootDir, "CORE.md")
		initial := []byte("# 設計\r\n\r\n- [ ] 日本語タスク\r\n- [x] 完了済み\r\n")
		if err := os.WriteFile(targetPath, initial, 0o600); err != nil {
			t.Fatal(err)
		}
		wantSDDL := applyCustomProtectedDACL(t, targetPath)
		offset := int64(bytes.Index(initial, []byte("[ ]")) + 1)

		root, err := pathguard.ParsePath(rootDir)
		if err != nil {
			t.Fatal(err)
		}

		res, err := Replace(ctx, ReplaceRequest{
			Root:             root,
			RelPath:          "CORE.md",
			ExpectedRevision: sha256Hex(initial),
			MarkerOffset:     offset,
			Done:             true,
		})
		if err != nil {
			t.Fatalf("Replace(true) failed: %v", err)
		}
		if !res.Changed {
			t.Fatalf("expected Changed=true")
		}
		updated, err := os.ReadFile(targetPath)
		if err != nil {
			t.Fatal(err)
		}
		assertSingleByteDiff(t, initial, updated, offset, 'x')
		if !bytes.Contains(updated, []byte("\r\n")) {
			t.Fatalf("CRLF line endings were lost")
		}
		if gotSDDL := readDACLSDDL(t, targetPath); gotSDDL != wantSDDL {
			t.Fatalf("DACL changed: got %s want %s", gotSDDL, wantSDDL)
		}
		assertNoTempFiles(t, rootDir)
	})

	t.Run("no-op when state already matches current revision", func(t *testing.T) {
		rootDir := t.TempDir()
		targetPath := filepath.Join(rootDir, "CORE.md")
		initial := []byte("- [x] done\n")
		if err := os.WriteFile(targetPath, initial, 0o600); err != nil {
			t.Fatal(err)
		}
		wantSDDL := applyCustomProtectedDACL(t, targetPath)
		offset := int64(bytes.Index(initial, []byte("[x]")) + 1)
		root, err := pathguard.ParsePath(rootDir)
		if err != nil {
			t.Fatal(err)
		}

		res, err := Replace(ctx, ReplaceRequest{
			Root:             root,
			RelPath:          "CORE.md",
			ExpectedRevision: sha256Hex(initial),
			MarkerOffset:     offset,
			Done:             true,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Changed {
			t.Fatalf("expected Changed=false")
		}
		got, err := os.ReadFile(targetPath)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, initial) {
			t.Fatalf("file modified on no-op")
		}
		if gotSDDL := readDACLSDDL(t, targetPath); gotSDDL != wantSDDL {
			t.Fatalf("DACL changed on no-op: got %s want %s", gotSDDL, wantSDDL)
		}
		assertNoTempFiles(t, rootDir)
	})

	t.Run("injected replace failure keeps original file, ACL, and removes temp file", func(t *testing.T) {
		rootDir := t.TempDir()
		targetPath := filepath.Join(rootDir, "CORE.md")
		initial := []byte("- [ ] item\r\n")
		if err := os.WriteFile(targetPath, initial, 0o600); err != nil {
			t.Fatal(err)
		}
		wantSDDL := applyCustomProtectedDACL(t, targetPath)
		offset := int64(bytes.Index(initial, []byte("[ ]")) + 1)
		root, err := pathguard.ParsePath(rootDir)
		if err != nil {
			t.Fatal(err)
		}

		injectedErr := errors.New("simulated replace failure")
		_, err = ReplaceWithOptions(ctx, ReplaceRequest{
			Root:             root,
			RelPath:          "CORE.md",
			ExpectedRevision: sha256Hex(initial),
			MarkerOffset:     offset,
			Done:             true,
		}, Options{
			ReplaceFile: func(_, tempPath string) error {
				if _, statErr := os.Stat(tempPath); statErr != nil {
					t.Errorf("expected temp file %s to exist before replace", tempPath)
				}
				return injectedErr
			},
		})
		if !errors.Is(err, ErrReplaceFailed) || !errors.Is(err, injectedErr) {
			t.Fatalf("expected ErrReplaceFailed wrapping injectedErr, got %v", err)
		}
		got, err := os.ReadFile(targetPath)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, initial) {
			t.Fatalf("original file altered on failure")
		}
		if gotSDDL := readDACLSDDL(t, targetPath); gotSDDL != wantSDDL {
			t.Fatalf("DACL changed on failure: got %s want %s", gotSDDL, wantSDDL)
		}
		assertNoTempFiles(t, rootDir)
	})

	t.Run("before-replace hook failure keeps original file, ACL, and removes temp file", func(t *testing.T) {
		rootDir := t.TempDir()
		targetPath := filepath.Join(rootDir, "CORE.md")
		initial := []byte("- [ ] item\n")
		if err := os.WriteFile(targetPath, initial, 0o600); err != nil {
			t.Fatal(err)
		}
		wantSDDL := applyCustomProtectedDACL(t, targetPath)
		offset := int64(bytes.Index(initial, []byte("[ ]")) + 1)
		root, err := pathguard.ParsePath(rootDir)
		if err != nil {
			t.Fatal(err)
		}

		hookErr := errors.New("aborted before replace")
		_, err = ReplaceWithOptions(ctx, ReplaceRequest{
			Root:             root,
			RelPath:          "CORE.md",
			ExpectedRevision: sha256Hex(initial),
			MarkerOffset:     offset,
			Done:             true,
		}, Options{
			BeforeReplace: func() error { return hookErr },
		})
		if !errors.Is(err, hookErr) {
			t.Fatalf("expected hookErr, got %v", err)
		}
		got, err := os.ReadFile(targetPath)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, initial) {
			t.Fatalf("original file altered on hook failure")
		}
		if gotSDDL := readDACLSDDL(t, targetPath); gotSDDL != wantSDDL {
			t.Fatalf("DACL changed on hook failure: got %s want %s", gotSDDL, wantSDDL)
		}
		assertNoTempFiles(t, rootDir)
	})
}

func TestTWRITE02_BoundaryParentSwapCompetingWriterLinks(t *testing.T) {
	ctx := context.Background()

	t.Run("rejects lexical and boundary violations", func(t *testing.T) {
		rootDir := t.TempDir()
		targetPath := filepath.Join(rootDir, "CORE.md")
		initial := []byte("- [ ] keep\n")
		if err := os.WriteFile(targetPath, initial, 0o600); err != nil {
			t.Fatal(err)
		}
		root, err := pathguard.ParsePath(rootDir)
		if err != nil {
			t.Fatal(err)
		}

		badRelPaths := []string{
			"../outside.md",
			`C:\Windows\win.ini`,
			"docs/CORE.md:stream",
			"CON.md",
			"docs/NUL.md",
			"docs./CORE.md",
			".git/CORE.md",
			"node_modules/pkg/README.md",
		}
		for _, rel := range badRelPaths {
			_, err := Replace(ctx, ReplaceRequest{
				Root:             root,
				RelPath:          rel,
				ExpectedRevision: sha256Hex(initial),
				MarkerOffset:     3,
				Done:             true,
			})
			if !errors.Is(err, ErrBoundary) {
				t.Errorf("RelPath %q: got err=%v, want ErrBoundary", rel, err)
			}
		}

		_, err = Replace(ctx, ReplaceRequest{
			Root:             pathguard.Path{Path: `\\other-server\share\proj`, Environment: pathguard.EnvironmentWSL2},
			RelPath:          "CORE.md",
			ExpectedRevision: sha256Hex(initial),
			MarkerOffset:     3,
			Done:             true,
		})
		if !errors.Is(err, ErrBoundary) {
			t.Fatalf("general UNC root: got err=%v, want ErrBoundary", err)
		}
	})

	t.Run("rejects directory junction inside root", func(t *testing.T) {
		base := t.TempDir()
		rootDir := filepath.Join(base, "root")
		outsideDir := filepath.Join(base, "outside")
		if err := os.MkdirAll(rootDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(outsideDir, 0o755); err != nil {
			t.Fatal(err)
		}
		outsideFile := filepath.Join(outsideDir, "spec.md")
		initial := []byte("- [ ] secret\n")
		if err := os.WriteFile(outsideFile, initial, 0o600); err != nil {
			t.Fatal(err)
		}
		wantSDDL := applyCustomProtectedDACL(t, outsideFile)
		junctionPath := filepath.Join(rootDir, "docs")
		createJunction(t, junctionPath, outsideDir)

		root, err := pathguard.ParsePath(rootDir)
		if err != nil {
			t.Fatal(err)
		}
		_, err = Replace(ctx, ReplaceRequest{
			Root:             root,
			RelPath:          "docs/spec.md",
			ExpectedRevision: sha256Hex(initial),
			MarkerOffset:     3,
			Done:             true,
		})
		if !errors.Is(err, ErrBoundary) {
			t.Fatalf("expected ErrBoundary for junction, got %v", err)
		}
		got, err := os.ReadFile(outsideFile)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, initial) {
			t.Fatalf("file behind junction was modified")
		}
		if gotSDDL := readDACLSDDL(t, outsideFile); gotSDDL != wantSDDL {
			t.Fatalf("DACL behind junction changed: got %s want %s", gotSDDL, wantSDDL)
		}
	})

	t.Run("rejects parent directory swap before target open", func(t *testing.T) {
		base := t.TempDir()
		rootDir := filepath.Join(base, "root")
		docsDir := filepath.Join(rootDir, "docs")
		swappedDir := filepath.Join(base, "swapped")
		movedOldDir := filepath.Join(base, "old_docs")
		for _, d := range []string{docsDir, swappedDir} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}

		initial := []byte("- [ ] task\n")
		origFile := filepath.Join(docsDir, "spec.md")
		swapFile := filepath.Join(swappedDir, "spec.md")
		for _, f := range []string{origFile, swapFile} {
			if err := os.WriteFile(f, initial, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		wantOrigSDDL := applyCustomProtectedDACL(t, origFile)
		wantSwapSDDL := applyCustomProtectedDACL(t, swapFile)

		root, err := pathguard.ParsePath(rootDir)
		if err != nil {
			t.Fatal(err)
		}
		_, err = ReplaceWithOptions(ctx, ReplaceRequest{
			Root:             root,
			RelPath:          "docs/spec.md",
			ExpectedRevision: sha256Hex(initial),
			MarkerOffset:     3,
			Done:             true,
		}, Options{
			BeforeTargetOpen: func() error {
				if err := os.Rename(docsDir, movedOldDir); err != nil {
					return err
				}
				return os.Rename(swappedDir, docsDir)
			},
		})
		if !errors.Is(err, ErrBoundary) {
			t.Fatalf("expected ErrBoundary on parent swap, got %v", err)
		}
		if got, _ := os.ReadFile(filepath.Join(movedOldDir, "spec.md")); !bytes.Equal(got, initial) {
			t.Fatalf("original file changed after parent swap")
		}
		if gotSDDL := readDACLSDDL(t, filepath.Join(movedOldDir, "spec.md")); gotSDDL != wantOrigSDDL {
			t.Fatalf("original DACL changed: got %s want %s", gotSDDL, wantOrigSDDL)
		}
		if got, _ := os.ReadFile(origFile); !bytes.Equal(got, initial) {
			t.Fatalf("swapped file changed")
		}
		if gotSDDL := readDACLSDDL(t, origFile); gotSDDL != wantSwapSDDL {
			t.Fatalf("swapped DACL changed: got %s want %s", gotSDDL, wantSwapSDDL)
		}
		assertNoTempFiles(t, docsDir)
		assertNoTempFiles(t, movedOldDir)
	})

	t.Run("rejects parent directory swap before replace", func(t *testing.T) {
		base := t.TempDir()
		rootDir := filepath.Join(base, "root")
		docsDir := filepath.Join(rootDir, "docs")
		swappedDir := filepath.Join(base, "swapped")
		movedOldDir := filepath.Join(base, "old_docs")
		for _, d := range []string{docsDir, swappedDir} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}

		initial := []byte("- [ ] task\n")
		origFile := filepath.Join(docsDir, "spec.md")
		swapFile := filepath.Join(swappedDir, "spec.md")
		for _, f := range []string{origFile, swapFile} {
			if err := os.WriteFile(f, initial, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		wantOrigSDDL := applyCustomProtectedDACL(t, origFile)

		root, err := pathguard.ParsePath(rootDir)
		if err != nil {
			t.Fatal(err)
		}
		_, err = ReplaceWithOptions(ctx, ReplaceRequest{
			Root:             root,
			RelPath:          "docs/spec.md",
			ExpectedRevision: sha256Hex(initial),
			MarkerOffset:     3,
			Done:             true,
		}, Options{
			BeforeReplace: func() error {
				if err := os.Rename(docsDir, movedOldDir); err != nil {
					return err
				}
				return os.Rename(swappedDir, docsDir)
			},
		})
		if !errors.Is(err, ErrBoundary) {
			t.Fatalf("expected ErrBoundary on parent swap before replace, got %v", err)
		}
		if got, _ := os.ReadFile(filepath.Join(movedOldDir, "spec.md")); !bytes.Equal(got, initial) {
			t.Fatalf("original file changed after parent swap")
		}
		if gotSDDL := readDACLSDDL(t, filepath.Join(movedOldDir, "spec.md")); gotSDDL != wantOrigSDDL {
			t.Fatalf("original DACL changed: got %s want %s", gotSDDL, wantOrigSDDL)
		}
		assertNoTempFiles(t, docsDir)
	})

	t.Run("rejects target file swap before replace", func(t *testing.T) {
		rootDir := t.TempDir()
		targetPath := filepath.Join(rootDir, "CORE.md")
		initial := []byte("- [ ] task\n")
		if err := os.WriteFile(targetPath, initial, 0o600); err != nil {
			t.Fatal(err)
		}
		root, err := pathguard.ParsePath(rootDir)
		if err != nil {
			t.Fatal(err)
		}

		_, err = ReplaceWithOptions(ctx, ReplaceRequest{
			Root:             root,
			RelPath:          "CORE.md",
			ExpectedRevision: sha256Hex(initial),
			MarkerOffset:     3,
			Done:             true,
		}, Options{
			BeforeReplace: func() error {
				altPath := filepath.Join(rootDir, "alt.md")
				if err := os.WriteFile(altPath, initial, 0o600); err != nil {
					return err
				}
				if err := os.Remove(targetPath); err != nil {
					return err
				}
				return os.Rename(altPath, targetPath)
			},
		})
		if !errors.Is(err, ErrConflict) {
			t.Fatalf("expected ErrConflict on target file swap, got %v", err)
		}
		if got, _ := os.ReadFile(targetPath); !bytes.Equal(got, initial) {
			t.Fatalf("replaced target unexpectedly modified")
		}
		assertNoTempFiles(t, rootDir)
	})

	t.Run("rejects same-size content edit preserving mtime before replace", func(t *testing.T) {
		rootDir := t.TempDir()
		targetPath := filepath.Join(rootDir, "CORE.md")
		initial := []byte("- [ ] first\n- [ ] second\n")
		externalEdit := []byte("- [ ] first\n- [x] second\n")
		if err := os.WriteFile(targetPath, initial, 0o600); err != nil {
			t.Fatal(err)
		}
		wantSDDL := applyCustomProtectedDACL(t, targetPath)
		origInfo, err := os.Stat(targetPath)
		if err != nil {
			t.Fatal(err)
		}
		origModTime := origInfo.ModTime()

		root, err := pathguard.ParsePath(rootDir)
		if err != nil {
			t.Fatal(err)
		}
		offset := int64(bytes.Index(initial, []byte("[ ]")) + 1)

		_, err = ReplaceWithOptions(ctx, ReplaceRequest{
			Root:             root,
			RelPath:          "CORE.md",
			ExpectedRevision: sha256Hex(initial),
			MarkerOffset:     offset,
			Done:             true,
		}, Options{
			BeforeReplace: func() error {
				if err := os.WriteFile(targetPath, externalEdit, 0o600); err != nil {
					return err
				}
				return os.Chtimes(targetPath, origModTime, origModTime)
			},
		})
		if !errors.Is(err, ErrConflict) {
			t.Fatalf("expected ErrConflict on same-size content edit preserving mtime, got %v", err)
		}
		if got, _ := os.ReadFile(targetPath); !bytes.Equal(got, externalEdit) {
			t.Fatalf("external edit was not preserved: got %q want %q", got, externalEdit)
		}
		if gotSDDL := readDACLSDDL(t, targetPath); gotSDDL != wantSDDL {
			t.Fatalf("DACL changed: got %s want %s", gotSDDL, wantSDDL)
		}
		assertNoTempFiles(t, rootDir)
	})

	t.Run("rejects competing writer open before start", func(t *testing.T) {
		rootDir := t.TempDir()
		targetPath := filepath.Join(rootDir, "CORE.md")
		initial := []byte("- [ ] busy\n")
		if err := os.WriteFile(targetPath, initial, 0o600); err != nil {
			t.Fatal(err)
		}
		wantSDDL := applyCustomProtectedDACL(t, targetPath)

		writerHandle := openCompetingWriter(t, targetPath)
		defer closeHandle(writerHandle)

		root, err := pathguard.ParsePath(rootDir)
		if err != nil {
			t.Fatal(err)
		}
		_, err = Replace(ctx, ReplaceRequest{
			Root:             root,
			RelPath:          "CORE.md",
			ExpectedRevision: sha256Hex(initial),
			MarkerOffset:     3,
			Done:             true,
		})
		if !errors.Is(err, ErrCompetingWriter) {
			t.Fatalf("expected ErrCompetingWriter, got %v", err)
		}
		if got, _ := os.ReadFile(targetPath); !bytes.Equal(got, initial) {
			t.Fatalf("file altered while competing writer held lock")
		}
		if gotSDDL := readDACLSDDL(t, targetPath); gotSDDL != wantSDDL {
			t.Fatalf("DACL changed: got %s want %s", gotSDDL, wantSDDL)
		}
		assertNoTempFiles(t, rootDir)
	})

	t.Run("rejects competing writer opened before replace", func(t *testing.T) {
		rootDir := t.TempDir()
		targetPath := filepath.Join(rootDir, "CORE.md")
		initial := []byte("- [ ] race\n")
		if err := os.WriteFile(targetPath, initial, 0o600); err != nil {
			t.Fatal(err)
		}
		wantSDDL := applyCustomProtectedDACL(t, targetPath)

		var writerHandle windows.Handle
		defer func() {
			if writerHandle != 0 {
				closeHandle(writerHandle)
			}
		}()

		root, err := pathguard.ParsePath(rootDir)
		if err != nil {
			t.Fatal(err)
		}
		_, err = ReplaceWithOptions(ctx, ReplaceRequest{
			Root:             root,
			RelPath:          "CORE.md",
			ExpectedRevision: sha256Hex(initial),
			MarkerOffset:     3,
			Done:             true,
		}, Options{
			BeforeReplace: func() error {
				writerHandle = openCompetingWriter(t, targetPath)
				return nil
			},
		})
		if !errors.Is(err, ErrCompetingWriter) {
			t.Fatalf("expected ErrCompetingWriter before replace, got %v", err)
		}
		closeHandle(writerHandle)
		writerHandle = 0

		if got, _ := os.ReadFile(targetPath); !bytes.Equal(got, initial) {
			t.Fatalf("file altered during competing write")
		}
		if gotSDDL := readDACLSDDL(t, targetPath); gotSDDL != wantSDDL {
			t.Fatalf("DACL changed: got %s want %s", gotSDDL, wantSDDL)
		}
		assertNoTempFiles(t, rootDir)
	})

	t.Run("rejects multiple hard links", func(t *testing.T) {
		rootDir := t.TempDir()
		targetPath := filepath.Join(rootDir, "CORE.md")
		linkPath := filepath.Join(rootDir, "CORE_link.md")
		initial := []byte("- [ ] linked\n")
		if err := os.WriteFile(targetPath, initial, 0o600); err != nil {
			t.Fatal(err)
		}
		wantSDDL := applyCustomProtectedDACL(t, targetPath)
		if err := os.Link(targetPath, linkPath); err != nil {
			t.Fatal(err)
		}

		root, err := pathguard.ParsePath(rootDir)
		if err != nil {
			t.Fatal(err)
		}
		_, err = Replace(ctx, ReplaceRequest{
			Root:             root,
			RelPath:          "CORE.md",
			ExpectedRevision: sha256Hex(initial),
			MarkerOffset:     3,
			Done:             true,
		})
		if !errors.Is(err, ErrMultipleLinks) {
			t.Fatalf("expected ErrMultipleLinks, got %v", err)
		}
		if got, _ := os.ReadFile(targetPath); !bytes.Equal(got, initial) {
			t.Fatalf("linked file was modified")
		}
		if gotSDDL := readDACLSDDL(t, targetPath); gotSDDL != wantSDDL {
			t.Fatalf("DACL changed: got %s want %s", gotSDDL, wantSDDL)
		}
		assertNoTempFiles(t, rootDir)
	})

	t.Run("rejects stale revision and non-task checkbox offset", func(t *testing.T) {
		rootDir := t.TempDir()
		targetPath := filepath.Join(rootDir, "CORE.md")
		initial := []byte("- [x] real\n\n```md\n- [ ] code\n```\n")
		if err := os.WriteFile(targetPath, initial, 0o600); err != nil {
			t.Fatal(err)
		}
		wantSDDL := applyCustomProtectedDACL(t, targetPath)
		root, err := pathguard.ParsePath(rootDir)
		if err != nil {
			t.Fatal(err)
		}

		realOffset := int64(bytes.Index(initial, []byte("[x]")) + 1)
		staleRev := strings.Repeat("0", sha256HexLen)
		_, err = Replace(ctx, ReplaceRequest{
			Root:             root,
			RelPath:          "CORE.md",
			ExpectedRevision: staleRev,
			MarkerOffset:     realOffset,
			Done:             true,
		})
		if !errors.Is(err, ErrConflict) {
			t.Fatalf("expected ErrConflict for stale revision, got %v", err)
		}

		codeOffset := int64(bytes.LastIndex(initial, []byte("[ ]")) + 1)
		_, err = Replace(ctx, ReplaceRequest{
			Root:             root,
			RelPath:          "CORE.md",
			ExpectedRevision: sha256Hex(initial),
			MarkerOffset:     codeOffset,
			Done:             true,
		})
		if !errors.Is(err, ErrConflict) {
			t.Fatalf("expected ErrConflict for code block checkbox, got %v", err)
		}

		if got, _ := os.ReadFile(targetPath); !bytes.Equal(got, initial) {
			t.Fatalf("file altered on conflict")
		}
		if gotSDDL := readDACLSDDL(t, targetPath); gotSDDL != wantSDDL {
			t.Fatalf("DACL changed on conflict: got %s want %s", gotSDDL, wantSDDL)
		}
		assertNoTempFiles(t, rootDir)
	})
}

func sha256Hex(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func assertSingleByteDiff(t *testing.T, before, after []byte, offset int64, wantByte byte) {
	t.Helper()
	if len(before) != len(after) {
		t.Fatalf("length changed: before=%d after=%d", len(before), len(after))
	}
	diffs := 0
	for i := range before {
		if before[i] != after[i] {
			diffs++
			if int64(i) != offset {
				t.Fatalf("unexpected diff at offset %d (expected only %d)", i, offset)
			}
			if after[i] != wantByte {
				t.Fatalf("byte at %d = %q, want %q", offset, after[i], wantByte)
			}
		}
	}
	if diffs != 1 {
		t.Fatalf("expected exactly 1 byte diff, got %d", diffs)
	}
}

func assertNoTempFiles(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".tenkyu-replace-") {
			t.Fatalf("leftover temp file found: %s", filepath.Join(dir, entry.Name()))
		}
	}
}

func applyCustomProtectedDACL(t *testing.T, path string) string {
	t.Helper()
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	sddl := "D:P(A;;FA;;;" + user.User.Sid.String() + ")(A;;FR;;;AU)"
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	secInfo := windows.SECURITY_INFORMATION(windows.DACL_SECURITY_INFORMATION | windows.PROTECTED_DACL_SECURITY_INFORMATION)
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, secInfo, nil, nil, dacl, nil); err != nil {
		t.Fatal(err)
	}
	return readDACLSDDL(t, path)
}

func readDACLSDDL(t *testing.T, path string) string {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	return sd.String()
}

func openCompetingWriter(t *testing.T, path string) windows.Handle {
	t.Helper()
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	share := uint32(windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE)
	h, err := windows.CreateFile(ptr, windows.GENERIC_WRITE, share, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func createJunction(t *testing.T, linkPath, targetPath string) {
	t.Helper()
	cmd := exec.Command("cmd", "/c", "mklink", "/J", linkPath, targetPath)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("mklink /J failed: %v (%s)", err, string(out))
	}
}
