package kongd

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/quic-go/quic-go"

	"kong/internal/kongd/p2p"
	"kong/internal/kongd/relay"
)

// P2PDialResult holds an established multiplexed QUIC connection (P2P direct or TURN)
// or a stream dialer (e.g. end-to-end TLS over kong-relay) returned by ClientOptions.P2PDial.
type P2PDialResult struct {
	QUICConn  *quic.Conn
	Transport *quic.Transport
	RawDial   func(ctx context.Context) (net.Conn, error)
	PathKind  string // "p2p" or "relay"
	CloseFn   func()
}

type clientP2PState struct {
	quicConn          *quic.Conn
	quicTr            *quic.Transport
	p2pRawDial        func(ctx context.Context) (net.Conn, error)
	p2pCloseFn        func()
	resolvedTransport string
}

// ResolvedTransport returns "p2p" or "relay" when this Client connected over a quic:// or p2p:// route.
func (c *Client) ResolvedTransport() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.resolvedTransport
}

func (c *Client) dialQUICEndpoint(ctx context.Context, ep string, tlsCfg *tls.Config, tlsFP string) (net.Conn, error) {
	// Fast path: reuse already-open multiplexed QUIC connection for control, terminals, and HTTP calls.
	c.mu.Lock()
	qc := c.quicConn
	c.mu.Unlock()
	if qc != nil && qc.Context().Err() == nil {
		stream, err := qc.OpenStreamSync(ctx)
		if err == nil {
			return p2p.NewStreamConn(stream, qc.LocalAddr(), qc.RemoteAddr()), nil
		}
	}

	u, err := url.Parse(ep)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("invalid quic endpoint %q", ep)
	}
	addr := u.Host
	if _, _, sErr := net.SplitHostPort(addr); sErr != nil {
		addr = net.JoinHostPort(addr, "8421")
	}
	cfg := tlsConfigForEndpoint(tlsCfg, tlsFP, u.Hostname())
	cfg.MinVersion = tls.VersionTLS13
	cfg.NextProtos = []string{p2p.ALPN}

	qCfg := &quic.Config{
		KeepAlivePeriod: 15 * time.Second,
		MaxIdleTimeout:  60 * time.Second,
	}
	newConn, err := quic.DialAddr(ctx, addr, cfg, qCfg)
	if err != nil {
		return nil, err
	}

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		_ = newConn.CloseWithError(0, "client closed")
		return nil, net.ErrClosed
	}
	old := c.quicConn
	c.quicConn = newConn
	c.resolvedTransport = "p2p"
	c.mu.Unlock()
	if old != nil {
		_ = old.CloseWithError(0, "replaced")
	}

	stream, err := newConn.OpenStreamSync(ctx)
	if err != nil {
		return nil, err
	}
	return p2p.NewStreamConn(stream, newConn.LocalAddr(), newConn.RemoteAddr()), nil
}

func (c *Client) dialP2PEndpoint(ctx context.Context) (net.Conn, error) {
	c.mu.Lock()
	qc := c.quicConn
	rawDial := c.p2pRawDial
	p2pDial := c.opts.P2PDial
	c.mu.Unlock()

	if qc != nil && qc.Context().Err() == nil {
		stream, err := qc.OpenStreamSync(ctx)
		if err == nil {
			return p2p.NewStreamConn(stream, qc.LocalAddr(), qc.RemoteAddr()), nil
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
	if res.QUICConn == nil && res.RawDial == nil {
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
		if res.QUICConn != nil {
			_ = res.QUICConn.CloseWithError(0, "client closed")
		}
		if res.Transport != nil {
			_ = res.Transport.Close()
		}
		if res.CloseFn != nil {
			res.CloseFn()
		}
		return nil, net.ErrClosed
	}
	c.quicConn = res.QUICConn
	c.quicTr = res.Transport
	c.p2pRawDial = res.RawDial
	c.p2pCloseFn = res.CloseFn
	c.resolvedTransport = pathKind
	c.mu.Unlock()

	if res.QUICConn != nil {
		stream, sErr := res.QUICConn.OpenStreamSync(ctx)
		if sErr != nil {
			return nil, sErr
		}
		return p2p.NewStreamConn(stream, res.QUICConn.LocalAddr(), res.QUICConn.RemoteAddr()), nil
	}
	return res.RawDial(ctx)
}

func (c *Client) closeP2P() {
	c.mu.Lock()
	qc := c.quicConn
	tr := c.quicTr
	closeFn := c.p2pCloseFn
	c.quicConn = nil
	c.quicTr = nil
	c.p2pRawDial = nil
	c.p2pCloseFn = nil
	c.mu.Unlock()

	if qc != nil {
		_ = qc.CloseWithError(0, "client closed")
	}
	if tr != nil {
		_ = tr.Close()
	}
	if closeFn != nil {
		closeFn()
	}
}

// TLSConfigForP2P builds a TLS 1.3 config with SPKI fingerprint pinning and ALPN kong-p2p/1.
func TLSConfigForP2P(base *tls.Config, pinnedFP, serverName string) *tls.Config {
	cfg := tlsConfigForEndpoint(base, pinnedFP, serverName)
	cfg.MinVersion = tls.VersionTLS13
	cfg.NextProtos = []string{p2p.ALPN}
	return cfg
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
