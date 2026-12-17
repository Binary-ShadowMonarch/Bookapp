package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"bookapp/internal/models"

	"github.com/lib/pq"
)

var ErrUserExists = errors.New("user already exists")
var ErrUserNotFound = errors.New("user not found")
var ErrRefreshTokenInvalid = errors.New("refresh token is invalid or already used")
var ErrRefreshTokenNotFound = errors.New("refresh token not found")
var ErrVerificationTooSoon = errors.New("verification code requested too soon")
var ErrVerificationNotFound = errors.New("verification not found")
var ErrTooManyAttempts = errors.New("too many verification attempts")

type PostgresStore struct {
	db *sql.DB
}

func NewPostgresStore(dsn string) (*PostgresStore, error) {
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		return nil, err
	}
	db.SetConnMaxLifetime(time.Minute * 10)
	db.SetMaxOpenConns(10)
	return &PostgresStore{db: db}, nil
}

// Close closes the underlying database connection pool.
func (p *PostgresStore) Close() error {
	if p == nil || p.db == nil {
		return nil
	}
	return p.db.Close()
}

func (p *PostgresStore) Create(u *models.User) error {
	// provider 'local' or 'google', etc.
	_, err := p.db.ExecContext(context.Background(), `
      INSERT INTO users (email, hashed_password, provider, provider_id)
      VALUES ($1, $2, $3, $4)
    `, u.Email, u.HashedPassword, u.Provider, u.ProviderID)
	if pgErr, ok := err.(*pq.Error); ok && pgErr.Code.Name() == "unique_violation" {
		return ErrUserExists
	}
	return err
}

func (p *PostgresStore) FindByEmail(email string) (*models.User, error) {
	row := p.db.QueryRowContext(context.Background(), `
      SELECT id, email, hashed_password, provider, provider_id
      FROM users WHERE email = $1
    `, email)

	u := &models.User{}
	if err := row.Scan(&u.ID, &u.Email, &u.HashedPassword, &u.Provider, &u.ProviderID); err != nil {
		if err == sql.ErrNoRows {
			return nil, ErrUserNotFound
		}
		return nil, err
	}
	return u, nil
}

func (p *PostgresStore) Update(u *models.User) error {
	_, err := p.db.ExecContext(context.Background(), `
      UPDATE users 
      SET hashed_password = $1, provider = $2, provider_id = $3, updated_at = now()
      WHERE email = $4
    `, u.HashedPassword, u.Provider, u.ProviderID, u.Email)
	return err
}

// SaveRefreshToken stores a new refresh token for the user.
// The caller passes the SHA-256 hash of the JWT, never the raw token.
func (p *PostgresStore) SaveRefreshToken(tokenHash string, userID int, expiresAt time.Time) error {
	_, err := p.db.ExecContext(context.Background(), `
		INSERT INTO refresh_tokens (token, user_id, expires_at)
		VALUES ($1, $2, $3)
	`, tokenHash, userID, expiresAt)
	return err
}

// DeleteRefreshToken removes a refresh token (used for logout).
// The caller passes the SHA-256 hash of the JWT, never the raw token.
func (p *PostgresStore) DeleteRefreshToken(tokenHash string) error {
	_, err := p.db.ExecContext(context.Background(), `
		DELETE FROM refresh_tokens WHERE token = $1
	`, tokenHash)
	return err
}

// RotateRefreshToken atomically marks the old token used and stores the new one.
// Two parallel refreshes with the same token cannot both succeed: the second
// UPDATE finds no live row and returns ErrRefreshTokenInvalid.
func (p *PostgresStore) RotateRefreshToken(oldHash, newHash string, newExpiresAt time.Time) (userID int, err error) {
	ctx := context.Background()

	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	err = tx.QueryRowContext(ctx, `
		UPDATE refresh_tokens
		SET used_at = now()
		WHERE token = $1 AND used_at IS NULL AND expires_at > now()
		RETURNING user_id
	`, oldHash).Scan(&userID)
	if err == sql.ErrNoRows {
		return 0, ErrRefreshTokenInvalid
	}
	if err != nil {
		return 0, err
	}

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO refresh_tokens (token, user_id, expires_at)
		VALUES ($1, $2, $3)
	`, newHash, userID, newExpiresAt); err != nil {
		return 0, err
	}

	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return userID, nil
}

// GetRefreshTokenState looks up a token hash so the caller can tell a used
// token (possible replay) from an unknown one.
func (p *PostgresStore) GetRefreshTokenState(tokenHash string) (userID int, usedAt *time.Time, err error) {
	err = p.db.QueryRowContext(context.Background(), `
		SELECT user_id, used_at FROM refresh_tokens WHERE token = $1
	`, tokenHash).Scan(&userID, &usedAt)

	if err == sql.ErrNoRows {
		return 0, nil, ErrRefreshTokenNotFound
	}
	if err != nil {
		return 0, nil, err
	}
	return userID, usedAt, nil
}

// FindByID retrieves a user by their primary key.
func (p *PostgresStore) FindByID(id int) (*models.User, error) {
	row := p.db.QueryRowContext(context.Background(), `
		SELECT id, email, hashed_password, provider, provider_id
		FROM users WHERE id = $1
	`, id)

	u := &models.User{}
	if err := row.Scan(&u.ID, &u.Email, &u.HashedPassword, &u.Provider, &u.ProviderID); err != nil {
		if err == sql.ErrNoRows {
			return nil, ErrUserNotFound
		}
		return nil, err
	}
	return u, nil
}

// SaveVerification stores a pending signup. A second request for the same
// email within 60 seconds is refused so the endpoint cannot be used to spam.
func (p *PostgresStore) SaveVerification(email, hashedPw, code string, expires time.Time) error {
	res, err := p.db.ExecContext(context.Background(), `
    INSERT INTO email_verifications (email, hashed_password, code, expires_at)
    VALUES ($1,$2,$3,$4)
    ON CONFLICT (email) DO UPDATE
      SET hashed_password = excluded.hashed_password,
          code = excluded.code,
          expires_at = excluded.expires_at,
          created_at = now(),
          attempts = 0
      WHERE email_verifications.created_at < now() - interval '60 seconds'
  `, email, hashedPw, code, expires)
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrVerificationTooSoon
	}
	return nil
}

// ConsumeVerificationAttempt atomically counts a guess against the pending
// signup and returns its data. It allows at most max attempts per code.
func (p *PostgresStore) ConsumeVerificationAttempt(email string, max int) (hashedPw, code string, err error) {
	ctx := context.Background()

	err = p.db.QueryRowContext(ctx, `
    UPDATE email_verifications SET attempts = attempts + 1
    WHERE email = $1 AND expires_at > now() AND attempts < $2
    RETURNING hashed_password, code
  `, email, max).Scan(&hashedPw, &code)
	if err == nil {
		return hashedPw, code, nil
	}
	if err != sql.ErrNoRows {
		return "", "", err
	}

	// no row was updated: either the code expired/does not exist, or the
	// attempt cap was hit. Tell them apart so the handler can send a 429.
	var attempts int
	err = p.db.QueryRowContext(ctx, `
    SELECT attempts FROM email_verifications
    WHERE email = $1 AND expires_at > now()
  `, email).Scan(&attempts)
	if err == sql.ErrNoRows {
		return "", "", ErrVerificationNotFound
	}
	if err != nil {
		return "", "", err
	}
	if attempts >= max {
		return "", "", ErrTooManyAttempts
	}
	return "", "", ErrVerificationNotFound
}

// DeleteVerification deletes after successful verify.
func (p *PostgresStore) DeleteVerification(email string) error {
	_, err := p.db.ExecContext(context.Background(), `
    DELETE FROM email_verifications WHERE email=$1
  `, email)
	return err
}

func (p *PostgresStore) DeleteAllRefreshTokensForUser(userID int) error {
	_, err := p.db.ExecContext(context.Background(),
		`DELETE FROM refresh_tokens WHERE user_id = $1`, userID)
	return err
}

// DeleteExpired removes expired refresh tokens and email verifications.
// It returns how many rows of each table were deleted.
func (p *PostgresStore) DeleteExpired(ctx context.Context) (refreshTokens, emailVerifications int64, err error) {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.ExecContext(ctx, `DELETE FROM refresh_tokens WHERE expires_at < now()`)
	if err != nil {
		return 0, 0, err
	}
	refreshTokens, err = res.RowsAffected()
	if err != nil {
		return 0, 0, err
	}

	res, err = tx.ExecContext(ctx, `DELETE FROM email_verifications WHERE expires_at < now()`)
	if err != nil {
		return 0, 0, err
	}
	emailVerifications, err = res.RowsAffected()
	if err != nil {
		return 0, 0, err
	}

	if err := tx.Commit(); err != nil {
		return 0, 0, err
	}
	return refreshTokens, emailVerifications, nil
}
