package scan

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"tenkyu/internal/shared/db"
)

func TestSYNC02aIncrementalCommitAndEviction(t *testing.T) {
	ctx := context.Background()

	t.Run("initial then unchanged then modify and delete plus pending force reindex", func(t *testing.T) {
		rootDir := t.TempDir()
		writeTestFile(t, rootDir, ".reifu.jsonc", `{"project":{"name":"demo"},"workflow":{"stack":["Go"]}}`)
		writeTestFile(t, rootDir, "README.md", "# 概要\n\n開発進捗表の整理\n\n- [ ] AlphaTask\n")
		writeTestFile(t, rootDir, "docs/guide.md", "# Guide\n\nOldPhrase BetaTerm\n\n- [x] DoneItem\n")

		store := openTestIndexStore(t)
		root := mustParseTestRoot(t, rootDir)
		opener := NewFSRootOpener(FSRootOpenerOptions{})
		clock := &steppingFakeClock{now: time.Date(2026, 12, 13, 1, 0, 0, 0, time.UTC)}

		var parseCalls atomic.Int32
		opts := SyncOptions{
			Clock: clock,
			ParseDoc: func(raw []byte) ExtractedDocument {
				parseCalls.Add(1)
				return ExtractMarkdown(raw)
			},
		}

		// 1. Initial sync parses both documents.
		res1, err := DiscoverAndSyncRoot(ctx, root, opener, store, DiscoverOptions{Clock: clock}, opts)
		if err != nil {
			t.Fatalf("initial DiscoverAndSyncRoot: %v", err)
		}
		if res1.State != ScanStateReady || res1.ReparsedDocs != 2 || res1.DeletedDocs != 0 {
			t.Fatalf("res1 = %+v", res1)
		}
		if parseCalls.Load() != 2 {
			t.Fatalf("parseCalls = %d, want 2", parseCalls.Load())
		}
		assertDBCount(t, store.db.SQL(), "documents", 2)
		assertDBCount(t, store.db.SQL(), "tasks", 2)
		assertFTSMatches(t, store.db.SQL(), "進捗表", 1)
		assertFTSMatches(t, store.db.SQL(), "OldPhrase", 1)

		// 2. Unchanged second sync triggers 0 parses and keeps summary & rows.
		clock.Advance(time.Minute)
		res2, err := DiscoverAndSyncRoot(ctx, root, opener, store, DiscoverOptions{Clock: clock}, opts)
		if err != nil {
			t.Fatalf("second DiscoverAndSyncRoot: %v", err)
		}
		if res2.State != ScanStateReady || res2.ReparsedDocs != 0 || res2.DeletedDocs != 0 {
			t.Fatalf("res2 = %+v", res2)
		}
		if parseCalls.Load() != 2 {
			t.Fatalf("parseCalls after unchanged sync = %d, want 2", parseCalls.Load())
		}
		var summary string
		if err := store.db.SQL().QueryRowContext(ctx, `SELECT summary FROM projects LIMIT 1`).Scan(&summary); err != nil {
			t.Fatalf("query summary: %v", err)
		}
		if summary != "開発進捗表の整理" {
			t.Fatalf("summary = %q, want %q", summary, "開発進捗表の整理")
		}

		// 3. Modify README.md and delete docs/guide.md.
		readmePath := filepath.Join(rootDir, "README.md")
		writeTestFileWithMtime(t, readmePath, "# 概要\n\nUpdatedSummary 進捗表 NewTerm\n\n- [x] AlphaTask\n- [ ] SecondTask\n", time.Date(2026, 12, 13, 2, 0, 0, 0, time.UTC))
		if err := os.Remove(filepath.Join(rootDir, "docs", "guide.md")); err != nil {
			t.Fatalf("remove guide.md: %v", err)
		}

		res3, err := DiscoverAndSyncRoot(ctx, root, opener, store, DiscoverOptions{Clock: clock}, opts)
		if err != nil {
			t.Fatalf("third DiscoverAndSyncRoot: %v", err)
		}
		if res3.State != ScanStateReady || res3.ReparsedDocs != 1 || res3.DeletedDocs != 1 {
			t.Fatalf("res3 = %+v", res3)
		}
		if parseCalls.Load() != 3 {
			t.Fatalf("parseCalls after modify+delete = %d, want 3", parseCalls.Load())
		}
		assertDBCount(t, store.db.SQL(), "documents", 1)
		assertDBCount(t, store.db.SQL(), "tasks", 2)
		assertFTSMatches(t, store.db.SQL(), "NewTerm", 1)
		assertFTSMatches(t, store.db.SQL(), "OldPhrase", 0)
		assertFTSMatches(t, store.db.SQL(), "BetaTerm", 0)

		// 4. pending_updates forces reindex even when mtime and size are unchanged.
		if _, err := store.db.SQL().ExecContext(ctx, `INSERT INTO pending_updates (document_id) SELECT id FROM documents WHERE relative_path = 'README.md'`); err != nil {
			t.Fatalf("insert pending_updates: %v", err)
		}
		res4, err := DiscoverAndSyncRoot(ctx, root, opener, store, DiscoverOptions{Clock: clock}, opts)
		if err != nil {
			t.Fatalf("fourth DiscoverAndSyncRoot: %v", err)
		}
		if res4.ReparsedDocs != 1 || parseCalls.Load() != 4 {
			t.Fatalf("pending_updates did not force reindex: res4=%+v parseCalls=%d", res4, parseCalls.Load())
		}
		assertDBCount(t, store.db.SQL(), "pending_updates", 0)
	})

	t.Run("adding 1st sorted document to 1000-doc index evicts pushed-out doc tasks and FTS", func(t *testing.T) {
		rootDir := t.TempDir()
		writeTestFile(t, rootDir, ".reifu.jsonc", `{"project":{"name":"bulk"}}`)
		for i := 1; i <= MaxDocumentsPerProject; i++ {
			rel := fmt.Sprintf("docs/d%04d.md", i)
			content := fmt.Sprintf("# Doc %04d\n\nBodyToken%04d\n\n- [ ] Task%04d\n", i, i, i)
			writeTestFile(t, rootDir, rel, content)
		}

		store := openTestIndexStore(t)
		root := mustParseTestRoot(t, rootDir)
		opener := NewFSRootOpener(FSRootOpenerOptions{})
		clock := &steppingFakeClock{now: time.Date(2026, 12, 13, 3, 0, 0, 0, time.UTC)}

		var parseCalls atomic.Int32
		opts := SyncOptions{
			Clock: clock,
			ParseDoc: func(raw []byte) ExtractedDocument {
				parseCalls.Add(1)
				return ExtractMarkdown(raw)
			},
		}

		res1, err := DiscoverAndSyncRoot(ctx, root, opener, store, DiscoverOptions{Clock: clock}, opts)
		if err != nil {
			t.Fatalf("bulk initial sync: %v", err)
		}
		if res1.State != ScanStateReady || res1.ReparsedDocs != MaxDocumentsPerProject {
			t.Fatalf("bulk res1 = %+v", res1)
		}
		assertDBCount(t, store.db.SQL(), "documents", MaxDocumentsPerProject)
		assertDBCount(t, store.db.SQL(), "tasks", MaxDocumentsPerProject)
		assertFTSMatches(t, store.db.SQL(), "BodyToken1000", 1)

		// Add docs/d0000.md which sorts before docs/d0001.md and pushes out docs/d1000.md.
		writeTestFile(t, rootDir, "docs/d0000.md", "# Doc 0000\n\nHeadToken0000\n\n- [ ] Task0000\n")
		parseCalls.Store(0)

		res2, err := DiscoverAndSyncRoot(ctx, root, opener, store, DiscoverOptions{Clock: clock}, opts)
		if err != nil {
			t.Fatalf("bulk second sync: %v", err)
		}
		if res2.State != ScanStatePartial || res2.ReparsedDocs != 1 || res2.DeletedDocs != 1 || parseCalls.Load() != 1 {
			t.Fatalf("bulk res2 = %+v parseCalls=%d", res2, parseCalls.Load())
		}
		assertDBCount(t, store.db.SQL(), "documents", MaxDocumentsPerProject)
		assertDBCount(t, store.db.SQL(), "tasks", MaxDocumentsPerProject)
		assertFTSMatches(t, store.db.SQL(), "HeadToken0000", 1)
		assertFTSMatches(t, store.db.SQL(), "BodyToken1000", 0)

		var evictedCount int
		if err := store.db.SQL().QueryRowContext(ctx, `SELECT COUNT(*) FROM documents WHERE relative_path = 'docs/d1000.md'`).Scan(&evictedCount); err != nil {
			t.Fatalf("query evicted doc: %v", err)
		}
		if evictedCount != 0 {
			t.Fatalf("evicted docs/d1000.md still present in documents")
		}
		var evictedTaskCount int
		if err := store.db.SQL().QueryRowContext(ctx, `SELECT COUNT(*) FROM tasks WHERE label = 'Task1000'`).Scan(&evictedTaskCount); err != nil {
			t.Fatalf("query evicted task: %v", err)
		}
		if evictedTaskCount != 0 {
			t.Fatalf("evicted Task1000 still present in tasks")
		}
	})

	t.Run("oversized existing doc is evicted while read-failure doc is preserved across documents tasks and FTS", func(t *testing.T) {
		rootDir := t.TempDir()
		writeTestFile(t, rootDir, ".reifu.jsonc", `{"project":{"name":"limits"}}`)
		writeTestFile(t, rootDir, "docs/grow.md", "# Grow\n\nGrowTokenAlpha\n\n- [ ] GrowTask\n")
		writeTestFile(t, rootDir, "docs/failread.md", "# FailRead\n\nFailReadTokenBeta\n\n- [ ] FailReadTask\n")
		writeTestFile(t, rootDir, "docs/trunc.md", "# Trunc\n\nTruncTokenGamma\n\n- [ ] TruncTask\n")

		store := openTestIndexStore(t)
		root := mustParseTestRoot(t, rootDir)
		baseOpener := NewFSRootOpener(FSRootOpenerOptions{})
		clock := &steppingFakeClock{now: time.Date(2026, 12, 13, 4, 0, 0, 0, time.UTC)}

		res1, err := DiscoverAndSyncRoot(ctx, root, baseOpener, store, DiscoverOptions{Clock: clock}, SyncOptions{Clock: clock})
		if err != nil {
			t.Fatalf("initial sync: %v", err)
		}
		if res1.State != ScanStateReady || res1.ReparsedDocs != 3 {
			t.Fatalf("res1 = %+v", res1)
		}
		assertDBCount(t, store.db.SQL(), "documents", 3)
		assertDBCount(t, store.db.SQL(), "tasks", 3)
		assertFTSMatches(t, store.db.SQL(), "GrowTokenAlpha", 1)
		assertFTSMatches(t, store.db.SQL(), "FailReadTokenBeta", 1)
		assertFTSMatches(t, store.db.SQL(), "TruncTokenGamma", 1)

		// Grow docs/grow.md beyond 1 MiB, change docs/failread.md and docs/trunc.md.
		oversized := strings.Repeat("a", int(MaxDocumentBytes)+1)
		writeTestFileWithMtime(t, filepath.Join(rootDir, "docs", "grow.md"), oversized, time.Date(2026, 12, 13, 5, 0, 0, 0, time.UTC))
		writeTestFileWithMtime(t, filepath.Join(rootDir, "docs", "failread.md"), "# Changed\n", time.Date(2026, 12, 13, 5, 0, 0, 0, time.UTC))
		writeTestFileWithMtime(t, filepath.Join(rootDir, "docs", "trunc.md"), "# ChangedTrunc\n", time.Date(2026, 12, 13, 5, 0, 0, 0, time.UTC))

		wrappedOpener := &faultInjectingOpener{
			inner: baseOpener,
			readOverride: func(relPath string) (FileReadResult, error, bool) {
				if strings.EqualFold(relPath, "docs/failread.md") {
					return FileReadResult{}, errors.New("transient read error"), true
				}
				if strings.EqualFold(relPath, "docs/trunc.md") {
					return FileReadResult{
						Data:      make([]byte, MaxDocumentBytes),
						Size:      MaxDocumentBytes + 10,
						MtimeNS:   time.Date(2026, 12, 13, 5, 0, 0, 0, time.UTC).UnixNano(),
						Truncated: true,
					}, nil, true
				}
				return FileReadResult{}, nil, false
			},
		}

		res2, err := DiscoverAndSyncRoot(ctx, root, wrappedOpener, store, DiscoverOptions{Clock: clock}, SyncOptions{Clock: clock})
		if err != nil {
			t.Fatalf("second sync: %v", err)
		}
		if res2.State != ScanStatePartial || res2.DeletedDocs != 2 {
			t.Fatalf("res2 = %+v, want State=partial DeletedDocs=2", res2)
		}

		// Oversized and mid-read truncated docs are removed from documents, tasks, and FTS.
		assertFTSMatches(t, store.db.SQL(), "GrowTokenAlpha", 0)
		assertFTSMatches(t, store.db.SQL(), "TruncTokenGamma", 0)
		assertRowPresence(t, store.db.SQL(), "documents", "relative_path = 'docs/grow.md'", 0)
		assertRowPresence(t, store.db.SQL(), "documents", "relative_path = 'docs/trunc.md'", 0)
		assertRowPresence(t, store.db.SQL(), "tasks", "label = 'GrowTask'", 0)
		assertRowPresence(t, store.db.SQL(), "tasks", "label = 'TruncTask'", 0)

		// Read-failure doc preserves existing document row, task row, and FTS hit.
		assertRowPresence(t, store.db.SQL(), "documents", "relative_path = 'docs/failread.md'", 1)
		assertRowPresence(t, store.db.SQL(), "tasks", "label = 'FailReadTask'", 1)
		assertFTSMatches(t, store.db.SQL(), "FailReadTokenBeta", 1)
	})

	t.Run("windows case-only rename updates existing row and clears pending updates", func(t *testing.T) {
		rootDir := t.TempDir()
		writeTestFile(t, rootDir, ".reifu.jsonc", `{"project":{"name":"case-rename"}}`)
		writeTestFile(t, rootDir, "readme.md", "# Old\n\nOldCaseToken\n\n- [ ] OldCaseTask\n")

		store := openTestIndexStore(t)
		root := mustParseTestRoot(t, rootDir)
		opener := NewFSRootOpener(FSRootOpenerOptions{})
		clock := &steppingFakeClock{now: time.Date(2026, 12, 13, 5, 0, 0, 0, time.UTC)}

		res1, err := DiscoverAndSyncRoot(ctx, root, opener, store, DiscoverOptions{Clock: clock}, SyncOptions{Clock: clock})
		if err != nil {
			t.Fatalf("initial sync: %v", err)
		}
		if res1.ReparsedDocs != 1 {
			t.Fatalf("res1 = %+v, want ReparsedDocs=1", res1)
		}

		var origID int64
		if err := store.db.SQL().QueryRowContext(ctx, `SELECT id FROM documents WHERE relative_path = 'readme.md'`).Scan(&origID); err != nil {
			t.Fatalf("query original document id: %v", err)
		}
		if _, err := store.db.SQL().ExecContext(ctx, `INSERT INTO pending_updates (document_id) VALUES (?)`, origID); err != nil {
			t.Fatalf("insert pending_updates: %v", err)
		}

		if err := os.Rename(filepath.Join(rootDir, "readme.md"), filepath.Join(rootDir, "README.md")); err != nil {
			t.Fatalf("rename readme.md to README.md: %v", err)
		}
		writeTestFileWithMtime(
			t,
			filepath.Join(rootDir, "README.md"),
			"# New\n\nNewCaseToken\n\n- [ ] NewCaseTask\n",
			time.Date(2026, 12, 13, 5, 5, 0, 0, time.UTC),
		)

		clock.Advance(time.Minute)
		res2, err := DiscoverAndSyncRoot(ctx, root, opener, store, DiscoverOptions{Clock: clock}, SyncOptions{Clock: clock})
		if err != nil {
			t.Fatalf("second sync: %v", err)
		}
		if res2.State != ScanStateReady || res2.ReparsedDocs != 1 || res2.DeletedDocs != 0 {
			t.Fatalf("res2 = %+v, want ready ReparsedDocs=1 DeletedDocs=0", res2)
		}

		assertDBCount(t, store.db.SQL(), "documents", 1)
		assertRowPresence(t, store.db.SQL(), "documents", "relative_path = 'README.md'", 1)
		assertRowPresence(t, store.db.SQL(), "documents", "relative_path = 'readme.md'", 0)

		var updatedID int64
		if err := store.db.SQL().QueryRowContext(ctx, `SELECT id FROM documents WHERE relative_path = 'README.md'`).Scan(&updatedID); err != nil {
			t.Fatalf("query updated document id: %v", err)
		}
		if updatedID != origID {
			t.Fatalf("updated document id = %d, want %d (in-place update)", updatedID, origID)
		}

		assertDBCount(t, store.db.SQL(), "tasks", 1)
		assertRowPresence(t, store.db.SQL(), "tasks", "label = 'NewCaseTask'", 1)
		assertRowPresence(t, store.db.SQL(), "tasks", "label = 'OldCaseTask'", 0)
		assertFTSMatches(t, store.db.SQL(), "NewCaseToken", 1)
		assertFTSMatches(t, store.db.SQL(), "OldCaseToken", 0)
		assertDBCount(t, store.db.SQL(), "pending_updates", 0)
	})
}

type steppingFakeClock struct {
	now time.Time
}

func (c *steppingFakeClock) Now() time.Time {
	return c.now
}

func (c *steppingFakeClock) Advance(d time.Duration) {
	c.now = c.now.Add(d)
}

func (c *steppingFakeClock) NewTimer(time.Duration) Timer {
	return &neverTimer{ch: make(chan time.Time)}
}

type neverTimer struct {
	ch chan time.Time
}

func (t *neverTimer) C() <-chan time.Time { return t.ch }
func (t *neverTimer) Stop() bool          { return true }

type faultInjectingOpener struct {
	inner        RootOpener
	listOverride func(relDir string) ([]DirEntry, error, bool)
	readOverride func(relPath string) (FileReadResult, error, bool)
}

func (o *faultInjectingOpener) OpenRoot(ctx context.Context, root Root) (RootSession, error) {
	sess, err := o.inner.OpenRoot(ctx, root)
	if err != nil {
		return nil, err
	}
	return &faultInjectingSession{
		inner:        sess,
		listOverride: o.listOverride,
		readOverride: o.readOverride,
	}, nil
}

type faultInjectingSession struct {
	inner        RootSession
	listOverride func(relDir string) ([]DirEntry, error, bool)
	readOverride func(relPath string) (FileReadResult, error, bool)
}

func (s *faultInjectingSession) ListDir(ctx context.Context, relDir string) ([]DirEntry, error) {
	if s.listOverride != nil {
		if entries, err, handled := s.listOverride(relDir); handled {
			return entries, err
		}
	}
	return s.inner.ListDir(ctx, relDir)
}

func (s *faultInjectingSession) ReadFile(ctx context.Context, relPath string, maxBytes int64) (FileReadResult, error) {
	if s.readOverride != nil {
		if res, err, handled := s.readOverride(relPath); handled {
			return res, err
		}
	}
	return s.inner.ReadFile(ctx, relPath, maxBytes)
}

func (s *faultInjectingSession) Close(abort bool, reason string) error {
	return s.inner.Close(abort, reason)
}

func openTestIndexStore(t *testing.T) *SQLiteIndexStore {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "tenkyu.db")
	database, err := db.Open(context.Background(), dbPath, db.Options{})
	if err != nil {
		t.Fatalf("db.Open(%q): %v", dbPath, err)
	}
	t.Cleanup(func() {
		_ = database.Close()
	})
	return NewSQLiteIndexStore(database)
}

func mustParseTestRoot(t *testing.T, dir string) Root {
	t.Helper()
	root, err := parseRoot(dir)
	if err != nil {
		t.Fatalf("parseRoot(%q): %v", dir, err)
	}
	return root
}

func writeTestFileWithMtime(t *testing.T, fullPath, content string, mtime time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(fullPath, []byte(content), 0o600); err != nil {
		t.Fatalf("WriteFile(%q): %v", fullPath, err)
	}
	if err := os.Chtimes(fullPath, mtime, mtime); err != nil {
		t.Fatalf("Chtimes(%q): %v", fullPath, err)
	}
}

func assertDBCount(t *testing.T, sqlDB *sql.DB, table string, want int) {
	t.Helper()
	var got int
	if err := sqlDB.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&got); err != nil {
		t.Fatalf("count %s: %v", table, err)
	}
	if got != want {
		t.Fatalf("COUNT(%s) = %d, want %d", table, got, want)
	}
}

func assertRowPresence(t *testing.T, sqlDB *sql.DB, table, where string, want int) {
	t.Helper()
	var got int
	if err := sqlDB.QueryRow(`SELECT COUNT(*) FROM ` + table + ` WHERE ` + where).Scan(&got); err != nil {
		t.Fatalf("count %s where %s: %v", table, where, err)
	}
	if got != want {
		t.Fatalf("COUNT(%s WHERE %s) = %d, want %d", table, where, got, want)
	}
}

func assertFTSMatches(t *testing.T, sqlDB *sql.DB, phrase string, want int) {
	t.Helper()
	quoted := `"` + strings.ReplaceAll(phrase, `"`, `""`) + `"`
	var got int
	if err := sqlDB.QueryRow(`SELECT COUNT(*) FROM documents_fts WHERE documents_fts MATCH ?`, quoted).Scan(&got); err != nil {
		t.Fatalf("MATCH %q: %v", phrase, err)
	}
	if got != want {
		t.Fatalf("MATCH(%q) = %d, want %d", phrase, got, want)
	}
}
