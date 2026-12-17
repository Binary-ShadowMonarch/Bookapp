//go:build integration

package auth

import (
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"bookapp/internal/models"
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
	// Create does not populate the generated ID; read it back.
	found, err := st.FindByEmail(user.Email)
	if err != nil {
		t.Fatalf("FindByEmail: %v", err)
	}
	user = found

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
			_, err := st.RotateRefreshToken(hash, hashToken("new-"+fmt.Sprintf("%d", time.Now().UnixNano())), time.Now().UTC().Add(RefreshTTL))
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

	// A further guess is rejected because the attempt cap has been reached.
	if _, _, err := st.ConsumeVerificationAttempt(email, maxVerifyAttempts); !errors.Is(err, store.ErrTooManyAttempts) {
		t.Errorf("ConsumeVerificationAttempt after cap: got %v, want ErrTooManyAttempts", err)
	}
}
