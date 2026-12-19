package presentation

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tenkyu/internal/features/project"
)

type spyProjectRepo struct {
	getCalled bool
}

func (s *spyProjectRepo) ListRoots(context.Context) ([]project.RootRecord, error) {
	return nil, nil
}

func (s *spyProjectRepo) ListProjects(context.Context) ([]project.ProjectRecord, error) {
	return nil, nil
}

func (s *spyProjectRepo) GetProject(context.Context, string) (project.ProjectRecord, bool, error) {
	s.getCalled = true
	return project.ProjectRecord{}, false, nil
}

func (s *spyProjectRepo) ListWorktrees(context.Context, string) ([]project.WorktreeRecord, error) {
	return nil, nil
}

func (s *spyProjectRepo) ListProjectDocuments(context.Context, string, string) ([]project.DocumentRecord, error) {
	return nil, nil
}

func TestTProj03_BoundaryValidationUnknownAndUnregistered(t *testing.T) {
	ctx := context.Background()

	t.Run("rejects invalid project IDs before hitting repository", func(t *testing.T) {
		spy := &spyProjectRepo{}
		svc := NewProjectService(project.NewService(spy, project.ServiceOptions{}))

		invalidIDs := []string{
			"",
			"   ",
			strings.Repeat("a", 31),
			strings.Repeat("a", 33),
			strings.Repeat("A", 32),
			strings.Repeat("g", 32),
			"../" + strings.Repeat("a", 29),
			`..\` + strings.Repeat("a", 29),
			"0123456789abcdef0123456789abcde/",
			"' OR 1=1 --",
			"0123456789abcdef0123456789abcd\x00e",
		}
		for _, id := range invalidIDs {
			spy.getCalled = false
			_, err := svc.GetProjectDetail(ctx, id, "")
			var ipcErr *IPCError
			if !errors.As(err, &ipcErr) || ipcErr.Code != IPCErrorInvalidInput {
				t.Fatalf("id=%q err=%v, want IPCError{Code: %q}", id, err, IPCErrorInvalidInput)
			}
			if spy.getCalled {
				t.Fatalf("id=%q reached repository despite invalid input", id)
			}
		}
	})

	t.Run("unknown ID and unregistered root project return not_found", func(t *testing.T) {
		base := t.TempDir()
		rootA := filepath.Join(base, "root-a")
		rootB := filepath.Join(base, "root-b")
		ts := time.Date(2026, 12, 13, 8, 0, 0, 0, time.UTC)

		writeTestFile(t, filepath.Join(rootA, "proj-a", ".reifu.jsonc"), []byte(`{"project":{"name":"ProjA"}}`), ts)
		writeTestFile(t, filepath.Join(rootA, "proj-a", "README.md"), []byte("A\n"), ts)
		writeTestFile(t, filepath.Join(rootB, "proj-b", ".reifu.jsonc"), []byte(`{"project":{"name":"ProjB"}}`), ts)
		writeTestFile(t, filepath.Join(rootB, "proj-b", "README.md"), []byte("B\n"), ts)

		_, _, cfgPath, projIPC, scanIPC, _ := setupTempEnv(t, []string{rootA, rootB}, nil)
		if _, err := scanIPC.TriggerScan(ctx); err != nil {
			t.Fatalf("initial TriggerScan: %v", err)
		}

		unknownID := strings.Repeat("f", 32)
		_, err := projIPC.GetProjectDetail(ctx, unknownID, "")
		var ipcErr *IPCError
		if !errors.As(err, &ipcErr) || ipcErr.Code != IPCErrorNotFound {
			t.Fatalf("unknown id err=%v, want not_found", err)
		}

		list, err := projIPC.ListProjects(ctx)
		if err != nil {
			t.Fatalf("ListProjects: %v", err)
		}
		var projAID string
		for _, p := range list.Projects {
			if p.Name == "ProjA" {
				projAID = p.ID
			}
		}
		if projAID == "" {
			t.Fatal("ProjA not found in initial list")
		}

		// Unregister rootA from config and rescan; ProjA must be removed while ProjB stays.
		updatedCfg := `{"version":1,"roots":["` + strings.ReplaceAll(rootB, `\`, `\\`) + `"]}`
		if err := os.WriteFile(cfgPath, []byte(updatedCfg), 0o600); err != nil {
			t.Fatal(err)
		}
		res, err := scanIPC.TriggerScan(ctx)
		if err != nil {
			t.Fatalf("rescan after unregister: %v", err)
		}
		if res.DeletedRoots != 1 {
			t.Fatalf("deleted_roots = %d, want 1", res.DeletedRoots)
		}

		_, err = projIPC.GetProjectDetail(ctx, projAID, "")
		if !errors.As(err, &ipcErr) || ipcErr.Code != IPCErrorNotFound {
			t.Fatalf("unregistered project detail err=%v, want not_found", err)
		}
		afterList, err := projIPC.ListProjects(ctx)
		if err != nil {
			t.Fatalf("ListProjects after unregister: %v", err)
		}
		if len(afterList.Projects) != 1 || afterList.Projects[0].Name != "ProjB" {
			t.Fatalf("projects after unregister = %+v, want only ProjB", afterList.Projects)
		}
	})
}
