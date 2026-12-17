package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"bookapp/internal/auth"
	"bookapp/internal/models"
	"bookapp/internal/storage"
)

type progressEntry struct {
	progress int
	location string
}

// progressTestStore is an in-memory ProgressStore layered on the minimal
// routerTestStore (which satisfies UserStore).
type progressTestStore struct {
	routerTestStore
	mu      sync.Mutex
	entries map[string]progressEntry
}

func progressEntryKey(userID int, bookID string) string {
	return fmt.Sprintf("%d:%s", userID, bookID)
}

func (s *progressTestStore) GetReadingProgress(_ context.Context, userID int, bookID string) (int, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.entries[progressEntryKey(userID, bookID)]
	if !ok {
		return 0, "", nil
	}
	return e.progress, e.location, nil
}

func (s *progressTestStore) SaveReadingProgress(_ context.Context, userID int, bookID string, progress int, location string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.entries[progressEntryKey(userID, bookID)] = progressEntry{progress: progress, location: location}
	return nil
}

func (s *progressTestStore) DeleteReadingProgress(_ context.Context, userID int, bookID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.entries, progressEntryKey(userID, bookID))
	return nil
}

func (s *progressTestStore) lookup(userID int, bookID string) (progressEntry, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.entries[progressEntryKey(userID, bookID)]
	return e, ok
}

func (s *progressTestStore) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.entries)
}

// progressTestStorage adds the Stat and Delete calls used by the progress
// and file-delete handlers.
type progressTestStorage struct {
	routerTestStorage
	mu      sync.Mutex
	objects map[string]bool
}

func progressObjectKey(scope storage.Scope, name string) string {
	return fmt.Sprintf("%s:%d:%s", scope.Namespace, scope.UserID, name)
}

func (s *progressTestStorage) Stat(_ context.Context, scope storage.Scope, name string) (*storage.ObjectInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.objects[progressObjectKey(scope, name)] {
		return nil, storage.ErrNotFound
	}
	return &storage.ObjectInfo{Key: name, Size: 10, ContentType: "application/epub+zip"}, nil
}

func (s *progressTestStorage) Delete(_ context.Context, scope storage.Scope, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.objects, progressObjectKey(scope, name))
	return nil
}

func newProgressTestEnv(t *testing.T) (*progressTestStore, http.Handler) {
	t.Helper()
	t.Setenv("JWT_SECRET", "progress-test-secret-progress-test-secret-32")

	user := &models.User{ID: 7, Email: "reader@example.com", Provider: "local"}
	st := &progressTestStore{
		routerTestStore: routerTestStore{user: user},
		entries:         map[string]progressEntry{},
	}
	fs := &progressTestStorage{objects: map[string]bool{
		progressObjectKey(storage.UserScope(7), "book.epub"):   true,
		progressObjectKey(storage.UserScope(7), "second.epub"): true,
		progressObjectKey(storage.UserScope(8), "book.epub"):   true,
	}}
	svc := auth.NewServiceWithDeps(st, fs, nil, nil, "user-")
	return st, NewRouter(svc)
}

func progressToken(t *testing.T, userID int, email string) string {
	t.Helper()
	token, err := auth.CreateToken(email, userID, auth.TokenTypeAccess, time.Minute)
	if err != nil {
		t.Fatalf("CreateToken: %v", err)
	}
	return token
}

func doProgressRequest(router http.Handler, method, path, token, body string) *httptest.ResponseRecorder {
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, reader)
	if token != "" {
		req.AddCookie(&http.Cookie{Name: "access_token", Value: token})
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func decodeProgressResponse(t *testing.T, rec *httptest.ResponseRecorder) progressResponse {
	t.Helper()
	var got progressResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode progress response %q: %v", rec.Body.String(), err)
	}
	return got
}

func TestProgressRequiresAuth(t *testing.T) {
	_, router := newProgressTestEnv(t)

	for _, tc := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/api/protected/library/progress?bookId=book.epub", ""},
		{http.MethodPost, "/api/protected/library/progress", `{"bookId":"book.epub","progress":10,"location":""}`},
	} {
		rec := doProgressRequest(router, tc.method, tc.path, "", tc.body)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s without token: status = %d, want 401", tc.method, tc.path, rec.Code)
		}
	}
}

func TestProgressSaveGetAndUserIsolation(t *testing.T) {
	st, router := newProgressTestEnv(t)
	token7 := progressToken(t, 7, "reader@example.com")
	token8 := progressToken(t, 8, "other@example.com")
	const getPath = "/api/protected/library/progress?bookId=book.epub"
	const postPath = "/api/protected/library/progress"

	// Nothing saved yet: zero values, not an error.
	rec := doProgressRequest(router, http.MethodGet, getPath, token7, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("initial GET status = %d, body %q", rec.Code, rec.Body.String())
	}
	if got := decodeProgressResponse(t, rec); got.Progress != 0 || got.Location != "" {
		t.Fatalf("initial GET = %+v, want zero values", got)
	}

	const location = "epubcfi(/6/14[chap01]!/4/2/2/1:0)"
	rec = doProgressRequest(router, http.MethodPost, postPath, token7,
		`{"bookId":"book.epub","progress":42,"location":"`+location+`"}`)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("POST status = %d, body %q", rec.Code, rec.Body.String())
	}

	rec = doProgressRequest(router, http.MethodGet, getPath, token7, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET after save status = %d, body %q", rec.Code, rec.Body.String())
	}
	if got := decodeProgressResponse(t, rec); got.Progress != 42 || got.Location != location {
		t.Fatalf("GET after save = %+v, want 42 / %q", got, location)
	}

	// Update overwrites the saved row.
	rec = doProgressRequest(router, http.MethodPost, postPath, token7,
		`{"bookId":"book.epub","progress":100,"location":"end"}`)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("update POST status = %d, body %q", rec.Code, rec.Body.String())
	}
	rec = doProgressRequest(router, http.MethodGet, getPath, token7, "")
	if got := decodeProgressResponse(t, rec); got.Progress != 100 || got.Location != "end" {
		t.Fatalf("GET after update = %+v, want 100 / end", got)
	}

	// Another user's progress for the same filename is separate.
	rec = doProgressRequest(router, http.MethodGet, getPath, token8, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("user 8 GET status = %d, body %q", rec.Code, rec.Body.String())
	}
	if got := decodeProgressResponse(t, rec); got.Progress != 0 || got.Location != "" {
		t.Fatalf("user 8 GET = %+v, want zero values", got)
	}
	rec = doProgressRequest(router, http.MethodPost, postPath, token8,
		`{"bookId":"book.epub","progress":90,"location":"eight"}`)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("user 8 POST status = %d, body %q", rec.Code, rec.Body.String())
	}
	rec = doProgressRequest(router, http.MethodGet, getPath, token7, "")
	if got := decodeProgressResponse(t, rec); got.Progress != 100 || got.Location != "end" {
		t.Fatalf("user 7 progress changed after user 8 save: %+v", got)
	}
	rec = doProgressRequest(router, http.MethodGet, getPath, token8, "")
	if got := decodeProgressResponse(t, rec); got.Progress != 90 || got.Location != "eight" {
		t.Fatalf("user 8 GET after save = %+v, want 90 / eight", got)
	}

	if st.count() != 2 {
		t.Fatalf("stored progress rows = %d, want 2", st.count())
	}
}

func TestProgressValidation(t *testing.T) {
	st, router := newProgressTestEnv(t)
	token := progressToken(t, 7, "reader@example.com")
	const postPath = "/api/protected/library/progress"
	tooLong := strings.Repeat("a", maxProgressLocationLen+1)

	cases := []struct {
		name       string
		method     string
		path       string
		body       string
		wantStatus int
	}{
		{"GET missing bookId", http.MethodGet, "/api/protected/library/progress", "", http.StatusBadRequest},
		{"GET traversal bookId", http.MethodGet, "/api/protected/library/progress?bookId=..%2Fsecret.epub", "", http.StatusBadRequest},
		{"GET unknown book", http.MethodGet, "/api/protected/library/progress?bookId=missing.epub", "", http.StatusNotFound},
		{"POST malformed JSON", http.MethodPost, postPath, "{", http.StatusBadRequest},
		{"POST unknown field", http.MethodPost, postPath, `{"bookId":"book.epub","progress":10,"location":"","extra":true}`, http.StatusBadRequest},
		{"POST missing bookId", http.MethodPost, postPath, `{"progress":10,"location":""}`, http.StatusBadRequest},
		{"POST traversal bookId", http.MethodPost, postPath, `{"bookId":"../secret.epub","progress":10,"location":""}`, http.StatusBadRequest},
		{"POST progress below range", http.MethodPost, postPath, `{"bookId":"book.epub","progress":-1,"location":""}`, http.StatusBadRequest},
		{"POST progress above range", http.MethodPost, postPath, `{"bookId":"book.epub","progress":101,"location":""}`, http.StatusBadRequest},
		{"POST location too long", http.MethodPost, postPath, fmt.Sprintf(`{"bookId":"book.epub","progress":10,"location":%q}`, tooLong), http.StatusBadRequest},
		{"POST unknown book", http.MethodPost, postPath, `{"bookId":"missing.epub","progress":10,"location":""}`, http.StatusNotFound},
		{"PUT method not allowed", http.MethodPut, postPath, "", http.StatusMethodNotAllowed},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := doProgressRequest(router, tc.method, tc.path, token, tc.body)
			if rec.Code != tc.wantStatus {
				t.Fatalf("%s %s: status = %d, want %d, body %q",
					tc.method, tc.path, rec.Code, tc.wantStatus, rec.Body.String())
			}
		})
	}

	if st.count() != 0 {
		t.Fatalf("invalid requests stored %d progress rows, want 0", st.count())
	}
}

func TestDeleteFileClearsProgress(t *testing.T) {
	st, router := newProgressTestEnv(t)
	token := progressToken(t, 7, "reader@example.com")

	rec := doProgressRequest(router, http.MethodPost, "/api/protected/library/progress", token,
		`{"bookId":"book.epub","progress":55,"location":"epubcfi(/6/2)"}`)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("POST status = %d, body %q", rec.Code, rec.Body.String())
	}

	rec = doProgressRequest(router, http.MethodDelete, "/api/protected/files/user-7/book.epub", token, "")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE book status = %d, body %q", rec.Code, rec.Body.String())
	}

	if _, ok := st.lookup(7, "book.epub"); ok {
		t.Fatal("reading progress row survived book deletion")
	}
	rec = doProgressRequest(router, http.MethodGet,
		"/api/protected/library/progress?bookId=book.epub", token, "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("GET progress after delete status = %d, want 404, body %q", rec.Code, rec.Body.String())
	}
}
