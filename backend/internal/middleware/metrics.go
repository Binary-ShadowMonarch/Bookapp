package middleware

import (
	"net/http"
	"time"

	"bookapp/internal/metrics"
)

// Metrics returns middleware that records Prometheus metrics for each request.
func Metrics(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()

		// Increment in-flight gauge
		metrics.HTTPInFlight.Inc()
		defer metrics.HTTPInFlight.Dec()

		// Wrap ResponseWriter to capture status
		rw := &responseWriter{ResponseWriter: w, status: 200}

		next.ServeHTTP(rw, r)

		duration := time.Since(start)
		route := routePattern(r)

		metrics.HTTPRequestsTotal.WithLabelValues(metricMethod(r.Method), route, httpStatusText(rw.status)).Inc()
		metrics.HTTPRequestDuration.WithLabelValues(route).Observe(duration.Seconds())
	})
}

// httpStatusText returns the status text for a status code.
func httpStatusText(code int) string {
	switch code {
	case 200:
		return "200"
	case 201:
		return "201"
	case 204:
		return "204"
	case 400:
		return "400"
	case 401:
		return "401"
	case 403:
		return "403"
	case 404:
		return "404"
	case 405:
		return "405"
	case 413:
		return "413"
	case 415:
		return "415"
	case 429:
		return "429"
	case 500:
		return "500"
	default:
		return "unknown"
	}
}
