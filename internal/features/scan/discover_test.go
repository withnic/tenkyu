package scan

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

type memorySession struct {
	dirs map[string][]DirEntry
}

func (s *memorySession) ListDir(_ context.Context, relDir string) ([]DirEntry, error) {
	entries, ok := s.dirs[relDir]
	if !ok {
		return nil, fmt.Errorf("missing dir %q", relDir)
	}
	return append([]DirEntry(nil), entries...), nil
}

func (s *memorySession) ReadFile(_ context.Context, relPath string, _ int64) (FileReadResult, error) {
	return FileReadResult{}, fmt.Errorf("missing file %q", relPath)
}

func (s *memorySession) Close(bool, string) error {
	return nil
}

type memoryOpener struct {
	dirs map[string][]DirEntry
}

func (o *memoryOpener) OpenRoot(context.Context, Root) (RootSession, error) {
	return &memorySession{dirs: o.dirs}, nil
}

func TestDISC01ClassifyProjectsAndDocuments(t *testing.T) {
	t.Run("nested projects, root marker, README-only dir, and deep docs", func(t *testing.T) {
		root := Root{
			Path:        `D:\work`,
			Environment: EnvironmentWindows,
			Key:         `d:\work`,
		}
		opener := &memoryOpener{
			dirs: map[string][]DirEntry{
				"": {
					{Name: ProjectMarkerFile},
					{Name: "README.md", Size: 20, MtimeNS: 100},
					{Name: "NOTES.md", Size: 20, MtimeNS: 101},
					{Name: "readme_only", IsDir: true},
					{Name: "alpha", IsDir: true},
					{Name: "docs", IsDir: true},
				},
				"readme_only": {
					{Name: "README.md", Size: 30, MtimeNS: 102},
					{Name: "docs", IsDir: true},
				},
				"readme_only/docs": {
					{Name: "guide.md", Size: 40, MtimeNS: 103},
				},
				"docs": {
					{Name: "index.md", Size: 50, MtimeNS: 104},
					{Name: "deep", IsDir: true},
				},
				"docs/deep": {
					{Name: "nested.md", Size: 60, MtimeNS: 105},
				},
				"alpha": {
					{Name: ProjectMarkerFile},
					{Name: "CORE.md", Size: 70, MtimeNS: 106},
					{Name: "BASE.md", Size: 71, MtimeNS: 107},
					{Name: "SPEC.md", Size: 72, MtimeNS: 108},
					{Name: "README.md", Size: 73, MtimeNS: 109},
					{Name: "other.md", Size: 74, MtimeNS: 110},
					{Name: "docs", IsDir: true},
				},
				"alpha/docs": {
					{Name: "arch.md", Size: 80, MtimeNS: 111},
					{Name: "adr", IsDir: true},
					{Name: "subproj", IsDir: true},
					{Name: "notes.txt", Size: 81, MtimeNS: 112},
				},
				"alpha/docs/adr": {
					{Name: "001.md", Size: 90, MtimeNS: 113},
				},
				"alpha/docs/subproj": {
					{Name: ProjectMarkerFile},
					{Name: "SPEC.md", Size: 95, MtimeNS: 114},
					{Name: "extra.md", Size: 96, MtimeNS: 115},
					{Name: "docs", IsDir: true},
				},
				"alpha/docs/subproj/docs": {
					{Name: "deep.md", Size: 97, MtimeNS: 116},
				},
			},
		}

		res := DiscoverRoot(context.Background(), root, opener, DiscoverOptions{})
		if res.State != ScanStateReady || !res.Reached {
			t.Fatalf("got state=%s reached=%v failures=%+v, want ready/true", res.State, res.Reached, res.Failures)
		}
		if len(res.Projects) != 3 {
			t.Fatalf("got %d projects, want 3: %+v", len(res.Projects), res.Projects)
		}

		byRel := make(map[string]DiscoveredProject, len(res.Projects))
		for _, p := range res.Projects {
			byRel[p.RelPath] = p
			if len(p.ID) != 32 {
				t.Fatalf("project %q id length = %d, want 32", p.RelPath, len(p.ID))
			}
		}

		rootProj, ok := byRel[""]
		if !ok {
			t.Fatal("root project missing")
		}
		assertDocPaths(t, rootProj, []string{"README.md", "docs/deep/nested.md", "docs/index.md"})

		alphaProj, ok := byRel["alpha"]
		if !ok {
			t.Fatal("alpha project missing")
		}
		assertDocPaths(t, alphaProj, []string{
			"BASE.md",
			"CORE.md",
			"README.md",
			"SPEC.md",
			"docs/adr/001.md",
			"docs/arch.md",
		})

		subProj, ok := byRel["alpha/docs/subproj"]
		if !ok {
			t.Fatal("alpha/docs/subproj project missing")
		}
		assertDocPaths(t, subProj, []string{"SPEC.md", "docs/deep.md"})
	})

	t.Run("README-only root without marker finds zero projects", func(t *testing.T) {
		root := Root{
			Path:        `D:\empty-projects`,
			Environment: EnvironmentWindows,
			Key:         `d:\empty-projects`,
		}
		projects, warnings := ClassifyEntries(root, nil, []DiscoveredFile{
			{RootRelPath: "README.md", Size: 10},
			{RootRelPath: "solo/README.md", Size: 10},
			{RootRelPath: "solo/docs/a.md", Size: 10},
		})
		if len(projects) != 0 || len(warnings) != 0 {
			t.Fatalf("got %d projects, %d warnings; want 0/0", len(projects), len(warnings))
		}
	})

	t.Run("Windows vs WSL2 case sensitivity and ProjectID", func(t *testing.T) {
		winRoot := Root{Path: `D:\work`, Environment: EnvironmentWindows, Key: `d:\work`}
		winProjects, _ := ClassifyEntries(winRoot, []string{"App"}, []DiscoveredFile{
			{RootRelPath: "App/Docs/Guide.MD", Size: 12},
		})
		if len(winProjects) != 1 || len(winProjects[0].Documents) != 1 {
			t.Fatalf("windows case-insensitive doc failed: %+v", winProjects)
		}
		if winProjects[0].PathKey != `d:\work\app` {
			t.Fatalf("windows PathKey = %q, want d:\\work\\app", winProjects[0].PathKey)
		}

		wslRoot := Root{
			Path:        `\\wsl.localhost\Ubuntu\home\dev`,
			Environment: EnvironmentWSL2,
			Key:         `wsl.localhost\ubuntu\home\dev`,
		}
		wslProjects, _ := ClassifyEntries(wslRoot, []string{"App"}, []DiscoveredFile{
			{RootRelPath: "App/Docs/Guide.MD", Size: 12},
			{RootRelPath: "App/docs/Guide.md", Size: 14},
		})
		if len(wslProjects) != 1 {
			t.Fatalf("got %d wsl projects, want 1", len(wslProjects))
		}
		if wslProjects[0].PathKey != `wsl.localhost\ubuntu\home\dev\App` {
			t.Fatalf("wsl PathKey = %q", wslProjects[0].PathKey)
		}
		assertDocPaths(t, wslProjects[0], []string{"docs/Guide.md"})
	})
}

func TestDISC04SizeAndCountLimits(t *testing.T) {
	root := Root{
		Path:        `D:\limits`,
		Environment: EnvironmentWindows,
		Key:         `d:\limits`,
	}

	t.Run("1 MiB exact vs +1 byte", func(t *testing.T) {
		opener := &memoryOpener{
			dirs: map[string][]DirEntry{
				"": {
					{Name: ProjectMarkerFile},
					{Name: "CORE.md", Size: MaxDocumentBytes, MtimeNS: 1},
					{Name: "README.md", Size: MaxDocumentBytes + 1, MtimeNS: 2},
				},
			},
		}
		res := DiscoverRoot(context.Background(), root, opener, DiscoverOptions{})
		if res.State != ScanStatePartial {
			t.Fatalf("got state=%s, want partial", res.State)
		}
		if len(res.Projects) != 1 {
			t.Fatalf("got %d projects, want 1", len(res.Projects))
		}
		assertDocPaths(t, res.Projects[0], []string{"CORE.md"})
		if res.Projects[0].OversizedCount != 1 {
			t.Fatalf("OversizedCount = %d, want 1", res.Projects[0].OversizedCount)
		}
		if len(res.Warnings) != 1 || res.Warnings[0].Kind != WarningDocumentTooLarge {
			t.Fatalf("warnings = %+v, want 1 WarningDocumentTooLarge", res.Warnings)
		}
	})

	t.Run("1000 vs 1001 eligible documents sorted by path", func(t *testing.T) {
		entries := make([]DirEntry, 0, MaxDocumentsPerProject+1)
		for i := MaxDocumentsPerProject - 1; i >= 0; i-- {
			entries = append(entries, DirEntry{
				Name:    fmt.Sprintf("doc-%04d.md", i),
				Size:    16,
				MtimeNS: int64(i + 1),
			})
		}
		opener1000 := &memoryOpener{
			dirs: map[string][]DirEntry{
				"":     {{Name: ProjectMarkerFile}, {Name: "docs", IsDir: true}},
				"docs": entries,
			},
		}
		res1000 := DiscoverRoot(context.Background(), root, opener1000, DiscoverOptions{})
		if res1000.State != ScanStateReady {
			t.Fatalf("1000 docs state = %s, want ready (warnings=%+v)", res1000.State, res1000.Warnings)
		}
		if len(res1000.Projects[0].Documents) != MaxDocumentsPerProject {
			t.Fatalf("1000 docs count = %d, want %d", len(res1000.Projects[0].Documents), MaxDocumentsPerProject)
		}
		if res1000.Projects[0].OverLimitCount != 0 || len(res1000.Warnings) != 0 {
			t.Fatalf("unexpected warnings for 1000 docs: %+v", res1000.Warnings)
		}

		entries1001 := append(append([]DirEntry(nil), entries...), DirEntry{
			Name:    "doc-1000.md",
			Size:    16,
			MtimeNS: 2000,
		})
		opener1001 := &memoryOpener{
			dirs: map[string][]DirEntry{
				"":     {{Name: ProjectMarkerFile}, {Name: "docs", IsDir: true}},
				"docs": entries1001,
			},
		}
		res1001 := DiscoverRoot(context.Background(), root, opener1001, DiscoverOptions{})
		if res1001.State != ScanStatePartial {
			t.Fatalf("1001 docs state = %s, want partial", res1001.State)
		}
		proj := res1001.Projects[0]
		if len(proj.Documents) != MaxDocumentsPerProject {
			t.Fatalf("1001 docs kept = %d, want %d", len(proj.Documents), MaxDocumentsPerProject)
		}
		if proj.OverLimitCount != 1 {
			t.Fatalf("OverLimitCount = %d, want 1", proj.OverLimitCount)
		}
		if proj.Documents[0].RelativePath != "docs/doc-0000.md" ||
			proj.Documents[MaxDocumentsPerProject-1].RelativePath != "docs/doc-0999.md" {
			t.Fatalf("unexpected boundary docs: first=%q last=%q",
				proj.Documents[0].RelativePath,
				proj.Documents[MaxDocumentsPerProject-1].RelativePath,
			)
		}
		if len(res1001.Warnings) != 1 || res1001.Warnings[0].Kind != WarningDocumentLimitExceeded || res1001.Warnings[0].Count != 1 {
			t.Fatalf("warnings = %+v, want 1 WarningDocumentLimitExceeded(count=1)", res1001.Warnings)
		}
	})

	t.Run("oversized excluded before 1000 cap", func(t *testing.T) {
		files := make([]DiscoveredFile, 0, MaxDocumentsPerProject+2)
		files = append(files, DiscoveredFile{RootRelPath: "docs/0000-oversized.md", Size: MaxDocumentBytes + 1})
		for i := 0; i < MaxDocumentsPerProject+1; i++ {
			files = append(files, DiscoveredFile{
				RootRelPath: fmt.Sprintf("docs/file-%04d.md", i),
				Size:        128,
			})
		}
		projects, warnings := ClassifyEntries(root, []string{""}, files)
		if len(projects) != 1 {
			t.Fatalf("got %d projects, want 1", len(projects))
		}
		p := projects[0]
		if len(p.Documents) != MaxDocumentsPerProject || p.OversizedCount != 1 || p.OverLimitCount != 1 {
			t.Fatalf("got docs=%d oversized=%d overLimit=%d", len(p.Documents), p.OversizedCount, p.OverLimitCount)
		}
		if !strings.HasSuffix(p.Documents[0].RelativePath, "file-0000.md") {
			t.Fatalf("first doc = %q, want file-0000.md", p.Documents[0].RelativePath)
		}
		if len(warnings) != 2 {
			t.Fatalf("got %d warnings, want 2", len(warnings))
		}
	})
}

func assertDocPaths(t *testing.T, proj DiscoveredProject, want []string) {
	t.Helper()
	if len(proj.Documents) != len(want) {
		got := make([]string, len(proj.Documents))
		for i, d := range proj.Documents {
			got[i] = d.RelativePath
		}
		t.Fatalf("project %q docs = %v, want %v", proj.RelPath, got, want)
	}
	for i, w := range want {
		if proj.Documents[i].RelativePath != w {
			t.Fatalf("project %q doc[%d] = %q, want %q", proj.RelPath, i, proj.Documents[i].RelativePath, w)
		}
	}
}
