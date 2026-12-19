package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"tenkyu/internal/shared/uncworker"
)

func TestMaybeRunWorker(t *testing.T) {
	t.Run("ignores normal launch args", func(t *testing.T) {
		for _, args := range [][]string{nil, {}, {"--other"}, {"--unc-worker", "extra"}} {
			handled, err := maybeRunWorker(args, strings.NewReader(""), &bytes.Buffer{}, nil)
			if handled || err != nil {
				t.Fatalf("maybeRunWorker(%v) = (%v, %v), want (false, nil)", args, handled, err)
			}
		}
	})

	t.Run("handles --unc-worker and rejects unconfigured boundary", func(t *testing.T) {
		req, _ := json.Marshal(uncworker.Request{
			ID:   "init-1",
			Op:   uncworker.OpInit,
			Root: `\\wsl.localhost\Ubuntu\home\dev\proj`,
		})
		var out bytes.Buffer
		handled, err := maybeRunWorker([]string{uncworker.WorkerArg}, bytes.NewReader(append(req, '\n')), &out, nil)
		if !handled || err != nil {
			t.Fatalf("maybeRunWorker(--unc-worker) = (%v, %v), want (true, nil)", handled, err)
		}
		var resp uncworker.Response
		if err := json.Unmarshal(bytes.TrimSpace(out.Bytes()), &resp); err != nil {
			t.Fatalf("unmarshal response: %v", err)
		}
		if resp.Error == nil || resp.Error.Code != uncworker.ErrCodeBoundaryUnconfigured {
			t.Fatalf("response error = %+v, want %s", resp.Error, uncworker.ErrCodeBoundaryUnconfigured)
		}
	})

	t.Run("handles --unc-worker with FSHandler on temp root", func(t *testing.T) {
		root := t.TempDir()
		req, _ := json.Marshal(uncworker.Request{
			ID:   "init-fs",
			Op:   uncworker.OpInit,
			Root: root,
		})
		var out bytes.Buffer
		handled, err := maybeRunWorker([]string{uncworker.WorkerArg}, bytes.NewReader(append(req, '\n')), &out, uncworker.NewFSHandler())
		if !handled || err != nil {
			t.Fatalf("maybeRunWorker(--unc-worker) = (%v, %v), want (true, nil)", handled, err)
		}
		var resp uncworker.Response
		if err := json.Unmarshal(bytes.TrimSpace(out.Bytes()), &resp); err != nil {
			t.Fatalf("unmarshal response: %v", err)
		}
		if resp.Error != nil || !resp.End {
			t.Fatalf("unexpected response: %+v", resp)
		}
	})
}
