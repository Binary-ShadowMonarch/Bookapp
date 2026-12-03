package middleware

import (
	"net/http"
	"time"
)

// Deadlines returns middleware that sets per-request read and write deadlines.
// The deadlines are absolute from the request start time.
// Write deadline must exceed read deadline for uploads.
func Deadlines(readTimeout, writeTimeout time.Duration, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rc := http.NewResponseController(w)
		if readTimeout > 0 {
			_ = rc.SetReadDeadline(time.Now().Add(readTimeout))
		}
		if writeTimeout > 0 {
			_ = rc.SetWriteDeadline(time.Now().Add(writeTimeout))
		}
		next.ServeHTTP(w, r)
	})
}
