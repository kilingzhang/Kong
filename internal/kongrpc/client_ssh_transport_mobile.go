//go:build ios || android

package kongrpc

import (
	"errors"

	"kong/internal/transport/meshconn"
)

type clientSSHOptions struct{}

func newSSHLink(ClientOptions, string) (meshconn.Link, error) {
	return nil, errors.New("SSH transport is unavailable on mobile")
}

func (*Client) SSHTunnelMode() string { return "" }
