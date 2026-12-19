package scan

import (
	"encoding/json"
	"errors"
	"testing"

	"tenkyu/internal/shared/pathguard"
)

func TestCFG01RejectsUnknownVersionAndBrokenConfig(t *testing.T) {
	tests := []struct {
		name string
		body string
		kind ConfigErrorKind
	}{
		{name: "unknown version", body: `{"version":2,"roots":[]}`, kind: ConfigErrorVersion},
		{name: "missing version", body: `{"roots":[]}`, kind: ConfigErrorVersion},
		{name: "broken json", body: `{"version":1,"roots":[}`, kind: ConfigErrorSyntax},
		{name: "roots has wrong type", body: `{"version":1,"roots":{}}`, kind: ConfigErrorSyntax},
		{name: "top level is array", body: `[]`, kind: ConfigErrorSyntax},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := ParseConfig([]byte(test.body))
			requireConfigErrorKind(t, err, test.kind)
		})
	}
}

func TestCFG01AcceptsJSONCAndEmptyRoots(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{name: "empty roots", body: `{"version":1,"roots":[]}`},
		{name: "omitted roots", body: `{"version":1}`},
		{
			name: "comments and trailing commas",
			body: "{\n// registered roots\n\"version\": 1,\n\"roots\": [\"C:\\\\work\",],\n}\n",
		},
		{
			name: "utf8 bom",
			body: string([]byte{0xef, 0xbb, 0xbf}) + `{"version":1,"roots":[]}`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			config, err := ParseConfig([]byte(test.body))
			if err != nil {
				t.Fatalf("ParseConfig: %v", err)
			}
			if config.Version != ConfigVersion {
				t.Fatalf("version = %d, want %d", config.Version, ConfigVersion)
			}
		})
	}
}

func TestCFG01RootComparison(t *testing.T) {
	tests := []struct {
		name  string
		roots []string
		kind  ConfigErrorKind
	}{
		{
			name:  "windows duplicate ignores case",
			roots: []string{`C:\work`, `c:\WORK`},
			kind:  ConfigErrorDuplicate,
		},
		{
			name:  "windows duplicate ignores dot component",
			roots: []string{`C:\work`, `C:\work\.`},
			kind:  ConfigErrorDuplicate,
		},
		{
			name:  "windows containment",
			roots: []string{`C:\work`, `C:\work\app`},
			kind:  ConfigErrorContainment,
		},
		{
			name:  "windows containment reverse order",
			roots: []string{`C:\work\app`, `C:\work`},
			kind:  ConfigErrorContainment,
		},
		{
			name:  "drive root contains child",
			roots: []string{`C:\`, `C:\work`},
			kind:  ConfigErrorContainment,
		},
		{
			name:  "windows siblings are allowed",
			roots: []string{`C:\work`, `C:\workshop`},
		},
		{
			name:  "wsl server and distro ignore case",
			roots: []string{`\\wsl.localhost\Ubuntu\home\dev`, `\\WSL.LOCALHOST\UBUNTU\home\dev`},
			kind:  ConfigErrorDuplicate,
		},
		{
			name:  "wsl inner path keeps case",
			roots: []string{`\\wsl.localhost\Ubuntu\home\dev`, `\\wsl.localhost\Ubuntu\home\Dev`},
		},
		{
			name:  "wsl containment uses inner case",
			roots: []string{`\\wsl.localhost\Ubuntu\home\dev`, `\\wsl.localhost\Ubuntu\home\dev\app`},
			kind:  ConfigErrorContainment,
		},
		{
			name:  "wsl case difference is not containment",
			roots: []string{`\\wsl.localhost\Ubuntu\home\dev`, `\\wsl.localhost\Ubuntu\home\Dev\app`},
		},
		{
			name:  "different distros are independent",
			roots: []string{`\\wsl.localhost\Ubuntu\home`, `\\wsl.localhost\Debian\home`},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			config, err := ParseConfig(configJSON(t, test.roots))
			if test.kind == "" {
				if err != nil {
					t.Fatalf("ParseConfig: %v", err)
				}
				if len(config.Roots) != len(test.roots) {
					t.Fatalf("roots = %d, want %d", len(config.Roots), len(test.roots))
				}
				return
			}
			requireConfigErrorKind(t, err, test.kind)
		})
	}
}

func TestCFG01RejectsUnsafeRoots(t *testing.T) {
	tests := []struct {
		name string
		root string
		want error
	}{
		{name: "general UNC", root: `\\server\share\root`, want: pathguard.ErrGeneralUNC},
		{name: "device path", root: `\\.\C:\root`, want: pathguard.ErrDevicePath},
		{name: "extended device path", root: `\\?\C:\root`, want: pathguard.ErrDevicePath},
		{name: "parent reference", root: `C:\root\..\outside`, want: pathguard.ErrParentReference},
		{name: "WSL parent reference", root: `\\wsl.localhost\Ubuntu\home\..\etc`, want: pathguard.ErrParentReference},
		{name: "alternate stream", root: `C:\root\file.txt:secret`, want: pathguard.ErrAlternateStream},
		{name: "reserved NUL", root: `C:\root\NUL`, want: pathguard.ErrDeviceName},
		{name: "reserved COM port with extension", root: `C:\root\COM1.txt`, want: pathguard.ErrDeviceName},
		{name: "WSL reserved name", root: `\\wsl.localhost\Ubuntu\home\aux\file`, want: pathguard.ErrDeviceName},
		{name: "trailing dot component", root: `C:\root\dir.\file`, want: pathguard.ErrInvalidPath},
		{name: "relative path", root: `projects\tenkyu`, want: pathguard.ErrNotAbsolute},
		{name: "drive relative path", root: `C:projects`, want: pathguard.ErrNotAbsolute},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := ParseConfig(configJSON(t, []string{test.root}))
			requireConfigErrorKind(t, err, ConfigErrorInvalidRoot)
			if !errors.Is(err, test.want) {
				t.Fatalf("error = %v, want %v", err, test.want)
			}
		})
	}
}

func TestCFG01ServiceStopsOnInvalidConfig(t *testing.T) {
	valid, err := ParseConfig(configJSON(t, []string{`C:\work`}))
	if err != nil {
		t.Fatal(err)
	}
	service := NewService(valid, nil)
	if !service.ScanAllowed() {
		t.Fatal("valid config must allow scanning")
	}
	if got := service.Config().Roots[0]; got.Path != `C:\work` || got.Environment != EnvironmentWindows || got.Key == "" {
		t.Fatalf("unexpected root: %+v", got)
	}

	_, err = ParseConfig([]byte(`{"version":2,"roots":[]}`))
	if err == nil {
		t.Fatal("expected config error")
	}
	service = NewService(Config{}, err)
	if service.ScanAllowed() {
		t.Fatal("invalid config must stop scanning")
	}
	if service.ConfigError() == nil {
		t.Fatal("config error must be retained")
	}
}

func configJSON(t *testing.T, roots []string) []byte {
	t.Helper()
	data, err := json.Marshal(map[string]any{"version": 1, "roots": roots})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func requireConfigErrorKind(t *testing.T, err error, kind ConfigErrorKind) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected %s error", kind)
	}
	var configErr *ConfigError
	if !errors.As(err, &configErr) {
		t.Fatalf("error type = %T, want *ConfigError: %v", err, err)
	}
	if configErr.Kind != kind {
		t.Fatalf("kind = %s, want %s: %v", configErr.Kind, kind, err)
	}
}
