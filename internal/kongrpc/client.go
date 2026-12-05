package kongrpc

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/daemonctl"
	"kong/internal/irohp2p"
	"kong/internal/kongproto"
	"kong/internal/transport/meshconn"
	"kong/internal/transport/sshaskpass"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// DefaultRemoteKeepAliveInterval sends lightweight WebSocket Ping frames
	// whenever a remote control connection has been idle for this long, keeping
	// cellular NAT / Wi-Fi / QUIC / relay pinholes warm and detecting silent
	// half-open drops promptly.
	DefaultRemoteKeepAliveInterval = 15 * time.Second
	// DefaultRemoteKeepAliveTimeout bounds how long a Ping waits for its Pong
	// before treating the underlying transport as dead.
	DefaultRemoteKeepAliveTimeout = 15 * time.Second
)

var (
	ErrNotConnected  = errors.New("not connected to kong server")
	ErrControlClosed = errors.New("control connection closed before response")
)

type controlWriteError struct{ error }

func (e controlWriteError) Is(target error) bool { return target == ErrControlClosed }

func (e controlWriteError) Unwrap() error { return e.error }

// SequencedEvent pairs a server ControlEvent with its monotonic gapless connection seq.
type SequencedEvent struct {
	Seq    uint64
	Type   string
	NodeID string
	Data   json.RawMessage
}

type ClientOptions struct {
	RemoteControl   bool
	WantDataTickets bool
	LiteBootstrap   bool
	// AgentIndexDelta opts into incremental `agent_index_delta` broadcasts
	// instead of full `agent_index_changed` snapshots when supported by the server.
	AgentIndexDelta bool
	// Bootstrap configures optional slimming and conditional cache-hit skipping.
	Bootstrap ClientBootstrapOptions
	// DisableChunkedMessages disables advertising FeatureChunkedMessages (used in tests).
	DisableChunkedMessages bool
	Config                 daemonctl.Config
	Endpoint               string // unix://, tcp://, ws://, wss://, http://, https://, ssh://
	HostLabel              string
	SSHAgent               string
	AskpassHandler         sshaskpass.PromptHandler
	SSHOptions             *clientSSHOptions
	BearerToken            string
	RelayURL               string
	TLSFingerprint         string
	IrohRelayURL           string
	IrohDirectAddrs        []string
	Headers                http.Header
	TLSConfig              *tls.Config
	CustomDial             func(ctx context.Context) (net.Conn, error)
	TailnetDial            func(ctx context.Context, network, addr string) (net.Conn, error)
	P2PDial                func(ctx context.Context) (meshconn.P2PDialResult, error)
	ClientLabel            string
	PairingDevice          *kongproto.PairingDeviceProof
	ClientKind             string // "app", "cli", "agent"
	Actions                []string
	APIRevision            *int
	APIMinRevision         *int
	AutoStart              bool
	// KeepAliveInterval enables client-side WebSocket Ping/Pong heartbeats.
	// Zero auto-enables DefaultRemoteKeepAliveInterval for remote connections
	// (leaving unix:// and CustomDial off by default). Negative disables it.
	KeepAliveInterval time.Duration
	// KeepAliveTimeout is the Pong wait timeout when keepalive is enabled
	// (defaults to DefaultRemoteKeepAliveTimeout).
	KeepAliveTimeout time.Duration
	OnEvent          func(SequencedEvent)
	OnPerform        func(ctx context.Context, action string, args json.RawMessage) (any, error)
	OnDisconnect     func(error)
	OnFailure        func(ClientFailure) // May be called concurrently.
	OnRTT            func(rttMs int)     // Called when PingPong measures updated transport RTT.
}

type cachedDataTicket struct {
	token     string
	expiresAt time.Time
}

// Client speaks full-duplex `kong.control.v1` over WebSockets, maintaining causal
// `seq` watermarks, automatic reverse-RPC replies, and `reconnect_token` resume.
type Client struct {
	endpoint string
	opts     ClientOptions

	clientSSHClientState
	clientP2PState

	mu             sync.Mutex
	ws             *WSConn
	clientID       string
	reconnectToken string
	adopted        bool
	resumed        bool
	negotiatedRev  int
	lastEventSeq   uint64
	status         kongproto.ServerStatus
	state          kongproto.StateSnapshot
	lastInstanceID string
	lastIndexRev   uint64
	lastPeerRevs   map[string]kongproto.PeerIndexCursor
	dataTickets    map[string]cachedDataTicket
	connected      bool
	closed         bool
	reqCounter      atomic.Uint64
	handshakeRTTMs  atomic.Int64
	liveRTTMs       atomic.Int64
	txBytes         atomic.Uint64
	rxBytes         atomic.Uint64
	connectedAtUnix atomic.Int64
	// needLegacyDevicePrefs asks for the one-time per-device settings migration
	// snapshot until the client has adopted it locally.
	needLegacyDevicePrefs atomic.Bool
	mediaHTTP             *http.Client
	pending        map[string]chan kongproto.ResponseMessage
	features       []string
}

// HandshakeRTTMs returns the initial hello->welcome control handshake RTT in ms.
func (c *Client) HandshakeRTTMs() int {
	if c == nil {
		return 0
	}
	return int(c.handshakeRTTMs.Load())
}

// LatestRTTMs returns the most recent PingPong RTT in ms if measured, or the
// initial handshake RTT otherwise.
func (c *Client) LatestRTTMs() int {
	if c == nil {
		return 0
	}
	if rtt := int(c.liveRTTMs.Load()); rtt > 0 {
		return rtt
	}
	return int(c.handshakeRTTMs.Load())
}

// SupportsFeature reports whether the server advertised a capability in its
// welcome message. A client that has not read the welcome yet supports
// nothing, which is the safe answer for capability gating.
func (c *Client) SupportsFeature(name string) bool {
	if c == nil || name == "" {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, f := range c.features {
		if f == name {
			return true
		}
	}
	return false
}

// ConnectControl opens a `kong.control.v1` WebSocket connection without running `server.bootstrap`.
func ConnectControl(ctx context.Context, opts ClientOptions) (*Client, error) {
	endpoint, adopted, err := prepareClientConnection(ctx, opts)
	if err != nil {
		if opts.OnFailure != nil {
			opts.OnFailure(ClientFailure{Stage: "prepare", Err: err})
		}
		return nil, err
	}

	c := &Client{
		endpoint:    endpoint,
		opts:        opts,
		adopted:     adopted,
		dataTickets: make(map[string]cachedDataTicket),
		pending:     make(map[string]chan kongproto.ResponseMessage),
	}
	c.needLegacyDevicePrefs.Store(opts.Bootstrap.NeedLegacyDevicePreferences)
	if err := c.dialAndHandshake(ctx, ""); err != nil {
		c.Close(ctx)
		return nil, err
	}
	return c, nil
}

// Connect establishes a `kong.control.v1` WebSocket connection AND runs `server.bootstrap`.
func Connect(ctx context.Context, opts ClientOptions) (*Client, BootstrapOutput, error) {
	c, err := ConnectControl(ctx, opts)
	if err != nil {
		return nil, BootstrapOutput{}, err
	}
	boot, _, err := c.Bootstrap(ctx)
	if err != nil {
		c.Close(ctx)
		return nil, BootstrapOutput{}, err
	}
	return c, boot, nil
}

func (c *Client) endpointHostHeader() string {
	ep := c.endpoint
	if strings.HasPrefix(ep, "http://") || strings.HasPrefix(ep, "https://") || strings.HasPrefix(ep, "ws://") || strings.HasPrefix(ep, "wss://") {
		if u, err := url.Parse(ep); err == nil && u.Host != "" {
			return u.Host
		}
	}
	if strings.HasPrefix(ep, "tcp://") {
		if addr := strings.TrimPrefix(ep, "tcp://"); addr != "" {
			return addr
		}
	}
	return "localhost"
}

func (c *Client) buildWSDialOptions(subprotocol string) WsDialOptions {
	c.mu.Lock()
	tok := strings.TrimSpace(c.opts.BearerToken)
	baseHdr := c.opts.Headers
	c.mu.Unlock()

	var hdr http.Header
	if len(baseHdr) > 0 || tok != "" {
		hdr = make(http.Header, len(baseHdr)+1)
		for k, v := range baseHdr {
			hdr[k] = append([]string(nil), v...)
		}
		if tok != "" && hdr.Get("Authorization") == "" {
			hdr.Set("Authorization", "Bearer "+tok)
		}
	}
	return WsDialOptions{
		Host:        c.endpointHostHeader(),
		Headers:     hdr,
		Subprotocol: subprotocol,
	}
}

func (c *Client) dialTransport(ctx context.Context) (net.Conn, error) {
	c.mu.Lock()
	customDial := c.opts.CustomDial
	tailnetDial := c.opts.TailnetDial
	tlsCfg := c.opts.TLSConfig
	tlsFP := c.opts.TLSFingerprint
	ep := c.endpoint
	c.mu.Unlock()

	if customDial != nil {
		return customDial(ctx)
	}

	dialer := &net.Dialer{Timeout: 8 * time.Second, KeepAlive: 15 * time.Second}
	switch {
	case strings.HasPrefix(ep, "unix://"):
		sock, err := kongproto.ParseUnixEndpoint(ep)
		if err != nil {
			return nil, err
		}
		return dialer.DialContext(ctx, "unix", sock)

	case strings.HasPrefix(ep, "tcp://"):
		addr := strings.TrimPrefix(ep, "tcp://")
		return dialer.DialContext(ctx, "tcp", addr)

	case strings.HasPrefix(ep, "ws://"), strings.HasPrefix(ep, "http://"):
		u, err := url.Parse(ep)
		if err != nil || u.Host == "" {
			return nil, fmt.Errorf("invalid endpoint %q", ep)
		}
		addr := u.Host
		if _, _, sErr := net.SplitHostPort(addr); sErr != nil {
			addr = net.JoinHostPort(addr, "80")
		}
		return dialer.DialContext(ctx, "tcp", addr)

	case strings.HasPrefix(ep, "wss://"), strings.HasPrefix(ep, "https://"):
		u, err := url.Parse(ep)
		if err != nil || u.Host == "" {
			return nil, fmt.Errorf("invalid endpoint %q", ep)
		}
		addr := u.Host
		if _, _, sErr := net.SplitHostPort(addr); sErr != nil {
			addr = net.JoinHostPort(addr, "443")
		}
		cfg := meshconn.TlsConfigForEndpoint(tlsCfg, tlsFP, u.Hostname())
		if tailnetDial != nil {
			rawConn, dErr := tailnetDial(ctx, "tcp", addr)
			if dErr != nil {
				return nil, dErr
			}
			tlsConn := tls.Client(rawConn, cfg)
			if hErr := tlsConn.HandshakeContext(ctx); hErr != nil {
				_ = rawConn.Close()
				return nil, hErr
			}
			return tlsConn, nil
		}
		td := &tls.Dialer{NetDialer: dialer, Config: cfg}
		return td.DialContext(ctx, "tcp", addr)

	case strings.HasPrefix(ep, "p2p://"), strings.HasPrefix(ep, "relay://"):
		return c.dialP2PEndpoint(ctx)

	case strings.HasPrefix(ep, "ssh://"):
		return c.dialSSH(ctx, dialer)

	default:
		return dialer.DialContext(ctx, "tcp", ep)
	}
}

type countingNetConn struct {
	net.Conn
	tx *atomic.Uint64
	rx *atomic.Uint64
}

func (c *countingNetConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if n > 0 && c.rx != nil {
		c.rx.Add(uint64(n))
	}
	return n, err
}

func (c *countingNetConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	if n > 0 && c.tx != nil {
		c.tx.Add(uint64(n))
	}
	return n, err
}

func (c *countingNetConn) Unwrap() net.Conn {
	return c.Conn
}

// CloseWrite forwards a send-half close to the wrapped connection so streaming
// callers (port forwarding, terminals, remote host streams) keep their
// half-close semantics. Returning errors.ErrUnsupported lets callers fall back
// to a full Close when the underlying transport cannot half-close.
func (c *countingNetConn) CloseWrite() error {
	if cw, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return errors.ErrUnsupported
}

func (c *Client) wrapCountingConn(conn net.Conn) net.Conn {
	if c == nil || conn == nil {
		return conn
	}
	return &countingNetConn{Conn: conn, tx: &c.txBytes, rx: &c.rxBytes}
}

// dialTransportWithPriority opens one transport connection and applies a QUIC
// stream send priority when the underlying transport supports it.
func (c *Client) dialTransportWithPriority(ctx context.Context, priority int) (net.Conn, error) {
	conn, err := c.dialTransport(ctx)
	if err != nil {
		return nil, err
	}
	meshconn.SetIrohStreamPriority(conn, priority)
	return c.wrapCountingConn(conn), nil
}

// DialRaw opens one raw transport connection (Unix socket, SSH mux, P2P, Relay, or TLS/TCP)
// to the target kongd instance for client-side loopback HTTP/WebSocket bridging.
func (c *Client) DialRaw(ctx context.Context) (net.Conn, error) {
	conn, err := c.dialTransport(ctx)
	if err != nil {
		return nil, err
	}
	return c.wrapCountingConn(conn), nil
}

// PrepareExtensionHTTPRequest authenticates a request for the configured Kong
// endpoint. Browser credentials must never pass through the loopback bridge.
func (c *Client) PrepareExtensionHTTPRequest(req *http.Request) {
	opts := c.buildWSDialOptions("")
	req.Host = opts.Host
	req.Header.Del("Cookie")
	for _, name := range []string{"Authorization", "X-Kong-Device-Cert"} {
		req.Header.Del(name)
		if value := opts.Headers.Get(name); value != "" {
			req.Header.Set(name, value)
		}
	}
}

// HTTPClient returns an *http.Client and base URL routed through this Client's active transport
// (including any open SSH tunnel or custom dialer).
func (c *Client) HTTPClient(timeout time.Duration) (*http.Client, string) {
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				conn, err := c.dialTransport(ctx)
				if err != nil {
					return nil, err
				}
				return c.wrapCountingConn(conn), nil
			},
		},
	}, "http://localhost"
}

// pooledMediaHTTPClient returns a shared keep-alive *http.Client routed through
// this Client's active transport so multiple image/media downloads reuse warm
// streams instead of paying TLS/SSH/QUIC handshake latency on every file.
func (c *Client) pooledMediaHTTPClient() (*http.Client, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.mediaHTTP == nil {
		c.mediaHTTP = &http.Client{
			Transport: &http.Transport{
				DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
					conn, err := c.dialTransport(ctx)
					if err != nil {
						return nil, err
					}
					return c.wrapCountingConn(conn), nil
				},
				MaxIdleConns:        4,
				MaxIdleConnsPerHost: 4,
				IdleConnTimeout:     30 * time.Second,
			},
		}
	}
	return c.mediaHTTP, "http://localhost"
}

// HTTPClientForOptions returns an *http.Client and base URL suitable for plain HTTP
// endpoints (/llms.txt, /api/status, /api/help) on any supported ClientOptions endpoint.
func HTTPClientForOptions(opts ClientOptions, timeout time.Duration) (*http.Client, string, error) {
	ep, _, err := resolveClientEndpoint(opts)
	if err != nil {
		return nil, "", err
	}
	dialer := &net.Dialer{Timeout: timeout}
	switch {
	case opts.CustomDial != nil:
		return &http.Client{
			Timeout: timeout,
			Transport: &http.Transport{
				DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
					return opts.CustomDial(ctx)
				},
			},
		}, "http://localhost", nil
	case strings.HasPrefix(ep, "unix://"):
		sock, err := kongproto.ParseUnixEndpoint(ep)
		if err != nil {
			return nil, "", err
		}
		return &http.Client{
			Timeout: timeout,
			Transport: &http.Transport{
				DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
					return dialer.DialContext(ctx, "unix", sock)
				},
			},
		}, "http://localhost", nil
	case strings.HasPrefix(ep, "tcp://"):
		return &http.Client{Timeout: timeout}, "http://" + strings.TrimPrefix(ep, "tcp://"), nil
	case strings.HasPrefix(ep, "ws://"):
		return &http.Client{Timeout: timeout}, "http://" + strings.TrimPrefix(ep, "ws://"), nil
	case strings.HasPrefix(ep, "wss://"):
		u, _ := url.Parse(ep)
		hostName := ""
		if u != nil {
			hostName = u.Hostname()
		}
		return &http.Client{
			Timeout:   timeout,
			Transport: &http.Transport{TLSClientConfig: meshconn.TlsConfigForEndpoint(opts.TLSConfig, opts.TLSFingerprint, hostName)},
		}, "https://" + strings.TrimPrefix(ep, "wss://"), nil
	case strings.HasPrefix(ep, "http://"):
		return &http.Client{Timeout: timeout}, strings.TrimRight(ep, "/"), nil
	case strings.HasPrefix(ep, "https://"):
		u, _ := url.Parse(ep)
		hostName := ""
		if u != nil {
			hostName = u.Hostname()
		}
		return &http.Client{
			Timeout:   timeout,
			Transport: &http.Transport{TLSClientConfig: meshconn.TlsConfigForEndpoint(opts.TLSConfig, opts.TLSFingerprint, hostName)},
		}, strings.TrimRight(ep, "/"), nil
	case strings.HasPrefix(ep, "p2p://"):
		irohID, _, ok := kongproto.ParseP2PTarget(ep)
		if !ok || irohID == "" {
			return nil, "", fmt.Errorf("invalid Iroh P2P endpoint %q", ep)
		}
		p2pDial := opts.P2PDial
		return &http.Client{
			Timeout: timeout,
			Transport: &http.Transport{
				DisableKeepAlives: true,
				DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
					var (
						res meshconn.P2PDialResult
						err error
					)
					if p2pDial != nil {
						res, err = p2pDial(ctx)
					} else {
						res, err = meshconn.DialIrohP2P(ctx, nil, meshconn.IrohDialOptions{
							EndpointID:  irohID,
							RelayURL:    strings.TrimSpace(opts.IrohRelayURL),
							DirectAddrs: kongproto.FilterDialableIrohDirectAddrs(opts.IrohDirectAddrs),
						})
					}
					if err != nil {
						return nil, err
					}
					if res.IrohConn != nil {
						st, sErr := res.IrohConn.OpenStream(ctx)
						if sErr != nil {
							_ = res.IrohConn.Close()
							return nil, sErr
						}
						sc := irohp2p.NewStreamConn(st, res.IrohLocalID, res.IrohRemoteID)
						return &ownedStreamConn{Conn: sc, onClose: func() { _ = res.IrohConn.Close() }}, nil
					}
					if res.RawDial != nil {
						return res.RawDial(ctx)
					}
					if res.CloseFn != nil {
						res.CloseFn()
					}
					return nil, errors.New("P2P dialer returned no usable transport")
				},
			},
		}, "http://localhost", nil
	default:
		return &http.Client{Timeout: timeout}, "http://" + ep, nil
	}
}

type ownedStreamConn struct {
	net.Conn
	onClose func()
	once    sync.Once
}

func (c *ownedStreamConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(func() {
		if c.onClose != nil {
			c.onClose()
		}
	})
	return err
}

func (c *Client) effectiveKeepAlive() (interval, timeout time.Duration) {
	c.mu.Lock()
	kaInterval := c.opts.KeepAliveInterval
	kaTimeout := c.opts.KeepAliveTimeout
	customDial := c.opts.CustomDial
	ep := c.endpoint
	c.mu.Unlock()

	if kaInterval < 0 {
		return 0, 0
	}
	if kaInterval > 0 {
		interval = kaInterval
	} else {
		if customDial != nil || strings.HasPrefix(ep, "unix://") {
			return 0, 0
		}
		interval = DefaultRemoteKeepAliveInterval
	}
	timeout = kaTimeout
	if timeout <= 0 {
		timeout = DefaultRemoteKeepAliveTimeout
	}
	return interval, timeout
}

// Ping verifies control-channel liveness with a lightweight WebSocket Ping/Pong
// round trip without incurring an application-level RPC.
func (c *Client) Ping(ctx context.Context) error {
	if c == nil {
		return ErrNotConnected
	}
	c.mu.Lock()
	ws := c.ws
	ok := ws != nil && c.connected && !c.closed
	c.mu.Unlock()
	if !ok {
		return ErrNotConnected
	}
	return ws.PingPong(ctx)
}

// LastActivityAt returns the timestamp of the most recent frame received on the
// active control WebSocket, or zero if not connected.
func (c *Client) LastActivityAt() time.Time {
	if c == nil {
		return time.Time{}
	}
	c.mu.Lock()
	ws := c.ws
	c.mu.Unlock()
	if ws == nil {
		return time.Time{}
	}
	return ws.LastReadAt()
}
