// internal/handlers/logout.go
package handlers

import (
	"bookapp/internal/auth"
	"log/slog"
	"net/http"
	"time"
)

// LogoutHandler handles user logout requests
// this clears the user's session and invalidates their tokens
func LogoutHandler(svc *auth.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// only allow POST requests for security
		if r.Method != http.MethodPost {
			slog.Debug("logout method not allowed", "method", r.Method)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		// try to get the refresh token from the cookie
		// if it exists, I'll revoke it in my database
		refreshCookie, err := r.Cookie("refresh_token")
		if err == nil {
			// revoke the refresh token so it can't be used again
			if err := svc.LogoutWithTokenRevocation(refreshCookie.Value); err != nil {
				slog.Warn("failed to revoke refresh token on logout", "error", err)
			}
		} else {
			slog.Debug("logout without refresh token", "error", err)
		}

		secure := secureCookie(r)

		// clear the access token cookie by setting it to expire in the past
		// this effectively deletes the cookie
		http.SetCookie(w, &http.Cookie{
			Name:     "access_token",
			Value:    "",
			Expires:  time.Now().UTC().Add(-1 * time.Hour),
			HttpOnly: true,
			Secure:   secure,
			SameSite: http.SameSiteStrictMode,
			Path:     "/",
		})

		// clear the refresh token cookie the same way
		http.SetCookie(w, &http.Cookie{
			Name:     "refresh_token",
			Value:    "",
			Expires:  time.Now().Add(-1 * time.Hour),
			HttpOnly: true,
			Secure:   secure,
			SameSite: http.SameSiteStrictMode,
			Path:     "/",
		})

		w.WriteHeader(http.StatusNoContent)
	}
}
