//go:build integration

package handlers

import (
	"bytes"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"bookapp/internal/auth"
	"bookapp/internal/models"
	"bookapp/internal/storage"
	"bookapp/internal/store"
)

// TestIntegrationLoginRefresh tests the login -> refresh flow with real services.
func TestIntegrationLoginRefresh(t *testing.T) {
	if os.Getenv("DATABASE_URL") == "" {
		t.Skip("DATABASE_URL not set")
	}
	if os.Getenv("JWT_SECRET") == "" {
		t.Setenv("JWT_SECRET", "test-secret-test-secret-test-secret-test")
	}
	if os.Getenv("SEAWEEDFS_FILER_URL") == "" {
		t.Skip("SEAWEEDFS_FILER_URL not set")
	}

	pgStore, err := store.NewPostgresStore(os.Getenv("DATABASE_URL"))
	if err != nil {
		t.Fatalf("NewPostgresStore: %v", err)
	}

	st, err := storage.NewSeaweedFSFiler(storage.SeaweedFSConfig{
		FilerURL: os.Getenv("SEAWEEDFS_FILER_URL"),
		BasePath: getEnv("SEAWEEDFS_BASE_PATH", "/bookapp"),
	})
	if err != nil {
		t.Fatalf("storage: %v", err)
	}

	svc := auth.NewServiceWithDeps(pgStore, st, &fakeIntegrationEmailSender{}, nil, "user-")
	router := NewRouter(svc)

	// Create a test user via direct DB (since we need a verified user)
	hashed, err := auth.HashPassword("password")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	user := &models.User{
		Email:          fmt.Sprintf("integration-login-test-%d@example.com", time.Now().UnixNano()),
		HashedPassword: hashed,
		Provider:       "local",
	}
	if err := pgStore.Create(user); err != nil {
		t.Fatalf("Create user: %v", err)
	}

	// Login
	loginReq := httptest.NewRequest(http.MethodPost, "/api/login", bytes.NewBufferString("mail="+user.Email+"&password=password"))
	loginReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	loginRec := httptest.NewRecorder()
	router.ServeHTTP(loginRec, loginReq)

	if loginRec.Code != http.StatusNoContent {
		t.Fatalf("login status = %d, want 204; body: %s", loginRec.Code, loginRec.Body.String())
	}

	// Extract cookies
	cookies := loginRec.Result().Cookies()
	var accessCookie, refreshCookie *http.Cookie
	for _, c := range cookies {
		if c.Name == "access_token" {
			accessCookie = c
		}
		if c.Name == "refresh_token" {
			refreshCookie = c
		}
	}
	if accessCookie == nil || refreshCookie == nil {
		t.Fatal("missing auth cookies")
	}

	// Refresh
	refreshReq := httptest.NewRequest(http.MethodPost, "/api/refresh", nil)
	refreshReq.AddCookie(refreshCookie)
	refreshRec := httptest.NewRecorder()
	router.ServeHTTP(refreshRec, refreshReq)

	if refreshRec.Code != http.StatusNoContent {
		t.Fatalf("refresh status = %d, want 204; body: %s", refreshRec.Code, refreshRec.Body.String())
	}

	// Verify new cookies
	newCookies := refreshRec.Result().Cookies()
	foundNewAccess := false
	foundNewRefresh := false
	for _, c := range newCookies {
		if c.Name == "access_token" && c.Value != accessCookie.Value {
			foundNewAccess = true
		}
		if c.Name == "refresh_token" && c.Value != refreshCookie.Value {
			foundNewRefresh = true
		}
	}
	if !foundNewAccess || !foundNewRefresh {
		t.Error("refresh did not rotate tokens")
	}
}

// TestIntegrationUploadDownload tests upload -> list -> download flow.
func TestIntegrationUploadDownload(t *testing.T) {
	if os.Getenv("DATABASE_URL") == "" {
		t.Skip("DATABASE_URL not set")
	}
	if os.Getenv("JWT_SECRET") == "" {
		t.Setenv("JWT_SECRET", "test-secret-test-secret-test-secret-test")
	}
	if os.Getenv("SEAWEEDFS_FILER_URL") == "" {
		t.Skip("SEAWEEDFS_FILER_URL not set")
	}

	pgStore, err := store.NewPostgresStore(os.Getenv("DATABASE_URL"))
	if err != nil {
		t.Fatalf("NewPostgresStore: %v", err)
	}

	st, err := storage.NewSeaweedFSFiler(storage.SeaweedFSConfig{
		FilerURL: os.Getenv("SEAWEEDFS_FILER_URL"),
		BasePath: getEnv("SEAWEEDFS_BASE_PATH", "/bookapp"),
	})
	if err != nil {
		t.Fatalf("storage: %v", err)
	}

	svc := auth.NewServiceWithDeps(pgStore, st, &fakeIntegrationEmailSender{}, nil, "user-")
	router := NewRouter(svc)

	// Create test user
	hashed, err := auth.HashPassword("password")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	user := &models.User{
		Email:          fmt.Sprintf("integration-upload-test-%d@example.com", time.Now().UnixNano()),
		HashedPassword: hashed,
		Provider:       "local",
	}
	if err := pgStore.Create(user); err != nil {
		t.Fatalf("Create user: %v", err)
	}

	// Login
	loginReq := httptest.NewRequest(http.MethodPost, "/api/login", bytes.NewBufferString("mail="+user.Email+"&password=password"))
	loginReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	loginRec := httptest.NewRecorder()
	router.ServeHTTP(loginRec, loginReq)

	if loginRec.Code != http.StatusNoContent {
		t.Fatalf("login status = %d", loginRec.Code)
	}

	// Extract cookies
	cookies := loginRec.Result().Cookies()
	var accessCookie *http.Cookie
	for _, c := range cookies {
		if c.Name == "access_token" {
			accessCookie = c
		}
	}
	if accessCookie == nil {
		t.Fatal("missing access_token cookie")
	}

	// Upload a file
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	part, _ := writer.CreateFormFile("file", "test.pdf")
	pdf := make([]byte, 4096)
	copy(pdf, "%PDF-")
	part.Write(pdf)
	writer.Close()

	uploadReq := httptest.NewRequest(http.MethodPost, "/api/protected/upload", &buf)
	uploadReq.Header.Set("Content-Type", writer.FormDataContentType())
	uploadReq.AddCookie(accessCookie)
	uploadRec := httptest.NewRecorder()
	router.ServeHTTP(uploadRec, uploadReq)

	if uploadRec.Code != http.StatusOK {
		t.Fatalf("upload status = %d, body: %s", uploadRec.Code, uploadRec.Body.String())
	}

	var uploadResp struct{ URL string }
	if err := json.NewDecoder(uploadRec.Body).Decode(&uploadResp); err != nil {
		t.Fatalf("decode upload response: %v", err)
	}
	if uploadResp.URL == "" {
		t.Error("empty URL in upload response")
	}

	// List library
	libReq := httptest.NewRequest(http.MethodGet, "/api/protected/library", nil)
	libReq.AddCookie(accessCookie)
	libRec := httptest.NewRecorder()
	router.ServeHTTP(libRec, libReq)

	if libRec.Code != http.StatusOK {
		t.Fatalf("library status = %d", libRec.Code)
	}

	var libResp struct {
		Files []struct {
			ID       string `json:"id"`
			Name     string `json:"name"`
			URL      string `json:"url"`
			Size     int64  `json:"size"`
			MimeType string `json:"mimeType"`
		} `json:"files"`
		Total int `json:"total"`
	}
	if err := json.NewDecoder(libRec.Body).Decode(&libResp); err != nil {
		t.Fatalf("decode library: %v", err)
	}
	if len(libResp.Files) != 1 {
		t.Errorf("expected 1 file, got %d", len(libResp.Files))
	}

	// Download the file
	fileURL := libResp.Files[0].URL
	downloadReq := httptest.NewRequest(http.MethodGet, fileURL, nil)
	downloadReq.AddCookie(accessCookie)
	downloadRec := httptest.NewRecorder()
	router.ServeHTTP(downloadRec, downloadReq)

	if downloadRec.Code != http.StatusOK {
		t.Fatalf("download status = %d", downloadRec.Code)
	}

	// Verify security headers
	if downloadRec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Error("missing X-Content-Type-Options: nosniff")
	}
	if downloadRec.Header().Get("Content-Security-Policy") == "" {
		t.Error("missing Content-Security-Policy")
	}
}

func getEnv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

type fakeIntegrationEmailSender struct{}

func (fakeIntegrationEmailSender) SendVerificationCode(to, code string) error { return nil }
