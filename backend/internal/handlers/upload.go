package handlers

import (
	"bookapp/internal/auth"
	"encoding/json"
	"errors"
	"log"
	"net/http"
)

// UploadHandler handles book uploads
// this is how users add new books to their library
func UploadHandler(svc *auth.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		log.Println("DEBUG: Upload request received")

		// make sure the user is logged in before they can upload
		email, err := svc.Authorize(r)
		if err != nil {
			log.Printf("DEBUG: Upload unauthorized: %v", err)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}

		// get the user info from my database
		u, err := svc.GetUserByEmail(email)
		if err != nil {
			log.Printf("DEBUG: User lookup failed for upload: %v", err)
			http.Error(w, "user lookup failed", http.StatusInternalServerError)
			return
		}

		log.Printf("DEBUG: User %d attempting to upload file", u.ID)

		// Limit the request body to max upload size + 1MB for multipart overhead.
		// This prevents a client from sending a huge body that fills disk/memory.
		maxBody := auth.MaxUploadBytes + (1 << 20) // +1 MB
		r.Body = http.MaxBytesReader(w, r.Body, maxBody)

		// Parse multipart form with 8 MB in-memory threshold (down from 20 MB).
		// Anything larger spills to temp files but is still capped by MaxBytesReader.
		if err := r.ParseMultipartForm(8 << 20); err != nil {
			var maxBytesErr *http.MaxBytesError
			if errors.As(err, &maxBytesErr) {
				log.Printf("DEBUG: Upload body too large: %v", err)
				http.Error(w, "file too large", http.StatusRequestEntityTooLarge)
				return
			}
			log.Printf("DEBUG: Failed to parse upload form: %v", err)
			http.Error(w, "could not parse form", http.StatusBadRequest)
			return
		}

		// get the actual file from the form
		file, header, err := r.FormFile("file")
		if err != nil {
			log.Printf("DEBUG: No file found in upload request: %v", err)
			http.Error(w, "file is required", http.StatusBadRequest)
			return
		}
		defer file.Close()

		// Double-check the declared Content-Length (multipart header) against the limit.
		if header.Size > auth.MaxUploadBytes {
			log.Printf("DEBUG: File too large: %d bytes (max %d) for user %d", header.Size, auth.MaxUploadBytes, u.ID)
			http.Error(w, "file too large", http.StatusRequestEntityTooLarge)
			return
		}

		log.Printf("DEBUG: Uploading file %s (%d bytes) for user %d", header.Filename, header.Size, u.ID)

		// upload the file to my storage
		// this saves the book file in the user's personal folder
		url, err := svc.UploadFile(r.Context(), u.ID, file, header)
		if err != nil {
			log.Printf("DEBUG: Upload failed for user %d: %v", u.ID, err)
			if errors.Is(err, auth.ErrQuotaExceeded) {
				http.Error(w, "storage quota exceeded", http.StatusRequestEntityTooLarge)
				return
			}
			http.Error(w, "upload failed: "+err.Error(), http.StatusInternalServerError)
			return
		}

		log.Printf("DEBUG: Successfully uploaded %s for user %d", header.Filename, u.ID)

		// send back the URL where the file was saved
		// the frontend might use this for something, I'm not sure yet
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(struct {
			URL string `json:"url"`
		}{URL: url})
	}
}
