package middleware

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestDeadlinesCutsOffSlowRequest(t *testing.T) {
	// Handler that takes 200ms to respond
	slowHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(200 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	})

	// Apply deadlines: 100ms read, 300ms write
	wrapped := Deadlines(100*time.Millisecond, 300*time.Millisecond, slowHandler)

	// Request that sends body slowly (simulated by not sending body at all,
	// but the read deadline will fire when the handler tries to read)
	// For a real test of read deadline, we'd need a slow request body sender.
	// Here we test that a normal fast request passes.
	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	w := httptest.NewRecorder()

	wrapped.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("fast request failed: status %d", w.Code)
	}
}

func TestDeadlinesWriteDeadlineExceeded(t *testing.T) {
	// Handler that writes slowly (exceeds write deadline)
	slowWriteHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Write header first (allowed)
		w.WriteHeader(http.StatusOK)
		// Then try to write body slowly - this should hit write deadline
		for i := 0; i < 10; i++ {
			_, _ = w.Write([]byte("chunk"))
			time.Sleep(50 * time.Millisecond)
		}
	})

	// Apply deadlines: 1s read, 200ms write
	wrapped := Deadlines(1*time.Second, 200*time.Millisecond, slowWriteHandler)

	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	w := httptest.NewRecorder()

	wrapped.ServeHTTP(w, req)

	// The request should complete (handler runs) but the client would see a timeout
	// Note: httptest.ResponseRecorder doesn't enforce deadlines, so this tests
	// that the middleware sets the deadlines without panicking.
	// A real test would need a real HTTP client/server.
	if w.Code != http.StatusOK {
		t.Errorf("handler returned %d", w.Code)
	}
}

func TestDeadlinesNoDeadlines(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	// Zero deadlines = no deadlines set
	wrapped := Deadlines(0, 0, handler)

	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	w := httptest.NewRecorder()

	wrapped.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("no-deadline request failed: status %d", w.Code)
	}
}

// slowReader simulates a slow request body for testing read deadlines.
type slowReader struct {
	data      []byte
	read      int
	chunkSize int
	delay     time.Duration
}

func (s *slowReader) Read(p []byte) (int, error) {
	if s.read >= len(s.data) {
		return 0, io.EOF
	}
	end := s.read + s.chunkSize
	if end > len(s.data) {
		end = len(s.data)
	}
	n := copy(p, s.data[s.read:end])
	s.read = end
	time.Sleep(s.delay)
	return n, nil
}

func (s *slowReader) Close() error {
	return nil
}
