package frontend

import "net/http"

// ContentSecurityPolicy is the design 03 §4 policy; index.html carries the same value in a meta tag.
const ContentSecurityPolicy = "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; " +
	"object-src 'none'; frame-src 'none'; base-uri 'none'; form-action 'none'"

// WithContentSecurityPolicy adds the CSP header to every response served from the embedded assets.
func WithContentSecurityPolicy(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", ContentSecurityPolicy)
		next.ServeHTTP(w, r)
	})
}
