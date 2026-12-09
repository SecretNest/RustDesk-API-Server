package server

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"log/slog"

	"github.com/SecretNest/RustDesk-API-Server/internal/auth"
	"github.com/SecretNest/RustDesk-API-Server/internal/store"
)

// Bootstrap creates the first administrator when the database has no users.
// With an empty password it generates one and logs it once.
func Bootstrap(ctx context.Context, st *store.Store, name, password string, log *slog.Logger) error {
	n, err := st.CountUsers(ctx)
	if err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	if !validUserName(name) {
		return fmt.Errorf("initial admin user name %q is invalid: use 1 to 64 letters, digits, and . _ @ -", name)
	}
	generated := password == ""
	if generated {
		var b [15]byte
		if _, err := rand.Read(b[:]); err != nil {
			return err
		}
		password = base64.RawURLEncoding.EncodeToString(b[:])
	}
	if err := auth.ValidatePassword(password); err != nil {
		return fmt.Errorf("initial admin password: %w", err)
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		return err
	}
	if _, err := st.CreateUser(ctx, name, hash, true); err != nil {
		return err
	}
	if generated {
		log.Warn("created the initial administrator with a generated password; change it after logging in",
			"username", name, "password", password)
	} else {
		log.Info("created the initial administrator", "username", name)
	}
	return nil
}
