// Package auth holds password, token, and login-throttling helpers.
package auth

import (
	"errors"

	"golang.org/x/crypto/bcrypt"
)

const (
	minPasswordBytes = 8
	maxPasswordBytes = 72 // bcrypt ignores everything past 72 bytes, so longer input is refused.
)

// ValidatePassword returns a user-facing error when pw is not acceptable as a new password.
func ValidatePassword(pw string) error {
	if len(pw) < minPasswordBytes {
		return errors.New("Password must be at least 8 characters")
	}
	if len(pw) > maxPasswordBytes {
		return errors.New("Password must be at most 72 bytes")
	}
	return nil
}

// HashPassword returns a bcrypt hash of pw.
func HashPassword(pw string) (string, error) {
	h, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost)
	return string(h), err
}

// CheckPassword reports whether pw matches hash.
func CheckPassword(hash, pw string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(pw)) == nil
}
