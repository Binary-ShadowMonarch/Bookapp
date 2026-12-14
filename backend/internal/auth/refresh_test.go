package auth

import (
	"errors"
	"sync"
	"testing"
	"time"

	"bookapp/internal/store"
)

// fakeRefreshToken is one row of the in-memory refresh_tokens table.
type fakeRefreshToken struct {
	userID    int
	usedAt    *time.Time
	expiresAt time.Time
}

// fakeStore only implements the refresh-token half of UserStore. The embedded
// nil interface panics if Refresh() ever reaches for another method.
type fakeStore struct {
	UserStore

	mu        sync.Mutex
	tokens    map[string]*fakeRefreshToken
	deleteAll int
}

func newFakeStore() *fakeStore {
	return &fakeStore{tokens: make(map[string]*fakeRefreshToken)}
}

func (f *fakeStore) SaveRefreshToken(tokenHash string, userID int, expiresAt time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tokens[tokenHash] = &fakeRefreshToken{userID: userID, expiresAt: expiresAt}
	return nil
}

func (f *fakeStore) DeleteRefreshToken(tokenHash string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.tokens, tokenHash)
	return nil
}

func (f *fakeStore) RotateRefreshToken(oldHash, newHash string, newExpiresAt time.Time) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	old, ok := f.tokens[oldHash]
	if !ok || old.usedAt != nil || !old.expiresAt.After(time.Now()) {
		return 0, store.ErrRefreshTokenInvalid
	}

	now := time.Now()
	old.usedAt = &now
	f.tokens[newHash] = &fakeRefreshToken{userID: old.userID, expiresAt: newExpiresAt}
	return old.userID, nil
}

func (f *fakeStore) GetRefreshTokenState(tokenHash string) (int, *time.Time, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	token, ok := f.tokens[tokenHash]
	if !ok {
		return 0, nil, store.ErrRefreshTokenNotFound
	}
	return token.userID, token.usedAt, nil
}

func (f *fakeStore) DeleteAllRefreshTokensForUser(userID int) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.deleteAll++
	for hash, token := range f.tokens {
		if token.userID == userID {
			delete(f.tokens, hash)
		}
	}
	return nil
}

// seedRefreshToken signs a real refresh JWT and stores its hash, the way login would.
func seedRefreshToken(t *testing.T, f *fakeStore, userID int) string {
	t.Helper()

	raw, err := CreateToken(testEmail, userID, TokenTypeRefresh, RefreshTTL)
	if err != nil {
		t.Fatalf("CreateToken() error = %v", err)
	}
	f.tokens[hashToken(raw)] = &fakeRefreshToken{
		userID:    userID,
		expiresAt: time.Now().Add(RefreshTTL),
	}
	return raw
}

func TestRefreshRotatesRefreshToken(t *testing.T) {
	t.Setenv("JWT_SECRET", testJWTSecret)

	f := newFakeStore()
	svc := &Service{store: f}
	old := seedRefreshToken(t, f, 42)

	newAccess, newRefresh, err := svc.Refresh(old)
	if err != nil {
		t.Fatalf("Refresh() error = %v", err)
	}
	if newAccess == "" || newRefresh == "" {
		t.Fatal("Refresh() returned an empty token")
	}

	if _, err := ParseToken(newAccess, TokenTypeAccess); err != nil {
		t.Errorf("new access token does not parse as access: %v", err)
	}
	if _, err := ParseToken(newRefresh, TokenTypeRefresh); err != nil {
		t.Errorf("new refresh token does not parse as refresh: %v", err)
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	oldRow := f.tokens[hashToken(old)]
	if oldRow == nil {
		t.Fatal("old refresh token row disappeared; rotation should mark it used")
	}
	if oldRow.usedAt == nil {
		t.Error("old refresh token used_at = nil, want a timestamp")
	}
	if _, ok := f.tokens[hashToken(newRefresh)]; !ok {
		t.Error("new refresh token hash is not stored")
	}

	for hash := range f.tokens {
		if len(hash) != 64 {
			t.Errorf("stored token %q is not a 64-char SHA-256 hex digest", hash)
		}
		if hash == old || hash == newRefresh {
			t.Error("stored token equals a raw JWT")
		}
	}
}

func TestRefreshRejectsUsedTokenWithinGrace(t *testing.T) {
	t.Setenv("JWT_SECRET", testJWTSecret)

	f := newFakeStore()
	svc := &Service{store: f}
	old := seedRefreshToken(t, f, 42)
	otherSession := seedRefreshToken(t, f, 42)

	if _, _, err := svc.Refresh(old); err != nil {
		t.Fatalf("first Refresh() error = %v", err)
	}

	// the same token again, immediately: two tabs case
	_, _, err := svc.Refresh(old)
	if !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("replayed Refresh() error = %v, want ErrUnauthorized", err)
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	if f.deleteAll != 0 {
		t.Errorf("deleteAll = %d, want 0 inside the grace window", f.deleteAll)
	}
	if _, ok := f.tokens[hashToken(otherSession)]; !ok {
		t.Error("another session was revoked inside the grace window")
	}
}

func TestRefreshRejectsReplayAfterGraceAndRevokesAll(t *testing.T) {
	t.Setenv("JWT_SECRET", testJWTSecret)

	f := newFakeStore()
	svc := &Service{store: f}
	old := seedRefreshToken(t, f, 42)
	otherSession := seedRefreshToken(t, f, 42)

	// pretend the token was used well outside the grace window
	past := time.Now().Add(-(reuseGrace + time.Second))
	f.tokens[hashToken(old)].usedAt = &past

	_, _, err := svc.Refresh(old)
	if !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("replayed Refresh() error = %v, want ErrUnauthorized", err)
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	if f.deleteAll != 1 {
		t.Errorf("deleteAll = %d, want 1", f.deleteAll)
	}
	if len(f.tokens) != 0 {
		t.Errorf("stored tokens = %d, want every session revoked", len(f.tokens))
	}
	if _, ok := f.tokens[hashToken(otherSession)]; ok {
		t.Error("other session survived a reuse-detected revocation")
	}
}

func TestRefreshRejectsAccessToken(t *testing.T) {
	t.Setenv("JWT_SECRET", testJWTSecret)

	f := newFakeStore()
	svc := &Service{store: f}

	access, err := CreateToken(testEmail, 42, TokenTypeAccess, AccessTTL)
	if err != nil {
		t.Fatalf("CreateToken() error = %v", err)
	}

	if _, _, err := svc.Refresh(access); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("Refresh(access) error = %v, want ErrUnauthorized", err)
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	if f.deleteAll != 0 {
		t.Errorf("deleteAll = %d, want 0", f.deleteAll)
	}
}

func TestLogoutRevokesHashedToken(t *testing.T) {
	t.Setenv("JWT_SECRET", testJWTSecret)

	f := newFakeStore()
	svc := &Service{store: f}
	raw := seedRefreshToken(t, f, 42)

	if err := svc.LogoutWithTokenRevocation(raw); err != nil {
		t.Fatalf("LogoutWithTokenRevocation() error = %v", err)
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.tokens[hashToken(raw)]; ok {
		t.Error("refresh token still stored after logout")
	}
}
