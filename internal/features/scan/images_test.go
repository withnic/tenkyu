package scan

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestResolveImageRef(t *testing.T) {
	cases := []struct {
		name string
		doc  string
		dest string
		want string
		kind ImageRefKind
	}{
		{"relative to root document", "README.md", "docs/assets/banner.png", "docs/assets/banner.png", ImageRefLocal},
		{"relative to nested document", "docs/design/a.md", "img/x.PNG", "docs/design/img/x.PNG", ImageRefLocal},
		{"dot segments inside", "docs/a.md", "./img/../shot.jpg", "docs/shot.jpg", ImageRefLocal},
		{"parent inside project", "docs/design/a.md", "../assets/b.webp", "docs/assets/b.webp", ImageRefLocal},
		{"slash means project root", "docs/design/a.md", "/assets/icon.gif", "assets/icon.gif", ImageRefLocal},
		{"jpeg upper extension", "README.md", "a/B.JPEG", "a/B.JPEG", ImageRefLocal},
		{"percent encoded space", "README.md", "docs/my%20shot.png", "docs/my shot.png", ImageRefLocal},
		{"parent escapes project", "README.md", "../other/x.png", "", ImageRefInvalid},
		{"parent escapes from nested", "docs/a.md", "../../x.png", "", ImageRefInvalid},
		{"slash then parent escapes", "docs/a.md", "/../x.png", "", ImageRefInvalid},
		{"encoded parent escapes", "README.md", "%2e%2e/x.png", "", ImageRefInvalid},
		{"drive letter", "README.md", "C:/Users/me/x.png", "", ImageRefInvalid},
		{"drive letter backslash", "README.md", `C:\x.png`, "", ImageRefInvalid},
		{"unc path", "README.md", `\\server\share\x.png`, "", ImageRefInvalid},
		{"backslash relative", "README.md", `docs\x.png`, "", ImageRefInvalid},
		{"fragment", "README.md", "docs/x.png#top", "", ImageRefInvalid},
		{"query", "README.md", "docs/x.png?v=1", "", ImageRefInvalid},
		{"encoded query", "README.md", "docs/x.png%3Fv=1", "", ImageRefInvalid},
		{"alternate stream", "README.md", "docs/x.png%3Astream", "", ImageRefInvalid},
		{"nul byte", "README.md", "docs/x%00.png", "", ImageRefInvalid},
		{"malformed escape", "README.md", "docs/x%zz.png", "", ImageRefInvalid},
		{"invalid utf-8", "README.md", "docs/x%ff.png", "", ImageRefInvalid},
		{"svg", "README.md", "docs/logo.svg", "", ImageRefInvalid},
		{"ico", "README.md", "favicon.ico", "", ImageRefInvalid},
		{"no extension", "README.md", "docs/png", "", ImageRefInvalid},
		{"extension only", "README.md", "docs/.png", "", ImageRefInvalid},
		{"directory", "README.md", "docs/", "", ImageRefInvalid},
		{"empty", "README.md", "", "", ImageRefInvalid},
		{"https", "README.md", "https://img.shields.io/badge/x.png", "", ImageRefExternal},
		{"http upper", "README.md", "HTTP://example.com/a.png", "", ImageRefExternal},
		{"data url", "README.md", "data:image/png;base64,AAAA", "", ImageRefExternal},
		{"file scheme", "README.md", "file:///C:/x.png", "", ImageRefExternal},
		{"protocol relative", "README.md", "//example.com/a.png", "", ImageRefExternal},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, kind := ResolveImageRef(tc.doc, tc.dest)
			if got != tc.want || kind != tc.kind {
				t.Fatalf("ResolveImageRef(%q, %q) = %q, %v; want %q, %v", tc.doc, tc.dest, got, kind, tc.want, tc.kind)
			}
		})
	}

	t.Run("stored path validation", func(t *testing.T) {
		for rel, want := range map[string]bool{
			"docs/a.png": true, "a.webp": true,
			"../a.png": false, "docs/../a.png": false, "./a.png": false, "/a.png": false,
			`docs\a.png`: false, "C:/a.png": false, "a.svg": false, "": false, "a//b.png": false,
		} {
			if got := ValidImageRelPath(rel); got != want {
				t.Errorf("ValidImageRelPath(%q) = %v, want %v", rel, got, want)
			}
		}
	})

	t.Run("document images keep order and drop non-local", func(t *testing.T) {
		doc := ExtractMarkdown([]byte("# T\n\n![a](a.png) text ![b](https://x/b.png)\n\n[![c](docs/c.gif)](https://example.com)\n\n![d](../d.png)\n"))
		got := ResolveDocumentImages("README.md", doc.ImageDestinations)
		if want := []string{"a.png", "docs/c.gif"}; !reflect.DeepEqual(got, want) {
			t.Fatalf("ResolveDocumentImages = %v, want %v", got, want)
		}
	})
}

func TestSyncImages(t *testing.T) {
	ctx := context.Background()
	rootDir := t.TempDir()

	// Standalone project: icon priority, README banner and images in docs.
	writeTestFile(t, rootDir, "solo/.reifu.jsonc", `{"project":{"name":"solo"}}`)
	writeTestFile(t, rootDir, "solo/README.md",
		"# solo\n\n![badge](https://img.shields.io/x.png) ![missing](docs/assets/missing.png)\n\n![banner](docs/assets/banner.png)\n")
	writeTestFile(t, rootDir, "solo/docs/guide.md", "# guide\n\n![shot](img/shot.jpg) and ![banner](/docs/assets/banner.png)\n\n![out](../../x.png)\n")
	writeTestFile(t, rootDir, "solo/docs/assets/banner.png", "png")
	writeTestFile(t, rootDir, "solo/docs/img/shot.jpg", "jpg")
	writeTestFile(t, rootDir, "solo/assets/icon.png", "icon")
	writeTestFile(t, rootDir, "solo/src-tauri/icons/icon.png", "icon")

	// Project without README images or icons.
	writeTestFile(t, rootDir, "plain/.reifu.jsonc", `{"project":{"name":"plain"}}`)
	writeTestFile(t, rootDir, "plain/README.md", "# plain\n\nno images here\n")

	// Grouped project: each worktree keeps its own icon and banner.
	writeBareWorktree(t, rootDir, "main", "main")
	writeBareWorktree(t, rootDir, "feat", "feat")
	writeTestFile(t, rootDir, "repo/main/.reifu.jsonc", `{"project":{"name":"repo"}}`)
	writeTestFile(t, rootDir, "repo/main/README.md", "# repo\n\n![b](main.png)\n")
	writeTestFile(t, rootDir, "repo/main/main.png", "png")
	writeTestFile(t, rootDir, "repo/main/icon.png", "png")
	writeTestFile(t, rootDir, "repo/feat/README.md", "# repo feat\n\n![b](feat.webp)\n")
	writeTestFile(t, rootDir, "repo/feat/feat.webp", "webp")

	store := openTestIndexStore(t)
	root := mustParseTestRoot(t, rootDir)
	opener := NewFSRootOpener(FSRootOpenerOptions{})
	clock := &steppingFakeClock{now: time.Date(2026, 12, 18, 1, 0, 0, 0, time.UTC)}
	opts := SyncOptions{Clock: clock, GitExtractor: &stubGitExtractor{}}
	runSync := func() {
		t.Helper()
		clock.Advance(time.Minute)
		if _, err := DiscoverAndSyncRoot(ctx, root, opener, store, DiscoverOptions{Clock: clock}, opts); err != nil {
			t.Fatalf("DiscoverAndSyncRoot: %v", err)
		}
	}
	sqlDB := store.db.SQL()
	projectID := func(rel string) string {
		_, key := ProjectPathAndKey(root, rel)
		return ProjectID(root.Environment, key)
	}
	worktreeImages := func(rel, name string) (string, string) {
		t.Helper()
		var icon, banner sql.NullString
		err := sqlDB.QueryRow(
			`SELECT (SELECT rel_path FROM images WHERE id = w.icon_image_id),
			        (SELECT rel_path FROM images WHERE id = w.banner_image_id)
			 FROM worktrees w WHERE w.project_id = ? AND w.name = ?`, projectID(rel), name,
		).Scan(&icon, &banner)
		if err != nil {
			t.Fatalf("query worktree %s/%s: %v", rel, name, err)
		}
		return icon.String, banner.String
	}
	docImages := func(rel, docRel string) []string {
		t.Helper()
		rows, err := sqlDB.Query(
			`SELECT i.rel_path FROM document_images di
			 JOIN images i ON i.id = di.image_id
			 JOIN documents d ON d.id = di.document_id
			 WHERE d.project_id = ? AND d.relative_path = ? ORDER BY di.ord`, projectID(rel), docRel)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = rows.Close() }()
		out := []string{}
		for rows.Next() {
			var p string
			if err := rows.Scan(&p); err != nil {
				t.Fatal(err)
			}
			out = append(out, p)
		}
		return out
	}

	runSync()
	if icon, banner := worktreeImages("solo", ""); icon != "src-tauri/icons/icon.png" || banner != "docs/assets/banner.png" {
		t.Fatalf("solo icon=%q banner=%q", icon, banner)
	}
	if got, want := docImages("solo", "README.md"), []string{"docs/assets/missing.png", "docs/assets/banner.png"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("README images = %v, want %v", got, want)
	}
	if got, want := docImages("solo", "docs/guide.md"), []string{"docs/img/shot.jpg", "docs/assets/banner.png"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("guide images = %v, want %v", got, want)
	}
	var bannerIDs int
	if err := sqlDB.QueryRow(`SELECT COUNT(*) FROM images WHERE rel_path = 'docs/assets/banner.png'`).Scan(&bannerIDs); err != nil || bannerIDs != 1 {
		t.Fatalf("banner image rows = %d, %v; want one shared ID", bannerIDs, err)
	}
	if icon, banner := worktreeImages("plain", ""); icon != "" || banner != "" {
		t.Fatalf("plain icon=%q banner=%q, want none", icon, banner)
	}
	if icon, banner := worktreeImages("repo", "main"); icon != "icon.png" || banner != "main.png" {
		t.Fatalf("repo/main icon=%q banner=%q", icon, banner)
	}
	if icon, banner := worktreeImages("repo", "feat"); icon != "" || banner != "feat.webp" {
		t.Fatalf("repo/feat icon=%q banner=%q", icon, banner)
	}

	// An unchanged README keeps its banner; a higher-priority icon and removed images update the rows.
	writeTestFile(t, rootDir, "solo/src-tauri/icons/128x128.png", "icon")
	if err := os.Remove(filepath.Join(rootDir, "solo", "docs", "guide.md")); err != nil {
		t.Fatal(err)
	}
	runSync()
	if icon, banner := worktreeImages("solo", ""); icon != "src-tauri/icons/128x128.png" || banner != "docs/assets/banner.png" {
		t.Fatalf("after rescan solo icon=%q banner=%q", icon, banner)
	}
	var orphan int
	if err := sqlDB.QueryRow(`SELECT COUNT(*) FROM images WHERE rel_path IN ('docs/img/shot.jpg', 'src-tauri/icons/icon.png')`).Scan(&orphan); err != nil || orphan != 0 {
		t.Fatalf("unreferenced images = %d, %v; want 0", orphan, err)
	}

	// Removing the banner file drops the banner even though README still links it.
	if err := os.Remove(filepath.Join(rootDir, "solo", "docs", "assets", "banner.png")); err != nil {
		t.Fatal(err)
	}
	runSync()
	if _, banner := worktreeImages("solo", ""); banner != "" {
		t.Fatalf("banner = %q after file removal, want none", banner)
	}
}
