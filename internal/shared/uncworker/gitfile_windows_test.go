//go:build windows

package uncworker

import (
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadGitFileOnlyReadsBoundedRegularGitFile(t *testing.T) {
	base := t.TempDir()
	rootDir := filepath.Join(base, "root")
	outsideDir := filepath.Join(base, "outside")
	for _, dir := range []string{
		filepath.Join(rootDir, "repo", "main"),
		filepath.Join(rootDir, "repo", "dirgit", ".git"),
		filepath.Join(rootDir, "repo", "big"),
		outsideDir,
	} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	const gitdir = "gitdir: ../.bare/worktrees/main\n"
	mustWriteFile(t, filepath.Join(rootDir, "repo", "main", ".git"), gitdir)
	mustWriteFile(t, filepath.Join(rootDir, "repo", "big", ".git"), strings.Repeat("x", MaxGitFileBytes+1))
	mustWriteFile(t, filepath.Join(outsideDir, ".git"), "gitdir: /outside\n")
	makeTestJunction(t, filepath.Join(rootDir, "repo", "escape"), outsideDir)

	client := startTestWorkerClient(t, rootDir, NewFSHandler())
	defer func() { _ = client.Close() }()
	ctx := context.Background()

	res, err := client.ReadGitFile(ctx, "repo/main")
	if err != nil {
		t.Fatalf("ReadGitFile: %v", err)
	}
	data, err := base64.StdEncoding.DecodeString(res.ContentBase64)
	if err != nil || string(data) != gitdir || res.Truncated {
		t.Fatalf("ReadGitFile = %q truncated=%v err=%v", data, res.Truncated, err)
	}

	big, err := client.ReadGitFile(ctx, "repo/big")
	if err != nil || !big.Truncated || big.ContentBase64 != "" {
		t.Fatalf("oversized .git = %+v, %v; want truncated without content", big, err)
	}
	if _, err := client.ReadGitFile(ctx, "repo/dirgit"); err == nil {
		t.Fatal("directory .git must be rejected")
	}
	if _, err := client.ReadGitFile(ctx, "repo/escape"); err == nil {
		t.Fatal("junction escape must be rejected")
	}
	if _, err := client.ReadGitFile(ctx, "repo/.git"); err == nil {
		t.Fatal("excluded segment in the directory must be rejected")
	}
	if _, err := client.ReadGitFile(ctx, ""); err == nil {
		t.Fatal("root directory must be rejected")
	}
	if _, err := client.Read(ctx, "repo/main/.git", MaxGitFileBytes); err == nil {
		t.Fatal("plain Read must keep rejecting .git")
	}
}
