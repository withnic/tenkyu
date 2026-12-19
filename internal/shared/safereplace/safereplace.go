// Package safereplace performs boundary-verified single-byte task updates.
package safereplace

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	extast "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/text"

	"tenkyu/internal/shared/pathguard"
)

const (
	// MaxDocumentBytes caps the maximum target document size at 1 MiB.
	MaxDocumentBytes   int64 = 1 * 1024 * 1024
	sha256HexLen             = 64
	checkboxTailOffset       = 2
)

var (
	ErrInvalidInput    = errors.New("invalid replace input")
	ErrBoundary        = errors.New("path boundary verification failed")
	ErrNotFound        = errors.New("target file not found")
	ErrPermission      = errors.New("permission denied")
	ErrMultipleLinks   = errors.New("target file has multiple hard links")
	ErrCompetingWriter = errors.New("competing writer holds target file")
	ErrConflict        = errors.New("document revision or task marker conflict")
	ErrTooLarge        = errors.New("document exceeds size limit")
	ErrReplaceFailed   = errors.New("atomic replace failed")
	ErrUnsupported     = errors.New("safe replace is unsupported on this OS")
)

var excludedBranches = map[string]struct{}{
	".git":         {},
	"node_modules": {},
	"target":       {},
	"dist":         {},
	"build":        {},
	"vendor":       {},
	"third_party":  {},
	"gopath":       {},
	"GOPATH":       {},
	".venv":        {},
	"__pycache__":  {},
}

// ReplaceFileFunc abstracts the final atomic replace operation for testing.
type ReplaceFileFunc func(targetPath, tempPath string) error

// Options configures bounds and test hooks for ReplaceWithOptions.
type Options struct {
	MaxBytes         int64
	ReplaceFile      ReplaceFileFunc
	BeforeTargetOpen func() error
	BeforeReplace    func() error
}

// ReplaceRequest identifies the target file, expected state, and desired check bit.
type ReplaceRequest struct {
	Root             pathguard.Path
	RelPath          string
	ExpectedRevision string
	MarkerOffset     int64
	Done             bool
}

// ReplaceResult reports the verified file state after replacement.
type ReplaceResult struct {
	Revision string
	MtimeNS  int64
	Size     int64
	Changed  bool
	// Content holds the verified document bytes after the update (unchanged bytes when Changed is false).
	Content []byte
}

// Replace validates boundaries and atomically updates a single checkbox byte.
func Replace(ctx context.Context, req ReplaceRequest) (ReplaceResult, error) {
	return ReplaceWithOptions(ctx, req, Options{})
}

// ReplaceWithOptions performs Replace with optional bounds and test hooks.
func ReplaceWithOptions(ctx context.Context, req ReplaceRequest, opts Options) (ReplaceResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return ReplaceResult{}, err
	}
	parsedRoot, components, expectedRev, err := validateRequest(req)
	if err != nil {
		return ReplaceResult{}, err
	}
	return replaceOS(ctx, parsedRoot, components, expectedRev, req.MarkerOffset, req.Done, opts)
}

func validateRequest(req ReplaceRequest) (pathguard.Path, []string, string, error) {
	parsedRoot, err := pathguard.ParsePath(req.Root.Path)
	if err != nil {
		return pathguard.Path{}, nil, "", fmt.Errorf("%w: %v", ErrBoundary, err)
	}
	if req.Root.Environment != "" && parsedRoot.Environment != req.Root.Environment {
		return pathguard.Path{}, nil, "", fmt.Errorf("%w: environment mismatch", ErrBoundary)
	}
	rev, ok := normalizeSHA256Hex(req.ExpectedRevision)
	if !ok {
		return pathguard.Path{}, nil, "", fmt.Errorf("%w: invalid revision", ErrInvalidInput)
	}
	if req.MarkerOffset < 0 {
		return pathguard.Path{}, nil, "", fmt.Errorf("%w: negative marker offset", ErrInvalidInput)
	}
	components, err := validateRelPath(req.RelPath, parsedRoot.Environment)
	if err != nil {
		return pathguard.Path{}, nil, "", err
	}
	return parsedRoot, components, rev, nil
}

func normalizeSHA256Hex(raw string) (string, bool) {
	if len(raw) != sha256HexLen {
		return "", false
	}
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F') {
			continue
		}
		return "", false
	}
	return strings.ToLower(raw), true
}

func validateRelPath(rel string, env pathguard.Environment) ([]string, error) {
	if strings.TrimSpace(rel) == "" {
		return nil, fmt.Errorf("%w: empty relative path", ErrInvalidInput)
	}
	if strings.ContainsRune(rel, '\x00') {
		return nil, fmt.Errorf("%w: NUL byte", ErrBoundary)
	}
	normalized := strings.ReplaceAll(rel, "/", "\\")
	if strings.HasPrefix(normalized, `\`) || (len(normalized) >= 2 && normalized[1] == ':') {
		return nil, fmt.Errorf("%w: non-relative path %q", ErrBoundary, rel)
	}
	raw := strings.Split(normalized, `\`)
	components := make([]string, 0, len(raw))
	for _, component := range raw {
		if component == "" || component == "." {
			continue
		}
		if component == ".." {
			return nil, fmt.Errorf("%w: parent reference %q", ErrBoundary, rel)
		}
		if strings.HasSuffix(component, " ") || strings.HasSuffix(component, ".") {
			return nil, fmt.Errorf("%w: trailing dot or space in %q", ErrBoundary, component)
		}
		if strings.Contains(component, ":") {
			return nil, fmt.Errorf("%w: alternate data stream in %q", ErrBoundary, component)
		}
		if isReservedDeviceName(component) {
			return nil, fmt.Errorf("%w: reserved device name %q", ErrBoundary, component)
		}
		if isExcludedSegment(component, env) {
			return nil, fmt.Errorf("%w: excluded branch %q", ErrBoundary, component)
		}
		components = append(components, component)
	}
	if len(components) == 0 {
		return nil, fmt.Errorf("%w: empty target path", ErrInvalidInput)
	}
	return components, nil
}

func isExcludedSegment(name string, env pathguard.Environment) bool {
	key := name
	if env != pathguard.EnvironmentWSL2 {
		key = strings.ToLower(name)
	}
	_, excluded := excludedBranches[key]
	return excluded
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

func prepareSingleBytePatch(raw []byte, expectedRev string, markerOffset int64, desiredDone bool) ([]byte, string, bool, error) {
	sum := sha256.Sum256(raw)
	actualRev := hex.EncodeToString(sum[:])
	if actualRev != expectedRev {
		return nil, "", false, fmt.Errorf("%w: revision mismatch", ErrConflict)
	}

	md := goldmark.New(goldmark.WithExtensions(extension.TaskList))
	doc := md.Parser().Parse(text.NewReader(raw))

	var matched *extast.TaskCheckBox
	_ = ast.Walk(doc, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		cb, ok := node.(*extast.TaskCheckBox)
		if !ok {
			return ast.WalkContinue, nil
		}
		parent := cb.Parent()
		if parent == nil {
			return ast.WalkContinue, nil
		}
		lines := parent.Lines()
		if lines == nil || lines.Len() == 0 {
			return ast.WalkContinue, nil
		}
		seg := lines.At(0)
		if seg.Start < 0 || seg.Start+checkboxTailOffset >= len(raw) {
			return ast.WalkContinue, nil
		}
		if raw[seg.Start] != '[' || raw[seg.Start+checkboxTailOffset] != ']' {
			return ast.WalkContinue, nil
		}
		marker := raw[seg.Start+1]
		if marker != ' ' && marker != 'x' && marker != 'X' {
			return ast.WalkContinue, nil
		}
		if int64(seg.Start+1) == markerOffset {
			matched = cb
			return ast.WalkStop, nil
		}
		return ast.WalkContinue, nil
	})

	if matched == nil {
		return nil, "", false, fmt.Errorf("%w: no task checkbox at offset %d", ErrConflict, markerOffset)
	}
	if matched.IsChecked == desiredDone {
		return nil, actualRev, false, nil
	}

	updated := make([]byte, len(raw))
	copy(updated, raw)
	if desiredDone {
		updated[markerOffset] = 'x'
	} else {
		updated[markerOffset] = ' '
	}
	newSum := sha256.Sum256(updated)
	return updated, hex.EncodeToString(newSum[:]), true, nil
}
