package scan

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tailscale/hujson"
)

const testHome = `C:\Users\me`

func TestParseHayateRoots(t *testing.T) {
	t.Run("converts windows and wsl roots from jsonc", func(t *testing.T) {
		body := string(utf8BOM) + `{
  // hayate settings
  "mode": "deep",
  "roots": [
    {"env": "windows", "path": "~"},
    {"env": "windows", "path": "~/src", "mode": "shallow", "markers": [".git"], "max_depth": 3},
    {"env": "windows", "path": "~\\work\\a"},
    {"env": "windows", "path": "D:/projects/x"},
    {"env": "wsl", "distro": "Ubuntu", "path": "/home/me/src"}, // trailing comma follows
  ],
  "actions": [{"name": "open"}],
}`
		roots, excluded, err := ParseHayateRoots([]byte(body), testHome)
		if err != nil {
			t.Fatalf("ParseHayateRoots: %v", err)
		}
		if len(excluded) != 0 {
			t.Fatalf("excluded = %+v, want none", excluded)
		}
		want := []struct {
			path string
			env  Environment
		}{
			{`C:\Users\me`, EnvironmentWindows},
			{`C:\Users\me\src`, EnvironmentWindows},
			{`C:\Users\me\work\a`, EnvironmentWindows},
			{`D:\projects\x`, EnvironmentWindows},
			{`\\wsl.localhost\Ubuntu\home\me\src`, EnvironmentWSL2},
		}
		if len(roots) != len(want) {
			t.Fatalf("roots = %+v, want %d entries", roots, len(want))
		}
		for i, w := range want {
			if roots[i].Path != w.path || roots[i].Environment != w.env || roots[i].Key == "" {
				t.Fatalf("roots[%d] = %+v, want path %q env %q", i, roots[i], w.path, w.env)
			}
		}
	})

	t.Run("excludes invalid entries with number and reason", func(t *testing.T) {
		body := `{"roots": [
  {"env": "mac", "path": "/Users/me"},
  {"env": "wsl", "path": "/home/me"},
  {"env": "wsl", "distro": "Ubuntu", "path": "home/me"},
  {"env": "wsl", "distro": "Ubuntu", "path": "~"},
  {"env": "windows", "path": "\\\\server\\share\\x"},
  {"env": "windows", "path": "C:\\work\\..\\other"},
  {"env": "windows", "path": "C:\\work\\CON"},
  {"path": "C:\\noenv"},
  "C:\\not-an-object",
  {"env": "windows"},
  {"env": "wsl", "distro": "Ubuntu/evil", "path": "/home"},
  {"env": "windows", "path": "relative\\dir"},
  {"env": "windows", "path": "C:\\keep"}
]}`
		roots, excluded, err := ParseHayateRoots([]byte(body), testHome)
		if err != nil {
			t.Fatalf("ParseHayateRoots: %v", err)
		}
		if len(roots) != 1 || roots[0].Path != `C:\keep` {
			t.Fatalf("roots = %+v, want only C:\\keep", roots)
		}
		want := []HayateExclusion{
			{Number: 1, Reason: HayateExcludedUnknownEnv},
			{Number: 2, Reason: HayateExcludedMissingDistro},
			{Number: 3, Reason: HayateExcludedWSLNotAbs},
			{Number: 4, Reason: HayateExcludedWSLNotAbs},
			{Number: 5, Reason: HayateExcludedInvalidPath},
			{Number: 6, Reason: HayateExcludedInvalidPath},
			{Number: 7, Reason: HayateExcludedInvalidPath},
			{Number: 8, Reason: HayateExcludedUnknownEnv},
			{Number: 9, Reason: HayateExcludedInvalidEntry},
			{Number: 10, Reason: HayateExcludedMissingPath},
			{Number: 11, Reason: HayateExcludedInvalidDistro},
			{Number: 12, Reason: HayateExcludedInvalidPath},
		}
		if len(excluded) != len(want) {
			t.Fatalf("excluded = %+v, want %d entries", excluded, len(want))
		}
		for i, w := range want {
			if excluded[i].Number != w.Number || excluded[i].Reason != w.Reason {
				t.Fatalf("excluded[%d] = %+v, want %+v", i, excluded[i], w)
			}
		}
	})

	t.Run("home tilde without home is excluded", func(t *testing.T) {
		_, excluded, err := ParseHayateRoots([]byte(`{"roots":[{"env":"windows","path":"~/x"}]}`), "")
		if err != nil {
			t.Fatal(err)
		}
		if len(excluded) != 1 || excluded[0].Reason != HayateExcludedNoHome {
			t.Fatalf("excluded = %+v", excluded)
		}
	})

	t.Run("file level errors", func(t *testing.T) {
		for name, body := range map[string]string{
			"syntax":         `{"roots": [`,
			"roots object":   `{"roots": {}}`,
			"roots string":   `{"roots": "C:\\x"}`,
			"top level list": `[]`,
		} {
			if _, _, err := ParseHayateRoots([]byte(body), testHome); err == nil {
				t.Fatalf("%s: expected error", name)
			}
		}
	})
}

func TestLoadHayateFileStates(t *testing.T) {
	dir := t.TempDir()
	hayatePath := filepath.Join(dir, ".hayate.jsonc")
	t.Setenv(hayatePathEnv, hayatePath)
	if got := DefaultHayatePath(testHome); got != hayatePath {
		t.Fatalf("DefaultHayatePath = %q, want env override %q", got, hayatePath)
	}

	missing := LoadHayateRoots(DefaultHayatePath(testHome), testHome)
	if missing.State != HayateStateMissing || missing.Err != nil || len(missing.Roots) != 0 {
		t.Fatalf("missing = %+v", missing)
	}

	for name, body := range map[string]string{
		"syntax":            `{"roots": [}`,
		"roots not array":   `{"roots": {"env": "windows"}}`,
		"too large to read": `{"roots": []}` + strings.Repeat(" ", int(MaxSettingsFileBytes)),
	} {
		if err := os.WriteFile(hayatePath, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		got := LoadHayateRoots(hayatePath, testHome)
		if got.State != HayateStateError || got.Err == nil || len(got.Roots) != 0 {
			t.Fatalf("%s: got %+v, want error state", name, got)
		}
	}

	if err := os.Remove(hayatePath); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(hayatePath, 0o700); err != nil {
		t.Fatal(err)
	}
	unreadable := LoadHayateRoots(hayatePath, testHome)
	if unreadable.State != HayateStateError || unreadable.Err == nil {
		t.Fatalf("unreadable = %+v, want error state", unreadable)
	}
	if err := os.Remove(hayatePath); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(hayatePath, []byte(`{"roots":[{"env":"windows","path":"~/a"},{"env":"x","path":"C:\\b"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded := LoadHayateRoots(hayatePath, testHome)
	if loaded.State != HayateStateLoaded || loaded.Err != nil || len(loaded.Roots) != 1 || len(loaded.Excluded) != 1 {
		t.Fatalf("loaded = %+v", loaded)
	}
	if loaded.Path != hayatePath {
		t.Fatalf("loaded.Path = %q", loaded.Path)
	}

	errSettings := NewRootSettings(NewConfigNoErr(t, []string{`C:\work`}), nil,
		HayateRoots{Path: hayatePath, State: HayateStateError, Err: errors.New("broken")})
	_, err := errSettings.ScanConfig()
	requireConfigErrorKind(t, err, ConfigErrorHayate)
}

func TestMergeRoots(t *testing.T) {
	t.Run("config internal conflicts stay config errors", func(t *testing.T) {
		_, err := NewConfig(ConfigVersion, []string{`C:\work`, `c:\WORK`}, parseRoot)
		requireConfigErrorKind(t, err, ConfigErrorDuplicate)
		_, err = NewConfig(ConfigVersion, []string{`C:\work`, `C:\work\app`}, parseRoot)
		requireConfigErrorKind(t, err, ConfigErrorContainment)
	})

	t.Run("windows duplicates keep config and containment keeps outer", func(t *testing.T) {
		config := NewConfigNoErr(t, []string{`C:\work`, `E:\inner\app`})
		hayate := []Root{
			mustRoot(t, `c:\WORK`),
			mustRoot(t, `C:\work\app`),
			mustRoot(t, `D:\x`),
			mustRoot(t, `D:\x\y`),
			mustRoot(t, `D:\X`),
			mustRoot(t, `E:\inner`),
		}
		entries := MergeRoots(config.Roots, hayate)
		want := []struct {
			path    string
			source  RootSource
			covered string
		}{
			{`C:\work`, RootSourceConfig, ""},
			{`E:\inner\app`, RootSourceConfig, `E:\inner`},
			{`c:\WORK`, RootSourceHayate, `C:\work`},
			{`C:\work\app`, RootSourceHayate, `C:\work`},
			{`D:\x`, RootSourceHayate, ""},
			{`D:\x\y`, RootSourceHayate, `D:\x`},
			{`D:\X`, RootSourceHayate, `D:\x`},
			{`E:\inner`, RootSourceHayate, ""},
		}
		assertEntries(t, entries, want)

		settings := NewRootSettings(config, nil, HayateRoots{State: HayateStateLoaded, Roots: hayate})
		scanConfig, err := settings.ScanConfig()
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, r := range scanConfig.Roots {
			got = append(got, r.Path)
		}
		if strings.Join(got, "|") != `C:\work|D:\x|E:\inner` {
			t.Fatalf("scan roots = %v", got)
		}
	})

	t.Run("outermost container wins across nested hayate roots", func(t *testing.T) {
		entries := MergeRoots(nil, []Root{mustRoot(t, `C:\a\b\c`), mustRoot(t, `C:\a\b`), mustRoot(t, `C:\a`)})
		assertEntries(t, entries, []struct {
			path    string
			source  RootSource
			covered string
		}{
			{`C:\a\b\c`, RootSourceHayate, `C:\a`},
			{`C:\a\b`, RootSourceHayate, `C:\a`},
			{`C:\a`, RootSourceHayate, ""},
		})
	})

	t.Run("wsl compares components case sensitively except distro", func(t *testing.T) {
		config := NewConfigNoErr(t, []string{`\\wsl.localhost\Ubuntu\home\dev`})
		hayate := []Root{
			mustRoot(t, `\\wsl.localhost\ubuntu\home\dev`),
			mustRoot(t, `\\wsl.localhost\Ubuntu\home\Dev`),
			mustRoot(t, `\\wsl.localhost\Ubuntu\home\devx`),
			mustRoot(t, `\\wsl.localhost\Ubuntu\home\dev\app`),
			mustRoot(t, `C:\home\dev`),
		}
		assertEntries(t, MergeRoots(config.Roots, hayate), []struct {
			path    string
			source  RootSource
			covered string
		}{
			{`\\wsl.localhost\Ubuntu\home\dev`, RootSourceConfig, ""},
			{`\\wsl.localhost\ubuntu\home\dev`, RootSourceHayate, `\\wsl.localhost\Ubuntu\home\dev`},
			{`\\wsl.localhost\Ubuntu\home\Dev`, RootSourceHayate, ""},
			{`\\wsl.localhost\Ubuntu\home\devx`, RootSourceHayate, ""},
			{`\\wsl.localhost\Ubuntu\home\dev\app`, RootSourceHayate, `\\wsl.localhost\Ubuntu\home\dev`},
			{`C:\home\dev`, RootSourceHayate, ""},
		})
	})
}

func assertEntries(t *testing.T, entries []RootEntry, want []struct {
	path    string
	source  RootSource
	covered string
}) {
	t.Helper()
	if len(entries) != len(want) {
		t.Fatalf("entries = %+v, want %d", entries, len(want))
	}
	for i, w := range want {
		e := entries[i]
		covered := ""
		if e.CoveredBy != nil {
			covered = e.CoveredBy.Path
		}
		if e.Root.Path != w.path || e.Source != w.source || covered != w.covered {
			t.Fatalf("entries[%d] = {%q %q covered=%q}, want {%q %q covered=%q}",
				i, e.Root.Path, e.Source, covered, w.path, w.source, w.covered)
		}
		if e.Scanned() != (w.covered == "") {
			t.Fatalf("entries[%d].Scanned() = %v", i, e.Scanned())
		}
	}
}

func TestConfigRootsEdit(t *testing.T) {
	t.Run("replace keeps bytes outside roots with CRLF and comments", func(t *testing.T) {
		original := "{\r\n  // registered roots\r\n  \"version\": 1, /* keep */\r\n  \"roots\": [\r\n    \"C:\\\\a\" // old\r\n  ],\r\n  \"other\": {\"k\": [1, 2,],},\r\n}\r\n"
		updated, err := ReplaceConfigRoots([]byte(original), []string{`C:\a`, `D:\b "q"\c`})
		if err != nil {
			t.Fatalf("ReplaceConfigRoots: %v", err)
		}
		start := strings.Index(original, "[\r\n    ")
		end := strings.Index(original, "  ],") + len("  ]")
		wantArray := "[\r\n    \"C:\\\\a\",\r\n    \"D:\\\\b \\\"q\\\"\\\\c\"\r\n  ]"
		want := original[:start] + wantArray + original[end:]
		if string(updated) != want {
			t.Fatalf("updated =\n%q\nwant\n%q", updated, want)
		}
		assertRootsRoundTrip(t, updated, []string{`C:\a`, `D:\b "q"\c`})
	})

	t.Run("single line stays single line and bom is dropped", func(t *testing.T) {
		original := string(utf8BOM) + `{"version":1,"roots":["C:\\a"],"x":"<&>"}` + "\n"
		updated, err := ReplaceConfigRoots([]byte(original), nil)
		if err != nil {
			t.Fatal(err)
		}
		if string(updated) != `{"version":1,"roots":[],"x":"<&>"}`+"\n" {
			t.Fatalf("updated = %q", updated)
		}
		updated, err = ReplaceConfigRoots(updated, []string{`C:\x<&>`, `\\wsl.localhost\Ubuntu\home`})
		if err != nil {
			t.Fatal(err)
		}
		if string(updated) != `{"version":1,"roots":["C:\\x<&>", "\\\\wsl.localhost\\Ubuntu\\home"],"x":"<&>"}`+"\n" {
			t.Fatalf("updated = %q", updated)
		}
	})

	t.Run("missing roots key is inserted", func(t *testing.T) {
		updated, err := ReplaceConfigRoots([]byte("{\"version\":1}\n"), []string{`C:\a`})
		if err != nil {
			t.Fatal(err)
		}
		if string(updated) != "{\"roots\":[\"C:\\\\a\"],\"version\":1}\n" {
			t.Fatalf("updated = %q", updated)
		}
		assertRootsRoundTrip(t, updated, []string{`C:\a`})
	})

	t.Run("plans reject invalid duplicate contained hayate and unknown", func(t *testing.T) {
		config := NewConfigNoErr(t, []string{`C:\work`})
		settings := NewRootSettings(config, nil, HayateRoots{
			State: HayateStateLoaded,
			Roots: []Root{mustRoot(t, `D:\hayate`)},
		})
		settings.RawRoots = []string{`C:\work`}
		addCases := []struct {
			raw    string
			kind   RootEditKind
			reason RootEditReason
		}{
			{"", RootEditInvalidInput, RootEditReasonInvalidPath},
			{`\\server\share`, RootEditInvalidInput, RootEditReasonInvalidPath},
			{`C:\x\CON`, RootEditInvalidInput, RootEditReasonInvalidPath},
			{`C:\x\..\y`, RootEditInvalidInput, RootEditReasonInvalidPath},
			{`C:\x\file:stream`, RootEditInvalidInput, RootEditReasonInvalidPath},
			{`C:\x\trailing.`, RootEditInvalidInput, RootEditReasonInvalidPath},
			{`c:\WORK`, RootEditInvalidInput, RootEditReasonDuplicate},
			{`C:\work\app`, RootEditInvalidInput, RootEditReasonContainment},
			{`C:\`, RootEditInvalidInput, RootEditReasonContainment},
			{`d:\HAYATE`, RootEditInvalidInput, RootEditReasonHayateCovered},
			{`D:\hayate\inner`, RootEditInvalidInput, RootEditReasonHayateCovered},
		}
		for _, c := range addCases {
			_, err := PlanAddRoot(settings, c.raw, parseRoot)
			requireRootEditError(t, err, c.kind, c.reason)
		}
		next, err := PlanAddRoot(settings, `D:\`, parseRoot)
		if err != nil || strings.Join(next, "|") != `C:\work|D:\` {
			t.Fatalf("adding root that contains hayate root: next=%v err=%v", next, err)
		}
		_, err = PlanRemoveRoot(settings, `D:\hayate`, parseRoot)
		requireRootEditError(t, err, RootEditNotFound, RootEditReasonNotRegistered)
		next, err = PlanRemoveRoot(settings, `c:\work\.`, parseRoot)
		if err != nil || len(next) != 0 {
			t.Fatalf("remove: next=%v err=%v", next, err)
		}
		requireRootEditError(t, CheckRevision(settings, "stale"), RootEditConflict, RootEditReasonRevision)

		broken := NewRootSettings(Config{}, &ConfigError{Kind: ConfigErrorSyntax}, HayateRoots{})
		if _, err := PlanAddRoot(broken, `E:\x`, parseRoot); err == nil {
			t.Fatal("config error must block add")
		}
		if _, err := PlanRemoveRoot(broken, `E:\x`, parseRoot); err == nil {
			t.Fatal("config error must block remove")
		}
	})

	t.Run("store writes nothing on rejection", func(t *testing.T) {
		dir := t.TempDir()
		configPath := filepath.Join(dir, "config.jsonc")
		hayatePath := filepath.Join(dir, ".hayate.jsonc")
		original := []byte("{\n  // mine\n  \"version\": 1,\n  \"roots\": [\"C:\\\\work\"]\n}\n")
		writeBytes(t, configPath, original)
		writeBytes(t, hayatePath, []byte(`{"roots":[{"env":"windows","path":"~/hay"}]}`))
		replaceCalls := 0
		store := NewRootSettingsStore(RootSettingsStoreOptions{
			ConfigPath: configPath,
			HayatePath: hayatePath,
			Home:       `D:\home`,
			Replace: func(target, temp string) error {
				replaceCalls++
				return os.Rename(temp, target)
			},
		})
		revision := store.Load().Revision
		rejects := []func() error{
			func() error { _, err := store.AddRoot(revision, `\\server\share`); return err },
			func() error { _, err := store.AddRoot(revision, `C:\WORK`); return err },
			func() error { _, err := store.AddRoot(revision, `C:\work\sub`); return err },
			func() error { _, err := store.AddRoot(revision, `D:\home\hay\x`); return err },
			func() error { _, err := store.RemoveRoot(revision, `D:\home\hay`); return err },
			func() error { _, err := store.AddRoot("stale", `E:\new`); return err },
		}
		for i, reject := range rejects {
			var editErr *RootEditError
			if err := reject(); !errors.As(err, &editErr) {
				t.Fatalf("reject[%d]: err = %v, want RootEditError", i, err)
			}
		}
		if replaceCalls != 0 {
			t.Fatalf("replace called %d times on rejection", replaceCalls)
		}
		assertFileBytes(t, configPath, original)
		assertOnlyFiles(t, dir, "config.jsonc", ".hayate.jsonc")
	})
}

func assertRootsRoundTrip(t *testing.T, data []byte, want []string) {
	t.Helper()
	value, err := hujson.Parse(data)
	if err != nil {
		t.Fatalf("parse updated: %v", err)
	}
	value.Standardize()
	var file configFile
	if err := json.Unmarshal(value.Pack(), &file); err != nil {
		t.Fatal(err)
	}
	if strings.Join(file.Roots, "|") != strings.Join(want, "|") {
		t.Fatalf("roots = %q, want %q", file.Roots, want)
	}
}

func requireRootEditError(t *testing.T, err error, kind RootEditKind, reason RootEditReason) {
	t.Helper()
	var editErr *RootEditError
	if !errors.As(err, &editErr) {
		t.Fatalf("err = %v, want RootEditError %s/%s", err, kind, reason)
	}
	if editErr.Kind != kind || editErr.Reason != reason {
		t.Fatalf("err = %s/%s (%v), want %s/%s", editErr.Kind, editErr.Reason, err, kind, reason)
	}
}

func writeBytes(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func assertFileBytes(t *testing.T, path string, want []byte) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Fatalf("%s = %q, want %q", filepath.Base(path), got, want)
	}
}

func assertOnlyFiles(t *testing.T, dir string, names ...string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := make(map[string]bool, len(names))
	for _, n := range names {
		want[n] = true
	}
	for _, e := range entries {
		if !want[e.Name()] {
			t.Fatalf("unexpected file left in %s: %s", dir, e.Name())
		}
	}
	if len(entries) != len(names) {
		t.Fatalf("entries = %d, want %d", len(entries), len(names))
	}
}
