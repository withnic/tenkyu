package frontend

import (
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"testing"
)

func TestContentSecurityPolicyHeader(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("<!doctype html>"))
	})
	for _, path := range []string{"/", "/index.html", "/assets/index.js"} {
		rec := httptest.NewRecorder()
		WithContentSecurityPolicy(next).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if got := rec.Header().Get("Content-Security-Policy"); got != ContentSecurityPolicy {
			t.Fatalf("%s: CSP header = %q, want %q", path, got, ContentSecurityPolicy)
		}
	}
}

func TestIndexHTMLMetaMatchesPolicy(t *testing.T) {
	raw, err := os.ReadFile("index.html")
	if err != nil {
		t.Fatal(err)
	}
	meta := regexp.MustCompile(`<meta http-equiv="Content-Security-Policy" content="([^"]*)">`).FindSubmatch(raw)
	if meta == nil {
		t.Fatal("index.html has no CSP meta tag")
	}
	if string(meta[1]) != ContentSecurityPolicy {
		t.Fatalf("meta CSP = %q, want %q", meta[1], ContentSecurityPolicy)
	}
}
