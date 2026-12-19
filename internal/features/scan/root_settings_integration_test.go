//go:build windows

package scan

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestSyncWithHayateRoots(t *testing.T) {
	ctx := context.Background()
	base := t.TempDir()
	cfgRoot := filepath.Join(base, "cfg")
	hayRoot := filepath.Join(base, "hay")
	writeTestFile(t, cfgRoot, "projA/.reifu.jsonc", `{"project":{"name":"alpha"}}`)
	writeTestFile(t, cfgRoot, "projA/README.md", "# A\n\nAlphaToken\n")
	writeTestFile(t, hayRoot, "projB/.reifu.jsonc", `{"project":{"name":"beta"}}`)
	writeTestFile(t, hayRoot, "projB/README.md", "# B\n\nBetaToken\n")

	settingsDir := filepath.Join(base, "settings")
	configPath := filepath.Join(settingsDir, "config.jsonc")
	hayatePath := filepath.Join(settingsDir, ".hayate.jsonc")
	writeConfigFile(t, configPath, []string{cfgRoot})
	// The inner hayate root and the "~" form overlap the outer root.
	writeBytes(t, hayatePath, []byte(`{
  "roots": [
    {"env": "windows", "path": "~/hay", "mode": "deep"},
    {"env": "windows", "path": "~\\hay\\projB"},
    {"env": "wsl", "path": "/home/no-distro"},
  ],
}`))

	settingsStore := NewRootSettingsStore(RootSettingsStoreOptions{ConfigPath: configPath, HayatePath: hayatePath, Home: base})
	store := openTestIndexStore(t)
	clock := &steppingFakeClock{now: time.Date(2026, 12, 17, 9, 0, 0, 0, time.UTC)}
	svc := NewService(Config{}, nil)
	run := func() (ScanResult, error) {
		clock.Advance(time.Minute)
		return svc.RunScan(ctx, RunOptions{
			ConfigLoader: settingsStore.ConfigLoader(),
			Opener:       NewFSRootOpener(FSRootOpenerOptions{}),
			Store:        store,
			Discover:     DiscoverOptions{Clock: clock},
			Sync:         SyncOptions{Clock: clock},
		})
	}

	res, err := run()
	if err != nil {
		t.Fatalf("first RunScan: %v", err)
	}
	if len(res.Roots) != 2 {
		t.Fatalf("scanned roots = %d, want 2 (config + outer hayate)", len(res.Roots))
	}
	assertDBCount(t, store.db.SQL(), "projects", 2)
	assertDBCount(t, store.db.SQL(), "documents", 2)
	assertFTSMatches(t, store.db.SQL(), "BetaToken", 1)
	assertFTSMatches(t, store.db.SQL(), "AlphaToken", 1)
	settings := settingsStore.Load()
	if len(settings.Hayate.Excluded) != 1 || settings.Hayate.Excluded[0].Number != 3 {
		t.Fatalf("hayate excluded = %+v", settings.Hayate.Excluded)
	}

	writeBytes(t, hayatePath, []byte("{\"roots\": [] /* removed */}\n"))
	res, err = run()
	if err != nil {
		t.Fatalf("RunScan after hayate removal: %v", err)
	}
	if res.DeletedRoots != 1 || len(res.Roots) != 1 {
		t.Fatalf("res = %+v, want DeletedRoots=1 and 1 scanned root", res)
	}
	assertDBCount(t, store.db.SQL(), "projects", 1)
	assertFTSMatches(t, store.db.SQL(), "BetaToken", 0)
	assertFTSMatches(t, store.db.SQL(), "AlphaToken", 1)
	if _, err := os.Stat(filepath.Join(hayRoot, "projB", "README.md")); err != nil {
		t.Fatalf("source file must remain after root removal: %v", err)
	}

	writeBytes(t, hayatePath, []byte(`{"roots": [{"env": "windows", "path": "~/hay"}]}`))
	if _, err := run(); err != nil {
		t.Fatalf("RunScan after re-adding hayate root: %v", err)
	}
	assertDBCount(t, store.db.SQL(), "projects", 2)

	writeBytes(t, hayatePath, []byte(`{"roots": [`))
	_, err = run()
	requireConfigErrorKind(t, err, ConfigErrorHayate)
	if svc.ScanAllowed() || svc.EditAllowed() {
		t.Fatal("hayate syntax error must stop scanning and editing")
	}
	assertDBCount(t, store.db.SQL(), "projects", 2)
	assertFTSMatches(t, store.db.SQL(), "BetaToken", 1)

	if err := os.Remove(hayatePath); err != nil {
		t.Fatal(err)
	}
	res, err = run()
	if err != nil {
		t.Fatalf("RunScan without hayate file: %v", err)
	}
	if len(res.Roots) != 1 || !svc.ScanAllowed() {
		t.Fatalf("missing hayate file: roots=%d scanAllowed=%v", len(res.Roots), svc.ScanAllowed())
	}
	assertDBCount(t, store.db.SQL(), "projects", 1)
}

func TestSaveConfigAtomic(t *testing.T) {
	newStore := func(t *testing.T, replace ReplaceFileFunc) (string, string, []byte, *RootSettingsStore) {
		t.Helper()
		dir := t.TempDir()
		configPath := filepath.Join(dir, "config.jsonc")
		original := []byte("{\r\n  // user note\r\n  \"version\": 1,\r\n  \"roots\": [\"C:\\\\work\"]\r\n}\r\n")
		writeBytes(t, configPath, original)
		store := NewRootSettingsStore(RootSettingsStoreOptions{
			ConfigPath: configPath,
			HayatePath: filepath.Join(dir, "missing.hayate.jsonc"),
			Replace:    replace,
		})
		return dir, configPath, original, store
	}

	t.Run("revision mismatch is a conflict with no write", func(t *testing.T) {
		replaced := 0
		dir, configPath, original, store := newStore(t, func(target, temp string) error {
			replaced++
			return os.Rename(temp, target)
		})
		revision := store.Load().Revision
		external := append([]byte(nil), original...)
		external = append(external, ' ')
		writeBytes(t, configPath, external)
		_, err := store.AddRoot(revision, `D:\new`)
		requireRootEditError(t, err, RootEditConflict, RootEditReasonRevision)
		if replaced != 0 {
			t.Fatalf("replace called %d times", replaced)
		}
		assertFileBytes(t, configPath, external)
		assertOnlyFiles(t, dir, "config.jsonc")
	})

	t.Run("replace failure keeps original and removes temp", func(t *testing.T) {
		injected := errors.New("injected replace failure")
		dir, configPath, original, store := newStore(t, func(string, string) error { return injected })
		_, err := store.AddRoot(store.Load().Revision, `D:\new`)
		if !errors.Is(err, injected) {
			t.Fatalf("err = %v, want injected failure", err)
		}
		assertFileBytes(t, configPath, original)
		assertOnlyFiles(t, dir, "config.jsonc")
	})

	t.Run("success replaces atomically and keeps other bytes", func(t *testing.T) {
		dir, configPath, original, store := newStore(t, nil)
		before := store.Load()
		after, err := store.AddRoot(before.Revision, `D:\new`)
		if err != nil {
			t.Fatalf("AddRoot: %v", err)
		}
		want := strings.Replace(string(original), `["C:\\work"]`, `["C:\\work", "D:\\new"]`, 1)
		assertFileBytes(t, configPath, []byte(want))
		assertOnlyFiles(t, dir, "config.jsonc")
		if after.Revision == before.Revision || len(after.Config.Roots) != 2 {
			t.Fatalf("after = %+v", after)
		}
		removed, err := store.RemoveRoot(after.Revision, `c:\WORK`)
		if err != nil {
			t.Fatalf("RemoveRoot: %v", err)
		}
		if len(removed.Config.Roots) != 1 || removed.Config.Roots[0].Path != `D:\new` {
			t.Fatalf("removed = %+v", removed.Config.Roots)
		}
		assertFileBytes(t, configPath, []byte(strings.Replace(string(original), `["C:\\work"]`, `["D:\\new"]`, 1)))
	})

	t.Run("protected dacl survives save", func(t *testing.T) {
		_, configPath, _, store := newStore(t, nil)
		sd, err := windows.GetNamedSecurityInfo(configPath, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
		if err != nil {
			t.Fatal(err)
		}
		dacl, _, err := sd.DACL()
		if err != nil {
			t.Fatal(err)
		}
		if err := windows.SetNamedSecurityInfo(configPath, windows.SE_FILE_OBJECT,
			windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := store.AddRoot(store.Load().Revision, `D:\new`); err != nil {
			t.Fatalf("AddRoot: %v", err)
		}
		sd, err = windows.GetNamedSecurityInfo(configPath, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
		if err != nil {
			t.Fatal(err)
		}
		control, _, err := sd.Control()
		if err != nil {
			t.Fatal(err)
		}
		if control&windows.SE_DACL_PROTECTED == 0 {
			t.Fatal("saved config lost its protected DACL")
		}
	})

	t.Run("loads are serialized with save", func(t *testing.T) {
		entered := make(chan struct{})
		release := make(chan struct{})
		_, _, _, store := newStore(t, func(target, temp string) error {
			close(entered)
			<-release
			return os.Rename(temp, target)
		})
		revision := store.Load().Revision
		saveDone := make(chan error, 1)
		go func() {
			_, err := store.AddRoot(revision, `D:\new`)
			saveDone <- err
		}()
		select {
		case <-entered:
		case err := <-saveDone:
			t.Fatalf("AddRoot finished before replace: %v", err)
		}
		loaded := make(chan []Root, 1)
		go func() {
			cfg, err := store.ConfigLoader()()
			if err != nil {
				t.Errorf("ConfigLoader: %v", err)
			}
			loaded <- cfg.Roots
		}()
		select {
		case roots := <-loaded:
			t.Fatalf("load finished during save with roots %+v", roots)
		case <-time.After(50 * time.Millisecond):
		}
		close(release)
		if err := <-saveDone; err != nil {
			t.Fatalf("AddRoot: %v", err)
		}
		roots := <-loaded
		if len(roots) != 2 || roots[1].Path != `D:\new` {
			t.Fatalf("load after save = %+v, want the complete new version", roots)
		}
	})
}
