package auth

import (
	"bookapp/internal/books"
	"bookapp/internal/email"
	"bookapp/internal/models"
	"bookapp/internal/storage"
	"bookapp/internal/store"

	"context"
	"crypto/rand"
	"crypto/subtle"
	"errors" // for ErrInvalidCredentials,ErrUnauthorized, errors.New
	"fmt"
	"log/slog"
	"math/big"
	"net/http"
	"os"
	"strconv"
	"strings" // for strings.SplitN
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
	"google.golang.org/api/idtoken"

	"io"
	"mime/multipart"
	"path/filepath"
)

// Upload config (read once at startup; env overrides).
// MAX_UPLOAD_MB: max single file size in MB (default 100).
// USER_QUOTA_MB: per-user total storage in MB (default 1024).
// USER_MAX_FILES: per-user file count limit (default 200).
var (
	MaxUploadBytes   int64 = 100 * 1024 * 1024  // 100 MB
	UserQuotaBytes   int64 = 1024 * 1024 * 1024 // 1 GB
	UserMaxFiles     int   = 200
	uploadConfigOnce sync.Once
)

func initUploadConfig() {
	uploadConfigOnce.Do(func() {
		if v := os.Getenv("MAX_UPLOAD_MB"); v != "" {
			if mb, err := strconv.ParseInt(v, 10, 64); err == nil && mb > 0 {
				MaxUploadBytes = mb * 1024 * 1024
			}
		}
		if v := os.Getenv("USER_QUOTA_MB"); v != "" {
			if mb, err := strconv.ParseInt(v, 10, 64); err == nil && mb > 0 {
				UserQuotaBytes = mb * 1024 * 1024
			}
		}
		if v := os.Getenv("USER_MAX_FILES"); v != "" {
			if n, err := strconv.Atoi(v); err == nil && n > 0 {
				UserMaxFiles = n
			}
		}
	})
}

// ErrQuotaExceeded is returned when a user exceeds their storage quota.
var ErrQuotaExceeded = errors.New("storage quota exceeded")

// these are the error messages functions return when something goes wrong
// I use these to tell the frontend what happened
var ErrInvalidCredentials = errors.New("invalid credentials")
var ErrUnauthorized = errors.New("unauthorized")
var ErrEmailExistsLocal = errors.New("an account with this email already exists, please log in with your password")
var ErrUserNotFound = errors.New("user not found")

// ErrProgressUnavailable is returned when the configured store does not
// implement ProgressStore (for example, minimal test stores).
var ErrProgressUnavailable = errors.New("reading progress store is not available")

// Identity represents the authenticated user's identity from the JWT.
// Populated by JWTMiddleware once per request; handlers read from context.
type Identity struct {
	UserID int
	Email  string
}

// identityKey is the context key for storing/retrieving Identity.
type identityKey struct{}

// IdentityFromContext retrieves the Identity stored by JWTMiddleware.
// Returns zero Identity and false if not present.
func IdentityFromContext(ctx context.Context) (Identity, bool) {
	id, ok := ctx.Value(identityKey{}).(Identity)
	return id, ok
}

// WithIdentity stores Identity in the context.
func WithIdentity(ctx context.Context, id Identity) context.Context {
	return context.WithValue(ctx, identityKey{}, id)
}

// UserStore defines all the database operations I need
// this is an interface so I can easily swap out different databases later
type UserStore interface {
	Create(*models.User) error
	FindByEmail(string) (*models.User, error)
	FindByID(int) (*models.User, error)
	Update(*models.User) error

	//  for refresh tokens
	SaveRefreshToken(tokenHash string, userID int, expiresAt time.Time) error
	DeleteRefreshToken(tokenHash string) error
	RotateRefreshToken(oldHash, newHash string, newExpiresAt time.Time) (userID int, err error)
	GetRefreshTokenState(tokenHash string) (userID int, usedAt *time.Time, err error)
	// email verification management
	SaveVerification(email, hashedPw, code string, expiresAt time.Time) error
	ConsumeVerificationAttempt(email string, max int) (hashedPw, code string, err error)
	DeleteVerification(email string) error
	DeleteAllRefreshTokensForUser(userID int) error
}

// ProgressStore persists per-user reading progress. It is separate from
// UserStore so auth-only test stores do not need to implement it.
type ProgressStore interface {
	GetReadingProgress(ctx context.Context, userID int, bookID string) (progress int, location string, err error)
	SaveReadingProgress(ctx context.Context, userID int, bookID string, progress int, location string) error
	DeleteReadingProgress(ctx context.Context, userID int, bookID string) error
}

// Service contains all my authentication and file storage logic
// this is the main service that handles login, registration, file uploads, and any other features Implement later
// NOTE: check out for new file for helper functions this file is getting larger
type Service struct {
	store             UserStore
	storage           storage.Provider
	emailSender       email.Sender
	bucketPref        string
	googleOAuthConfig *oauth2.Config
	uploadMu          *sync.Map // per-user mutex for quota check-and-put
}

// NewService creates a new auth service with all the necessary connections
// this sets up storage for file handling and Google OAuth for login
func NewService(us UserStore) *Service {
	filerURL := requiredEnv("SEAWEEDFS_FILER_URL")
	storageProvider, err := storage.NewSeaweedFSFiler(storage.SeaweedFSConfig{
		FilerURL: filerURL,
		BasePath: getEnv("SEAWEEDFS_BASE_PATH", "/bookapp"),
	})
	if err != nil {
		slog.Error("failed to initialize SeaweedFS filer client", "error", err)
		os.Exit(1)
	}
	slog.Debug("connected to SeaweedFS filer", "url", filerURL)

	emailSender, err := email.NewResendSender(
		requiredEnv("RESEND_API_KEY"),
		requiredEnv("RESEND_EMAIL"),
	)
	if err != nil {
		slog.Error("failed to initialize Resend email sender", "error", err)
		os.Exit(1)
	}

	// set up Google OAuth configuration
	// this is what allows users to login with their Google account
	googleOAuthConfig := &oauth2.Config{
		ClientID:     os.Getenv("GOOGLE_CLIENT_ID"),
		ClientSecret: os.Getenv("GOOGLE_CLIENT_SECRET"),
		// This is the URL Google will redirect to after the user signs in.
		// It must be one of the "Authorized redirect URIs" in your Google Cloud Console.
		RedirectURL: os.Getenv("GOOGLE_REDIRECT_URL"), // e.g., "http://localhost:8080/auth/google/callback"
		Scopes: []string{
			"https://www.googleapis.com/auth/userinfo.email",
			"https://www.googleapis.com/auth/userinfo.profile",
		},
		Endpoint: google.Endpoint,
	}

	initUploadConfig()
	return &Service{
		store:             us,
		storage:           storageProvider,
		emailSender:       emailSender,
		bucketPref:        "user-",           // prefix for user namespaces
		googleOAuthConfig: googleOAuthConfig, // store it in the service
		uploadMu:          &sync.Map{},
	}
}

// NewServiceWithDeps creates a Service with injected dependencies.
// This is used by tests to avoid env-var requirements and to inject fakes.
// NewService calls this internally with real dependencies.
func NewServiceWithDeps(
	us UserStore,
	st storage.Provider,
	es email.Sender,
	googleOAuthConfig *oauth2.Config,
	bucketPref string,
) *Service {
	initUploadConfig()
	return &Service{
		store:             us,
		storage:           st,
		emailSender:       es,
		bucketPref:        bucketPref,
		googleOAuthConfig: googleOAuthConfig,
		uploadMu:          &sync.Map{}, // per-user mutex for quota checks
	}
}

// maxVerifyAttempts is how many guesses a single verification code allows
// before the user has to request a fresh one.
const maxVerifyAttempts = 5

// newVerificationCode returns a 6-digit code from the operating system's
// cryptographically secure random source. math/rand must not be used here.
func newVerificationCode() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}

// RequestVerification handles the first step of user registration
// this saves(mail and code) and sends a verification email with a code to confirm the user's email address
func (s *Service) RequestVerification(email, password string) error {
	// validate the input - email can't be empty, password must be 8-72 bytes
	// 72 bytes is the bcrypt limit; longer passwords are truncated by bcrypt
	if email == "" || len(password) < 8 {
		slog.Debug("invalid verification request", "password_length", len(password))
		return errors.New("invalid credentials")
	}
	if len([]byte(password)) > 72 {
		slog.Debug("verification password too long", "password_bytes", len([]byte(password)))
		return errors.New("password must be at most 72 bytes")
	}

	// check if a user with this email already exists
	u, err := s.store.FindByEmail(email)
	if err != nil {
		// if the error is "user not found", that's good - it means this is a new registration
		if err == store.ErrUserNotFound {
			slog.Debug("new user verification requested")
			// user NOT found - continue with verification process (this is for new registrations)
		} else {
			// some other database error occurred
			slog.Error("database error during verification request", "error", err)
			return err
		}
	} else {
		slog.Debug("verification requested for existing user", "provider", u.Provider)
		if u.Provider == "local" {

			return fmt.Errorf("ACCOUNT ASSOCIATED WITH THIS EMAIL EXISTS SIGN IN USING PASSWORD")
		}
		return fmt.Errorf("ACCOUNT ASSOCIATED WITH THIS EMAIL EXISTS SIGN IN USING %s", strings.ToUpper(u.Provider))
		// user EXISTS - return error to prevent duplicate registrations
	}

	// hash the password before storing it
	hashed, err := HashPassword(password)
	if err != nil {
		slog.Error("failed to hash password", "error", err)
		return err
	}

	// generate a random 6-digit verification code
	code, err := newVerificationCode()
	if err != nil {
		slog.Error("failed to generate verification code", "error", err)
		return err
	}
	expires := time.Now().UTC().Add(5 * time.Minute) // code expires in 5 minutes

	slog.Debug("verification code generated", "expires_at", expires)

	// save the verification data to the database
	if err := s.store.SaveVerification(email, hashed, code, expires); err != nil {
		slog.Error("failed to save verification", "error", err)
		return err
	}

	// send the verification email to the user
	slog.Debug("sending verification email")
	return s.sendVerificationEmail(email, code)
}

// Refresh exchanges an old refresh token for new access and refresh tokens
// this is called token rotation and it's more secure than just extending tokens
func (s *Service) Refresh(oldRefreshToken string) (newAccessToken, newRefreshToken string, err error) {
	// first, verify the JWT signature, expiry and token type
	claims, err := ParseToken(oldRefreshToken, TokenTypeRefresh)
	if err != nil {
		slog.Debug("failed to parse refresh token", "error", err)
		return "", "", ErrUnauthorized
	}

	// create the replacement pair before touching the database
	// use UserID from the parsed claims (avoids DB lookup)
	newAccessToken, err = CreateToken(claims.Email, claims.UserID, TokenTypeAccess, AccessTTL)
	if err != nil {
		slog.Error("failed to create access token", "user_id", claims.UserID, "error", err)
		return "", "", err
	}

	newRefreshToken, err = CreateToken(claims.Email, claims.UserID, TokenTypeRefresh, RefreshTTL)
	if err != nil {
		slog.Error("failed to create refresh token", "user_id", claims.UserID, "error", err)
		return "", "", err
	}

	// atomically mark the old token used and store the new one.
	// only the hash of each token is ever written to the database.
	// also verify that the UserID from claims matches the one from rotation
	uid, err := s.store.RotateRefreshToken(
		hashToken(oldRefreshToken),
		hashToken(newRefreshToken),
		time.Now().UTC().Add(RefreshTTL),
	)
	if err != nil {
		if errors.Is(err, store.ErrRefreshTokenInvalid) {
			s.checkRefreshTokenReuse(hashToken(oldRefreshToken))
			return "", "", ErrUnauthorized
		}
		slog.Error("failed to rotate refresh token", "user_id", claims.UserID, "error", err)
		return "", "", err
	}

	// Verify UserID matches (defense in depth: token shouldn't be usable for another user)
	if uid != claims.UserID {
		slog.Warn("refresh token user mismatch",
			"token_user_id", claims.UserID, "db_user_id", uid)
		return "", "", ErrUnauthorized
	}

	slog.Debug("refresh token rotated", "user_id", uid)
	return newAccessToken, newRefreshToken, nil
}

// checkRefreshTokenReuse revokes every session of a user whose used refresh
// token was replayed outside the small two-tab grace window.
func (s *Service) checkRefreshTokenReuse(tokenHash string) {
	userID, usedAt, err := s.store.GetRefreshTokenState(tokenHash)
	if err != nil {
		return
	}
	if usedAt == nil || time.Since(*usedAt) <= reuseGrace {
		return
	}

	if err := s.store.DeleteAllRefreshTokensForUser(userID); err != nil {
		slog.Error("failed to revoke refresh tokens", "user_id", userID, "error", err)
		return
	}
	slog.Warn("refresh_token_reuse", "user_id", userID)
}

// Logout is now a no‑op: JWTs live client‑side until expiry.
func (s *Service) Logout(mail string) error {
	return nil
}

// Authorize parses and verifies the Bearer token or access_token cookie.
// Returns the Identity (UserID + Email) from the JWT claims.
// This is used by middleware to check if a user is logged in.
func (s *Service) Authorize(r *http.Request) (Identity, error) {
	slog.Debug("authorizing request", "method", r.Method, "path", r.URL.Path)
	var token string

	// first, try to get the token from the Authorization header
	authHeader := r.Header.Get("Authorization")
	parts := strings.SplitN(authHeader, " ", 2)
	if len(parts) == 2 && parts[0] == "Bearer" {
		token = parts[1]
		slog.Debug("access token in authorization header")
	} else {
		// if no Authorization header, try to get the token from a cookie
		cookie, err := r.Cookie("access_token")
		if err != nil {
			slog.Debug("no access token in header or cookie")
			return Identity{}, ErrUnauthorized
		}
		token = cookie.Value
		slog.Debug("access token in cookie")
	}

	// parse and validate the token
	claims, err := ParseToken(token, TokenTypeAccess)
	if err != nil {
		slog.Debug("token parsing failed", "error", err)
		return Identity{}, ErrUnauthorized
	}

	slog.Debug("authorized request", "user_id", claims.UserID)
	return Identity{UserID: claims.UserID, Email: claims.Email}, nil
}

func (s *Service) sendVerificationEmail(to, code string) error {
	return s.emailSender.SendVerificationCode(to, code)
}

// UploadFile uploads a book file to the user's personal storage bucket
// this is how users add new books to their library
func (s *Service) UploadFile(ctx context.Context, userID int, file multipart.File, header *multipart.FileHeader) (string, error) {
	slog.Debug("uploading file", "user_id", userID, "filename", header.Filename)

	// 1. Reject files larger than the configured max (defense in depth;
	// the handler also checks, but this protects direct callers).
	if header.Size > MaxUploadBytes {
		slog.Warn("upload file too large",
			"user_id", userID, "size", header.Size, "max_bytes", MaxUploadBytes)
		return "", ErrQuotaExceeded
	}

	// 2. Validate file extension and derive canonical content type.
	contentType, err := books.ValidateExtension(header.Filename)
	if err != nil {
		slog.Warn("invalid upload extension", "user_id", userID, "error", err)
		return "", err
	}

	// 3. Validate actual file content matches the extension.
	if err := books.ValidateBookContent(file, header, contentType); err != nil {
		slog.Warn("upload content validation failed", "user_id", userID, "error", err)
		return "", err
	}

	bucket := s.UserBucketName(userID)
	scope := storage.UserScope(userID)
	if err := s.storage.EnsureScope(ctx, scope); err != nil {
		slog.Error("failed to ensure user scope", "user_id", userID, "error", err)
		return "", err
	}

	// create a unique filename to avoid conflicts
	// I use userID + timestamp + original extension
	objectName := fmt.Sprintf("%d_%d%s",
		userID,
		time.Now().UTC().UnixNano(),
		filepath.Ext(header.Filename),
	)
	if err := storage.ValidateObjectName(objectName); err != nil {
		slog.Error("invalid upload object name", "user_id", userID, "error", err)
		return "", err
	}

	// 4. Per-user mutex to serialise quota check-and-put.
	// Single backend instance, so in-process mutex is sufficient.
	mu, _ := s.uploadMu.LoadOrStore(userID, &sync.Mutex{})
	userMu := mu.(*sync.Mutex)
	userMu.Lock()
	defer userMu.Unlock()

	// 5. Check quota (file count and total bytes) before uploading.
	objects, err := s.storage.List(ctx, scope)
	if err != nil {
		slog.Error("failed to list files for quota check", "user_id", userID, "error", err)
		return "", err
	}
	if len(objects) >= UserMaxFiles {
		slog.Warn("upload file count quota exceeded",
			"user_id", userID, "count", len(objects), "max_files", UserMaxFiles)
		return "", ErrQuotaExceeded
	}
	var totalBytes int64
	for _, obj := range objects {
		totalBytes += obj.Size
	}
	if totalBytes+header.Size > UserQuotaBytes {
		slog.Warn("upload byte quota exceeded",
			"user_id", userID,
			"total_bytes", totalBytes,
			"file_size", header.Size,
			"quota_bytes", UserQuotaBytes,
		)
		return "", ErrQuotaExceeded
	}

	slog.Debug("storing uploaded file",
		"user_id", userID, "object", objectName, "bucket", bucket)

	// 6. Store with canonical content type (not client-supplied).
	if err := s.storage.Put(
		ctx,
		scope,
		objectName,
		io.LimitReader(file, header.Size),
		header.Size,
		contentType,
	); err != nil {
		slog.Error("failed to upload file to storage", "user_id", userID, "error", err)
		return "", fmt.Errorf("uploading to storage: %w", err)
	}

	// create a URL that goes through my server instead of direct storage access
	// this gives me control over who can access the files
	url := fmt.Sprintf("/api/protected/files/%s/%s", bucket, objectName)
	slog.Debug("file stored", "user_id", userID, "object", objectName)
	return url, nil
}

// GetUserByEmail is a thin wrapper around the underlying UserStore.
func (s *Service) GetUserByEmail(email string) (*models.User, error) {
	return s.store.FindByEmail(email)
}

// ListFiles returns the objects in the given user's namespace.
func (s *Service) ListFiles(ctx context.Context, userID int) ([]storage.ObjectInfo, error) {
	scope := storage.UserScope(userID)
	objects, err := s.storage.List(ctx, scope)
	if err != nil {
		return nil, err
	}
	return objects, nil
}

// DeleteFile removes a file from the user's bucket and clears any reading
// progress saved for it.
func (s *Service) DeleteFile(ctx context.Context, userID int, fileName string) error {
	if err := storage.ValidateObjectName(fileName); err != nil {
		return err
	}
	if err := s.storage.Delete(ctx, storage.UserScope(userID), fileName); err != nil {
		return err
	}
	if ps, ok := s.store.(ProgressStore); ok {
		if err := ps.DeleteReadingProgress(ctx, userID, fileName); err != nil {
			slog.Warn("failed to delete reading progress after file delete",
				"user_id", userID, "error", err)
		}
	}
	return nil
}

func (s *Service) progressStore() (ProgressStore, error) {
	ps, ok := s.store.(ProgressStore)
	if !ok {
		return nil, ErrProgressUnavailable
	}
	return ps, nil
}

// GetReadingProgress returns the saved progress for a user's book, or zero
// values when nothing has been saved yet.
func (s *Service) GetReadingProgress(ctx context.Context, userID int, bookID string) (int, string, error) {
	ps, err := s.progressStore()
	if err != nil {
		return 0, "", err
	}
	return ps.GetReadingProgress(ctx, userID, bookID)
}

// SaveReadingProgress upserts the progress for a user's book.
func (s *Service) SaveReadingProgress(ctx context.Context, userID int, bookID string, progress int, location string) error {
	ps, err := s.progressStore()
	if err != nil {
		return err
	}
	return ps.SaveReadingProgress(ctx, userID, bookID, progress, location)
}

// GetFileInfo returns detailed information about a specific file
func (s *Service) GetFileInfo(ctx context.Context, userID int, fileName string) (*FileInfo, error) {
	if err := storage.ValidateObjectName(fileName); err != nil {
		return nil, err
	}

	objInfo, err := s.storage.Stat(ctx, storage.UserScope(userID), fileName)
	if err != nil {
		return nil, err
	}

	url := fmt.Sprintf("/api/protected/files/%s/%s", s.UserBucketName(userID), fileName)

	return &FileInfo{
		ID:       fileName,
		Name:     fileName,
		URL:      url,
		Size:     objInfo.Size,
		MimeType: objInfo.ContentType,
	}, nil
}

// FileInfo struct for file details
type FileInfo struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	URL      string `json:"url"`
	Size     int64  `json:"size,omitempty"`
	MimeType string `json:"mimeType,omitempty"`
}

// Enhanced Logout to revoke refresh tokens
func (s *Service) LogoutWithTokenRevocation(refreshToken string) error {
	if refreshToken != "" {
		// Revoke the specific refresh token by its stored hash
		return s.store.DeleteRefreshToken(hashToken(refreshToken))
	}
	return nil
}

// LogoutAllSessions revokes all refresh tokens for a user
func (s *Service) LogoutAllSessions(email string) error {
	user, err := s.store.FindByEmail(email)
	if err != nil {
		return err
	}

	// TODO: Add method to store to delete all tokens for user
	return s.store.DeleteAllRefreshTokensForUser(user.ID)
}

// LoginOrRegisterWithGoogle handles the Google OAuth callback.
// It takes the authorization code from Google, validates it, and then either
// finds an existing Google user or creates a new one.
// It returns your app's own access and refresh tokens.
// LoginOrRegisterWithGoogle handles the Google OAuth callback.
// This is the updated and corrected version.
func (s *Service) LoginOrRegisterWithGoogle(ctx context.Context, code string) (accessToken, refreshToken string, err error) {
	// 1. Exchange code and validate Google's ID token (no changes here)
	googleToken, err := s.googleOAuthConfig.Exchange(ctx, code)
	if err != nil {
		return "", "", fmt.Errorf("failed to exchange code: %w", err)
	}
	rawIDToken, ok := googleToken.Extra("id_token").(string)
	if !ok {
		return "", "", errors.New("id_token not found in google token")
	}
	payload, err := idtoken.Validate(ctx, rawIDToken, s.googleOAuthConfig.ClientID)
	if err != nil {
		return "", "", fmt.Errorf("failed to validate id_token: %w", err)
	}
	email, ok := payload.Claims["email"].(string)
	if !ok || email == "" {
		return "", "", errors.New("email not found in claims")
	}

	// Require email_verified from Google (accepts bool true or string "true")
	emailVerified := false
	if v, ok := payload.Claims["email_verified"]; ok {
		switch val := v.(type) {
		case bool:
			emailVerified = val
		case string:
			emailVerified = val == "true"
		}
	}
	if !emailVerified {
		slog.Warn("google login rejected: email not verified")
		return "", "", errors.New("email not verified by Google")
	}

	// 2. Find or Create User in our Database
	user, err := s.store.FindByEmail(email)

	// Case A: User does NOT exist in our DB.
	if err != nil {
		// If the error is anything other than "not found", it's a real DB problem.
		slog.Debug("google user lookup error", "error", err)
		if err != store.ErrUserNotFound {
			return "", "", err
		}

		// User is not found, so create them. This is their first sign-in.
		newUser := &models.User{
			Email:          email,
			Provider:       "google",
			ProviderID:     payload.Subject,
			HashedPassword: "", // No password needed for OAuth users
		}
		if err := s.store.Create(newUser); err != nil {
			return "", "", fmt.Errorf("failed to create google user: %w", err)
		}

		// Fetch the user again to get their database ID.
		user, err = s.store.FindByEmail(email)
		if err != nil {
			// This would be a critical error if it fails right after creation.
			return "", "", err
		}

		// Prepare their storage namespace since they are a new user.
		_ = s.ensureUserScope(ctx, user.ID)

	} else {
		// Case B: User EXISTS in our DB.
		// Check if they signed up with a different provider (e.g., local password).
		if user.Provider != "google" {
			return "", "", ErrEmailExistsLocal
		}
		// If we're here, the user is a returning Google user.
		// The `user` variable is already populated and correct. We just proceed.
	}

	// 3. Issue Fresh Tokens
	// This step now runs for BOTH new and returning users, ensuring that
	// every successful Google login gets a new set of access/refresh tokens.
	return s.issueAndSaveTokens(user)
}

// Helper function to prepare user storage namespace to avoid code duplication
func (s *Service) ensureUserScope(ctx context.Context, userID int) error {
	return s.storage.EnsureScope(ctx, storage.UserScope(userID))
}

// Helper function to issue and save tokens to avoid code duplication
func (s *Service) issueAndSaveTokens(u *models.User) (accessToken, refreshToken string, err error) {
	accessToken, err = CreateToken(u.Email, u.ID, TokenTypeAccess, AccessTTL)
	if err != nil {
		return "", "", err
	}

	refreshToken, err = CreateToken(u.Email, u.ID, TokenTypeRefresh, RefreshTTL)
	if err != nil {
		return "", "", err
	}

	expiresAt := time.Now().UTC().Add(RefreshTTL)
	if err := s.store.SaveRefreshToken(hashToken(refreshToken), u.ID, expiresAt); err != nil {
		return "", "", err
	}

	return accessToken, refreshToken, nil
}

// Login handles user authentication with email and password
// this is the main login function that validates credentials and issues tokens
func (s *Service) Login(mail, password string) (accessToken, refreshToken string, err error) {
	slog.Debug("login attempt")

	// first, try to find the user by email
	u, err := s.store.FindByEmail(mail)

	// check if the user exists - if not, run dummy bcrypt to keep timing
	// constant, then return the same error as wrong password
	if err != nil {
		if err == store.ErrUserNotFound {
			// Run CheckPassword against a dummy hash so the timing is the same
			// as a real password check (mitigates user enumeration via timing).
			_ = CheckPassword(dummyBcryptHash(), password)
			slog.Debug("login failed: user not found")
			return "", "", ErrInvalidCredentials
		}
		slog.Error("login failed: database error", "error", err)
		return "", "", ErrInvalidCredentials
	}

	// check if this is a local account (not Google login)
	// if someone tries to login with password but they used Google, tell them to use Google
	if u.Provider != "local" {
		slog.Debug("login failed: non-local provider", "provider", u.Provider)
		return "", "", fmt.Errorf("ACCOUNT ASSOCIATED WITH THIS EMAIL EXISTS SIGN IN USING %s", strings.ToUpper(u.Provider))
	}

	// verify the password is correct
	if !CheckPassword(u.HashedPassword, password) {
		slog.Debug("login failed: invalid credentials")
		return "", "", ErrInvalidCredentials
	}

	// rehash on login if the stored hash uses a lower cost than current
	cost, err := bcrypt.Cost([]byte(u.HashedPassword))
	if err == nil && cost < BcryptCost {
		newHash, err := HashPassword(password)
		if err != nil {
			slog.Warn("failed to rehash password on login", "user_id", u.ID, "error", err)
		} else {
			u.HashedPassword = newHash
			if err := s.store.Update(u); err != nil {
				slog.Warn("failed to update rehashed password", "user_id", u.ID, "error", err)
			} else {
				slog.Info("password rehashed on login", "user_id", u.ID, "cost", BcryptCost)
			}
		}
	}

	slog.Info("login succeeded", "user_id", u.ID)
	// if all checks pass, create and return the tokens
	return s.issueAndSaveTokens(u)
}

func (s *Service) VerifyCode(email, code string) error {
	hashed, storedCode, err := s.store.ConsumeVerificationAttempt(email, maxVerifyAttempts)
	if err != nil {
		return err
	}

	if subtle.ConstantTimeCompare([]byte(storedCode), []byte(code)) != 1 {
		return ErrUnauthorized
	}

	if err := s.store.Create(&models.User{
		Email: email, HashedPassword: hashed, Provider: "local",
	}); err != nil {
		slog.Error("failed to create user", "error", err)
		return err
	}

	_ = s.store.DeleteVerification(email)

	u, err := s.store.FindByEmail(email)
	if err != nil {
		return err
	}
	// Use the helper here
	return s.ensureUserScope(context.Background(), u.ID)
}

// GoogleAuthCodeURL returns the URL for the Google consent page.
func (s *Service) GoogleAuthCodeURL(state string) string {
	return s.googleOAuthConfig.AuthCodeURL(state)
}

func (s *Service) GetFileStream(ctx context.Context, userID int, fileName string) (*storage.ObjectReader, error) {
	if err := storage.ValidateObjectName(fileName); err != nil {
		return nil, err
	}
	return s.storage.Get(ctx, storage.UserScope(userID), fileName)
}

func (s *Service) UserBucketName(userID int) string {
	return s.bucketPref + strconv.Itoa(userID)
}

func (s *Service) ValidateObjectName(name string) error {
	return storage.ValidateObjectName(name)
}

func requiredEnv(key string) string {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		slog.Error("missing required env var", "key", key)
		os.Exit(1)
	}
	return value
}

func getEnv(key, fallback string) string {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback
	}
	return value
}
