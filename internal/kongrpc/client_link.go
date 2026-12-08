package kongrpc

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"

	"kong/internal/irohp2p"
	"kong/internal/kongproto"
	"kong/internal/transport/meshconn"
)

// clientLinkState is the link a client's streams travel on when it talks to
// another device: the caller's (ClientOptions.Link), or one the client
// resolved itself from a p2p:// or ssh:// endpoint.
type clientLinkState struct {
	linkMu sync.Mutex
	link   meshconn.Link
	// releaseKey is the device whose client link this client holds.
	releaseKey string
	// ownsLink: the client opened the link and closes it.
	ownsLink bool
}

// usesLink reports whether the endpoint is reached over a link.
func (c *Client) usesLink() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.opts.Link != nil {
		return true
	}
	return strings.HasPrefix(c.endpoint, "p2p://") || strings.HasPrefix(c.endpoint, "ssh://")
}

// streamLink returns the link this client's streams travel on, resolving it
// on first use.
func (c *Client) streamLink(ctx context.Context) (meshconn.Link, error) {
	c.mu.Lock()
	given := c.opts.Link
	opts := c.opts
	ep := c.endpoint
	closed := c.closed
	c.mu.Unlock()
	if given != nil {
		return given, nil
	}
	if closed {
		return nil, net.ErrClosed
	}
	c.linkMu.Lock()
	defer c.linkMu.Unlock()
	if c.link != nil {
		return c.link, nil
	}
	switch {
	case strings.HasPrefix(ep, "p2p://"):
		key, ok := kongproto.ParseP2PEndpoint(ep)
		if !ok || key == "" {
			return nil, fmt.Errorf("invalid device endpoint %q", ep)
		}
		l, err := meshconn.ClientLink(ctx, opts.linkDevice(key))
		if err != nil {
			return nil, err
		}
		c.link, c.releaseKey = l, key
	case strings.HasPrefix(ep, "ssh://"):
		l, err := newSSHLink(opts, ep)
		if err != nil {
			return nil, err
		}
		c.link, c.ownsLink = l, true
	default:
		return nil, errors.New("endpoint is not reached over a link")
	}
	return c.link, nil
}

// linkDevice is the device a p2p:// endpoint with key is dialed as: the
// roads of the options' card when it is that device's, else the bare key.
func (o ClientOptions) linkDevice(key string) meshconn.Device {
	if o.Card != nil {
		if d, ok := meshconn.DeviceFromCard(*o.Card); ok && strings.EqualFold(d.Key, key) {
			return d
		}
	}
	return meshconn.Device{Key: key}
}

// currentLink returns the link in use, without resolving one.
func (c *Client) currentLink() meshconn.Link {
	c.mu.Lock()
	given := c.opts.Link
	c.mu.Unlock()
	if given != nil {
		return given
	}
	c.linkMu.Lock()
	defer c.linkMu.Unlock()
	return c.link
}

func (c *Client) dialLinkStream(ctx context.Context) (net.Conn, error) {
	l, err := c.streamLink(ctx)
	if err != nil {
		return nil, err
	}
	return l.OpenStream(ctx, meshconn.LaneFrom(ctx))
}

func (c *Client) closeLink() {
	c.linkMu.Lock()
	l, key, owns := c.link, c.releaseKey, c.ownsLink
	c.link, c.releaseKey, c.ownsLink = nil, "", false
	c.linkMu.Unlock()
	if owns && l != nil {
		_ = l.Close()
	}
	if key != "" {
		meshconn.ReleaseClientLink(key)
	}
}

// datagramHub returns the datagram hub of the link in use, or nil when the
// client is not on a link that carries datagrams.
func (c *Client) datagramHub() *meshconn.DatagramHub {
	l := c.currentLink()
	if l == nil {
		return nil
	}
	return meshconn.LinkDatagrams(l)
}

// ResolvedTransport names the path the client's traffic takes now: "direct",
// "tailnet" or "relay" on a device link, "ssh", or "" for a local or plain
// connection.
func (c *Client) ResolvedTransport() string {
	l := c.currentLink()
	if l == nil {
		return ""
	}
	if l.Kind() == "ssh" {
		return "ssh"
	}
	if info, ok := meshconn.LinkPath(l); ok {
		return info.PathKind
	}
	return ""
}

// IrohPathInfo returns the live path of the device link this client is on.
func (c *Client) IrohPathInfo() (irohp2p.ConnInfo, bool) {
	l := c.currentLink()
	if l == nil {
		return irohp2p.ConnInfo{}, false
	}
	return meshconn.LinkPath(l)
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
}

// LinkStats snapshots live transport path metadata, RTT, and cumulative bytes.
func (c *Client) LinkStats() ClientLinkStats {
	if c == nil {
		return ClientLinkStats{}
	}
	c.mu.Lock()
	ep := c.endpoint
	ws := c.ws
	c.mu.Unlock()
	out := ClientLinkStats{
		Transport:     endpointTransport(ep),
		RTTMs:         c.LatestRTTMs(),
		ConnectedAtMs: c.connectedAtUnix.Load(),
		TxBytes:       c.txBytes.Load(),
		RxBytes:       c.rxBytes.Load(),
	}
	if l := c.currentLink(); l != nil {
		if st, ok := meshconn.LinkConnStats(l); ok {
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
		} else if info, ok := meshconn.LinkPath(l); ok {
			out.PathKind = strings.TrimSpace(info.PathKind)
			out.SelectedAddr = strings.TrimSpace(info.SelectedAddr)
			out.RelayURL = strings.TrimSpace(info.RelayURL)
			if info.RTTMs > 0 {
				out.RTTMs = int(info.RTTMs)
			}
		}
	}
	if out.TxBytes == 0 && out.RxBytes == 0 && ws != nil {
		out.TxBytes, out.RxBytes = ws.WireBytes()
	}
	return out
}

// endpointTransport names a client endpoint's transport for link stats:
// "local" for this machine's socket, "ssh", or "p2p" for a device link.
func endpointTransport(endpoint string) string {
	ep := strings.ToLower(strings.TrimSpace(endpoint))
	switch {
	case strings.HasPrefix(ep, "unix://"):
		return "local"
	case strings.HasPrefix(ep, "ssh://"):
		return "ssh"
	case strings.HasPrefix(ep, "p2p://"):
		return "p2p"
	default:
		return ""
	}
}
