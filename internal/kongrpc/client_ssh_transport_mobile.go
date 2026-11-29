//go:build ios || android

package kongrpc

import (
	"context"
	"errors"
	"net"
)

type clientSSHOptions struct{}
type clientSSHClientState struct{}

func (*Client) dialSSH(context.Context, *net.Dialer) (net.Conn, error) {
	return nil, errors.New("SSH transport is unavailable on mobile")
}

func (*Client) closeSSH()             {}
func (*Client) SSHTunnelMode() string { return "" }
