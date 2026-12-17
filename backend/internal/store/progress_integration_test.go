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

func TestIntegrationReadingProgress(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL not set")
	}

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
	email1 := fmt.Sprintf("progress-one-%d@example.com", suffix)
	email2 := fmt.Sprintf("progress-two-%d@example.com", suffix)

	insertUser := func(email string) int {
		t.Helper()
		var id int
		if err := db.QueryRowContext(ctx, `
			INSERT INTO users (email, provider, provider_id, hashed_password)
			VALUES ($1, 'local', '', 'x')
			RETURNING id
		`, email).Scan(&id); err != nil {
			t.Fatalf("insert user: %v", err)
		}
		return id
	}
	user1 := insertUser(email1)
	user2 := insertUser(email2)
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM users WHERE id IN ($1, $2)`, user1, user2)
	})

	const bookID = "book.epub"
	progress, location, err := pg.GetReadingProgress(ctx, user1, bookID)
	if err != nil {
		t.Fatalf("initial GetReadingProgress: %v", err)
	}
	if progress != 0 || location != "" {
		t.Fatalf("initial progress = (%d, %q), want (0, \"\")", progress, location)
	}

	if err := pg.SaveReadingProgress(ctx, user1, bookID, 40, "loc-1"); err != nil {
		t.Fatalf("SaveReadingProgress: %v", err)
	}
	progress, location, err = pg.GetReadingProgress(ctx, user1, bookID)
	if err != nil {
		t.Fatalf("GetReadingProgress: %v", err)
	}
	if progress != 40 || location != "loc-1" {
		t.Fatalf("progress = (%d, %q), want (40, \"loc-1\")", progress, location)
	}

	if err := pg.SaveReadingProgress(ctx, user1, bookID, 80, "loc-2"); err != nil {
		t.Fatalf("update SaveReadingProgress: %v", err)
	}
	progress, location, err = pg.GetReadingProgress(ctx, user1, bookID)
	if err != nil {
		t.Fatalf("GetReadingProgress after update: %v", err)
	}
	if progress != 80 || location != "loc-2" {
		t.Fatalf("updated progress = (%d, %q), want (80, \"loc-2\")", progress, location)
	}

	// Same book filename for another user is independent.
	progress, location, err = pg.GetReadingProgress(ctx, user2, bookID)
	if err != nil {
		t.Fatalf("user2 initial GetReadingProgress: %v", err)
	}
	if progress != 0 || location != "" {
		t.Fatalf("user2 initial progress = (%d, %q), want (0, \"\")", progress, location)
	}
	if err := pg.SaveReadingProgress(ctx, user2, bookID, 15, "other"); err != nil {
		t.Fatalf("user2 SaveReadingProgress: %v", err)
	}
	progress, _, err = pg.GetReadingProgress(ctx, user1, bookID)
	if err != nil {
		t.Fatalf("user1 GetReadingProgress after user2 save: %v", err)
	}
	if progress != 80 {
		t.Fatalf("user1 progress changed to %d after user2 save, want 80", progress)
	}

	if err := pg.DeleteReadingProgress(ctx, user1, bookID); err != nil {
		t.Fatalf("DeleteReadingProgress: %v", err)
	}
	progress, location, err = pg.GetReadingProgress(ctx, user1, bookID)
	if err != nil {
		t.Fatalf("GetReadingProgress after delete: %v", err)
	}
	if progress != 0 || location != "" {
		t.Fatalf("progress after delete = (%d, %q), want (0, \"\")", progress, location)
	}
	progress, _, err = pg.GetReadingProgress(ctx, user2, bookID)
	if err != nil {
		t.Fatalf("user2 GetReadingProgress after user1 delete: %v", err)
	}
	if progress != 15 {
		t.Fatalf("user2 progress = %d after user1 delete, want 15", progress)
	}

	// Deleting a user cascades to their progress rows.
	if _, err := db.ExecContext(ctx, `DELETE FROM users WHERE id = $1`, user2); err != nil {
		t.Fatalf("delete user2: %v", err)
	}
	var remaining int
	if err := db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM reading_progress WHERE user_id = $1`, user2).Scan(&remaining); err != nil {
		t.Fatalf("count cascaded progress: %v", err)
	}
	if remaining != 0 {
		t.Fatalf("reading_progress rows remaining for deleted user = %d, want 0", remaining)
	}
}
