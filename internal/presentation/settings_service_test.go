//go:build windows

package presentation

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"tenkyu/internal/features/scan"
)

type fakeTrigger struct {
	calls int
	err   error
}

func (f *fakeTrigger) TriggerScan(context.Context) (scan.ScanResult, error) {
	f.calls++
	if f.err != nil {
		return scan.ScanResult{}, f.err
	}
	return scan.ScanResult{Joined: true}, nil
}

type fakePicker struct {
	path string
	err  error
}

func (f fakePicker) PickFolder(context.Context) (string, error) {
	return f.path, f.err
}

type settingsFixture struct {
	base       string
	configPath string
	hayatePath string
	trigger    *fakeTrigger
	svc        *SettingsService
}

func newSettingsFixture(t *testing.T, config, hayate string) settingsFixture {
	t.Helper()
	base := t.TempDir()
	f := settingsFixture{
		base:       base,
		configPath: filepath.Join(base, "config.jsonc"),
		hayatePath: filepath.Join(base, ".hayate.jsonc"),
		trigger:    &fakeTrigger{},
	}
	writeSettingsFile(t, f.configPath, config)
	if hayate != "" {
		writeSettingsFile(t, f.hayatePath, hayate)
	}
	store := scan.NewRootSettingsStore(scan.RootSettingsStoreOptions{
		ConfigPath: f.configPath,
		HayatePath: f.hayatePath,
		Home:       base,
	})
	f.svc = NewSettingsService(store, f.trigger, fakePicker{path: `C:\picked`})
	return f
}

func writeSettingsFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func readSettingsFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return data
}

func configWithRoots(roots ...string) string {
	quoted := make([]string, 0, len(roots))
	for _, root := range roots {
		quoted = append(quoted, strconv.Quote(root))
	}
	return "{\n  // user comment\n  \"version\": 1,\n  \"roots\": [" + strings.Join(quoted, ", ") + "]\n}\n"
}

func requireIPCCode(t *testing.T, err error, code IPCErrorCode, reason string) {
	t.Helper()
	var ipcErr *IPCError
	if !errors.As(err, &ipcErr) {
		t.Fatalf("error = %v, want IPCError %s", err, code)
	}
	if ipcErr.Code != code || (reason != "" && ipcErr.ReasonCode != reason) {
		t.Fatalf("error = %+v, want code %s reason %q", ipcErr, code, reason)
	}
}

func TestSettingsService(t *testing.T) {
	ctx := context.Background()

	t.Run("GetRootSettings reports sources, states, hayate and revision", func(t *testing.T) {
		base := t.TempDir()
		cfgRoot := filepath.Join(base, "cfg")
		f := newSettingsFixture(t, configWithRoots(cfgRoot), `{
  "roots": [
    {"env": "windows", "path": "~/hay"},
    {"env": "windows", "path": `+strconv.Quote(filepath.Join(cfgRoot, "inner"))+`},
    {"env": "wsl", "path": "/home/me/src", "distro": "Ubuntu"},
    {"env": "wsl", "path": "/home/no-distro"},
  ],
}`)
		got, err := f.svc.GetRootSettings()
		if err != nil {
			t.Fatalf("GetRootSettings: %v", err)
		}
		if got.ConfigPath != f.configPath || got.ConfigError != nil {
			t.Fatalf("config = %q %+v", got.ConfigPath, got.ConfigError)
		}
		if got.Revision == "" {
			t.Fatal("revision is empty")
		}
		if len(got.Roots) != 4 {
			t.Fatalf("roots = %+v, want 4", got.Roots)
		}
		first := got.Roots[0]
		if first.Source != scan.RootSourceConfig || first.Path != cfgRoot || !first.Scanned ||
			first.Environment != scan.EnvironmentWindows {
			t.Fatalf("config row = %+v", first)
		}
		if got.Roots[1].Source != scan.RootSourceHayate || got.Roots[1].Path != filepath.Join(f.base, "hay") {
			t.Fatalf("hayate ~ row = %+v", got.Roots[1])
		}
		inner := got.Roots[2]
		if inner.Scanned || inner.CoveredBy != cfgRoot {
			t.Fatalf("covered row = %+v, want covered by %q", inner, cfgRoot)
		}
		wsl := got.Roots[3]
		if wsl.Environment != scan.EnvironmentWSL2 || wsl.Path != `\\wsl.localhost\Ubuntu\home\me\src` {
			t.Fatalf("wsl row = %+v", wsl)
		}
		if got.Hayate.Path != f.hayatePath || got.Hayate.State != scan.HayateStateLoaded || got.Hayate.Error != "" {
			t.Fatalf("hayate = %+v", got.Hayate)
		}
		if len(got.Hayate.Excluded) != 1 || got.Hayate.Excluded[0].Number != 4 ||
			got.Hayate.Excluded[0].Reason != scan.HayateExcludedMissingDistro {
			t.Fatalf("excluded = %+v", got.Hayate.Excluded)
		}
	})

	t.Run("hayate missing and syntax error states", func(t *testing.T) {
		f := newSettingsFixture(t, configWithRoots(), "")
		got, err := f.svc.GetRootSettings()
		if err != nil || got.Hayate.State != scan.HayateStateMissing || got.Hayate.Error != "" {
			t.Fatalf("missing hayate = %+v, %v", got.Hayate, err)
		}
		writeSettingsFile(t, f.hayatePath, "{ roots: [ ")
		got, err = f.svc.GetRootSettings()
		if err != nil || got.Hayate.State != scan.HayateStateError || got.Hayate.Error == "" {
			t.Fatalf("broken hayate = %+v, %v", got.Hayate, err)
		}
	})

	t.Run("AddRoot saves, rescans once and returns new settings", func(t *testing.T) {
		f := newSettingsFixture(t, configWithRoots(), "")
		before, _ := f.svc.GetRootSettings()
		added := filepath.Join(f.base, `new "dir"`)
		res, err := f.svc.AddRoot(ctx, added, before.Revision)
		if err != nil {
			t.Fatalf("AddRoot: %v", err)
		}
		if f.trigger.calls != 1 {
			t.Fatalf("trigger calls = %d, want 1", f.trigger.calls)
		}
		if res.Scan == nil || !res.Scan.Joined || res.ScanError != nil {
			t.Fatalf("scan = %+v, scan error = %+v", res.Scan, res.ScanError)
		}
		if len(res.Settings.Roots) != 1 || res.Settings.Roots[0].Path != added {
			t.Fatalf("settings roots = %+v", res.Settings.Roots)
		}
		if res.Settings.Revision == before.Revision {
			t.Fatal("revision did not change after save")
		}
		data := readSettingsFile(t, f.configPath)
		if !bytes.Contains(data, []byte("// user comment")) || !bytes.Contains(data, []byte(strconv.Quote(added))) {
			t.Fatalf("config = %s", data)
		}
	})

	t.Run("RemoveRoot saves and rescans once", func(t *testing.T) {
		root := `C:\work\remove-me`
		f := newSettingsFixture(t, configWithRoots(root), "")
		before, _ := f.svc.GetRootSettings()
		res, err := f.svc.RemoveRoot(ctx, root, before.Revision)
		if err != nil {
			t.Fatalf("RemoveRoot: %v", err)
		}
		if f.trigger.calls != 1 || len(res.Settings.Roots) != 0 {
			t.Fatalf("calls = %d, roots = %+v", f.trigger.calls, res.Settings.Roots)
		}
		if bytes.Contains(readSettingsFile(t, f.configPath), []byte("remove-me")) {
			t.Fatal("root still in config")
		}
	})

	t.Run("rescan failure after save is reported without failing the edit", func(t *testing.T) {
		f := newSettingsFixture(t, configWithRoots(), "")
		f.trigger.err = errors.New("boom")
		before, _ := f.svc.GetRootSettings()
		res, err := f.svc.AddRoot(ctx, `C:\work\a`, before.Revision)
		if err != nil {
			t.Fatalf("AddRoot: %v", err)
		}
		if res.Scan != nil || res.ScanError == nil || res.ScanError.Code != IPCErrorIOError {
			t.Fatalf("scan = %+v, scan error = %+v", res.Scan, res.ScanError)
		}
	})

	t.Run("rejections map to IPC errors and leave config untouched", func(t *testing.T) {
		existing := `C:\work\proj`
		hayate := `{"roots": [{"env": "windows", "path": "C:\\hay"}]}`
		cases := []struct {
			name   string
			remove bool
			path   string
			rev    func(string) string
			code   IPCErrorCode
			reason scan.RootEditReason
			detail string
		}{
			{name: "empty", path: "  ", code: IPCErrorInvalidInput, reason: scan.RootEditReasonInvalidPath},
			{name: "general UNC", path: `\\server\share\x`, code: IPCErrorInvalidInput, reason: scan.RootEditReasonInvalidPath},
			{name: "parent ref", path: `C:\work\..\x`, code: IPCErrorInvalidInput, reason: scan.RootEditReasonInvalidPath},
			{name: "duplicate", path: `c:\WORK\proj`, code: IPCErrorInvalidInput, reason: scan.RootEditReasonDuplicate, detail: existing},
			{name: "contained", path: `C:\work\proj\sub`, code: IPCErrorInvalidInput, reason: scan.RootEditReasonContainment, detail: existing},
			{name: "contains", path: `C:\work`, code: IPCErrorInvalidInput, reason: scan.RootEditReasonContainment},
			{name: "hayate covered", path: `C:\hay\inner`, code: IPCErrorInvalidInput, reason: scan.RootEditReasonHayateCovered, detail: `C:\hay`},
			{name: "remove unknown", remove: true, path: `C:\other`, code: IPCErrorNotFound, reason: scan.RootEditReasonNotRegistered},
			{name: "remove hayate root", remove: true, path: `C:\hay`, code: IPCErrorNotFound, reason: scan.RootEditReasonNotRegistered},
			{
				name: "stale revision", path: `C:\fresh`, code: IPCErrorConflict, reason: scan.RootEditReasonRevision,
				rev: func(string) string { return "stale" },
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				f := newSettingsFixture(t, configWithRoots(existing), hayate)
				before := readSettingsFile(t, f.configPath)
				settings, _ := f.svc.GetRootSettings()
				revision := settings.Revision
				if tc.rev != nil {
					revision = tc.rev(revision)
				}
				var err error
				if tc.remove {
					_, err = f.svc.RemoveRoot(ctx, tc.path, revision)
				} else {
					_, err = f.svc.AddRoot(ctx, tc.path, revision)
				}
				requireIPCCode(t, err, tc.code, string(tc.reason))
				var ipcErr *IPCError
				if errors.As(err, &ipcErr) && tc.detail != "" && ipcErr.Detail != tc.detail {
					t.Fatalf("detail = %q, want %q", ipcErr.Detail, tc.detail)
				}
				if !bytes.Equal(readSettingsFile(t, f.configPath), before) {
					t.Fatal("config changed after rejection")
				}
				if f.trigger.calls != 0 {
					t.Fatalf("trigger calls = %d, want 0", f.trigger.calls)
				}
			})
		}
	})

	t.Run("external change after read is a conflict", func(t *testing.T) {
		f := newSettingsFixture(t, configWithRoots(), "")
		settings, _ := f.svc.GetRootSettings()
		changed := configWithRoots(`C:\external`)
		writeSettingsFile(t, f.configPath, changed)
		_, err := f.svc.AddRoot(ctx, `C:\mine`, settings.Revision)
		requireIPCCode(t, err, IPCErrorConflict, string(scan.RootEditReasonRevision))
		if string(readSettingsFile(t, f.configPath)) != changed || f.trigger.calls != 0 {
			t.Fatal("config overwritten or scan triggered after conflict")
		}
	})

	t.Run("config error is shown and blocks edits", func(t *testing.T) {
		broken := "{ \"version\": 1, \"roots\": [ "
		f := newSettingsFixture(t, broken, "")
		got, err := f.svc.GetRootSettings()
		if err != nil {
			t.Fatalf("GetRootSettings: %v", err)
		}
		if got.ConfigError == nil || got.ConfigError.Kind != string(scan.ConfigErrorSyntax) || got.ConfigPath != f.configPath {
			t.Fatalf("config error = %+v path %q", got.ConfigError, got.ConfigPath)
		}
		_, err = f.svc.AddRoot(ctx, `C:\work\a`, got.Revision)
		requireIPCCode(t, err, IPCErrorInvalidInput, string(scan.ConfigErrorSyntax))
		_, err = f.svc.RemoveRoot(ctx, `C:\work\a`, got.Revision)
		requireIPCCode(t, err, IPCErrorInvalidInput, string(scan.ConfigErrorSyntax))
		if string(readSettingsFile(t, f.configPath)) != broken || f.trigger.calls != 0 {
			t.Fatal("broken config overwritten or scan triggered")
		}
	})

	t.Run("PickFolder returns the picked path, empty on cancel, io_error on failure", func(t *testing.T) {
		svc := NewSettingsService(nil, nil, fakePicker{path: `\\wsl.localhost\Ubuntu\home`})
		if got, err := svc.PickFolder(ctx); err != nil || got != `\\wsl.localhost\Ubuntu\home` {
			t.Fatalf("PickFolder = %q, %v", got, err)
		}
		svc = NewSettingsService(nil, nil, fakePicker{})
		if got, err := svc.PickFolder(ctx); err != nil || got != "" {
			t.Fatalf("cancelled PickFolder = %q, %v", got, err)
		}
		svc = NewSettingsService(nil, nil, fakePicker{err: errors.New("com failure")})
		_, err := svc.PickFolder(ctx)
		requireIPCCode(t, err, IPCErrorIOError, "")
	})

	t.Run("uninitialized service returns io_error", func(t *testing.T) {
		svc := NewSettingsService(nil, nil, nil)
		_, err := svc.GetRootSettings()
		requireIPCCode(t, err, IPCErrorIOError, "")
		_, err = svc.AddRoot(ctx, `C:\x`, "")
		requireIPCCode(t, err, IPCErrorIOError, "")
		_, err = svc.PickFolder(ctx)
		requireIPCCode(t, err, IPCErrorIOError, "")
	})
}
