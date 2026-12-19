//go:build desktoptest && windows

package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"github.com/wailsapp/wails/v3/pkg/application"
	"golang.org/x/sys/windows"
)

const (
	navFixtureModeEnv  = "TENKYU_NAV_FIXTURE"
	navFixtureGuarded  = "guarded"
	navFixtureControl  = "unguarded"
	navFixtureResult   = "NAVFIXTURE:"
	navFixtureProbes   = 2
	navFixtureDeadline = 8 * time.Second
	navFixtureSettle   = 500 * time.Millisecond
	navFixtureExternal = "https://127.0.0.1:9/external"
)

// Opens a new window two ways, then navigates the top level away and reports where the page is.
const navFixtureHTML = `<!doctype html><html><head><meta charset="utf-8"><title>nav fixture</title></head><body>
<p>tenkyu navigation fixture</p>
<script>
const ext = '` + navFixtureExternal + `';
const opened = window.open(ext + '?via=open', '_blank');
const a = document.createElement('a');
a.href = ext + '?via=anchor';
a.target = '_blank';
document.body.appendChild(a);
a.click();
setTimeout(() => { location.href = ext + '?via=top'; }, 300);
const probe = (n) => fetch('/probe?n=' + n + '&href=' + encodeURIComponent(location.href) + '&opened_null=' + (opened === null));
setTimeout(() => probe(1), 1500);
setTimeout(() => probe(2), 3000);
</script></body></html>`

type navFixtureReport struct {
	Mode        string              `json:"mode"`
	RootServed  int                 `json:"root_served"`
	Navigations []navFixtureEvent   `json:"navigations"`
	NewWindows  []navFixtureEvent   `json:"new_windows"`
	Probes      []map[string]string `json:"probes"`
	WindowCount int                 `json:"window_count"`
}

type navFixtureEvent struct {
	URI    string `json:"uri"`
	Acted  bool   `json:"acted"`
	ActErr string `json:"act_err,omitempty"`
}

type navFixtureRecorder struct {
	mu     sync.Mutex
	report navFixtureReport
	probed chan struct{}
}

type recordingNavigation struct {
	application.WebviewNavigationStartingEvent
	rec *navFixtureEvent
}

func (e recordingNavigation) Cancel() error {
	err := e.WebviewNavigationStartingEvent.Cancel()
	e.rec.Acted = true
	if err != nil {
		e.rec.ActErr = err.Error()
	}
	return err
}

type recordingNewWindow struct {
	application.WebviewNewWindowRequestedEvent
	rec *navFixtureEvent
}

func (e recordingNewWindow) SetHandled() error {
	err := e.WebviewNewWindowRequestedEvent.SetHandled()
	e.rec.Acted = true
	if err != nil {
		e.rec.ActErr = err.Error()
	}
	return err
}

func TestMain(m *testing.M) {
	if mode := os.Getenv(navFixtureModeEnv); mode != "" {
		os.Exit(runNavigationFixture(mode))
	}
	os.Exit(m.Run())
}

func runNavigationFixture(mode string) int {
	rec := &navFixtureRecorder{report: navFixtureReport{Mode: mode}, probed: make(chan struct{}, navFixtureProbes)}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			rec.mu.Lock()
			rec.report.RootServed++
			rec.mu.Unlock()
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(navFixtureHTML))
		case "/probe":
			probe := map[string]string{}
			for key := range r.URL.Query() {
				probe[key] = r.URL.Query().Get(key)
			}
			rec.mu.Lock()
			rec.report.Probes = append(rec.report.Probes, probe)
			rec.mu.Unlock()
			rec.probed <- struct{}{}
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	})
	app := application.New(application.Options{
		Name:    "tenkyu-nav-fixture",
		Windows: application.WindowsOptions{WebviewUserDataPath: os.Getenv("TENKYU_WEBVIEW_DATA_DIR")},
		Assets:  application.AssetOptions{Handler: handler},
	})

	guard := newHostNavigationGuard(isInitialAppURL, nil)
	opts := mainWindowOptions(guard)
	production := opts.Windows
	opts.Windows.NavigationStarting = func(event application.WebviewNavigationStartingEvent) {
		uri, _ := event.URI()
		rec.mu.Lock()
		rec.report.Navigations = append(rec.report.Navigations, navFixtureEvent{URI: uri})
		entry := &rec.report.Navigations[len(rec.report.Navigations)-1]
		if mode == navFixtureGuarded {
			production.NavigationStarting(recordingNavigation{event, entry})
		}
		rec.mu.Unlock()
	}
	opts.Windows.NewWindowRequested = func(event application.WebviewNewWindowRequestedEvent) {
		uri, _ := event.URI()
		rec.mu.Lock()
		rec.report.NewWindows = append(rec.report.NewWindows, navFixtureEvent{URI: uri})
		entry := &rec.report.NewWindows[len(rec.report.NewWindows)-1]
		if mode == navFixtureGuarded {
			production.NewWindowRequested(recordingNewWindow{event, entry})
		}
		rec.mu.Unlock()
	}
	app.Window.NewWithOptions(opts)

	go func() {
		deadline := time.After(navFixtureDeadline)
		for received := 0; received < navFixtureProbes; {
			select {
			case <-rec.probed:
				received++
			case <-deadline:
				received = navFixtureProbes
			}
		}
		time.Sleep(navFixtureSettle)
		count := countProcessTreeWindows(uint32(os.Getpid()))
		rec.mu.Lock()
		rec.report.WindowCount = count
		rec.mu.Unlock()
		app.Quit()
	}()
	if err := app.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "fixture run:", err)
		return 1
	}
	rec.mu.Lock()
	data, err := json.Marshal(rec.report)
	rec.mu.Unlock()
	if err != nil {
		return 1
	}
	fmt.Println(navFixtureResult + string(data))
	return 0
}

// countProcessTreeWindows counts visible top-level windows owned by root or its descendants (WebView2 popups live in child processes).
func countProcessTreeWindows(root uint32) int {
	tree := map[uint32]bool{root: true}
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err == nil {
		parents := map[uint32]uint32{}
		entry := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
		for err = windows.Process32First(snap, &entry); err == nil; err = windows.Process32Next(snap, &entry) {
			parents[entry.ProcessID] = entry.ParentProcessID
		}
		_ = windows.CloseHandle(snap)
		for grew := true; grew; {
			grew = false
			for pid, parent := range parents {
				if !tree[pid] && tree[parent] {
					tree[pid] = true
					grew = true
				}
			}
		}
	}
	count := 0
	callback := windows.NewCallback(func(hwnd windows.HWND, _ uintptr) uintptr {
		var pid uint32
		if _, err := windows.GetWindowThreadProcessId(hwnd, &pid); err == nil && tree[pid] && windows.IsWindowVisible(hwnd) {
			count++
		}
		return 1
	})
	_ = windows.EnumWindows(callback, nil)
	return count
}

func runNavigationFixtureChild(t *testing.T, mode string) navFixtureReport {
	t.Helper()
	profile := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), navFixtureModeEnv+"="+mode, "TENKYU_WEBVIEW_DATA_DIR="+profile)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%s fixture: %v\n%s", mode, err, out)
	}
	scanner := bufio.NewScanner(strings.NewReader(string(out)))
	for scanner.Scan() {
		if line, ok := strings.CutPrefix(scanner.Text(), navFixtureResult); ok {
			var report navFixtureReport
			if err := json.Unmarshal([]byte(line), &report); err != nil {
				t.Fatalf("%s fixture report: %v", mode, err)
			}
			t.Logf("%s fixture: %s", mode, line)
			return report
		}
	}
	t.Fatalf("%s fixture printed no report:\n%s", mode, out)
	return navFixtureReport{}
}

func TestHostNavigation10a(t *testing.T) {
	guarded := runNavigationFixtureChild(t, navFixtureGuarded)
	if guarded.RootServed < 1 {
		t.Errorf("initial app URL was not served")
	}
	if len(guarded.Navigations) == 0 || guarded.Navigations[0].URI != appStartURL || guarded.Navigations[0].Acted {
		t.Errorf("initial navigation not allowed: %+v", guarded.Navigations)
	}
	sawTop := false
	for _, nav := range guarded.Navigations {
		external := strings.HasPrefix(nav.URI, navFixtureExternal)
		if external && (!nav.Acted || nav.ActErr != "") {
			t.Errorf("external navigation not cancelled: %+v", nav)
		}
		sawTop = sawTop || strings.Contains(nav.URI, "via=top")
	}
	if !sawTop {
		t.Errorf("top-level external navigation never started: %+v", guarded.Navigations)
	}
	if len(guarded.NewWindows) < 2 {
		t.Errorf("want new-window requests from window.open and target=_blank, got %+v", guarded.NewWindows)
	}
	for _, nw := range guarded.NewWindows {
		if !nw.Acted || nw.ActErr != "" {
			t.Errorf("new window not handled: %+v", nw)
		}
	}
	if len(guarded.Probes) != navFixtureProbes {
		t.Errorf("probes = %+v, want %d", guarded.Probes, navFixtureProbes)
	}
	for _, p := range guarded.Probes {
		if p["href"] != appStartURL || p["opened_null"] != "true" {
			t.Errorf("page left the app or window.open returned a window: %+v", p)
		}
	}
	if guarded.WindowCount != 1 {
		t.Errorf("visible windows = %d, want 1 (no new window)", guarded.WindowCount)
	}

	// Control: without the guard the same fixture must be detected as leaving the app or opening windows.
	control := runNavigationFixtureChild(t, navFixtureControl)
	stayed := len(control.Probes) == navFixtureProbes && control.Probes[navFixtureProbes-1]["href"] == appStartURL
	if stayed && control.WindowCount <= 1 {
		t.Errorf("control run without the guard was not detected: %+v", control)
	}
}
