package main

import (
	"bytes"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

const wailsVersion = "v3.0.0"

func main() {
	saved := flag.String("saved", filepath.Join("frontend", "bindings"), "committed bindings directory to compare")
	flag.Parse()
	if err := run(*saved); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(saved string) error {
	generated, err := os.MkdirTemp("", "tenkyu-bindings-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(generated) }()
	if err := generate(generated); err != nil {
		return fmt.Errorf("generate bindings: %w", err)
	}
	differences, err := compareTrees(saved, generated)
	if err != nil {
		return err
	}
	if len(differences) > 0 {
		return fmt.Errorf("bindings mismatch:\n%s", strings.Join(differences, "\n"))
	}
	fmt.Println("bindings match")
	return nil
}

func generate(output string) error {
	cmd := exec.Command("go", "run", "github.com/wailsapp/wails/v3/cmd/wails3@"+wailsVersion,
		"generate", "bindings", "-ts", "-clean", "-d", output,
		"-f", "-tags=bindings -mod=readonly", "./cmd/tenkyu")
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func compareTrees(saved, generated string) ([]string, error) {
	savedFiles, err := snapshot(saved)
	if err != nil {
		return nil, err
	}
	generatedFiles, err := snapshot(generated)
	if err != nil {
		return nil, err
	}
	var differences []string
	for _, name := range union(savedFiles, generatedFiles) {
		savedPath, inSaved := savedFiles[name]
		generatedPath, inGenerated := generatedFiles[name]
		switch {
		case !inGenerated:
			differences = append(differences, "missing in generated: "+name)
		case !inSaved:
			differences = append(differences, "missing in saved: "+name)
		default:
			savedBytes, err := os.ReadFile(savedPath)
			if err != nil {
				return nil, err
			}
			generatedBytes, err := os.ReadFile(generatedPath)
			if err != nil {
				return nil, err
			}
			if !bytes.Equal(savedBytes, generatedBytes) {
				differences = append(differences, "content differs: "+name)
			}
		}
	}
	return differences, nil
}

func snapshot(root string) (map[string]string, error) {
	files := make(map[string]string)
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
		files[filepath.ToSlash(relative)] = path
		return nil
	})
	if err != nil {
		return nil, err
	}
	return files, nil
}

func union(left, right map[string]string) []string {
	seen := make(map[string]struct{}, len(left)+len(right))
	for name := range left {
		seen[name] = struct{}{}
	}
	for name := range right {
		seen[name] = struct{}{}
	}
	names := make([]string, 0, len(seen))
	for name := range seen {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
