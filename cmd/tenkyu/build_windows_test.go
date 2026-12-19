//go:build desktoptest

package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestBuild01(t *testing.T) {
	buildDir, err := filepath.Abs("../../build")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(buildDir, 0o755); err != nil {
		t.Fatal(err)
	}
	tmp, err := os.MkdirTemp(buildDir, "smoke-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		// WebView2 can keep writing to the test profile briefly after the app exits.
		const cleanupTimeout = 5 * time.Second
		const cleanupInterval = 50 * time.Millisecond
		const sharingViolation = syscall.Errno(32)   // ERROR_SHARING_VIOLATION
		const directoryNotEmpty = syscall.Errno(145) // ERROR_DIR_NOT_EMPTY
		deadline := time.Now().Add(cleanupTimeout)
		for {
			err := os.RemoveAll(tmp)
			if err == nil {
				return
			}
			retryable := errors.Is(err, sharingViolation) || errors.Is(err, directoryNotEmpty)
			if !retryable || !time.Now().Before(deadline) {
				t.Errorf("remove smoke test directory: %v", err)
				return
			}
			time.Sleep(cleanupInterval)
		}
	})

	exe := filepath.Join(tmp, "tenkyu.exe")
	build := exec.Command("go", "build", "-mod=readonly", "-trimpath", "-buildvcs=false", "-ldflags=-H=windowsgui", "-o", exe, ".")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build Windows exe: %v\n%s", err, output)
	}
	smoke := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command",
		`& ([scriptblock]::Create((Get-Content -Raw -Encoding UTF8 -LiteralPath 'build_smoke.ps1'))) $env:TENKYU_SMOKE_EXE`)
	smoke.Env = append(os.Environ(), "TENKYU_SMOKE_EXE="+exe)
	output, err := smoke.CombinedOutput()
	if err != nil {
		t.Fatalf("T-BUILD-01: %v\n%s", err, output)
	}
	t.Logf("%s", output)
}
