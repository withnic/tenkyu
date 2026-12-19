package main

import (
	"context"
	"io"
	"log"
	"os"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
	"tenkyu/frontend"
	"tenkyu/internal/features/project"
	"tenkyu/internal/features/scan"
	"tenkyu/internal/features/search"
	"tenkyu/internal/features/task"
	"tenkyu/internal/presentation"
	"tenkyu/internal/shared/db"
	"tenkyu/internal/shared/pathguard"
	"tenkyu/internal/shared/safereplace"
	"tenkyu/internal/shared/uncworker"
)

func main() {
	handled, err := maybeRunWorker(os.Args[1:], os.Stdin, os.Stdout, uncworker.NewFSHandler())
	if handled {
		if err != nil {
			os.Exit(1)
		}
		return
	}

	settingsStore, scanService := loadScanService()
	store, err := openDatabase(scanService)
	if err != nil {
		log.Fatal(err)
	}
	defer func() {
		if err := store.Close(); err != nil {
			log.Printf("close db: %v", err)
		}
	}()

	lifecycle := buildLifecycle(settingsStore, scanService, store)
	defer lifecycle.Shutdown()

	projectRepo := project.NewSQLiteRepository(store)
	editChecker := project.NewWorkerEditCapabilityChecker(workerClientOptions())
	projectService := project.NewService(projectRepo, project.ServiceOptions{
		ConfigErrorProvider: scanService.ConfigError,
		EditChecker:         editChecker,
		ImageLocator:        projectRepo,
		ImageReader: project.NewRootImageReader(scan.NewFSRootOpener(scan.FSRootOpenerOptions{
			WorkerOptions: workerClientOptions(),
		})),
	})
	taskService := task.NewService(task.ServiceOptions{
		Store: task.NewSQLiteDocumentStore(store),
		Writer: task.NewSourceRouterWithOptions(safereplace.Options{}, task.NewWorkerStarter(workerClientOptions()),
			task.SourceRouterOptions{Updates: scanService.UpdateTracker()}),
		EditChecker: editChecker,
		Locker:      scanService.Locker(),
	})
	searchRepo := search.NewSQLiteRepository(store)
	searchService := search.NewService(searchRepo, search.ServiceOptions{})

	var app *application.App
	openOrigin := presentation.URLOpenerFunc(func(url string) error {
		return app.Browser.OpenURL(url)
	})
	app = application.New(application.Options{
		Name: "tenkyu",
		Windows: application.WindowsOptions{
			WebviewUserDataPath: os.Getenv("TENKYU_WEBVIEW_DATA_DIR"),
		},
		Assets: application.AssetOptions{
			Handler:    application.BundledAssetFileServer(frontend.Assets),
			Middleware: frontend.WithContentSecurityPolicy,
		},
		MarshalError: presentation.MarshalIPCError,
		OnShutdown:   lifecycle.Shutdown,
		Services: []application.Service{
			application.NewService(presentation.NewAppService(scanService)),
			application.NewService(presentation.NewProjectServiceWithOpener(projectService, taskService, openOrigin)),
			application.NewService(presentation.NewScanService(lifecycle)),
			application.NewService(presentation.NewSearchService(searchService)),
			application.NewService(newSettingsService(settingsStore, lifecycle)),
		},
	})
	win := app.Window.NewWithOptions(mainWindowOptions(newHostNavigationGuard(isInitialAppURL, log.Printf)))
	if win != nil {
		win.RegisterHook(events.Common.WindowClosing, func(*application.WindowEvent) {
			lifecycle.HandleWindowClosing()
		})
	}
	lifecycle.StartStartupScan()
	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}

func workerClientOptions() uncworker.ClientOptions {
	exePath, err := os.Executable()
	if err != nil {
		log.Printf("resolve executable path: %v", err)
	}
	return uncworker.ClientOptions{
		ExePath: exePath,
		OnUnreaped: func(rec uncworker.UnreapedRecord) {
			log.Printf("unreaped unc worker: pid=%d started=%s reason=%s elapsed=%s",
				rec.PID, rec.StartedAt.UTC().Format(time.RFC3339), rec.Reason, rec.Elapsed)
		},
	}
}

func buildLifecycle(settingsStore *scan.RootSettingsStore, scanService *scan.Service, store *db.DB) *appLifecycle {
	opener := scan.NewFSRootOpener(scan.FSRootOpenerOptions{
		WorkerOptions: workerClientOptions(),
	})
	gitExtractor := scan.NewLocalGitExtractor(scan.LocalGitExtractorOptions{})
	indexStore := scan.NewSQLiteIndexStore(store)

	var configLoader scan.ConfigLoader
	if settingsStore != nil {
		configLoader = settingsStore.ConfigLoader()
	}

	runOpts := scan.RunOptions{
		ConfigLoader: configLoader,
		Opener:       opener,
		Store:        indexStore,
		Sync: scan.SyncOptions{
			GitExtractor: gitExtractor,
		},
	}
	return newAppLifecycle(
		context.Background(),
		func(ctx context.Context) (scan.ScanResult, error) {
			return scanService.RunScan(ctx, runOpts)
		},
		func(err error) {
			log.Printf("startup scan: %v", err)
		},
	)
}

func loadScanService() (*scan.RootSettingsStore, *scan.Service) {
	path, err := scan.DefaultConfigPath()
	if err != nil {
		log.Printf("scan disabled: config path: %v", err)
		return nil, scan.NewService(scan.Config{}, err)
	}
	if _, _, err := scan.LoadOrInit(path); err != nil {
		log.Printf("scan disabled: config: %v", err)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		log.Printf("hayate roots: home directory: %v", err)
	}
	settingsStore := scan.NewRootSettingsStore(scan.RootSettingsStoreOptions{
		ConfigPath: path,
		HayatePath: scan.DefaultHayatePath(home),
		Home:       home,
	})
	config, err := settingsStore.Load().ScanConfig()
	if err != nil {
		log.Printf("scan disabled: %v", err)
		return settingsStore, scan.NewService(scan.Config{}, err)
	}
	return settingsStore, scan.NewService(config, nil)
}

func openDatabase(scanService *scan.Service) (*db.DB, error) {
	dbPath, err := db.DefaultPath()
	if err != nil {
		return nil, err
	}
	cfg := scanService.Config()
	roots := make([]pathguard.Path, 0, len(cfg.Roots))
	for _, root := range cfg.Roots {
		roots = append(roots, pathguard.Path{
			Path:        root.Path,
			Environment: pathguard.Environment(root.Environment),
			Key:         root.Key,
		})
	}
	return db.Open(context.Background(), dbPath, db.Options{RegisteredRoots: roots})
}

func maybeRunWorker(args []string, stdin io.Reader, stdout io.Writer, handler uncworker.Handler) (bool, error) {
	if len(args) == 1 && args[0] == uncworker.WorkerArg {
		return true, uncworker.RunWorker(context.Background(), stdin, stdout, handler)
	}
	return false, nil
}
