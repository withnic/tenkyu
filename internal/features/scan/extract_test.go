package scan

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"
	"testing"
)

func TestEXT01ExtractMarkdown(t *testing.T) {
	t.Run("Japanese CRLF and LF byte offsets, headings, duplicate labels, code blocks, and empty checklists", func(t *testing.T) {
		lfText := strings.Join([]string{
			"# 設計メモ",
			"",
			"これは最初の段落です。**太字**と`コード`を含みます。",
			"",
			"## 開発進捗表",
			"",
			"- [ ] タスクA",
			"- [x] タスクA",
			"- [X] 日本語タスク **強調**",
			"- [ ]",
			"- [ ]   ",
			"- [x]",
			"",
			"```markdown",
			"# コード例の見出し",
			"- [ ] コード例のタスク",
			"```",
			"",
			"    # インデントコード見出し",
			"    - [ ] インデントコードタスク",
			"",
			"### 末尾見出し",
		}, "\n") + "\n"
		crlfText := strings.ReplaceAll(lfText, "\n", "\r\n")

		lfDoc := ExtractMarkdown([]byte(lfText))
		crlfDoc := ExtractMarkdown([]byte(crlfText))

		wantLFSum := sha256.Sum256([]byte(lfText))
		wantCRLFSum := sha256.Sum256([]byte(crlfText))
		if lfDoc.Revision != hex.EncodeToString(wantLFSum[:]) {
			t.Fatalf("LF revision = %q, want %q", lfDoc.Revision, hex.EncodeToString(wantLFSum[:]))
		}
		if crlfDoc.Revision != hex.EncodeToString(wantCRLFSum[:]) {
			t.Fatalf("CRLF revision = %q, want %q", crlfDoc.Revision, hex.EncodeToString(wantCRLFSum[:]))
		}
		if lfDoc.Revision == crlfDoc.Revision {
			t.Fatal("LF and CRLF revisions must differ")
		}

		if lfDoc.Body != crlfDoc.Body {
			t.Fatalf("normalized Body differs between LF and CRLF")
		}
		if len(lfDoc.BodyLines) != len(crlfDoc.BodyLines) {
			t.Fatalf("BodyLines len mismatch: LF=%d CRLF=%d", len(lfDoc.BodyLines), len(crlfDoc.BodyLines))
		}
		if lfDoc.Summary != "これは最初の段落です。太字とコードを含みます。" {
			t.Fatalf("Summary = %q", lfDoc.Summary)
		}

		wantHeadings := []Heading{
			{Order: 0, Level: 1, Text: "設計メモ", Line: 1},
			{Order: 1, Level: 2, Text: "開発進捗表", Line: 5},
			{Order: 2, Level: 3, Text: "末尾見出し", Line: 22},
		}
		if !slices.Equal(lfDoc.Headings, wantHeadings) {
			t.Fatalf("LF Headings = %+v, want %+v", lfDoc.Headings, wantHeadings)
		}
		if !slices.Equal(crlfDoc.Headings, wantHeadings) {
			t.Fatalf("CRLF Headings = %+v, want %+v", crlfDoc.Headings, wantHeadings)
		}
		for _, h := range lfDoc.Headings {
			if !strings.Contains(lfDoc.BodyLines[h.Line-1], h.Text) {
				t.Fatalf("BodyLines[%d] = %q does not match heading %q", h.Line-1, lfDoc.BodyLines[h.Line-1], h.Text)
			}
		}

		type wantTask struct {
			label string
			done  bool
			line  int
			mark  byte
		}
		wants := []wantTask{
			{label: "タスクA", done: false, line: 7, mark: ' '},
			{label: "タスクA", done: true, line: 8, mark: 'x'},
			{label: "日本語タスク 強調", done: true, line: 9, mark: 'X'},
			{label: "", done: false, line: 10, mark: ' '},
			{label: "", done: false, line: 11, mark: ' '},
			{label: "", done: true, line: 12, mark: 'x'},
		}

		for _, tc := range []struct {
			name string
			raw  []byte
			doc  ExtractedDocument
		}{
			{name: "LF", raw: []byte(lfText), doc: lfDoc},
			{name: "CRLF", raw: []byte(crlfText), doc: crlfDoc},
		} {
			if len(tc.doc.Tasks) != len(wants) {
				t.Fatalf("%s tasks len = %d, want %d (%+v)", tc.name, len(tc.doc.Tasks), len(wants), tc.doc.Tasks)
			}
			seenOffsets := make(map[int64]bool)
			for i, w := range wants {
				got := tc.doc.Tasks[i]
				if got.Label != w.label || got.Done != w.done || got.Line != w.line {
					t.Fatalf("%s task[%d] = %+v, want %+v", tc.name, i, got, w)
				}
				if seenOffsets[got.MarkerOffset] {
					t.Fatalf("%s task[%d] duplicate MarkerOffset %d", tc.name, i, got.MarkerOffset)
				}
				seenOffsets[got.MarkerOffset] = true
				if tc.raw[got.MarkerOffset] != w.mark {
					t.Fatalf("%s raw[%d] = %q, want %q", tc.name, got.MarkerOffset, tc.raw[got.MarkerOffset], w.mark)
				}
				if tc.raw[got.MarkerOffset-1] != '[' || tc.raw[got.MarkerOffset+1] != ']' {
					t.Fatalf("%s task[%d] surrounding bytes at %d are not []", tc.name, i, got.MarkerOffset)
				}
			}
		}

		if lfDoc.Tasks[0].MarkerOffset == crlfDoc.Tasks[0].MarkerOffset {
			t.Fatal("CRLF offset must shift by preceding \\r bytes")
		}
	})

	t.Run("empty document and zero tasks", func(t *testing.T) {
		doc := ExtractMarkdown(nil)
		if doc.Body != "" || len(doc.BodyLines) != 0 || len(doc.Headings) != 0 || len(doc.Tasks) != 0 {
			t.Fatalf("unexpected empty extraction: %+v", doc)
		}
		if len(doc.Revision) != 64 {
			t.Fatalf("revision len = %d, want 64", len(doc.Revision))
		}
	})
}

func TestEXT01ProjectMetadataPriority(t *testing.T) {
	t.Run("reifu name, BASE before README summary, stack array/string and manifests", func(t *testing.T) {
		meta, err := ParseReifuMetadata([]byte("\xef\xbb\xbf{\n// comment\n\"project\":{\"name\":\"tenkyu-app\"},\"workflow\":{\"stack\":[\"Go\",\"TypeScript\",\"Go\"]}\n}"))
		if err != nil {
			t.Fatalf("ParseReifuMetadata: %v", err)
		}
		proj := DiscoveredProject{
			RootPath:      `D:\work\dir-fallback`,
			ManifestFiles: []string{"go.mod", "package.json", "tsconfig.json"},
		}
		got := BuildProjectMetadata(proj, &meta, "BASE summary", "README summary", MissingGitMetadata(GitMissingUninitialized))
		if got.Name != "tenkyu-app" {
			t.Fatalf("Name = %q, want tenkyu-app", got.Name)
		}
		if got.Summary != "BASE summary" {
			t.Fatalf("Summary = %q, want BASE summary", got.Summary)
		}
		wantStack := []string{"Go", "Node.js", "TypeScript"}
		if !slices.Equal(got.TechStack, wantStack) {
			t.Fatalf("TechStack = %v, want %v", got.TechStack, wantStack)
		}
	})

	t.Run("fallback to directory name, README summary, and single-string stack", func(t *testing.T) {
		meta, err := ParseReifuMetadata([]byte(`{"workflow":{"stack":"Rust"}}`))
		if err != nil {
			t.Fatalf("ParseReifuMetadata: %v", err)
		}
		proj := DiscoveredProject{
			RootPath:      `\\wsl.localhost\Ubuntu\home\dev\my-proj`,
			ManifestFiles: []string{"Cargo.toml", "pyproject.toml"},
		}
		got := BuildProjectMetadata(proj, &meta, "", "README first paragraph", MissingGitMetadata(GitMissingWSL))
		if got.Name != "my-proj" {
			t.Fatalf("Name = %q, want my-proj", got.Name)
		}
		if got.Summary != "README first paragraph" {
			t.Fatalf("Summary = %q, want README first paragraph", got.Summary)
		}
		wantStack := []string{"Python", "Rust"}
		if !slices.Equal(got.TechStack, wantStack) {
			t.Fatalf("TechStack = %v, want %v", got.TechStack, wantStack)
		}
	})

	t.Run("broken reifu metadata still allows directory and manifest fallback", func(t *testing.T) {
		if _, err := ParseReifuMetadata([]byte(`{broken jsonc`)); err == nil {
			t.Fatal("expected error for broken jsonc")
		}
		proj := DiscoveredProject{
			RootPath:      `D:\projects\alpha`,
			ManifestFiles: []string{"go.mod"},
		}
		got := BuildProjectMetadata(proj, nil, "", "", MissingGitMetadata(GitMissingUnavailable))
		if got.Name != "alpha" || got.Summary != "" || !slices.Equal(got.TechStack, []string{"Go"}) {
			t.Fatalf("unexpected fallback metadata: %+v", got)
		}
	})

	t.Run("WSL2 manifest detection preserves case sensitivity via ClassifyEntries", func(t *testing.T) {
		if tag, ok := KnownManifestTag("Cargo.toml", EnvironmentWSL2); !ok || tag != "Rust" {
			t.Fatalf("KnownManifestTag(Cargo.toml, WSL2) = (%q, %v), want (Rust, true)", tag, ok)
		}
		if tag, ok := KnownManifestTag("Gemfile", EnvironmentWSL2); !ok || tag != "Ruby" {
			t.Fatalf("KnownManifestTag(Gemfile, WSL2) = (%q, %v), want (Ruby, true)", tag, ok)
		}
		if tag, ok := KnownManifestTag("cargo.toml", EnvironmentWSL2); ok || tag != "" {
			t.Fatalf("KnownManifestTag(cargo.toml, WSL2) = (%q, %v), want ('', false)", tag, ok)
		}
		if tag, ok := KnownManifestTag("gemfile", EnvironmentWSL2); ok || tag != "" {
			t.Fatalf("KnownManifestTag(gemfile, WSL2) = (%q, %v), want ('', false)", tag, ok)
		}
		if tag, ok := KnownManifestTag("cargo.toml", EnvironmentWindows); !ok || tag != "Rust" {
			t.Fatalf("KnownManifestTag(cargo.toml, Windows) = (%q, %v), want (Rust, true)", tag, ok)
		}
		if tag, ok := KnownManifestTag("gemfile", EnvironmentWindows); !ok || tag != "Ruby" {
			t.Fatalf("KnownManifestTag(gemfile, Windows) = (%q, %v), want (Ruby, true)", tag, ok)
		}

		wslRoot := Root{
			Environment: EnvironmentWSL2,
			Path:        `\\wsl.localhost\Ubuntu\home\dev\workspace`,
			Key:         `\\wsl.localhost\ubuntu\home\dev\workspace`,
		}
		files := []DiscoveredFile{
			{RootRelPath: "app/Cargo.toml", Size: 16, MtimeNS: 1},
			{RootRelPath: "app/Gemfile", Size: 16, MtimeNS: 2},
			{RootRelPath: "app/cargo.toml", Size: 16, MtimeNS: 3},
			{RootRelPath: "app/gemfile", Size: 16, MtimeNS: 4},
		}
		projects, warnings := ClassifyEntries(wslRoot, []string{"app"}, files)
		if len(warnings) != 0 {
			t.Fatalf("unexpected warnings: %+v", warnings)
		}
		if len(projects) != 1 {
			t.Fatalf("len(projects) = %d, want 1", len(projects))
		}
		wantManifests := []string{"Cargo.toml", "Gemfile"}
		if !slices.Equal(projects[0].ManifestFiles, wantManifests) {
			t.Fatalf("ManifestFiles = %v, want %v", projects[0].ManifestFiles, wantManifests)
		}
		got := BuildProjectMetadata(projects[0], nil, "", "", MissingGitMetadata(GitMissingWSL))
		wantStack := []string{"Ruby", "Rust"}
		if !slices.Equal(got.TechStack, wantStack) {
			t.Fatalf("TechStack = %v, want %v", got.TechStack, wantStack)
		}
	})
}
