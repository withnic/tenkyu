package search

import (
	"context"
	"database/sql"
	"errors"

	"tenkyu/internal/features/scan"
	"tenkyu/internal/shared/db"
)

// SQLiteRepository queries indexed documents from SQLite using instr or FTS5 trigram.
type SQLiteRepository struct {
	db *db.DB
}

// NewSQLiteRepository constructs a SQLiteRepository backed by database.
func NewSQLiteRepository(database *db.DB) *SQLiteRepository {
	return &SQLiteRepository{db: database}
}

// SearchByInstr finds up to limit representative-worktree documents containing needle via instr(body, ?).
func (r *SQLiteRepository) SearchByInstr(ctx context.Context, needle string, limit int) ([]DocumentCandidate, error) {
	if r == nil || r.db == nil || r.db.SQL() == nil {
		return nil, errors.New("database is not initialized")
	}
	rows, err := r.db.SQL().QueryContext(
		ctx,
		`SELECT d.id, d.project_id, p.name, d.relative_path, r.environment, r.scan_state, d.body
		 FROM documents d
		 JOIN worktrees w ON w.id = d.worktree_id AND w.is_representative = 1
		 JOIN projects p ON p.id = d.project_id
		 JOIN roots r ON r.id = p.root_id
		 WHERE instr(d.body, ?) > 0
		 ORDER BY p.name ASC, d.relative_path ASC, d.id ASC
		 LIMIT ?`,
		needle,
		limit,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	return scanCandidateRows(rows)
}

// SearchByTrigram finds up to limit representative-worktree documents matching ftsPhrase and literalNeedle.
func (r *SQLiteRepository) SearchByTrigram(
	ctx context.Context,
	ftsPhrase string,
	literalNeedle string,
	limit int,
) ([]DocumentCandidate, error) {
	if r == nil || r.db == nil || r.db.SQL() == nil {
		return nil, errors.New("database is not initialized")
	}
	rows, err := r.db.SQL().QueryContext(
		ctx,
		`SELECT d.id, d.project_id, p.name, d.relative_path, r.environment, r.scan_state, d.body
		 FROM documents_fts
		 JOIN documents d ON d.id = documents_fts.rowid
		 JOIN worktrees w ON w.id = d.worktree_id AND w.is_representative = 1
		 JOIN projects p ON p.id = d.project_id
		 JOIN roots r ON r.id = p.root_id
		 WHERE documents_fts MATCH ?
		   AND instr(d.body, ?) > 0
		 ORDER BY p.name ASC, d.relative_path ASC, d.id ASC
		 LIMIT ?`,
		ftsPhrase,
		literalNeedle,
		limit,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	return scanCandidateRows(rows)
}

func scanCandidateRows(rows *sql.Rows) ([]DocumentCandidate, error) {
	out := []DocumentCandidate{}
	for rows.Next() {
		var (
			cand     DocumentCandidate
			envStr   string
			stateStr string
		)
		if err := rows.Scan(
			&cand.DocumentID,
			&cand.ProjectID,
			&cand.ProjectName,
			&cand.RelativePath,
			&envStr,
			&stateStr,
			&cand.Body,
		); err != nil {
			return nil, err
		}
		cand.Environment = scan.Environment(envStr)
		cand.RootScanState = scan.ScanState(stateStr)
		out = append(out, cand)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
