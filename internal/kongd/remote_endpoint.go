package kongd

import (
	"errors"
	"net/url"
)

var ErrInvalidRemoteEndpoint = errors.New("invalid remote Kong server address")

// ValidateRemoteEndpoint checks the direct network transports supported on mobile.
func ValidateRemoteEndpoint(endpoint string) error {
	u, err := url.Parse(endpoint)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return ErrInvalidRemoteEndpoint
	}
	switch u.Scheme {
	case "https", "wss", "http", "ws", "tcp":
		return nil
	default:
		return ErrInvalidRemoteEndpoint
	}
}
