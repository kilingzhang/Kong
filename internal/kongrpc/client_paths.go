package kongrpc

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// ProductionStateDir returns the user's default Kong state directory,
// ignoring KONG_STATE_DIR overrides.
func ProductionStateDir() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("resolve user config dir: %w", err)
	}
	return filepath.Join(base, "Kong"), nil
}

func DefaultStateDir() (string, error) {
	if v := strings.TrimSpace(os.Getenv(EnvStateDir)); v != "" {
		return filepath.Clean(v), nil
	}
	return ProductionStateDir()
}

// sameStateDir reports whether two state directory paths name the same
// directory, tolerating symlinked spellings of the same path.
func SameStateDir(a, b string) bool {
	ca := filepath.Clean(strings.TrimSpace(a))
	cb := filepath.Clean(strings.TrimSpace(b))
	if ca == "" || cb == "" {
		return false
	}
	if ca == cb {
		return true
	}
	sa, errA := os.Stat(ca)
	sb, errB := os.Stat(cb)
	if errA == nil && errB == nil {
		return os.SameFile(sa, sb)
	}
	ra, errA := filepath.EvalSymlinks(ca)
	rb, errB := filepath.EvalSymlinks(cb)
	return errA == nil && errB == nil && ra == rb
}

// IsIsolatedStateDir reports whether stateDir (or KONG_STATE_DIR when empty)
// points outside the user's production Kong state directory.
func IsIsolatedStateDir(stateDir string) bool {
	dir := strings.TrimSpace(stateDir)
	if dir == "" {
		dir = strings.TrimSpace(os.Getenv(EnvStateDir))
	}
	if dir == "" {
		return false
	}
	prod, err := ProductionStateDir()
	if err != nil {
		return false
	}
	return !SameStateDir(dir, prod)
}

func UnixEndpoint(sockPath string) string {
	clean := filepath.ToSlash(filepath.Clean(sockPath))
	parts := strings.Split(clean, "/")
	for i, part := range parts {
		parts[i] = url.PathEscape(part)
	}
	return "unix://" + strings.Join(parts, "/")
}

func ParseUnixEndpoint(endpoint string) (string, error) {
	if !strings.HasPrefix(endpoint, "unix://") {
		return "", fmt.Errorf("unsupported endpoint %q", endpoint)
	}
	raw := strings.TrimPrefix(endpoint, "unix://")
	decoded, err := url.PathUnescape(raw)
	if err != nil {
		return "", fmt.Errorf("decode endpoint %q: %w", endpoint, err)
	}
	if decoded == "" {
		return "", errors.New("empty unix socket path")
	}
	return filepath.Clean(decoded), nil
}

func EndpointHash(endpoint string) string {
	return Sha256Hex(endpoint)
}

func Sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func WriteFileAtomic(path string, data []byte, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}
