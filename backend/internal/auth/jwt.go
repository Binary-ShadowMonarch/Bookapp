// internal/auth/jwt.go

package auth

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/golang-jwt/jwt/v4"
	"github.com/google/uuid"
)

// these are how long my tokens last
// access tokens are short-lived for security, refresh tokens last longer
const (
	AccessTTL  = 15 * time.Minute
	RefreshTTL = 7 * 24 * time.Hour // 7 days
)

// token types keep access and refresh tokens from being interchangeable
const (
	TokenTypeAccess  = "access"
	TokenTypeRefresh = "refresh"
)

// Claims contains the data I store in my JWT tokens
type Claims struct {
	Email  string `json:"email"`
	Type   string `json:"typ"`
	UserID int    `json:"uid"`
	jwt.RegisteredClaims
}

// getJwtSecret gets the secret key from environment variables
// this secret is used to sign and verify JWT tokens
func getJwtSecret() []byte {
	secret := os.Getenv("JWT_SECRET")
	if secret == "" {
		slog.Error("JWT_SECRET is not set")
		os.Exit(1)
	}
	return []byte(secret)
}

// CreateToken creates a new JWT token for a user
// I use this to create both access tokens and refresh tokens
// the tokenType and ttl parameters determine what the token is good for and how long it lasts
func CreateToken(email string, userID int, tokenType string, ttl time.Duration) (string, error) {
	// create the claims (data) that will be stored in the token
	claims := &Claims{
		Email:  email,
		UserID: userID,
		Type:   tokenType,
		RegisteredClaims: jwt.RegisteredClaims{
			ID:        uuid.NewString(), // unique ID for each token
			Subject:   email,
			IssuedAt:  jwt.NewNumericDate(time.Now().UTC()),
			ExpiresAt: jwt.NewNumericDate(time.Now().UTC().Add(ttl)),
		},
	}

	// create and sign the token with my secret key
	tok := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	tokenString, err := tok.SignedString(getJwtSecret())

	if err != nil {
		slog.Error("failed to create JWT token",
			"user_id", userID, "token_type", tokenType, "error", err)
	}

	return tokenString, err
}

// ParseToken verifies and parses a JWT token
// I use this to check if a token is valid, is the expected type, and get the user's email from it
func ParseToken(tokenStr, wantType string) (*Claims, error) {
	// pin the signing algorithm and verify the signature with my secret
	parser := jwt.NewParser(jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}))
	tok, err := parser.ParseWithClaims(tokenStr, &Claims{}, func(token *jwt.Token) (interface{}, error) {
		return getJwtSecret(), nil
	})

	if err != nil || !tok.Valid {
		slog.Debug("jwt token parsing failed", "error", err)
		if err == nil {
			err = errors.New("invalid token")
		}
		return nil, err
	}

	// extract the claims (user data) from the token
	claims, ok := tok.Claims.(*Claims)
	if !ok {
		return nil, errors.New("invalid token claims")
	}

	// a refresh token must never be usable as an access token, or the other way round
	if claims.Type != wantType {
		return nil, fmt.Errorf("unexpected token type %q, want %q", claims.Type, wantType)
	}
	if claims.Email == "" {
		return nil, errors.New("missing email claim")
	}
	// without exp a token would never expire
	if claims.ExpiresAt == nil {
		return nil, errors.New("missing exp claim")
	}

	slog.Debug("jwt token parsed", "user_id", claims.UserID)
	return claims, nil
}
