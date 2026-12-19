package project

import (
	"context"
	"path/filepath"
	"testing"

	"tenkyu/internal/features/scan"
	"tenkyu/internal/shared/db"
)

func TestListRepresentative(t *testing.T) {
	ctx := context.Background()
	database, err := db.Open(ctx, filepath.Join(t.TempDir(), "tenkyu.db"), db.Options{})
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	exec := func(q string) {
		t.Helper()
		if _, err := database.SQL().ExecContext(ctx, q); err != nil {
			t.Fatalf("exec %q: %v", q, err)
		}
	}
	const repMtime, otherMtime int64 = 1_700_000_000_000_000_000, 1_800_000_000_000_000_000
	exec(`INSERT INTO roots (id, path_key, display_path, environment, scan_state) VALUES (1, 'd:\projects', 'D:\projects', 'windows', 'ready')`)
	exec(`INSERT INTO projects (id, root_id, path_key, root_path, name, indexed_at) VALUES ('p1', 1, 'd:\projects\repo', 'D:\projects\repo', 'repo', '2026-12-17T00:00:00Z')`)
	exec(`INSERT INTO worktrees (id, project_id, name, path_key, root_path, is_representative, git_branch, git_missing_reason) VALUES (1, 'p1', 'main', 'd:\projects\repo\main', 'D:\projects\repo\main', 1, NULL, 'worktree_unsupported')`)
	exec(`INSERT INTO worktrees (id, project_id, name, path_key, root_path, is_representative, git_branch, last_commit_msg) VALUES (2, 'p1', 'feat', 'd:\projects\repo\feat', 'D:\projects\repo\feat', 0, 'feat', 'other commit')`)
	exec(`INSERT INTO documents (id, project_id, worktree_id, relative_path, mtime_ns, size, revision, body) VALUES (10, 'p1', 1, 'docs/a.md', 1700000000000000000, 10, 'r', '- [x] a
- [ ] b')`)
	exec(`INSERT INTO documents (id, project_id, worktree_id, relative_path, mtime_ns, size, revision, body) VALUES (20, 'p1', 2, 'docs/a.md', 1800000000000000000, 10, 'r', '- [x] a
- [x] b
- [x] c')`)
	exec(`INSERT INTO tasks (document_id, marker_offset, label, done) VALUES (10, 3, 'a', 1), (10, 13, 'b', 0)`)
	exec(`INSERT INTO tasks (document_id, marker_offset, label, done) VALUES (20, 3, 'a', 1), (20, 13, 'b', 1), (20, 23, 'c', 1)`)
	exec(`INSERT INTO projects (id, root_id, path_key, root_path, name, indexed_at) VALUES ('p2', 1, 'd:\projects\solo', 'D:\projects\solo', 'solo', '2026-12-17T00:00:00Z')`)
	exec(`INSERT INTO worktrees (id, project_id, name, path_key, root_path, is_representative) VALUES (3, 'p2', '', 'd:\projects\solo', 'D:\projects\solo', 1)`)

	repo := NewSQLiteRepository(database)
	records, err := repo.ListProjects(ctx)
	if err != nil {
		t.Fatalf("ListProjects: %v", err)
	}
	if len(records) != 2 {
		t.Fatalf("records = %+v, want 2", records)
	}
	rec := records[0]
	if rec.ID != "p1" || rec.CompletedTasks != 1 || rec.TotalTasks != 2 {
		t.Fatalf("progress = %d/%d, want 1/2 from representative", rec.CompletedTasks, rec.TotalTasks)
	}
	if rec.MaxMtimeNS == nil || *rec.MaxMtimeNS != repMtime || *rec.MaxMtimeNS == otherMtime {
		t.Fatalf("MaxMtimeNS = %v, want representative %d", rec.MaxMtimeNS, repMtime)
	}
	if rec.GitBranch != nil || rec.LastCommitMsg != nil || rec.GitMissingReason == nil || *rec.GitMissingReason != scan.GitMissingWorktreeUnsupported {
		t.Fatalf("git = %v/%v/%v, want representative worktree_unsupported", rec.GitBranch, rec.LastCommitMsg, rec.GitMissingReason)
	}
	if rec.WorktreeCount != 2 || rec.DocumentRootPath != `D:\projects\repo\main` || rec.RootPath != `D:\projects\repo` {
		t.Fatalf("worktree count/path = %d/%q/%q", rec.WorktreeCount, rec.DocumentRootPath, rec.RootPath)
	}
	summary := BuildProjectSummary(rec)
	if summary.ProgressPercent == nil || *summary.ProgressPercent != 50 || summary.Status != ProjectStatusActive {
		t.Fatalf("summary = %+v", summary)
	}
	if solo := records[1]; solo.ID != "p2" || solo.WorktreeCount != 1 || solo.TotalTasks != 0 || solo.MaxMtimeNS != nil {
		t.Fatalf("solo = %+v", solo)
	}

	docs, err := repo.ListProjectDocuments(ctx, "p1", "main")
	if err != nil {
		t.Fatalf("ListProjectDocuments: %v", err)
	}
	if len(docs) != 1 || docs[0].ID != 10 || len(docs[0].Tasks) != 2 {
		t.Fatalf("documents = %+v, want only the representative document with its tasks", docs)
	}
}
