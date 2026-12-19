package db_test

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"tenkyu/internal/shared/db"
)

func openV1WithData(t *testing.T, dbPath string) {
	t.Helper()
	ctx := context.Background()
	store, err := db.Open(ctx, dbPath, db.Options{Migrations: db.DefaultMigrations()[:1]})
	if err != nil {
		t.Fatalf("Open v1: %v", err)
	}
	defer func() { _ = store.Close() }()
	if v, err := store.SchemaVersion(ctx); err != nil || v != 1 {
		t.Fatalf("v1 SchemaVersion = %d, %v", v, err)
	}
	err = store.WithTx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		stmts := []string{
			`INSERT INTO roots (id, path_key, display_path, environment, scan_state) VALUES (1, 'd:\projects', 'D:\projects', 'windows', 'ready')`,
			`INSERT INTO projects (id, root_id, path_key, root_path, name, git_branch, indexed_at) VALUES ('p1', 1, 'd:\projects\demo', 'D:\projects\demo', 'demo', 'main', '2026-12-13T00:00:00Z')`,
			`INSERT INTO documents (id, project_id, relative_path, mtime_ns, size, revision, body) VALUES (1, 'p1', 'SPEC.md', 1, 10, 'rev', 'v1本文 AlphaBeta')`,
			`INSERT INTO tasks (document_id, marker_offset, label, done) VALUES (1, 0, 'item', 0)`,
			`INSERT INTO pending_updates (document_id) VALUES (1)`,
		}
		for _, stmt := range stmts {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("seed v1: %v", err)
	}
}

func TestMigrateV1ToV2(t *testing.T) {
	ctx := context.Background()

	t.Run("v1 index is rebuilt empty as v2 and FTS triggers work", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "v1.db")
		openV1WithData(t, dbPath)

		store, err := db.Open(ctx, dbPath, db.Options{Migrations: db.DefaultMigrations()[:2]})
		if err != nil {
			t.Fatalf("Open v2: %v", err)
		}
		defer func() { _ = store.Close() }()
		if v, err := store.SchemaVersion(ctx); err != nil || v != 2 {
			t.Fatalf("SchemaVersion = %d, %v; want 2", v, err)
		}
		for _, table := range []string{"roots", "projects", "worktrees", "documents", "tasks", "pending_updates"} {
			assertRowCount(t, store.SQL(), table, 0)
		}
		if got := countFTSMatches(t, store.SQL(), "AlphaBeta"); got != 0 {
			t.Fatalf("FTS still has v1 rows: %d", got)
		}
		var hasGitCol int
		if err := store.SQL().QueryRowContext(ctx,
			`SELECT COUNT(*) FROM pragma_table_info('projects') WHERE name = 'git_branch'`,
		).Scan(&hasGitCol); err != nil {
			t.Fatal(err)
		}
		if hasGitCol != 0 {
			t.Fatal("projects.git_branch should move to worktrees in v2")
		}

		seedSampleData(t, store)
		if got := countFTSMatches(t, store.SQL(), "進捗表"); got != 1 {
			t.Fatalf("FTS insert trigger: matches = %d, want 1", got)
		}
		if _, err := store.SQL().ExecContext(ctx, `UPDATE documents SET body = 'GammaDelta'`); err != nil {
			t.Fatal(err)
		}
		if countFTSMatches(t, store.SQL(), "進捗表") != 0 || countFTSMatches(t, store.SQL(), "GammaDelta") != 1 {
			t.Fatal("FTS update trigger did not replace body")
		}
		if _, err := store.SQL().ExecContext(ctx, `DELETE FROM worktrees`); err != nil {
			t.Fatal(err)
		}
		if countFTSMatches(t, store.SQL(), "GammaDelta") != 0 {
			t.Fatal("FTS delete trigger did not run on worktree cascade")
		}
		assertRowCount(t, store.SQL(), "documents", 0)
		assertRowCount(t, store.SQL(), "tasks", 0)
		assertRowCount(t, store.SQL(), "pending_updates", 0)
	})

	t.Run("failure during v2 migration leaves v1 intact", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "v1-fail.db")
		openV1WithData(t, dbPath)

		errInjected := errors.New("injected v2 failure")
		v2 := db.DefaultMigrations()[1]
		failing := db.Migration{
			Version: v2.Version,
			Name:    v2.Name,
			Up: func(ctx context.Context, tx *sql.Tx) error {
				if err := v2.Up(ctx, tx); err != nil {
					return err
				}
				return errInjected
			},
		}
		migrations := []db.Migration{db.DefaultMigrations()[0], failing}
		if _, err := db.Open(ctx, dbPath, db.Options{Migrations: migrations}); !errors.Is(err, errInjected) {
			t.Fatalf("Open got %v, want injected failure", err)
		}

		store, err := db.Open(ctx, dbPath, db.Options{Migrations: db.DefaultMigrations()[:1]})
		if err != nil {
			t.Fatalf("reopen v1: %v", err)
		}
		defer func() { _ = store.Close() }()
		if v, err := store.SchemaVersion(ctx); err != nil || v != 1 {
			t.Fatalf("SchemaVersion = %d, %v; want 1", v, err)
		}
		assertRowCount(t, store.SQL(), "projects", 1)
		assertRowCount(t, store.SQL(), "documents", 1)
		assertRowCount(t, store.SQL(), "tasks", 1)
		assertRowCount(t, store.SQL(), "pending_updates", 1)
		var worktreesTables int
		if err := store.SQL().QueryRowContext(ctx,
			`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'worktrees'`,
		).Scan(&worktreesTables); err != nil {
			t.Fatal(err)
		}
		if worktreesTables != 0 {
			t.Fatal("worktrees table persisted after rollback")
		}
		if got := countFTSMatches(t, store.SQL(), "AlphaBeta"); got != 1 {
			t.Fatalf("v1 FTS matches = %d, want 1", got)
		}
	})
}

func openV2WithData(t *testing.T, dbPath string) {
	t.Helper()
	ctx := context.Background()
	store, err := db.Open(ctx, dbPath, db.Options{Migrations: db.DefaultMigrations()[:2]})
	if err != nil {
		t.Fatalf("Open v2: %v", err)
	}
	defer func() { _ = store.Close() }()
	if v, err := store.SchemaVersion(ctx); err != nil || v != 2 {
		t.Fatalf("v2 SchemaVersion = %d, %v", v, err)
	}
	err = store.WithTx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		stmts := []string{
			`INSERT INTO roots (id, path_key, display_path, environment, scan_state) VALUES (1, 'd:\projects', 'D:\projects', 'windows', 'ready')`,
			`INSERT INTO projects (id, root_id, path_key, root_path, name, indexed_at) VALUES ('p1', 1, 'd:\projects\demo', 'D:\projects\demo', 'demo', '2026-12-17T00:00:00Z')`,
			`INSERT INTO worktrees (id, project_id, name, path_key, root_path, is_representative) VALUES (1, 'p1', '', 'd:\projects\demo', 'D:\projects\demo', 1)`,
			`INSERT INTO documents (id, project_id, worktree_id, relative_path, mtime_ns, size, revision, body) VALUES (1, 'p1', 1, 'SPEC.md', 1, 10, 'rev', 'v2本文 AlphaBeta')`,
			`INSERT INTO tasks (document_id, marker_offset, label, done) VALUES (1, 0, 'item', 0)`,
			`INSERT INTO pending_updates (document_id) VALUES (1)`,
		}
		for _, stmt := range stmts {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("seed v2: %v", err)
	}
}

func columnExists(t *testing.T, sqlDB *sql.DB, table, column string) bool {
	t.Helper()
	var n int
	if err := sqlDB.QueryRow(`SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = ?`, table, column).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n == 1
}

func TestMigrateV2ToV3(t *testing.T) {
	ctx := context.Background()

	t.Run("v2 index is rebuilt empty as v3 with phase, preset and origin columns", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "v2.db")
		openV2WithData(t, dbPath)

		store, err := db.Open(ctx, dbPath, db.Options{Migrations: db.DefaultMigrations()[:3]})
		if err != nil {
			t.Fatalf("Open v3: %v", err)
		}
		defer func() { _ = store.Close() }()
		if v, err := store.SchemaVersion(ctx); err != nil || v != 3 {
			t.Fatalf("SchemaVersion = %d, %v; want 3", v, err)
		}
		for _, table := range []string{"roots", "projects", "worktrees", "documents", "tasks", "pending_updates"} {
			assertRowCount(t, store.SQL(), table, 0)
		}
		if got := countFTSMatches(t, store.SQL(), "AlphaBeta"); got != 0 {
			t.Fatalf("FTS still has v2 rows: %d", got)
		}
		for _, col := range [][2]string{
			{"projects", "preset"}, {"projects", "origin_url"},
			{"worktrees", "phases_total"}, {"worktrees", "phases_completed"}, {"worktrees", "phases_stamp"},
		} {
			if !columnExists(t, store.SQL(), col[0], col[1]) {
				t.Fatalf("%s.%s missing in v3", col[0], col[1])
			}
		}

		seedSampleData(t, store)
		var preset string
		var origin sql.NullString
		if err := store.SQL().QueryRowContext(ctx, `SELECT preset, origin_url FROM projects LIMIT 1`).Scan(&preset, &origin); err != nil {
			t.Fatal(err)
		}
		if preset != "" || origin.Valid {
			t.Fatalf("defaults preset=%q origin=%v; want empty and NULL", preset, origin)
		}
		if got := countFTSMatches(t, store.SQL(), "進捗表"); got != 1 {
			t.Fatalf("FTS insert trigger: matches = %d, want 1", got)
		}
	})

	t.Run("failure during v3 migration leaves v2 intact", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "v2-fail.db")
		openV2WithData(t, dbPath)

		errInjected := errors.New("injected v3 failure")
		defaults := db.DefaultMigrations()
		v3 := defaults[2]
		failing := db.Migration{
			Version: v3.Version,
			Name:    v3.Name,
			Up: func(ctx context.Context, tx *sql.Tx) error {
				if err := v3.Up(ctx, tx); err != nil {
					return err
				}
				return errInjected
			},
		}
		migrations := []db.Migration{defaults[0], defaults[1], failing}
		if _, err := db.Open(ctx, dbPath, db.Options{Migrations: migrations}); !errors.Is(err, errInjected) {
			t.Fatalf("Open got %v, want injected failure", err)
		}

		store, err := db.Open(ctx, dbPath, db.Options{Migrations: db.DefaultMigrations()[:2]})
		if err != nil {
			t.Fatalf("reopen v2: %v", err)
		}
		defer func() { _ = store.Close() }()
		if v, err := store.SchemaVersion(ctx); err != nil || v != 2 {
			t.Fatalf("SchemaVersion = %d, %v; want 2", v, err)
		}
		for _, table := range []string{"projects", "worktrees", "documents", "tasks", "pending_updates"} {
			assertRowCount(t, store.SQL(), table, 1)
		}
		if columnExists(t, store.SQL(), "projects", "preset") {
			t.Fatal("v3 columns persisted after rollback")
		}
		if got := countFTSMatches(t, store.SQL(), "AlphaBeta"); got != 1 {
			t.Fatalf("v2 FTS matches = %d, want 1", got)
		}
	})
}

func openV3WithData(t *testing.T, dbPath string) {
	t.Helper()
	ctx := context.Background()
	store, err := db.Open(ctx, dbPath, db.Options{Migrations: db.DefaultMigrations()[:3]})
	if err != nil {
		t.Fatalf("Open v3: %v", err)
	}
	defer func() { _ = store.Close() }()
	if v, err := store.SchemaVersion(ctx); err != nil || v != 3 {
		t.Fatalf("v3 SchemaVersion = %d, %v", v, err)
	}
	err = store.WithTx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		stmts := []string{
			`INSERT INTO roots (id, path_key, display_path, environment, scan_state) VALUES (1, 'd:\projects', 'D:\projects', 'windows', 'ready')`,
			`INSERT INTO projects (id, root_id, path_key, root_path, name, preset, indexed_at) VALUES ('p1', 1, 'd:\projects\demo', 'D:\projects\demo', 'demo', 'minimal', '2026-12-18T00:00:00Z')`,
			`INSERT INTO worktrees (id, project_id, name, path_key, root_path, is_representative, phases_total) VALUES (1, 'p1', '', 'd:\projects\demo', 'D:\projects\demo', 1, 3)`,
			`INSERT INTO documents (id, project_id, worktree_id, relative_path, mtime_ns, size, revision, body) VALUES (1, 'p1', 1, 'README.md', 1, 10, 'rev', 'v3本文 AlphaBeta')`,
			`INSERT INTO tasks (document_id, marker_offset, label, done) VALUES (1, 0, 'item', 0)`,
			`INSERT INTO pending_updates (document_id) VALUES (1)`,
		}
		for _, stmt := range stmts {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("seed v3: %v", err)
	}
}

func TestMigrateV3ToV4(t *testing.T) {
	ctx := context.Background()
	indexTables := []string{"roots", "projects", "worktrees", "documents", "tasks", "pending_updates", "images", "document_images"}

	t.Run("v3 index is rebuilt empty as v4 with image tables", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "v3.db")
		openV3WithData(t, dbPath)

		store, err := db.Open(ctx, dbPath, db.Options{})
		if err != nil {
			t.Fatalf("Open v4: %v", err)
		}
		defer func() { _ = store.Close() }()
		if v, err := store.SchemaVersion(ctx); err != nil || v != 4 {
			t.Fatalf("SchemaVersion = %d, %v; want 4", v, err)
		}
		for _, table := range indexTables {
			assertRowCount(t, store.SQL(), table, 0)
		}
		if got := countFTSMatches(t, store.SQL(), "AlphaBeta"); got != 0 {
			t.Fatalf("FTS still has v3 rows: %d", got)
		}
		for _, col := range [][2]string{
			{"worktrees", "icon_image_id"}, {"worktrees", "banner_image_id"}, {"worktrees", "phases_total"},
			{"images", "rel_path"}, {"document_images", "ord"}, {"projects", "origin_url"},
		} {
			if !columnExists(t, store.SQL(), col[0], col[1]) {
				t.Fatalf("%s.%s missing in v4", col[0], col[1])
			}
		}

		seedSampleData(t, store)
		stmts := []string{
			`INSERT INTO images (id, worktree_id, rel_path) SELECT 10, id, 'docs/banner.png' FROM worktrees LIMIT 1`,
			`UPDATE worktrees SET icon_image_id = 10, banner_image_id = 10`,
			`INSERT INTO document_images (document_id, image_id, ord) SELECT id, 10, 0 FROM documents LIMIT 1`,
		}
		for _, stmt := range stmts {
			if _, err := store.SQL().ExecContext(ctx, stmt); err != nil {
				t.Fatalf("%s: %v", stmt, err)
			}
		}
		if _, err := store.SQL().ExecContext(ctx, `INSERT INTO images (worktree_id, rel_path) SELECT worktree_id, rel_path FROM images`); err == nil {
			t.Fatal("duplicate (worktree_id, rel_path) was accepted")
		}
		if _, err := store.SQL().ExecContext(ctx, `DELETE FROM images WHERE id = 10`); err != nil {
			t.Fatal(err)
		}
		assertRowCount(t, store.SQL(), "document_images", 0)
		var icon sql.NullInt64
		if err := store.SQL().QueryRowContext(ctx, `SELECT icon_image_id FROM worktrees LIMIT 1`).Scan(&icon); err != nil {
			t.Fatal(err)
		}
		if icon.Valid {
			t.Fatalf("icon_image_id = %v after image delete; want NULL", icon)
		}
		if _, err := store.SQL().ExecContext(ctx, `DELETE FROM worktrees`); err != nil {
			t.Fatalf("delete worktrees with images: %v", err)
		}
	})

	t.Run("failure during v4 migration leaves v3 intact", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "v3-fail.db")
		openV3WithData(t, dbPath)

		errInjected := errors.New("injected v4 failure")
		defaults := db.DefaultMigrations()
		v4 := defaults[3]
		failing := db.Migration{
			Version: v4.Version,
			Name:    v4.Name,
			Up: func(ctx context.Context, tx *sql.Tx) error {
				if err := v4.Up(ctx, tx); err != nil {
					return err
				}
				return errInjected
			},
		}
		migrations := []db.Migration{defaults[0], defaults[1], defaults[2], failing}
		if _, err := db.Open(ctx, dbPath, db.Options{Migrations: migrations}); !errors.Is(err, errInjected) {
			t.Fatalf("Open got %v, want injected failure", err)
		}

		store, err := db.Open(ctx, dbPath, db.Options{Migrations: db.DefaultMigrations()[:3]})
		if err != nil {
			t.Fatalf("reopen v3: %v", err)
		}
		defer func() { _ = store.Close() }()
		if v, err := store.SchemaVersion(ctx); err != nil || v != 3 {
			t.Fatalf("SchemaVersion = %d, %v; want 3", v, err)
		}
		for _, table := range []string{"projects", "worktrees", "documents", "tasks", "pending_updates"} {
			assertRowCount(t, store.SQL(), table, 1)
		}
		if columnExists(t, store.SQL(), "worktrees", "icon_image_id") || columnExists(t, store.SQL(), "images", "rel_path") {
			t.Fatal("v4 schema persisted after rollback")
		}
		if got := countFTSMatches(t, store.SQL(), "AlphaBeta"); got != 1 {
			t.Fatalf("v3 FTS matches = %d, want 1", got)
		}
	})
}
