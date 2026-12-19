package search

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"

	"tenkyu/internal/features/scan"
	"tenkyu/internal/shared/db"
	"tenkyu/internal/shared/pathguard"
)

type fixedClock struct {
	now time.Time
}

func (c *fixedClock) Now() time.Time {
	return c.now
}

func (c *fixedClock) NewTimer(time.Duration) scan.Timer {
	return fixedTimer{ch: make(chan time.Time)}
}

type fixedTimer struct {
	ch chan time.Time
}

func (t fixedTimer) C() <-chan time.Time { return t.ch }
func (t fixedTimer) Stop() bool          { return true }

type failingRootOpener struct {
	err error
}

func (f failingRootOpener) OpenRoot(context.Context, scan.Root) (scan.RootSession, error) {
	return nil, f.err
}

func parseTestRoot(t *testing.T, dir string) scan.Root {
	t.Helper()
	raw, err := json.Marshal(struct {
		Version int      `json:"version"`
		Roots   []string `json:"roots"`
	}{Version: scan.ConfigVersion, Roots: []string{dir}})
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	cfg, err := scan.ParseConfig(raw)
	if err != nil {
		t.Fatalf("scan.ParseConfig(%q): %v", dir, err)
	}
	return cfg.Roots[0]
}

func openTestSearchDB(t *testing.T, rootDirs ...string) *db.DB {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "state", "tenkyu.db")
	var guardRoots []pathguard.Path
	for _, dir := range rootDirs {
		parsed := parseTestRoot(t, dir)
		guardRoots = append(guardRoots, pathguard.Path{
			Path:        parsed.Path,
			Environment: pathguard.Environment(parsed.Environment),
			Key:         parsed.Key,
		})
	}
	database, err := db.Open(context.Background(), dbPath, db.Options{RegisteredRoots: guardRoots})
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() {
		_ = database.Close()
	})
	return database
}

func writeFixtureFile(t *testing.T, path, content string, mtime time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if err := os.Chtimes(path, mtime, mtime); err != nil {
		t.Fatalf("Chtimes: %v", err)
	}
}

func TestSEARCH02IntegrationUpdateDeleteAndOffline(t *testing.T) {
	ctx := context.Background()
	rootDir := t.TempDir()
	mtime1 := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)

	writeFixtureFile(t, filepath.Join(rootDir, ".reifu.jsonc"), `{"project":{"name":"alpha-proj"}}`, mtime1)
	specPath := filepath.Join(rootDir, "docs", "progress.md")
	writeFixtureFile(t, specPath, "# 計画\n\n開発進捗表の記録\n", mtime1)

	storeDB := openTestSearchDB(t, rootDir)
	indexStore := scan.NewSQLiteIndexStore(storeDB)
	root := parseTestRoot(t, rootDir)
	clock := &fixedClock{now: mtime1}
	opener := scan.NewFSRootOpener(scan.FSRootOpenerOptions{})

	res1, err := scan.DiscoverAndSyncRoot(ctx, root, opener, indexStore, scan.DiscoverOptions{Clock: clock}, scan.SyncOptions{Clock: clock})
	if err != nil || res1.State != scan.ScanStateReady {
		t.Fatalf("initial sync = %+v, err=%v", res1, err)
	}

	svc := NewService(NewSQLiteRepository(storeDB), ServiceOptions{})

	// 1. Search with 2-char and 3-char Japanese substrings.
	for _, query := range []string{"進捗", "進捗表"} {
		resp, err := svc.Search(ctx, query)
		if err != nil {
			t.Fatalf("Search(%q): %v", query, err)
		}
		if len(resp.Results) != 1 {
			t.Fatalf("Search(%q) len = %d, want 1", query, len(resp.Results))
		}
		hit := resp.Results[0]
		if hit.ProjectName != "alpha-proj" || hit.RelativePath != "docs/progress.md" || hit.MatchLine != 3 || hit.RootScanState != scan.ScanStateReady {
			t.Fatalf("Search(%q) unexpected hit: %+v", query, hit)
		}
	}

	// 2. Update file so 進捗/進捗表 disappear and 設計一覧表 appears.
	mtime2 := mtime1.Add(time.Minute)
	clock.now = mtime2
	writeFixtureFile(t, specPath, "# 計画\n\n設計一覧表へ変更\n", mtime2)
	res2, err := scan.DiscoverAndSyncRoot(ctx, root, opener, indexStore, scan.DiscoverOptions{Clock: clock}, scan.SyncOptions{Clock: clock})
	if err != nil || res2.State != scan.ScanStateReady {
		t.Fatalf("update sync = %+v, err=%v", res2, err)
	}
	for _, gone := range []string{"進捗", "進捗表"} {
		resp, err := svc.Search(ctx, gone)
		if err != nil {
			t.Fatalf("Search(%q) after update: %v", gone, err)
		}
		if len(resp.Results) != 0 {
			t.Fatalf("Search(%q) after update len = %d, want 0", gone, len(resp.Results))
		}
	}
	for _, added := range []string{"設計", "設計一覧"} {
		resp, err := svc.Search(ctx, added)
		if err != nil {
			t.Fatalf("Search(%q) after update: %v", added, err)
		}
		if len(resp.Results) != 1 || resp.Results[0].MatchLine != 3 {
			t.Fatalf("Search(%q) after update = %+v", added, resp.Results)
		}
	}

	// 3. Re-add 開発進捗表, transition root to offline, and verify offline index remains searchable.
	mtime3 := mtime2.Add(time.Minute)
	clock.now = mtime3
	writeFixtureFile(t, specPath, "# 計画\n\n開発進捗表を復旧\n", mtime3)
	if _, err := scan.DiscoverAndSyncRoot(ctx, root, opener, indexStore, scan.DiscoverOptions{Clock: clock}, scan.SyncOptions{Clock: clock}); err != nil {
		t.Fatalf("restore sync: %v", err)
	}
	resOffline, err := scan.DiscoverAndSyncRoot(
		ctx,
		root,
		failingRootOpener{err: os.ErrNotExist},
		indexStore,
		scan.DiscoverOptions{Clock: clock},
		scan.SyncOptions{Clock: clock},
	)
	if err != nil || resOffline.State != scan.ScanStateOffline {
		t.Fatalf("offline sync = %+v, err=%v", resOffline, err)
	}
	for _, query := range []string{"進捗", "進捗表"} {
		resp, err := svc.Search(ctx, query)
		if err != nil {
			t.Fatalf("Search(%q) while offline: %v", query, err)
		}
		if len(resp.Results) != 1 || resp.Results[0].RootScanState != scan.ScanStateOffline {
			t.Fatalf("Search(%q) while offline = %+v", query, resp.Results)
		}
	}

	// 4. Delete document and re-sync -> FTS5 and documents rows are removed.
	if err := os.Remove(specPath); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	res4, err := scan.DiscoverAndSyncRoot(ctx, root, opener, indexStore, scan.DiscoverOptions{Clock: clock}, scan.SyncOptions{Clock: clock})
	if err != nil || res4.State != scan.ScanStateReady {
		t.Fatalf("delete sync = %+v, err=%v", res4, err)
	}
	for _, query := range []string{"進捗", "進捗表"} {
		resp, err := svc.Search(ctx, query)
		if err != nil {
			t.Fatalf("Search(%q) after delete: %v", query, err)
		}
		if len(resp.Results) != 0 {
			t.Fatalf("Search(%q) after delete len = %d, want 0", query, len(resp.Results))
		}
	}
}

func TestSEARCH04OrderingAndLimitCounts49_50_51(t *testing.T) {
	ctx := context.Background()
	type docSpec struct {
		projectID   string
		projectName string
		relPath     string
		docID       int64
	}

	for _, count := range []int{49, 50, 51} {
		t.Run(fmt.Sprintf("count_%d", count), func(t *testing.T) {
			storeDB := openTestSearchDB(t)
			sqlDB := storeDB.SQL()

			if _, err := sqlDB.ExecContext(ctx, `INSERT INTO roots (id, path_key, display_path, environment, scan_state) VALUES (1, 'd:\\projects', 'D:\\projects', 'windows', 'ready')`); err != nil {
				t.Fatalf("insert root: %v", err)
			}

			// Insert projects in reverse order so insertion order differs from canonical sort order.
			projectNames := []string{"zeta", "alpha", "mu"}
			for i, name := range projectNames {
				pid := fmt.Sprintf("%032x", i+1)
				if _, err := sqlDB.ExecContext(
					ctx,
					`INSERT INTO projects (id, root_id, path_key, root_path, name, indexed_at) VALUES (?, 1, ?, ?, ?, '2026-12-13T00:00:00Z')`,
					pid,
					"d:\\projects\\"+name,
					"D:\\projects\\"+name,
					name,
				); err != nil {
					t.Fatalf("insert project: %v", err)
				}
				if _, err := sqlDB.ExecContext(
					ctx,
					`INSERT INTO worktrees (project_id, name, path_key, root_path, is_representative) VALUES (?, '', ?, ?, 1)`,
					pid,
					"d:\\projects\\"+name,
					"D:\\projects\\"+name,
				); err != nil {
					t.Fatalf("insert worktree: %v", err)
				}
			}

			specs := make([]docSpec, 0, count)
			for i := 0; i < count; i++ {
				pIdx := (count - 1 - i) % len(projectNames)
				pid := fmt.Sprintf("%032x", pIdx+1)
				name := projectNames[pIdx]
				rel := fmt.Sprintf("docs/%03d.md", count-i)
				res, err := sqlDB.ExecContext(
					ctx,
					`INSERT INTO documents (project_id, worktree_id, relative_path, mtime_ns, size, revision, body, headings_json) VALUES (?, (SELECT id FROM worktrees WHERE project_id = ? AND is_representative = 1), ?, 1, 32, 'rev', ?, '[]')`,
					pid,
					pid,
					rel,
					fmt.Sprintf("# 見出し\n\n第%d件 開発進捗表\n", i),
				)
				if err != nil {
					t.Fatalf("insert doc %d: %v", i, err)
				}
				docID, err := res.LastInsertId()
				if err != nil {
					t.Fatalf("LastInsertId: %v", err)
				}
				specs = append(specs, docSpec{
					projectID:   pid,
					projectName: name,
					relPath:     rel,
					docID:       docID,
				})
			}

			sort.Slice(specs, func(i, j int) bool {
				if specs[i].projectName != specs[j].projectName {
					return specs[i].projectName < specs[j].projectName
				}
				if specs[i].relPath != specs[j].relPath {
					return specs[i].relPath < specs[j].relPath
				}
				return specs[i].docID < specs[j].docID
			})

			wantLen := count
			if wantLen > MaxSearchResults {
				wantLen = MaxSearchResults
			}
			svc := NewService(NewSQLiteRepository(storeDB), ServiceOptions{})

			for _, query := range []string{"進捗", "進捗表"} {
				resp, err := svc.Search(ctx, query)
				if err != nil {
					t.Fatalf("Search(%q): %v", query, err)
				}
				if len(resp.Results) != wantLen {
					t.Fatalf("Search(%q) len = %d, want %d", query, len(resp.Results), wantLen)
				}
				for idx, got := range resp.Results {
					want := specs[idx]
					if got.DocumentID != want.docID || got.ProjectName != want.projectName || got.RelativePath != want.relPath {
						t.Fatalf("Search(%q)[%d] = %+v, want %+v", query, idx, got, want)
					}
				}
			}
		})
	}
}
