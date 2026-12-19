package scan

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/tailscale/hujson"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	extast "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/text"
)

const (
	// MaxPresetRunes bounds project.preset (spec 004).
	MaxPresetRunes = 64

	checkboxTailOffset = 2
	gitRefPrefix       = "ref:"
)

var utf8BOM = []byte{0xef, 0xbb, 0xbf}

type manifestTagEntry struct {
	filename string
	tag      string
}

var knownManifestTags = []manifestTagEntry{
	{filename: "go.mod", tag: "Go"},
	{filename: "Cargo.toml", tag: "Rust"},
	{filename: "package.json", tag: "Node.js"},
	{filename: "tsconfig.json", tag: "TypeScript"},
	{filename: "pyproject.toml", tag: "Python"},
	{filename: "requirements.txt", tag: "Python"},
	{filename: "Gemfile", tag: "Ruby"},
	{filename: "composer.json", tag: "PHP"},
	{filename: "pom.xml", tag: "Java"},
	{filename: "build.gradle", tag: "Java"},
	{filename: "build.gradle.kts", tag: "Kotlin"},
}

type reifuFileMeta struct {
	Project struct {
		Name   string          `json:"name"`
		Preset json.RawMessage `json:"preset"`
	} `json:"project"`
	Workflow struct {
		Stack json.RawMessage `json:"stack"`
	} `json:"workflow"`
}

// GitStampEntry captures existence and stat values of a single Git state file.
type GitStampEntry struct {
	Name    string
	Exists  bool
	MtimeNS int64
	Size    int64
}

// ExtractMarkdown parses raw Markdown bytes into headings, tasks, body lines, and revision.
func ExtractMarkdown(raw []byte) ExtractedDocument {
	sum := sha256.Sum256(raw)
	revision := hex.EncodeToString(sum[:])

	body := strings.ReplaceAll(string(raw), "\r\n", "\n")
	var bodyLines []string
	if len(raw) == 0 {
		bodyLines = []string{}
	} else {
		bodyLines = strings.Split(body, "\n")
	}

	lineStarts := computeLineStarts(raw)
	md := goldmark.New(goldmark.WithExtensions(extension.TaskList))
	doc := md.Parser().Parse(text.NewReader(raw))

	headings := []Heading{}
	tasks := []ExtractedTask{}
	summary := ""
	var images []string

	_ = ast.Walk(doc, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch n := node.(type) {
		case *ast.Heading:
			line := 1
			if n.Lines().Len() > 0 {
				line = lineOfOffset(lineStarts, n.Lines().At(0).Start)
			}
			headings = append(headings, Heading{
				Order: len(headings),
				Level: n.Level,
				Text:  strings.TrimSpace(extractInlineText(n, raw)),
				Line:  line,
			})
		case *ast.Image:
			images = append(images, string(n.Destination))
		case *extast.TaskCheckBox:
			if task, ok := extractTaskCheckBox(n, raw, lineStarts); ok {
				tasks = append(tasks, task)
			}
		case *ast.Paragraph:
			if summary == "" && n.Parent() == doc {
				textVal := strings.Join(strings.Fields(extractInlineText(n, raw)), " ")
				if textVal != "" {
					summary = textVal
				}
			}
		}
		return ast.WalkContinue, nil
	})

	return ExtractedDocument{
		Revision:  revision,
		Body:      body,
		BodyLines: bodyLines,
		Headings:  headings,
		Tasks:     tasks,
		Summary:   summary,

		ImageDestinations: images,
	}
}

func computeLineStarts(raw []byte) []int {
	starts := []int{0}
	for i, b := range raw {
		if b == '\n' {
			starts = append(starts, i+1)
		}
	}
	return starts
}

func lineOfOffset(starts []int, offset int) int {
	if offset <= 0 || len(starts) == 0 {
		return 1
	}
	idx := sort.Search(len(starts), func(i int) bool {
		return starts[i] > offset
	})
	if idx < 1 {
		return 1
	}
	return idx
}

func extractTaskCheckBox(cb *extast.TaskCheckBox, raw []byte, lineStarts []int) (ExtractedTask, bool) {
	parent := cb.Parent()
	if parent == nil {
		return ExtractedTask{}, false
	}
	lines := parent.Lines()
	if lines == nil || lines.Len() == 0 {
		return ExtractedTask{}, false
	}
	seg := lines.At(0)
	if seg.Start < 0 || seg.Start+checkboxTailOffset >= len(raw) {
		return ExtractedTask{}, false
	}
	if raw[seg.Start] != '[' || raw[seg.Start+checkboxTailOffset] != ']' {
		return ExtractedTask{}, false
	}
	marker := raw[seg.Start+1]
	if marker != ' ' && marker != 'x' && marker != 'X' {
		return ExtractedTask{}, false
	}
	label := strings.TrimSpace(extractSiblingInlineText(cb.NextSibling(), raw))
	return ExtractedTask{
		MarkerOffset: int64(seg.Start + 1),
		Label:        label,
		Done:         cb.IsChecked,
		Line:         lineOfOffset(lineStarts, seg.Start),
	}, true
}

func extractInlineText(parent ast.Node, raw []byte) string {
	if parent == nil {
		return ""
	}
	return extractSiblingInlineText(parent.FirstChild(), raw)
}

func extractSiblingInlineText(first ast.Node, raw []byte) string {
	var b strings.Builder
	for child := first; child != nil; child = child.NextSibling() {
		writeInlineNode(&b, child, raw)
	}
	return b.String()
}

func writeInlineNode(b *strings.Builder, node ast.Node, raw []byte) {
	switch n := node.(type) {
	case *ast.Text:
		b.Write(n.Segment.Value(raw))
		if n.SoftLineBreak() || n.HardLineBreak() {
			b.WriteByte(' ')
		}
	case *ast.String:
		b.Write(n.Value)
	case *ast.AutoLink:
		b.Write(n.Label(raw))
	case *ast.RawHTML:
		return
	default:
		for child := node.FirstChild(); child != nil; child = child.NextSibling() {
			writeInlineNode(b, child, raw)
		}
	}
}

// ParseReifuMetadata parses project.name and workflow.stack from .reifu.jsonc bytes.
func ParseReifuMetadata(raw []byte) (ReifuProjectMeta, error) {
	cleaned := bytes.TrimPrefix(raw, []byte{0xef, 0xbb, 0xbf})
	val, err := hujson.Parse(cleaned)
	if err != nil {
		return ReifuProjectMeta{}, err
	}
	val.Standardize()
	var parsed reifuFileMeta
	if err := json.Unmarshal(val.Pack(), &parsed); err != nil {
		return ReifuProjectMeta{}, err
	}
	stack, err := parseWorkflowStack(parsed.Workflow.Stack)
	if err != nil {
		return ReifuProjectMeta{}, err
	}
	return ReifuProjectMeta{
		Name:   strings.TrimSpace(parsed.Project.Name),
		Stack:  stack,
		Preset: parsePreset(parsed.Project.Preset),
	}, nil
}

// parsePreset accepts a 1–64 character string without control characters; anything else is empty (spec 004).
func parsePreset(raw json.RawMessage) string {
	var preset string
	if len(raw) == 0 || json.Unmarshal(raw, &preset) != nil {
		return ""
	}
	preset = strings.TrimSpace(preset)
	if n := utf8.RuneCountInString(preset); n < 1 || n > MaxPresetRunes || !utf8.ValidString(preset) ||
		strings.ContainsFunc(preset, unicode.IsControl) {
		return ""
	}
	return preset
}

func parseWorkflowStack(raw json.RawMessage) ([]string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	if trimmed[0] == '"' {
		var single string
		if err := json.Unmarshal(trimmed, &single); err != nil {
			return nil, err
		}
		single = strings.TrimSpace(single)
		if single == "" {
			return nil, nil
		}
		return []string{single}, nil
	}
	var list []string
	if err := json.Unmarshal(trimmed, &list); err != nil {
		return nil, err
	}
	out := make([]string, 0, len(list))
	for _, item := range list {
		item = strings.TrimSpace(item)
		if item != "" {
			out = append(out, item)
		}
	}
	return out, nil
}

// KnownManifestTag maps a project root manifest filename to a normalized tech tag.
func KnownManifestTag(filename string, env Environment) (string, bool) {
	for _, entry := range knownManifestTags {
		if matchSegment(filename, entry.filename, env) {
			return entry.tag, true
		}
	}
	return "", false
}

// BuildProjectMetadata combines metadata sources according to 02_data_modeling.md §3.
func BuildProjectMetadata(
	project DiscoveredProject,
	reifuMeta *ReifuProjectMeta,
	baseSummary string,
	readmeSummary string,
	git GitMetadata,
) ProjectMetadata {
	name := ""
	if reifuMeta != nil {
		name = strings.TrimSpace(reifuMeta.Name)
	}
	if name == "" {
		name = projectDirName(project.RootPath)
	}

	summary := strings.TrimSpace(baseSummary)
	if summary == "" {
		summary = strings.TrimSpace(readmeSummary)
	}

	tagSet := make(map[string]struct{})
	if reifuMeta != nil {
		for _, tag := range reifuMeta.Stack {
			tag = strings.TrimSpace(tag)
			if tag != "" {
				tagSet[tag] = struct{}{}
			}
		}
	}
	for _, manifest := range project.ManifestFiles {
		// ManifestFiles holds filenames validated under the project's environment during discovery.
		if tag, ok := KnownManifestTag(manifest, EnvironmentWindows); ok {
			tagSet[tag] = struct{}{}
		}
	}
	techStack := make([]string, 0, len(tagSet))
	for tag := range tagSet {
		techStack = append(techStack, tag)
	}
	sort.Strings(techStack)

	preset := ""
	if reifuMeta != nil {
		preset = reifuMeta.Preset
	}
	return ProjectMetadata{
		Name:      name,
		Summary:   summary,
		TechStack: techStack,
		Preset:    preset,
		Git:       git,
	}
}

func projectDirName(rootPath string) string {
	norm := strings.ReplaceAll(rootPath, `\`, "/")
	norm = strings.TrimRight(norm, "/")
	if norm == "" {
		return ""
	}
	idx := strings.LastIndexByte(norm, '/')
	if idx < 0 {
		return norm
	}
	return norm[idx+1:]
}

// ExtractProject reads and extracts metadata, documents, and Git info for one project.
func ExtractProject(
	ctx context.Context,
	root Root,
	project DiscoveredProject,
	reader FileReader,
	gitExtractor GitExtractor,
	previousGit *GitMetadata,
) (ExtractedProject, error) {
	if err := ctx.Err(); err != nil {
		return ExtractedProject{}, err
	}

	var reifuMeta *ReifuProjectMeta
	if reader != nil {
		markerRel := joinRelPath(project.RelPath, ProjectMarkerFile)
		if res, err := reader.ReadFile(ctx, markerRel, MaxDocumentBytes); err == nil && !res.Truncated {
			if parsed, err := ParseReifuMetadata(res.Data); err == nil {
				reifuMeta = &parsed
			}
		}
	}

	docs := make([]ExtractedProjectDocument, 0, len(project.Documents))
	var warnings []DiscoveryWarning
	baseSummary := ""
	readmeSummary := ""

	for _, doc := range project.Documents {
		if err := ctx.Err(); err != nil {
			return ExtractedProject{}, err
		}
		if reader == nil {
			continue
		}
		res, err := reader.ReadFile(ctx, doc.RootRelPath, MaxDocumentBytes)
		if err != nil {
			return ExtractedProject{}, err
		}
		if res.Truncated {
			warnings = append(warnings, DiscoveryWarning{
				Kind:           WarningDocumentTooLarge,
				ProjectID:      project.ID,
				ProjectRelPath: project.RelPath,
				RelativePath:   doc.RelativePath,
				Count:          1,
				Limit:          MaxDocumentBytes,
				Message:        fmt.Sprintf("document %q exceeds %d bytes", doc.RelativePath, MaxDocumentBytes),
			})
			continue
		}
		extracted := ExtractMarkdown(res.Data)
		if matchSegment(doc.RelativePath, "BASE.md", root.Environment) {
			baseSummary = extracted.Summary
		} else if matchSegment(doc.RelativePath, "README.md", root.Environment) {
			readmeSummary = extracted.Summary
		}
		docs = append(docs, ExtractedProjectDocument{
			Discovered: doc,
			Extracted:  extracted,
		})
	}

	var gitMeta GitMetadata
	if gitExtractor != nil {
		gitMeta = gitExtractor.ExtractGit(ctx, root, project, previousGit)
	} else if root.Environment == EnvironmentWSL2 {
		gitMeta = MissingGitMetadata(GitMissingWSL)
	} else {
		gitMeta = MissingGitMetadata(GitMissingUnavailable)
	}

	return ExtractedProject{
		Project:   project,
		Metadata:  BuildProjectMetadata(project, reifuMeta, baseSummary, readmeSummary, gitMeta),
		Documents: docs,
		Warnings:  warnings,
	}, nil
}

// MissingGitMetadata constructs a GitMetadata with null values and the given reason.
func MissingGitMetadata(reason GitMissingReason) GitMetadata {
	r := reason
	return GitMetadata{MissingReason: &r}
}

// CloneGitMetadata returns a deep copy of meta so callers cannot mutate cached pointers.
func CloneGitMetadata(meta GitMetadata) GitMetadata {
	return GitMetadata{
		Branch:        cloneStringPtr(meta.Branch),
		LastCommitAt:  cloneStringPtr(meta.LastCommitAt),
		LastCommitMsg: cloneStringPtr(meta.LastCommitMsg),
		MissingReason: cloneReasonPtr(meta.MissingReason),
		Stamp:         cloneStringPtr(meta.Stamp),
	}
}

func cloneStringPtr(src *string) *string {
	if src == nil {
		return nil
	}
	v := *src
	return &v
}

func cloneReasonPtr(src *GitMissingReason) *GitMissingReason {
	if src == nil {
		return nil
	}
	v := *src
	return &v
}

// IsGitConfigSafe rejects include directives and keys that trigger external programs or lazy fetches.
func IsGitConfigSafe(raw []byte) bool {
	raw = bytes.TrimPrefix(raw, utf8BOM)
	lines := joinGitConfigLines(string(raw))
	section := ""
	for _, line := range lines {
		cleaned := strings.TrimSpace(stripGitConfigComment(line))
		if cleaned == "" {
			continue
		}
		if strings.HasPrefix(cleaned, "[") {
			secName, ok := parseGitConfigSection(cleaned)
			if !ok {
				return false
			}
			section = secName
			if section == "include" || section == "includeif" || section == "filter" || section == "alias" {
				return false
			}
			continue
		}
		key, _, hasValue := strings.Cut(cleaned, "=")
		key = strings.ToLower(strings.TrimSpace(key))
		if !hasValue {
			key = strings.ToLower(strings.TrimSpace(cleaned))
		}
		if section == "" || key == "" || isDangerousGitConfigKey(section, key) {
			return false
		}
	}
	return true
}

func joinGitConfigLines(text string) []string {
	rawLines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	joined := make([]string, 0, len(rawLines))
	var pending strings.Builder
	for _, line := range rawLines {
		stripped := stripGitConfigComment(line)
		if hasTrailingUnescapedBackslash(stripped) {
			pending.WriteString(stripped[:len(stripped)-1])
			continue
		}
		if pending.Len() > 0 {
			pending.WriteString(stripped)
			joined = append(joined, pending.String())
			pending.Reset()
			continue
		}
		joined = append(joined, stripped)
	}
	if pending.Len() > 0 {
		joined = append(joined, pending.String())
	}
	return joined
}

func hasTrailingUnescapedBackslash(s string) bool {
	if s == "" || s[len(s)-1] != '\\' {
		return false
	}
	count := 0
	for i := len(s) - 1; i >= 0 && s[i] == '\\'; i-- {
		count++
	}
	return count%2 == 1
}

func stripGitConfigComment(line string) string {
	inQuotes := false
	escaped := false
	for i := 0; i < len(line); i++ {
		ch := line[i]
		if escaped {
			escaped = false
			continue
		}
		if ch == '\\' && inQuotes {
			escaped = true
			continue
		}
		if ch == '"' {
			inQuotes = !inQuotes
			continue
		}
		if !inQuotes && (ch == '#' || ch == ';') {
			return line[:i]
		}
	}
	return line
}

func parseGitConfigSection(line string) (string, bool) {
	end := strings.IndexByte(line, ']')
	if end < 1 || strings.TrimSpace(line[end+1:]) != "" {
		return "", false
	}
	inner := strings.TrimSpace(line[1:end])
	if inner == "" {
		return "", false
	}
	if spaceIdx := strings.IndexAny(inner, " \t.\""); spaceIdx >= 0 {
		inner = inner[:spaceIdx]
	}
	return strings.ToLower(strings.TrimSpace(inner)), true
}

func isDangerousGitConfigKey(section, key string) bool {
	switch key {
	case "promisor", "partialclonefilter", "textconv", "clean", "smudge", "process",
		"sshcommand", "fsmonitor", "askpass", "hookspath":
		return true
	}
	switch section {
	case "core":
		switch key {
		case "fsmonitor", "sshcommand", "pager", "editor", "askpass",
			"hookspath", "gitproxy", "worktree", "alternaterelatives":
			return true
		}
	case "extensions":
		switch key {
		case "partialclone", "worktreeconfig":
			return true
		}
	case "credential":
		if key == "helper" {
			return true
		}
	case "gpg":
		if key == "program" {
			return true
		}
	case "diff":
		switch key {
		case "external", "textconv", "command":
			return true
		}
	case "http":
		if key == "proxy" {
			return true
		}
	}
	return false
}

// ValidateGitRefPath verifies a HEAD ref target stays inside .git/refs/.
func ValidateGitRefPath(ref string) (string, bool) {
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" || strings.ContainsRune(trimmed, '\x00') ||
		strings.ContainsRune(trimmed, '\\') || strings.ContainsRune(trimmed, ':') {
		return "", false
	}
	if strings.HasPrefix(trimmed, "/") || strings.HasSuffix(trimmed, "/") {
		return "", false
	}
	parts := strings.Split(trimmed, "/")
	if len(parts) < 2 || parts[0] != "refs" {
		return "", false
	}
	for _, seg := range parts {
		if seg == "" || seg == "." || seg == ".." {
			return "", false
		}
		if strings.HasSuffix(seg, " ") || strings.HasSuffix(seg, ".") {
			return "", false
		}
	}
	return strings.Join(parts, "/"), true
}

// ParseGitHeadRef extracts a validated symbolic ref path from .git/HEAD content.
func ParseGitHeadRef(headContent string) (refPath string, isSymbolic bool, ok bool) {
	trimmed := strings.TrimSpace(headContent)
	if trimmed == "" {
		return "", false, false
	}
	if len(trimmed) >= len(gitRefPrefix) && strings.EqualFold(trimmed[:len(gitRefPrefix)], gitRefPrefix) {
		target := strings.TrimSpace(trimmed[len(gitRefPrefix):])
		validated, valid := ValidateGitRefPath(target)
		if !valid {
			return "", true, false
		}
		return validated, true, true
	}
	return "", false, true
}

// FormatGitStamp builds a deterministic change-detection stamp from HEAD and ref metadata.
func FormatGitStamp(headContent string, entries []GitStampEntry) string {
	headSum := sha256.Sum256([]byte(headContent))
	var b strings.Builder
	b.WriteString("head=")
	b.WriteString(hex.EncodeToString(headSum[:]))
	for _, entry := range entries {
		b.WriteByte('|')
		b.WriteString(entry.Name)
		b.WriteByte(':')
		if entry.Exists {
			b.WriteByte('1')
		} else {
			b.WriteByte('0')
		}
		fmt.Fprintf(&b, ":%d:%d", entry.MtimeNS, entry.Size)
	}
	return b.String()
}

// ParseGitLogOutput parses "%cI%x00%s" output into UTC RFC 3339 timestamp and subject.
func ParseGitLogOutput(raw []byte) (string, string, bool) {
	idx := bytes.IndexByte(raw, 0)
	if idx < 0 {
		return "", "", false
	}
	tsRaw := strings.TrimSpace(string(raw[:idx]))
	subject := strings.TrimRight(string(raw[idx+1:]), "\r\n")
	if strings.ContainsRune(subject, '\x00') {
		return "", "", false
	}
	parsedTime, err := time.Parse(time.RFC3339, tsRaw)
	if err != nil {
		return "", "", false
	}
	return parsedTime.UTC().Format(time.RFC3339), subject, true
}
