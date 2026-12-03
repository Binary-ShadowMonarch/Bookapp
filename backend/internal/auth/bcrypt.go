package auth

import (
	"golang.org/x/crypto/bcrypt"
	"sync"
)

// BcryptCost is the cost factor for bcrypt hashing.
// Higher cost = more secure but slower. 12 is a good balance for 2026.
const BcryptCost = 12

var (
	dummyHashOnce sync.Once
	dummyHash     string
)

// HashPassword creates a secure hash of a password using bcrypt
// I use this when someone registers to store their password safely
// bcrypt automatically adds salt and is designed to be slow (which is good for security)
func HashPassword(pw string) (string, error) {
	bytes, err := bcrypt.GenerateFromPassword([]byte(pw), BcryptCost)
	return string(bytes), err
}

// CheckPassword compares a plain text password with a hashed password
// I use this during login to check if the password is correct
// returns true if the password matches, false otherwise
func CheckPassword(hashed, pw string) bool {
	err := bcrypt.CompareHashAndPassword([]byte(hashed), []byte(pw))
	return err == nil
}

// dummyBcryptHash returns a bcrypt hash at the current cost for timing
// attacks mitigation when the user doesn't exist. The hash is generated
// once per process lifetime.
func dummyBcryptHash() string {
	dummyHashOnce.Do(func() {
		bytes, _ := bcrypt.GenerateFromPassword([]byte("dummy-password-for-timing"), BcryptCost)
		dummyHash = string(bytes)
	})
	return dummyHash
}
