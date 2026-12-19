package main

import (
	"crypto/sha256"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCompareTrees(t *testing.T) {
	tests := []struct {
		name      string
		saved     map[string]string
		generated map[string]string
		want      []string
	}{
		{
			name:      "identical",
			saved:     map[string]string{"index.ts": "export {}"},
			generated: map[string]string{"index.ts": "export {}"},
		},
		{
			name:      "content mismatch",
			saved:     map[string]string{"index.ts": "old"},
			generated: map[string]string{"index.ts": "new"},
			want:      []string{"content differs: index.ts"},
		},
		{
			name:      "generated file missing from saved",
			saved:     map[string]string{},
			generated: map[string]string{"tenkyu/internal/presentation/appservice.ts": "export {}"},
			want:      []string{"missing in saved: tenkyu/internal/presentation/appservice.ts"},
		},
		{
			name:      "extra saved file",
			saved:     map[string]string{"stale.ts": "export {}"},
			generated: map[string]string{},
			want:      []string{"missing in generated: stale.ts"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			saved := t.TempDir()
			generated := t.TempDir()
			writeFiles(t, saved, tt.saved)
			writeFiles(t, generated, tt.generated)
			before := hashTree(t, saved)
			differences, err := compareTrees(saved, generated)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Join(differences, "\n") != strings.Join(tt.want, "\n") {
				t.Fatalf("differences = %q, want %q", differences, tt.want)
			}
			if after := hashTree(t, saved); after != before {
				t.Fatalf("saved tree changed:\nbefore %s\nafter  %s", before, after)
			}
		})
	}
}

func writeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func hashTree(t *testing.T, root string) string {
	t.Helper()
	hash := sha256.New()
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintf(hash, "%s\x00%s\x00", filepath.ToSlash(relative), content)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%x", hash.Sum(nil))
}
