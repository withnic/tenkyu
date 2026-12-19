package presentation

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tenkyu/internal/features/scan"
	"tenkyu/internal/features/search"
	"tenkyu/internal/shared/db"
	"tenkyu/internal/shared/pathguard"
)

func TestSearchServiceBoundary(t *testing.T) {
	ctx := context.Background()
	rootDir := t.TempDir()
	mtime := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)

	if err := os.WriteFile(filepath.Join(rootDir, ".reifu.jsonc"), []byte(`{"project":{"name":"search-demo"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(rootDir, "README.md"), []byte("# 概要\n\n開発進捗表の公開\n"), mtime)

	rawCfg, err := json.Marshal(struct {
		Version int      `json:"version"`
		Roots   []string `json:"roots"`
	}{Version: scan.ConfigVersion, Roots: []string{rootDir}})
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := scan.ParseConfig(rawCfg)
	if err != nil {
		t.Fatal(err)
	}
	parsedRoot := cfg.Roots[0]
	dbPath := filepath.Join(t.TempDir(), "state", "tenkyu.db")
	store, err := db.Open(ctx, dbPath, db.Options{
		RegisteredRoots: []pathguard.Path{{
			Path:        parsedRoot.Path,
			Environment: pathguard.Environment(parsedRoot.Environment),
			Key:         parsedRoot.Key,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	opener := scan.NewFSRootOpener(scan.FSRootOpenerOptions{})
	if _, err := scan.DiscoverAndSyncRoot(ctx, parsedRoot, opener, scan.NewSQLiteIndexStore(store), scan.DiscoverOptions{}, scan.SyncOptions{}); err != nil {
		t.Fatal(err)
	}

	svc := NewSearchService(search.NewService(search.NewSQLiteRepository(store), search.ServiceOptions{}))

	resp, err := svc.Search(ctx, "進捗")
	if err != nil {
		t.Fatalf("Search failed: %v", err)
	}
	if len(resp.Results) != 1 || resp.Results[0].ProjectName != "search-demo" || resp.Results[0].MatchLine != 3 {
		t.Fatalf("unexpected response: %+v", resp)
	}

	t.Run("uninitialized service returns io_error", func(t *testing.T) {
		_, err := (*SearchService)(nil).Search(ctx, "進捗")
		var ipcErr *IPCError
		if !errors.As(err, &ipcErr) || ipcErr.Code != IPCErrorIOError {
			t.Fatalf("got %v, want io_error", err)
		}
	})

	t.Run("too short query returns invalid_input", func(t *testing.T) {
		_, err := svc.Search(ctx, "進")
		var ipcErr *IPCError
		if !errors.As(err, &ipcErr) {
			t.Fatalf("got %v, want *IPCError", err)
		}
		if ipcErr.Code != IPCErrorInvalidInput || ipcErr.ReasonCode != string(search.QueryErrorTooShort) {
			t.Fatalf("got %+v", ipcErr)
		}
		if strings.Contains(ipcErr.Message, "進") {
			t.Fatalf("message leaked query: %q", ipcErr.Message)
		}
	})

	t.Run("too long query returns invalid_input", func(t *testing.T) {
		secret := "SECRET_" + strings.Repeat("a", 125)
		_, err := svc.Search(ctx, secret)
		var ipcErr *IPCError
		if !errors.As(err, &ipcErr) {
			t.Fatalf("got %v, want *IPCError", err)
		}
		if ipcErr.Code != IPCErrorInvalidInput || ipcErr.ReasonCode != string(search.QueryErrorTooLong) {
			t.Fatalf("got %+v", ipcErr)
		}
		if strings.Contains(ipcErr.Message, "SECRET_") {
			t.Fatalf("message leaked query: %q", ipcErr.Message)
		}
	})
}
