package auth

import (
	"context"
	"errors"
	"io"
	"mime/multipart"
	"sync"
	"testing"
	"time"

	"bookapp/internal/models"
	"bookapp/internal/storage"
	"bookapp/internal/store"
)

// fakeUploadStorage satisfies storage.Provider for upload tests.
type fakeUploadStorage struct {
	mu       sync.Mutex
	objects  map[int]map[string]*storage.ObjectInfo // userID -> objectName -> info
	putDelay time.Duration                          // optional delay to simulate slow uploads
}

func newFakeUploadStorage() *fakeUploadStorage {
	return &fakeUploadStorage{
		objects: make(map[int]map[string]*storage.ObjectInfo),
	}
}

func (f *fakeUploadStorage) Put(ctx context.Context, scope storage.Scope, objectName string, reader io.Reader, size int64, contentType string) error {
	if f.putDelay > 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(f.putDelay):
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()

	userID := scope.UserID
	if f.objects[userID] == nil {
		f.objects[userID] = make(map[string]*storage.ObjectInfo)
	}
	f.objects[userID][objectName] = &storage.ObjectInfo{
		Key:          objectName,
		Size:         size,
		ContentType:  contentType,
		LastModified: time.Now(),
	}
	return nil
}

func (f *fakeUploadStorage) Get(ctx context.Context, scope storage.Scope, objectName string) (*storage.ObjectReader, error) {
	return nil, storage.ErrNotFound
}

func (f *fakeUploadStorage) List(ctx context.Context, scope storage.Scope) ([]storage.ObjectInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	userID := scope.UserID
	userObjects := f.objects[userID]
	result := make([]storage.ObjectInfo, 0, len(userObjects))
	for _, info := range userObjects {
		result = append(result, *info)
	}
	return result, nil
}

func (f *fakeUploadStorage) Stat(ctx context.Context, scope storage.Scope, objectName string) (*storage.ObjectInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	userID := scope.UserID
	if info, ok := f.objects[userID][objectName]; ok {
		return info, nil
	}
	return nil, storage.ErrNotFound
}

func (f *fakeUploadStorage) Delete(ctx context.Context, scope storage.Scope, objectName string) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	userID := scope.UserID
	delete(f.objects[userID], objectName)
	return nil
}

func (f *fakeUploadStorage) EnsureScope(ctx context.Context, scope storage.Scope) error {
	return nil
}

// fakeUploadStore is a minimal UserStore for upload tests.
type fakeUploadStore struct {
	UserStore
	users  map[string]*models.User
	mu     sync.Mutex
	nextID int
}

func newFakeUploadStore() *fakeUploadStore {
	return &fakeUploadStore{users: make(map[string]*models.User)}
}

func (f *fakeUploadStore) FindByEmail(email string) (*models.User, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	user, ok := f.users[email]
	if !ok {
		return nil, ErrUserNotFound
	}
	return user, nil
}

func (f *fakeUploadStore) Create(u *models.User) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.nextID++
	u.ID = f.nextID
	f.users[u.Email] = u
	return nil
}

func (f *fakeUploadStore) FindByID(id int) (*models.User, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	for _, u := range f.users {
		if u.ID == id {
			return u, nil
		}
	}
	return nil, ErrUserNotFound
}

func (f *fakeUploadStore) Update(u *models.User) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.users[u.Email] = u
	return nil
}

// dummy implementations for unused interface methods
func (f *fakeUploadStore) SaveRefreshToken(tokenHash string, userID int, expiresAt time.Time) error {
	return nil
}
func (f *fakeUploadStore) DeleteRefreshToken(tokenHash string) error { return nil }
func (f *fakeUploadStore) RotateRefreshToken(oldHash, newHash string, newExpiresAt time.Time) (int, error) {
	return 0, store.ErrRefreshTokenInvalid
}
func (f *fakeUploadStore) GetRefreshTokenState(tokenHash string) (int, *time.Time, error) {
	return 0, nil, store.ErrRefreshTokenNotFound
}
func (f *fakeUploadStore) SaveVerification(email, hashedPw, code string, expiresAt time.Time) error {
	return nil
}
func (f *fakeUploadStore) ConsumeVerificationAttempt(email string, max int) (string, string, error) {
	return "", "", store.ErrVerificationNotFound
}
func (f *fakeUploadStore) DeleteVerification(email string) error          { return nil }
func (f *fakeUploadStore) DeleteAllRefreshTokensForUser(userID int) error { return nil }

// seedUser creates a user and returns their ID.
func (f *fakeUploadStore) seedUser(email string) int {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.nextID++
	u := &models.User{ID: f.nextID, Email: email}
	f.users[email] = u
	return u.ID
}

type fakeUploadEmailSender struct{}

func (fakeUploadEmailSender) SendVerificationCode(to, code string) error { return nil }

func newUploadService() (*Service, *fakeUploadStore, *fakeUploadStorage) {
	store := newFakeUploadStore()
	st := newFakeUploadStorage()
	svc := NewServiceWithDeps(store, st, fakeUploadEmailSender{}, nil, "user-")
	return svc, store, st
}

func TestUploadRejectsOverMaxSize(t *testing.T) {
	svc, _, st := newUploadService()
	userID := svc.store.(*fakeUploadStore).seedUser("test@example.com")

	// Create a fake file larger than MaxUploadBytes
	largeSize := MaxUploadBytes + 1
	file := &fakeLargeFile{size: largeSize}
	header := &multipart.FileHeader{Size: largeSize, Filename: "large.epub"}

	_, err := svc.UploadFile(context.Background(), userID, file, header)
	if !errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("UploadFile() error = %v, want ErrQuotaExceeded", err)
	}

	// Verify nothing was stored
	st.mu.Lock()
	defer st.mu.Unlock()
	if len(st.objects[userID]) != 0 {
		t.Error("object was stored despite exceeding max size")
	}
}

func TestUploadFileCountQuota(t *testing.T) {
	// Temporarily reduce the file count limit for this test
	oldMaxFiles := UserMaxFiles
	UserMaxFiles = 2
	defer func() { UserMaxFiles = oldMaxFiles }()

	svc, _, _ := newUploadService()
	userID := svc.store.(*fakeUploadStore).seedUser("test@example.com")

	// Upload two files (at limit)
	for i := 0; i < 2; i++ {
		file := &fakeLargeFile{size: 1024}
		header := &multipart.FileHeader{Size: 1024, Filename: "file.epub"}
		_, err := svc.UploadFile(context.Background(), userID, file, header)
		if err != nil {
			t.Fatalf("upload %d: %v", i+1, err)
		}
	}

	// Third upload should fail
	file := &fakeLargeFile{size: 1024}
	header := &multipart.FileHeader{Size: 1024, Filename: "file.epub"}
	_, err := svc.UploadFile(context.Background(), userID, file, header)
	if !errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("third upload error = %v, want ErrQuotaExceeded", err)
	}
}

func TestUploadByteQuota(t *testing.T) {
	// Temporarily reduce the byte quota for this test
	oldQuota := UserQuotaBytes
	UserQuotaBytes = 5 * 1024 // 5 KB
	defer func() { UserQuotaBytes = oldQuota }()

	svc, _, _ := newUploadService()
	userID := svc.store.(*fakeUploadStore).seedUser("test@example.com")

	// Upload a 3 KB file
	file := &fakeLargeFile{size: 3 * 1024}
	header := &multipart.FileHeader{Size: 3 * 1024, Filename: "file1.epub"}
	_, err := svc.UploadFile(context.Background(), userID, file, header)
	if err != nil {
		t.Fatalf("first upload: %v", err)
	}

	// Upload a 2 KB file (total 5 KB, at limit)
	file = &fakeLargeFile{size: 2 * 1024}
	header = &multipart.FileHeader{Size: 2 * 1024, Filename: "file2.epub"}
	_, err = svc.UploadFile(context.Background(), userID, file, header)
	if err != nil {
		t.Fatalf("second upload: %v", err)
	}

	// Third upload (1 KB) would exceed 5 KB quota
	file = &fakeLargeFile{size: 1024}
	header = &multipart.FileHeader{Size: 1024, Filename: "file3.epub"}
	_, err = svc.UploadFile(context.Background(), userID, file, header)
	if !errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("third upload error = %v, want ErrQuotaExceeded", err)
	}
}

func TestUploadExactlyAtLimitSucceeds(t *testing.T) {
	svc, _, st := newUploadService()
	userID := svc.store.(*fakeUploadStore).seedUser("test@example.com")

	// Upload exactly at the max size
	file := &fakeLargeFile{size: MaxUploadBytes}
	header := &multipart.FileHeader{Size: MaxUploadBytes, Filename: "exact.epub"}
	url, err := svc.UploadFile(context.Background(), userID, file, header)
	if err != nil {
		t.Fatalf("upload at max size: %v", err)
	}
	if url == "" {
		t.Error("returned empty URL")
	}

	st.mu.Lock()
	defer st.mu.Unlock()
	if len(st.objects[userID]) != 1 {
		t.Error("object not stored")
	}
}

func TestUploadConcurrentAtBoundary(t *testing.T) {
	// Set small limits to make the race detectable
	oldMaxFiles := UserMaxFiles
	UserMaxFiles = 1
	defer func() { UserMaxFiles = oldMaxFiles }()

	svc, _, st := newUploadService()
	userID := svc.store.(*fakeUploadStore).seedUser("test@example.com")

	// Two concurrent uploads for the same user; only one should succeed
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			file := &fakeLargeFile{size: 1024}
			header := &multipart.FileHeader{Size: 1024, Filename: "file.epub"}
			_, err := svc.UploadFile(context.Background(), userID, file, header)
			results <- err
		}()
	}
	wg.Wait()
	close(results)

	successCount := 0
	for err := range results {
		if err == nil {
			successCount++
		} else if !errors.Is(err, ErrQuotaExceeded) {
			t.Errorf("unexpected error: %v", err)
		}
	}
	if successCount != 1 {
		t.Errorf("exactly one upload should succeed, got %d", successCount)
	}

	st.mu.Lock()
	defer st.mu.Unlock()
	if len(st.objects[userID]) != 1 {
		t.Errorf("exactly one object should be stored, got %d", len(st.objects[userID]))
	}
}

// fakeLargeFile implements multipart.File with a known size.
type fakeLargeFile struct {
	size   int64
	read   int64
	closed bool
}

func (f *fakeLargeFile) Read(p []byte) (int, error) {
	if f.read >= f.size {
		return 0, io.EOF
	}
	n := copy(p, make([]byte, len(p)))
	f.read += int64(n)
	return n, nil
}

func (f *fakeLargeFile) Seek(offset int64, whence int) (int64, error) {
	var newPos int64
	switch whence {
	case io.SeekStart:
		newPos = offset
	case io.SeekCurrent:
		newPos = f.read + offset
	case io.SeekEnd:
		newPos = f.size + offset
	}
	if newPos < 0 {
		newPos = 0
	}
	if newPos > f.size {
		newPos = f.size
	}
	f.read = newPos
	return f.read, nil
}

func (f *fakeLargeFile) Close() error {
	f.closed = true
	return nil
}

func (f *fakeLargeFile) ReadAt(p []byte, off int64) (int, error) {
	if off >= f.size {
		return 0, io.EOF
	}
	n := copy(p, make([]byte, len(p)))
	return n, nil
}
