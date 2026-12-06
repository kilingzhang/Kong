package kongrpc

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"strings"
	"sync"

	"kong/internal/irohp2p"
	"kong/internal/kongproto"
	"kong/internal/transport/meshconn"
	"kong/internal/transport/relay"
)

type clientP2PState struct {
	p2pDialMu         sync.Mutex
	irohConn          irohp2p.Conn
	irohHub           *meshconn.IrohDatagramHub
	irohLocalID       string
	irohRemoteID      string
	irohBidirectional bool
	p2pRawDial        func(ctx context.Context) (net.Conn, error)
	p2pCloseFn        func()
	resolvedTransport string
}

// irohDatagramHub returns the shared QUIC datagram multiplexer bound to this
// client's active Iroh connection, or nil when not connected over Iroh.
func (c *Client) irohDatagramHub() *meshconn.IrohDatagramHub {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.irohConn == nil {
		return nil
	}
	if c.irohHub == nil {
		c.irohHub = meshconn.NewIrohDatagramHub(c.irohConn)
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

// ClientLinkStats reports transport path, latency, and cumulative wire counters
// for an active Client connection.
type ClientLinkStats struct {
	Transport       string
	PathKind        string
	SelectedAddr    string
	RelayURL        string
	RTTMs           int
	TxBytes         uint64
	RxBytes         uint64
	ConnectedAtMs   int64
	CurrentMTU      int64
	SentPackets     uint64
	LostPackets     uint64
	BandwidthEstBps uint64
	Bidirectional   bool
}

// LinkStats snapshots live transport path metadata, RTT, and cumulative bytes.
func (c *Client) LinkStats() ClientLinkStats {
	if c == nil {
		return ClientLinkStats{}
	}
	c.mu.Lock()
	ic := c.irohConn
	bidi := c.irohBidirectional
	resolved := strings.TrimSpace(c.resolvedTransport)
	ep := c.endpoint
	ws := c.ws
	c.mu.Unlock()

	transport := kongproto.TransportForEndpoint(ep)
	if transport == "" || (resolved != "" && transport != "p2p" && transport != "relay") {
		if resolved != "" {
			transport = resolved
		}
	}
	out := ClientLinkStats{
		Transport:     transport,
		RTTMs:         c.LatestRTTMs(),
		ConnectedAtMs: c.connectedAtUnix.Load(),
		Bidirectional: bidi,
	}
	if ic != nil {
		if st, err := ic.Stats(); err == nil {
			out.PathKind = strings.TrimSpace(st.PathKind)
			out.SelectedAddr = strings.TrimSpace(st.SelectedAddr)
			out.RelayURL = strings.TrimSpace(st.RelayURL)
			if st.RTTMs > 0 {
				out.RTTMs = int(st.RTTMs)
			}
			out.CurrentMTU = st.CurrentMTU
			out.SentPackets = st.SentPackets
			out.LostPackets = st.LostPackets
			out.BandwidthEstBps = st.BandwidthEstimate
			if st.UDPBytesTx > 0 || st.UDPBytesRx > 0 {
				out.TxBytes = st.UDPBytesTx
				out.RxBytes = st.UDPBytesRx
			} else {
				out.TxBytes = max(st.SentBytes, c.txBytes.Load())
				out.RxBytes = c.rxBytes.Load()
			}
		} else if info, iErr := ic.Info(); iErr == nil {
			out.PathKind = strings.TrimSpace(info.PathKind)
			out.SelectedAddr = strings.TrimSpace(info.SelectedAddr)
			out.RelayURL = strings.TrimSpace(info.RelayURL)
			if info.RTTMs > 0 {
				out.RTTMs = int(info.RTTMs)
			}
			out.TxBytes = c.txBytes.Load()
			out.RxBytes = c.rxBytes.Load()
		}
		if out.TxBytes == 0 && out.RxBytes == 0 && ws != nil {
			out.TxBytes, out.RxBytes = ws.WireBytes()
		}
		return out
	}
	out.TxBytes = c.txBytes.Load()
	out.RxBytes = c.rxBytes.Load()
	if out.TxBytes == 0 && out.RxBytes == 0 && ws != nil {
		out.TxBytes, out.RxBytes = ws.WireBytes()
	}
	return out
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
	directHints := kongproto.FilterDialableIrohDirectAddrs(c.opts.IrohDirectAddrs)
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
		if irohID, _, ok := kongproto.ParseP2PTarget(ep); ok && irohID != "" {
			p2pDial = func(dCtx context.Context) (meshconn.P2PDialResult, error) {
				return meshconn.DialIrohP2P(dCtx, nil, meshconn.IrohDialOptions{
					EndpointID:  irohID,
					RelayURL:    strings.TrimSpace(relayHint),
					DirectAddrs: directHints,
				})
			}
		} else if targetHostID, ok := kongproto.ParseRelayEndpoint(ep); ok && targetHostID != "" && strings.TrimSpace(relaySecret) != "" {
			cfg, rErr := relay.ParseURL(strings.TrimSpace(relaySecret))
			if rErr != nil {
				c.p2pDialMu.Unlock()
				return nil, rErr
			}
			p2pDial = func(dCtx context.Context) (meshconn.P2PDialResult, error) {
				return meshconn.P2PDialResult{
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

	var oldHub *meshconn.IrohDatagramHub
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
	tlsCfg := meshconn.TlsConfigForEndpoint(nil, pinnedFP, "kong.local")
	tlsConn := tls.Client(raw, tlsCfg)
	if err := tlsConn.HandshakeContext(ctx); err != nil {
		_ = raw.Close()
		return nil, err
	}
	return tlsConn, nil
}
