package middleware

import (
	"net/http"

	"bookapp/internal/auth"
)

// JWTMiddleware ensures that a valid Bearer token is present.
// Parses the JWT once, stores Identity in request context, calls next.
// If invalid, returns 401.
func JWTMiddleware(svc *auth.Service, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, err := svc.Authorize(r)
		if err != nil {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		ctx := auth.WithIdentity(r.Context(), id)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}
