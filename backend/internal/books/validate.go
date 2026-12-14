package books

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"path/filepath"
	"strings"
)

// ErrInvalidBookFormat is returned when a file doesn't match the expected format.
var ErrInvalidBookFormat = errors.New("invalid book file format")

// ErrUnsupportedFormat is returned when the file extension is not allowed.
var ErrUnsupportedFormat = errors.New("unsupported file format")

// AllowedExtensions maps file extensions to their content types.
// Only these extensions are accepted for upload.
var AllowedExtensions = map[string]string{
	".epub": "application/epub+zip",
	".pdf":  "application/pdf",
}

// ValidateExtension checks if the file extension is allowed.
// Returns the canonical content type for the extension.
func ValidateExtension(filename string) (string, error) {
	ext := strings.ToLower(filepath.Ext(filename))
	contentType, ok := AllowedExtensions[ext]
	if !ok {
		return "", fmt.Errorf("%w: %s", ErrUnsupportedFormat, ext)
	}
	return contentType, nil
}

// ValidateBookContent validates the actual file content against its extension.
// The file must implement io.ReaderAt and io.Seeker (multipart.File does).
func ValidateBookContent(file multipart.File, header *multipart.FileHeader, contentType string) error {
	ext := strings.ToLower(filepath.Ext(header.Filename))

	switch ext {
	case ".epub":
		return validateEPUB(file, header.Size)
	case ".pdf":
		return validatePDF(file)
	default:
		// Should not happen if ValidateExtension passed
		return fmt.Errorf("%w: %s", ErrUnsupportedFormat, ext)
	}
}

// validateEPUB checks that the file is a valid EPUB (ZIP with META-INF/container.xml).
// It reads only the central directory, so nothing is decompressed.
// The file must be seeked back to start before the caller uses it.
func validateEPUB(file multipart.File, size int64) error {
	// multipart.File implements io.ReaderAt and io.Seeker
	readerAt, ok := file.(io.ReaderAt)
	if !ok {
		return errors.New("file does not support random access")
	}

	zr, err := zip.NewReader(readerAt, size)
	if err != nil {
		return fmt.Errorf("not a valid ZIP archive: %w", err)
	}

	// EPUB must contain META-INF/container.xml
	found := false
	for _, f := range zr.File {
		if f.Name == "META-INF/container.xml" {
			found = true
			break
		}
	}
	if !found {
		return errors.New("missing META-INF/container.xml (not an EPUB)")
	}

	// Safety: limit number of entries to avoid zip bombs
	if len(zr.File) > 10000 {
		return errors.New("too many entries in archive")
	}

	// Seek back to start for the caller
	_, err = file.Seek(0, io.SeekStart)
	return err
}

// validatePDF checks that the file starts with %PDF-.
func validatePDF(file multipart.File) error {
	header := make([]byte, 5)
	n, err := file.Read(header)
	if err != nil && err != io.EOF {
		return err
	}
	if n < 5 {
		return errors.New("file too small to be a PDF")
	}
	if !bytes.Equal(header, []byte("%PDF-")) {
		return errors.New("missing PDF magic bytes")
	}
	// Seek back to start
	_, err = file.Seek(0, io.SeekStart)
	return err
}
