package scan

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// fileTreeSession is a RootSession over in-memory entries and file contents that records every access.
type fileTreeSession struct {
	dirs  map[string][]DirEntry
	files map[string]string

	mu       sync.Mutex
	listed   []string
	read     []string
	gitReads []string
}

func (s *fileTreeSession) ListDir(_ context.Context, relDir string) ([]DirEntry, error) {
	s.mu.Lock()
	s.listed = append(s.listed, relDir)
	s.mu.Unlock()
	entries, ok := s.dirs[relDir]
	if !ok {
		return nil, fmt.Errorf("missing dir %q", relDir)
	}
	return append([]DirEntry(nil), entries...), nil
}

func (s *fileTreeSession) ReadFile(_ context.Context, relPath string, maxBytes int64) (FileReadResult, error) {
	s.mu.Lock()
	s.read = append(s.read, relPath)
	s.mu.Unlock()
	data, ok := s.files[relPath]
	if !ok {
		return FileReadResult{}, fmt.Errorf("missing file %q", relPath)
	}
	return boundedResult(data, maxBytes), nil
}

func (s *fileTreeSession) ReadGitFile(_ context.Context, relDir string) (FileReadResult, error) {
	s.mu.Lock()
	s.gitReads = append(s.gitReads, relDir)
	s.mu.Unlock()
	for _, e := range s.dirs[relDir] {
		if e.Name != gitEntryName {
			continue
		}
		if e.IsLink {
			return FileReadResult{}, fmt.Errorf("%w: link", ErrBoundary)
		}
		if e.IsDir {
			return FileReadResult{}, fmt.Errorf("%q is a directory", relDir)
		}
		return boundedResult(s.files[joinRelPath(relDir, gitEntryName)], MaxWorktreeGitFileBytes), nil
	}
	return FileReadResult{}, fmt.Errorf("no .git under %q", relDir)
}

func (s *fileTreeSession) Close(bool, string) error { return nil }

func boundedResult(data string, maxBytes int64) FileReadResult {
	res := FileReadResult{Data: []byte(data), Size: int64(len(data))}
	if maxBytes > 0 && int64(len(data)) > maxBytes {
		res.Data = res.Data[:maxBytes]
		res.Truncated = true
	}
	return res
}

type fileTreeOpener struct{ session *fileTreeSession }

func (o *fileTreeOpener) OpenRoot(context.Context, Root) (RootSession, error) { return o.session, nil }

// addWorktree registers a worktree directory with a marker, a README, and a `.git` file containing gitdir.
func (s *fileTreeSession) addWorktree(dir, gitdir string) {
	s.dirs[dir] = []DirEntry{
		{Name: gitEntryName, Size: int64(len(gitdir))},
		{Name: ProjectMarkerFile},
		{Name: "README.md", Size: 10},
	}
	s.files[joinRelPath(dir, gitEntryName)] = gitdir
}

func projectByRel(t *testing.T, projects []DiscoveredProject, rel string) DiscoveredProject {
	t.Helper()
	for _, p := range projects {
		if p.RelPath == rel {
			return p
		}
	}
	t.Fatalf("project %q not found in %v", rel, projectRels(projects))
	return DiscoveredProject{}
}

func projectRels(projects []DiscoveredProject) []string {
	var rels []string
	for _, p := range projects {
		rels = append(rels, p.RelPath)
	}
	return rels
}

func worktreeNames(p DiscoveredProject) []string {
	var names []string
	for _, wt := range p.Worktrees {
		names = append(names, wt.Name)
	}
	return names
}

func TestGroupWorktrees(t *testing.T) {
	t.Run("windows bare layout groups worktrees and rejects lookalikes without opening gitdir targets", func(t *testing.T) {
		root := Root{Path: `D:\work`, Environment: EnvironmentWindows, Key: `d:\work`}
		s := &fileTreeSession{dirs: map[string][]DirEntry{}, files: map[string]string{}}
		s.dirs[""] = []DirEntry{{Name: "repo", IsDir: true}, {Name: "lonely", IsDir: true}}
		s.dirs["repo"] = []DirEntry{
			{Name: ".Bare", IsDir: true},
			{Name: ProjectMarkerFile},
			{Name: "Main", IsDir: true},
			{Name: "feat-x", IsDir: true},
			{Name: "gitdir-dir", IsDir: true},
			{Name: "elsewhere", IsDir: true},
			{Name: "nohead", IsDir: true},
			{Name: "linkgit", IsDir: true},
			{Name: "outside", IsDir: true},
			{Name: "linked-wt", IsLink: true},
		}
		s.dirs["repo/.Bare"] = []DirEntry{{Name: "HEAD"}}
		s.files["repo/.Bare/HEAD"] = "ref: refs/heads/develop\n"
		s.addWorktree("repo/Main", `gitdir: d:\WORK\repo\.bare\Worktrees\main`+"\r\n")
		s.files["repo/.Bare/worktrees/Main/HEAD"] = "ref: refs/heads/main\n"
		s.addWorktree("repo/feat-x", "gitdir: ../.bare/worktrees/feat-x\n")
		s.files["repo/.Bare/worktrees/feat-x/HEAD"] = "ref: refs/heads/develop\n"
		s.dirs["repo/feat-x"] = append(s.dirs["repo/feat-x"], DirEntry{Name: "docs", IsDir: true})
		s.dirs["repo/feat-x/docs"] = []DirEntry{{Name: "spec.md", Size: 20}}
		s.dirs["repo/gitdir-dir"] = []DirEntry{{Name: gitEntryName, IsDir: true}, {Name: ProjectMarkerFile}}
		s.addWorktree("repo/elsewhere", "gitdir: D:/work/repo/.bare/worktrees/other\n")
		s.files["repo/.Bare/worktrees/other/HEAD"] = "ref: refs/heads/other\n"
		s.addWorktree("repo/nohead", "gitdir: ../.bare/worktrees/nohead\n")
		s.dirs["repo/linkgit"] = []DirEntry{{Name: gitEntryName, IsLink: true}, {Name: ProjectMarkerFile}}
		s.addWorktree("repo/outside", "gitdir: C:/secret/.bare/worktrees/outside\n")
		s.files["repo/.Bare/worktrees/outside/HEAD"] = "ref: refs/heads/outside\n"
		s.dirs["lonely"] = []DirEntry{{Name: ".bare", IsDir: true}, {Name: ProjectMarkerFile}, {Name: "child", IsDir: true}}
		s.dirs["lonely/child"] = []DirEntry{{Name: gitEntryName, IsDir: true}, {Name: ProjectMarkerFile}}

		got := DiscoverRoot(context.Background(), root, &fileTreeOpener{session: s}, DiscoverOptions{})
		if got.State != ScanStateReady {
			t.Fatalf("state = %s, failures = %+v", got.State, got.Failures)
		}
		wantRels := []string{"lonely", "lonely/child", "repo", "repo/elsewhere", "repo/gitdir-dir", "repo/linkgit", "repo/nohead", "repo/outside"}
		if rels := projectRels(got.Projects); strings.Join(rels, ",") != strings.Join(wantRels, ",") {
			t.Fatalf("projects = %v, want %v", rels, wantRels)
		}

		repo := projectByRel(t, got.Projects, "repo")
		_, repoKey := ProjectPathAndKey(root, "repo")
		if !repo.Grouped || repo.ID != ProjectID(EnvironmentWindows, repoKey) || repo.RootPath != `D:\work\repo` {
			t.Fatalf("repo = %+v", repo)
		}
		if names := worktreeNames(repo); strings.Join(names, ",") != "Main,feat-x" {
			t.Fatalf("worktrees = %v, want [Main feat-x]", names)
		}
		rep, ok := repo.Representative()
		if !ok || rep.Name != "feat-x" {
			t.Fatalf("representative = %+v, want feat-x (default branch develop)", rep)
		}
		if rep.HeadBranch == nil || *rep.HeadBranch != "develop" || rep.GitDirRelPath != "repo/.Bare/worktrees/feat-x" || rep.BareRelPath != "repo/.Bare" {
			t.Fatalf("feat-x worktree = %+v", rep)
		}
		if len(rep.Documents) != 2 || rep.Documents[1].RelativePath != "docs/spec.md" || rep.Documents[1].WorktreeName != "feat-x" ||
			rep.Documents[1].ProjectID != repo.ID || rep.Documents[1].RootRelPath != "repo/feat-x/docs/spec.md" {
			t.Fatalf("feat-x documents = %+v", rep.Documents)
		}
		if len(repo.Documents) != len(rep.Documents) {
			t.Fatalf("project documents should mirror the representative: %+v", repo.Documents)
		}

		for _, listed := range s.listed {
			if strings.Contains(strings.ToLower(listed), ".bare") {
				t.Fatalf("ListDir enumerated %q", listed)
			}
		}
		allowedReads := map[string]bool{
			"repo/.Bare/HEAD":                  true,
			"repo/.Bare/worktrees/Main/HEAD":   true,
			"repo/.Bare/worktrees/feat-x/HEAD": true,
			"repo/.Bare/worktrees/nohead/HEAD": true,
		}
		for _, read := range s.read {
			if strings.Contains(strings.ToLower(read), ".bare") && !allowedReads[read] {
				t.Fatalf("ReadFile opened gitdir target or unexpected bare file %q", read)
			}
			if strings.Contains(strings.ToLower(read), "secret") {
				t.Fatalf("ReadFile opened outside path %q", read)
			}
		}
		if lonely := projectByRel(t, got.Projects, "lonely"); lonely.Grouped || len(lonely.Worktrees) != 1 || lonely.Worktrees[0].Name != "" {
			t.Fatalf("lonely parent without worktrees should stay standalone: %+v", lonely)
		}
		if solo := projectByRel(t, got.Projects, "repo/outside"); solo.Grouped || len(solo.Worktrees) != 1 || !solo.Worktrees[0].IsRepresentative {
			t.Fatalf("outside-pointing child should be standalone: %+v", solo)
		}
	})

	t.Run("wsl compares linux absolute paths case-sensitively and resolves relative paths", func(t *testing.T) {
		root := Root{Path: `\\wsl.localhost\Ubuntu\home\dev\projects`, Environment: EnvironmentWSL2, Key: `\\wsl.localhost\ubuntu\home\dev\projects`}
		s := &fileTreeSession{dirs: map[string][]DirEntry{}, files: map[string]string{}}
		s.dirs[""] = []DirEntry{{Name: "repo", IsDir: true}}
		s.dirs["repo"] = []DirEntry{
			{Name: ".bare", IsDir: true},
			{Name: "main", IsDir: true},
			{Name: "feat", IsDir: true},
			{Name: "upper", IsDir: true},
			{Name: "escape", IsDir: true},
			{Name: "winpath", IsDir: true},
		}
		s.files["repo/.bare/HEAD"] = "ref: refs/heads/trunk\n"
		s.addWorktree("repo/main", "gitdir: /home/dev/projects/repo/.bare/worktrees/main\n")
		s.files["repo/.bare/worktrees/main/HEAD"] = "ref: refs/heads/main\n"
		s.addWorktree("repo/feat", "gitdir: ../.bare/worktrees/feat\n")
		s.files["repo/.bare/worktrees/feat/HEAD"] = "0123456789abcdef0123456789abcdef01234567\n"
		s.addWorktree("repo/upper", "gitdir: /home/dev/projects/repo/.BARE/worktrees/upper\n")
		s.files["repo/.bare/worktrees/upper/HEAD"] = "ref: refs/heads/upper\n"
		s.addWorktree("repo/escape", "gitdir: /home/dev/other/repo/.bare/worktrees/escape\n")
		s.files["repo/.bare/worktrees/escape/HEAD"] = "ref: refs/heads/escape\n"
		s.addWorktree("repo/winpath", `gitdir: ..\.bare\worktrees\winpath`+"\n")
		s.files["repo/.bare/worktrees/winpath/HEAD"] = "ref: refs/heads/winpath\n"

		got := DiscoverRoot(context.Background(), root, &fileTreeOpener{session: s}, DiscoverOptions{})
		repo := projectByRel(t, got.Projects, "repo")
		if names := worktreeNames(repo); strings.Join(names, ",") != "feat,main" {
			t.Fatalf("worktrees = %v, want [feat main]", names)
		}
		rep, _ := repo.Representative()
		if rep.Name != "main" || rep.HeadBranch == nil || *rep.HeadBranch != "main" {
			t.Fatalf("representative = %+v, want main (no worktree on trunk)", rep)
		}
		if repo.Worktrees[0].HeadBranch != nil {
			t.Fatalf("detached feat should have nil branch: %v", *repo.Worktrees[0].HeadBranch)
		}
		for _, rel := range []string{"repo/upper", "repo/escape", "repo/winpath"} {
			if p := projectByRel(t, got.Projects, rel); p.Grouped {
				t.Fatalf("%s should stay standalone", rel)
			}
		}
		for _, read := range s.read {
			if strings.Contains(read, "/other/") || strings.Contains(read, ".BARE") {
				t.Fatalf("ReadFile opened gitdir target %q", read)
			}
		}
	})

	t.Run("representative order is default branch then main then master then name", func(t *testing.T) {
		branch := func(b string) *string { return &b }
		cases := []struct {
			name      string
			worktrees []WorktreeInfo
			bareHead  string
			env       Environment
			want      string
		}{
			{"default branch wins over main", []WorktreeInfo{{Name: "b", HeadBranch: branch("dev")}, {Name: "c", HeadBranch: branch("dev")}, {Name: "main", HeadBranch: branch("main")}}, "ref: refs/heads/dev\n", EnvironmentWindows, "b"},
			{"main when default branch is not checked out", []WorktreeInfo{{Name: "a"}, {Name: "main"}, {Name: "master"}}, "ref: refs/heads/trunk\n", EnvironmentWindows, "main"},
			{"master after main", []WorktreeInfo{{Name: "a"}, {Name: "master"}}, "", EnvironmentWindows, "master"},
			{"windows main ignores case", []WorktreeInfo{{Name: "MAIN"}, {Name: "a"}}, "", EnvironmentWindows, "MAIN"},
			{"wsl main is case-sensitive", []WorktreeInfo{{Name: "MAIN"}, {Name: "a"}}, "", EnvironmentWSL2, "MAIN"},
			{"first by name", []WorktreeInfo{{Name: "alpha"}, {Name: "beta"}}, "garbage", EnvironmentWindows, "alpha"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				sorted := append([]WorktreeInfo(nil), tc.worktrees...)
				sort.Slice(sorted, func(i, j int) bool { return sorted[i].Name < sorted[j].Name })
				if got := sorted[chooseRepresentative(sorted, tc.bareHead, tc.env)].Name; got != tc.want {
					t.Fatalf("representative = %q, want %q", got, tc.want)
				}
			})
		}
	})

	t.Run("oversized .git and HEAD files are not worktrees", func(t *testing.T) {
		root := Root{Path: `D:\work`, Environment: EnvironmentWindows, Key: `d:\work`}
		s := &fileTreeSession{dirs: map[string][]DirEntry{}, files: map[string]string{}}
		s.dirs[""] = []DirEntry{{Name: "repo", IsDir: true}}
		s.dirs["repo"] = []DirEntry{{Name: ".bare", IsDir: true}, {Name: "big", IsDir: true}, {Name: "bighead", IsDir: true}}
		s.addWorktree("repo/big", "gitdir: ../.bare/worktrees/big"+strings.Repeat(" ", int(MaxWorktreeGitFileBytes)))
		s.files["repo/.bare/worktrees/big/HEAD"] = "ref: refs/heads/big\n"
		s.addWorktree("repo/bighead", "gitdir: ../.bare/worktrees/bighead\n")
		s.files["repo/.bare/worktrees/bighead/HEAD"] = "ref: refs/heads/" + strings.Repeat("x", int(MaxWorktreeHeadBytes))
		got := DiscoverRoot(context.Background(), root, &fileTreeOpener{session: s}, DiscoverOptions{})
		if rels := projectRels(got.Projects); strings.Join(rels, ",") != "repo/big,repo/bighead" {
			t.Fatalf("projects = %v, want both standalone", rels)
		}
	})
}

func TestWorktreeBranchFromHead(t *testing.T) {
	cases := []struct {
		name string
		head string
		want *string
	}{
		{"nested branch", "ref: refs/heads/feat/x\n", strPtr("feat/x")},
		{"main without newline", "ref: refs/heads/main", strPtr("main")},
		{"detached", "0123456789abcdef0123456789abcdef01234567\n", nil},
		{"empty", "", nil},
		{"non-branch ref", "ref: refs/tags/v1\n", nil},
		{"parent traversal", "ref: refs/heads/../../config\n", nil},
		{"absolute", "ref: /etc/passwd\n", nil},
		{"heads only", "ref: refs/heads/\n", nil},
		{"over 256 bytes", "ref: refs/heads/" + strings.Repeat("a", int(MaxWorktreeHeadBytes)), nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := WorktreeBranchFromHead([]byte(tc.head))
			switch {
			case tc.want == nil && got != nil:
				t.Fatalf("branch = %q, want nil", *got)
			case tc.want != nil && (got == nil || *got != *tc.want):
				t.Fatalf("branch = %v, want %q", got, *tc.want)
			}
		})
	}
}

func strPtr(s string) *string { return &s }

// failingListOpener wraps a RootOpener and fails ListDir for one relative directory.
type failingListOpener struct {
	inner RootOpener
	fail  string
}

func (o *failingListOpener) OpenRoot(ctx context.Context, root Root) (RootSession, error) {
	s, err := o.inner.OpenRoot(ctx, root)
	if err != nil {
		return nil, err
	}
	return &failingListSession{RootSession: s, fail: o.fail}, nil
}

type failingListSession struct {
	RootSession
	fail string
}

func (s *failingListSession) ListDir(ctx context.Context, relDir string) ([]DirEntry, error) {
	if relDir == s.fail {
		return nil, fmt.Errorf("injected list failure for %q", relDir)
	}
	return s.RootSession.ListDir(ctx, relDir)
}

func (s *failingListSession) ReadGitFile(ctx context.Context, relDir string) (FileReadResult, error) {
	return s.RootSession.(GitFileReader).ReadGitFile(ctx, relDir)
}

type worktreeRow struct {
	name       string
	rep        bool
	headBranch string
	missing    string
	docs       int
}

func queryWorktreeRows(t *testing.T, store *SQLiteIndexStore, projectID string) []worktreeRow {
	t.Helper()
	rows, err := store.db.SQL().Query(
		`SELECT w.name, w.is_representative, COALESCE(w.head_branch, ''), COALESCE(w.git_missing_reason, ''),
		        (SELECT COUNT(*) FROM documents d WHERE d.worktree_id = w.id)
		 FROM worktrees w WHERE w.project_id = ? ORDER BY w.name`, projectID)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []worktreeRow
	for rows.Next() {
		var r worktreeRow
		var rep int
		if err := rows.Scan(&r.name, &rep, &r.headBranch, &r.missing, &r.docs); err != nil {
			t.Fatal(err)
		}
		r.rep = rep == 1
		out = append(out, r)
	}
	return out
}

func writeWorktree(t *testing.T, rootDir, name, branch, gitdir, title string) {
	t.Helper()
	writeTestFile(t, rootDir, "repo/.bare/worktrees/"+name+"/HEAD", "ref: refs/heads/"+branch+"\n")
	writeTestFile(t, rootDir, "repo/"+name+"/.git", "gitdir: "+gitdir+"\n")
	writeTestFile(t, rootDir, "repo/"+name+"/.reifu.jsonc", `{"project":{"name":"`+title+`"}}`)
	writeTestFile(t, rootDir, "repo/"+name+"/README.md", "# "+title+"\n\n"+title+" summary\n\n- [ ] "+title+"Task\n")
	writeTestFile(t, rootDir, "repo/"+name+"/docs/spec.md", "# Spec\n\n"+title+"Term body\n\n- [x] done\n")
}

func TestSyncWorktreeGroups(t *testing.T) {
	ctx := context.Background()
	rootDir := t.TempDir()
	absBare := filepath.ToSlash(filepath.Join(rootDir, "repo", ".bare"))
	writeTestFile(t, rootDir, "repo/.bare/HEAD", "ref: refs/heads/main\n")
	writeWorktree(t, rootDir, "main", "main", absBare+"/worktrees/main", "MainWT")
	writeWorktree(t, rootDir, "feat", "feat/x", "../.bare/worktrees/feat", "FeatWT")
	writeTestFile(t, rootDir, "solo/.reifu.jsonc", `{"project":{"name":"solo"}}`)
	writeTestFile(t, rootDir, "solo/README.md", "# solo\n\nsolo summary\n")

	store := openTestIndexStore(t)
	root := mustParseTestRoot(t, rootDir)
	opener := NewFSRootOpener(FSRootOpenerOptions{})
	clock := &steppingFakeClock{now: time.Date(2026, 12, 17, 1, 0, 0, 0, time.UTC)}
	opts := SyncOptions{Clock: clock}
	_, repoKey := ProjectPathAndKey(root, "repo")
	repoID := ProjectID(root.Environment, repoKey)
	runSync := func(o RootOpener) RootSyncResult {
		t.Helper()
		clock.Advance(time.Minute)
		res, err := DiscoverAndSyncRoot(ctx, root, o, store, DiscoverOptions{Clock: clock}, opts)
		if err != nil {
			t.Fatalf("DiscoverAndSyncRoot: %v", err)
		}
		return res
	}
	projectNameSummary := func() (string, string) {
		t.Helper()
		var name, summary string
		if err := store.db.SQL().QueryRow(`SELECT name, summary FROM projects WHERE id = ?`, repoID).Scan(&name, &summary); err != nil {
			t.Fatal(err)
		}
		return name, summary
	}

	res := runSync(opener)
	if res.State != ScanStateReady {
		t.Fatalf("initial sync = %+v", res)
	}
	assertDBCount(t, store.db.SQL(), "projects", 2)
	assertDBCount(t, store.db.SQL(), "documents", 5)
	rows := queryWorktreeRows(t, store, repoID)
	want := []worktreeRow{
		{name: "feat", rep: false, headBranch: "feat/x", missing: string(GitMissingWorktreeUnsupported), docs: 2},
		{name: "main", rep: true, headBranch: "main", missing: string(GitMissingWorktreeUnsupported), docs: 2},
	}
	if fmt.Sprint(rows) != fmt.Sprint(want) {
		t.Fatalf("worktrees = %+v, want %+v", rows, want)
	}
	if name, summary := projectNameSummary(); name != "MainWT" || summary != "MainWT summary" {
		t.Fatalf("project name/summary = %q/%q, want representative main", name, summary)
	}
	assertFTSMatches(t, store.db.SQL(), "FeatWTTerm", 1)

	// Adding a worktree indexes its documents on the next scan.
	writeWorktree(t, rootDir, "hotfix", "hotfix", "../.bare/worktrees/hotfix", "HotfixWT")
	runSync(opener)
	assertDBCount(t, store.db.SQL(), "projects", 2)
	assertDBCount(t, store.db.SQL(), "documents", 7)
	if rows := queryWorktreeRows(t, store, repoID); len(rows) != 3 {
		t.Fatalf("worktrees after add = %+v", rows)
	}

	// Removing a worktree drops its documents, tasks and FTS rows.
	if err := os.RemoveAll(filepath.Join(rootDir, "repo", "feat")); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(rootDir, "repo", ".bare", "worktrees", "feat")); err != nil {
		t.Fatal(err)
	}
	res = runSync(opener)
	if res.DeletedDocs != 2 {
		t.Fatalf("DeletedDocs = %d, want 2", res.DeletedDocs)
	}
	assertDBCount(t, store.db.SQL(), "documents", 5)
	assertFTSMatches(t, store.db.SQL(), "FeatWTTerm", 0)
	if rows := queryWorktreeRows(t, store, repoID); len(rows) != 2 || rows[0].name != "hotfix" || rows[1].name != "main" {
		t.Fatalf("worktrees after removal = %+v", rows)
	}

	// Switching the default branch moves the representative and the project metadata.
	writeTestFile(t, rootDir, "repo/.bare/HEAD", "ref: refs/heads/hotfix\n")
	runSync(opener)
	rows = queryWorktreeRows(t, store, repoID)
	if !rows[0].rep || rows[1].rep {
		t.Fatalf("representative did not move to hotfix: %+v", rows)
	}
	if name, summary := projectNameSummary(); name != "HotfixWT" || summary != "HotfixWT summary" {
		t.Fatalf("project name/summary = %q/%q, want representative hotfix", name, summary)
	}

	// A worktree whose docs directory cannot be listed keeps its previous documents.
	if err := os.Remove(filepath.Join(rootDir, "repo", "main", "docs", "spec.md")); err != nil {
		t.Fatal(err)
	}
	res = runSync(&failingListOpener{inner: opener, fail: "repo/main/docs"})
	if res.State != ScanStatePartial {
		t.Fatalf("state = %s, want partial", res.State)
	}
	assertDBCount(t, store.db.SQL(), "documents", 5)
	assertFTSMatches(t, store.db.SQL(), "MainWTTerm", 1)

	// Once listing succeeds again the missing document is removed.
	runSync(opener)
	assertDBCount(t, store.db.SQL(), "documents", 4)
	assertFTSMatches(t, store.db.SQL(), "MainWTTerm", 0)
}
