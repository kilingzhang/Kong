package relay

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

var sharedRelayTLSSessionCache = tls.NewLRUClientSessionCache(64)

const (
	defaultRelayHostPingInterval = 30 * time.Second
	defaultRelayHostPingTimeout  = 10 * time.Second
)

type hostControlMsg struct {
	Type     string `json:"type"`
	StreamID string `json:"stream_id,omitempty"`
}

type registeredHost struct {
	hostID string
	ws     *websocket.Conn
	writeM sync.Mutex
	closed chan struct{}
}

func (h *registeredHost) sendAccept(ctx context.Context, streamID string) error {
	h.writeM.Lock()
	defer h.writeM.Unlock()
	raw, _ := json.Marshal(hostControlMsg{Type: "accept", StreamID: streamID})
	wCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return h.ws.Write(wCtx, websocket.MessageText, raw)
}

type pendingStream struct {
	hostID   string
	clientWS *websocket.Conn
	clientCh chan *websocket.Conn
	cancel   context.CancelFunc
}

// Server is a lightweight zero-trust HTTPS/WebSocket byte-pipe relay (`kong relay serve`).
// It never sees plaintext Kong RPC or terminal traffic: peers perform end-to-end TLS 1.3
// with SPKI fingerprint pinning inside the relayed byte stream.
type Server struct {
	token            string
	logger           *log.Logger
	apns             *APNSRelay
	hostPingInterval time.Duration
	hostPingTimeout  time.Duration

	mu      sync.Mutex
	hosts   map[string]*registeredHost
	pending map[string]*pendingStream
}

// SetAPNSRelay attaches an optional stateless APNs Live Activity forwarder served at /v1/apns/live-activity.
func (s *Server) SetAPNSRelay(apns *APNSRelay) {
	s.mu.Lock()
	s.apns = apns
	s.mu.Unlock()
}

// NewServer creates a Kong relay HTTP handler authenticated by token.
func NewServer(token string, logger *log.Logger) *Server {
	if logger == nil {
		logger = log.New(io.Discard, "", 0)
	}
	trimmed := strings.TrimSpace(token)
	return &Server{
		token:            trimmed,
		logger:           logger,
		hostPingInterval: defaultRelayHostPingInterval,
		hostPingTimeout:  defaultRelayHostPingTimeout,
		hosts:            make(map[string]*registeredHost),
		pending:          make(map[string]*pendingStream),
	}
}

func (s *Server) authorize(r *http.Request) bool {
	if s.token == "" {
		return true
	}
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if !strings.HasPrefix(auth, "Bearer ") {
		return false
	}
	got := strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
	return subtle.ConstantTimeCompare([]byte(got), []byte(s.token)) == 1
}

// Handler returns the http.Handler serving /healthz, /relay/host, /relay/dial, /relay/accept, and /v1/apns/live-activity.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		n := len(s.hosts)
		hasAPNS := s.apns != nil
		s.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"ok":true,"hosts":%d,"apns":%t}`+"\n", n, hasAPNS)
	})
	mux.HandleFunc("/relay/host", s.handleHostRegister)
	mux.HandleFunc("/relay/dial", s.handleClientDial)
	mux.HandleFunc("/relay/accept", s.handleHostAccept)
	mux.HandleFunc("/v1/apns/live-activity", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		apns := s.apns
		s.mu.Unlock()
		if apns == nil {
			writeAPNSJSON(w, http.StatusServiceUnavailable, APNSLiveActivityResponse{OK: false, Reason: "apns_not_configured"})
			return
		}
		apns.ServeHTTP(w, r)
	})
	return mux
}

func (s *Server) handleHostRegister(w http.ResponseWriter, r *http.Request) {
	if !s.authorize(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	hostID := strings.TrimSpace(r.URL.Query().Get("host_id"))
	if hostID == "" || len(hostID) > 128 {
		http.Error(w, "missing or invalid host_id", http.StatusBadRequest)
		return
	}
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	reg := &registeredHost{
		hostID: hostID,
		ws:     ws,
		closed: make(chan struct{}),
	}

	s.mu.Lock()
	prev := s.hosts[hostID]
	s.hosts[hostID] = reg
	s.mu.Unlock()
	if prev != nil {
		_ = prev.ws.Close(websocket.StatusGoingAway, "replaced by newer host connection")
	}
	s.logger.Printf("relay: host registered host_id=%s remote=%s", hostID, r.RemoteAddr)

	defer func() {
		close(reg.closed)
		_ = ws.CloseNow()
		s.mu.Lock()
		if s.hosts[hostID] == reg {
			delete(s.hosts, hostID)
		}
		s.mu.Unlock()
		s.logger.Printf("relay: host disconnected host_id=%s", hostID)
	}()

	pingInterval := s.hostPingInterval
	if pingInterval <= 0 {
		pingInterval = defaultRelayHostPingInterval
	}
	pingTimeout := s.hostPingTimeout
	if pingTimeout <= 0 {
		pingTimeout = defaultRelayHostPingTimeout
	}
	pingDone := make(chan struct{})
	defer close(pingDone)
	go func() {
		ticker := time.NewTicker(pingInterval)
		defer ticker.Stop()
		for {
			select {
			case <-pingDone:
				return
			case <-r.Context().Done():
				return
			case <-ticker.C:
				pCtx, pCancel := context.WithTimeout(r.Context(), pingTimeout)
				pErr := ws.Ping(pCtx)
				pCancel()
				if pErr != nil {
					_ = ws.CloseNow()
					return
				}
			}
		}
	}()

	// Idle read loop detects disconnect and answers WebSocket pings with zero busy polling.
	for {
		if _, _, err := ws.Read(r.Context()); err != nil {
			return
		}
	}
}

func (s *Server) handleClientDial(w http.ResponseWriter, r *http.Request) {
	if !s.authorize(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	hostID := strings.TrimSpace(r.URL.Query().Get("host_id"))
	if hostID == "" {
		http.Error(w, "missing host_id", http.StatusBadRequest)
		return
	}

	s.mu.Lock()
	host := s.hosts[hostID]
	s.mu.Unlock()
	if host == nil {
		http.Error(w, "target host not registered on relay", http.StatusNotFound)
		return
	}

	clientWS, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}

	var idBytes [16]byte
	_, _ = rand.Read(idBytes[:])
	streamID := hex.EncodeToString(idBytes[:])

	waitCtx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	ps := &pendingStream{
		hostID:   hostID,
		clientWS: clientWS,
		clientCh: make(chan *websocket.Conn, 1),
		cancel:   cancel,
	}
	s.mu.Lock()
	s.pending[streamID] = ps
	s.mu.Unlock()

	cleanupPending := func() {
		cancel()
		s.mu.Lock()
		delete(s.pending, streamID)
		s.mu.Unlock()
	}

	if err := host.sendAccept(waitCtx, streamID); err != nil {
		cleanupPending()
		s.mu.Lock()
		if s.hosts[hostID] == host {
			delete(s.hosts, hostID)
		}
		s.mu.Unlock()
		_ = host.ws.CloseNow()
		_ = clientWS.Close(websocket.StatusTryAgainLater, "host unreachable on relay")
		return
	}

	var hostWS *websocket.Conn
	select {
	case hostWS = <-ps.clientCh:
		cleanupPending()
	case <-waitCtx.Done():
		cleanupPending()
		_ = clientWS.Close(websocket.StatusTryAgainLater, "host did not accept relayed stream in time")
		return
	}

	spliceWebSockets(context.Background(), clientWS, hostWS)
}

func (s *Server) handleHostAccept(w http.ResponseWriter, r *http.Request) {
	if !s.authorize(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	streamID := strings.TrimSpace(r.URL.Query().Get("stream_id"))
	if streamID == "" {
		http.Error(w, "missing stream_id", http.StatusBadRequest)
		return
	}

	s.mu.Lock()
	ps := s.pending[streamID]
	s.mu.Unlock()
	if ps == nil {
		http.Error(w, "stream not found or expired", http.StatusNotFound)
		return
	}

	hostWS, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}

	select {
	case ps.clientCh <- hostWS:
		// Keep this HTTP handler alive until the spliced connection ends.
		<-r.Context().Done()
	default:
		_ = hostWS.Close(websocket.StatusGoingAway, "duplicate accept")
	}
}

func spliceWebSockets(_ context.Context, aWS, bWS *websocket.Conn) {
	aWS.SetReadLimit(16 << 20)
	bWS.SetReadLimit(16 << 20)
	spliceCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	defer aWS.CloseNow()
	defer bWS.CloseNow()

	pipe := func(dst, src *websocket.Conn) {
		defer cancel()
		for {
			msgType, data, err := src.Read(spliceCtx)
			if err != nil {
				return
			}
			if wErr := dst.Write(spliceCtx, msgType, data); wErr != nil {
				return
			}
		}
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		pipe(bWS, aWS)
		_ = bWS.Close(websocket.StatusNormalClosure, "")
	}()
	go func() {
		defer wg.Done()
		pipe(aWS, bWS)
		_ = aWS.Close(websocket.StatusNormalClosure, "")
	}()
	wg.Wait()
}

func relayWSURL(cfg Config, path string, query url.Values) string {
	scheme := "wss"
	if !cfg.UseTLS {
		scheme = "ws"
	}
	u := &url.URL{
		Scheme:   scheme,
		Host:     cfg.Host,
		Path:     path,
		RawQuery: query.Encode(),
	}
	return u.String()
}

func relayDialOptions(cfg Config) *websocket.DialOptions {
	hdr := make(http.Header)
	if cfg.Token != "" {
		hdr.Set("Authorization", "Bearer "+cfg.Token)
	}
	hc := &http.Client{}
	if cfg.UseTLS {
		tlsCfg := cfg.TLSConfig()
		if tlsCfg != nil {
			tlsCfg = tlsCfg.Clone()
		} else {
			tlsCfg = &tls.Config{MinVersion: tls.VersionTLS12}
		}
		if tlsCfg.ClientSessionCache == nil {
			tlsCfg.ClientSessionCache = sharedRelayTLSSessionCache
		}
		hc.Transport = &http.Transport{
			TLSClientConfig: tlsCfg,
		}
	}
	return &websocket.DialOptions{
		HTTPHeader: hdr,
		HTTPClient: hc,
	}
}

// RunHostSession connects a Kong server host to its configured kong-relay server and invokes
// onStream for every incoming relayed client connection. Returns when ctx is cancelled or the
// control WebSocket drops.
func RunHostSession(ctx context.Context, cfg Config, hostID string, onConnected func(), onStream func(net.Conn)) error {
	if cfg.Kind != KindKongRelay {
		return errors.New("RunHostSession requires a kong-relay config")
	}
	q := url.Values{}
	q.Set("host_id", strings.TrimSpace(hostID))
	dialCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	ws, resp, err := websocket.Dial(dialCtx, relayWSURL(cfg, "/relay/host", q), relayDialOptions(cfg))
	cancel()
	if err != nil {
		if resp != nil {
			return fmt.Errorf("relay register HTTP %d: %w", resp.StatusCode, err)
		}
		return err
	}
	defer ws.Close(websocket.StatusNormalClosure, "")
	if onConnected != nil {
		onConnected()
	}

	// Keep NAT/firewall TCP state alive on the single control channel with standard WS ping every 30s.
	pingDone := make(chan struct{})
	defer close(pingDone)
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-pingDone:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				pCtx, pCancel := context.WithTimeout(ctx, 8*time.Second)
				pErr := ws.Ping(pCtx)
				pCancel()
				if pErr != nil {
					_ = ws.Close(websocket.StatusGoingAway, "ping timeout")
					return
				}
			}
		}
	}()

	for {
		msgType, data, err := ws.Read(ctx)
		if err != nil {
			return err
		}
		if msgType != websocket.MessageText {
			continue
		}
		var msg hostControlMsg
		if json.Unmarshal(data, &msg) != nil || msg.Type != "accept" || msg.StreamID == "" {
			continue
		}
		streamID := msg.StreamID
		go func() {
			aq := url.Values{}
			aq.Set("stream_id", streamID)
			aCtx, aCancel := context.WithTimeout(ctx, 10*time.Second)
			dataWS, _, dErr := websocket.Dial(aCtx, relayWSURL(cfg, "/relay/accept", aq), relayDialOptions(cfg))
			aCancel()
			if dErr != nil {
				return
			}
			rawConn := newRelayNetConn(dataWS)
			if onStream != nil {
				onStream(rawConn)
			} else {
				_ = rawConn.Close()
			}
		}()
	}
}

// DialKongRelay dials a remote Kong host through a configured kong-relay server and returns
// the raw transparent byte pipe (over which the caller runs end-to-end TLS with SPKI pinning).
func DialKongRelay(ctx context.Context, cfg Config, targetHostID string) (net.Conn, error) {
	if cfg.Kind != KindKongRelay {
		return nil, errors.New("DialKongRelay requires a kong-relay config")
	}
	q := url.Values{}
	q.Set("host_id", strings.TrimSpace(targetHostID))
	ws, resp, err := websocket.Dial(ctx, relayWSURL(cfg, "/relay/dial", q), relayDialOptions(cfg))
	if err != nil {
		if resp != nil {
			return nil, fmt.Errorf("relay dial HTTP %d: %w", resp.StatusCode, err)
		}
		return nil, err
	}
	return newRelayNetConn(ws), nil
}

// relayNetConn wraps a *websocket.Conn as a full-duplex net.Conn whose SetReadDeadline
// is non-destructive (unlike coder/websocket.NetConn, which permanently closes the WebSocket
// when net/http.Server aborts a pending read with a past deadline during Hijack).
type relayNetConn struct {
	ws        *websocket.Conn
	cancel    context.CancelFunc
	readCh    chan []byte
	readErr   error
	errOnce   sync.Once
	eofCh     chan struct{}
	readMu    sync.Mutex
	pending   []byte
	deadlines relayConnDeadlines
	writeMu   sync.Mutex
	closeOnce sync.Once
}

type relayConnDeadlines struct {
	deadlineMu sync.Mutex
	readDL     time.Time
	writeDL    time.Time
	dlChanged  chan struct{}
}

func newRelayNetConn(ws *websocket.Conn) *relayNetConn {
	ws.SetReadLimit(-1)
	ctx, cancel := context.WithCancel(context.Background())
	c := &relayNetConn{
		ws:     ws,
		cancel: cancel,
		readCh: make(chan []byte, 64),
		eofCh:  make(chan struct{}),
		deadlines: relayConnDeadlines{
			dlChanged: make(chan struct{}),
		},
	}
	go c.readLoop(ctx)
	return c
}

func (c *relayNetConn) readLoop(ctx context.Context) {
	defer close(c.eofCh)
	for {
		msgType, data, err := c.ws.Read(ctx)
		if err != nil {
			if websocket.CloseStatus(err) == websocket.StatusNormalClosure || websocket.CloseStatus(err) == websocket.StatusGoingAway {
				c.setReadErr(io.EOF)
			} else {
				c.setReadErr(err)
			}
			return
		}
		if msgType != websocket.MessageBinary || len(data) == 0 {
			continue
		}
		select {
		case c.readCh <- data:
		case <-ctx.Done():
			c.setReadErr(net.ErrClosed)
			return
		}
	}
}

func (c *relayNetConn) setReadErr(err error) {
	c.errOnce.Do(func() {
		c.readErr = err
	})
}

func (c *relayNetConn) Read(p []byte) (int, error) {
	c.readMu.Lock()
	defer c.readMu.Unlock()
	if len(c.pending) > 0 {
		n := copy(p, c.pending)
		c.pending = c.pending[n:]
		if len(c.pending) == 0 {
			c.pending = nil
		}
		return n, nil
	}
	for {
		c.deadlines.deadlineMu.Lock()
		dl := c.deadlines.readDL
		dlCh := c.deadlines.dlChanged
		c.deadlines.deadlineMu.Unlock()

		var timer *time.Timer
		var timerCh <-chan time.Time
		if !dl.IsZero() {
			wait := time.Until(dl)
			if wait <= 0 {
				return 0, os.ErrDeadlineExceeded
			}
			timer = time.NewTimer(wait)
			timerCh = timer.C
		}
		select {
		case chunk := <-c.readCh:
			if timer != nil {
				timer.Stop()
			}
			n := copy(p, chunk)
			if n < len(chunk) {
				c.pending = chunk[n:]
			}
			return n, nil
		case <-c.eofCh:
			if timer != nil {
				timer.Stop()
			}
			// Drain any already-buffered data before surfacing EOF.
			select {
			case chunk := <-c.readCh:
				n := copy(p, chunk)
				if n < len(chunk) {
					c.pending = chunk[n:]
				}
				return n, nil
			default:
			}
			if c.readErr != nil {
				return 0, c.readErr
			}
			return 0, io.EOF
		case <-timerCh:
			return 0, os.ErrDeadlineExceeded
		case <-dlCh:
			if timer != nil {
				timer.Stop()
			}
			continue
		}
	}
}

func (c *relayNetConn) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	c.deadlines.deadlineMu.Lock()
	dl := c.deadlines.writeDL
	c.deadlines.deadlineMu.Unlock()

	var wCtx context.Context
	var cancel context.CancelFunc
	if !dl.IsZero() {
		if time.Until(dl) <= 0 {
			return 0, os.ErrDeadlineExceeded
		}
		wCtx, cancel = context.WithDeadline(context.Background(), dl)
	} else {
		wCtx, cancel = context.WithTimeout(context.Background(), 30*time.Second)
	}
	defer cancel()
	if err := c.ws.Write(wCtx, websocket.MessageBinary, p); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return 0, os.ErrDeadlineExceeded
		}
		return 0, err
	}
	return len(p), nil
}

func (c *relayNetConn) Close() error {
	var err error
	c.closeOnce.Do(func() {
		c.cancel()
		err = c.ws.Close(websocket.StatusNormalClosure, "")
	})
	return err
}

func (c *relayNetConn) LocalAddr() net.Addr  { return relayDummyAddr("kong-relay-local") }
func (c *relayNetConn) RemoteAddr() net.Addr { return relayDummyAddr("kong-relay-remote") }

func (c *relayNetConn) SetDeadline(t time.Time) error {
	_ = c.SetReadDeadline(t)
	return c.SetWriteDeadline(t)
}

func (c *relayNetConn) SetReadDeadline(t time.Time) error {
	c.deadlines.deadlineMu.Lock()
	c.deadlines.readDL = t
	close(c.deadlines.dlChanged)
	c.deadlines.dlChanged = make(chan struct{})
	c.deadlines.deadlineMu.Unlock()
	return nil
}

func (c *relayNetConn) SetWriteDeadline(t time.Time) error {
	c.deadlines.deadlineMu.Lock()
	c.deadlines.writeDL = t
	c.deadlines.deadlineMu.Unlock()
	return nil
}

type relayDummyAddr string

func (a relayDummyAddr) Network() string { return "kong-relay" }
func (a relayDummyAddr) String() string  { return string(a) }
