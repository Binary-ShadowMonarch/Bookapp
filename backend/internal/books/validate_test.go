package books

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"strings"
	"testing"
)

// memoryFile adapts bytes.Reader to multipart.File for validation tests.
type memoryFile struct {
	*bytes.Reader
}

func (f *memoryFile) Close() error { return nil }

func newValidationInput(t *testing.T, name string, data []byte) (multipart.File, *multipart.FileHeader) {
	t.Helper()
	return &memoryFile{bytes.NewReader(data)}, &multipart.FileHeader{
		Filename: name,
		Size:     int64(len(data)),
	}
}

// buildEPUB creates a ZIP archive. When withContainer is true it includes the
// required META-INF/container.xml entry; extraEntries adds empty entries used
// to exercise the entry-count cap.
func buildEPUB(t *testing.T, withContainer bool, extraEntries int) []byte {
	t.Helper()

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	create := func(name string) {
		t.Helper()
		hdr := &zip.FileHeader{Name: name, Method: zip.Store}
		if _, err := zw.CreateHeader(hdr); err != nil {
			t.Fatalf("create zip entry %s: %v", name, err)
		}
	}

	if withContainer {
		w, err := zw.Create("META-INF/container.xml")
		if err != nil {
			t.Fatalf("create container.xml: %v", err)
		}
		if _, err := w.Write([]byte(`<?xml version="1.0"?><container version="1.0"/>`)); err != nil {
			t.Fatalf("write container.xml: %v", err)
		}
	}
	for i := 0; i < extraEntries; i++ {
		create(fmt.Sprintf("OEBPS/entry-%d.txt", i))
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
	return buf.Bytes()
}

func TestValidateExtension(t *testing.T) {
	tests := []struct {
		name     string
		filename string
		want     string
		wantErr  bool
	}{
		{name: "epub", filename: "book.epub", want: "application/epub+zip"},
		{name: "pdf", filename: "book.pdf", want: "application/pdf"},
		{name: "uppercase extension", filename: "book.PDF", want: "application/pdf"},
		{name: "unsupported text", filename: "notes.txt", wantErr: true},
		{name: "no extension", filename: "book", wantErr: true},
		{name: "double extension uses last", filename: "book.pdf.exe", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ValidateExtension(tt.filename)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("ValidateExtension(%q) = %q, want error", tt.filename, got)
				}
				if !errors.Is(err, ErrUnsupportedFormat) {
					t.Fatalf("ValidateExtension(%q) error = %v, want ErrUnsupportedFormat", tt.filename, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("ValidateExtension(%q): unexpected error: %v", tt.filename, err)
			}
			if got != tt.want {
				t.Fatalf("ValidateExtension(%q) = %q, want %q", tt.filename, got, tt.want)
			}
		})
	}
}

func TestValidateBookContentValidEPUB(t *testing.T) {
	data := buildEPUB(t, true, 0)
	file, header := newValidationInput(t, "book.epub", data)

	if err := ValidateBookContent(file, header, "application/epub+zip"); err != nil {
		t.Fatalf("ValidateBookContent: unexpected error: %v", err)
	}

	// Validation must rewind the file so the caller can upload from the start.
	pos, err := file.Seek(0, io.SeekCurrent)
	if err != nil {
		t.Fatalf("Seek: %v", err)
	}
	if pos != 0 {
		t.Fatalf("file position after validation = %d, want 0", pos)
	}
}

func TestValidateBookContentRejectsInvalidEPUB(t *testing.T) {
	t.Run("zip without container.xml", func(t *testing.T) {
		file, header := newValidationInput(t, "book.epub", buildEPUB(t, false, 0))
		err := ValidateBookContent(file, header, "application/epub+zip")
		if err == nil || !strings.Contains(err.Error(), "missing META-INF/container.xml") {
			t.Fatalf("error = %v, want missing META-INF/container.xml", err)
		}
	})

	t.Run("html renamed to epub", func(t *testing.T) {
		html := []byte("<!DOCTYPE html><html><body><h1>Not a book</h1></body></html>")
		file, header := newValidationInput(t, "book.epub", html)
		err := ValidateBookContent(file, header, "application/epub+zip")
		if err == nil || !strings.Contains(err.Error(), "not a valid ZIP archive") {
			t.Fatalf("error = %v, want not a valid ZIP archive", err)
		}
	})

	t.Run("entry count cap", func(t *testing.T) {
		data := buildEPUB(t, true, 10000)
		file, header := newValidationInput(t, "book.epub", data)
		err := ValidateBookContent(file, header, "application/epub+zip")
		if err == nil || !strings.Contains(err.Error(), "too many entries in archive") {
			t.Fatalf("error = %v, want too many entries in archive", err)
		}
	})
}

func TestValidateBookContentPDF(t *testing.T) {
	t.Run("valid magic bytes", func(t *testing.T) {
		data := []byte("%PDF-1.7\n1 0 obj\n<<>>\nendobj\n")
		file, header := newValidationInput(t, "book.pdf", data)
		if err := ValidateBookContent(file, header, "application/pdf"); err != nil {
			t.Fatalf("ValidateBookContent: unexpected error: %v", err)
		}
		pos, err := file.Seek(0, io.SeekCurrent)
		if err != nil {
			t.Fatalf("Seek: %v", err)
		}
		if pos != 0 {
			t.Fatalf("file position after validation = %d, want 0", pos)
		}
	})

	t.Run("missing magic bytes", func(t *testing.T) {
		file, header := newValidationInput(t, "book.pdf", []byte("not a pdf file"))
		err := ValidateBookContent(file, header, "application/pdf")
		if err == nil || !strings.Contains(err.Error(), "missing PDF magic bytes") {
			t.Fatalf("error = %v, want missing PDF magic bytes", err)
		}
	})

	t.Run("too small", func(t *testing.T) {
		file, header := newValidationInput(t, "book.pdf", []byte("%PDF"))
		err := ValidateBookContent(file, header, "application/pdf")
		if err == nil || !strings.Contains(err.Error(), "file too small to be a PDF") {
			t.Fatalf("error = %v, want file too small to be a PDF", err)
		}
	})
}

func TestValidateBookContentUnsupportedExtension(t *testing.T) {
	file, header := newValidationInput(t, "notes.txt", []byte("hello"))
	err := ValidateBookContent(file, header, "text/plain")
	if !errors.Is(err, ErrUnsupportedFormat) {
		t.Fatalf("error = %v, want ErrUnsupportedFormat", err)
	}
}
