//go:build e2e

package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/egoist/mygo"
	"kong/internal/kongproto"
)

const (
	creationTestHostKeyEnv = "KONG_CREATION_TEST_HOST_KEY_HEX"
	creationWithE2E        = true
)

// loadOrCreateCreationHostKey supports an isolated test hex key env var in E2E builds (for locked
// headless SSH sessions) while preserving standard Login Keychain operation when unset.
func loadOrCreateCreationHostKey(bundleID string) ([]byte, []string, error) {
	if hexEnv := strings.TrimSpace(os.Getenv(creationTestHostKeyEnv)); hexEnv != "" {
		raw, err := hex.DecodeString(hexEnv)
		if err != nil || len(raw) != 32 {
			return nil, nil, fmt.Errorf("invalid %s: expected 64 hex chars", creationTestHostKeyEnv)
		}
		return raw, []string{creationTestHostKeyEnv + "=" + hexEnv}, nil
	}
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
	if len(key) != 32 || strings.TrimSpace(os.Getenv(creationTestHostKeyEnv)) != "" {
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
