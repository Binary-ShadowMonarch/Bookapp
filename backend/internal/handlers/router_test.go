package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"bookapp/internal/auth"
	"bookapp/internal/models"
	"bookapp/internal/storage"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
)

// routerTestStore is the minimal UserStore needed by the protected handlers
// under test (profile lookup). Everything else should never be reached.
type routerTestStore struct {
	user *models.User
}

func (s *routerTestStore) Create(*models.User) error { return nil }

func (s *routerTestStore) FindByEmail(email string) (*models.User, error) {
	if s.user != nil && s.user.Email == email {
		return s.user, nil
	}
	return nil, errors.New("user not found")
}

func (s *routerTestStore) FindByID(id int) (*models.User, error) {
	if s.user != nil && s.user.ID == id {
		return s.user, nil
	}
	return nil, errors.New("user not found")
}

func (s *routerTestStore) Update(*models.User) error { return nil }

func (s *routerTestStore) SaveRefreshToken(string, int, time.Time) error { return nil }

func (s *routerTestStore) DeleteRefreshToken(string) error { return nil }

func (s *routerTestStore) RotateRefreshToken(string, string, time.Time) (int, error) {
	return 0, errors.New("not implemented")
}

func (s *routerTestStore) GetRefreshTokenState(string) (int, *time.Time, error) {
	return 0, nil, errors.New("not implemented")
}

func (s *routerTestStore) SaveVerification(string, string, string, time.Time) error { return nil }

func (s *routerTestStore) ConsumeVerificationAttempt(string, int) (string, string, error) {
	return "", "", errors.New("not implemented")
}

func (s *routerTestStore) DeleteVerification(string) error { return nil }

func (s *routerTestStore) DeleteAllRefreshTokensForUser(int) error { return nil }

// routerTestStorage is an empty file provider: the tests only need routing,
// not real objects.
type routerTestStorage struct{}

func (routerTestStorage) Put(context.Context, storage.Scope, string, io.Reader, int64, string) error {
	return errors.New("not implemented")
}

func (routerTestStorage) Get(context.Context, storage.Scope, string) (*storage.ObjectReader, error) {
	return nil, storage.ErrNotFound
}

func (routerTestStorage) List(context.Context, storage.Scope) ([]storage.ObjectInfo, error) {
	return nil, nil
}

func (routerTestStorage) Stat(context.Context, storage.Scope, string) (*storage.ObjectInfo, error) {
	return nil, storage.ErrNotFound
}

func (routerTestStorage) Delete(context.Context, storage.Scope, string) error {
	return storage.ErrNotFound
}

func (routerTestStorage) EnsureScope(context.Context, storage.Scope) error { return nil }

func newRouterTestServer(t *testing.T) (http.Handler, string) {
	t.Helper()
	// auth.ParseToken reads the secret from the environment.
	t.Setenv("JWT_SECRET", "router-test-secret-router-test-secret-32")

	user := &models.User{ID: 7, Email: "reader@example.com", Provider: "local"}
	googleCfg := &oauth2.Config{
		ClientID: "router-test-client",
		Endpoint: google.Endpoint,
		Scopes:   []string{"openid", "email", "profile"},
	}
	svc := auth.NewServiceWithDeps(&routerTestStore{user: user}, routerTestStorage{}, nil, googleCfg, "user-")
	token, err := auth.CreateToken(user.Email, user.ID, auth.TokenTypeAccess, time.Minute)
	if err != nil {
		t.Fatalf("CreateToken: %v", err)
	}
	return NewRouter(svc), token
}

// TestProtectedRoutesAreMounted pins the routing contract that regressed:
// /api/protected/<route> must reach the handlers, not fall through to a 404
// from the inner mux because the /protected prefix was never stripped.
func TestProtectedRoutesAreMounted(t *testing.T) {
	router, token := newRouterTestServer(t)

	tests := []struct {
		name       string
		method     string
		path       string
		auth       bool
		wantStatus int
		wantBody   string
	}{
		{
			name:       "profile without a token is unauthorized",
			method:     http.MethodGet,
			path:       "/api/protected/profile",
			wantStatus: http.StatusUnauthorized,
		},
		{
			name:       "library without a token is unauthorized",
			method:     http.MethodGet,
			path:       "/api/protected/library",
			wantStatus: http.StatusUnauthorized,
		},
		{
			name:       "profile reaches the profile handler",
			method:     http.MethodGet,
			path:       "/api/protected/profile",
			auth:       true,
			wantStatus: http.StatusOK,
			wantBody:   "reader@example.com",
		},
		{
			name:       "library reaches the library handler",
			method:     http.MethodGet,
			path:       "/api/protected/library",
			auth:       true,
			wantStatus: http.StatusOK,
		},
		{
			name:       "library subpaths reach the library handler",
			method:     http.MethodGet,
			path:       "/api/protected/library/",
			auth:       true,
			wantStatus: http.StatusOK,
		},
		{
			name:       "upload reaches the upload handler",
			method:     http.MethodPost,
			path:       "/api/protected/upload",
			auth:       true,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "files reaches the file handler",
			method:     http.MethodGet,
			path:       "/api/protected/files/other-bucket/book.epub",
			auth:       true,
			wantStatus: http.StatusForbidden,
			wantBody:   "access denied",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(tt.method, tt.path, nil)
			if tt.auth {
				req.AddCookie(&http.Cookie{Name: "access_token", Value: token})
			}
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)

			if rec.Code != tt.wantStatus {
				t.Fatalf("%s %s: status = %d, want %d (body %q)",
					tt.method, tt.path, rec.Code, tt.wantStatus, rec.Body.String())
			}
			if rec.Code == http.StatusNotFound {
				t.Fatalf("%s %s: route not mounted (404 from mux)", tt.method, tt.path)
			}
			if tt.wantBody != "" && !strings.Contains(rec.Body.String(), tt.wantBody) {
				t.Fatalf("%s %s: body = %q, want it to contain %q",
					tt.method, tt.path, rec.Body.String(), tt.wantBody)
			}
		})
	}
}

// TestRouteContract pins the API paths called by the frontend.
//
// Update this table when frontend/src changes: generate the list with
//
//	grep -rn "/api/" frontend/src --include='*.svelte' --include='*.ts'
//
// All requests are unauthenticated GETs: protected routes must answer 401 and
// POST-only routes 405; public routes keep their expected status. A 404 means
// a frontend fetch points at a route the backend does not mount (the #46 class
// of bug). /api/signup/resend is intentionally absent: the verify page's
// resend action calls it but the backend route does not exist yet (out of
// scope, documented in PLAN.md).
func TestRouteContract(t *testing.T) {
	router, _ := newRouterTestServer(t)

	tests := []struct {
		name     string
		path     string
		wantCode int
	}{
		{name: "library", path: "/api/protected/library", wantCode: http.StatusUnauthorized},
		{name: "library progress", path: "/api/protected/library/progress", wantCode: http.StatusUnauthorized},
		{name: "library progress query", path: "/api/protected/library/progress?bookId=book-1", wantCode: http.StatusUnauthorized},
		{name: "upload", path: "/api/protected/upload", wantCode: http.StatusUnauthorized},
		{name: "file download", path: "/api/protected/files/user-1/book.epub", wantCode: http.StatusUnauthorized},
		{name: "profile", path: "/api/protected/profile", wantCode: http.StatusUnauthorized},
		{name: "refresh", path: "/api/refresh", wantCode: http.StatusMethodNotAllowed},
		{name: "logout", path: "/api/logout", wantCode: http.StatusMethodNotAllowed},
		{name: "login", path: "/api/login", wantCode: http.StatusMethodNotAllowed},
		{name: "register request", path: "/api/register/request", wantCode: http.StatusMethodNotAllowed},
		{name: "register verify", path: "/api/register/verify", wantCode: http.StatusMethodNotAllowed},
		{name: "google login", path: "/api/auth/google/login", wantCode: http.StatusTemporaryRedirect},
		{name: "google callback", path: "/api/auth/google/callback", wantCode: http.StatusBadRequest},
		{name: "healthz", path: "/api/healthz", wantCode: http.StatusOK},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tt.path, nil)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)

			if rec.Code == http.StatusNotFound {
				t.Fatalf("GET %s: 404 means the route is not mounted", tt.path)
			}
			if rec.Code != tt.wantCode {
				t.Fatalf("GET %s: status = %d, want %d (body %q)",
					tt.path, rec.Code, tt.wantCode, rec.Body.String())
			}
		})
	}
}

// TestProfileResponseShape keeps the JSON the frontend guards rely on stable.
func TestProfileResponseShape(t *testing.T) {
	router, token := newRouterTestServer(t)

	req := httptest.NewRequest(http.MethodGet, "/api/protected/profile", nil)
	req.AddCookie(&http.Cookie{Name: "access_token", Value: token})
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %q", rec.Code, rec.Body.String())
	}

	var profile struct {
		ID       int    `json:"id"`
		Email    string `json:"email"`
		Provider string `json:"provider"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &profile); err != nil {
		t.Fatalf("decode profile: %v", err)
	}
	if profile.ID != 7 || profile.Email != "reader@example.com" {
		t.Fatalf("unexpected profile: %+v", profile)
	}
}
