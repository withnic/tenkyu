package search

import (
	"bytes"
	"context"
	"log"
	"log/slog"
	"strings"
	"testing"
)

func TestSEARCH03SQLAndFTSOperatorsLiteralAndNoQueryBodyLogging(t *testing.T) {
	ctx := context.Background()
	storeDB := openTestSearchDB(t)
	sqlDB := storeDB.SQL()

	if _, err := sqlDB.ExecContext(ctx, `INSERT INTO roots (id, path_key, display_path, environment, scan_state) VALUES (1, 'd:\\projects', 'D:\\projects', 'windows', 'ready')`); err != nil {
		t.Fatalf("insert root: %v", err)
	}
	pid := strings.Repeat("a", 32)
	if _, err := sqlDB.ExecContext(
		ctx,
		`INSERT INTO projects (id, root_id, path_key, root_path, name, indexed_at) VALUES (?, 1, 'd:\\projects\\sec', 'D:\\projects\\sec', 'sec', '2026-12-13T00:00:00Z')`,
		pid,
	); err != nil {
		t.Fatalf("insert project: %v", err)
	}
	if _, err := sqlDB.ExecContext(
		ctx,
		`INSERT INTO worktrees (project_id, name, path_key, root_path, is_representative) VALUES (?, '', 'd:\\projects\\sec', 'D:\\projects\\sec', 1)`,
		pid,
	); err != nil {
		t.Fatalf("insert worktree: %v", err)
	}

	const secretBodyToken = "SECRET_BODY_TOKEN_XYZ_9981"
	bodies := []struct {
		rel  string
		body string
	}{
		{
			rel:  "README.md",
			body: "alpha and beta\n" + secretBodyToken + "\nliteral a\"b test\n",
		},
		{
			rel:  "docs/ops.md",
			body: "literal NEAR(alpha beta, 3) and ' OR 1=1 --\nliteral body:alpha and alpha*\n",
		},
	}
	for _, b := range bodies {
		if _, err := sqlDB.ExecContext(
			ctx,
			`INSERT INTO documents (project_id, worktree_id, relative_path, mtime_ns, size, revision, body, headings_json) VALUES (?, (SELECT id FROM worktrees WHERE project_id = ? AND is_representative = 1), ?, 1, ?, 'rev', ?, '[]')`,
			pid,
			pid,
			b.rel,
			len(b.body),
			b.body,
		); err != nil {
			t.Fatalf("insert doc %s: %v", b.rel, err)
		}
	}

	var stdLogBuf bytes.Buffer
	prevLogOut := log.Writer()
	prevLogFlags := log.Flags()
	log.SetOutput(&stdLogBuf)
	log.SetFlags(0)
	t.Cleanup(func() {
		log.SetOutput(prevLogOut)
		log.SetFlags(prevLogFlags)
	})

	var slogBuf bytes.Buffer
	prevSlog := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&slogBuf, nil)))
	t.Cleanup(func() {
		slog.SetDefault(prevSlog)
	})

	var events []SearchLogEvent
	svc := NewService(NewSQLiteRepository(storeDB), ServiceOptions{
		Logger: func(ev SearchLogEvent) {
			events = append(events, ev)
		},
	})

	// Operators that must NOT trigger FTS boolean logic or SQL injection.
	nonMatchingOperatorQueries := []string{
		`' OR 1=1 --`,
		`'; DROP TABLE documents; --`,
		`" OR ""="`,
		`alpha AND beta`,
		`alpha OR missing`,
		`alpha NOT beta`,
		`^alpha`,
		`-beta`,
		`(alpha OR beta)`,
		`"""`,
		`AND`,
		`NOT`,
		`%_`,
	}
	for _, q := range nonMatchingOperatorQueries {
		if q == `' OR 1=1 --` {
			// Skip below because docs/ops.md contains literal `' OR 1=1 --`.
			continue
		}
		resp, err := svc.Search(ctx, q)
		if err != nil {
			t.Fatalf("Search(%q) returned unexpected error: %v", q, err)
		}
		if len(resp.Results) != 0 {
			t.Fatalf("Search(%q) matched %d docs, expected 0 (literal only)", q, len(resp.Results))
		}
	}

	// Literal strings that DO exist verbatim in fixture docs must still match safely.
	literalMatches := []struct {
		query   string
		wantRel string
	}{
		{query: `OR`, wantRel: "docs/ops.md"},
		{query: `a"b`, wantRel: "README.md"},
		{query: `' OR 1=1 --`, wantRel: "docs/ops.md"},
		{query: `NEAR(alpha beta, 3)`, wantRel: "docs/ops.md"},
		{query: `body:alpha`, wantRel: "docs/ops.md"},
		{query: `alpha*`, wantRel: "docs/ops.md"},
	}
	for _, tc := range literalMatches {
		resp, err := svc.Search(ctx, tc.query)
		if err != nil {
			t.Fatalf("Search(%q) failed: %v", tc.query, err)
		}
		if len(resp.Results) != 1 || resp.Results[0].RelativePath != tc.wantRel {
			t.Fatalf("Search(%q) = %+v, want %q", tc.query, resp.Results, tc.wantRel)
		}
	}

	// Invalid over-length query carrying sensitive text must not leak into error or logs.
	secretQuery := "SECRET_QUERY_TOKEN_" + strings.Repeat("Z", 120)
	if _, err := svc.Search(ctx, secretQuery); err == nil {
		t.Fatal("expected error for over-length query")
	} else if strings.Contains(err.Error(), "SECRET_QUERY_TOKEN") {
		t.Fatalf("error leaked secret query: %v", err)
	}

	// Also run a valid search hitting the document containing secretBodyToken.
	if resp, err := svc.Search(ctx, "SECRET_BODY_TOKEN"); err != nil || len(resp.Results) != 1 {
		t.Fatalf("Search(SECRET_BODY_TOKEN) = %+v, err=%v", resp, err)
	}

	// Verify DB tables remain intact after SQL-injection-like queries.
	var docCount int
	if err := sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM documents`).Scan(&docCount); err != nil || docCount != 2 {
		t.Fatalf("documents table integrity check failed: count=%d err=%v", docCount, err)
	}

	combinedLogs := stdLogBuf.String() + "\n" + slogBuf.String()
	for _, sensitive := range []string{
		"SECRET_QUERY_TOKEN",
		secretBodyToken,
		"DROP TABLE",
		"NEAR(alpha",
		"body:alpha",
		`a"b`,
	} {
		if strings.Contains(combinedLogs, sensitive) {
			t.Fatalf("sensitive query/body substring %q found in logs: %s", sensitive, combinedLogs)
		}
	}
	if len(events) == 0 {
		t.Fatal("expected structured search log events")
	}
}
