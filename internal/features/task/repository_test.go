//go:build windows

package task

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"tenkyu/internal/features/scan"
	"tenkyu/internal/shared/safereplace"
)

func TestLocalReplacer_WithExtractAndDocumentLocker(t *testing.T) {
	ctx := context.Background()
	rootDir := t.TempDir()
	docPath := filepath.Join(rootDir, "CORE.md")
	initial := []byte("# Plan\r\n\r\n- [ ] first\r\n- [x] second\r\n")
	if err := os.WriteFile(docPath, initial, 0o600); err != nil {
		t.Fatal(err)
	}

	extracted := scan.ExtractMarkdown(initial)
	if len(extracted.Tasks) != 2 {
		t.Fatalf("expected 2 extracted tasks, got %d", len(extracted.Tasks))
	}
	firstTask := extracted.Tasks[0]

	locker := scan.NewDocumentLocker()
	replacer := NewLocalReplacer(locker, safereplace.Options{})
	out, err := replacer.ReplaceLocal(ctx, ReplaceInput{
		ProjectID:        "proj-1",
		RootPath:         rootDir,
		Environment:      scan.EnvironmentWindows,
		RelativePath:     "CORE.md",
		ExpectedRevision: extracted.Revision,
		MarkerOffset:     firstTask.MarkerOffset,
		Done:             true,
	})
	if err != nil {
		t.Fatalf("ReplaceLocal failed: %v", err)
	}
	if !out.Changed {
		t.Fatalf("expected Changed=true")
	}

	updatedBytes, err := os.ReadFile(docPath)
	if err != nil {
		t.Fatal(err)
	}
	reExtracted := scan.ExtractMarkdown(updatedBytes)
	if reExtracted.Revision != out.Revision {
		t.Fatalf("revision mismatch: got %s want %s", out.Revision, reExtracted.Revision)
	}
	if !reExtracted.Tasks[0].Done || !reExtracted.Tasks[1].Done {
		t.Fatalf("expected both tasks done, got %+v", reExtracted.Tasks)
	}
	if !bytes.Contains(updatedBytes, []byte("\r\n")) {
		t.Fatalf("CRLF lost during ReplaceLocal")
	}
}

func TestLocalReplacer_SerializesPerDocument(t *testing.T) {
	ctx := context.Background()
	rootDir := t.TempDir()
	docPath := filepath.Join(rootDir, "CORE.md")
	initial := []byte("- [ ] concurrent\n")
	if err := os.WriteFile(docPath, initial, 0o600); err != nil {
		t.Fatal(err)
	}
	extracted := scan.ExtractMarkdown(initial)
	locker := scan.NewDocumentLocker()

	enteredFirst := make(chan struct{})
	releaseFirst := make(chan struct{})
	replacer1 := NewLocalReplacer(locker, safereplace.Options{
		BeforeTargetOpen: func() error {
			close(enteredFirst)
			<-releaseFirst
			return nil
		},
	})
	replacer2 := NewLocalReplacer(locker, safereplace.Options{})

	done1 := make(chan error, 1)
	go func() {
		_, err := replacer1.ReplaceLocal(ctx, ReplaceInput{
			ProjectID:        "proj-1",
			RootPath:         rootDir,
			Environment:      scan.EnvironmentWindows,
			RelativePath:     "CORE.md",
			ExpectedRevision: extracted.Revision,
			MarkerOffset:     extracted.Tasks[0].MarkerOffset,
			Done:             true,
		})
		done1 <- err
	}()

	<-enteredFirst

	done2 := make(chan error, 1)
	go func() {
		_, err := replacer2.ReplaceLocal(ctx, ReplaceInput{
			ProjectID:        "proj-1",
			RootPath:         rootDir,
			Environment:      scan.EnvironmentWindows,
			RelativePath:     "CORE.md",
			ExpectedRevision: extracted.Revision,
			MarkerOffset:     extracted.Tasks[0].MarkerOffset,
			Done:             true,
		})
		done2 <- err
	}()

	select {
	case err := <-done2:
		t.Fatalf("second ReplaceLocal bypassed DocumentLocker: err=%v", err)
	default:
	}

	close(releaseFirst)
	if err := <-done1; err != nil {
		t.Fatalf("first ReplaceLocal failed: %v", err)
	}
	if err := <-done2; !errors.Is(err, safereplace.ErrConflict) {
		t.Fatalf("second ReplaceLocal expected ErrConflict after serialization, got %v", err)
	}
}

func TestLocalReplacer_RejectsNonWindowsRoot(t *testing.T) {
	locker := scan.NewDocumentLocker()
	replacer := NewLocalReplacer(locker, safereplace.Options{})
	_, err := replacer.ReplaceLocal(context.Background(), ReplaceInput{
		ProjectID:        "proj-wsl",
		RootPath:         `\\wsl.localhost\Ubuntu\home\dev\proj`,
		Environment:      scan.EnvironmentWSL2,
		RelativePath:     "CORE.md",
		ExpectedRevision: "0000000000000000000000000000000000000000000000000000000000000000",
		MarkerOffset:     3,
		Done:             true,
	})
	if !errors.Is(err, ErrInvalidReplaceInput) {
		t.Fatalf("expected ErrInvalidReplaceInput for WSL2 env, got %v", err)
	}

	_, err = replacer.ReplaceLocal(context.Background(), ReplaceInput{
		ProjectID:        "proj-wsl",
		RootPath:         `\\wsl.localhost\Ubuntu\home\dev\proj`,
		RelativePath:     "CORE.md",
		ExpectedRevision: "0000000000000000000000000000000000000000000000000000000000000000",
		MarkerOffset:     3,
		Done:             true,
	})
	if !errors.Is(err, safereplace.ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported for WSL2 root path, got %v", err)
	}
}
