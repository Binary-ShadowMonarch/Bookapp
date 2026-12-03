package auth

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"testing"
	"time"

	"bookapp/internal/models"
	"bookapp/internal/storage"
	"bookapp/internal/store"
)

type fakeVerificationRow struct {
	hashedPw  string
	code      string
	attempts  int
	createdAt time.Time
	expiresAt time.Time
}

// fakeVerificationStore mirrors the SQL behaviour the verification flow needs.
type fakeVerificationStore struct {
	UserStore

	mu     sync.Mutex
	rows   map[string]*fakeVerificationRow
	users  map[string]*models.User
	nextID int
}

func newFakeVerificationStore() *fakeVerificationStore {
	return &fakeVerificationStore{
		rows:  make(map[string]*fakeVerificationRow),
		users: make(map[string]*models.User),
	}
}

func (f *fakeVerificationStore) seed(email, code string, attempts int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rows[email] = &fakeVerificationRow{
		hashedPw:  "hashed-password",
		code:      code,
		attempts:  attempts,
		createdAt: time.Now(),
		expiresAt: time.Now().Add(5 * time.Minute),
	}
}

func (f *fakeVerificationStore) FindByEmail(email string) (*models.User, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	user, ok := f.users[email]
	if !ok {
		return nil, store.ErrUserNotFound
	}
	return user, nil
}

func (f *fakeVerificationStore) Create(u *models.User) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.nextID++
	u.ID = f.nextID
	f.users[u.Email] = u
	return nil
}

func (f *fakeVerificationStore) SaveVerification(email, hashedPw, code string, expiresAt time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	now := time.Now()
	if row, ok := f.rows[email]; ok && now.Sub(row.createdAt) < 60*time.Second {
		return store.ErrVerificationTooSoon
	}

	f.rows[email] = &fakeVerificationRow{
		hashedPw:  hashedPw,
		code:      code,
		createdAt: now,
		expiresAt: expiresAt,
	}
	return nil
}

func (f *fakeVerificationStore) ConsumeVerificationAttempt(email string, max int) (string, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	row, ok := f.rows[email]
	if !ok || !row.expiresAt.After(time.Now()) {
		return "", "", store.ErrVerificationNotFound
	}
	if row.attempts >= max {
		return "", "", store.ErrTooManyAttempts
	}

	row.attempts++
	return row.hashedPw, row.code, nil
}

func (f *fakeVerificationStore) DeleteVerification(email string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.rows, email)
	return nil
}

// fakeStorage satisfies storage.Provider; these tests only need EnsureScope.
type fakeStorage struct{}

func (fakeStorage) Put(context.Context, storage.Scope, string, io.Reader, int64, string) error {
	return nil
}
func (fakeStorage) Get(context.Context, storage.Scope, string) (*storage.ObjectReader, error) {
	return nil, storage.ErrNotFound
}
func (fakeStorage) List(context.Context, storage.Scope) ([]storage.ObjectInfo, error) {
	return nil, nil
}
func (fakeStorage) Stat(context.Context, storage.Scope, string) (*storage.ObjectInfo, error) {
	return nil, storage.ErrNotFound
}
func (fakeStorage) Delete(context.Context, storage.Scope, string) error { return nil }
func (fakeStorage) EnsureScope(context.Context, storage.Scope) error    { return nil }

type fakeEmailSender struct {
	lastCode string
}

func (f *fakeEmailSender) SendVerificationCode(to, code string) error {
	f.lastCode = code
	return nil
}

func newVerificationService() (*Service, *fakeVerificationStore) {
	f := newFakeVerificationStore()
	return &Service{store: f, storage: fakeStorage{}, emailSender: &fakeEmailSender{}}, f
}

func TestNewVerificationCodeIsSixDigits(t *testing.T) {
	for i := 0; i < 50; i++ {
		code, err := newVerificationCode()
		if err != nil {
			t.Fatalf("newVerificationCode() error = %v", err)
		}
		if len(code) != 6 {
			t.Fatalf("newVerificationCode() = %q, want 6 digits", code)
		}
		for _, c := range code {
			if c < '0' || c > '9' {
				t.Fatalf("newVerificationCode() = %q, want only digits", code)
			}
		}
	}
}

func TestRequestVerificationCooldown(t *testing.T) {
	svc, _ := newVerificationService()

	if err := svc.RequestVerification("new@example.com", "password123"); err != nil {
		t.Fatalf("first RequestVerification() error = %v", err)
	}

	err := svc.RequestVerification("new@example.com", "password123")
	if !errors.Is(err, store.ErrVerificationTooSoon) {
		t.Fatalf("second RequestVerification() error = %v, want ErrVerificationTooSoon", err)
	}
}

func TestVerifyCodeAllowsUpToFiveAttempts(t *testing.T) {
	const email = "user@example.com"
	const code = "123456"

	for attempt := 1; attempt <= maxVerifyAttempts; attempt++ {
		t.Run(fmt.Sprintf("attempt_%d", attempt), func(t *testing.T) {
			svc, f := newVerificationService()
			f.seed(email, code, 0)

			for i := 1; i < attempt; i++ {
				if err := svc.VerifyCode(email, "000000"); !errors.Is(err, ErrUnauthorized) {
					t.Fatalf("wrong guess %d error = %v, want ErrUnauthorized", i, err)
				}
			}

			if err := svc.VerifyCode(email, code); err != nil {
				t.Fatalf("correct code on attempt %d error = %v, want nil", attempt, err)
			}

			f.mu.Lock()
			defer f.mu.Unlock()
			if _, ok := f.users[email]; !ok {
				t.Error("user was not created after a successful verification")
			}
			if _, ok := f.rows[email]; ok {
				t.Error("verification row was not deleted after success")
			}
		})
	}
}

func TestVerifyCodeLocksAfterFiveWrongGuesses(t *testing.T) {
	svc, f := newVerificationService()
	email := "locked@example.com"
	f.seed(email, "123456", 0)

	for i := 0; i < maxVerifyAttempts; i++ {
		if err := svc.VerifyCode(email, "000000"); !errors.Is(err, ErrUnauthorized) {
			t.Fatalf("wrong guess %d error = %v, want ErrUnauthorized", i+1, err)
		}
	}

	err := svc.VerifyCode(email, "123456")
	if !errors.Is(err, store.ErrTooManyAttempts) {
		t.Fatalf("correct code after the cap error = %v, want ErrTooManyAttempts", err)
	}
}
