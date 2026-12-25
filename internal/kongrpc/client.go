package kongrpc

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/daemonctl"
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

var (
	ErrNotConnected = errors.New("not connected to kong server")
)

// SequencedEvent is one event from the client's events stream.
type SequencedEvent struct {
	Seq    uint64
	Type   string
	NodeID string
	Data   json.RawMessage
}

type ClientOptions struct {
	RemoteControl bool
	// AgentIndexDelta opts into incremental `agent_index_delta` events
	// instead of full `agent_index_changed` snapshots.
	AgentIndexDelta bool
	// OmitMutationIndex leaves the agent index out of the replies to requests
	// that change it: the changes arrive as events.
	OmitMutationIndex bool
	// Bootstrap makes the client fetch the server's state whenever its events
	// stream opens without the events before it: when it connects, and when
	// events were lost. It returns the request, which says what the client's
	// owner has already, and is called from the client's goroutines.
	Bootstrap func() BootstrapInput
	// OnBootstrap receives that state, on the goroutine of OnEvent and before
	// every event that follows it. The stream counts as open once the client
	// has it.
	OnBootstrap    func(*Client, BootstrapOutput)
	Config         daemonctl.Config
	Endpoint       string // unix://, tcp://, ws://, wss://, http://, https://, ssh://, p2p://<device key>
	HostLabel      string
	SSHAgent       string
	AskpassHandler sshaskpass.PromptHandler
	SSHOptions     *clientSSHOptions
	// Card gives the roads a p2p:// device is first dialed on when the client
	// resolves its link itself.
	Card      *kongproto.NodeCard
	Headers   http.Header
	TLSConfig *tls.Config
	// Link carries every stream of the client: the device link owned by the
	// server or the app. Without it, p2p:// and ssh:// endpoints resolve
	// their own link.
	Link meshconn.Link
	// Node makes a node client: every request goes to this device through
	// the server the client connects to, which must be this computer's own.
	Node        string
	CustomDial  func(ctx context.Context) (net.Conn, error)
	ClientLabel string
	ClientKind  string // "app", "cli", "agent", "mesh_peer"
	Actions     []string
	AutoStart   bool
	OnEvent     func(SequencedEvent)
	OnPerform   func(ctx context.Context, action string, args json.RawMessage) (any, error)
	// OnDisconnect reports that the events stream ended. The client reopens
	// it by itself; OnReconnect follows when it is back.
	OnDisconnect func(error)
	// OnReconnect reports that the events stream is back. reset is true when
	// events were lost meanwhile (the server restarted, or this client was
	// away longer than its grace period, or did not keep up): the owner must
	// fetch its state again. It is also called with reset=true when events
	// had to be dropped while the stream stayed up. A client with Bootstrap
	// fetches the state itself: it gets OnBootstrap in place of a reset.
	OnReconnect func(reset bool)
	// OnReopenError reports a failed reopen of the events stream; the client
	// tries again on its schedule.
	OnReopenError func(error)
	OnFailure     func(ClientFailure) // May be called concurrently.
	// OnFlood receives each flood_detected alarm: a feature put more calls
	// on one device and method than the link takes. May be called
	// concurrently.
	OnFlood func(FloodRecord)
	// OnPause receives each opening of a breaker: calls to one method of
	// one device are refused for a while. May be called concurrently.
	OnPause func(PauseRecord)
	// OnRequest receives each request to another device that belongs in the
	// request journal (see RequestRecord). May be called concurrently.
	OnRequest func(RequestRecord)
}

type cachedDataTicket struct {
	token     string
	expiresAt time.Time
}

// Client talks to one Kong server: every request is its own stream, and the
// server's events arrive on one events stream that the client keeps open and
// resumes from its cursor whenever it breaks.
type Client struct {
	endpoint string
	opts     ClientOptions
	// id is chosen here and names this client to the server for its whole
	// life, across reopened events streams.
	id string
	// peerTakesZstd is whether the server's last reply offered to take
	// compressed requests.
	peerTakesZstd atomic.Bool

	clientLinkState
	nodeClientState
	// guard holds the client's lane limits, breakers, shared calls and
	// flood alarm.
	guard callGuard

	rpcOnce sync.Once
	rpc     *http.Client
	// life ends when the client is closed or abandoned, and takes every
	// request still in flight with it.
	life    context.Context
	endLife context.CancelFunc
	// testBudget replaces methods' budgets, and testStall the stall time, in
	// this package's tests.
	testBudget map[string]time.Duration
	testStall  time.Duration
	// turns keeps requests in the order they were sent, per device and Order.
	turns kongproto.Turns

	mu      sync.Mutex
	adopted bool
	resumed bool
	// epoch and cursor are where the events stream resumes. They move on once
	// the client has everything that belongs to them, the server's state
	// included; an empty epoch starts over.
	epoch       string
	cursor      uint64
	welcomed    bool
	connected   bool
	closed      bool
	closing     bool // Close said goodbye; the events stream ending then is no disconnect
	stopEvents  context.CancelFunc
	dropStream  context.CancelFunc
	status      kongproto.ServerStatus
	state       kongproto.StateSnapshot
	dataTickets map[string]cachedDataTicket
	features    []string
	// hello is the server's, from the latest welcome.
	hello     *kongproto.Hello
	mediaHTTP *http.Client

	reqCounter      atomic.Uint64
	txBytes         atomic.Uint64
	rxBytes         atomic.Uint64
	connectedAtUnix atomic.Int64
}

// SupportsFeature reports whether the server advertised a capability in its
// latest welcome, or for a node client whether the node has it. A client that
// has not heard yet supports nothing, which is the safe answer for
// capability gating.
func (c *Client) SupportsFeature(name string) bool {
	if c == nil || name == "" {
		return false
	}
	if c.Node() != "" {
		return c.nodeSupportsFeature(name)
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

// ConnectControl opens the client's events stream and returns once it is open:
// when the server welcomed the client and, with opts.Bootstrap, when the
// client has the server's state.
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
		id:          "client:" + rand.Text(),
		adopted:     adopted,
		dataTickets: make(map[string]cachedDataTicket),
	}
	c.life, c.endLife = context.WithCancel(context.Background())
	if c.Node() != "" && !strings.HasPrefix(endpoint, "unix://") {
		return nil, errNodeClientNeedsLocal
	}
	if err := c.startEvents(ctx); err != nil {
		c.Close(ctx)
		return nil, err
	}
	if c.Node() != "" {
		if err := c.joinNode(ctx); err != nil {
			c.Close(ctx)
			return nil, err
		}
	}
	return c, nil
}

// Connect is ConnectControl for a client that has the server's state. It
// returns that state once opts.OnBootstrap has it too.
func Connect(ctx context.Context, opts ClientOptions) (*Client, BootstrapOutput, error) {
	var boot BootstrapOutput
	taken := make(chan struct{})
	if opts.Bootstrap == nil {
		opts.Bootstrap = func() BootstrapInput { return BootstrapInput{} }
	}
	owner, first := opts.OnBootstrap, true
	opts.OnBootstrap = func(c *Client, out BootstrapOutput) {
		if owner != nil {
			owner(c, out)
		}
		if first {
			first, boot = false, out
			close(taken)
		}
	}
	c, err := ConnectControl(ctx, opts)
	if err != nil {
		return nil, BootstrapOutput{}, err
	}
	<-taken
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

// authHeaders returns a copy of the configured headers. Devices carry no
// credential: the link names the caller (docs/specs/devices.md 2.5).
func (c *Client) authHeaders() http.Header {
	c.mu.Lock()
	baseHdr := c.opts.Headers
	c.mu.Unlock()
	if len(baseHdr) == 0 {
		return nil
	}
	hdr := make(http.Header, len(baseHdr))
	for k, v := range baseHdr {
		hdr[k] = append([]string(nil), v...)
	}
	return hdr
}

func (c *Client) buildWSDialOptions(subprotocol string) WsDialOptions {
	hdr := c.authHeaders()
	if hdr == nil {
		hdr = http.Header{}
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
	tlsCfg := c.opts.TLSConfig
	ep := c.endpoint
	c.mu.Unlock()

	if customDial != nil {
		return customDial(ctx)
	}
	if c.usesLink() {
		return c.dialLinkStream(ctx)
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
		td := &tls.Dialer{NetDialer: dialer, Config: tlsConfigFor(tlsCfg, u.Hostname())}
		return td.DialContext(ctx, "tcp", addr)

	default:
		return dialer.DialContext(ctx, "tcp", ep)
	}
}

// tlsConfigFor returns the TLS config for a https:// or wss:// endpoint.
func tlsConfigFor(base *tls.Config, serverName string) *tls.Config {
	cfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if base != nil {
		cfg = base.Clone()
	}
	if cfg.ServerName == "" {
		cfg.ServerName = serverName
	}
	return cfg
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

// dialLane opens one transport connection; on a link it is a stream sent at
// the lane's priority.
func (c *Client) dialLane(ctx context.Context, lane kongproto.Lane) (net.Conn, error) {
	conn, err := c.dialTransport(meshconn.WithLane(ctx, lane))
	if err != nil {
		return nil, err
	}
	return c.wrapCountingConn(conn), nil
}

// DialRaw opens one raw transport connection (Unix socket, link stream, or TLS/TCP)
// to the target kongd instance for client-side loopback HTTP/WebSocket bridging.
func (c *Client) DialRaw(ctx context.Context) (net.Conn, error) {
	conn, err := c.dialTransport(ctx)
	if err != nil {
		return nil, err
	}
	return c.wrapCountingConn(conn), nil
}

// PrepareNodeHTTPRequest authenticates a request for the configured Kong
// endpoint. Browser credentials must never pass through the loopback bridge.
func (c *Client) PrepareNodeHTTPRequest(req *http.Request) {
	req.Host = c.endpointHostHeader()
	req.Header.Del("Cookie")
	hdr := c.authHeaders()
	for _, name := range []string{"Authorization", "X-Kong-Device-Cert"} {
		req.Header.Del(name)
		if value := hdr.Get(name); value != "" {
			req.Header.Set(name, value)
		}
	}
}

// sessionHTTP returns the HTTP client every request and the events stream
// travel on. On a link each exchange gets its own stream, so a request's
// lane sets its priority and closing it cancels only that request.
func (c *Client) sessionHTTP() *http.Client {
	c.rpcOnce.Do(func() {
		onLink := c.usesLink()
		c.rpc = &http.Client{
			Transport: &http.Transport{
				DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
					conn, err := c.dialLane(ctx, meshconn.LaneFrom(ctx))
					if err == nil {
						streamOpened(ctx)
					}
					return conn, err
				},
				DisableKeepAlives:   onLink,
				MaxIdleConnsPerHost: 8,
				IdleConnTimeout:     30 * time.Second,
				DisableCompression:  true,
				// Replies are read a little at a time (replyReadBytes);
				// this takes what has arrived off the stream at once.
				ReadBufferSize: 32 << 10,
			},
		}
	})
	return c.rpc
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
// streams instead of paying TLS/SSH/QUIC handshake latency on every file. It
// carries whole files, so its streams go at bulk priority.
func (c *Client) pooledMediaHTTPClient() (*http.Client, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.mediaHTTP == nil {
		c.mediaHTTP = &http.Client{
			Transport: &http.Transport{
				DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
					// The dial outlives the request that asked for it, so it
					// needs an end of its own on a link that is down.
					ctx, cancel := context.WithTimeout(ctx, kongproto.FileReplyBudget)
					defer cancel()
					return c.dialLane(ctx, kongproto.LaneBulk)
				},
				MaxIdleConns:        4,
				MaxIdleConnsPerHost: 4,
				IdleConnTimeout:     30 * time.Second,
			},
		}
	}
	return c.mediaHTTP, "http://localhost"
}

// FileTransport carries a request for a whole file that another client made
// on to this client's computer.
func (c *Client) FileTransport() http.RoundTripper {
	hc, _ := c.pooledMediaHTTPClient()
	return hc.Transport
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
	case opts.Link != nil:
		link := opts.Link
		return &http.Client{
			Timeout: timeout,
			Transport: &http.Transport{
				DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
					return link.OpenStream(ctx, meshconn.LaneFrom(ctx))
				},
			},
		}, "http://localhost", nil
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
			Transport: &http.Transport{TLSClientConfig: tlsConfigFor(opts.TLSConfig, hostName)},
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
			Transport: &http.Transport{TLSClientConfig: tlsConfigFor(opts.TLSConfig, hostName)},
		}, strings.TrimRight(ep, "/"), nil
	case strings.HasPrefix(ep, "p2p://"):
		key, ok := kongproto.ParseP2PEndpoint(ep)
		if !ok || key == "" {
			return nil, "", fmt.Errorf("invalid device endpoint %q", ep)
		}
		dev := opts.linkDevice(key)
		return &http.Client{
			Timeout: timeout,
			Transport: &http.Transport{
				DisableKeepAlives: true,
				DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
					link, err := meshconn.ClientLink(ctx, dev)
					if err != nil {
						return nil, err
					}
					st, err := link.OpenStream(ctx, meshconn.LaneFrom(ctx))
					if err != nil {
						meshconn.ReleaseClientLink(key)
						return nil, err
					}
					return &ownedStreamConn{Conn: st, onClose: func() { meshconn.ReleaseClientLink(key) }}, nil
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

func (c *Client) takeDataTicket(terminalID string) string {
	now := time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.dataTickets[terminalID]
	if ok {
		delete(c.dataTickets, terminalID)
	}
	if !ok || !now.Before(entry.expiresAt) {
		return ""
	}
	return entry.token
}

// Close ends the client: the server drops its events stream and outbox at
// once, and no stream of this client stays open.
func (c *Client) Close(ctx context.Context) {
	if c == nil {
		return
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	welcomed := c.welcomed
	c.closing = true
	c.mu.Unlock()
	if welcomed {
		// Tell the server now instead of leaving it to the grace period. The
		// method's short budget keeps a lost link from holding the close.
		_, _ = c.call(context.WithoutCancel(ctx), callOptions{local: true}, "client.close", nil, nil)
	}
	c.Abandon()
}

// Abandon stops the client without telling the server, as a process that
// died would; the server ends the client after its grace period.
func (c *Client) Abandon() {
	if c == nil {
		return
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	c.connected = false
	if c.endLife != nil {
		c.endLife()
	}
	stop := c.stopEvents
	c.stopEvents = nil
	mediaHC := c.mediaHTTP
	c.mediaHTTP = nil
	rpc := c.rpc
	c.mu.Unlock()
	if stop != nil {
		stop()
	}
	for _, hc := range []*http.Client{mediaHC, rpc} {
		if hc == nil {
			continue
		}
		if tr, ok := hc.Transport.(*http.Transport); ok && tr != nil {
			tr.CloseIdleConnections()
		}
	}
	c.closeLink()
	c.closeNode()
}

func (c *Client) Endpoint() string {
	return c.endpoint
}

// ID is the name this client goes by on the server.
func (c *Client) ID() string {
	if c == nil {
		return ""
	}
	return c.id
}

func (c *Client) Info() (clientID string, adopted, resumed bool, st kongproto.ServerStatus) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.id, c.adopted, c.resumed, c.status
}

func (c *Client) ServerHostID() string {
	if c == nil {
		return ""
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return strings.TrimSpace(c.status.HostID)
}

// Connected reports whether the events stream is up.
func (c *Client) Connected() bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.connected && !c.closed
}

func mapGOOS(goos string) string {
	if goos == "darwin" {
		return "macos"
	}
	return goos
}
