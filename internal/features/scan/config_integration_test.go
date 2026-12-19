//go:build windows

package scan

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCFG02FirstRunAndReload(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "config.jsonc")

	config, created, err := LoadOrInit(path)
	if err != nil {
		t.Fatalf("first LoadOrInit: %v", err)
	}
	if !created {
		t.Fatal("first LoadOrInit must create the config")
	}
	if config.Version != ConfigVersion || len(config.Roots) != 0 {
		t.Fatalf("unexpected initial config: %+v", config)
	}
	initial, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(initial) != "{\"version\":1,\"roots\":[]}\n" {
		t.Fatalf("initial bytes = %q", initial)
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("temporary files left behind: %d entries", len(entries))
	}

	config, created, err = LoadOrInit(path)
	if err != nil {
		t.Fatalf("second LoadOrInit: %v", err)
	}
	if created {
		t.Fatal("existing config must not be recreated")
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(initial) {
		t.Fatalf("existing config changed: %q", after)
	}

	root := filepath.Join(dir, "projects")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, configJSON(t, []string{root}), 0o600); err != nil {
		t.Fatal(err)
	}
	config, created, err = LoadOrInit(path)
	if err != nil {
		t.Fatalf("reload after registration: %v", err)
	}
	if created {
		t.Fatal("registered config must not be recreated")
	}
	if len(config.Roots) != 1 {
		t.Fatalf("roots = %d, want 1", len(config.Roots))
	}
	registered := config.Roots[0]
	if registered.Path != filepath.Clean(root) {
		t.Fatalf("path = %q, want %q", registered.Path, filepath.Clean(root))
	}
	if registered.Environment != EnvironmentWindows {
		t.Fatalf("environment = %q, want %q", registered.Environment, EnvironmentWindows)
	}
	if registered.Key == "" {
		t.Fatal("registered root must carry a comparison key")
	}
	if service := NewService(config, nil); !service.ScanAllowed() {
		t.Fatal("registered config must allow scanning")
	}
}

func TestCFG02InvalidConfigStopsWithoutOverwrite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.jsonc")
	original := []byte("{\"version\":2,\"roots\":[]}\n")
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}

	config, created, err := LoadOrInit(path)
	if created {
		t.Fatal("invalid config must not be replaced")
	}
	requireConfigErrorKind(t, err, ConfigErrorVersion)
	if service := NewService(config, err); service.ScanAllowed() {
		t.Fatal("invalid config must stop scanning")
	}
	after, readErr := os.ReadFile(path)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if string(after) != string(original) {
		t.Fatalf("invalid config was modified: %q", after)
	}
}

func TestCFG02SaveInitialKeepsExistingFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.jsonc")
	original := []byte("{\"version\":1,\"roots\":[\"D:\\\\work\"]}\n")
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SaveInitial(path); err != nil {
		t.Fatalf("SaveInitial: %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(original) {
		t.Fatalf("existing config was replaced: %q", after)
	}
}
