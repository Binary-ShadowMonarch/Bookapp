package handlers

import (
	"bookapp/internal/auth"
	"bookapp/internal/store"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
)

// VerifyHandler handles email verification
// this is used when someone registers and needs to verify their email
func VerifyHandler(svc *auth.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// only allow POST requests for security
		if r.Method != http.MethodPost {
			slog.Debug("verify method not allowed", "method", r.Method)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		// get the email and verification code from the form
		email := r.FormValue("mail")
		code := r.FormValue("code")

		slog.Debug("verifying email code")

		// verify the code with my auth service
		if err := svc.VerifyCode(email, code); err != nil {
			slog.Warn("email verification failed", "error", err)
			if errors.Is(err, store.ErrTooManyAttempts) {
				http.Error(w, "too many attempts, request a new code", http.StatusTooManyRequests)
				return
			}
			http.Error(w, "invalid code", http.StatusUnauthorized)
			return
		}

		slog.Info("email verified")
		fmt.Fprintln(w, "verified")
	}
}
