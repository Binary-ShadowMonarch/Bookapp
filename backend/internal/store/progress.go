package store

import (
	"context"
	"database/sql"
	"errors"
)

// GetReadingProgress returns the saved progress for a user's book.
// If no row exists it returns 0 and "" with a nil error.
func (p *PostgresStore) GetReadingProgress(ctx context.Context, userID int, bookID string) (progress int, location string, err error) {
	err = p.db.QueryRowContext(ctx, `
		SELECT progress, location FROM reading_progress
		WHERE user_id = $1 AND book_id = $2
	`, userID, bookID).Scan(&progress, &location)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, "", nil
	}
	if err != nil {
		return 0, "", err
	}
	return progress, location, nil
}

// SaveReadingProgress upserts the progress for a user's book.
func (p *PostgresStore) SaveReadingProgress(ctx context.Context, userID int, bookID string, progress int, location string) error {
	_, err := p.db.ExecContext(ctx, `
		INSERT INTO reading_progress (user_id, book_id, progress, location, updated_at)
		VALUES ($1, $2, $3, $4, NOW())
		ON CONFLICT (user_id, book_id) DO UPDATE
		SET progress = EXCLUDED.progress,
		    location = EXCLUDED.location,
		    updated_at = NOW()
	`, userID, bookID, progress, location)
	return err
}

// DeleteReadingProgress removes saved progress for a user's book.
func (p *PostgresStore) DeleteReadingProgress(ctx context.Context, userID int, bookID string) error {
	_, err := p.db.ExecContext(ctx, `
		DELETE FROM reading_progress WHERE user_id = $1 AND book_id = $2
	`, userID, bookID)
	return err
}
