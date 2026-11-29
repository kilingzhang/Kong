//go:build !ios && !android

package kongrpc

import (
	"context"
	"errors"
	"net"
	"sync"

	"kong/internal/transport/sshtunnel"
)

type clientSSHOptions = sshtunnel.Options

type clientSSHClientState struct {
	sshMu     sync.Mutex
	sshTunnel *sshtunnel.Tunnel
}

func (c *Client) dialSSH(ctx context.Context, dialer *net.Dialer) (net.Conn, error) {
	c.sshMu.Lock()
	defer c.sshMu.Unlock()

	c.mu.Lock()
	closed := c.closed
	opts := c.opts
	ep := c.endpoint
	c.mu.Unlock()
	if closed {
		return nil, errors.New("kong client is closed")
	}

	if c.sshTunnel != nil {
		if conn, err := dialer.DialContext(ctx, "unix", c.sshTunnel.LocalSocketPath()); err == nil {
			return conn, nil
		}
		_ = c.sshTunnel.Close()
		c.sshTunnel = nil
	}

	var tOpts sshtunnel.Options
	if opts.SSHOptions != nil {
		tOpts = *opts.SSHOptions
	}
	tOpts.Endpoint = ep
	if tOpts.HostLabel == "" {
		tOpts.HostLabel = opts.HostLabel
	}
	if tOpts.SSHAgent == "" {
		tOpts.SSHAgent = opts.SSHAgent
	}
	if tOpts.AskpassHandler == nil {
		tOpts.AskpassHandler = opts.AskpassHandler
	}

	tun, err := sshtunnel.Open(ctx, tOpts)
	if err != nil {
		return nil, err
	}
	c.sshTunnel = tun
	conn, err := dialer.DialContext(ctx, "unix", tun.LocalSocketPath())
	if err != nil {
		_ = tun.Close()
		c.sshTunnel = nil
		return nil, err
	}
	return conn, nil
}

func (c *Client) closeSSH() {
	c.sshMu.Lock()
	tun := c.sshTunnel
	c.sshTunnel = nil
	c.sshMu.Unlock()
	if tun != nil {
		_ = tun.Close()
	}
}

func (c *Client) SSHTunnelMode() string {
	c.sshMu.Lock()
	defer c.sshMu.Unlock()
	if c.sshTunnel == nil {
		return ""
	}
	return c.sshTunnel.Mode()
}
