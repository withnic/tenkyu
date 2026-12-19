//go:build windows

package uncworker

import (
	"errors"
	"os"
	"testing"
)

func TestIsClosedErr_WrappedOSFileClose(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	if err := w.Close(); err != nil {
		_ = r.Close()
		t.Fatalf("first w.Close: %v", err)
	}
	secondErr := w.Close()
	_ = r.Close()

	if secondErr == nil {
		t.Fatalf("expected non-nil error on second Close")
	}
	if !isClosedErr(secondErr) {
		t.Fatalf("isClosedErr(%v) = false, want true", secondErr)
	}
	if isClosedErr(errors.New("other error")) {
		t.Fatalf("isClosedErr(other) = true, want false")
	}
}
