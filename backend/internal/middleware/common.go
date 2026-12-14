package middleware

import (
	"net/http"
)

// responseWriter wraps http.ResponseWriter to capture status and bytes.
type responseWriter struct {
	http.ResponseWriter
	status int
	bytes  int64
}

func (rw *responseWriter) WriteHeader(code int) {
	rw.status = code
	rw.ResponseWriter.WriteHeader(code)
}

func (rw *responseWriter) Write(b []byte) (int, error) {
	n, err := rw.ResponseWriter.Write(b)
	rw.bytes += int64(n)
	return n, err
}

// routePattern extracts a route pattern from the request URL.
// This is a best-effort attempt; for exact patterns, use a router that
// stores the pattern in context (e.g., chi, gorilla/mux).
// Here we fall back to the raw path without query string.
func routePattern(r *http.Request) string {
	// If using a router that stores the pattern, read it from context.
	// For now, return the raw path without query string.
	path := r.URL.Path
	// Could be enhanced with a custom router that stores patterns.
	return path
}
