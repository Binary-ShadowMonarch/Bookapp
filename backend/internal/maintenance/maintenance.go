// Package maintenance runs periodic background cleanup jobs.
package maintenance

import (
	"context"
	"time"
)

// ExpiredDeleter removes expired rows and reports how many of each it deleted.
type ExpiredDeleter interface {
	DeleteExpired(ctx context.Context) (refreshTokens, emailVerifications int64, err error)
}

// Run calls DeleteExpired once immediately and then every interval until ctx
// is done. Each result (including errors) is passed to onResult. A failed run
// does not stop the loop; the next tick retries.
func Run(ctx context.Context, interval time.Duration, store ExpiredDeleter, onResult func(refreshTokens, emailVerifications int64, err error)) {
	runOnce := func() {
		refreshTokens, emailVerifications, err := store.DeleteExpired(ctx)
		onResult(refreshTokens, emailVerifications, err)
	}

	runOnce()

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			runOnce()
		}
	}
}
