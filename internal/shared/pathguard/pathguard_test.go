//go:build windows

package pathguard

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestCFG03RejectsUnsafePaths(t *testing.T) {
	tests := []struct {
		name string
		path string
		want error
	}{
		{name: "general UNC", path: `\\server\share\root`, want: ErrGeneralUNC},
		{name: "UNC without share", path: `\\server`, want: ErrGeneralUNC},
		{name: "WSL UNC without distro", path: `\\wsl.localhost`, want: ErrGeneralUNC},
		{name: "device path", path: `\\.\C:\root`, want: ErrDevicePath},
		{name: "extended device path", path: `\\?\C:\root`, want: ErrDevicePath},
		{name: "extended UNC device path", path: `\\?\UNC\wsl.localhost\Ubuntu\home`, want: ErrDevicePath},
		{name: "parent reference", path: `C:\root\..\outside`, want: ErrParentReference},
		{name: "repeated parent reference", path: `C:\root\sub\..\..\outside`, want: ErrParentReference},
		{name: "WSL parent reference", path: `\\wsl.localhost\Ubuntu\home\..\etc`, want: ErrParentReference},
		{name: "alternate stream", path: `C:\root\file.txt:secret`, want: ErrAlternateStream},
		{name: "data stream", path: `C:\root\file.txt::$DATA`, want: ErrAlternateStream},
		{name: "WSL alternate stream", path: `\\wsl.localhost\Ubuntu\home\file:ads`, want: ErrAlternateStream},
		{name: "reserved NUL", path: `C:\root\NUL`, want: ErrDeviceName},
		{name: "reserved NUL with extension", path: `C:\root\nul.txt`, want: ErrDeviceName},
		{name: "reserved COM port", path: `C:\root\COM1.txt`, want: ErrDeviceName},
		{name: "reserved COM port with space", path: `C:\root\COM1 .txt`, want: ErrDeviceName},
		{name: "reserved LPT port", path: `C:\root\lpt9.log`, want: ErrDeviceName},
		{name: "WSL reserved name", path: `\\wsl.localhost\Ubuntu\home\aux\file`, want: ErrDeviceName},
		{name: "trailing dot component", path: `C:\root\dir.\file`, want: ErrInvalidPath},
		{name: "trailing space component", path: `C:\root\dir \file`, want: ErrInvalidPath},
		{name: "relative path", path: `projects\tenkyu`, want: ErrNotAbsolute},
		{name: "drive relative path", path: `C:projects`, want: ErrNotAbsolute},
		{name: "root relative path", path: `\projects`, want: ErrNotAbsolute},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := ParsePath(test.path)
			if !errors.Is(err, test.want) {
				t.Fatalf("error = %v, want %v", err, test.want)
			}
		})
	}
}

func TestCFG03AcceptsAndNormalizesRoots(t *testing.T) {
	tests := []struct {
		name string
		path string
		want string
		env  Environment
	}{
		{name: "windows", path: `C:\work\`, want: `C:\work`, env: EnvironmentWindows},
		{name: "windows slash", path: `C:/work/app`, want: `C:\work\app`, env: EnvironmentWindows},
		{name: "drive root", path: `D:\`, want: `D:\`, env: EnvironmentWindows},
		{name: "COM prefix in normal name", path: `C:\root\COMPANY`, want: `C:\root\COMPANY`, env: EnvironmentWindows},
		{name: "WSL", path: `\\wsl.localhost\Ubuntu\home\dev\`, want: `\\wsl.localhost\Ubuntu\home\dev`, env: EnvironmentWSL2},
		{name: "WSL slash", path: `//wsl.localhost/Ubuntu/home/dev`, want: `\\wsl.localhost\Ubuntu\home\dev`, env: EnvironmentWSL2},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			path, err := ParsePath(test.path)
			if err != nil {
				t.Fatalf("ParsePath: %v", err)
			}
			if path.Path != test.want {
				t.Fatalf("path = %q, want %q", path.Path, test.want)
			}
			if path.Environment != test.env {
				t.Fatalf("environment = %q, want %q", path.Environment, test.env)
			}
		})
	}
}

func TestCFG03RootComparison(t *testing.T) {
	windowsUpper, err := ParsePath(`C:\Work`)
	if err != nil {
		t.Fatal(err)
	}
	windowsLower, err := ParsePath(`c:\work`)
	if err != nil {
		t.Fatal(err)
	}
	if !windowsUpper.Equal(windowsLower) {
		t.Fatal("Windows comparison must ignore case")
	}
	windowsChild, err := ParsePath(`C:\work\app`)
	if err != nil {
		t.Fatal(err)
	}
	if !windowsUpper.Contains(windowsChild) {
		t.Fatal("Windows root must contain its child")
	}
	windowsSibling, err := ParsePath(`C:\workshop`)
	if err != nil {
		t.Fatal(err)
	}
	if windowsUpper.Contains(windowsSibling) {
		t.Fatal("sibling prefix must not be contained")
	}

	wsl, err := ParsePath(`\\wsl.localhost\Ubuntu\home\dev`)
	if err != nil {
		t.Fatal(err)
	}
	wslServerCase, err := ParsePath(`\\WSL.LOCALHOST\UBUNTU\home\dev`)
	if err != nil {
		t.Fatal(err)
	}
	if !wsl.Equal(wslServerCase) {
		t.Fatal("WSL server and distro comparison must ignore case")
	}
	wslInnerCase, err := ParsePath(`\\wsl.localhost\Ubuntu\home\Dev`)
	if err != nil {
		t.Fatal(err)
	}
	if wsl.Equal(wslInnerCase) || wsl.Contains(wslInnerCase) {
		t.Fatal("WSL inner path comparison must preserve case")
	}
	wslChild, err := ParsePath(`\\wsl.localhost\Ubuntu\home\dev\app`)
	if err != nil {
		t.Fatal(err)
	}
	if !wsl.Contains(wslChild) {
		t.Fatal("WSL root must contain its child")
	}
	if wsl.Contains(windowsChild) {
		t.Fatal("different environments must not contain each other")
	}
}

func TestCFG03BoundaryRejectsJunctionEscape(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "root")
	outside := filepath.Join(base, "outside")
	inside := filepath.Join(root, "inside")
	for _, dir := range []string{inside, outside} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(inside, "note.txt"), []byte("inside"), 0o600); err != nil {
		t.Fatal(err)
	}
	makeJunction(t, filepath.Join(root, "escape"), outside)
	makeJunction(t, filepath.Join(root, "loop"), inside)

	parsed, err := ParsePath(root)
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := ResolveRoot(parsed)
	if err != nil {
		t.Fatalf("ResolveRoot: %v", err)
	}

	allowed, err := resolved.Resolve(`inside\note.txt`)
	if err != nil {
		t.Fatalf("allowed path rejected: %v", err)
	}
	if data, err := os.ReadFile(allowed); err != nil || string(data) != "inside" {
		t.Fatalf("allowed file: data=%q err=%v", data, err)
	}
	if _, err := resolved.Resolve(`newdir\note.txt`); err != nil {
		t.Fatalf("nonexistent child should be usable: %v", err)
	}
	if _, err := resolved.Resolve(`escape\secret.txt`); !errors.Is(err, ErrLink) {
		t.Fatalf("junction escape error = %v, want %v", err, ErrLink)
	}
	if _, err := resolved.Resolve(`ESCAPE\secret.txt`); !errors.Is(err, ErrLink) {
		t.Fatalf("case-varied junction error = %v, want %v", err, ErrLink)
	}
	if _, err := resolved.Resolve(`loop\note.txt`); !errors.Is(err, ErrLink) {
		t.Fatalf("inner junction error = %v, want %v", err, ErrLink)
	}
	if _, err := resolved.CheckPath(filepath.Join(root, "escape", "secret.txt")); !errors.Is(err, ErrLink) {
		t.Fatalf("absolute junction error = %v, want %v", err, ErrLink)
	}
	if _, err := resolved.CheckPath(filepath.Join(outside, "secret.txt")); !errors.Is(err, ErrOutsideRoot) {
		t.Fatalf("outside error = %v, want %v", err, ErrOutsideRoot)
	}
	if _, err := resolved.Resolve(`..\outside\secret.txt`); !errors.Is(err, ErrParentReference) {
		t.Fatalf("parent error = %v, want %v", err, ErrParentReference)
	}
	if _, err := resolved.Resolve(`inside\note.txt:secret`); !errors.Is(err, ErrAlternateStream) {
		t.Fatalf("stream error = %v, want %v", err, ErrAlternateStream)
	}
	if _, err := resolved.Resolve(`NUL`); !errors.Is(err, ErrDeviceName) {
		t.Fatalf("device error = %v, want %v", err, ErrDeviceName)
	}
	if _, err := resolved.Resolve(`C:\Windows`); !errors.Is(err, ErrOutsideRoot) {
		t.Fatalf("absolute child error = %v, want %v", err, ErrOutsideRoot)
	}
}

func TestCFG03ResolveRootRejectsMissingAndFileRoots(t *testing.T) {
	base := t.TempDir()
	missing, err := ParsePath(filepath.Join(base, "missing"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveRoot(missing); !errors.Is(err, ErrRootUnavailable) {
		t.Fatalf("missing root error = %v, want %v", err, ErrRootUnavailable)
	}
	file := filepath.Join(base, "file.txt")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	parsed, err := ParsePath(file)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveRoot(parsed); !errors.Is(err, ErrRootUnavailable) {
		t.Fatalf("file root error = %v, want %v", err, ErrRootUnavailable)
	}
}

func TestCFG03ResolveRootRejectsUnvalidatedInput(t *testing.T) {
	tests := []struct {
		name string
		path string
		want error
	}{
		{name: "general UNC", path: `\\server\share\root`, want: ErrGeneralUNC},
		{name: "device path", path: `\\.\C:\root`, want: ErrDevicePath},
		{name: "parent reference", path: `C:\root\..\outside`, want: ErrParentReference},
		{name: "alternate stream", path: `C:\root\file:ads`, want: ErrAlternateStream},
		{name: "relative path", path: `projects\tenkyu`, want: ErrNotAbsolute},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := ResolveRoot(Path{Path: test.path, Environment: EnvironmentWindows})
			if !errors.Is(err, ErrRootUnavailable) || !strings.Contains(err.Error(), test.want.Error()) {
				t.Fatalf("error = %v, want %v", err, test.want)
			}
		})
	}
}

func makeJunction(t *testing.T, link, target string) {
	t.Helper()
	output, err := exec.Command("cmd.exe", "/c", "mklink", "/J", link, target).CombinedOutput()
	if err != nil {
		t.Fatalf("mklink /J: %v\n%s", err, output)
	}
}
