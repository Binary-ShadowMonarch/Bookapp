//go:build integration

package storage

import (
	"context"
	"errors"
	"os"
	"testing"

	"bookapp/internal/storage"
)

func getEnv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// TestIntegrationSeaweedFS tests the SeaweedFS filer with a real instance.
func TestIntegrationSeaweedFS(t *testing.T) {
	filerURL := os.Getenv("SEAWEEDFS_FILER_URL")
	if filerURL == "" {
		t.Skip("SEAWEEDFS_FILER_URL not set, skipping SeaweedFS integration test")
	}

	s, err := NewSeaweedFSFiler(SeaweedFSConfig{
		FilerURL: filerURL,
		BasePath: getEnv("SEAWEEDFS_BASE_PATH", "/bookapp"),
	})
	if err != nil {
		t.Fatalf("NewSeaweedFSFiler: %v", err)
	}

	ctx := context.Background()
	scope := UserScope(88888) // test user

	// Clean up any existing test objects
	if objects, err := s.List(ctx, scope); err == nil {
		for _, obj := range objects {
			s.Delete(ctx, scope, obj.Key)
		}
	}

	// Put test objects
	testObjects := []struct {
		name     string
		size     int64
		mimeType string
	}{
		{"book1.epub", 1024, "application/epub+zip"},
		{"book2.pdf", 2048, "application/pdf"},
		{"book3.epub", 512, "application/epub+zip"},
	}

	for _, o := range testObjects {
		data := make([]byte, o.size)
		if err := s.Put(ctx, scope, o.name, &zeroReader{data: data}, o.size, o.mimeType); err != nil {
			t.Fatalf("Put %s: %v", o.name, err)
		}
	}

	// List and verify
	objects, err := s.List(ctx, scope)
	if err != nil {
		t.Fatalf("List: %v", err)
	}

	if len(objects) != len(testObjects) {
		t.Errorf("List returned %d objects, want %d", len(objects), len(testObjects))
	}

	for _, o := range testObjects {
		found := false
		for _, obj := range objects {
			if obj.Key == o.name && obj.Size == o.size && obj.ContentType == o.mimeType {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("object %s (size %d, mime %s) not found in listing", o.name, o.size, o.mimeType)
		}
	}

	// Test Stat
	for _, o := range testObjects {
		info, err := s.Stat(ctx, scope, o.name)
		if err != nil {
			t.Fatalf("Stat %s: %v", o.name, err)
		}
		if info.Size != o.size {
			t.Errorf("Stat size = %d, want %d", info.Size, o.size)
		}
		if info.ContentType != o.mimeType {
			t.Errorf("Stat ContentType = %s, want %s", info.ContentType, o.mimeType)
		}
	}

	// Test Get
	for _, o := range testObjects {
		obj, err := s.Get(ctx, scope, o.name)
		if err != nil {
			t.Fatalf("Get %s: %v", o.name, err)
		}
		buf := make([]byte, o.size)
		n, err := obj.Body.Read(buf)
		obj.Body.Close()
		if err != nil && err.Error() != "EOF" {
			t.Fatalf("Read %s: %v", o.name, err)
		}
		if n != int(o.size) {
			t.Errorf("read %d bytes, want %d", n, o.size)
		}
	}

	// Test Delete
	for _, o := range testObjects {
		if err := s.Delete(ctx, scope, o.name); err != nil {
			t.Fatalf("Delete %s: %v", o.name, err)
		}
	}

	// Verify deleted
	objects, err = s.List(ctx, scope)
	if err != nil {
		t.Fatalf("List after delete: %v", err)
	}
	if len(objects) != 0 {
		t.Errorf("expected 0 objects after delete, got %d", len(objects))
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
