package handlers

import (
	"bookapp/internal/auth"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
)

// UploadHandler handles book uploads
// this is how users add new books to their library
func UploadHandler(svc *auth.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// Identity already validated by JWTMiddleware; read from context
		id, ok := auth.IdentityFromContext(r.Context())
		if !ok {
			slog.Warn("upload unauthorized: no identity in context")
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}

		slog.Debug("upload attempt", "user_id", id.UserID)

		// Limit the request body to max upload size + 1MB for multipart overhead.
		// This prevents a client from sending a huge body that fills disk/memory.
		maxBody := auth.MaxUploadBytes + (1 << 20) // +1 MB
		r.Body = http.MaxBytesReader(w, r.Body, maxBody)

		// Parse multipart form with 8 MB in-memory threshold (down from 20 MB).
		// Anything larger spills to temp files but is still capped by MaxBytesReader.
		if err := r.ParseMultipartForm(8 << 20); err != nil {
			var maxBytesErr *http.MaxBytesError
			if errors.As(err, &maxBytesErr) {
				slog.Warn("upload body too large", "user_id", id.UserID, "error", err)
				http.Error(w, "file too large", http.StatusRequestEntityTooLarge)
				return
			}
			slog.Warn("failed to parse upload form", "user_id", id.UserID, "error", err)
			http.Error(w, "could not parse form", http.StatusBadRequest)
			return
		}

		// get the actual file from the form
		file, header, err := r.FormFile("file")
		if err != nil {
			slog.Warn("upload missing file", "user_id", id.UserID, "error", err)
			http.Error(w, "file is required", http.StatusBadRequest)
			return
		}
		defer file.Close()

		// Double-check the declared Content-Length (multipart header) against the limit.
		if header.Size > auth.MaxUploadBytes {
			slog.Warn("upload file too large",
				"user_id", id.UserID, "size", header.Size, "max_bytes", auth.MaxUploadBytes)
			http.Error(w, "file too large", http.StatusRequestEntityTooLarge)
			return
		}

		slog.Debug("uploading file",
			"user_id", id.UserID, "filename", header.Filename, "size", header.Size)

		// upload the file to my storage
		// this saves the book file in the user's personal folder
		url, err := svc.UploadFile(r.Context(), id.UserID, file, header)
		if err != nil {
			slog.Error("upload failed", "user_id", id.UserID, "error", err)
			if errors.Is(err, auth.ErrQuotaExceeded) {
				http.Error(w, "storage quota exceeded", http.StatusRequestEntityTooLarge)
				return
			}
			http.Error(w, "upload failed: "+err.Error(), http.StatusInternalServerError)
			return
		}

		slog.Info("upload succeeded",
			"user_id", id.UserID, "filename", header.Filename, "size", header.Size)

		// send back the URL where the file was saved
		// the frontend might use this for something, I'm not sure yet
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(struct {
			URL string `json:"url"`
		}{URL: url})
	}
}
