package db

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite"

	"tenkyu/internal/shared/pathguard"
)

const (
	sqliteDriverName     = "sqlite"
	defaultBusyTimeoutMS = 5000
	maxOpenConns         = 1
)

// Options configures opening and migrating the SQLite database.
type Options struct {
	RegisteredRoots []pathguard.Path
	Migrations      []Migration
}

// DB wraps an initialized SQLite connection pool and its validated file path.
type DB struct {
	sql  *sql.DB
	path string
}

// Open validates the destination path, enables WAL and foreign keys, and runs
// pending schema migrations.
func Open(ctx context.Context, path string, opts Options) (*DB, error) {
	validated, err := ValidatePath(path, opts.RegisteredRoots)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(validated.Path), dbDirPerm); err != nil {
		return nil, fmt.Errorf("create database directory: %w", err)
	}
	sqlDB, err := sql.Open(sqliteDriverName, sqliteDSN(validated.Path))
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	sqlDB.SetMaxOpenConns(maxOpenConns)
	sqlDB.SetMaxIdleConns(maxOpenConns)
	if err := configurePragmas(ctx, sqlDB); err != nil {
		_ = sqlDB.Close()
		return nil, err
	}
	migrations := opts.Migrations
	if migrations == nil {
		migrations = DefaultMigrations()
	}
	if err := Migrate(ctx, sqlDB, migrations); err != nil {
		_ = sqlDB.Close()
		return nil, err
	}
	return &DB{sql: sqlDB, path: validated.Path}, nil
}

func sqliteDSN(path string) string {
	query := url.Values{}
	query.Add("_pragma", "foreign_keys(1)")
	query.Add("_pragma", fmt.Sprintf("busy_timeout(%d)", defaultBusyTimeoutMS))
	query.Add("_pragma", "journal_mode(WAL)")
	u := url.URL{
		Scheme:   "file",
		Path:     "/" + filepath.ToSlash(path),
		RawQuery: query.Encode(),
	}
	return u.String()
}

func configurePragmas(ctx context.Context, sqlDB *sql.DB) error {
	if _, err := sqlDB.ExecContext(ctx, "PRAGMA foreign_keys = ON"); err != nil {
		return fmt.Errorf("enable foreign_keys: %w", err)
	}
	var fkEnabled int
	if err := sqlDB.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&fkEnabled); err != nil {
		return fmt.Errorf("verify foreign_keys: %w", err)
	}
	if fkEnabled != 1 {
		return fmt.Errorf("foreign_keys pragma remained %d", fkEnabled)
	}
	var journalMode string
	if err := sqlDB.QueryRowContext(ctx, "PRAGMA journal_mode = WAL").Scan(&journalMode); err != nil {
		return fmt.Errorf("enable WAL journal_mode: %w", err)
	}
	if !strings.EqualFold(journalMode, "wal") {
		return fmt.Errorf("journal_mode pragma remained %q", journalMode)
	}
	if _, err := sqlDB.ExecContext(ctx, fmt.Sprintf("PRAGMA busy_timeout = %d", defaultBusyTimeoutMS)); err != nil {
		return fmt.Errorf("set busy_timeout: %w", err)
	}
	return nil
}

// Path returns the validated local path of the opened database.
func (d *DB) Path() string {
	if d == nil {
		return ""
	}
	return d.path
}

// SQL returns the underlying *sql.DB handle.
func (d *DB) SQL() *sql.DB {
	if d == nil {
		return nil
	}
	return d.sql
}

// Close closes the underlying SQLite connection pool.
func (d *DB) Close() error {
	if d == nil || d.sql == nil {
		return nil
	}
	return d.sql.Close()
}

// SchemaVersion returns the current PRAGMA user_version of the database.
func (d *DB) SchemaVersion(ctx context.Context) (int, error) {
	if d == nil || d.sql == nil {
		return 0, sql.ErrConnDone
	}
	return readUserVersion(ctx, d.sql)
}

// WithTx runs fn inside a database transaction, rolling back on error or panic.
func (d *DB) WithTx(ctx context.Context, fn func(ctx context.Context, tx *sql.Tx) error) (err error) {
	if d == nil || d.sql == nil {
		return sql.ErrConnDone
	}
	tx, err := d.sql.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		if r := recover(); r != nil {
			_ = tx.Rollback()
			panic(r)
		}
		if err != nil {
			_ = tx.Rollback()
		}
	}()
	if err = fn(ctx, tx); err != nil {
		return err
	}
	return tx.Commit()
}
