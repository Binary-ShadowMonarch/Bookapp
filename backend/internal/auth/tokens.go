package auth

import (
	"crypto/sha256"
	"encoding/hex"
	"time"
)

// reuseGrace lets two tabs refresh at the same moment without treating the
// second request as token theft. Outside this window, a used token seen again
// means the token leaked.
const reuseGrace = 10 * time.Second

// hashToken returns the hex SHA-256 digest that is stored in the database.
// The raw JWT is never persisted.
func hashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}
