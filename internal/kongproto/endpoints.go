package kongproto

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
)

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
