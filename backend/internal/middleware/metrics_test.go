package middleware

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"bookapp/internal/metrics"

	"github.com/prometheus/client_golang/prometheus/testutil"
)

func TestRouteLabelIsBounded(t *testing.T) {
	cases := map[string]string{
		"/api/healthz":                          "healthz",
		"/api/login":                            "auth",
		"/api/refresh":                          "auth",
		"/api/logout":                           "auth",
		"/api/register/request":                 "auth",
		"/api/register/verify":                  "auth",
		"/api/auth/google/login":                "auth",
		"/api/auth/google/callback":             "auth",
		"/api/protected/profile":                "profile",
		"/api/protected/library":                "library",
		"/api/protected/library/":               "library",
		"/api/protected/library/progress":       "library",
		"/api/protected/upload":                 "upload",
		"/api/protected/files/user-1/book.epub": "files",
		"/api/protected/files/other/x":          "files",
		"/api/unknown":                          "other",
		"/wp-login.php":                         "other",
		"/":                                     "other",
		"":                                      "other",
	}
	for path, want := range cases {
		if got := routeLabel(path); got != want {
			t.Errorf("routeLabel(%q) = %q, want %q", path, got, want)
		}
	}
}

func TestMetricMethodIsBounded(t *testing.T) {
	allowed := []string{
		http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut,
		http.MethodPatch, http.MethodDelete, http.MethodOptions,
		http.MethodConnect, http.MethodTrace,
	}
	for _, m := range allowed {
		if got := metricMethod(m); got != m {
			t.Errorf("metricMethod(%q) = %q, want %q", m, got, m)
		}
	}
	for _, m := range []string{"", "BREW", "XPROBE1", "get", "G" + http.MethodGet} {
		if got := metricMethod(m); got != "other" {
			t.Errorf("metricMethod(%q) = %q, want other", m, got)
		}
	}
}

// TestMetricsLabelsStayBounded sends many distinct paths and arbitrary
// methods through the middleware and asserts the label cardinality stays
// fixed. This is the regression test for using r.URL.Path as a label.
func TestMetricsLabelsStayBounded(t *testing.T) {
	handler := Metrics(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	for i := 0; i < 1000; i++ {
		var path string
		switch i % 5 {
		case 0:
			path = fmt.Sprintf("/wp-login.php?probe=%d", i)
		case 1:
			path = fmt.Sprintf("/api/protected/library/%d", i)
		case 2:
			path = fmt.Sprintf("/api/unknown/%d", i)
		default:
			path = fmt.Sprintf("/api/protected/files/u/%d.epub", i)
		}

		method := http.MethodGet
		if i%50 == 0 {
			method = fmt.Sprintf("XPROBE%d", i)
		}

		req := httptest.NewRequest(method, path, nil)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
	}

	if got := testutil.CollectAndCount(metrics.HTTPRequestsTotal); got >= 40 {
		t.Fatalf("http_requests_total has %d series, want < 40 (unbounded labels?)", got)
	}
	if got := testutil.CollectAndCount(metrics.HTTPRequestDuration); got >= 10 {
		t.Fatalf("http_request_duration_seconds has %d series, want < 10 (unbounded labels?)", got)
	}
}
