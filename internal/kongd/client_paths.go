package kongd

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

func DefaultStateDir() (string, error) {
	if v := strings.TrimSpace(os.Getenv(EnvStateDir)); v != "" {
		return filepath.Clean(v), nil
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("resolve user config dir: %w", err)
	}
	return filepath.Join(base, "Kong"), nil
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
	return sha256Hex(endpoint)
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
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
