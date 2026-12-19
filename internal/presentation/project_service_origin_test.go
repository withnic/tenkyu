package presentation

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"tenkyu/internal/features/project"
	"tenkyu/internal/shared/db"
)

type fakeBrowser struct {
	opened []string
	err    error
}

func (b *fakeBrowser) OpenURL(url string) error {
	b.opened = append(b.opened, url)
	return b.err
}

type originEnv struct {
	ipc     *ProjectService
	db      *db.DB
	browser *fakeBrowser
	repoID  string
	soloID  string
	plainID string
}

// newOriginEnv indexes a bare-layout repo, a solo project with .git/config and phases, and a plain project.
func newOriginEnv(t *testing.T) *originEnv {
	t.Helper()
	ctx := context.Background()
	ts := time.Date(2026, 12, 17, 9, 0, 0, 0, time.UTC)
	root := filepath.Join(t.TempDir(), "workspace")
	repo, _ := writeBareLayout(t, root)
	writeTestFile(t, filepath.Join(repo, ".bare", "config"),
		[]byte("[core]\n\tbare = true\n[remote \"origin\"]\n\turl = git@github.com:acme/repo.git\n"), ts)
	writeTestFile(t, filepath.Join(repo, "main", ".reifu.jsonc"), []byte(`{"project":{"name":"Repo","preset":"go-cli"}}`), ts)
	writeTestFile(t, filepath.Join(repo, "main", "prompts", "phases", "01_a.md"), []byte("# a\n"), ts)
	writeTestFile(t, filepath.Join(repo, "main", "prompts", "phases", "02_b.md"), []byte("# b\n"), ts)
	writeTestFile(t, filepath.Join(repo, "main", "prompts", "phases", "completed.json"),
		[]byte(`{"version":1,"phases":{"01_a":{"status":"completed"},"02_b":{"status":"completed"}}}`), ts)
	writeTestFile(t, filepath.Join(repo, "feat-x", "prompts", "phases", "01_a.md"), []byte("# a\n"), ts)
	writeTestFile(t, filepath.Join(repo, "feat-x", "prompts", "phases", "02_b.md"), []byte("# b\n"), ts)
	writeTestFile(t, filepath.Join(repo, "feat-x", "prompts", "phases", "completed.json"),
		[]byte(`{"version":1,"phases":{"01_a":{"status":"completed"}}}`), ts)

	solo := filepath.Join(root, "solo")
	writeTestFile(t, filepath.Join(solo, ".reifu.jsonc"), []byte(`{"project":{"name":"Solo","preset":"minimal"}}`), ts)
	writeTestFile(t, filepath.Join(solo, "README.md"), []byte("- [x] one\n- [ ] two\n"), ts)
	writeTestFile(t, filepath.Join(solo, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), ts)
	writeTestFile(t, filepath.Join(solo, ".git", "config"),
		[]byte("[remote \"origin\"]\n\turl = https://user:secret-token@github.com/acme/solo.git\n"), ts)

	writeTestFile(t, filepath.Join(root, "plain", ".reifu.jsonc"), []byte(`{"project":{"name":"Plain"}}`), ts)
	writeTestFile(t, filepath.Join(root, "plain", "README.md"), []byte("- [ ] todo\n"), ts)

	store, _, _, _, scanIPC, _ := setupTempEnv(t, []string{root}, &countingEditChecker{})
	if _, err := scanIPC.TriggerScan(ctx); err != nil {
		t.Fatalf("TriggerScan: %v", err)
	}
	browser := &fakeBrowser{}
	projSvc := project.NewService(project.NewSQLiteRepository(store), project.ServiceOptions{EditChecker: &countingEditChecker{}})
	env := &originEnv{ipc: NewProjectServiceWithOpener(projSvc, nil, browser), db: store, browser: browser}
	list, err := env.ipc.ListProjects(ctx)
	if err != nil {
		t.Fatalf("ListProjects: %v", err)
	}
	for _, p := range list.Projects {
		switch p.Name {
		case "Repo":
			env.repoID = p.ID
		case "Solo":
			env.soloID = p.ID
		case "Plain":
			env.plainID = p.ID
		}
	}
	if env.repoID == "" || env.soloID == "" || env.plainID == "" {
		t.Fatalf("projects = %+v, want Repo, Solo and Plain", list.Projects)
	}
	return env
}

func findSummary(t *testing.T, list project.ProjectList, id string) project.ProjectSummary {
	t.Helper()
	for _, p := range list.Projects {
		if p.ID == id {
			return p
		}
	}
	t.Fatalf("project %s not in list", id)
	return project.ProjectSummary{}
}

func assertIPCCode(t *testing.T, err error, want IPCErrorCode) {
	t.Helper()
	var ipcErr *IPCError
	if !errors.As(err, &ipcErr) || ipcErr.Code != want {
		t.Fatalf("err = %v, want IPC code %s", err, want)
	}
}

func TestProjectPhasesAndOrigin(t *testing.T) {
	ctx := context.Background()
	env := newOriginEnv(t)
	list, err := env.ipc.ListProjects(ctx)
	if err != nil {
		t.Fatalf("ListProjects: %v", err)
	}

	repo := findSummary(t, list, env.repoID)
	if repo.ProgressBasis != project.ProgressBasisPhases || repo.PhasesTotal == nil || *repo.PhasesTotal != 2 ||
		repo.PhasesCompleted == nil || *repo.PhasesCompleted != 2 || *repo.ProgressPercent != 100 || repo.Status != project.ProjectStatusIdle {
		t.Fatalf("repo summary = %+v, want phases 2/2 100%% idle from the representative", repo)
	}
	if repo.Preset != "go-cli" || repo.OriginURL == nil || *repo.OriginURL != "https://github.com/acme/repo" ||
		repo.OriginLabel == nil || *repo.OriginLabel != "github.com/acme/repo" {
		t.Fatalf("repo preset/origin = %q %v %v", repo.Preset, repo.OriginURL, repo.OriginLabel)
	}

	solo := findSummary(t, list, env.soloID)
	if solo.ProgressBasis != project.ProgressBasisTasks || solo.PhasesTotal != nil || solo.CompletedTasks != 1 || solo.TotalTasks != 2 {
		t.Fatalf("solo summary = %+v, want tasks 1/2", solo)
	}
	if solo.Preset != "minimal" || solo.OriginLabel == nil || *solo.OriginLabel != "github.com/acme/solo" {
		t.Fatalf("solo preset/origin = %q %v", solo.Preset, solo.OriginLabel)
	}

	plain := findSummary(t, list, env.plainID)
	if plain.Preset != "" || plain.OriginURL != nil || plain.OriginLabel != nil {
		t.Fatalf("plain preset/origin = %q %v %v, want none", plain.Preset, plain.OriginURL, plain.OriginLabel)
	}

	detail, err := env.ipc.GetProjectDetail(ctx, env.repoID, "")
	if err != nil {
		t.Fatalf("GetProjectDetail: %v", err)
	}
	if detail.Project.OriginLabel == nil || *detail.Project.OriginLabel != "github.com/acme/repo" || detail.Project.Preset != "go-cli" {
		t.Fatalf("detail project = %+v", detail.Project)
	}
	phases := map[string]project.WorktreeSummary{}
	for _, wt := range detail.Worktrees {
		phases[wt.Name] = wt
	}
	feat, ok := phases["feat-x"]
	if !ok || feat.ProgressBasis != project.ProgressBasisPhases || *feat.PhasesCompleted != 1 || *feat.PhasesTotal != 2 || *feat.ProgressPercent != 50 {
		t.Fatalf("feat-x worktree = %+v, want phases 1/2", feat)
	}
	if main, ok := phases["main"]; !ok || *main.PhasesCompleted != 2 || *main.PhasesTotal != 2 {
		t.Fatalf("main worktree = %+v, want phases 2/2", main)
	}

	var stored string
	if err := env.db.SQL().QueryRowContext(ctx, `SELECT origin_url FROM projects WHERE id = ?`, env.soloID).Scan(&stored); err != nil {
		t.Fatalf("read origin_url: %v", err)
	}
	if stored != "https://github.com/acme/solo" {
		t.Fatalf("stored origin = %q, want userinfo dropped", stored)
	}
}

func TestOpenOrigin(t *testing.T) {
	ctx := context.Background()

	t.Run("opens only the stored URL", func(t *testing.T) {
		env := newOriginEnv(t)
		if err := env.ipc.OpenOrigin(ctx, env.soloID); err != nil {
			t.Fatalf("OpenOrigin: %v", err)
		}
		if len(env.browser.opened) != 1 || env.browser.opened[0] != "https://github.com/acme/solo" {
			t.Fatalf("opened = %v, want the stored solo origin once", env.browser.opened)
		}
	})

	t.Run("no origin is not_found", func(t *testing.T) {
		env := newOriginEnv(t)
		assertIPCCode(t, env.ipc.OpenOrigin(ctx, env.plainID), IPCErrorNotFound)
		assertIPCCode(t, env.ipc.OpenOrigin(ctx, "0123456789abcdef0123456789abcdef"), IPCErrorNotFound)
		assertIPCCode(t, env.ipc.OpenOrigin(ctx, "https://evil.example/"), IPCErrorInvalidInput)
		if len(env.browser.opened) != 0 {
			t.Fatalf("opened = %v, want nothing", env.browser.opened)
		}
	})

	t.Run("invalid stored URL is invalid_input and never opened", func(t *testing.T) {
		env := newOriginEnv(t)
		bad := []string{
			"javascript:alert(1)",
			"file:///C:/Windows/System32/calc.exe",
			"https://user:token@github.com/acme/solo",
			"https:///acme/solo",
			"ftp://github.com/acme/solo",
			"https://github.com/acme/solo.git",
			"https://github.com/acme/so lo",
		}
		for _, u := range bad {
			if _, err := env.db.SQL().ExecContext(ctx, `UPDATE projects SET origin_url = ? WHERE id = ?`, u, env.soloID); err != nil {
				t.Fatalf("update origin_url: %v", err)
			}
			assertIPCCode(t, env.ipc.OpenOrigin(ctx, env.soloID), IPCErrorInvalidInput)
			list, err := env.ipc.ListProjects(ctx)
			if err != nil {
				t.Fatalf("ListProjects: %v", err)
			}
			if got := findSummary(t, list, env.soloID); got.OriginURL != nil || got.OriginLabel != nil {
				t.Fatalf("invalid %q shown as %v %v", u, got.OriginURL, got.OriginLabel)
			}
		}
		if len(env.browser.opened) != 0 {
			t.Fatalf("opened = %v, want nothing", env.browser.opened)
		}
	})

	t.Run("browser failure is io_error", func(t *testing.T) {
		env := newOriginEnv(t)
		env.browser.err = errors.New("no browser")
		assertIPCCode(t, env.ipc.OpenOrigin(ctx, env.repoID), IPCErrorIOError)
	})

	t.Run("missing opener is io_error", func(t *testing.T) {
		env := newOriginEnv(t)
		assertIPCCode(t, NewProjectService(nil).OpenOrigin(ctx, env.repoID), IPCErrorIOError)
	})
}
