package handlers

import (
	"bookapp/internal/auth"
	"bookapp/internal/store"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
)

// RequestVerifyHandler handles email verification requests
// this sends a verification code to someone's email when they register
func RequestVerifyHandler(svc *auth.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// only allow POST requests for security
		if r.Method != http.MethodPost {
			slog.Debug("request verify method not allowed", "method", r.Method)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		// get the email and password from the form
		email := r.FormValue("mail")
		password := r.FormValue("password")

		slog.Debug("requesting verification email")

		// send the verification email through my auth service
		if err := svc.RequestVerification(email, password); err != nil {
			slog.Warn("verification request failed", "error", err)
			if errors.Is(err, store.ErrVerificationTooSoon) {
				w.Header().Set("Retry-After", "60")
				http.Error(w, "please wait before requesting another code", http.StatusTooManyRequests)
				return
			}
			http.Error(w, err.Error(), 400)
			return
		}

		slog.Info("verification email sent")
		fmt.Fprintln(w, "OK")
	}
}
