package presentation

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"tenkyu/internal/features/project"
	"tenkyu/internal/features/scan"
	"tenkyu/internal/shared/db"
	"tenkyu/internal/shared/pathguard"
)

type fixedEditChecker struct {
	result project.EditCapability
}

func (f fixedEditChecker) CheckEditCapability(context.Context, project.EditCapabilityTarget) project.EditCapability {
	return f.result
}

type blockingOpener struct {
	delegate scan.RootOpener
	entered  chan struct{}
	release  chan struct{}
	once     sync.Once
}

func (o *blockingOpener) OpenRoot(ctx context.Context, root scan.Root) (scan.RootSession, error) {
	o.once.Do(func() {
		close(o.entered)
		select {
		case <-o.release:
		case <-ctx.Done():
		}
	})
	return o.delegate.OpenRoot(ctx, root)
}

func writeTestFile(t *testing.T, path string, data []byte, mtime time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, mtime, mtime); err != nil {
		t.Fatal(err)
	}
}

func sha256Hex(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func setupTempEnv(t *testing.T, roots []string, checker project.EditCapabilityChecker) (
	*db.DB,
	*scan.Service,
	string,
	*ProjectService,
	*ScanService,
	scan.RunOptions,
) {
	t.Helper()
	baseDir := t.TempDir()
	cfgPath := filepath.Join(baseDir, "config.jsonc")
	quoted := make([]string, len(roots))
	for i, r := range roots {
		quoted[i] = `"` + strings.ReplaceAll(r, `\`, `\\`) + `"`
	}
	cfgContent := `{"version":1,"roots":[` + strings.Join(quoted, ",") + `]}`
	if err := os.WriteFile(cfgPath, []byte(cfgContent), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := scan.Load(cfgPath)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}

	guardRoots := make([]pathguard.Path, 0, len(cfg.Roots))
	for _, r := range cfg.Roots {
		guardRoots = append(guardRoots, pathguard.Path{
			Path:        r.Path,
			Environment: pathguard.Environment(r.Environment),
			Key:         r.Key,
		})
	}
	dbPath := filepath.Join(baseDir, "state", "tenkyu.db")
	store, err := db.Open(context.Background(), dbPath, db.Options{RegisteredRoots: guardRoots})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	scanSvc := scan.NewService(cfg, nil)
	opener := scan.NewFSRootOpener(scan.FSRootOpenerOptions{})
	indexStore := scan.NewSQLiteIndexStore(store)
	runOpts := scan.RunOptions{
		ConfigLoader: scan.NewFileConfigLoader(cfgPath),
		Opener:       opener,
		Store:        indexStore,
		Sync: scan.SyncOptions{
			GitExtractor: scan.NewLocalGitExtractor(scan.LocalGitExtractorOptions{}),
		},
	}

	projRepo := project.NewSQLiteRepository(store)
	projSvc := project.NewService(projRepo, project.ServiceOptions{
		EditChecker:         checker,
		ConfigErrorProvider: scanSvc.ConfigError,
	})
	pService := NewProjectService(projSvc)
	sService := NewScanService(scanTriggerFunc(func(ctx context.Context) (scan.ScanResult, error) {
		return scanSvc.RunScan(ctx, runOpts)
	}))
	return store, scanSvc, cfgPath, pService, sService, runOpts
}

type scanTriggerFunc func(ctx context.Context) (scan.ScanResult, error)

func (f scanTriggerFunc) TriggerScan(ctx context.Context) (scan.ScanResult, error) {
	return f(ctx)
}

func TestTProj02_ListDetailRescanJoinAndEditCapability(t *testing.T) {
	ctx := context.Background()
	rootDir := filepath.Join(t.TempDir(), "workspace")
	projDir := filepath.Join(rootDir, "alpha")

	oldTime := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)
	maxTime := time.Date(2026, 12, 12, 14, 15, 16, 0, time.UTC)

	writeTestFile(t, filepath.Join(projDir, ".reifu.jsonc"), []byte(`{
		"project": {"name": "Alpha"},
		"workflow": {"stack": ["TypeScript", "Go", "TypeScript"]}
	}`), oldTime)
	writeTestFile(t, filepath.Join(projDir, "go.mod"), []byte("module alpha\n"), oldTime)
	writeTestFile(t, filepath.Join(projDir, "package.json"), []byte("{}\n"), oldTime)
	writeTestFile(t, filepath.Join(projDir, "BASE.md"), []byte("Alpha summary paragraph.\n"), oldTime)

	planRaw := []byte("# Title\r\n" +
		"\r\n" +
		"Intro paragraph.\r\n" +
		"\r\n" +
		"<script>alert(1)</script>\r\n" +
		"\r\n" +
		"## Tasks\r\n" +
		"\r\n" +
		"- plain item\r\n" +
		"- [ ] open item\r\n" +
		"- [x] done item\r\n" +
		"\r\n" +
		"```go\r\n" +
		"fmt.Println(1)\r\n" +
		"```\r\n")
	planPath := filepath.Join(projDir, "docs", "plan.md")
	writeTestFile(t, planPath, planRaw, maxTime)

	_, scanSvc, _, projIPC, scanIPC, runOpts := setupTempEnv(t, []string{rootDir}, nil)

	if _, err := scanIPC.TriggerScan(ctx); err != nil {
		t.Fatalf("initial TriggerScan: %v", err)
	}

	list, err := projIPC.ListProjects(ctx)
	if err != nil {
		t.Fatalf("ListProjects: %v", err)
	}
	if len(list.Projects) != 1 {
		t.Fatalf("projects len = %d, want 1", len(list.Projects))
	}
	summary := list.Projects[0]
	if summary.LastUpdatedAt == nil || *summary.LastUpdatedAt != "2026-12-12T14:15:16Z" {
		t.Fatalf("last_updated_at = %v, want 2026-12-12T14:15:16Z", summary.LastUpdatedAt)
	}
	wantTags := []string{"Go", "Node.js", "TypeScript"}
	if !reflect.DeepEqual(summary.TechStack, wantTags) {
		t.Fatalf("tech_stack = %v, want %v", summary.TechStack, wantTags)
	}
	if summary.CompletedTasks != 1 || summary.TotalTasks != 2 || summary.ProgressPercent == nil || *summary.ProgressPercent != 50 {
		t.Fatalf("progress = (%d/%d, %v), want (1/2, 50)", summary.CompletedTasks, summary.TotalTasks, summary.ProgressPercent)
	}

	detail, err := projIPC.GetProjectDetail(ctx, summary.ID, "")
	if err != nil {
		t.Fatalf("GetProjectDetail: %v", err)
	}
	if len(detail.Documents) != 2 {
		t.Fatalf("documents len = %d, want 2", len(detail.Documents))
	}
	var planDoc project.DocumentDetail
	for _, d := range detail.Documents {
		if d.RelativePath == "docs/plan.md" {
			planDoc = d
		}
	}
	if planDoc.Revision != sha256Hex(planRaw) {
		t.Fatalf("revision = %q, want %q", planDoc.Revision, sha256Hex(planRaw))
	}
	if len(planDoc.Headings) != 2 || planDoc.Headings[0].Text != "Title" || planDoc.Headings[1].Text != "Tasks" {
		t.Fatalf("headings = %+v", planDoc.Headings)
	}
	if !planDoc.Editable || planDoc.EditReasonCode != nil {
		t.Fatalf("default windows capability = (%v, %v), want (true, nil)", planDoc.Editable, planDoc.EditReasonCode)
	}

	wantOpenOffset := int64(strings.Index(string(planRaw), "[ ] open item") + 1)
	wantDoneOffset := int64(strings.Index(string(planRaw), "[x] done item") + 1)
	var kinds []project.DocumentBlockKind
	var taskBlocks []project.DocumentBlock
	for _, blk := range planDoc.Blocks {
		kinds = append(kinds, blk.Kind)
		if strings.Contains(blk.Text, "alert(1)") {
			t.Fatalf("raw HTML leaked into block: %+v", blk)
		}
		if blk.Kind == project.BlockKindTask {
			taskBlocks = append(taskBlocks, blk)
		}
	}
	wantKinds := []project.DocumentBlockKind{
		project.BlockKindHeading,
		project.BlockKindParagraph,
		project.BlockKindHeading,
		project.BlockKindListItem,
		project.BlockKindTask,
		project.BlockKindTask,
		project.BlockKindCode,
	}
	if !reflect.DeepEqual(kinds, wantKinds) {
		t.Fatalf("block kinds = %v, want %v", kinds, wantKinds)
	}
	if len(taskBlocks) != 2 {
		t.Fatalf("task blocks len = %d, want 2", len(taskBlocks))
	}
	if taskBlocks[0].DocumentID != planDoc.ID || taskBlocks[0].MarkerOffset == nil || *taskBlocks[0].MarkerOffset != wantOpenOffset || taskBlocks[0].Done == nil || *taskBlocks[0].Done {
		t.Fatalf("first task block = %+v, want offset=%d done=false", taskBlocks[0], wantOpenOffset)
	}
	if taskBlocks[1].DocumentID != planDoc.ID || taskBlocks[1].MarkerOffset == nil || *taskBlocks[1].MarkerOffset != wantDoneOffset || taskBlocks[1].Done == nil || !*taskBlocks[1].Done {
		t.Fatalf("second task block = %+v, want offset=%d done=true", taskBlocks[1], wantDoneOffset)
	}
	codeBlk := planDoc.Blocks[len(planDoc.Blocks)-1]
	if codeBlk.StartLine != 13 || codeBlk.EndLine != 15 {
		t.Fatalf("code block lines = %d..%d, want 13..15", codeBlk.StartLine, codeBlk.EndLine)
	}

	// Update document and add a second file, then test joining an active startup scan.
	newerTime := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	updatedRaw := []byte("# Updated\n\n- [x] open item\n- [x] done item\n")
	writeTestFile(t, planPath, updatedRaw, newerTime)
	writeTestFile(t, filepath.Join(projDir, "docs", "notes.md"), []byte("## Notes\n\nBody\n"), oldTime)

	blocker := &blockingOpener{
		delegate: runOpts.Opener,
		entered:  make(chan struct{}),
		release:  make(chan struct{}),
	}
	blockedOpts := runOpts
	blockedOpts.Opener = blocker

	startupErrCh := make(chan error, 1)
	go func() {
		_, err := scanSvc.RunScan(ctx, blockedOpts)
		startupErrCh <- err
	}()
	<-blocker.entered

	joinTrigger := NewScanService(scanTriggerFunc(func(callCtx context.Context) (scan.ScanResult, error) {
		return scanSvc.RunScan(callCtx, runOpts)
	}))
	joinResCh := make(chan TriggerScanResult, 1)
	joinErrCh := make(chan error, 1)
	go func() {
		res, err := joinTrigger.TriggerScan(ctx)
		if err != nil {
			joinErrCh <- err
			return
		}
		joinResCh <- res
	}()

	// Allow RunScan to register the joined waiter, then release the startup scan.
	time.Sleep(10 * time.Millisecond)
	close(blocker.release)

	if err := <-startupErrCh; err != nil {
		t.Fatalf("startup RunScan: %v", err)
	}
	select {
	case err := <-joinErrCh:
		t.Fatalf("joined TriggerScan error: %v", err)
	case res := <-joinResCh:
		if !res.Joined {
			t.Fatalf("TriggerScan Joined = false, want true")
		}
	}

	updatedDetail, err := projIPC.GetProjectDetail(ctx, summary.ID, "")
	if err != nil {
		t.Fatalf("GetProjectDetail after rescan: %v", err)
	}
	if len(updatedDetail.Documents) != 3 {
		t.Fatalf("documents len after rescan = %d, want 3", len(updatedDetail.Documents))
	}
	if updatedDetail.Project.LastUpdatedAt == nil || *updatedDetail.Project.LastUpdatedAt != "2026-12-13T10:00:00Z" {
		t.Fatalf("updated last_updated_at = %v, want 2026-12-13T10:00:00Z", updatedDetail.Project.LastUpdatedAt)
	}

	// Verify injected EditCapabilityChecker values flow unchanged into GetProjectDetail.
	t.Run("injected edit capabilities", func(t *testing.T) {
		notAllowlisted := project.EditReasonConfigurationNotAllowlisted
		unchecked := project.EditReasonCapabilityUnchecked
		cases := []struct {
			name     string
			injected project.EditCapability
			wantEdit bool
			wantCode *project.EditReasonCode
		}{
			{
				name:     "editable true",
				injected: project.EditCapability{Editable: true, ReasonCode: nil},
				wantEdit: true,
				wantCode: nil,
			},
			{
				name:     "editable false allowlist reason",
				injected: project.EditCapability{Editable: false, ReasonCode: &notAllowlisted},
				wantEdit: false,
				wantCode: &notAllowlisted,
			},
			{
				name:     "wsl capability unchecked",
				injected: project.EditCapability{Editable: false, ReasonCode: &unchecked},
				wantEdit: false,
				wantCode: &unchecked,
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_, _, _, pIPC, sIPC, _ := setupTempEnv(t, []string{rootDir}, fixedEditChecker{result: tc.injected})
				if _, err := sIPC.TriggerScan(ctx); err != nil {
					t.Fatalf("TriggerScan: %v", err)
				}
				lst, err := pIPC.ListProjects(ctx)
				if err != nil {
					t.Fatalf("ListProjects: %v", err)
				}
				det, err := pIPC.GetProjectDetail(ctx, lst.Projects[0].ID, "")
				if err != nil {
					t.Fatalf("GetProjectDetail: %v", err)
				}
				if len(det.Documents) == 0 {
					t.Fatal("expected at least 1 document")
				}
				doc := det.Documents[0]
				if doc.Editable != tc.wantEdit {
					t.Fatalf("editable = %v, want %v", doc.Editable, tc.wantEdit)
				}
				switch {
				case tc.wantCode == nil && doc.EditReasonCode != nil:
					t.Fatalf("edit_reason_code = %v, want nil", *doc.EditReasonCode)
				case tc.wantCode != nil && (doc.EditReasonCode == nil || *doc.EditReasonCode != *tc.wantCode):
					t.Fatalf("edit_reason_code = %v, want %q", doc.EditReasonCode, *tc.wantCode)
				}
			})
		}
	})
}
