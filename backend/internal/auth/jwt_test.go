package auth

import (
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v4"
)

const testJWTSecret = "test-secret-test-secret-test-secret"

const testEmail = "test@example.com"

// signTestToken builds a token directly so the tests can get the details wrong
// on purpose (wrong type, missing exp, wrong algorithm, ...).
func signTestToken(t *testing.T, tokenType string, expiresAt *jwt.NumericDate, method jwt.SigningMethod, secret interface{}) string {
	t.Helper()

	claims := &Claims{
		Email: testEmail,
		Type:  tokenType,
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: expiresAt,
		},
	}

	signed, err := jwt.NewWithClaims(method, claims).SignedString(secret)
	if err != nil {
		t.Fatalf("signing test token: %v", err)
	}
	return signed
}

func TestParseToken(t *testing.T) {
	t.Setenv("JWT_SECRET", testJWTSecret)

	future := jwt.NewNumericDate(time.Now().Add(time.Hour))
	past := jwt.NewNumericDate(time.Now().Add(-time.Hour))
	wrongSecret := testJWTSecret + "-wrong"

	tests := []struct {
		name     string
		token    string
		wantType string
		wantOK   bool
	}{
		{
			name:     "access accepted as access",
			token:    signTestToken(t, TokenTypeAccess, future, jwt.SigningMethodHS256, []byte(testJWTSecret)),
			wantType: TokenTypeAccess,
			wantOK:   true,
		},
		{
			name:     "refresh accepted as refresh",
			token:    signTestToken(t, TokenTypeRefresh, future, jwt.SigningMethodHS256, []byte(testJWTSecret)),
			wantType: TokenTypeRefresh,
			wantOK:   true,
		},
		{
			name:     "refresh rejected as access",
			token:    signTestToken(t, TokenTypeRefresh, future, jwt.SigningMethodHS256, []byte(testJWTSecret)),
			wantType: TokenTypeAccess,
		},
		{
			name:     "access rejected as refresh",
			token:    signTestToken(t, TokenTypeAccess, future, jwt.SigningMethodHS256, []byte(testJWTSecret)),
			wantType: TokenTypeRefresh,
		},
		{
			name:     "expired rejected",
			token:    signTestToken(t, TokenTypeAccess, past, jwt.SigningMethodHS256, []byte(testJWTSecret)),
			wantType: TokenTypeAccess,
		},
		{
			name:     "wrong secret rejected",
			token:    signTestToken(t, TokenTypeAccess, future, jwt.SigningMethodHS256, []byte(wrongSecret)),
			wantType: TokenTypeAccess,
		},
		{
			name:     "HS512 rejected",
			token:    signTestToken(t, TokenTypeAccess, future, jwt.SigningMethodHS512, []byte(testJWTSecret)),
			wantType: TokenTypeAccess,
		},
		{
			name:     "alg none rejected",
			token:    signTestToken(t, TokenTypeAccess, future, jwt.SigningMethodNone, jwt.UnsafeAllowNoneSignatureType),
			wantType: TokenTypeAccess,
		},
		{
			name:     "missing typ rejected",
			token:    signTestToken(t, "", future, jwt.SigningMethodHS256, []byte(testJWTSecret)),
			wantType: TokenTypeAccess,
		},
		{
			name:     "missing exp rejected",
			token:    signTestToken(t, TokenTypeAccess, nil, jwt.SigningMethodHS256, []byte(testJWTSecret)),
			wantType: TokenTypeAccess,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			claims, err := ParseToken(tt.token, tt.wantType)

			if !tt.wantOK {
				if err == nil {
					t.Fatalf("ParseToken() error = nil, want an error")
				}
				return
			}

			if err != nil {
				t.Fatalf("ParseToken() error = %v, want nil", err)
			}
			if claims.Email != testEmail {
				t.Errorf("ParseToken() email = %q, want %q", claims.Email, testEmail)
			}
			if claims.Type != tt.wantType {
				t.Errorf("ParseToken() type = %q, want %q", claims.Type, tt.wantType)
			}
		})
	}
}

func TestCreateTokenRoundTrip(t *testing.T) {
	t.Setenv("JWT_SECRET", testJWTSecret)

	token, err := CreateToken(testEmail, 42, TokenTypeAccess, time.Minute)
	if err != nil {
		t.Fatalf("CreateToken() error = %v", err)
	}

	claims, err := ParseToken(token, TokenTypeAccess)
	if err != nil {
		t.Fatalf("ParseToken() error = %v", err)
	}
	if claims.Email != testEmail {
		t.Errorf("email = %q, want %q", claims.Email, testEmail)
	}
	if claims.UserID != 42 {
		t.Errorf("UserID = %d, want 42", claims.UserID)
	}
	if claims.ExpiresAt == nil {
		t.Error("ExpiresAt = nil, want a value")
	}
}
