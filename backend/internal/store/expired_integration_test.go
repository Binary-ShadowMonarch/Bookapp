//go:build integration

package store

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"testing"
	"time"

	"bookapp/internal/migrate"
)

func TestIntegrationDeleteExpired(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL not set")
	}

	// Apply migrations with a short-lived handle; migrate may close it.
	migDB, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	if err := migrate.RunMigrations(migDB); err != nil {
		_ = migDB.Close()
		t.Fatalf("RunMigrations: %v", err)
	}
	_ = migDB.Close()

	db, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	pg, err := NewPostgresStore(dsn)
	if err != nil {
		t.Fatalf("NewPostgresStore: %v", err)
	}
	t.Cleanup(func() { _ = pg.Close() })

	ctx := context.Background()
	suffix := time.Now().UnixNano()
	liveEmail := fmt.Sprintf("cleanup-live-%d@example.com", suffix)
	expiredEmail := fmt.Sprintf("cleanup-expired-%d@example.com", suffix)
	liveToken := fmt.Sprintf("cleanup-live-token-%d", suffix)
	expiredToken := fmt.Sprintf("cleanup-expired-token-%d", suffix)

	var userID int
	err = db.QueryRowContext(ctx, `
		INSERT INTO users (email, provider, provider_id, hashed_password)
		VALUES ($1, 'local', '', 'x')
		RETURNING id
	`, liveEmail).Scan(&userID)
	if err != nil {
		t.Fatalf("insert user: %v", err)
	}
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM users WHERE id = $1`, userID)
		_, _ = db.ExecContext(context.Background(),
			`DELETE FROM email_verifications WHERE email IN ($1, $2)`, liveEmail, expiredEmail)
	})

	now := time.Now()
	_, err = db.ExecContext(ctx, `
		INSERT INTO refresh_tokens (token, user_id, expires_at) VALUES
		($1, $3, $4),
		($2, $3, $5)
	`, expiredToken, liveToken, userID, now.Add(-time.Hour), now.Add(time.Hour))
	if err != nil {
		t.Fatalf("insert refresh tokens: %v", err)
	}

	_, err = db.ExecContext(ctx, `
		INSERT INTO email_verifications (email, hashed_password, code, expires_at) VALUES
		($1, 'x', '111111', $2),
		($3, 'x', '222222', $4)
	`, expiredEmail, now.Add(-time.Hour), liveEmail, now.Add(time.Hour))
	if err != nil {
		t.Fatalf("insert email verifications: %v", err)
	}

	refreshDeleted, verifyDeleted, err := pg.DeleteExpired(ctx)
	if err != nil {
		t.Fatalf("DeleteExpired: %v", err)
	}
	if refreshDeleted < 1 {
		t.Errorf("refresh tokens deleted = %d, want >= 1", refreshDeleted)
	}
	if verifyDeleted < 1 {
		t.Errorf("email verifications deleted = %d, want >= 1", verifyDeleted)
	}

	assertRowCount(t, db, `SELECT COUNT(*) FROM refresh_tokens WHERE token = $1`, expiredToken, 0)
	assertRowCount(t, db, `SELECT COUNT(*) FROM refresh_tokens WHERE token = $1`, liveToken, 1)
	assertRowCount(t, db, `SELECT COUNT(*) FROM email_verifications WHERE email = $1`, expiredEmail, 0)
	assertRowCount(t, db, `SELECT COUNT(*) FROM email_verifications WHERE email = $1`, liveEmail, 1)
}

func assertRowCount(t *testing.T, db *sql.DB, query, arg string, want int) {
	t.Helper()
	var got int
	if err := db.QueryRowContext(context.Background(), query, arg).Scan(&got); err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
	if got != want {
		t.Errorf("query %q (%q) = %d rows, want %d", query, arg, got, want)
	}
}
