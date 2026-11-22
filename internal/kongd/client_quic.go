package kongd

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"strings"

	"kong/internal/irohp2p"
	"kong/internal/kongd/relay"
)

// P2PDialResult holds an established multiplexed Iroh connection or a stream
// dialer (e.g. end-to-end TLS over kong-relay) returned by ClientOptions.P2PDial.
type P2PDialResult struct {
	IrohConn     irohp2p.Conn
	IrohLocalID  string
	IrohRemoteID string
	RawDial      func(ctx context.Context) (net.Conn, error)
	PathKind     string // "p2p" or "relay"
	CloseFn      func()
}

type clientP2PState struct {
	irohConn          irohp2p.Conn
	irohHub           *irohDatagramHub
	irohLocalID       string
	irohRemoteID      string
	p2pRawDial        func(ctx context.Context) (net.Conn, error)
	p2pCloseFn        func()
	resolvedTransport string
}

// irohDatagramHub returns the shared QUIC datagram multiplexer bound to this
// client's active Iroh connection, or nil when not connected over Iroh.
func (c *Client) irohDatagramHub() *irohDatagramHub {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.irohConn == nil {
		return nil
	}
	if c.irohHub == nil {
		c.irohHub = newIrohDatagramHub(c.irohConn)
	}
	return c.irohHub
}

// ResolvedTransport returns "p2p" or "relay" when this Client connected over a p2p:// or relay:// route.
func (c *Client) ResolvedTransport() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.resolvedTransport
}

// IrohPathInfo returns live Iroh path metadata ("direct", "relay", or "mixed" + RTT)
// when this Client is connected over an active Iroh P2P connection.
func (c *Client) IrohPathInfo() (irohp2p.ConnInfo, bool) {
	c.mu.Lock()
	ic := c.irohConn
	c.mu.Unlock()
	if ic == nil {
		return irohp2p.ConnInfo{}, false
	}
	info, err := ic.Info()
	if err != nil {
		return irohp2p.ConnInfo{}, false
	}
	return info, true
}

func (c *Client) dialP2PEndpoint(ctx context.Context) (net.Conn, error) {
	c.mu.Lock()
	ic := c.irohConn
	icLocal := c.irohLocalID
	icRemote := c.irohRemoteID
	rawDial := c.p2pRawDial
	p2pDial := c.opts.P2PDial
	c.mu.Unlock()

	if ic != nil {
		stream, err := ic.OpenStream(ctx)
		if err == nil {
			return irohp2p.NewStreamConn(stream, icLocal, icRemote), nil
		}
	}
	if rawDial != nil {
		return rawDial(ctx)
	}
	if p2pDial == nil {
		return nil, errors.New("P2P dialer unavailable for p2p:// endpoint")
	}
	res, err := p2pDial(ctx)
	if err != nil {
		return nil, err
	}
	if res.IrohConn == nil && res.RawDial == nil {
		if res.CloseFn != nil {
			res.CloseFn()
		}
		return nil, errors.New("P2P dialer returned no usable transport")
	}
	pathKind := strings.TrimSpace(res.PathKind)
	if pathKind == "" {
		pathKind = "p2p"
	}

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		if res.IrohConn != nil {
			_ = res.IrohConn.Close()
		}
		if res.CloseFn != nil {
			res.CloseFn()
		}
		return nil, net.ErrClosed
	}
	c.irohConn = res.IrohConn
	c.irohLocalID = res.IrohLocalID
	c.irohRemoteID = res.IrohRemoteID
	c.p2pRawDial = res.RawDial
	c.p2pCloseFn = res.CloseFn
	c.resolvedTransport = pathKind
	c.mu.Unlock()

	if res.IrohConn != nil {
		stream, sErr := res.IrohConn.OpenStream(ctx)
		if sErr != nil {
			return nil, sErr
		}
		return irohp2p.NewStreamConn(stream, res.IrohLocalID, res.IrohRemoteID), nil
	}
	return res.RawDial(ctx)
}

func (c *Client) closeP2P() {
	c.mu.Lock()
	ic := c.irohConn
	hub := c.irohHub
	closeFn := c.p2pCloseFn
	c.irohConn = nil
	c.irohHub = nil
	c.irohLocalID = ""
	c.irohRemoteID = ""
	c.p2pRawDial = nil
	c.p2pCloseFn = nil
	c.mu.Unlock()

	if hub != nil {
		hub.Close()
	}
	if ic != nil {
		_ = ic.Close()
	}
	if closeFn != nil {
		closeFn()
	}
}

// DialKongRelayTLS opens an end-to-end TLS connection (validating the target host's SPKI
// fingerprint inside the opaque relay byte pipe) so the relay cannot decrypt or MITM traffic.
func DialKongRelayTLS(ctx context.Context, cfg relay.Config, targetHostID, pinnedFP string) (net.Conn, error) {
	raw, err := relay.DialKongRelay(ctx, cfg, targetHostID)
	if err != nil {
		return nil, err
	}
	tlsCfg := tlsConfigForEndpoint(nil, pinnedFP, "kong.local")
	tlsConn := tls.Client(raw, tlsCfg)
	if err := tlsConn.HandshakeContext(ctx); err != nil {
		_ = raw.Close()
		return nil, err
	}
	return tlsConn, nil
}
