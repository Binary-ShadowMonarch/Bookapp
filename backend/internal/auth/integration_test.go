//go:build integration

package auth

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"sync"
	"testing"
	"time"

	"bookapp/internal/models"
	"bookapp/internal/storage"
	"bookapp/internal/store"
)

// integrationTestStore wraps a real PostgresStore for integration tests.
type integrationTestStore struct {
	*store.PostgresStore
	mu sync.Mutex
}

func newIntegrationTestStore(t *testing.T) *integrationTestStore {
	t.Helper()

	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL not set, skipping integration test")
	}

	ps, err := store.NewPostgresStore(dsn)
	if err != nil {
		t.Fatalf("NewPostgresStore: %v", err)
	}

	return &integrationTestStore{PostgresStore: ps}
}

// TestIntegrationRotateRefreshTokenConcurrency tests that exactly one
// of 20 concurrent goroutines succeeds when rotating the same refresh token.
func TestIntegrationRotateRefreshTokenConcurrency(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-test-secret-test-secret-test")
	t.Helper()

	st := newIntegrationTestStore(t)

	// Create a test user
	user := &models.User{
		Email:          fmt.Sprintf("concurrency-test-%d@example.com", time.Now().UnixNano()),
		HashedPassword: "hashed",
		Provider:       "local",
	}
	if err := st.Create(user); err != nil {
		t.Fatalf("Create user: %v", err)
	}

	// Create initial refresh token
	refreshToken, err := CreateToken(user.Email, user.ID, TokenTypeRefresh, RefreshTTL)
	if err != nil {
		t.Fatalf("CreateToken: %v", err)
	}

	hash := hashToken(refreshToken)
	if err := st.SaveRefreshToken(hash, user.ID, time.Now().UTC().Add(RefreshTTL)); err != nil {
		t.Fatalf("SaveRefreshToken: %v", err)
	}

	// 20 goroutines try to rotate the same token simultaneously
	const numGoroutines = 20
	results := make(chan error, numGoroutines)
	var wg sync.WaitGroup

	for i := 0; i < numGoroutines; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, err := st.RotateRefreshToken(hash, hashToken("new-"+fmt.Sprintf("%d", time.Now().UnixNano())), time.Now().UTC().Add(RefreshTTL))
			results <- err
		}()
	}

	wg.Wait()
	close(results)

	successCount := 0
	for err := range results {
		if err == nil {
			successCount++
		} else if !errors.Is(err, store.ErrRefreshTokenInvalid) {
			t.Errorf("unexpected error: %v", err)
		}
	}

	if successCount != 1 {
		t.Errorf("exactly one rotation should succeed, got %d", successCount)
	}

	// Verify the old token is marked used
	_, usedAt, err := st.GetRefreshTokenState(hash)
	if err != nil {
		t.Fatalf("GetRefreshTokenState: %v", err)
	}
	if usedAt == nil {
		t.Error("old token should be marked used")
	}
}

// TestIntegrationVerificationAttemptCounter tests that the verification
// attempt counter increments atomically under concurrent guesses.
func TestIntegrationVerificationAttemptCounter(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-test-secret-test-secret-test")
	t.Helper()

	st := newIntegrationTestStore(t)

	email := fmt.Sprintf("verify-concurrency-%d@example.com", time.Now().UnixNano())
	hashed := "hashed-password"
	code := "123456"
	expires := time.Now().UTC().Add(5 * time.Minute)

	if err := st.SaveVerification(email, hashed, code, expires); err != nil {
		t.Fatalf("SaveVerification: %v", err)
	}

	const numGoroutines = 10
	results := make(chan error, numGoroutines)
	var wg sync.WaitGroup

	for i := 0; i < numGoroutines; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, err := st.ConsumeVerificationAttempt(email, maxVerifyAttempts)
			results <- err
		}()
	}

	wg.Wait()
	close(results)

	successCount := 0
	for err := range results {
		if err == nil {
			successCount++
		} else if !errors.Is(err, store.ErrTooManyAttempts) && !errors.Is(err, store.ErrVerificationNotFound) {
			t.Errorf("unexpected error: %v", err)
		}
	}

	// Exactly 5 should succeed (maxVerifyAttempts), rest should fail with ErrTooManyAttempts
	if successCount != maxVerifyAttempts {
		t.Errorf("exactly %d attempts should succeed, got %d", maxVerifyAttempts, successCount)
	}

	// Verify the attempt count in DB
	var attempts int
	err := st.DB.QueryRowContext(context.Background(),
		`SELECT attempts FROM email_verifications WHERE email = $1`, email).Scan(&attempts)
	if err != nil {
		t.Fatalf("query attempts: %v", err)
	}
	if attempts != maxVerifyAttempts {
		t.Errorf("attempts in DB = %d, want %d", attempts, maxVerifyAttempts)
	}
}

// zeroReader is an io.Reader that returns zeros.
type zeroReader struct {
	data []byte
	pos  int
}

func (z *zeroReader) Read(p []byte) (int, error) {
	if z.pos >= len(z.data) {
		return 0, errors.New("EOF")
	}
	n := copy(p, z.data[z.pos:])
	z.pos += n
	return n, nil
}

func getEnv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// fakeIntegrationEmailSender implements email.Sender for integration tests.
type fakeIntegrationEmailSender struct{}

func (fakeIntegrationEmailSender) SendVerificationCode(to, code string) error { return nil }

// fakeIntegrationFile implements multipart.File for integration tests.
type fakeIntegrationFile struct {
	size int64
	data []byte
	pos  int64
}

func (f *fakeIntegrationFile) Read(p []byte) (int, error) {
	if f.pos >= f.size {
		return 0, errors.New("EOF")
	}
	n := copy(p, f.data[f.pos:])
	f.pos += int64(n)
	return n, nil
}

func (f *fakeIntegrationFile) Seek(offset int64, whence int) (int64, error) {
	var newPos int64
	switch whence {
	case 0: // SeekStart
		newPos = offset
	case 1: // SeekCurrent
		newPos = f.pos + offset
	case 2: // SeekEnd
		newPos = f.size + offset
	}
	if newPos < 0 {
		newPos = 0
	}
	if newPos > f.size {
		newPos = f.size
	}
	f.pos = newPos
	return f.pos, nil
}

func (f *fakeIntegrationFile) Close() error { return nil }

func (f *fakeIntegrationFile) ReadAt(p []byte, off int64) (int, error) {
	if off >= f.size {
		return 0, errors.New("EOF")
	}
	n := copy(p, f.data[off:])
	return n, nil
}

// multipartFileHeader implements the parts of multipart.FileHeader we need.
type multipartFileHeader struct {
	filename string
	size     int64
}

func (m *multipartFileHeader) Size() int64                 { return m.size }
func (m *multipartFileHeader) Filename() string            { return m.filename }
func (m *multipartFileHeader) Open() (io.Reader, error)    { return nil, nil }
func (m *multipartFileHeader) Header() map[string][]string { return nil }
