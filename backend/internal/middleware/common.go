package middleware

import (
	"net/http"
	"strings"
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

// metricMethod bounds the "method" label to a fixed set so that arbitrary
// request methods cannot create new Prometheus time series.
func metricMethod(method string) string {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut,
		http.MethodPatch, http.MethodDelete, http.MethodOptions,
		http.MethodConnect, http.MethodTrace:
		return method
	default:
		return "other"
	}
}

// routePattern returns a bounded route label for metrics and access logs.
//
// Never return r.URL.Path: every book filename and every bot probe is a
// distinct path, and using it as a label lets any client create unbounded
// Prometheus series. The outer mux only records the "/api/" subtree pattern,
// so classify the path into a small fixed set instead.
func routePattern(r *http.Request) string {
	return routeLabel(r.URL.Path)
}

func routeLabel(path string) string {
	switch {
	case path == "/api/healthz":
		return "healthz"
	case path == "/api/login", path == "/api/refresh", path == "/api/logout",
		path == "/api/register/request", path == "/api/register/verify",
		path == "/api/auth/google/login", path == "/api/auth/google/callback":
		return "auth"
	case path == "/api/protected/profile":
		return "profile"
	case path == "/api/protected/library", strings.HasPrefix(path, "/api/protected/library/"):
		return "library"
	case path == "/api/protected/upload":
		return "upload"
	case strings.HasPrefix(path, "/api/protected/files/"):
		return "files"
	default:
		return "other"
	}
}
