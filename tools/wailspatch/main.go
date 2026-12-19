// Command wailspatch builds the patched Wails v3 module tree from the pinned module cache (ADR-010).
package main

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"go/format"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const (
	wailsModulePath = "github.com/wailsapp/wails/v3"
	wailsVersion    = "v3.0.0"
	markerName      = ".tenkyu-wails-patch"
	// Bump when the edits below change without the embedded files changing.
	patchRevision = "10a-1"
	fileMode      = 0o644
	dirMode       = 0o755
)

//go:embed files/*.go.txt
var patchFiles embed.FS

// Pinned SHA-256 of the cache files that the edits rewrite.
var pinnedSources = map[string]string{
	"go.mod":                                    "3ebbb0bb7aeea65ef7ec4d89271630fbacca46f9629c5b9dab42d34bffb59a24",
	"internal/webview2/pkg/edge/chromium.go":    "888e9594492b0cb9655bdb3d206d8504943ab3546a6dd6ca4dbe2a2b6140d431",
	"pkg/application/webview_window_windows.go": "4efc69a4af30eb970313142c3c61f6c14a50aa7f0a3c5a8271da036f0e7f0572",
	"pkg/application/webview_window_options.go": "153b19915e180d6f4d664539e76ef3e52e64a0995bd33d09919e5a3bc62a4eb6",
}

var addedFiles = map[string]string{
	"files/edge_tenkyu_navigation.go.txt":                "internal/webview2/pkg/edge/tenkyu_navigation.go",
	"files/application_tenkyu_navigation.go.txt":         "pkg/application/tenkyu_navigation.go",
	"files/application_tenkyu_navigation_windows.go.txt": "pkg/application/tenkyu_navigation_windows.go",
}

type edit struct {
	file   string
	anchor string
	with   string
}

var edits = []edit{
	{
		file:   "internal/webview2/pkg/edge/chromium.go",
		anchor: "\tprocessFailed                    *ICoreWebView2ProcessFailedEventHandler\n",
		with: "\tprocessFailed                    *ICoreWebView2ProcessFailedEventHandler\n" +
			"\tnewWindowRequested *ICoreWebView2NewWindowRequestedEventHandler\n",
	},
	{
		file:   "internal/webview2/pkg/edge/chromium.go",
		anchor: "\tNavigationStartingCallback               func(sender *ICoreWebView2)\n",
		with: "\tNavigationStartingCallback               func(sender *ICoreWebView2)\n" +
			"\tNavigationStartingArgsCallback func(sender *ICoreWebView2, args *ICoreWebView2NavigationStartingEventArgs)\n" +
			"\tNewWindowRequestedCallback func(sender *ICoreWebView2, args *ICoreWebView2NewWindowRequestedEventArgs)\n",
	},
	{
		file:   "internal/webview2/pkg/edge/chromium.go",
		anchor: "\te.processFailed = newICoreWebView2ProcessFailedEventHandler(e)\n",
		with: "\te.processFailed = newICoreWebView2ProcessFailedEventHandler(e)\n" +
			"\te.newWindowRequested = newICoreWebView2NewWindowRequestedEventHandler(e)\n",
	},
	{
		file:   "internal/webview2/pkg/edge/chromium.go",
		anchor: "\te.NavigationStartingCallback = nil\n",
		with: "\te.NavigationStartingCallback = nil\n" +
			"\te.NavigationStartingArgsCallback = nil\n" +
			"\te.NewWindowRequestedCallback = nil\n",
	},
	{
		file: "internal/webview2/pkg/edge/chromium.go",
		anchor: "func (e *Chromium) NavigationStarting(sender *ICoreWebView2, _ *IUnknown) uintptr {\n" +
			"\tif !e.shuttingDown && e.NavigationStartingCallback != nil {\n",
		with: "func (e *Chromium) NavigationStarting(sender *ICoreWebView2, args *IUnknown) uintptr {\n" +
			"\tif !e.shuttingDown && e.NavigationStartingArgsCallback != nil {\n" +
			"\t\te.NavigationStartingArgsCallback(sender, (*ICoreWebView2NavigationStartingEventArgs)(unsafe.Pointer(args)))\n" +
			"\t}\n" +
			"\tif !e.shuttingDown && e.NavigationStartingCallback != nil {\n",
	},
	{
		file:   "internal/webview2/pkg/edge/chromium.go",
		anchor: "\terr = e.webview.AddProcessFailed(e.processFailed, &token)\n",
		with: "\terr = e.webview.AddNewWindowRequested(e.newWindowRequested, &token)\n" +
			"\tif err != nil {\n" +
			"\t\treturn e.initializationFailed(err)\n" +
			"\t}\n" +
			"\terr = e.webview.AddProcessFailed(e.processFailed, &token)\n",
	},
	{
		file:   "pkg/application/webview_window_windows.go",
		anchor: "\tchromium.NavigationStartingCallback = w.navigationStarting\n",
		with: "\tchromium.NavigationStartingCallback = w.navigationStarting\n" +
			"\tchromium.NavigationStartingArgsCallback = w.tenkyuNavigationStarting\n" +
			"\tchromium.NewWindowRequestedCallback = w.tenkyuNewWindowRequested\n",
	},
	{
		file:   "pkg/application/webview_window_options.go",
		anchor: "type WindowsWindow struct {\n",
		with: "type WindowsWindow struct {\n" +
			"\t// NavigationStarting is called before each top-level navigation (tenkyu patch, ADR-010).\n" +
			"\tNavigationStarting func(event WebviewNavigationStartingEvent)\n\n" +
			"\t// NewWindowRequested is called when the page requests a new window (tenkyu patch, ADR-010).\n" +
			"\tNewWindowRequested func(event WebviewNewWindowRequestedEvent)\n\n",
	},
}

func main() {
	dest := flag.String("dest", "", "output directory for the patched module")
	flag.Parse()
	if err := run(*dest); err != nil {
		fmt.Fprintln(os.Stderr, "wailspatch:", err)
		os.Exit(1)
	}
}

func run(dest string) error {
	if dest == "" {
		return errors.New("-dest is required")
	}
	dest, err := filepath.Abs(dest)
	if err != nil {
		return err
	}
	fingerprint, err := patchFingerprint()
	if err != nil {
		return err
	}
	current, err := os.ReadFile(filepath.Join(dest, markerName))
	switch {
	case err == nil && string(current) == fingerprint:
		fmt.Println("wailspatch: up to date", dest)
		return nil
	case err == nil:
		if err := os.RemoveAll(dest); err != nil {
			return err
		}
	case errors.Is(err, fs.ErrNotExist):
		if entries, statErr := os.ReadDir(dest); statErr == nil && len(entries) > 0 {
			return fmt.Errorf("%s exists without %s; refusing to overwrite", dest, markerName)
		}
	default:
		return err
	}

	src, err := moduleCacheDir()
	if err != nil {
		return err
	}
	if err := verifyPinned(src); err != nil {
		return err
	}
	tmp := dest + ".tmp"
	if err := os.RemoveAll(tmp); err != nil {
		return err
	}
	if err := build(src, tmp); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(tmp, markerName), []byte(fingerprint), fileMode); err != nil {
		return err
	}
	if err := os.RemoveAll(dest); err != nil {
		return err
	}
	if err := os.Rename(tmp, dest); err != nil {
		return err
	}
	fmt.Println("wailspatch: wrote", dest)
	return nil
}

func moduleCacheDir() (string, error) {
	out, err := exec.Command("go", "env", "GOMODCACHE").Output()
	if err != nil {
		return "", fmt.Errorf("go env GOMODCACHE: %w", err)
	}
	cache := strings.TrimSpace(string(out))
	dir := filepath.Join(cache, filepath.FromSlash(wailsModulePath)+"@"+wailsVersion)
	if _, err := os.Stat(filepath.Join(dir, "go.mod")); err != nil {
		return "", fmt.Errorf("%s@%s is not in the module cache (go mod download %s@%s): %w",
			wailsModulePath, wailsVersion, wailsModulePath, wailsVersion, err)
	}
	return dir, nil
}

func verifyPinned(src string) error {
	for rel, want := range pinnedSources {
		data, err := os.ReadFile(filepath.Join(src, filepath.FromSlash(rel)))
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		if got := hex.EncodeToString(sum[:]); got != want {
			return fmt.Errorf("%s: sha256 %s, want pinned %s", rel, got, want)
		}
	}
	return nil
}

func patchFingerprint() (string, error) {
	h := sha256.New()
	fmt.Fprintf(h, "%s@%s %s\n", wailsModulePath, wailsVersion, patchRevision)
	for _, e := range edits {
		fmt.Fprintf(h, "%s\x00%s\x00%s\x00", e.file, e.anchor, e.with)
	}
	err := fs.WalkDir(patchFiles, "files", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := patchFiles.ReadFile(path)
		if err != nil {
			return err
		}
		fmt.Fprintf(h, "%s\x00", path)
		_, err = h.Write(data)
		return err
	})
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func build(src, out string) error {
	for _, name := range []string{"go.mod", "LICENSE"} {
		if err := copyFile(filepath.Join(src, name), filepath.Join(out, name)); err != nil {
			return err
		}
	}
	for _, tree := range []string{"internal", "pkg"} {
		if err := copyTree(filepath.Join(src, tree), filepath.Join(out, tree)); err != nil {
			return err
		}
	}
	changed := map[string]bool{}
	for _, e := range edits {
		path := filepath.Join(out, filepath.FromSlash(e.file))
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if n := strings.Count(string(data), e.anchor); n != 1 {
			return fmt.Errorf("%s: anchor found %d times, want 1: %q", e.file, n, e.anchor)
		}
		updated := strings.Replace(string(data), e.anchor, e.with, 1)
		if err := os.WriteFile(path, []byte(updated), fileMode); err != nil {
			return err
		}
		changed[e.file] = true
	}
	for from, to := range addedFiles {
		data, err := patchFiles.ReadFile(from)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(out, filepath.FromSlash(to)), data, fileMode); err != nil {
			return err
		}
		changed[to] = true
	}
	for rel := range changed {
		if err := formatFile(filepath.Join(out, filepath.FromSlash(rel))); err != nil {
			return fmt.Errorf("%s: %w", rel, err)
		}
	}
	return nil
}

func formatFile(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	formatted, err := format.Source(data)
	if err != nil {
		return err
	}
	return os.WriteFile(path, formatted, fileMode)
}

func copyTree(src, out string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(out, rel)
		if d.IsDir() {
			return os.MkdirAll(target, dirMode)
		}
		if strings.HasSuffix(d.Name(), "_test.go") || !d.Type().IsRegular() {
			return nil
		}
		return copyFile(path, target)
	})
}

func copyFile(src, out string) error {
	if err := os.MkdirAll(filepath.Dir(out), dirMode); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	dst, err := os.OpenFile(out, os.O_CREATE|os.O_EXCL|os.O_WRONLY, fileMode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(dst, in); err != nil {
		_ = dst.Close()
		return err
	}
	return dst.Close()
}
