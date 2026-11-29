package kongrpc

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"strings"
	"sync"

	"kong/internal/irohp2p"
	"kong/internal/transport/relay"
)

const (
	// QUIC send-stream priorities on multiplexed Iroh P2P connections (higher sends first).
	// Control RPCs and interactive terminal/desktop streams preempt bulk file/media transfers.
	IrohStreamPriorityControl     = 100
	IrohStreamPriorityInteractive = 80
	irohStreamPriorityBulk        = 0
)

func setIrohStreamPriority(conn net.Conn, priority int) {
	if conn == nil || priority == irohStreamPriorityBulk {
		return
	}
	if p, ok := conn.(interface{ SetPriority(int) error }); ok {
		_ = p.SetPriority(priority)
	}
}

// P2PDialResult holds an established multiplexed Iroh connection or a stream
// dialer (e.g. end-to-end TLS over kong-relay) returned by ClientOptions.P2PDial.
type P2PDialResult struct {
	IrohConn      irohp2p.Conn
	IrohLocalID   string
	IrohRemoteID  string
	Bidirectional bool
	RawDial       func(ctx context.Context) (net.Conn, error)
	PathKind      string // "p2p" or "relay"
	CloseFn       func()
}

type clientP2PState struct {
	p2pDialMu         sync.Mutex
	irohConn          irohp2p.Conn
	irohHub           *IrohDatagramHub
	irohLocalID       string
	irohRemoteID      string
	irohBidirectional bool
	p2pRawDial        func(ctx context.Context) (net.Conn, error)
	p2pCloseFn        func()
	resolvedTransport string
}

// irohDatagramHub returns the shared QUIC datagram multiplexer bound to this
// client's active Iroh connection, or nil when not connected over Iroh.
func (c *Client) irohDatagramHub() *IrohDatagramHub {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.irohConn == nil {
		return nil
	}
	if c.irohHub == nil {
		c.irohHub = NewIrohDatagramHub(c.irohConn)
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
	ep := c.endpoint
	relayHint := c.opts.IrohRelayURL
	relaySecret := c.opts.RelayURL
	pinnedFP := c.opts.TLSFingerprint
	directHints := FilterDialableIrohDirectAddrs(c.opts.IrohDirectAddrs)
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

	c.p2pDialMu.Lock()
	c.mu.Lock()
	if curIC := c.irohConn; curIC != nil && curIC != ic {
		curLocal, curRemote := c.irohLocalID, c.irohRemoteID
		c.mu.Unlock()
		if stream, err := curIC.OpenStream(ctx); err == nil {
			c.p2pDialMu.Unlock()
			return irohp2p.NewStreamConn(stream, curLocal, curRemote), nil
		}
		c.mu.Lock()
	}
	if ic != nil && c.irohConn == ic {
		staleConn := c.irohConn
		staleHub := c.irohHub
		c.irohConn = nil
		c.irohHub = nil
		c.mu.Unlock()
		if staleHub != nil {
			staleHub.Close()
		}
		if staleConn != nil {
			_ = staleConn.Close()
		}
	} else {
		c.mu.Unlock()
	}
	if p2pDial == nil {
		if irohID, _, ok := ParseP2PTarget(ep); ok && irohID != "" {
			p2pDial = func(dCtx context.Context) (P2PDialResult, error) {
				return DialIrohP2P(dCtx, nil, IrohDialOptions{
					EndpointID:  irohID,
					RelayURL:    strings.TrimSpace(relayHint),
					DirectAddrs: directHints,
				})
			}
		} else if targetHostID, ok := ParseRelayEndpoint(ep); ok && targetHostID != "" && strings.TrimSpace(relaySecret) != "" {
			cfg, rErr := relay.ParseURL(strings.TrimSpace(relaySecret))
			if rErr != nil {
				c.p2pDialMu.Unlock()
				return nil, rErr
			}
			p2pDial = func(dCtx context.Context) (P2PDialResult, error) {
				return P2PDialResult{
					PathKind: "relay",
					RawDial: func(sCtx context.Context) (net.Conn, error) {
						return DialKongRelayTLS(sCtx, cfg, targetHostID, pinnedFP)
					},
				}, nil
			}
		} else {
			c.p2pDialMu.Unlock()
			return nil, errors.New("P2P/Relay dialer unavailable for endpoint")
		}
	}
	res, err := p2pDial(ctx)
	if err != nil {
		c.p2pDialMu.Unlock()
		return nil, err
	}
	if res.IrohConn == nil && res.RawDial == nil {
		c.p2pDialMu.Unlock()
		if res.CloseFn != nil {
			res.CloseFn()
		}
		return nil, errors.New("P2P dialer returned no usable transport")
	}
	pathKind := strings.TrimSpace(res.PathKind)
	if pathKind == "" {
		pathKind = "p2p"
	}

	var oldHub *IrohDatagramHub
	var oldConn irohp2p.Conn
	var oldClose func()
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		c.p2pDialMu.Unlock()
		if res.IrohConn != nil {
			_ = res.IrohConn.Close()
		}
		if res.CloseFn != nil {
			res.CloseFn()
		}
		return nil, net.ErrClosed
	}
	if c.irohConn != nil && c.irohConn != res.IrohConn {
		oldConn = c.irohConn
		oldHub = c.irohHub
		oldClose = c.p2pCloseFn
	} else if c.irohHub != nil && res.IrohConn != c.irohConn {
		oldHub = c.irohHub
	}
	c.irohConn = res.IrohConn
	c.irohHub = nil
	c.irohLocalID = res.IrohLocalID
	c.irohRemoteID = res.IrohRemoteID
	c.irohBidirectional = res.Bidirectional
	c.p2pRawDial = res.RawDial
	c.p2pCloseFn = res.CloseFn
	c.resolvedTransport = pathKind
	c.mu.Unlock()
	c.p2pDialMu.Unlock()
	if oldHub != nil {
		oldHub.Close()
	}
	if oldConn != nil {
		_ = oldConn.Close()
	}
	if oldClose != nil {
		oldClose()
	}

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
	c.irohBidirectional = false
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
	tlsCfg := TlsConfigForEndpoint(nil, pinnedFP, "kong.local")
	tlsConn := tls.Client(raw, tlsCfg)
	if err := tlsConn.HandshakeContext(ctx); err != nil {
		_ = raw.Close()
		return nil, err
	}
	return tlsConn, nil
}
