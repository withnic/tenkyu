package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// CurrentSchemaVersion is the latest SQLite schema version supported by this build.
const CurrentSchemaVersion = 4

const (
	schemaVersionV1 = 1
	schemaVersionV2 = 2
	schemaVersionV3 = 3
)

var (
	ErrInvalidSchemaVersion     = errors.New("invalid schema version")
	ErrUnsupportedSchemaVersion = errors.New("unsupported newer database schema version")
	ErrInvalidMigrations        = errors.New("invalid migration list")
)

// UnsupportedVersionError reports a database created by a newer application version.
type UnsupportedVersionError struct {
	Current   int
	Supported int
}

func (e *UnsupportedVersionError) Error() string {
	return fmt.Sprintf(
		"database schema version %d is newer than supported version %d; reopen with a newer version of tenkyu",
		e.Current,
		e.Supported,
	)
}

// Unwrap returns ErrUnsupportedSchemaVersion.
func (e *UnsupportedVersionError) Unwrap() error {
	return ErrUnsupportedSchemaVersion
}

// Migration represents a single forward schema migration step.
type Migration struct {
	Version int
	Name    string
	Up      func(ctx context.Context, tx *sql.Tx) error
}

// DefaultMigrations returns a fresh ordered slice of built-in migrations.
func DefaultMigrations() []Migration {
	return []Migration{
		{
			Version: schemaVersionV1,
			Name:    "initial_schema_v1",
			Up:      migrateV1,
		},
		{
			Version: schemaVersionV2,
			Name:    "worktree_groups_v2",
			Up:      migrateV2,
		},
		{
			Version: schemaVersionV3,
			Name:    "phases_preset_origin_v3",
			Up:      migrateV3,
		},
		{
			Version: CurrentSchemaVersion,
			Name:    "project_images_v4",
			Up:      migrateV4,
		},
	}
}

// PlanMigrations validates migrations and returns the pending steps for currentVersion.
func PlanMigrations(currentVersion int, migrations []Migration) ([]Migration, error) {
	if len(migrations) == 0 {
		return nil, fmt.Errorf("%w: empty", ErrInvalidMigrations)
	}
	prev := 0
	for i, m := range migrations {
		if m.Version <= prev {
			return nil, fmt.Errorf("%w: non-ascending version %d at index %d", ErrInvalidMigrations, m.Version, i)
		}
		if m.Up == nil {
			return nil, fmt.Errorf("%w: nil Up function for version %d", ErrInvalidMigrations, m.Version)
		}
		prev = m.Version
	}
	if currentVersion < 0 {
		return nil, fmt.Errorf("%w: %d", ErrInvalidSchemaVersion, currentVersion)
	}
	latest := migrations[len(migrations)-1].Version
	if currentVersion > latest {
		return nil, &UnsupportedVersionError{Current: currentVersion, Supported: latest}
	}
	var pending []Migration
	for _, m := range migrations {
		if m.Version > currentVersion {
			pending = append(pending, m)
		}
	}
	return pending, nil
}

// Migrate upgrades sqlDB through all pending migrations, rolling back on error.
func Migrate(ctx context.Context, sqlDB *sql.DB, migrations []Migration) error {
	currentVersion, err := readUserVersion(ctx, sqlDB)
	if err != nil {
		return err
	}
	pending, err := PlanMigrations(currentVersion, migrations)
	if err != nil {
		return err
	}
	for _, m := range pending {
		if err := applyMigration(ctx, sqlDB, m); err != nil {
			return err
		}
	}
	return nil
}

func readUserVersion(ctx context.Context, sqlDB *sql.DB) (int, error) {
	var version int
	if err := sqlDB.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return 0, fmt.Errorf("read user_version: %w", err)
	}
	return version, nil
}

func applyMigration(ctx context.Context, sqlDB *sql.DB, m Migration) error {
	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin migration v%d (%s): %w", m.Version, m.Name, err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := m.Up(ctx, tx); err != nil {
		return fmt.Errorf("run migration v%d (%s): %w", m.Version, m.Name, err)
	}
	if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", m.Version)); err != nil {
		return fmt.Errorf("set user_version=%d: %w", m.Version, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit migration v%d (%s): %w", m.Version, m.Name, err)
	}
	return nil
}

var schemaV1Statements = []string{
	`CREATE TABLE roots (
		id INTEGER PRIMARY KEY,
		path_key TEXT NOT NULL UNIQUE,
		display_path TEXT NOT NULL,
		environment TEXT NOT NULL CHECK (environment IN ('windows', 'wsl2')),
		scan_state TEXT NOT NULL CHECK (scan_state IN ('ready', 'offline', 'partial'))
	)`,
	`CREATE TABLE projects (
		id TEXT PRIMARY KEY,
		root_id INTEGER NOT NULL REFERENCES roots(id) ON DELETE CASCADE,
		path_key TEXT NOT NULL UNIQUE,
		root_path TEXT NOT NULL,
		name TEXT NOT NULL,
		summary TEXT NOT NULL DEFAULT '',
		tech_stack TEXT NOT NULL DEFAULT '[]',
		git_branch TEXT,
		last_commit_at TEXT,
		last_commit_msg TEXT,
		git_missing_reason TEXT CHECK (git_missing_reason IS NULL OR git_missing_reason IN ('worktree_unsupported', 'uninitialized', 'wsl', 'unavailable')),
		git_stamp TEXT,
		indexed_at TEXT NOT NULL
	)`,
	`CREATE TABLE documents (
		id INTEGER PRIMARY KEY,
		project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
		relative_path TEXT NOT NULL,
		mtime_ns INTEGER NOT NULL,
		size INTEGER NOT NULL CHECK (size >= 0),
		revision TEXT NOT NULL,
		body TEXT NOT NULL,
		headings_json TEXT NOT NULL DEFAULT '[]',
		UNIQUE (project_id, relative_path)
	)`,
	`CREATE TABLE tasks (
		document_id INTEGER NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
		marker_offset INTEGER NOT NULL CHECK (marker_offset >= 0),
		label TEXT NOT NULL,
		done INTEGER NOT NULL CHECK (done IN (0, 1)),
		PRIMARY KEY (document_id, marker_offset)
	)`,
	`CREATE TABLE pending_updates (
		document_id INTEGER PRIMARY KEY REFERENCES documents(id) ON DELETE CASCADE
	)`,
	`CREATE VIRTUAL TABLE documents_fts USING fts5(
		body,
		content='documents',
		content_rowid='id',
		tokenize='trigram case_sensitive 1'
	)`,
	`CREATE TRIGGER documents_ai AFTER INSERT ON documents BEGIN
		INSERT INTO documents_fts(rowid, body) VALUES (new.id, new.body);
	END`,
	`CREATE TRIGGER documents_ad AFTER DELETE ON documents BEGIN
		INSERT INTO documents_fts(documents_fts, rowid, body) VALUES ('delete', old.id, old.body);
	END`,
	`CREATE TRIGGER documents_au AFTER UPDATE ON documents BEGIN
		INSERT INTO documents_fts(documents_fts, rowid, body) VALUES ('delete', old.id, old.body);
		INSERT INTO documents_fts(rowid, body) VALUES (new.id, new.body);
	END`,
	`CREATE INDEX idx_projects_root_id ON projects(root_id)`,
	`CREATE INDEX idx_documents_project_id ON documents(project_id)`,
}

func migrateV1(ctx context.Context, tx *sql.Tx) error {
	for _, stmt := range schemaV1Statements {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}

// v1→v2・v2→v3・v3→v4 は索引を作り直して空にする（ADR-012）。
var dropIndexTablesStatements = []string{
	`DROP TABLE IF EXISTS document_images`,
	`DROP TABLE IF EXISTS images`,
	`DROP TABLE IF EXISTS documents_fts`,
	`DROP TABLE IF EXISTS pending_updates`,
	`DROP TABLE IF EXISTS tasks`,
	`DROP TABLE IF EXISTS documents`,
	`DROP TABLE IF EXISTS worktrees`,
	`DROP TABLE IF EXISTS projects`,
	`DROP TABLE IF EXISTS roots`,
}

var schemaV2Statements = []string{
	`CREATE TABLE roots (
		id INTEGER PRIMARY KEY,
		path_key TEXT NOT NULL UNIQUE,
		display_path TEXT NOT NULL,
		environment TEXT NOT NULL CHECK (environment IN ('windows', 'wsl2')),
		scan_state TEXT NOT NULL CHECK (scan_state IN ('ready', 'offline', 'partial'))
	)`,
	`CREATE TABLE projects (
		id TEXT PRIMARY KEY,
		root_id INTEGER NOT NULL REFERENCES roots(id) ON DELETE CASCADE,
		path_key TEXT NOT NULL UNIQUE,
		root_path TEXT NOT NULL,
		name TEXT NOT NULL,
		summary TEXT NOT NULL DEFAULT '',
		tech_stack TEXT NOT NULL DEFAULT '[]',
		indexed_at TEXT NOT NULL
	)`,
	`CREATE TABLE worktrees (
		id INTEGER PRIMARY KEY,
		project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
		name TEXT NOT NULL,
		path_key TEXT NOT NULL UNIQUE,
		root_path TEXT NOT NULL,
		head_branch TEXT,
		is_representative INTEGER NOT NULL CHECK (is_representative IN (0, 1)),
		git_branch TEXT,
		last_commit_at TEXT,
		last_commit_msg TEXT,
		git_missing_reason TEXT CHECK (git_missing_reason IS NULL OR git_missing_reason IN ('worktree_unsupported', 'uninitialized', 'wsl', 'unavailable')),
		git_stamp TEXT,
		UNIQUE (project_id, name)
	)`,
	`CREATE UNIQUE INDEX idx_worktrees_representative ON worktrees(project_id) WHERE is_representative = 1`,
	`CREATE TABLE documents (
		id INTEGER PRIMARY KEY,
		project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
		worktree_id INTEGER NOT NULL REFERENCES worktrees(id) ON DELETE CASCADE,
		relative_path TEXT NOT NULL,
		mtime_ns INTEGER NOT NULL,
		size INTEGER NOT NULL CHECK (size >= 0),
		revision TEXT NOT NULL,
		body TEXT NOT NULL,
		headings_json TEXT NOT NULL DEFAULT '[]',
		UNIQUE (worktree_id, relative_path)
	)`,
	`CREATE TABLE tasks (
		document_id INTEGER NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
		marker_offset INTEGER NOT NULL CHECK (marker_offset >= 0),
		label TEXT NOT NULL,
		done INTEGER NOT NULL CHECK (done IN (0, 1)),
		PRIMARY KEY (document_id, marker_offset)
	)`,
	`CREATE TABLE pending_updates (
		document_id INTEGER PRIMARY KEY REFERENCES documents(id) ON DELETE CASCADE
	)`,
	`CREATE VIRTUAL TABLE documents_fts USING fts5(
		body,
		content='documents',
		content_rowid='id',
		tokenize='trigram case_sensitive 1'
	)`,
	`CREATE TRIGGER documents_ai AFTER INSERT ON documents BEGIN
		INSERT INTO documents_fts(rowid, body) VALUES (new.id, new.body);
	END`,
	`CREATE TRIGGER documents_ad AFTER DELETE ON documents BEGIN
		INSERT INTO documents_fts(documents_fts, rowid, body) VALUES ('delete', old.id, old.body);
	END`,
	`CREATE TRIGGER documents_au AFTER UPDATE ON documents BEGIN
		INSERT INTO documents_fts(documents_fts, rowid, body) VALUES ('delete', old.id, old.body);
		INSERT INTO documents_fts(rowid, body) VALUES (new.id, new.body);
	END`,
	`CREATE INDEX idx_projects_root_id ON projects(root_id)`,
	`CREATE INDEX idx_worktrees_project_id ON worktrees(project_id)`,
	`CREATE INDEX idx_documents_project_id ON documents(project_id)`,
	`CREATE INDEX idx_documents_worktree_id ON documents(worktree_id)`,
}

func migrateV2(ctx context.Context, tx *sql.Tx) error {
	return rebuildIndexTables(ctx, tx, schemaV2Statements)
}

var schemaV3Statements = []string{
	`CREATE TABLE roots (
		id INTEGER PRIMARY KEY,
		path_key TEXT NOT NULL UNIQUE,
		display_path TEXT NOT NULL,
		environment TEXT NOT NULL CHECK (environment IN ('windows', 'wsl2')),
		scan_state TEXT NOT NULL CHECK (scan_state IN ('ready', 'offline', 'partial'))
	)`,
	`CREATE TABLE projects (
		id TEXT PRIMARY KEY,
		root_id INTEGER NOT NULL REFERENCES roots(id) ON DELETE CASCADE,
		path_key TEXT NOT NULL UNIQUE,
		root_path TEXT NOT NULL,
		name TEXT NOT NULL,
		summary TEXT NOT NULL DEFAULT '',
		tech_stack TEXT NOT NULL DEFAULT '[]',
		preset TEXT NOT NULL DEFAULT '',
		origin_url TEXT,
		indexed_at TEXT NOT NULL
	)`,
	`CREATE TABLE worktrees (
		id INTEGER PRIMARY KEY,
		project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
		name TEXT NOT NULL,
		path_key TEXT NOT NULL UNIQUE,
		root_path TEXT NOT NULL,
		head_branch TEXT,
		is_representative INTEGER NOT NULL CHECK (is_representative IN (0, 1)),
		git_branch TEXT,
		last_commit_at TEXT,
		last_commit_msg TEXT,
		git_missing_reason TEXT CHECK (git_missing_reason IS NULL OR git_missing_reason IN ('worktree_unsupported', 'uninitialized', 'wsl', 'unavailable')),
		git_stamp TEXT,
		phases_total INTEGER CHECK (phases_total IS NULL OR phases_total >= 0),
		phases_completed INTEGER CHECK (phases_completed IS NULL OR phases_completed >= 0),
		phases_stamp TEXT,
		UNIQUE (project_id, name)
	)`,
	`CREATE UNIQUE INDEX idx_worktrees_representative ON worktrees(project_id) WHERE is_representative = 1`,
	`CREATE TABLE documents (
		id INTEGER PRIMARY KEY,
		project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
		worktree_id INTEGER NOT NULL REFERENCES worktrees(id) ON DELETE CASCADE,
		relative_path TEXT NOT NULL,
		mtime_ns INTEGER NOT NULL,
		size INTEGER NOT NULL CHECK (size >= 0),
		revision TEXT NOT NULL,
		body TEXT NOT NULL,
		headings_json TEXT NOT NULL DEFAULT '[]',
		UNIQUE (worktree_id, relative_path)
	)`,
	`CREATE TABLE tasks (
		document_id INTEGER NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
		marker_offset INTEGER NOT NULL CHECK (marker_offset >= 0),
		label TEXT NOT NULL,
		done INTEGER NOT NULL CHECK (done IN (0, 1)),
		PRIMARY KEY (document_id, marker_offset)
	)`,
	`CREATE TABLE pending_updates (
		document_id INTEGER PRIMARY KEY REFERENCES documents(id) ON DELETE CASCADE
	)`,
	`CREATE VIRTUAL TABLE documents_fts USING fts5(
		body,
		content='documents',
		content_rowid='id',
		tokenize='trigram case_sensitive 1'
	)`,
	`CREATE TRIGGER documents_ai AFTER INSERT ON documents BEGIN
		INSERT INTO documents_fts(rowid, body) VALUES (new.id, new.body);
	END`,
	`CREATE TRIGGER documents_ad AFTER DELETE ON documents BEGIN
		INSERT INTO documents_fts(documents_fts, rowid, body) VALUES ('delete', old.id, old.body);
	END`,
	`CREATE TRIGGER documents_au AFTER UPDATE ON documents BEGIN
		INSERT INTO documents_fts(documents_fts, rowid, body) VALUES ('delete', old.id, old.body);
		INSERT INTO documents_fts(rowid, body) VALUES (new.id, new.body);
	END`,
	`CREATE INDEX idx_projects_root_id ON projects(root_id)`,
	`CREATE INDEX idx_worktrees_project_id ON worktrees(project_id)`,
	`CREATE INDEX idx_documents_project_id ON documents(project_id)`,
	`CREATE INDEX idx_documents_worktree_id ON documents(worktree_id)`,
}

func migrateV3(ctx context.Context, tx *sql.Tx) error {
	return rebuildIndexTables(ctx, tx, schemaV3Statements)
}

// schemaV4Statements adds the project image tables of spec 005 (ADR-014) to the v3 schema.
var schemaV4Statements = append(append([]string(nil), schemaV3Statements...),
	`CREATE TABLE images (
		id INTEGER PRIMARY KEY,
		worktree_id INTEGER NOT NULL REFERENCES worktrees(id) ON DELETE CASCADE,
		rel_path TEXT NOT NULL,
		UNIQUE (worktree_id, rel_path)
	)`,
	`ALTER TABLE worktrees ADD COLUMN icon_image_id INTEGER REFERENCES images(id) ON DELETE SET NULL`,
	`ALTER TABLE worktrees ADD COLUMN banner_image_id INTEGER REFERENCES images(id) ON DELETE SET NULL`,
	`CREATE TABLE document_images (
		document_id INTEGER NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
		image_id INTEGER NOT NULL REFERENCES images(id) ON DELETE CASCADE,
		ord INTEGER NOT NULL CHECK (ord >= 0),
		PRIMARY KEY (document_id, ord)
	)`,
	`CREATE INDEX idx_images_worktree_id ON images(worktree_id)`,
	`CREATE INDEX idx_document_images_image_id ON document_images(image_id)`,
)

func migrateV4(ctx context.Context, tx *sql.Tx) error {
	return rebuildIndexTables(ctx, tx, schemaV4Statements)
}

func rebuildIndexTables(ctx context.Context, tx *sql.Tx, schema []string) error {
	for _, stmt := range dropIndexTablesStatements {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	for _, stmt := range schema {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}
