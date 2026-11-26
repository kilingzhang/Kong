package kongd

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"kong/internal/irohp2p"
	"kong/internal/kongd/sshaskpass"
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
func (e controlWriteError) Unwrap() error        { return e.error }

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
	// DisableChunkedMessages disables advertising FeatureChunkedMessages (used in tests).
	DisableChunkedMessages bool
	Config                 Config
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
	P2PDial                func(ctx context.Context) (P2PDialResult, error)
	ClientLabel            string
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
	status         ServerStatus
	state          StateSnapshot
	dataTickets    map[string]cachedDataTicket
	connected      bool
	closed         bool
	reqCounter     atomic.Uint64
	mediaHTTP      *http.Client
	pending        map[string]chan ResponseMessage
	features       []string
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
		pending:     make(map[string]chan ResponseMessage),
	}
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

func (c *Client) buildWSDialOptions(subprotocol string) wsDialOptions {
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
	return wsDialOptions{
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
		sock, err := ParseUnixEndpoint(ep)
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
		cfg := tlsConfigForEndpoint(tlsCfg, tlsFP, u.Hostname())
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

// DialRaw opens one raw transport connection (Unix socket, SSH mux, P2P, Relay, or TLS/TCP)
// to the target kongd instance for client-side loopback HTTP/WebSocket bridging.
func (c *Client) DialRaw(ctx context.Context) (net.Conn, error) {
	return c.dialTransport(ctx)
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
				return c.dialTransport(ctx)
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
					return c.dialTransport(ctx)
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
		sock, err := ParseUnixEndpoint(ep)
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
			Transport: &http.Transport{TLSClientConfig: tlsConfigForEndpoint(opts.TLSConfig, opts.TLSFingerprint, hostName)},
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
			Transport: &http.Transport{TLSClientConfig: tlsConfigForEndpoint(opts.TLSConfig, opts.TLSFingerprint, hostName)},
		}, strings.TrimRight(ep, "/"), nil
	case strings.HasPrefix(ep, "p2p://"):
		irohID, _, ok := ParseP2PTarget(ep)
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
						res P2PDialResult
						err error
					)
					if p2pDial != nil {
						res, err = p2pDial(ctx)
					} else {
						res, err = DialIrohP2P(ctx, nil, IrohDialOptions{
							EndpointID:  irohID,
							RelayURL:    strings.TrimSpace(opts.IrohRelayURL),
							DirectAddrs: append([]string(nil), opts.IrohDirectAddrs...),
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

func (c *Client) dialAndHandshake(ctx context.Context, reconnectToken string) (err error) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return net.ErrClosed
	}
	opts := c.opts
	clientID := c.clientID
	c.mu.Unlock()
	stage := "dial"
	if opts.OnFailure != nil {
		started := time.Now()
		defer func() {
			c.observeFailure(ClientFailure{
				Stage: stage, ClientID: clientID, Duration: time.Since(started), Err: err,
			})
		}()
	}
	ws, err := dialWebSocketWithOptions(ctx, c.dialTransport, "/api/control", c.buildWSDialOptions(ControlProtocol))
	if err != nil {
		return err
	}

	kind := opts.ClientKind
	if kind == "" {
		kind = "app"
	}
	rev := CurrentAPIRevision
	if opts.APIRevision != nil {
		rev = *opts.APIRevision
	}
	var helloFeatures []string
	if !opts.DisableChunkedMessages {
		helloFeatures = append(helloFeatures, FeatureChunkedMessages)
	}
	if opts.AgentIndexDelta {
		helloFeatures = append(helloFeatures, FeatureAgentIndexDelta)
	}
	hello := HelloMessage{
		Type:           "hello",
		Protocol:       ControlProtocol,
		APIRevision:    &rev,
		APIMinRevision: opts.APIMinRevision,
		ReconnectToken: reconnectToken,
		Features:       helloFeatures,
		ClientInfo: &ClientSelfInfo{
			RemoteControl: opts.RemoteControl,
			Kind:          kind,
			Platform:      mapGOOS(runtime.GOOS),
			Name:          "Kong",
			Version:       Version,
			Label:         opts.ClientLabel,
			Actions:       opts.Actions,
		},
	}
	helloBytes, _ := json.Marshal(hello)
	stage = "hello_write"
	if err := ws.WriteText(helloBytes); err != nil {
		_ = ws.ForceClose()
		return err
	}

	if dl, ok := ctx.Deadline(); ok {
		_ = ws.SetReadDeadline(dl)
	} else {
		_ = ws.SetReadDeadline(time.Now().Add(5 * time.Second))
	}
	stage = "welcome_read"
	op, rawWelcome, err := ws.ReadMessage()
	_ = ws.SetReadDeadline(time.Time{})
	if err != nil {
		_ = ws.ForceClose()
		return err
	}
	stage = "welcome_decode"
	if op != wsOpText {
		_ = ws.ForceClose()
		return errors.New("unexpected binary welcome frame")
	}

	var welcome WelcomeMessage
	if err := json.Unmarshal(rawWelcome, &welcome); err != nil || welcome.Type != "welcome" || welcome.Client == nil {
		_ = ws.ForceClose()
		return errors.New("invalid server welcome")
	}

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		_ = ws.ForceClose()
		return net.ErrClosed
	}
	oldWS := c.ws
	c.ws = ws
	c.clientID = welcome.Client.ID
	c.reconnectToken = welcome.Client.ReconnectToken
	c.resumed = welcome.Client.Resumed
	c.negotiatedRev = welcome.APIRevision
	c.features = append(c.features[:0], welcome.Features...)
	c.lastEventSeq = 0
	c.connected = true
	c.mu.Unlock()

	if oldWS != nil && oldWS != ws {
		_ = oldWS.ForceClose()
	}
	go c.readLoop(ws)
	if kaInterval, kaTimeout := c.effectiveKeepAlive(); kaInterval > 0 {
		go c.keepAliveLoop(ws, kaInterval, kaTimeout)
	}
	return nil
}

func (c *Client) keepAliveLoop(ws *WSConn, interval, timeout time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	maxConsecutiveTimeouts := 1
	if _, _, isP2P := ParseP2PTarget(c.endpoint); isP2P && timeout >= 5*time.Second {
		maxConsecutiveTimeouts = 2
	}
	consecutiveTimeouts := 0
	for {
		select {
		case <-ws.ClosedChan():
			return
		case <-ticker.C:
			// Skip sending an extra Ping if traffic or a server heartbeat just arrived.
			if time.Since(ws.LastReadAt()) < interval/2 {
				consecutiveTimeouts = 0
				continue
			}
			pCtx, cancel := context.WithTimeout(context.Background(), timeout)
			err := ws.PingPong(pCtx)
			cancel()
			if err != nil {
				if errors.Is(err, context.DeadlineExceeded) {
					if time.Since(ws.LastReadAt()) < timeout {
						consecutiveTimeouts = 0
						continue
					}
					consecutiveTimeouts++
					if consecutiveTimeouts < maxConsecutiveTimeouts {
						continue
					}
				}
				c.mu.Lock()
				current := c.ws == ws && !c.closed
				clientID := c.clientID
				c.mu.Unlock()
				if current {
					c.observeFailure(ClientFailure{Stage: "keepalive", ClientID: clientID, Err: err})
					_ = ws.ForceClose()
				}
				return
			}
			consecutiveTimeouts = 0
		}
	}
}

// Reconnect resumes this client on the daemon using its rotated `reconnect_token`
// and refreshes `server.bootstrap`.
func (c *Client) Reconnect(ctx context.Context) (BootstrapOutput, error) {
	c.mu.Lock()
	tok := c.reconnectToken
	hasIroh := c.irohConn != nil
	c.mu.Unlock()

	if hasIroh {
		// Reusing an existing Iroh QUIC connection is instant when only the
		// WebSocket closed, but if the QUIC path itself is dead, OpenStream
		// succeeds locally and blocks until timeout. Bound the reuse attempt so
		// we fall back promptly to a fresh P2P dial.
		reuseTimeout := 4 * time.Second
		if dl, ok := ctx.Deadline(); ok {
			if rem := time.Until(dl); rem > 0 && rem/2 < reuseTimeout {
				reuseTimeout = max(rem/2, time.Second)
			}
		}
		reuseCtx, cancel := context.WithTimeout(ctx, reuseTimeout)
		err := c.dialAndHandshake(reuseCtx, tok)
		cancel()
		if err != nil {
			if ctx.Err() != nil {
				return BootstrapOutput{}, ctx.Err()
			}
			c.closeP2P()
			if err := c.dialAndHandshake(ctx, tok); err != nil {
				return BootstrapOutput{}, err
			}
		}
	} else if err := c.dialAndHandshake(ctx, tok); err != nil {
		return BootstrapOutput{}, err
	}
	boot, _, err := c.Bootstrap(ctx)
	return boot, err
}

func (c *Client) readLoop(ws *WSConn) {
	var exitErr error
	var reportedInvalidFrame bool
	reportInvalidFrame := func(stage string, err error) {
		if reportedInvalidFrame || c.opts.OnFailure == nil {
			return
		}
		reportedInvalidFrame = true
		c.mu.Lock()
		clientID := c.clientID
		current := c.ws == ws && !c.closed
		c.mu.Unlock()
		if current {
			c.observeFailure(ClientFailure{Stage: stage, ClientID: clientID, Err: err})
		}
	}
	var reassembler chunkReassembler
	dispatchMessage := func(msgBytes []byte) {
		var peek struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(msgBytes, &peek); err != nil {
			reportInvalidFrame("frame_decode", err)
			return
		}

		switch peek.Type {
		case "response":
			var resp ResponseMessage
			if err := json.Unmarshal(msgBytes, &resp); err != nil {
				reportInvalidFrame("response_frame_decode", err)
				return
			}
			c.mu.Lock()
			ch, ok := c.pending[resp.ID]
			if ok {
				delete(c.pending, resp.ID)
			}
			c.mu.Unlock()
			if ok {
				ch <- resp
			}

		case "event":
			var ev EventMessage
			if err := json.Unmarshal(msgBytes, &ev); err != nil {
				reportInvalidFrame("event_frame_decode", err)
				return
			}
			c.handleIncomingEvent(ev)
		}
	}
	for {
		op, raw, err := ws.ReadMessage()
		if err != nil {
			exitErr = err
			break
		}
		if op != wsOpText {
			continue
		}
		var peek struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(raw, &peek); err != nil {
			reportInvalidFrame("frame_decode", err)
			continue
		}
		if peek.Type == "chunk" {
			var chunk ChunkMessage
			if err := json.Unmarshal(raw, &chunk); err != nil {
				reportInvalidFrame("chunk_frame_decode", err)
				continue
			}
			assembled, ready, aErr := reassembler.add(chunk)
			if aErr != nil {
				reportInvalidFrame("chunk_reassemble", aErr)
				continue
			}
			if ready {
				dispatchMessage(assembled)
			}
			continue
		}
		dispatchMessage(raw)
	}

	_ = ws.ForceClose()

	c.mu.Lock()
	if c.ws != ws {
		c.mu.Unlock()
		return
	}
	wasConnected := c.connected
	isClosed := c.closed
	clientID := c.clientID
	c.connected = false
	for id, ch := range c.pending {
		delete(c.pending, id)
		close(ch)
	}
	onDisc := c.opts.OnDisconnect
	c.mu.Unlock()

	if !isClosed && wasConnected {
		var closeErr *WSCloseError
		if !errors.As(exitErr, &closeErr) || closeErr.Code != WSCloseNormal {
			c.observeFailure(ClientFailure{Stage: "read", ClientID: clientID, Err: exitErr})
		}
		if onDisc != nil {
			onDisc(exitErr)
		}
	}
}

func (c *Client) handleIncomingEvent(ev EventMessage) {
	c.mu.Lock()
	c.lastEventSeq = ev.Seq
	onEv := c.opts.OnEvent
	onPerf := c.opts.OnPerform
	c.mu.Unlock()

	if ev.Payload.Type == "client_perform_requested" {
		var req ClientPerformEvent
		if json.Unmarshal(ev.Payload.Payload, &req) == nil && req.RequestID != "" {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
				defer cancel()
				if onPerf == nil {
					_, _ = c.CallRaw(ctx, "client.reply", ClientReplyInput{
						RequestID: req.RequestID,
						Error:     "client does not support action " + req.Action,
					})
					return
				}
				res, err := onPerf(ctx, req.Action, req.Args)
				reply := ClientReplyInput{RequestID: req.RequestID}
				if err != nil {
					reply.Error = err.Error()
				} else if res != nil {
					b, _ := json.Marshal(res)
					reply.Result = b
				}
				_, _ = c.CallRaw(ctx, "client.reply", reply)
			}()
		}
	}

	if ev.Payload.Type == "state_changed" {
		var snap StateSnapshot
		if json.Unmarshal(ev.Payload.Payload, &snap) == nil {
			c.mu.Lock()
			if snap.Revision >= c.state.Revision {
				c.state = snap
			}
			c.mu.Unlock()
		}
	}

	if onEv != nil {
		onEv(SequencedEvent{
			Seq:    ev.Seq,
			Type:   ev.Payload.Type,
			NodeID: ev.Payload.NodeID,
			Data:   ev.Payload.Payload,
		})
	}
}

func (c *Client) CallRawWithSeq(ctx context.Context, method string, params any) (json.RawMessage, uint64, error) {
	return c.callRawWithSeq(ctx, "", false, method, params, nil)
}

// CallNode sends an RPC targeted at a specific mesh node_id (empty targets the
// ingress server itself) and decodes the response into out when non-nil.
func (c *Client) CallNode(ctx context.Context, nodeID, method string, params any, out any) (uint64, error) {
	var decode func(json.RawMessage) error
	if out != nil {
		decode = func(raw json.RawMessage) error {
			return json.Unmarshal(raw, out)
		}
	}
	_, seq, err := c.callRawWithSeq(ctx, nodeID, false, method, params, decode)
	return seq, err
}

// CallNodeRaw sends an RPC targeted at nodeID and returns the raw JSON response.
func (c *Client) CallNodeRaw(ctx context.Context, nodeID, method string, params any) (json.RawMessage, uint64, error) {
	return c.callRawWithSeq(ctx, nodeID, false, method, params, nil)
}

// CallNodeForwarded forwards a single-hop cross-node RPC on behalf of an external caller.
func (c *Client) CallNodeForwarded(ctx context.Context, nodeID, method string, params any) (json.RawMessage, uint64, error) {
	return c.callRawWithSeq(ctx, nodeID, true, method, params, nil)
}

func (c *Client) callRawWithSeq(ctx context.Context, nodeID string, forwarded bool, method string, params any, decode func(json.RawMessage) error) (_ json.RawMessage, _ uint64, err error) {
	reqID := strconv.FormatUint(c.reqCounter.Add(1), 10)
	stage := "params_encode"
	var clientID string
	if c.opts.OnFailure != nil {
		started := time.Now()
		defer func() {
			c.observeFailure(ClientFailure{
				Stage: stage, Method: method, RequestID: reqID, ClientID: clientID,
				Duration: time.Since(started), Err: err,
			})
		}()
	}
	var rawParams json.RawMessage
	if params != nil {
		switch v := params.(type) {
		case json.RawMessage:
			rawParams = v
		default:
			b, err := json.Marshal(params)
			if err != nil {
				return nil, 0, err
			}
			rawParams = b
		}
	}

	stage = "request_encode"
	reqBytes, err := json.Marshal(RequestMessage{
		Type:      "request",
		ID:        reqID,
		Method:    method,
		NodeID:    strings.TrimSpace(nodeID),
		Forwarded: forwarded,
		Payload:   rawParams,
	})
	if err != nil {
		return nil, 0, err
	}

	ch := make(chan ResponseMessage, 1)
	c.mu.Lock()
	ws := c.ws
	clientID = c.clientID
	if ws == nil || !c.connected {
		c.mu.Unlock()
		stage = "not_connected"
		return nil, 0, ErrNotConnected
	}
	c.pending[reqID] = ch
	c.mu.Unlock()

	stage = "write"
	writeReq := func() error {
		if len(reqBytes) > MaxMessageBytes && !c.opts.DisableChunkedMessages && c.SupportsFeature(FeatureChunkedMessages) && len(reqBytes) <= MaxChunkedMessageBytes {
			frames, cErr := encodeChunkedFrames("req-"+reqID, reqBytes)
			if cErr != nil {
				return cErr
			}
			for _, frame := range frames {
				if wErr := ws.writeText(ctx, frame); wErr != nil {
					return wErr
				}
			}
			return nil
		}
		return ws.writeText(ctx, reqBytes)
	}
	if err := writeReq(); err != nil {
		c.mu.Lock()
		delete(c.pending, reqID)
		c.mu.Unlock()
		if !errors.Is(err, errWSFrameTooLarge) && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
			// A transport write error means the underlying socket/QUIC stream is
			// broken; force-close immediately so readLoop exits and triggers
			// reconnect instead of leaving a half-dead zombie socket.
			_ = ws.ForceClose()
			err = controlWriteError{err}
		}
		return nil, 0, err
	}

	select {
	case <-ctx.Done():
		stage = "wait_response"
		c.mu.Lock()
		delete(c.pending, reqID)
		c.mu.Unlock()
		return nil, 0, ctx.Err()
	case resp, ok := <-ch:
		if !ok {
			stage = "connection_closed"
			return nil, 0, ErrControlClosed
		}
		if resp.Error != nil {
			stage = "response_error"
			return nil, resp.Seq, resp.Error
		}
		if decode != nil && len(resp.Payload) > 0 {
			stage = "response_decode"
			if err := decode(resp.Payload); err != nil {
				return nil, resp.Seq, err
			}
		}
		return resp.Payload, resp.Seq, nil
	}
}

func (c *Client) CallRaw(ctx context.Context, method string, params any) (json.RawMessage, error) {
	raw, _, err := c.CallRawWithSeq(ctx, method, params)
	return raw, err
}

func (c *Client) Call(ctx context.Context, method string, params any, target any) (uint64, error) {
	if target == nil {
		return c.CallWithDecoder(ctx, method, params, nil)
	}
	return c.CallWithDecoder(ctx, method, params, func(raw json.RawMessage) error {
		return json.Unmarshal(raw, target)
	})
}

// CallWithDecoder keeps response decoding in the request's diagnostic scope.
func (c *Client) CallWithDecoder(ctx context.Context, method string, params any, decode func(json.RawMessage) error) (uint64, error) {
	_, seq, err := c.callRawWithSeq(ctx, "", false, method, params, decode)
	return seq, err
}

func (c *Client) Bootstrap(ctx context.Context) (BootstrapOutput, uint64, error) {
	var out BootstrapOutput
	var in *BootstrapInput
	c.mu.Lock()
	wantTickets := c.opts.WantDataTickets || (!strings.HasPrefix(c.endpoint, "unix://") && c.opts.CustomDial == nil)
	lite := c.opts.LiteBootstrap
	c.mu.Unlock()
	if wantTickets || lite {
		in = &BootstrapInput{
			WantDataTickets: wantTickets,
			Lite:            lite,
		}
	}
	seq, err := c.Call(ctx, "server.bootstrap", in, &out)
	if err != nil && !lite {
		var apiErr *APIError
		if errors.As(err, &apiErr) && (apiErr.Code == ErrCodeTooLarge || apiErr.Status == http.StatusRequestEntityTooLarge) {
			// Fallback to lite bootstrap (omits State/Plugins/Extensions/Hosts) when an
			// older server without chunked_messages or a bloated snapshot trips 413 too_large,
			// so the client can still connect and trigger a server update or inspect sessions.
			var liteOut BootstrapOutput
			liteSeq, liteErr := c.Call(ctx, "server.bootstrap", &BootstrapInput{
				WantDataTickets: wantTickets,
				Lite:            true,
			}, &liteOut)
			if liteErr == nil {
				out, seq, err = liteOut, liteSeq, nil
			}
		}
	}
	if err != nil {
		return out, seq, err
	}
	now := time.Now()
	c.mu.Lock()
	c.status = out.ServerStatus
	if out.State.Revision >= c.state.Revision {
		c.state = out.State
	}
	if len(out.DataTickets) > 0 {
		exp := now.Add(12 * time.Second)
		for tid, tok := range out.DataTickets {
			c.dataTickets[tid] = cachedDataTicket{token: tok, expiresAt: exp}
		}
	}
	c.mu.Unlock()
	return out, seq, nil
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

func (c *Client) Close(_ context.Context) {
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
	ws := c.ws
	c.ws = nil
	mediaHC := c.mediaHTTP
	c.mediaHTTP = nil
	for id, ch := range c.pending {
		delete(c.pending, id)
		close(ch)
	}
	c.mu.Unlock()
	if mediaHC != nil {
		if tr, ok := mediaHC.Transport.(*http.Transport); ok && tr != nil {
			tr.CloseIdleConnections()
		}
	}
	if ws != nil {
		_ = ws.CloseWithStatus(WSCloseNormal, "")
	}
	c.closeSSH()
	c.closeP2P()
}

func (c *Client) SimulateAbnormalDrop() {
	c.mu.Lock()
	ws := c.ws
	c.connected = false
	c.mu.Unlock()
	if ws != nil {
		_ = ws.ForceClose()
	}
}

func (c *Client) NegotiatedRevision() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.negotiatedRev
}

func (c *Client) Endpoint() string {
	return c.endpoint
}

func (c *Client) Info() (clientID string, adopted, resumed bool, st ServerStatus) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.clientID, c.adopted, c.resumed, c.status
}

func (c *Client) ServerHostID() string {
	if c == nil {
		return ""
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return strings.TrimSpace(c.status.HostID)
}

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
