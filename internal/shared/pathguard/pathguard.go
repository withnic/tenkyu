// Package pathguard validates Windows and WSL root paths and confines
// filesystem access to a resolved root.
package pathguard

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Environment identifies the OS that hosts a path.
type Environment string

const (
	EnvironmentWindows Environment = "windows"
	EnvironmentWSL2    Environment = "wsl2"
)

var (
	ErrInvalidPath     = errors.New("invalid path")
	ErrNotAbsolute     = errors.New("path is not absolute")
	ErrGeneralUNC      = errors.New("only wsl.localhost UNC paths are allowed")
	ErrDevicePath      = errors.New("device paths are not allowed")
	ErrDeviceName      = errors.New("reserved device name")
	ErrParentReference = errors.New("parent references are not allowed")
	ErrAlternateStream = errors.New("alternate data streams are not allowed")
	ErrOutsideRoot     = errors.New("path is outside the root")
	ErrLink            = errors.New("links and junctions are not allowed")
	ErrRootUnavailable = errors.New("root is unavailable")
)

// Path is a validated absolute path. Key is the comparison form described in
// docs/design/02_data_modeling.md.
type Path struct {
	Path        string
	Environment Environment
	Key         string
}

// Root is an alias kept for callers that register roots.
type Root = Path

// ParsePath validates the lexical form of a Windows local or wsl.localhost
// UNC path. It does not touch the filesystem.
func ParsePath(raw string) (Path, error) {
	if raw == "" {
		return Path{}, fmt.Errorf("%w: empty", ErrInvalidPath)
	}
	if strings.ContainsRune(raw, '\x00') {
		return Path{}, fmt.Errorf("%w: NUL byte", ErrInvalidPath)
	}
	normalized := strings.ReplaceAll(raw, "/", "\\")
	for _, component := range strings.Split(normalized, "\\") {
		if component == ".." {
			return Path{}, fmt.Errorf("%w: %s", ErrParentReference, raw)
		}
	}
	if strings.HasPrefix(normalized, `\\`) {
		return parseUNC(normalized)
	}
	return parseLocal(normalized)
}

// ParseRoot is an alias for ParsePath.
func ParseRoot(raw string) (Root, error) {
	return ParsePath(raw)
}

func parseLocal(path string) (Path, error) {
	if len(path) < 3 || !isASCIILetter(path[0]) || path[1] != ':' || path[2] != '\\' {
		return Path{}, fmt.Errorf("%w: %s", ErrNotAbsolute, path)
	}
	rest := path[3:]
	if strings.Contains(rest, ":") {
		return Path{}, fmt.Errorf("%w: %s", ErrAlternateStream, path)
	}
	components := splitComponents(rest)
	if err := validateComponents(components); err != nil {
		return Path{}, err
	}
	cleaned := path[:2] + `\`
	if len(components) > 0 {
		cleaned += strings.Join(components, `\`)
	}
	return Path{
		Path:        cleaned,
		Environment: EnvironmentWindows,
		Key:         strings.ToLower(cleaned),
	}, nil
}

func parseUNC(path string) (Path, error) {
	if len(path) >= 3 && (path[2] == '.' || path[2] == '?') {
		return Path{}, fmt.Errorf("%w: %s", ErrDevicePath, path)
	}
	parts := splitComponents(path[2:])
	if len(parts) < 2 {
		return Path{}, fmt.Errorf("%w: %s", ErrGeneralUNC, path)
	}
	server, distro := parts[0], parts[1]
	if !strings.EqualFold(server, "wsl.localhost") {
		return Path{}, fmt.Errorf("%w: %s", ErrGeneralUNC, path)
	}
	if strings.Contains(path, ":") {
		return Path{}, fmt.Errorf("%w: %s", ErrAlternateStream, path)
	}
	rest := parts[2:]
	if err := validateComponents(append([]string{distro}, rest...)); err != nil {
		return Path{}, err
	}
	cleaned := `\\` + server + `\` + distro
	if len(rest) > 0 {
		cleaned += `\` + strings.Join(rest, `\`)
	}
	key := `wsl.localhost\` + strings.ToLower(distro)
	if len(rest) > 0 {
		key += `\` + strings.Join(rest, `\`)
	}
	return Path{
		Path:        cleaned,
		Environment: EnvironmentWSL2,
		Key:         key,
	}, nil
}

func splitComponents(path string) []string {
	raw := strings.Split(path, `\`)
	components := make([]string, 0, len(raw))
	for _, component := range raw {
		if component == "" || component == "." {
			continue
		}
		components = append(components, component)
	}
	return components
}

func validateComponents(components []string) error {
	for _, component := range components {
		if strings.HasSuffix(component, " ") || strings.HasSuffix(component, ".") {
			return fmt.Errorf("%w: trailing dot or space in %q", ErrInvalidPath, component)
		}
		if strings.Contains(component, ":") {
			return fmt.Errorf("%w: %s", ErrAlternateStream, component)
		}
		if isReservedDeviceName(component) {
			return fmt.Errorf("%w: %s", ErrDeviceName, component)
		}
	}
	return nil
}

func isReservedDeviceName(component string) bool {
	base := component
	if index := strings.IndexByte(base, '.'); index >= 0 {
		base = base[:index]
	}
	base = strings.TrimRight(base, " ")
	switch strings.ToUpper(base) {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
		return true
	}
	upper := strings.ToUpper(base)
	for _, prefix := range []string{"COM", "LPT"} {
		if suffix, ok := strings.CutPrefix(upper, prefix); ok {
			switch suffix {
			case "1", "2", "3", "4", "5", "6", "7", "8", "9", "¹", "²", "³":
				return true
			}
		}
	}
	return false
}

func isASCIILetter(value byte) bool {
	return (value >= 'a' && value <= 'z') || (value >= 'A' && value <= 'Z')
}

// Equal reports whether two paths identify the same root under the
// environment-specific comparison rules.
func (p Path) Equal(other Path) bool {
	return p.Environment == other.Environment && p.Key == other.Key
}

// Contains reports whether other is the same path or lies below p.
func (p Path) Contains(other Path) bool {
	if p.Environment != other.Environment {
		return false
	}
	return keyContains(p.Key, other.Key)
}

func keyContains(parent, child string) bool {
	if parent == child {
		return true
	}
	if !strings.HasPrefix(child, parent) {
		return false
	}
	if strings.HasSuffix(parent, `\`) {
		return true
	}
	return child[len(parent)] == '\\'
}

// ResolvedRoot is a root whose on-disk identity was resolved at scan start.
type ResolvedRoot struct {
	root Path
	path string
	key  string
	env  Environment
}

// Path returns the resolved absolute root path.
func (r ResolvedRoot) Path() string {
	return r.path
}

// Root returns the originally validated root.
func (r ResolvedRoot) Root() Path {
	return r.root
}

// ResolveRoot resolves links in the root itself and fixes the boundary for
// later accesses. A root that cannot be reached is reported as unavailable.
func ResolveRoot(root Path) (ResolvedRoot, error) {
	if root.Path == "" {
		return ResolvedRoot{}, fmt.Errorf("%w: empty", ErrRootUnavailable)
	}
	parsed, err := ParsePath(root.Path)
	if err != nil {
		return ResolvedRoot{}, fmt.Errorf("%w: %v", ErrRootUnavailable, err)
	}
	root = parsed
	resolved, err := filepath.EvalSymlinks(root.Path)
	if err != nil {
		return ResolvedRoot{}, fmt.Errorf("%w: %v", ErrRootUnavailable, err)
	}
	absolute, err := filepath.Abs(resolved)
	if err != nil {
		return ResolvedRoot{}, fmt.Errorf("%w: %v", ErrRootUnavailable, err)
	}
	info, err := os.Stat(absolute)
	if err != nil {
		return ResolvedRoot{}, fmt.Errorf("%w: %v", ErrRootUnavailable, err)
	}
	if !info.IsDir() {
		return ResolvedRoot{}, fmt.Errorf("%w: %s is not a directory", ErrRootUnavailable, root.Path)
	}
	parsed, err = ParsePath(absolute)
	if err != nil {
		return ResolvedRoot{}, fmt.Errorf("%w: %v", ErrRootUnavailable, err)
	}
	if parsed.Environment != root.Environment {
		return ResolvedRoot{}, fmt.Errorf("%w: environment changed", ErrRootUnavailable)
	}
	return ResolvedRoot{root: root, path: parsed.Path, key: parsed.Key, env: parsed.Environment}, nil
}

// Resolve joins a root-relative path to the resolved root and verifies that
// no existing component below the root is a link or junction.
func (r ResolvedRoot) Resolve(relative string) (string, error) {
	if strings.ContainsRune(relative, '\x00') {
		return "", fmt.Errorf("%w: NUL byte", ErrInvalidPath)
	}
	normalized := strings.ReplaceAll(relative, "/", "\\")
	if strings.HasPrefix(normalized, `\`) || (len(normalized) >= 2 && normalized[1] == ':') {
		return "", fmt.Errorf("%w: %s", ErrOutsideRoot, relative)
	}
	components := splitComponents(normalized)
	for _, component := range components {
		if component == ".." {
			return "", fmt.Errorf("%w: %s", ErrParentReference, relative)
		}
	}
	if err := validateComponents(components); err != nil {
		return "", err
	}
	candidate := r.path
	for _, component := range components {
		candidate = joinComponent(candidate, component)
	}
	return r.checkParsed(candidate)
}

// CheckPath verifies that an absolute candidate stays inside the resolved
// root and does not traverse a link or junction below it.
func (r ResolvedRoot) CheckPath(candidate string) (string, error) {
	parsed, err := ParsePath(candidate)
	if err != nil {
		return "", err
	}
	return r.checkParsed(parsed.Path)
}

func (r ResolvedRoot) checkParsed(candidate string) (string, error) {
	parsed, err := ParsePath(candidate)
	if err != nil {
		return "", err
	}
	if parsed.Environment != r.env || !keyContains(r.key, parsed.Key) {
		return "", fmt.Errorf("%w: %s", ErrOutsideRoot, candidate)
	}
	suffix := ""
	if parsed.Key != r.key {
		if r.env == EnvironmentWindows {
			relative, err := filepath.Rel(r.path, parsed.Path)
			if err != nil {
				return "", err
			}
			if relative == ".." || strings.HasPrefix(relative, `..\`) || filepath.IsAbs(relative) {
				return "", fmt.Errorf("%w: %s", ErrOutsideRoot, candidate)
			}
			suffix = relative
		} else {
			suffix = strings.TrimPrefix(parsed.Key[len(r.key):], `\`)
		}
	}
	if suffix == "" || suffix == "." {
		return parsed.Path, nil
	}
	current := r.path
	components := strings.Split(suffix, `\`)
	for index, component := range components {
		current = joinComponent(current, component)
		info, err := os.Lstat(current)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return parsed.Path, nil
			}
			return "", err
		}
		if IsLink(info) {
			return "", fmt.Errorf("%w: %s", ErrLink, current)
		}
		if index < len(components)-1 && !info.IsDir() {
			return "", fmt.Errorf("%w: %s is not a directory", ErrOutsideRoot, current)
		}
	}
	return parsed.Path, nil
}

// IsLink reports whether info represents a symbolic link or Windows reparse point.
func IsLink(info fs.FileInfo) bool {
	if info == nil {
		return false
	}
	return info.Mode()&os.ModeSymlink != 0 || hasReparsePoint(info)
}

func joinComponent(base, component string) string {
	if strings.HasSuffix(base, `\`) {
		return base + component
	}
	return base + `\` + component
}

// CheckPath resolves root and checks candidate in one call.
func CheckPath(root Path, candidate string) (string, error) {
	resolved, err := ResolveRoot(root)
	if err != nil {
		return "", err
	}
	return resolved.CheckPath(candidate)
}
