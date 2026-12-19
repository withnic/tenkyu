package main

import (
	"errors"
	"testing"
)

type fakeNavigationEvent struct {
	uri       string
	uriErr    error
	cancelled int
}

func (e *fakeNavigationEvent) URI() (string, error) { return e.uri, e.uriErr }

func (e *fakeNavigationEvent) Cancel() error {
	e.cancelled++
	return nil
}

type fakeNewWindowEvent struct {
	uri     string
	uriErr  error
	handled int
}

func (e *fakeNewWindowEvent) URI() (string, error) { return e.uri, e.uriErr }

func (e *fakeNewWindowEvent) SetHandled() error {
	e.handled++
	return nil
}

func TestTVIEW04HostGuardUsesInjectedURLPolicy(t *testing.T) {
	var asked []string
	guard := newHostNavigationGuard(func(raw string) bool {
		asked = append(asked, raw)
		return raw == "app://allowed/"
	}, nil)

	allowed := &fakeNavigationEvent{uri: "app://allowed/"}
	guard.NavigationStarting(allowed)
	if allowed.cancelled != 0 {
		t.Fatalf("allowed navigation cancelled %d times", allowed.cancelled)
	}

	external := &fakeNavigationEvent{uri: "https://example.com/"}
	guard.NavigationStarting(external)
	if external.cancelled != 1 {
		t.Fatalf("external navigation cancelled %d times, want 1", external.cancelled)
	}
	if len(asked) != 2 || asked[0] != "app://allowed/" || asked[1] != "https://example.com/" {
		t.Fatalf("policy calls = %q", asked)
	}

	unreadable := &fakeNavigationEvent{uriErr: errors.New("E_FAIL")}
	guard.NavigationStarting(unreadable)
	if unreadable.cancelled != 1 {
		t.Fatalf("unreadable navigation cancelled %d times, want 1", unreadable.cancelled)
	}
	if len(asked) != 2 {
		t.Fatalf("policy consulted for unreadable uri: %q", asked)
	}
}

func TestTVIEW04ProductionGuardNavigation(t *testing.T) {
	guard := newHostNavigationGuard(isInitialAppURL, nil)
	cases := []struct {
		uri    string
		cancel bool
	}{
		{appStartURL, false},
		{"http://wails.localhost/#heading", false},
		{"HTTP://WAILS.LOCALHOST/", false},
		{"http://wails.localhost/index.html", true},
		{"http://wails.localhost/?q=1", true},
		{"http://wails.localhost/?", true},
		{"http://wails.localhost:8080/", true},
		{"http://user@wails.localhost/", true},
		{"https://wails.localhost/", true},
		{"http://wails.localhost.example.com/", true},
		{"https://example.com/", true},
		{"file:///C:/Users/me/notes.md", true},
		{"about:blank", true},
		{"javascript:alert(1)", true},
		{"data:text/html,<p>x</p>", true},
		{"", true},
		{"http://[::1", true},
	}
	for _, tc := range cases {
		event := &fakeNavigationEvent{uri: tc.uri}
		guard.NavigationStarting(event)
		if got := event.cancelled == 1; got != tc.cancel || event.cancelled > 1 {
			t.Errorf("NavigationStarting(%q): cancelled %d times, want cancel=%v", tc.uri, event.cancelled, tc.cancel)
		}
	}
}

func TestTVIEW04NewWindowAlwaysHandled(t *testing.T) {
	guard := newHostNavigationGuard(func(string) bool { return true }, nil)
	for _, tc := range []fakeNewWindowEvent{
		{uri: appStartURL},
		{uri: "https://example.com/"},
		{uri: "about:blank"},
		{uriErr: errors.New("E_FAIL")},
	} {
		event := tc
		guard.NewWindowRequested(&event)
		if event.handled != 1 {
			t.Errorf("NewWindowRequested(%q, %v): handled %d times, want 1", tc.uri, tc.uriErr, event.handled)
		}
	}
}

func TestTVIEW04MainWindowUsesGuard(t *testing.T) {
	guard := newHostNavigationGuard(isInitialAppURL, nil)
	opts := mainWindowOptions(guard)
	if opts.URL != mainWindowPath {
		t.Fatalf("URL = %q, want %q", opts.URL, mainWindowPath)
	}
	if opts.Windows.NavigationStarting == nil || opts.Windows.NewWindowRequested == nil {
		t.Fatal("main window has no navigation hooks")
	}
	nav := &fakeNavigationEvent{uri: "https://example.com/"}
	opts.Windows.NavigationStarting(nav)
	win := &fakeNewWindowEvent{uri: appStartURL}
	opts.Windows.NewWindowRequested(win)
	if nav.cancelled != 1 || win.handled != 1 {
		t.Fatalf("hooks not wired to guard: cancelled=%d handled=%d", nav.cancelled, win.handled)
	}
}
