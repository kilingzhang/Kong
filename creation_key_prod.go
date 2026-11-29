//go:build !e2e

package main

import (
	"crypto/rand"
	"errors"
	"fmt"
	"strings"

	"github.com/egoist/mygo"
	"kong/internal/kongproto"
)

const creationWithE2E = false

// loadOrCreateCreationHostKey reads (or initializes on first creation promote) the 32-byte
// per-bundle HMAC key stored in the user's macOS Login Keychain.
func loadOrCreateCreationHostKey(bundleID string) ([]byte, []string, error) {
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

func rebindCreationHostKey(bundleID string, key []byte) error {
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
