//go:build !e2e

package creation

import (
	"crypto/rand"
	"errors"
	"fmt"
	"strings"

	"github.com/egoist/mygo"
	"kong/internal/kongproto"
)

const WithE2E = false

// LoadOrCreateHostKey reads (or initializes on first creation promote) the 32-byte
// per-bundle HMAC key stored in the user's macOS Login Keychain.
func LoadOrCreateHostKey(bundleID string) ([]byte, []string, error) {
	acct := strings.TrimSpace(bundleID)
	if acct == "" {
		acct = "app.kong"
	}
	store := mygo.Secrets.Service(kongproto.HostKeyService)
	existing, err := store.Get(acct)
	if err == nil && len(existing) == 32 {
		return existing, nil, nil
	}
	if err != nil && !errors.Is(err, mygo.ErrSecretNotFound) {
		return nil, nil, fmt.Errorf("read host HMAC key from keychain: %w", err)
	}
	key := make([]byte, 32)
	if _, rErr := rand.Read(key); rErr != nil {
		return nil, nil, fmt.Errorf("generate host HMAC key: %w", rErr)
	}
	if sErr := store.Set(acct, key); sErr != nil {
		return nil, nil, fmt.Errorf("store host HMAC key in keychain: %w", sErr)
	}
	return key, nil, nil
}

// RebindHostKey replaces a mismatched keychain HMAC key with key.
func RebindHostKey(bundleID string, key []byte) error {
	if len(key) != 32 {
		return nil
	}
	acct := strings.TrimSpace(bundleID)
	if acct == "" {
		acct = "app.kong"
	}
	store := mygo.Secrets.Service(kongproto.HostKeyService)
	_ = store.Delete(acct)
	return store.Set(acct, key)
}
