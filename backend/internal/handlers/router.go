// internal/handlers/router.go
package handlers

import (
	"bookapp/internal/auth"
	"bookapp/internal/middleware"
	"net/http"
	"time"
)

// NewRouter creates the main HTTP router for this book app
// this is where I wire up all the endpoints and middleware
// think of it as the traffic controller for all incoming requests
func NewRouter(svc *auth.Service) http.Handler {
	mux := http.NewServeMux()

	// all my API routes go under /api prefix to keep things organized
	// like having separate folders for different types of stuff
	api := http.NewServeMux()

	// these are the public routes anyone can access (no login needed)
	// registration and login stuff basically
	api.Handle("/healthz", middleware.CORS(HealthHandler()))
	api.Handle("/register/request", middleware.CORS(RequestVerifyHandler(svc)))
	api.Handle("/register/verify", middleware.CORS(VerifyHandler(svc)))
	api.Handle("/login", middleware.CORS(LoginHandler(svc)))
	api.Handle("/refresh", middleware.CORS(RefreshHandler(svc)))
	api.Handle("/logout", middleware.CORS(LogoutHandler(svc)))
	api.Handle("/auth/google/login", middleware.CORS(GoogleLoginHandler(svc)))
	api.Handle("/auth/google/callback", middleware.CORS(GoogleCallbackHandler(svc)))

	// these routes need authentication - user must be logged in
	// I'll wrap them with JWT middleware to check if they have valid tokens
	protectedMux := http.NewServeMux()

	// Default deadlines for most protected routes: 15s read, 30s write
	defaultDeadlines := func(h http.Handler) http.Handler {
		return middleware.Deadlines(15*time.Second, 30*time.Second, h)
	}

	// Library and profile routes
	protectedMux.Handle("/library", defaultDeadlines(LibraryHandler(svc)))
	protectedMux.Handle("/library/", defaultDeadlines(LibraryHandler(svc)))
	protectedMux.Handle("/library/progress", defaultDeadlines(ProgressHandler(svc)))
	protectedMux.Handle("/profile", defaultDeadlines(ProfileHandler(svc)))

	// Upload route: longer deadlines for large files (10 min read, 11 min write)
	uploadDeadlines := middleware.Deadlines(10*time.Minute, 11*time.Minute, UploadHandler(svc))
	protectedMux.Handle("/upload", uploadDeadlines)

	// File serving (GET + DELETE): longer write deadline for slow downloads
	fileDeadlines := middleware.Deadlines(15*time.Second, 15*time.Minute, FilesHandler(svc))
	protectedMux.Handle("/files/", fileDeadlines)

	// Strip the /protected prefix once, here, so the inner mux matches
	// /library, /profile, /upload and /files/... (not /protected/library).
	api.Handle("/protected/",
		middleware.CORS(
			middleware.JWTMiddleware(svc,
				http.StripPrefix("/protected", protectedMux),
			),
		),
	)

	// finally, mount everything under /api prefix
	// so all my routes will be like /api/login, /api/protected/library, etc.
	mux.Handle("/api/", http.StripPrefix("/api", api))

	// Wrap the entire mux with metrics
	return middleware.Metrics(mux)
}
