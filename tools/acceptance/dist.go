package main

import (
	"bytes"
	"debug/buildinfo"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
)

const (
	distExeName    = "tenkyu.exe"
	distMainPath   = "tenkyu/cmd/tenkyu"
	distMainPkg    = "./cmd/tenkyu"
	distAssetDir   = "frontend/dist"
	bindingsDir    = "frontend/bindings"
	bundleAssetExt = ".js"
)

var bindingIDPattern = regexp.MustCompile(`\$Call\.ByID\((\d+)`)

// DistReport summarizes a verified distribution build.
type DistReport struct {
	Exe        string
	Assets     int
	BindingIDs int
}

// BuildDist builds the distribution exe into an empty out directory from the fixed module cache.
func BuildDist(repo, out string) (string, error) {
	if err := requireEmptyDir(out); err != nil {
		return "", err
	}
	exe := filepath.Join(out, distExeName)
	cmd := exec.Command("go", "build", "-mod=readonly", "-trimpath", "-buildvcs=false", "-ldflags=-H=windowsgui", "-o", exe, distMainPkg)
	cmd.Dir = repo
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOPROXY=off", "GOFLAGS=-mod=readonly", "GOOS=windows", "GOARCH=amd64")
	if output, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("go build: %w\n%s", err, output)
	}
	return exe, nil
}

// VerifyDist checks build settings, embedded assets, and generated binding IDs of a built exe.
func VerifyDist(repo, exe string) (DistReport, error) {
	info, err := buildinfo.ReadFile(exe)
	if err != nil {
		return DistReport{}, fmt.Errorf("read build info: %w", err)
	}
	if err := CheckBuildInfo(info); err != nil {
		return DistReport{}, err
	}
	image, err := os.ReadFile(exe)
	if err != nil {
		return DistReport{}, err
	}
	dist := os.DirFS(filepath.Join(repo, filepath.FromSlash(distAssetDir)))
	assets, err := CheckEmbeddedAssets(image, dist)
	if err != nil {
		return DistReport{}, err
	}
	ids, err := collectBindingIDs(os.DirFS(filepath.Join(repo, filepath.FromSlash(bindingsDir))))
	if err != nil {
		return DistReport{}, err
	}
	bundle, err := readBundle(dist)
	if err != nil {
		return DistReport{}, err
	}
	if err := CheckBindingIDs(bundle, ids); err != nil {
		return DistReport{}, err
	}
	return DistReport{Exe: exe, Assets: assets, BindingIDs: len(ids)}, nil
}

// CheckBuildInfo requires the main package, CGO disabled, trimpath, and a windows target.
func CheckBuildInfo(info *debug.BuildInfo) error {
	if info.Path != distMainPath {
		return fmt.Errorf("main package is %q, want %q", info.Path, distMainPath)
	}
	settings := map[string]string{}
	for _, s := range info.Settings {
		settings[s.Key] = s.Value
	}
	want := map[string]string{"CGO_ENABLED": "0", "-trimpath": "true", "GOOS": "windows"}
	keys := make([]string, 0, len(want))
	for k := range want {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		if settings[k] != want[k] {
			return fmt.Errorf("build setting %s=%q, want %q", k, settings[k], want[k])
		}
	}
	return nil
}

// CheckEmbeddedAssets requires every file of the Vite output to appear byte for byte in the exe image.
func CheckEmbeddedAssets(image []byte, dist fs.FS) (int, error) {
	count := 0
	err := fs.WalkDir(dist, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := fs.ReadFile(dist, p)
		if err != nil {
			return err
		}
		if !bytes.Contains(image, data) {
			return fmt.Errorf("asset not embedded: %s", p)
		}
		count++
		return nil
	})
	if err != nil {
		return 0, err
	}
	if count == 0 {
		return 0, errors.New("no frontend assets to check (run task build:frontend)")
	}
	return count, nil
}

// CheckBindingIDs requires every generated binding method ID to appear (decimal or minified hex) in the bundle.
func CheckBindingIDs(bundle string, ids []uint64) error {
	if len(ids) == 0 {
		return errors.New("no generated binding IDs")
	}
	var missing []string
	for _, id := range ids {
		dec := strconv.FormatUint(id, 10)
		hex := "0x" + strconv.FormatUint(id, 16)
		if !strings.Contains(bundle, dec) && !strings.Contains(strings.ToLower(bundle), hex) {
			missing = append(missing, dec)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("bundle does not call generated binding IDs: %s", strings.Join(missing, ", "))
	}
	return nil
}

func collectBindingIDs(bindings fs.FS) ([]uint64, error) {
	seen := map[uint64]struct{}{}
	err := fs.WalkDir(bindings, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".ts") {
			return err
		}
		data, err := fs.ReadFile(bindings, p)
		if err != nil {
			return err
		}
		for _, m := range bindingIDPattern.FindAllSubmatch(data, -1) {
			id, err := strconv.ParseUint(string(m[1]), 10, 64)
			if err != nil {
				return fmt.Errorf("%s: %w", p, err)
			}
			seen[id] = struct{}{}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	ids := make([]uint64, 0, len(seen))
	for id := range seen {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids, nil
}

func readBundle(dist fs.FS) (string, error) {
	var b strings.Builder
	err := fs.WalkDir(dist, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, bundleAssetExt) {
			return err
		}
		data, err := fs.ReadFile(dist, p)
		if err != nil {
			return err
		}
		b.Write(data)
		return nil
	})
	return b.String(), err
}
