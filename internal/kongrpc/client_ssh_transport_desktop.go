//go:build !ios && !android

package kongrpc

import (
	"kong/internal/transport/meshconn"
	"kong/internal/transport/sshtunnel"
)

type clientSSHOptions = sshtunnel.Options

// newSSHLink returns the link to the server reached by ep (ssh://user@host):
// one private OpenSSH session, one SSH channel per stream.
func newSSHLink(opts ClientOptions, ep string) (meshconn.Link, error) {
	var t sshtunnel.Options
	if opts.SSHOptions != nil {
		t = *opts.SSHOptions
	}
	t.Endpoint = ep
	if t.HostLabel == "" {
		t.HostLabel = opts.HostLabel
	}
	if t.SSHAgent == "" {
		t.SSHAgent = opts.SSHAgent
	}
	if t.AskpassHandler == nil {
		t.AskpassHandler = opts.AskpassHandler
	}
	return meshconn.SSHLink(t), nil
}

// SSHTunnelMode reports how the SSH link reaches the remote server's socket
// ("forward" or "dial-stdio"), or "" while no SSH session is open.
func (c *Client) SSHTunnelMode() string {
	l := c.currentLink()
	if l == nil {
		return ""
	}
	return meshconn.SSHLinkMode(l)
}
