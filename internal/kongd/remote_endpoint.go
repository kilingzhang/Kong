package kongd

import (
	"errors"
	"net/url"
	"strings"
)

var ErrInvalidRemoteEndpoint = errors.New("invalid remote Kong server address")

// FormatP2PEndpoint converts a host ID ("hostid:<hex>") into a canonical "p2p://<hex>" URI.
func FormatP2PEndpoint(hostID string) string {
	id := strings.TrimSpace(hostID)
	id = strings.TrimPrefix(id, "hostid:")
	if id == "" {
		return ""
	}
	return "p2p://" + id
}

// ParseP2PEndpoint extracts the canonical "hostid:<hex>" from a "p2p://..." endpoint.
func ParseP2PEndpoint(endpoint string) (string, bool) {
	ep := strings.TrimSpace(endpoint)
	if !strings.HasPrefix(ep, "p2p://") {
		return "", false
	}
	rest := strings.TrimRight(strings.TrimSpace(strings.TrimPrefix(ep, "p2p://")), "/")
	if rest == "" || strings.ContainsAny(rest, " /?#") {
		return "", false
	}
	if strings.HasPrefix(rest, "hostid:") {
		return rest, true
	}
	return "hostid:" + rest, true
}

// ValidateRemoteEndpoint checks the direct network transports supported on mobile and desktop.
func ValidateRemoteEndpoint(endpoint string) error {
	if _, ok := ParseP2PEndpoint(endpoint); ok {
		return nil
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return ErrInvalidRemoteEndpoint
	}
	switch u.Scheme {
	case "https", "wss", "http", "ws", "tcp", "quic":
		return nil
	default:
		return ErrInvalidRemoteEndpoint
	}
}
