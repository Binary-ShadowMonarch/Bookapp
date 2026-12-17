package handlers

import (
	"bookapp/internal/auth"
	"bookapp/internal/storage"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
)

const (
	maxProgressBookIDLen   = 255
	maxProgressLocationLen = 1024
	maxProgressBodyBytes   = 8 << 10
)

type progressResponse struct {
	Progress int    `json:"progress"`
	Location string `json:"location"`
}

type progressRequest struct {
	BookID   string `json:"bookId"`
	Progress int    `json:"progress"`
	Location string `json:"location"`
}

// ProgressHandler reads and saves per-user reading progress for a book.
func ProgressHandler(svc *auth.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			handleGetProgress(svc, w, r)
		case http.MethodPost:
			handleSaveProgress(svc, w, r)
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	}
}

// validProgressBookID checks that bookID is a plain object name and not a
// path or an unbounded string.
func validProgressBookID(svc *auth.Service, bookID string) bool {
	if len(bookID) == 0 || len(bookID) > maxProgressBookIDLen {
		return false
	}
	return svc.ValidateObjectName(bookID) == nil
}

// bookExists reports whether the user's library actually contains bookID.
// It writes the error response and returns false when it does not.
func bookExists(svc *auth.Service, w http.ResponseWriter, r *http.Request, userID int, bookID string) bool {
	if _, err := svc.GetFileInfo(r.Context(), userID, bookID); err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			http.Error(w, "book not found", http.StatusNotFound)
			return false
		}
		slog.Error("reading progress book lookup failed", "user_id", userID, "error", err)
		http.Error(w, "could not look up book", http.StatusInternalServerError)
		return false
	}
	return true
}

func handleGetProgress(svc *auth.Service, w http.ResponseWriter, r *http.Request) {
	id, ok := auth.IdentityFromContext(r.Context())
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	bookID := r.URL.Query().Get("bookId")
	if !validProgressBookID(svc, bookID) {
		http.Error(w, "invalid bookId", http.StatusBadRequest)
		return
	}
	if !bookExists(svc, w, r, id.UserID, bookID) {
		return
	}

	progress, location, err := svc.GetReadingProgress(r.Context(), id.UserID, bookID)
	if err != nil {
		if !errors.Is(err, auth.ErrProgressUnavailable) {
			slog.Error("failed to load reading progress", "user_id", id.UserID, "error", err)
		}
		http.Error(w, "could not load reading progress", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(progressResponse{Progress: progress, Location: location})
}

func handleSaveProgress(svc *auth.Service, w http.ResponseWriter, r *http.Request) {
	id, ok := auth.IdentityFromContext(r.Context())
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxProgressBodyBytes)
	var req progressRequest
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		http.Error(w, "invalid JSON body", http.StatusBadRequest)
		return
	}
	if !validProgressBookID(svc, req.BookID) {
		http.Error(w, "invalid bookId", http.StatusBadRequest)
		return
	}
	if req.Progress < 0 || req.Progress > 100 {
		http.Error(w, "progress must be between 0 and 100", http.StatusBadRequest)
		return
	}
	if len(req.Location) > maxProgressLocationLen {
		http.Error(w, "location is too long", http.StatusBadRequest)
		return
	}
	if !bookExists(svc, w, r, id.UserID, req.BookID) {
		return
	}

	if err := svc.SaveReadingProgress(r.Context(), id.UserID, req.BookID, req.Progress, req.Location); err != nil {
		if !errors.Is(err, auth.ErrProgressUnavailable) {
			slog.Error("failed to save reading progress", "user_id", id.UserID, "error", err)
		}
		http.Error(w, "could not save reading progress", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
