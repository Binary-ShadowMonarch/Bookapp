// internal/handlers/library.go
package handlers

import (
	"bookapp/internal/auth"
	"bookapp/internal/books"
	"bookapp/internal/storage"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"strings"
)

// LibraryResponse is what I send back when someone asks for their library
// contains a list of files and the total count
type LibraryResponse struct {
	Files   []FileInfo `json:"files"`
	Total   int        `json:"total"`
	Limit   int        `json:"limit"`
	Offset  int        `json:"offset"`
	HasMore bool       `json:"has_more"`
}

// FileInfo represents a single book file in the library
// this is what gets shown in the frontend library view
type FileInfo struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	URL      string `json:"url"`
	Size     int64  `json:"size,omitempty"`
	MimeType string `json:"mimeType,omitempty"`
}

// LibraryHandler handles all library-related requests
// right now it only supports GET to list all books, but I might add more later
func LibraryHandler(svc *auth.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			handleGetLibrary(svc, w, r)
		default:
			slog.Debug("library method not allowed", "method", r.Method)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	}
}

// handleGetLibrary gets all the books for a logged-in user
// this is the main function that shows someone their personal library
func handleGetLibrary(svc *auth.Service, w http.ResponseWriter, r *http.Request) {
	// Identity already validated by JWTMiddleware; read from context
	id, ok := auth.IdentityFromContext(r.Context())
	if !ok {
		slog.Warn("library unauthorized: no identity in context")
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	// get all the file entries from storage
	objects, err := svc.ListFiles(r.Context(), id.UserID)
	if err != nil {
		slog.Error("failed to list files", "user_id", id.UserID, "error", err)
		http.Error(w, "could not list files: "+err.Error(), http.StatusInternalServerError)
		return
	}

	slog.Debug("listed library files", "user_id", id.UserID, "count", len(objects))

	// Sort by key ascending for stable ordering (important for pagination)
	// Note: storage.List caps at 10,000 entries; quota keeps users far below this.
	sort.Slice(objects, func(i, j int) bool {
		return objects[i].Key < objects[j].Key
	})

	// Pagination: limit (default 100, max 200) and offset
	const (
		defaultLimit = 100
		maxLimit     = 200
	)
	limit := defaultLimit
	if v := r.URL.Query().Get("limit"); v != "" {
		if parsed, err := strconv.Atoi(v); err == nil && parsed > 0 {
			limit = parsed
		}
	}
	if limit > maxLimit {
		limit = maxLimit
	}

	offset := 0
	if v := r.URL.Query().Get("offset"); v != "" {
		if parsed, err := strconv.Atoi(v); err == nil && parsed >= 0 {
			offset = parsed
		}
	}

	total := len(objects)
	hasMore := false
	end := offset + limit
	if end > total {
		end = total
	} else {
		hasMore = true
	}

	// Slice for pagination
	pageObjects := objects[offset:end]

	// convert the raw URLs into nice FileInfo objects
	// Use obj.Key as stable ID (doesn't change when other files are deleted)
	files := make([]FileInfo, len(pageObjects))
	for i, obj := range pageObjects {
		filename := obj.Key
		proxyURL := fmt.Sprintf("/api/protected/files/%s/%s", svc.UserBucketName(id.UserID), filename)
		files[i] = FileInfo{
			ID:       filename, // stable ID = object key
			Name:     filename,
			URL:      proxyURL,
			Size:     obj.Size,
			MimeType: obj.ContentType,
		}
	}

	// send back the library data as JSON
	response := LibraryResponse{
		Files:   files,
		Total:   total,
		Limit:   limit,
		Offset:  offset,
		HasMore: hasMore,
	}

	slog.Debug("sending library response",
		"user_id", id.UserID,
		"files", len(files),
		"total", total,
		"limit", limit,
		"offset", offset,
		"has_more", hasMore,
	)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(response)
}

// FileHandler handles individual file operations like delete and get details
// this is for when someone wants to do something with a specific book
func FileHandler(svc *auth.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodDelete:
			handleDeleteFile(svc, w, r)
		case http.MethodGet:
			handleGetFile(svc, w, r)
		default:
			slog.Debug("file method not allowed", "method", r.Method)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	}
}

// handleDeleteFile deletes a book from someone's library
// they need to be logged in and own the file to delete it
func handleDeleteFile(svc *auth.Service, w http.ResponseWriter, r *http.Request) {
	// get the file path from the URL
	bucket, objectName, err := parseBucketAndObject(r.URL.Path)
	if err != nil {
		slog.Debug("delete file invalid path", "error", err)
		http.Error(w, "invalid file path", http.StatusBadRequest)
		return
	}

	// Identity already validated by JWTMiddleware; read from context
	id, ok := auth.IdentityFromContext(r.Context())
	if !ok {
		slog.Warn("delete file unauthorized: no identity in context")
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	expectedBucket := svc.UserBucketName(id.UserID)
	if bucket != expectedBucket {
		slog.Warn("delete file bucket access denied", "user_id", id.UserID, "bucket", bucket)
		http.Error(w, "access denied", http.StatusForbidden)
		return
	}
	if err := svc.ValidateObjectName(objectName); err != nil {
		slog.Debug("delete file invalid object name", "error", err)
		http.Error(w, "invalid file path", http.StatusBadRequest)
		return
	}

	slog.Debug("deleting file", "user_id", id.UserID, "object", objectName)

	// actually delete the file from my storage
	if err := svc.DeleteFile(r.Context(), id.UserID, objectName); err != nil {
		slog.Error("delete file failed",
			"user_id", id.UserID, "object", objectName, "error", err)
		http.Error(w, "could not delete file: "+err.Error(), http.StatusInternalServerError)
		return
	}

	slog.Info("file deleted", "user_id", id.UserID, "object", objectName)
	w.WriteHeader(http.StatusNoContent)
}

// handleGetFile gets details about a specific book file
// this might be used to show file info before downloading or reading
func handleGetFile(svc *auth.Service, w http.ResponseWriter, r *http.Request) {
	// get the file path from the URL
	bucket, objectName, err := parseBucketAndObject(r.URL.Path)
	if err != nil {
		slog.Debug("get file invalid path", "error", err)
		http.Error(w, "invalid file path", http.StatusBadRequest)
		return
	}

	// Identity already validated by JWTMiddleware; read from context
	id, ok := auth.IdentityFromContext(r.Context())
	if !ok {
		slog.Warn("get file unauthorized: no identity in context")
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	expectedBucket := svc.UserBucketName(id.UserID)
	if bucket != expectedBucket {
		slog.Warn("get file bucket access denied", "user_id", id.UserID, "bucket", bucket)
		http.Error(w, "access denied", http.StatusForbidden)
		return
	}
	if err := svc.ValidateObjectName(objectName); err != nil {
		slog.Debug("get file invalid object name", "error", err)
		http.Error(w, "invalid file path", http.StatusBadRequest)
		return
	}

	slog.Debug("getting file info", "user_id", id.UserID, "object", objectName)

	// get the file details from my storage
	fileInfo, err := svc.GetFileInfo(r.Context(), id.UserID, objectName)
	if err != nil {
		slog.Debug("file not found",
			"user_id", id.UserID, "object", objectName, "error", err)
		http.Error(w, "file not found", http.StatusNotFound)
		return
	}

	slog.Debug("sending file info", "user_id", id.UserID, "object", objectName)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(fileInfo)
}

// ListFilesHandler is basically the same as the library handler
// I might remove this later since it's redundant
func ListFilesHandler(svc *auth.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			slog.Debug("list files method not allowed", "method", r.Method)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		handleGetLibrary(svc, w, r)
	}
}

// ProfileHandler handles user profile operations
// right now it supports GET (view profile) and PUT (update profile)
func ProfileHandler(svc *auth.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			handleGetProfile(svc, w, r)
		case http.MethodPut:
			handleUpdateProfile(svc, w, r)
		default:
			slog.Debug("profile method not allowed", "method", r.Method)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	}
}

// handleGetProfile returns the user's profile information
// I only send back safe data, not passwords or sensitive stuff
func handleGetProfile(svc *auth.Service, w http.ResponseWriter, r *http.Request) {
	// Identity already validated by JWTMiddleware; read from context
	id, ok := auth.IdentityFromContext(r.Context())
	if !ok {
		slog.Warn("profile unauthorized: no identity in context")
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	// look up the user in my database (still need provider for profile)
	user, err := svc.GetUserByEmail(id.Email)
	if err != nil {
		slog.Error("profile user lookup failed", "user_id", id.UserID, "error", err)
		http.Error(w, "user lookup failed", http.StatusInternalServerError)
		return
	}

	slog.Debug("sending profile", "user_id", user.ID)

	// only send back safe profile data, not sensitive stuff
	profile := map[string]interface{}{
		"id":       user.ID,
		"email":    user.Email,
		"provider": user.Provider,
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(profile)
}

// handleUpdateProfile would update user profile information
// I haven't implemented this yet, but I'll probably need it later
func handleUpdateProfile(svc *auth.Service, w http.ResponseWriter, r *http.Request) {
	slog.Debug("profile update requested (not implemented)")
	// TODO: Implement profile updates
	w.WriteHeader(http.StatusNotImplemented)
}

// FileProxyHandler serves the actual book files to users
// this is important because it checks permissions before serving files
// users can only access their own books, not other people's
func FileProxyHandler(svc *auth.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// only allow GET requests for file downloads
		if r.Method != http.MethodGet {
			slog.Debug("file proxy method not allowed", "method", r.Method)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		// Identity already validated by JWTMiddleware; read from context
		id, ok := auth.IdentityFromContext(r.Context())
		if !ok {
			slog.Warn("file proxy unauthorized: no identity in context")
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}

		// parse the file path from the URL
		// format is: /files/user-123/filename.epub
		path := strings.TrimPrefix(r.URL.Path, "/files/")
		parts := strings.SplitN(path, "/", 2)
		if len(parts) != 2 {
			slog.Debug("invalid file path", "path", path)
			http.Error(w, "invalid file path", http.StatusBadRequest)
			return
		}

		bucket := parts[0]
		objectName := parts[1]

		// make sure the user is trying to access their own files
		// this is a security check to prevent accessing other people's books
		expectedBucket := svc.UserBucketName(id.UserID)
		if bucket != expectedBucket {
			slog.Warn("file proxy bucket access denied", "user_id", id.UserID, "bucket", bucket)
			http.Error(w, "access denied", http.StatusForbidden)
			return
		}
		if err := svc.ValidateObjectName(objectName); err != nil {
			slog.Debug("invalid object name", "error", err)
			http.Error(w, "invalid file path", http.StatusBadRequest)
			return
		}

		slog.Debug("serving file", "user_id", id.UserID, "object", objectName)

		// get the file stream from my storage
		obj, err := svc.GetFileStream(r.Context(), id.UserID, objectName)
		if err != nil {
			if errors.Is(err, storage.ErrNotFound) {
				slog.Debug("file not found", "user_id", id.UserID, "object", objectName)
				http.Error(w, "file not found", http.StatusNotFound)
				return
			}
			slog.Error("file fetch failed",
				"user_id", id.UserID, "object", objectName, "error", err)
			http.Error(w, "could not read file", http.StatusInternalServerError)
			return
		}
		defer obj.Body.Close()

		// Derive content type from the extension (not stored metadata) so old
		// objects are also covered. ValidateExtension returns the canonical type.
		contentType, err := books.ValidateExtension(objectName)
		if err != nil {
			// Should not happen for allowed extensions, but fall back safely
			contentType = "application/octet-stream"
		}
		w.Header().Set("Content-Type", contentType)
		if obj.Size > 0 {
			w.Header().Set("Content-Length", strconv.FormatInt(obj.Size, 10))
		}
		w.Header().Set("Cache-Control", "private, max-age=3600")
		// Security headers: prevent MIME sniffing and sandbox the content
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")

		// stream the file content to the user
		slog.Debug("streaming file", "user_id", id.UserID, "object", objectName)
		io.Copy(w, obj.Body)
	}
}

// FilesHandler handles GET (download) and DELETE for /files/.
// Replaces the separate FileProxyHandler and FileHandler routes.
func FilesHandler(svc *auth.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			FileProxyHandler(svc)(w, r)
		case http.MethodDelete:
			DeleteFileHandler(svc)(w, r)
		default:
			w.Header().Set("Allow", "GET, DELETE")
			slog.Debug("files method not allowed", "method", r.Method)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	}
}

// DeleteFileHandler is the exported handler for DELETE /files/{bucket}/{object}
func DeleteFileHandler(svc *auth.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		handleDeleteFile(svc, w, r)
	}
}

func parseBucketAndObject(urlPath string) (string, string, error) {
	trimmed := strings.TrimPrefix(urlPath, "/files/")
	parts := strings.SplitN(trimmed, "/", 2)
	if len(parts) != 2 {
		return "", "", fmt.Errorf("invalid file path")
	}
	bucket := strings.TrimSpace(parts[0])
	objectName := strings.TrimSpace(parts[1])
	if bucket == "" || objectName == "" {
		return "", "", fmt.Errorf("invalid file path")
	}
	return bucket, objectName, nil
}
