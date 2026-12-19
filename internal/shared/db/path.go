// Package db manages the local SQLite index database, schema migrations, and
// storage path boundaries.
package db

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"tenkyu/internal/shared/pathguard"
)

const (
	// DBPathEnv overrides the default per-user SQLite database path.
	DBPathEnv = "TENKYU_DB_PATH"

	dbDirName  = "tenkyu"
	dbFileName = "tenkyu.db"
	dbDirPerm  = 0o700
	driveRoot  = 3
)

var (
	ErrRemoteDBPath       = errors.New("database path must be on local Windows storage")
	ErrDBInRegisteredRoot = errors.New("database path must not be inside a registered root")
	ErrInvalidDBPath      = errors.New("invalid database path")
)

// DefaultPath returns the per-user local NTFS database path, honoring
// TENKYU_DB_PATH when set.
func DefaultPath() (string, error) {
	if path := os.Getenv(DBPathEnv); path != "" {
		return path, nil
	}
	baseDir := os.Getenv("LOCALAPPDATA")
	if baseDir == "" {
		var err error
		baseDir, err = os.UserCacheDir()
		if err != nil {
			return "", err
		}
	}
	return filepath.Join(baseDir, dbDirName, dbFileName), nil
}

// ValidatePath verifies that raw points to a local Windows file path outside
// all registered scan roots.
func ValidatePath(raw string, registeredRoots []pathguard.Path) (pathguard.Path, error) {
	parsed, err := pathguard.ParsePath(raw)
	if err != nil {
		return pathguard.Path{}, err
	}
	if parsed.Environment != pathguard.EnvironmentWindows {
		return pathguard.Path{}, fmt.Errorf("%w: %s", ErrRemoteDBPath, parsed.Path)
	}
	if len(parsed.Path) <= driveRoot || strings.HasSuffix(parsed.Path, `\`) {
		return pathguard.Path{}, fmt.Errorf("%w: %s", ErrInvalidDBPath, parsed.Path)
	}
	parsedRoots, err := parseRegisteredRoots(registeredRoots)
	if err != nil {
		return pathguard.Path{}, err
	}
	if err := ensureOutsideRoots(parsed, parsedRoots); err != nil {
		return pathguard.Path{}, err
	}
	if err := checkFilesystemPath(parsed, parsedRoots); err != nil {
		return pathguard.Path{}, err
	}
	return parsed, nil
}

func parseRegisteredRoots(roots []pathguard.Path) ([]pathguard.Path, error) {
	parsedRoots := make([]pathguard.Path, 0, len(roots))
	for _, root := range roots {
		parsed, err := pathguard.ParsePath(root.Path)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid registered root %q: %v", ErrInvalidDBPath, root.Path, err)
		}
		parsedRoots = append(parsedRoots, parsed)
	}
	return parsedRoots, nil
}

func ensureOutsideRoots(candidate pathguard.Path, roots []pathguard.Path) error {
	for _, root := range roots {
		if root.Environment != pathguard.EnvironmentWindows {
			continue
		}
		if root.Contains(candidate) {
			return fmt.Errorf("%w: %s is inside %s", ErrDBInRegisteredRoot, candidate.Path, root.Path)
		}
	}
	return nil
}

func checkFilesystemPath(parsed pathguard.Path, roots []pathguard.Path) error {
	info, err := os.Lstat(parsed.Path)
	if err == nil {
		if info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: %s", ErrInvalidDBPath, parsed.Path)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	resolved, hasAncestor, err := resolveWithExistingAncestor(parsed.Path)
	if err != nil {
		return err
	}
	if !hasAncestor {
		return nil
	}
	resolvedParsed, err := pathguard.ParsePath(resolved)
	if err != nil {
		return err
	}
	if resolvedParsed.Environment != pathguard.EnvironmentWindows {
		return fmt.Errorf("%w: %s", ErrRemoteDBPath, resolvedParsed.Path)
	}
	if err := ensureOutsideRoots(resolvedParsed, roots); err != nil {
		return err
	}
	for _, root := range roots {
		if root.Environment != pathguard.EnvironmentWindows {
			continue
		}
		resolvedRoot, err := pathguard.ResolveRoot(root)
		if err != nil {
			continue
		}
		rootParsed, err := pathguard.ParsePath(resolvedRoot.Path())
		if err != nil {
			return err
		}
		if rootParsed.Contains(resolvedParsed) {
			return fmt.Errorf("%w: %s is inside %s", ErrDBInRegisteredRoot, resolvedParsed.Path, root.Path)
		}
	}
	return nil
}

func resolveWithExistingAncestor(target string) (string, bool, error) {
	dir := filepath.Dir(target)
	var tail []string
	for {
		info, err := os.Lstat(dir)
		if err == nil {
			if !info.IsDir() {
				return "", false, fmt.Errorf("%w: %s is not a directory", ErrInvalidDBPath, dir)
			}
			resolvedDir, err := filepath.EvalSymlinks(dir)
			if err != nil {
				return "", false, err
			}
			parts := make([]string, 0, len(tail)+2)
			parts = append(parts, resolvedDir)
			for i := len(tail) - 1; i >= 0; i-- {
				parts = append(parts, tail[i])
			}
			parts = append(parts, filepath.Base(target))
			return filepath.Join(parts...), true, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", false, err
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", false, nil
		}
		tail = append(tail, filepath.Base(dir))
		dir = parent
	}
}
