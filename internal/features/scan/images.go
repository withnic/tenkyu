package scan

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// MaxImageBytes bounds one image read for GetImage (spec 005, ADR-014).
const MaxImageBytes = 5 * 1024 * 1024

// readmeFileName is the worktree-root README whose first image becomes the banner (spec 005).
const readmeFileName = "README.md"

const (
	hexLetterBase = 10
	nibbleBits    = 4
)

// minSchemeLen separates URL schemes from single-letter drive names such as `C:`.
const minSchemeLen = 2

// ImageRefKind classifies a Markdown image destination (spec 005).
type ImageRefKind int

const (
	// ImageRefLocal is an image inside the worktree that can be shown.
	ImageRefLocal ImageRefKind = iota
	// ImageRefExternal has a scheme (http, https, data, ...) and is hidden with its alt text.
	ImageRefExternal
	// ImageRefInvalid is not shown as an image; its alt text stays in the text.
	ImageRefInvalid
)

var imageExtensions = []string{".png", ".jpg", ".jpeg", ".gif", ".webp"}

// iconCandidates lists worktree-relative icon paths in priority order (spec 005).
var iconCandidates = []string{
	"src-tauri/icons/128x128.png",
	"src-tauri/icons/icon.png",
	"docs/assets/icon.png",
	"assets/icon.png",
	"icon.png",
}

// ResolveImageRef resolves dest written in the document at docRelPath to a worktree-relative path.
func ResolveImageRef(docRelPath, dest string) (string, ImageRefKind) {
	dest = strings.TrimSpace(dest)
	if dest == "" {
		return "", ImageRefInvalid
	}
	if strings.HasPrefix(dest, "//") || hasURLScheme(dest) {
		return "", ImageRefExternal
	}
	if strings.ContainsAny(dest, `#?\:`) {
		return "", ImageRefInvalid
	}
	decoded, ok := percentDecode(dest)
	if !ok || !utf8.ValidString(decoded) || strings.ContainsAny(decoded, `#?\:`) || strings.ContainsFunc(decoded, unicode.IsControl) {
		return "", ImageRefInvalid
	}
	var segments []string
	if !strings.HasPrefix(decoded, "/") {
		docDir := parentRelDir(normalizeRelPath(docRelPath))
		if docDir != "" {
			segments = strings.Split(docDir, "/")
		}
	}
	for _, seg := range strings.Split(decoded, "/") {
		switch seg {
		case "", ".":
			continue
		case "..":
			if len(segments) == 0 {
				return "", ImageRefInvalid
			}
			segments = segments[:len(segments)-1]
		default:
			segments = append(segments, seg)
		}
	}
	if len(segments) == 0 || !IsImageFileName(segments[len(segments)-1]) {
		return "", ImageRefInvalid
	}
	return strings.Join(segments, "/"), ImageRefLocal
}

// IsImageFileName reports whether name has a supported image extension, ignoring case.
func IsImageFileName(name string) bool {
	lower := strings.ToLower(name)
	for _, ext := range imageExtensions {
		if len(lower) > len(ext) && strings.HasSuffix(lower, ext) {
			return true
		}
	}
	return false
}

// ValidImageRelPath reports whether a stored image path is one ResolveImageRef could produce.
func ValidImageRelPath(relPath string) bool {
	resolved, kind := ResolveImageRef("", "/"+relPath)
	return kind == ImageRefLocal && resolved == relPath
}

// ResolveDocumentImages returns the local image paths of a document in order (spec 005).
func ResolveDocumentImages(docRelPath string, dests []string) []string {
	var out []string
	for _, dest := range dests {
		if rel, kind := ResolveImageRef(docRelPath, dest); kind == ImageRefLocal {
			out = append(out, rel)
		}
	}
	return out
}

// SelectIcon picks the first icon candidate found in the worktree's enumerated image files.
func SelectIcon(imageFiles map[string]string, env Environment) string {
	for _, candidate := range iconCandidates {
		if actual, ok := imageFiles[relPathKey(candidate, env)]; ok {
			return actual
		}
	}
	return ""
}

// SelectBanner picks the first README image that exists among the enumerated image files.
func SelectBanner(readmeImages []string, imageFiles map[string]string, env Environment) string {
	for _, rel := range readmeImages {
		if _, ok := imageFiles[relPathKey(rel, env)]; ok {
			return rel
		}
	}
	return ""
}

func hasURLScheme(dest string) bool {
	colon := strings.IndexByte(dest, ':')
	if colon < minSchemeLen {
		return false
	}
	for i := 0; i < colon; i++ {
		c := dest[i]
		isAlpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		if i == 0 && !isAlpha {
			return false
		}
		isDigit := c >= '0' && c <= '9'
		if !isAlpha && !isDigit && c != '+' && c != '-' && c != '.' {
			return false
		}
	}
	return true
}

// percentDecode decodes %XX escapes in an image destination; malformed escapes are rejected.
func percentDecode(s string) (string, bool) {
	if !strings.Contains(s, "%") {
		return s, true
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '%' {
			b.WriteByte(s[i])
			continue
		}
		if i+2 >= len(s) {
			return "", false
		}
		hi, okHi := hexValue(s[i+1])
		lo, okLo := hexValue(s[i+2])
		if !okHi || !okLo {
			return "", false
		}
		b.WriteByte(hi<<nibbleBits | lo)
		i += 2
	}
	return b.String(), true
}

func hexValue(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + hexLetterBase, true
	case c >= 'A' && c <= 'F':
		return c - 'A' + hexLetterBase, true
	}
	return 0, false
}
