package main

import (
	"net/url"
	"strings"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// appStartURL is where Wails v3 on Windows loads the embedded assets for the window URL "/" (ADR-010).
const appStartURL = "http://wails.localhost/"

const mainWindowPath = "/"

// hostNavigationGuard cancels top-level navigations that leave the app and handles every new-window request.
type hostNavigationGuard struct {
	isAllowed func(rawURL string) bool
	logf      func(format string, args ...any)
}

func newHostNavigationGuard(isAllowed func(rawURL string) bool, logf func(format string, args ...any)) *hostNavigationGuard {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	return &hostNavigationGuard{isAllowed: isAllowed, logf: logf}
}

// NavigationStarting allows only URLs accepted by isAllowed and cancels the rest, including unreadable URLs.
func (g *hostNavigationGuard) NavigationStarting(event application.WebviewNavigationStartingEvent) {
	uri, err := event.URI()
	if err == nil && g.isAllowed != nil && g.isAllowed(uri) {
		return
	}
	if err != nil {
		g.logf("navigation blocked: unreadable uri: %v", err)
	} else {
		g.logf("navigation blocked: %q", uri)
	}
	if cancelErr := event.Cancel(); cancelErr != nil {
		g.logf("navigation cancel failed: %v", cancelErr)
	}
}

// NewWindowRequested marks every request as handled without providing a window, whatever its destination.
func (g *hostNavigationGuard) NewWindowRequested(event application.WebviewNewWindowRequestedEvent) {
	if uri, err := event.URI(); err == nil {
		g.logf("new window blocked: %q", uri)
	} else {
		g.logf("new window blocked: unreadable uri: %v", err)
	}
	if err := event.SetHandled(); err != nil {
		g.logf("new window handling failed: %v", err)
	}
}

// isInitialAppURL reports whether rawURL is the initial app URL, ignoring only the fragment.
func isInitialAppURL(rawURL string) bool {
	got, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	want, err := url.Parse(appStartURL)
	if err != nil {
		return false
	}
	return strings.EqualFold(got.Scheme, want.Scheme) &&
		got.User == nil &&
		strings.EqualFold(got.Host, want.Host) &&
		got.Opaque == "" &&
		got.EscapedPath() == want.EscapedPath() &&
		!got.ForceQuery && got.RawQuery == ""
}

func mainWindowOptions(guard *hostNavigationGuard) application.WebviewWindowOptions {
	return application.WebviewWindowOptions{
		Title: "tenkyu",
		URL:   mainWindowPath,
		Windows: application.WindowsWindow{
			NavigationStarting: guard.NavigationStarting,
			NewWindowRequested: guard.NewWindowRequested,
		},
	}
}
