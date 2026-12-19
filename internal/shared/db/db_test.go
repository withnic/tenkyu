package db_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tenkyu/internal/shared/db"
	"tenkyu/internal/shared/pathguard"
)

const futureVersion = db.CurrentSchemaVersion + 1

func TestDB01VersionHandling(t *testing.T) {
	ctx := context.Background()
	defaults := db.DefaultMigrations()

	t.Run("plan version 0 applies all migrations up to current", func(t *testing.T) {
		pending, err := db.PlanMigrations(0, defaults)
		if err != nil {
			t.Fatalf("PlanMigrations(0): %v", err)
		}
		if len(pending) != len(defaults) || pending[0].Version != 1 || pending[len(pending)-1].Version != db.CurrentSchemaVersion {
			t.Fatalf("got pending %+v, want v1..v%d", pending, db.CurrentSchemaVersion)
		}
	})

	t.Run("plan current version is no-op", func(t *testing.T) {
		pending, err := db.PlanMigrations(db.CurrentSchemaVersion, defaults)
		if err != nil {
			t.Fatalf("PlanMigrations(%d): %v", db.CurrentSchemaVersion, err)
		}
		if len(pending) != 0 {
			t.Fatalf("got %d pending migrations, want 0", len(pending))
		}
	})

	t.Run("plan unknown newer version fails", func(t *testing.T) {
		_, err := db.PlanMigrations(futureVersion, defaults)
		if !errors.Is(err, db.ErrUnsupportedSchemaVersion) {
			t.Fatalf("got error %v, want ErrUnsupportedSchemaVersion", err)
		}
		var unsupported *db.UnsupportedVersionError
		if !errors.As(err, &unsupported) {
			t.Fatalf("error %T is not *UnsupportedVersionError", err)
		}
		if unsupported.Current != futureVersion || unsupported.Supported != db.CurrentSchemaVersion {
			t.Fatalf("got %+v, want Current=%d Supported=%d", unsupported, futureVersion, db.CurrentSchemaVersion)
		}
		if !strings.Contains(err.Error(), "newer") {
			t.Fatalf("unexpected message %q", err.Error())
		}
	})

	t.Run("plan negative version fails", func(t *testing.T) {
		_, err := db.PlanMigrations(-1, defaults)
		if !errors.Is(err, db.ErrInvalidSchemaVersion) {
			t.Fatalf("got error %v, want ErrInvalidSchemaVersion", err)
		}
	})

	t.Run("plan invalid migration lists fail", func(t *testing.T) {
		noop := func(context.Context, *sql.Tx) error { return nil }
		cases := []struct {
			name       string
			migrations []db.Migration
		}{
			{name: "empty", migrations: nil},
			{name: "zero version", migrations: []db.Migration{{Version: 0, Name: "bad", Up: noop}}},
			{name: "duplicate version", migrations: []db.Migration{{Version: 1, Name: "a", Up: noop}, {Version: 1, Name: "b", Up: noop}}},
			{name: "descending version", migrations: []db.Migration{{Version: 2, Name: "a", Up: noop}, {Version: 1, Name: "b", Up: noop}}},
			{name: "nil up", migrations: []db.Migration{{Version: 1, Name: "nil", Up: nil}}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if _, err := db.PlanMigrations(0, tc.migrations); !errors.Is(err, db.ErrInvalidMigrations) {
					t.Fatalf("got error %v, want ErrInvalidMigrations", err)
				}
			})
		}
	})

	t.Run("reopen DB with newer user_version rejects without modifying version", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "future.db")
		store, err := db.Open(ctx, dbPath, db.Options{})
		if err != nil {
			t.Fatalf("initial Open: %v", err)
		}
		if _, err := store.SQL().ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", futureVersion)); err != nil {
			t.Fatalf("set user_version=%d: %v", futureVersion, err)
		}
		if err := store.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}

		_, err = db.Open(ctx, dbPath, db.Options{})
		if !errors.Is(err, db.ErrUnsupportedSchemaVersion) {
			t.Fatalf("reopen got error %v, want ErrUnsupportedSchemaVersion", err)
		}

		raw, err := sql.Open("sqlite", dbPath)
		if err != nil {
			t.Fatalf("raw sql.Open: %v", err)
		}
		defer func() { _ = raw.Close() }()
		var version int
		if err := raw.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
			t.Fatalf("read raw user_version: %v", err)
		}
		if version != futureVersion {
			t.Fatalf("user_version became %d, want %d", version, futureVersion)
		}
	})
}

func TestDB02LifecycleFTSAndRollback(t *testing.T) {
	ctx := context.Background()

	t.Run("create reopen FTS sync and cascade delete", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "tenkyu.db")
		store, err := db.Open(ctx, dbPath, db.Options{})
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		defer func() { _ = store.Close() }()

		version, err := store.SchemaVersion(ctx)
		if err != nil {
			t.Fatalf("SchemaVersion: %v", err)
		}
		if version != db.CurrentSchemaVersion {
			t.Fatalf("got user_version %d, want %d", version, db.CurrentSchemaVersion)
		}

		var fk int
		if err := store.SQL().QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&fk); err != nil {
			t.Fatalf("PRAGMA foreign_keys: %v", err)
		}
		if fk != 1 {
			t.Fatalf("foreign_keys = %d, want 1", fk)
		}

		var journalMode string
		if err := store.SQL().QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&journalMode); err != nil {
			t.Fatalf("PRAGMA journal_mode: %v", err)
		}
		if !strings.EqualFold(journalMode, "wal") {
			t.Fatalf("journal_mode = %q, want wal", journalMode)
		}

		assertSQLiteObjectsExist(t, store.SQL(), "table", []string{
			"roots", "projects", "worktrees", "documents", "tasks", "pending_updates", "documents_fts",
		})
		assertSQLiteObjectsExist(t, store.SQL(), "trigger", []string{
			"documents_ai", "documents_ad", "documents_au",
		})
		assertSQLiteObjectsExist(t, store.SQL(), "index", []string{
			"idx_projects_root_id", "idx_documents_project_id", "idx_documents_worktree_id",
			"idx_worktrees_project_id", "idx_worktrees_representative",
		})

		seedSampleData(t, store)
		if err := store.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}

		reopened, err := db.Open(ctx, dbPath, db.Options{})
		if err != nil {
			t.Fatalf("reopen: %v", err)
		}
		defer func() { _ = reopened.Close() }()

		if got := countFTSMatches(t, reopened.SQL(), "進捗表"); got != 1 {
			t.Fatalf("FTS match count for 進捗表 = %d, want 1", got)
		}
		if got := countFTSMatches(t, reopened.SQL(), "Alpha"); got != 1 {
			t.Fatalf("FTS match count for Alpha = %d, want 1", got)
		}
		if got := countFTSMatches(t, reopened.SQL(), "alpha"); got != 0 {
			t.Fatalf("FTS match count for lowercase alpha = %d, want 0 (case_sensitive=1)", got)
		}

		// Update document body and verify trigger removes old trigram and adds new.
		if _, err := reopened.SQL().ExecContext(ctx,
			`UPDATE documents SET body = ? WHERE relative_path = ?`,
			"# 更新後タイトル\nBetaGamma 仕様書", "SPEC.md",
		); err != nil {
			t.Fatalf("update document: %v", err)
		}
		if got := countFTSMatches(t, reopened.SQL(), "進捗表"); got != 0 {
			t.Fatalf("FTS match count for old phrase after update = %d, want 0", got)
		}
		if got := countFTSMatches(t, reopened.SQL(), "BetaGamma"); got != 1 {
			t.Fatalf("FTS match count for new phrase after update = %d, want 1", got)
		}

		// Direct delete of document removes FTS entry, task, and pending_updates.
		if _, err := reopened.SQL().ExecContext(ctx, `DELETE FROM documents WHERE relative_path = ?`, "SPEC.md"); err != nil {
			t.Fatalf("delete document: %v", err)
		}
		if got := countFTSMatches(t, reopened.SQL(), "BetaGamma"); got != 0 {
			t.Fatalf("FTS match count after direct delete = %d, want 0", got)
		}
		assertRowCount(t, reopened.SQL(), "tasks", 0)
		assertRowCount(t, reopened.SQL(), "pending_updates", 0)

		// Re-insert second document and test cascade delete from root -> project -> document -> FTS/tasks.
		seedDocument(t, reopened.SQL(), "proj-1", 1, "CORE.md", "全社共通ルール AlphaBeta", 10, "todo")
		if got := countFTSMatches(t, reopened.SQL(), "Alpha"); got != 1 {
			t.Fatalf("FTS match count before cascade = %d, want 1", got)
		}
		if _, err := reopened.SQL().ExecContext(ctx, `DELETE FROM roots WHERE path_key = ?`, `d:\projects`); err != nil {
			t.Fatalf("delete root: %v", err)
		}
		if got := countFTSMatches(t, reopened.SQL(), "Alpha"); got != 0 {
			t.Fatalf("FTS match count after cascade delete = %d, want 0", got)
		}
		assertRowCount(t, reopened.SQL(), "projects", 0)
		assertRowCount(t, reopened.SQL(), "documents", 0)
		assertRowCount(t, reopened.SQL(), "tasks", 0)
	})

	t.Run("failed next migration rolls back DDL row changes FTS and user_version", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "rollback.db")
		store, err := db.Open(ctx, dbPath, db.Options{})
		if err != nil {
			t.Fatalf("Open v1: %v", err)
		}
		seedSampleData(t, store)
		if err := store.Close(); err != nil {
			t.Fatalf("Close v1: %v", err)
		}

		errInjected := errors.New("injected next migration failure")
		migrations := append(db.DefaultMigrations(), db.Migration{
			Version: futureVersion,
			Name:    "failing_next",
			Up: func(ctx context.Context, tx *sql.Tx) error {
				if _, err := tx.ExecContext(ctx, `CREATE TABLE v2_temp (id INTEGER PRIMARY KEY, note TEXT)`); err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, `ALTER TABLE roots ADD COLUMN v2_col TEXT`); err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, `INSERT INTO v2_temp (id, note) VALUES (1, 'temp')`); err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, `UPDATE documents SET body = '変更後データ'`); err != nil {
					return err
				}
				return errInjected
			},
		})

		if _, err := db.Open(ctx, dbPath, db.Options{Migrations: migrations}); !errors.Is(err, errInjected) {
			t.Fatalf("Open with failing v2 got %v, want %v", err, errInjected)
		}

		reopened, err := db.Open(ctx, dbPath, db.Options{})
		if err != nil {
			t.Fatalf("reopen after failed migration: %v", err)
		}
		defer func() { _ = reopened.Close() }()

		version, err := reopened.SchemaVersion(ctx)
		if err != nil {
			t.Fatalf("SchemaVersion: %v", err)
		}
		if version != db.CurrentSchemaVersion {
			t.Fatalf("user_version after rollback = %d, want %d", version, db.CurrentSchemaVersion)
		}

		var tempCount int
		if err := reopened.SQL().QueryRowContext(ctx,
			`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'v2_temp'`,
		).Scan(&tempCount); err != nil {
			t.Fatalf("check v2_temp: %v", err)
		}
		if tempCount != 0 {
			t.Fatalf("v2_temp table persisted after rollback")
		}

		var hasV2Col int
		if err := reopened.SQL().QueryRowContext(ctx,
			`SELECT COUNT(*) FROM pragma_table_info('roots') WHERE name = 'v2_col'`,
		).Scan(&hasV2Col); err != nil {
			t.Fatalf("check pragma_table_info(roots): %v", err)
		}
		if hasV2Col != 0 {
			t.Fatalf("roots.v2_col persisted after rollback")
		}

		var body string
		if err := reopened.SQL().QueryRowContext(ctx,
			`SELECT body FROM documents WHERE relative_path = 'SPEC.md'`,
		).Scan(&body); err != nil {
			t.Fatalf("read document body: %v", err)
		}
		if !strings.Contains(body, "開発進捗表") {
			t.Fatalf("document body = %q, want original body", body)
		}

		if got := countFTSMatches(t, reopened.SQL(), "進捗表"); got != 1 {
			t.Fatalf("FTS match count for original phrase = %d, want 1", got)
		}
		if got := countFTSMatches(t, reopened.SQL(), "変更後データ"); got != 0 {
			t.Fatalf("FTS match count for rolled-back phrase = %d, want 0", got)
		}
		assertRowCount(t, reopened.SQL(), "roots", 1)
		assertRowCount(t, reopened.SQL(), "projects", 1)
		assertRowCount(t, reopened.SQL(), "worktrees", 1)
		assertRowCount(t, reopened.SQL(), "documents", 1)
		assertRowCount(t, reopened.SQL(), "tasks", 1)
		assertRowCount(t, reopened.SQL(), "pending_updates", 1)
	})
}

func TestDB03SecurityConstraintsAndPathBoundary(t *testing.T) {
	ctx := context.Background()

	t.Run("foreign keys and check constraints reject invalid rows", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "constraints.db")
		store, err := db.Open(ctx, dbPath, db.Options{})
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		defer func() { _ = store.Close() }()

		// Invalid foreign keys.
		if _, err := store.SQL().ExecContext(ctx,
			`INSERT INTO projects (id, root_id, path_key, root_path, name, indexed_at) VALUES ('p1', 999, 'd:\p1', 'D:\p1', 'p1', '2026-12-13T00:00:00Z')`,
		); err == nil {
			t.Fatal("expected foreign key failure for projects.root_id")
		}
		if _, err := store.SQL().ExecContext(ctx,
			`INSERT INTO documents (project_id, worktree_id, relative_path, mtime_ns, size, revision, body) VALUES ('missing', 999, 'CORE.md', 1, 1, 'rev', 'body')`,
		); err == nil {
			t.Fatal("expected foreign key failure for documents.project_id")
		}
		if _, err := store.SQL().ExecContext(ctx,
			`INSERT INTO worktrees (project_id, name, path_key, root_path, is_representative) VALUES ('missing', '', 'd:\missing', 'D:\missing', 1)`,
		); err == nil {
			t.Fatal("expected foreign key failure for worktrees.project_id")
		}
		if _, err := store.SQL().ExecContext(ctx,
			`INSERT INTO tasks (document_id, marker_offset, label, done) VALUES (999, 0, 'item', 0)`,
		); err == nil {
			t.Fatal("expected foreign key failure for tasks.document_id")
		}
		if _, err := store.SQL().ExecContext(ctx,
			`INSERT INTO pending_updates (document_id) VALUES (999)`,
		); err == nil {
			t.Fatal("expected foreign key failure for pending_updates.document_id")
		}

		// Seed valid parent chain to test CHECK constraints.
		seedSampleData(t, store)
		var docID int64
		if err := store.SQL().QueryRowContext(ctx, `SELECT id FROM documents WHERE relative_path = 'SPEC.md'`).Scan(&docID); err != nil {
			t.Fatalf("lookup docID: %v", err)
		}

		badTasks := []struct {
			name   string
			offset int
			done   any
		}{
			{name: "done -1", offset: 100, done: -1},
			{name: "done 2", offset: 101, done: 2},
			{name: "done NULL", offset: 102, done: nil},
			{name: "negative marker_offset", offset: -1, done: 0},
		}
		for _, tc := range badTasks {
			if _, err := store.SQL().ExecContext(ctx,
				`INSERT INTO tasks (document_id, marker_offset, label, done) VALUES (?, ?, 'bad', ?)`,
				docID, tc.offset, tc.done,
			); err == nil {
				t.Fatalf("expected CHECK failure for task %s", tc.name)
			}
		}

		if _, err := store.SQL().ExecContext(ctx,
			`INSERT INTO roots (path_key, display_path, environment, scan_state) VALUES ('d:\badenv', 'D:\badenv', 'linux', 'ready')`,
		); err == nil {
			t.Fatal("expected CHECK failure for roots.environment")
		}
		if _, err := store.SQL().ExecContext(ctx,
			`INSERT INTO roots (path_key, display_path, environment, scan_state) VALUES ('d:\badstate', 'D:\badstate', 'windows', 'broken')`,
		); err == nil {
			t.Fatal("expected CHECK failure for roots.scan_state")
		}
		if _, err := store.SQL().ExecContext(ctx,
			`INSERT INTO worktrees (project_id, name, path_key, root_path, is_representative, git_missing_reason) VALUES ('proj-1', 'w2', 'd:\p2', 'D:\p2', 0, 'other')`,
		); err == nil {
			t.Fatal("expected CHECK failure for worktrees.git_missing_reason")
		}
		if _, err := store.SQL().ExecContext(ctx,
			`INSERT INTO worktrees (project_id, name, path_key, root_path, is_representative) VALUES ('proj-1', 'w3', 'd:\p3', 'D:\p3', 2)`,
		); err == nil {
			t.Fatal("expected CHECK failure for worktrees.is_representative")
		}
		if _, err := store.SQL().ExecContext(ctx,
			`INSERT INTO worktrees (project_id, name, path_key, root_path, is_representative) VALUES ('proj-1', 'w4', 'd:\p4', 'D:\p4', 1)`,
		); err == nil {
			t.Fatal("expected unique failure for a second representative worktree")
		}
		if _, err := store.SQL().ExecContext(ctx,
			`INSERT INTO documents (project_id, worktree_id, relative_path, mtime_ns, size, revision, body) VALUES ('proj-1', 1, 'BAD.md', 1, -1, 'rev', 'body')`,
		); err == nil {
			t.Fatal("expected CHECK failure for negative documents.size")
		}
	})

	t.Run("rejects DB inside registered roots general UNC WSL UNC and unsafe paths", func(t *testing.T) {
		base := t.TempDir()
		rootDir := filepath.Join(base, "registered-root")
		if err := os.MkdirAll(rootDir, 0o755); err != nil {
			t.Fatal(err)
		}
		parsedRoot, err := pathguard.ParsePath(rootDir)
		if err != nil {
			t.Fatal(err)
		}
		roots := []pathguard.Path{parsedRoot}

		cases := []struct {
			name    string
			dbPath  string
			wantErr error
		}{
			{
				name:    "inside registered root",
				dbPath:  filepath.Join(rootDir, "tenkyu.db"),
				wantErr: db.ErrDBInRegisteredRoot,
			},
			{
				name:    "nested inside registered root",
				dbPath:  filepath.Join(rootDir, "nested", "tenkyu.db"),
				wantErr: db.ErrDBInRegisteredRoot,
			},
			{
				name:    "general UNC",
				dbPath:  `\\fileserver\share\tenkyu.db`,
				wantErr: pathguard.ErrGeneralUNC,
			},
			{
				name:    "WSL UNC",
				dbPath:  `\\wsl.localhost\Ubuntu\home\dev\tenkyu.db`,
				wantErr: db.ErrRemoteDBPath,
			},
			{
				name:    "device path",
				dbPath:  `\\?\C:\temp\tenkyu.db`,
				wantErr: pathguard.ErrDevicePath,
			},
			{
				name:    "parent reference",
				dbPath:  base + `\..\escape.db`,
				wantErr: pathguard.ErrParentReference,
			},
			{
				name:    "alternate data stream",
				dbPath:  filepath.Join(base, "tenkyu.db:stream"),
				wantErr: pathguard.ErrAlternateStream,
			},
			{
				name:    "reserved device name",
				dbPath:  filepath.Join(base, "CON.db"),
				wantErr: pathguard.ErrDeviceName,
			},
			{
				name:    "drive root",
				dbPath:  `C:\`,
				wantErr: db.ErrInvalidDBPath,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				store, err := db.Open(ctx, tc.dbPath, db.Options{RegisteredRoots: roots})
				if store != nil {
					_ = store.Close()
				}
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("Open(%q) got %v, want %v", tc.dbPath, err, tc.wantErr)
				}
			})
		}

		if entries, err := os.ReadDir(rootDir); err != nil {
			t.Fatal(err)
		} else if len(entries) != 0 {
			t.Fatalf("registered root was modified: %v", entries)
		}
	})

	t.Run("DefaultPath honors TENKYU_DB_PATH override", func(t *testing.T) {
		override := filepath.Join(t.TempDir(), "custom.db")
		t.Setenv(db.DBPathEnv, override)
		got, err := db.DefaultPath()
		if err != nil {
			t.Fatalf("DefaultPath: %v", err)
		}
		if got != override {
			t.Fatalf("DefaultPath() = %q, want %q", got, override)
		}
	})
}

func seedSampleData(t *testing.T, store *db.DB) {
	t.Helper()
	ctx := context.Background()
	err := store.WithTx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			`INSERT INTO roots (path_key, display_path, environment, scan_state) VALUES (?, ?, 'windows', 'ready')`,
			`d:\projects`, `D:\projects`,
		)
		if err != nil {
			return err
		}
		rootID, err := res.LastInsertId()
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO projects (id, root_id, path_key, root_path, name, summary, tech_stack, indexed_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			"proj-1", rootID, `d:\projects\demo`, `D:\projects\demo`, "demo", "概要", `["Go"]`, "2026-12-13T00:00:00Z",
		); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO worktrees (id, project_id, name, path_key, root_path, is_representative) VALUES (1, 'proj-1', '', ?, ?, 1)`,
			`d:\projects\demo`, `D:\projects\demo`,
		); err != nil {
			return err
		}
		return insertDocWithTask(ctx, tx, "proj-1", 1, "SPEC.md", "開発進捗表 AlphaBeta", 12, "進捗確認", true)
	})
	if err != nil {
		t.Fatalf("seedSampleData: %v", err)
	}
}

func seedDocument(t *testing.T, sqlDB *sql.DB, projectID string, worktreeID int64, relPath, body string, offset int, label string) {
	t.Helper()
	tx, err := sqlDB.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := insertDocWithTask(context.Background(), tx, projectID, worktreeID, relPath, body, offset, label, false); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func insertDocWithTask(ctx context.Context, tx *sql.Tx, projectID string, worktreeID int64, relPath, body string, offset int, label string, withPending bool) error {
	res, err := tx.ExecContext(ctx,
		`INSERT INTO documents (project_id, worktree_id, relative_path, mtime_ns, size, revision, body, headings_json) VALUES (?, ?, ?, 100, ?, 'sha256-rev', ?, '[]')`,
		projectID, worktreeID, relPath, len(body), body,
	)
	if err != nil {
		return err
	}
	docID, err := res.LastInsertId()
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO tasks (document_id, marker_offset, label, done) VALUES (?, ?, ?, 0)`,
		docID, offset, label,
	); err != nil {
		return err
	}
	if withPending {
		if _, err := tx.ExecContext(ctx, `INSERT INTO pending_updates (document_id) VALUES (?)`, docID); err != nil {
			return err
		}
	}
	return nil
}

func countFTSMatches(t *testing.T, sqlDB *sql.DB, literal string) int {
	t.Helper()
	quoted := `"` + strings.ReplaceAll(literal, `"`, `""`) + `"`
	var count int
	if err := sqlDB.QueryRowContext(
		context.Background(),
		`SELECT COUNT(*) FROM documents_fts WHERE documents_fts MATCH ?`,
		quoted,
	).Scan(&count); err != nil {
		t.Fatalf("FTS MATCH %q: %v", literal, err)
	}
	return count
}

func assertSQLiteObjectsExist(t *testing.T, sqlDB *sql.DB, objType string, names []string) {
	t.Helper()
	for _, name := range names {
		var count int
		if err := sqlDB.QueryRowContext(
			context.Background(),
			`SELECT COUNT(*) FROM sqlite_master WHERE type = ? AND name = ?`,
			objType, name,
		).Scan(&count); err != nil {
			t.Fatalf("query sqlite_master %s %s: %v", objType, name, err)
		}
		if count != 1 {
			t.Fatalf("sqlite_master %s %q count = %d, want 1", objType, name, count)
		}
	}
}

func assertRowCount(t *testing.T, sqlDB *sql.DB, table string, want int) {
	t.Helper()
	var count int
	if err := sqlDB.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM `+table).Scan(&count); err != nil {
		t.Fatalf("count %s: %v", table, err)
	}
	if count != want {
		t.Fatalf("table %s row count = %d, want %d", table, count, want)
	}
}
