package kongproto

import (
	"errors"
	"strings"
)

var ErrInvalidRemoteEndpoint = errors.New("invalid remote Kong server address")

// IsIrohEndpointID reports whether raw is a 64-character hexadecimal Ed25519 Iroh EndpointId.
func IsIrohEndpointID(raw string) bool {
	s := strings.TrimSpace(raw)
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

// FormatIrohP2PEndpoint converts a device key (a 64-hex Iroh EndpointId)
// into its canonical "p2p://<key>" endpoint.
func FormatIrohP2PEndpoint(endpointID string) string {
	id := strings.ToLower(strings.TrimSpace(endpointID))
	if !IsIrohEndpointID(id) {
		return ""
	}
	return "p2p://" + id
}

// ParseP2PEndpoint returns the lowercase device key a "p2p://<key>"
// endpoint names.
func ParseP2PEndpoint(endpoint string) (string, bool) {
	ep := strings.TrimSpace(endpoint)
	if !strings.HasPrefix(ep, "p2p://") {
		return "", false
	}
	rest := strings.TrimRight(strings.TrimSpace(strings.TrimPrefix(ep, "p2p://")), "/")
	if !IsIrohEndpointID(rest) {
		return "", false
	}
	return strings.ToLower(rest), true
}

// ValidateRemoteEndpoint accepts the one endpoint a phone reaches its
// computer on: the computer's device endpoint.
func ValidateRemoteEndpoint(endpoint string) error {
	if _, ok := ParseP2PEndpoint(endpoint); ok {
		return nil
	}
	return ErrInvalidRemoteEndpoint
}
