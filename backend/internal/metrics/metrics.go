package metrics

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

var (
	// HTTP request metrics
	HTTPRequestsTotal = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "http_requests_total",
			Help: "Total number of HTTP requests",
		},
		[]string{"method", "route", "status"},
	)

	HTTPRequestDuration = promauto.NewHistogramVec(
		prometheus.HistogramOpts{
			Name:    "http_request_duration_seconds",
			Help:    "HTTP request duration in seconds",
			Buckets: []float64{.005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10},
		},
		[]string{"route"},
	)

	HTTPInFlight = promauto.NewGauge(
		prometheus.GaugeOpts{
			Name: "http_in_flight",
			Help: "Number of in-flight HTTP requests",
		},
	)

	// Auth event metrics
	AuthEventsTotal = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "auth_events_total",
			Help: "Total number of auth events",
		},
		[]string{"event"},
	)

	// Upload rejection metrics
	UploadRejectedTotal = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "upload_rejected_total",
			Help: "Total number of rejected uploads",
		},
		[]string{"reason"},
	)

	// DB stats collector will be registered separately
)

// RecordAuthEvent records an auth event.
func RecordAuthEvent(event string) {
	AuthEventsTotal.WithLabelValues(event).Inc()
}

// RecordUploadRejected records an upload rejection.
func RecordUploadRejected(reason string) {
	UploadRejectedTotal.WithLabelValues(reason).Inc()
}
