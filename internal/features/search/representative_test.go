package search

import (
	"context"
	"testing"
)

// seedTwoWorktrees indexes the same phrase in a representative and a non-representative worktree.
func seedTwoWorktrees(t *testing.T, exec func(string, ...any)) {
	t.Helper()
	exec(`INSERT INTO roots (id, path_key, display_path, environment, scan_state) VALUES (1, 'd:\projects', 'D:\projects', 'windows', 'ready')`)
	exec(`INSERT INTO projects (id, root_id, path_key, root_path, name, indexed_at) VALUES ('p1', 1, 'd:\projects\repo', 'D:\projects\repo', 'repo', '2026-12-17T00:00:00Z')`)
	exec(`INSERT INTO worktrees (id, project_id, name, path_key, root_path, is_representative) VALUES (1, 'p1', 'main', 'd:\projects\repo\main', 'D:\projects\repo\main', 1)`)
	exec(`INSERT INTO worktrees (id, project_id, name, path_key, root_path, is_representative) VALUES (2, 'p1', 'feat', 'd:\projects\repo\feat', 'D:\projects\repo\feat', 0)`)
	exec(`INSERT INTO documents (id, project_id, worktree_id, relative_path, mtime_ns, size, revision, body) VALUES (10, 'p1', 1, 'docs/spec.md', 1, 10, 'r', '共通語句 main')`)
	exec(`INSERT INTO documents (id, project_id, worktree_id, relative_path, mtime_ns, size, revision, body) VALUES (20, 'p1', 2, 'docs/spec.md', 1, 10, 'r', '共通語句 feat 限定語句')`)
	exec(`INSERT INTO documents (id, project_id, worktree_id, relative_path, mtime_ns, size, revision, body) VALUES (21, 'p1', 2, 'docs/only.md', 1, 10, 'r', '限定語句だけ')`)
}

func TestSearchRepresentativeOnly(t *testing.T) {
	ctx := context.Background()
	storeDB := openTestSearchDB(t)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := storeDB.SQL().ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("exec %q: %v", q, err)
		}
	}
	seedTwoWorktrees(t, exec)
	svc := NewService(NewSQLiteRepository(storeDB), ServiceOptions{})

	cases := []struct {
		name  string
		query string
		want  []int64
	}{
		{"trigram returns only representative", "共通語句", []int64{10}},
		{"instr returns only representative", "共通", []int64{10}},
		{"non-representative only phrase is not found by trigram", "限定語句", nil},
		{"non-representative only phrase is not found by instr", "限定", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := svc.Search(ctx, tc.query)
			if err != nil {
				t.Fatalf("Search: %v", err)
			}
			var got []int64
			for _, r := range res.Results {
				got = append(got, r.DocumentID)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("results = %v, want %v", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("results = %v, want %v", got, tc.want)
				}
			}
		})
	}
}
