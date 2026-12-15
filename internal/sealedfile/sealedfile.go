//go:build !ios && !android

// Package sealedfile keeps a small document in an encrypted file. The key is
// in the system's key store, so a copy of the file alone tells nothing.
package sealedfile

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/egoist/mygo"
	"kong/internal/pathfmt"
)

const (
	keyService = "app.kong.bots"
	keyName    = "sealed-files"
	keyFile    = "sealed-files.key"
	keySize    = 32
)

// ErrUnreadable reports a file whose key is gone or that was changed.
var ErrUnreadable = errors.New("the encrypted file cannot be read on this computer")

// Keys finds the key of the sealed files in one state folder.
type Keys struct {
	stateDir string
	mu       sync.Mutex
	key      []byte
}

// NewKeys returns the key of stateDir. The user's own state folder keeps it
// in the system's key store. Any other, and a system without a store, keeps
// it in a file only the user can read.
func NewKeys(stateDir string) *Keys { return &Keys{stateDir: stateDir} }

func (k *Keys) get() ([]byte, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.key != nil {
		return k.key, nil
	}
	key, err := k.load()
	if err != nil {
		return nil, err
	}
	k.key = key
	return key, nil
}

func (k *Keys) load() ([]byte, error) {
	path := filepath.Join(k.stateDir, "bots", keyFile)
	if raw, err := os.ReadFile(path); err == nil && len(raw) == keySize {
		return raw, nil
	}
	store := mygo.Secrets.Service(keyService)
	useStore := !pathfmt.IsIsolatedStateDir(k.stateDir)
	if useStore {
		raw, err := store.Get(keyName)
		switch {
		case err == nil && len(raw) == keySize:
			return raw, nil
		case errors.Is(err, errors.ErrUnsupported):
			useStore = false
		case err != nil && !errors.Is(err, mygo.ErrSecretNotFound):
			// A locked store is not a missing key: a new one would lose every file.
			return nil, fmt.Errorf("read the key from the system's key store: %w", err)
		}
	}
	raw := make([]byte, keySize)
	if _, err := rand.Read(raw); err != nil {
		return nil, err
	}
	if useStore {
		if err := store.Set(keyName, raw); err != nil {
			return nil, fmt.Errorf("save the key in the system's key store: %w", err)
		}
		return raw, nil
	}
	if err := pathfmt.WriteFileAtomic(path, raw, 0o600); err != nil {
		return nil, err
	}
	return raw, nil
}

// File is one encrypted document.
type File struct {
	path string
	keys *Keys
}

// Open names the file. Nothing is read yet.
func Open(path string, keys *Keys) *File { return &File{path: path, keys: keys} }

// Load reads the document into v. A file that does not exist leaves v as it
// is. ErrUnreadable means the content is lost.
func (f *File) Load(v any) error {
	sealed, err := os.ReadFile(f.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	aead, err := f.aead()
	if err != nil {
		return err
	}
	if len(sealed) < aead.NonceSize() {
		return ErrUnreadable
	}
	raw, err := aead.Open(nil, sealed[:aead.NonceSize()], sealed[aead.NonceSize():], []byte(filepath.Base(f.path)))
	if err != nil {
		return ErrUnreadable
	}
	return json.Unmarshal(raw, v)
}

// Save replaces the document with v.
func (f *File) Save(v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	aead, err := f.aead()
	if err != nil {
		return err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return err
	}
	return pathfmt.WriteFileAtomic(f.path, aead.Seal(nonce, nonce, raw, []byte(filepath.Base(f.path))), 0o600)
}

// SetAside renames a file that cannot be read, so a new one can start.
func (f *File) SetAside() error { return os.Rename(f.path, f.path+".unreadable") }

func (f *File) aead() (cipher.AEAD, error) {
	key, err := f.keys.get()
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}
