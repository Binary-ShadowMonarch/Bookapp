package auth

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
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
		file := newFakeEpubFile(1024)
		header := &multipart.FileHeader{Size: file.Size(), Filename: "file.epub"}
		_, err := svc.UploadFile(context.Background(), userID, file, header)
		if err != nil {
			t.Fatalf("upload %d: %v", i+1, err)
		}
	}

	// Third upload should fail
	file := newFakeEpubFile(1024)
	header := &multipart.FileHeader{Size: file.Size(), Filename: "file.epub"}
	_, err := svc.UploadFile(context.Background(), userID, file, header)
	if !errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("third upload error = %v, want ErrQuotaExceeded", err)
	}
}

func TestUploadByteQuota(t *testing.T) {
	// Temporarily reduce the byte quota for this test
	oldQuota := UserQuotaBytes
	defer func() { UserQuotaBytes = oldQuota }()

	svc, _, _ := newUploadService()
	userID := svc.store.(*fakeUploadStore).seedUser("test@example.com")

	// Create files and measure their actual sizes
	file1 := newFakeEpubFile(4 * 1024)
	file2 := newFakeEpubFile(4 * 1024)
	file3 := newFakeEpubFile(4 * 1024)

	// Set quota to exactly file1 + file2 (so file3 exceeds it)
	UserQuotaBytes = file1.Size() + file2.Size()

	// Upload first two files (at quota limit)
	for i, file := range []*fakeEpubFile{file1, file2} {
		header := &multipart.FileHeader{Size: file.Size(), Filename: fmt.Sprintf("file%d.epub", i+1)}
		_, err := svc.UploadFile(context.Background(), userID, file, header)
		if err != nil {
			t.Fatalf("upload %d: %v", i+1, err)
		}
	}

	// Third upload would exceed quota
	header := &multipart.FileHeader{Size: file3.Size(), Filename: "file3.epub"}
	_, err := svc.UploadFile(context.Background(), userID, file3, header)
	if !errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("third upload error = %v, want ErrQuotaExceeded", err)
	}
}

func TestUploadExactlyAtLimitSucceeds(t *testing.T) {
	svc, _, st := newUploadService()
	userID := svc.store.(*fakeUploadStore).seedUser("test@example.com")

	// Upload exactly at the max size
	file := newFakeEpubFile(MaxUploadBytes)
	header := &multipart.FileHeader{Size: file.Size(), Filename: "exact.epub"}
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
			file := newFakeEpubFile(1024)
			header := &multipart.FileHeader{Size: file.Size(), Filename: "file.epub"}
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

// fakeEpubFile creates a minimal valid EPUB (ZIP with META-INF/container.xml)
// of approximately the requested size. The file implements io.Reader, io.ReaderAt,
// io.Seeker, and io.Closer.
type fakeEpubFile struct {
	data []byte
	pos  int64
}

// newFakeEpubFile creates a minimal EPUB with the given approximate size.
// The actual size will be the ZIP overhead plus the container.xml content.
// If size is larger than the base EPUB, padding is added as a dummy file
// inside the ZIP to maintain validity.
func newFakeEpubFile(size int64) *fakeEpubFile {
	// Create a minimal valid EPUB in memory
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)

	// META-INF/container.xml (required for EPUB)
	containerXML := `<?xml version="1.0" encoding="UTF-8"?>
<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container">
  <rootfiles>
    <rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/>
  </rootfiles>
</container>`
	f, _ := zw.Create("META-INF/container.xml")
	f.Write([]byte(containerXML))

	// Add a dummy content.opf to make it more realistic
	contentOPF := `<?xml version="1.0" encoding="UTF-8"?>
<package version="3.0" xmlns="http://www.idpf.org/2007/opf" unique-identifier="pub-id">
  <metadata xmlns:dc="http://purl.org/dc/elements/1.1/">
    <dc:identifier id="pub-id">test-book</dc:identifier>
    <dc:title>Test Book</dc:title>
    <dc:language>en</dc:language>
  </metadata>
  <manifest>
    <item id="content" href="content.xhtml" media-type="application/xhtml+xml"/>
  </manifest>
  <spine>
    <itemref idref="content"/>
  </spine>
</package>`
	f2, _ := zw.Create("OEBPS/content.opf")
	f2.Write([]byte(contentOPF))

	// Add minimal XHTML content
	contentXHTML := `<?xml version="1.0" encoding="UTF-8"?>
<html xmlns="http://www.w3.org/1999/xhtml">
<head><title>Test</title></head>
<body><p>Test content</p></body>
</html>`
	f3, _ := zw.Create("OEBPS/content.xhtml")
	f3.Write([]byte(contentXHTML))

	// If size is larger than base, add a dummy file to pad
	baseSize := int64(1024) // approximate base EPUB size
	if size > baseSize {
		padding := make([]byte, size-baseSize)
		f4, _ := zw.Create("OEBPS/padding.bin")
		f4.Write(padding)
	}

	zw.Close()

	data := buf.Bytes()
	return &fakeEpubFile{data: data}
}

func (f *fakeEpubFile) Read(p []byte) (int, error) {
	if f.pos >= int64(len(f.data)) {
		return 0, io.EOF
	}
	n := copy(p, f.data[f.pos:])
	f.pos += int64(n)
	return n, nil
}

func (f *fakeEpubFile) Seek(offset int64, whence int) (int64, error) {
	var newPos int64
	switch whence {
	case io.SeekStart:
		newPos = offset
	case io.SeekCurrent:
		newPos = f.pos + offset
	case io.SeekEnd:
		newPos = int64(len(f.data)) + offset
	}
	if newPos < 0 {
		newPos = 0
	}
	if newPos > int64(len(f.data)) {
		newPos = int64(len(f.data))
	}
	f.pos = newPos
	return f.pos, nil
}

func (f *fakeEpubFile) Close() error {
	return nil
}

func (f *fakeEpubFile) ReadAt(p []byte, off int64) (int, error) {
	if off >= int64(len(f.data)) {
		return 0, io.EOF
	}
	n := copy(p, f.data[off:])
	return n, nil
}

func (f *fakeEpubFile) Size() int64 {
	return int64(len(f.data))
}

// fakeLargeFile is kept for tests that need files > MaxUploadBytes (oversized).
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
