package maintenance

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

type result struct {
	refreshTokens      int64
	emailVerifications int64
	err                error
}

type fakeDeleter struct {
	mu       sync.Mutex
	refresh  int64
	verify   int64
	err      error
	failOnce bool
	calls    int
}

func (f *fakeDeleter) DeleteExpired(ctx context.Context) (int64, int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.failOnce && f.calls == 1 {
		return 0, 0, errors.New("boom")
	}
	return f.refresh, f.verify, f.err
}

func startRun(t *testing.T, interval time.Duration, store ExpiredDeleter) (<-chan result, context.CancelFunc, <-chan struct{}) {
	t.Helper()
	results := make(chan result, 32)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		Run(ctx, interval, store, func(refreshTokens, emailVerifications int64, err error) {
			results <- result{refreshTokens, emailVerifications, err}
		})
	}()
	return results, cancel, done
}

func waitResult(t *testing.T, results <-chan result) result {
	t.Helper()
	select {
	case r := <-results:
		return r
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for cleanup run")
		return result{}
	}
}

func stopRun(t *testing.T, cancel context.CancelFunc, done <-chan struct{}) {
	t.Helper()
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return after context cancellation")
	}
}

func TestRunCallsImmediatelyAndOnInterval(t *testing.T) {
	fake := &fakeDeleter{refresh: 2, verify: 3}
	results, cancel, done := startRun(t, 5*time.Millisecond, fake)

	for i := 0; i < 3; i++ {
		r := waitResult(t, results)
		if r.err != nil {
			t.Fatalf("run %d error: %v", i, r.err)
		}
		if r.refreshTokens != 2 || r.emailVerifications != 3 {
			t.Fatalf("run %d counts = (%d, %d), want (2, 3)",
				i, r.refreshTokens, r.emailVerifications)
		}
	}

	stopRun(t, cancel, done)
}

func TestRunContinuesAfterError(t *testing.T) {
	fake := &fakeDeleter{refresh: 1, verify: 1, failOnce: true}
	results, cancel, done := startRun(t, 5*time.Millisecond, fake)

	first := waitResult(t, results)
	if first.err == nil {
		t.Fatal("first run: want error, got nil")
	}

	second := waitResult(t, results)
	if second.err != nil {
		t.Fatalf("second run error: %v", second.err)
	}
	if second.refreshTokens != 1 || second.emailVerifications != 1 {
		t.Fatalf("second run counts = (%d, %d), want (1, 1)",
			second.refreshTokens, second.emailVerifications)
	}

	stopRun(t, cancel, done)
}
