package scan

import (
	"context"
	"database/sql"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// countingOpener records ReadFile paths and the `.git/config` reads that returned bytes.
type countingOpener struct {
	inner RootOpener
	mu    sync.Mutex
	reads map[string]int
	confs map[string]int
}

func (o *countingOpener) OpenRoot(ctx context.Context, root Root) (RootSession, error) {
	s, err := o.inner.OpenRoot(ctx, root)
	if err != nil {
		return nil, err
	}
	return &countingSession{RootSession: s, o: o}, nil
}

func (o *countingOpener) reset() {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.reads, o.confs = map[string]int{}, map[string]int{}
}

func (o *countingOpener) readCount(rel string) int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.reads[rel]
}

func (o *countingOpener) confCount(relDir string) int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.confs[relDir]
}

type countingSession struct {
	RootSession
	o *countingOpener
}

func (s *countingSession) ReadFile(ctx context.Context, rel string, maxBytes int64) (FileReadResult, error) {
	s.o.mu.Lock()
	s.o.reads[rel]++
	s.o.mu.Unlock()
	return s.RootSession.ReadFile(ctx, rel, maxBytes)
}

func (s *countingSession) ReadGitFile(ctx context.Context, relDir string) (FileReadResult, error) {
	return s.RootSession.(GitFileReader).ReadGitFile(ctx, relDir)
}

func (s *countingSession) ReadGitConfig(ctx context.Context, relDir string) (FileReadResult, error) {
	res, err := s.RootSession.(GitConfigReader).ReadGitConfig(ctx, relDir)
	if err == nil && len(res.Data) > 0 {
		s.o.mu.Lock()
		s.o.confs[relDir]++
		s.o.mu.Unlock()
	}
	return res, err
}

type phaseRow struct {
	total, completed sql.NullInt64
}

func TestSyncPhasesPresetOrigin(t *testing.T) {
	ctx := context.Background()
	rootDir := t.TempDir()

	writeTestFile(t, rootDir, "solo/.reifu.jsonc", `{"project":{"name":"solo","preset":" minimal "}}`)
	writeTestFile(t, rootDir, "solo/README.md", "# solo\n\nsolo summary\n\n- [ ] open task\n")
	writeTestFile(t, rootDir, "solo/.git/HEAD", "ref: refs/heads/main\n")
	writeTestFile(t, rootDir, "solo/.git/config", "[core]\n\tbare = false\n[remote \"origin\"]\n\turl = https://user:ghp_TOKEN@github.com/acme/solo.git\n")
	writeTestFile(t, rootDir, "solo/prompts/phases/01_a.md", "# a\n")
	writeTestFile(t, rootDir, "solo/prompts/phases/02_b.md", "# b\n")
	writeTestFile(t, rootDir, "solo/prompts/phases/README.md", "# phases\n")
	completedPath := filepath.Join(rootDir, "solo", "prompts", "phases", "completed.json")
	writeTestFileWithMtime(t, completedPath, `{"version":1,"phases":{"01_a":{"status":"completed"}}}`, time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC))

	// A linked worktree outside a bare layout has a `.git` file and its config is not read.
	writeTestFile(t, rootDir, "linked/.reifu.jsonc", `{"project":{"name":"linked"}}`)
	writeTestFile(t, rootDir, "linked/README.md", "# linked\n\nlinked summary\n")
	writeTestFile(t, rootDir, "linked/.git", "gitdir: ../solo/.git/worktrees/linked\n")

	writeBareWorktree(t, rootDir, "main", "main")
	writeBareWorktree(t, rootDir, "feat", "feat")
	writeTestFile(t, rootDir, "repo/.bare/config", "[core]\n\tbare = true\n[remote \"origin\"]\n\turl = git@github.com:acme/repo.git\n")
	writeTestFile(t, rootDir, "repo/main/.reifu.jsonc", `{"project":{"name":"main","preset":"full"}}`)
	for _, name := range []string{"01_x", "02_y", "03_z"} {
		writeTestFile(t, rootDir, "repo/main/prompts/phases/"+name+".md", "# "+name+"\n")
	}
	writeTestFile(t, rootDir, "repo/main/prompts/phases/completed.json", `{"version":1,"phases":{"01_x":{"status":"completed"},"02_y":{"status":"completed"},"03_z":{"status":"completed"}}}`)
	writeTestFile(t, rootDir, "repo/feat/prompts/phases/01_x.md", "# x\n")
	writeTestFile(t, rootDir, "repo/feat/prompts/phases/02_y.md", "# y\n")
	writeTestFile(t, rootDir, "repo/feat/prompts/phases/completed.json", `{"version":2}`)

	store := openTestIndexStore(t)
	root := mustParseTestRoot(t, rootDir)
	opener := &countingOpener{inner: NewFSRootOpener(FSRootOpenerOptions{})}
	clock := &steppingFakeClock{now: time.Date(2026, 12, 17, 1, 0, 0, 0, time.UTC)}
	opts := SyncOptions{Clock: clock, GitExtractor: &stubGitExtractor{}}
	runSync := func() RootSyncResult {
		t.Helper()
		opener.reset()
		clock.Advance(time.Minute)
		res, err := DiscoverAndSyncRoot(ctx, root, opener, store, DiscoverOptions{Clock: clock}, opts)
		if err != nil {
			t.Fatalf("DiscoverAndSyncRoot: %v", err)
		}
		return res
	}
	projectID := func(rel string) string {
		_, key := ProjectPathAndKey(root, rel)
		return ProjectID(root.Environment, key)
	}
	project := func(rel string) (string, sql.NullString) {
		t.Helper()
		var preset string
		var origin sql.NullString
		if err := store.db.SQL().QueryRow(`SELECT preset, origin_url FROM projects WHERE id = ?`, projectID(rel)).Scan(&preset, &origin); err != nil {
			t.Fatalf("project %s: %v", rel, err)
		}
		return preset, origin
	}
	phases := func(rel, worktree string) phaseRow {
		t.Helper()
		var row phaseRow
		if err := store.db.SQL().QueryRow(`SELECT phases_total, phases_completed FROM worktrees WHERE project_id = ? AND name = ?`,
			projectID(rel), worktree).Scan(&row.total, &row.completed); err != nil {
			t.Fatalf("worktree %s/%s: %v", rel, worktree, err)
		}
		return row
	}
	assertPhases := func(rel, worktree string, total, completed int64) {
		t.Helper()
		got := phases(rel, worktree)
		if !got.total.Valid || got.total.Int64 != total || !got.completed.Valid || got.completed.Int64 != completed {
			t.Fatalf("phases %s/%s = %+v, want %d/%d", rel, worktree, got, completed, total)
		}
	}

	res := runSync()
	if res.State != ScanStateReady {
		t.Fatalf("initial sync = %+v", res)
	}
	assertPhases("solo", "", 2, 1)
	assertPhases("repo", "main", 3, 3)
	assertPhases("repo", "feat", 2, 0)
	if got := phases("linked", ""); got.total.Valid || got.completed.Valid {
		t.Fatalf("linked phases = %+v, want null (no phases)", got)
	}
	warned := false
	for _, w := range res.Warnings {
		if w.Kind == WarningPhasesCompletedInvalid && w.ProjectRelPath == "repo/feat" {
			warned = true
		}
	}
	if !warned {
		t.Fatalf("no warning for version 2 completed.json: %+v", res.Warnings)
	}

	if preset, origin := project("solo"); preset != "minimal" || !origin.Valid || origin.String != "https://github.com/acme/solo" {
		t.Fatalf("solo preset/origin = %q/%v", preset, origin)
	}
	if preset, origin := project("repo"); preset != "full" || !origin.Valid || origin.String != "https://github.com/acme/repo" {
		t.Fatalf("repo preset/origin = %q/%v", preset, origin)
	}
	if preset, origin := project("linked"); preset != "" || origin.Valid {
		t.Fatalf("linked preset/origin = %q/%v, want empty and NULL", preset, origin)
	}
	if opener.confCount("linked") != 0 || opener.readCount("linked/.git/config") != 0 {
		t.Fatal("config of a linked worktree with a .git file was read")
	}
	if opener.confCount("solo") != 1 {
		t.Fatalf("solo .git/config reads = %d, want 1", opener.confCount("solo"))
	}
	var leaked int
	if err := store.db.SQL().QueryRow(`SELECT COUNT(*) FROM projects WHERE origin_url LIKE '%TOKEN%' OR origin_url LIKE '%user%'`).Scan(&leaked); err != nil || leaked != 0 {
		t.Fatalf("userinfo stored: %d, %v", leaked, err)
	}

	// Unchanged completed.json is not read again.
	runSync()
	if n := opener.readCount("solo/prompts/phases/completed.json"); n != 0 {
		t.Fatalf("unchanged completed.json read %d times", n)
	}
	assertPhases("solo", "", 2, 1)

	// Changing completed.json is followed on the next scan.
	writeTestFileWithMtime(t, completedPath, `{"version":1,"phases":{"01_a":{"status":"completed"},"02_b":{"status":"completed"}}}`, time.Date(2026, 12, 17, 2, 0, 0, 0, time.UTC))
	runSync()
	if n := opener.readCount("solo/prompts/phases/completed.json"); n != 1 {
		t.Fatalf("changed completed.json read %d times, want 1", n)
	}
	assertPhases("solo", "", 2, 2)

	// Adding a phase file changes the total and re-counts without a completed.json change.
	writeTestFile(t, rootDir, "solo/prompts/phases/03_c.md", "# c\n")
	runSync()
	assertPhases("solo", "", 3, 2)

	// Removing the origin from the config clears the stored URL.
	writeTestFile(t, rootDir, "repo/.bare/config", "[core]\n\tbare = true\n")
	runSync()
	if _, origin := project("repo"); origin.Valid {
		t.Fatalf("repo origin = %v after removal, want NULL", origin)
	}
}
