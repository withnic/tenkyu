package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// GitRunner runs a git subcommand in dir with extra environment entries.
type GitRunner interface {
	Run(dir string, env []string, args ...string) error
}

// GenerateResult summarizes a generated dataset.
type GenerateResult struct {
	Projects  int
	Documents int
	Commits   int
}

// MutateResult summarizes one M-SCAN round applied to the dataset.
type MutateResult struct {
	Path        string
	SizeBefore  int
	SizeAfter   int
	CommitAdded bool
}

// Generate writes the dataset under an empty or missing root and creates one commit per project.
func Generate(root string, seed uint64, git GitRunner) (GenerateResult, error) {
	if err := requireEmptyDir(root); err != nil {
		return GenerateResult{}, err
	}
	var res GenerateResult
	for _, proj := range BuildDataset(seed) {
		projDir := filepath.Join(root, proj.Dir)
		for _, f := range proj.Files {
			if err := writeFixtureFile(filepath.Join(projDir, filepath.FromSlash(f.Path)), f.Data); err != nil {
				return res, err
			}
			if f.Path != reifuMetadataFile {
				res.Documents++
			}
		}
		res.Projects++
		if err := commitAll(git, projDir, "tenkyu acceptance fixture "+proj.Name, FixtureTime, true); err != nil {
			return res, fmt.Errorf("%s: %w", proj.Dir, err)
		}
		res.Commits++
	}
	return res, nil
}

// Mutate changes the size of the measured document; with commit it adds one commit to that project only.
func Mutate(root string, round int, commit bool, git GitRunner) (MutateResult, error) {
	if round < 1 {
		return MutateResult{}, fmt.Errorf("round must be >= 1: %d", round)
	}
	projDir := filepath.Join(root, MutateProjectDir)
	target := filepath.Join(projDir, filepath.FromSlash(MutateDocument))
	current, err := os.ReadFile(target)
	if err != nil {
		return MutateResult{}, err
	}
	next := MutatedDocument(current, round)
	if err := os.WriteFile(target, next, 0o644); err != nil {
		return MutateResult{}, err
	}
	res := MutateResult{
		Path:       filepath.ToSlash(filepath.Join(MutateProjectDir, MutateDocument)),
		SizeBefore: len(current),
		SizeAfter:  len(next),
	}
	if commit {
		when := FixtureTime.Add(time.Duration(round) * time.Hour)
		if err := commitAll(git, projDir, fmt.Sprintf("acceptance mutate round %d", round), when, false); err != nil {
			return res, err
		}
		res.CommitAdded = true
	}
	return res, nil
}

func requireEmptyDir(root string) error {
	entries, err := os.ReadDir(root)
	if errors.Is(err, fs.ErrNotExist) {
		return os.MkdirAll(root, 0o755)
	}
	if err != nil {
		return err
	}
	if len(entries) > 0 {
		return fmt.Errorf("output root is not empty: %s", root)
	}
	return nil
}

func writeFixtureFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return err
	}
	return os.Chtimes(path, FixtureTime, FixtureTime)
}

func commitAll(git GitRunner, dir, message string, when time.Time, initRepo bool) error {
	stamp := when.UTC().Format(time.RFC3339)
	env := []string{
		"GIT_AUTHOR_DATE=" + stamp,
		"GIT_COMMITTER_DATE=" + stamp,
	}
	if initRepo {
		if err := git.Run(dir, env, "init", "-q", "-b", "main"); err != nil {
			return err
		}
	}
	if err := git.Run(dir, env, "add", "-A"); err != nil {
		return err
	}
	return git.Run(dir, env, "commit", "-q", "--no-verify", "-m", message)
}
