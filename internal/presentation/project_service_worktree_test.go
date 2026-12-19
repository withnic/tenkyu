package presentation

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"tenkyu/internal/features/project"
	"tenkyu/internal/features/task"
	"tenkyu/internal/shared/db"
)

type countingEditChecker struct {
	calls atomic.Int32
}

func (c *countingEditChecker) CheckEditCapability(context.Context, project.EditCapabilityTarget) project.EditCapability {
	c.calls.Add(1)
	return project.EditCapability{Editable: true}
}

type countingWriter struct {
	calls atomic.Int32
}

func (w *countingWriter) WriteTask(context.Context, task.WriteTarget) (task.ReplaceOutcome, error) {
	w.calls.Add(1)
	return task.ReplaceOutcome{}, errors.New("writer must not be reached")
}

type worktreeEnv struct {
	ipc     *ProjectService
	db      *db.DB
	checker *countingEditChecker
	writer  *countingWriter
	other   string
}

// writeBareLayout builds <root>/repo with a .bare directory and main/feat-x worktrees.
func writeBareLayout(t *testing.T, root string) (string, string) {
	t.Helper()
	ts := time.Date(2026, 12, 17, 9, 0, 0, 0, time.UTC)
	repo := filepath.Join(root, "repo")
	bare := filepath.Join(repo, ".bare")
	writeTestFile(t, filepath.Join(bare, "HEAD"), []byte("ref: refs/heads/main\n"), ts)
	worktrees := map[string]struct {
		branch string
		doc    string
	}{
		"main":   {branch: "main", doc: "# Main\n\n- [x] shared\n- [ ] main only\n"},
		"feat-x": {branch: "feat/x", doc: "# Feat\n\n- [x] shared\n- [x] feat one\n- [ ] feat two\n"},
	}
	for name, wt := range worktrees {
		gitdir := filepath.Join(bare, "worktrees", name)
		writeTestFile(t, filepath.Join(gitdir, "HEAD"), []byte("ref: refs/heads/"+wt.branch+"\n"), ts)
		dir := filepath.Join(repo, name)
		writeTestFile(t, filepath.Join(dir, ".git"), []byte("gitdir: "+gitdir+"\n"), ts)
		writeTestFile(t, filepath.Join(dir, ".reifu.jsonc"), []byte(`{"project":{"name":"Repo"}}`), ts)
		writeTestFile(t, filepath.Join(dir, "docs", "plan.md"), []byte(wt.doc), ts)
	}
	return repo, filepath.Join(repo, "feat-x", "docs", "plan.md")
}

func newWorktreeEnv(t *testing.T) *worktreeEnv {
	t.Helper()
	ctx := context.Background()
	root := filepath.Join(t.TempDir(), "workspace")
	_, otherDoc := writeBareLayout(t, root)
	ts := time.Date(2026, 12, 17, 9, 0, 0, 0, time.UTC)
	writeTestFile(t, filepath.Join(root, "solo", ".reifu.jsonc"), []byte(`{"project":{"name":"Solo"}}`), ts)
	writeTestFile(t, filepath.Join(root, "solo", "README.md"), []byte("- [ ] solo\n"), ts)

	checker := &countingEditChecker{}
	store, _, _, _, scanIPC, _ := setupTempEnv(t, []string{root}, checker)
	if _, err := scanIPC.TriggerScan(ctx); err != nil {
		t.Fatalf("TriggerScan: %v", err)
	}
	writer := &countingWriter{}
	taskSvc := task.NewService(task.ServiceOptions{
		Store:       task.NewSQLiteDocumentStore(store),
		Writer:      writer,
		EditChecker: checker,
	})
	projSvc := project.NewService(project.NewSQLiteRepository(store), project.ServiceOptions{EditChecker: checker})
	return &worktreeEnv{ipc: NewProjectServiceWithTasks(projSvc, taskSvc), db: store, checker: checker, writer: writer, other: otherDoc}
}

func (e *worktreeEnv) projectIDs(t *testing.T) (string, string) {
	t.Helper()
	list, err := e.ipc.ListProjects(context.Background())
	if err != nil {
		t.Fatalf("ListProjects: %v", err)
	}
	var repoID, soloID string
	for _, p := range list.Projects {
		switch p.Name {
		case "Repo":
			repoID = p.ID
			if p.WorktreeCount != 2 {
				t.Fatalf("Repo worktree_count = %d, want 2", p.WorktreeCount)
			}
		case "Solo":
			soloID = p.ID
			if p.WorktreeCount != 1 {
				t.Fatalf("Solo worktree_count = %d, want 1", p.WorktreeCount)
			}
		}
	}
	if repoID == "" || soloID == "" || len(list.Projects) != 2 {
		t.Fatalf("projects = %+v, want Repo and Solo", list.Projects)
	}
	return repoID, soloID
}

func TestProjectDetailWorktrees(t *testing.T) {
	ctx := context.Background()
	env := newWorktreeEnv(t)
	repoID, soloID := env.projectIDs(t)

	rep, err := env.ipc.GetProjectDetail(ctx, repoID, "")
	if err != nil {
		t.Fatalf("detail representative: %v", err)
	}
	if rep.Worktree != "main" || rep.WorktreeFallback {
		t.Fatalf("representative shown = %q fallback=%v, want main/false", rep.Worktree, rep.WorktreeFallback)
	}
	if len(rep.Worktrees) != 2 {
		t.Fatalf("worktrees = %+v, want 2", rep.Worktrees)
	}
	byName := map[string]project.WorktreeSummary{}
	for _, wt := range rep.Worktrees {
		byName[wt.Name] = wt
	}
	main, feat := byName["main"], byName["feat-x"]
	if !main.IsRepresentative || feat.IsRepresentative {
		t.Fatalf("representative marks main=%v feat=%v", main.IsRepresentative, feat.IsRepresentative)
	}
	if main.HeadBranch == nil || *main.HeadBranch != "main" || feat.HeadBranch == nil || *feat.HeadBranch != "feat/x" {
		t.Fatalf("head branches = %v / %v", main.HeadBranch, feat.HeadBranch)
	}
	if main.CompletedTasks != 1 || main.TotalTasks != 2 || feat.CompletedTasks != 2 || feat.TotalTasks != 3 {
		t.Fatalf("progress main=%d/%d feat=%d/%d", main.CompletedTasks, main.TotalTasks, feat.CompletedTasks, feat.TotalTasks)
	}
	if feat.ProgressPercent == nil || *feat.ProgressPercent != 67 {
		t.Fatalf("feat percent = %v, want 67", feat.ProgressPercent)
	}
	if len(rep.Documents) != 1 || !strings.Contains(rep.Documents[0].Blocks[0].Text, "Main") {
		t.Fatalf("representative documents = %+v", rep.Documents)
	}
	if !rep.Documents[0].Editable || rep.Documents[0].EditReasonCode != nil {
		t.Fatalf("representative document must stay editable: %+v", rep.Documents[0])
	}

	other, err := env.ipc.GetProjectDetail(ctx, repoID, "feat-x")
	if err != nil {
		t.Fatalf("detail feat-x: %v", err)
	}
	if other.Worktree != "feat-x" || other.WorktreeFallback {
		t.Fatalf("shown = %q fallback=%v, want feat-x/false", other.Worktree, other.WorktreeFallback)
	}
	if len(other.Documents) != 1 || !strings.Contains(other.Documents[0].Blocks[0].Text, "Feat") {
		t.Fatalf("feat-x documents = %+v", other.Documents)
	}
	doc := other.Documents[0]
	if doc.Editable || doc.EditReasonCode == nil || *doc.EditReasonCode != project.EditReasonWorktreeReadOnly {
		t.Fatalf("feat-x document editable=%v reason=%v, want false/worktree_read_only", doc.Editable, doc.EditReasonCode)
	}
	if other.Project.CompletedTasks != 1 || other.Project.TotalTasks != 2 {
		t.Fatalf("project summary must stay representative: %+v", other.Project)
	}

	cases := []struct {
		name      string
		requested string
	}{
		{name: "vanished worktree", requested: "gone"},
		{name: "case differs", requested: "FEAT-X"},
		{name: "trailing space", requested: "feat-x "},
		{name: "path-like name", requested: `..\feat-x`},
		{name: "solo project has no such worktree", requested: "main"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			id := repoID
			want := "main"
			if tc.name == "solo project has no such worktree" {
				id, want = soloID, ""
			}
			got, err := env.ipc.GetProjectDetail(ctx, id, tc.requested)
			if err != nil {
				t.Fatalf("detail: %v", err)
			}
			if got.Worktree != want || !got.WorktreeFallback {
				t.Fatalf("shown = %q fallback=%v, want %q/true", got.Worktree, got.WorktreeFallback, want)
			}
			for _, d := range got.Documents {
				if !d.Editable {
					t.Fatalf("fallback to representative must stay editable: %+v", d)
				}
			}
		})
	}

	// A name that only exists in another project must not select anything there.
	solo, err := env.ipc.GetProjectDetail(ctx, soloID, "feat-x")
	if err != nil {
		t.Fatalf("solo detail: %v", err)
	}
	if solo.Worktree != "" || !solo.WorktreeFallback || len(solo.Worktrees) != 1 || !solo.Worktrees[0].IsRepresentative {
		t.Fatalf("solo detail = worktree %q fallback=%v worktrees=%+v", solo.Worktree, solo.WorktreeFallback, solo.Worktrees)
	}
	if len(solo.Documents) != 1 || solo.Documents[0].RelativePath != "README.md" {
		t.Fatalf("solo documents = %+v", solo.Documents)
	}
}

func TestToggleTaskWorktreeReadOnly(t *testing.T) {
	ctx := context.Background()
	env := newWorktreeEnv(t)
	repoID, _ := env.projectIDs(t)

	other, err := env.ipc.GetProjectDetail(ctx, repoID, "feat-x")
	if err != nil {
		t.Fatalf("detail feat-x: %v", err)
	}
	doc := other.Documents[0]
	var marker *int64
	for _, b := range doc.Blocks {
		if b.Kind == project.BlockKindTask && b.Done != nil && !*b.Done {
			marker = b.MarkerOffset
		}
	}
	if marker == nil {
		t.Fatal("no open task in feat-x document")
	}
	before, err := os.ReadFile(env.other)
	if err != nil {
		t.Fatal(err)
	}
	snapBefore := dbSnapshot(t, env.db)
	checkerBefore := env.checker.calls.Load()

	_, err = env.ipc.ToggleTask(ctx, task.ToggleRequest{DocumentID: doc.ID, Revision: doc.Revision, MarkerOffset: *marker, Done: true})
	var ipcErr *IPCError
	if !errors.As(err, &ipcErr) || ipcErr.Code != IPCErrorPermissionDenied || ipcErr.ReasonCode != string(project.EditReasonWorktreeReadOnly) {
		t.Fatalf("ToggleTask err = %v, want permission_denied/worktree_read_only", err)
	}
	if env.writer.calls.Load() != 0 {
		t.Fatalf("writer calls = %d, want 0", env.writer.calls.Load())
	}
	if env.checker.calls.Load() != checkerBefore {
		t.Fatal("capability check ran before the worktree read-only rejection")
	}
	after, err := os.ReadFile(env.other)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("source of the non-representative worktree changed")
	}
	if snapAfter := dbSnapshot(t, env.db); snapAfter != snapBefore {
		t.Fatalf("index or pending_updates changed after rejected toggle:\n%s\n---\n%s", snapBefore, snapAfter)
	}
}
