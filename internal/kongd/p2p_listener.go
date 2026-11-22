//go:build !ios && !android

package kongd

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"kong/internal/irohp2p"
	"kong/internal/kongd/p2p"
)

const (
	p2pProbeCacheTTL          = 20 * time.Second
	p2pMaxConcurrentIrohConns = 32
)

// streamListener feeds accepted Iroh streams (and optionally relayed TLS connections)
// into a standard net/http.Server serving Kong's remoteServeHandler.
type streamListener struct {
	addr   net.Addr
	connCh chan net.Conn
	done   chan struct{}
	once   sync.Once
}

func newStreamListener(addr net.Addr) *streamListener {
	return &streamListener{
		addr:   addr,
		connCh: make(chan net.Conn, 128),
		done:   make(chan struct{}),
	}
}

func (l *streamListener) Push(c net.Conn) bool {
	select {
	case <-l.done:
		_ = c.Close()
		return false
	case l.connCh <- c:
		return true
	}
}

func (l *streamListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.connCh:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *streamListener) Close() error {
	l.once.Do(func() {
		close(l.done)
	})
	return nil
}

func (l *streamListener) Addr() net.Addr {
	if l.addr != nil {
		return l.addr
	}
	return &net.UDPAddr{IP: net.IPv4zero, Port: 0}
}

// p2pListenerService manages Kong's Iroh hybrid P2P listener and optional
// kong-relay TLS stream termination.
type p2pListenerService struct {
	owner *Server
	cert  tls.Certificate
	fp    string

	mu sync.Mutex

	// Iroh hybrid P2P endpoint (Ed25519-authenticated QUIC + instant relay + automatic UDP hole punching).
	irohEP               irohp2p.Endpoint
	irohCancel           context.CancelFunc
	irohInfo             irohp2p.EndpointInfo
	irohCustomRelayURL   string
	irohDisableDiscovery bool
	irohStreamLn         *streamListener
	irohHTTP             *http.Server

	lastProbe p2p.ProbeResult
	closed    bool

	// relayStreamLn serves end-to-end TLS connections accepted over an optional kong-relay tunnel
	// even if P2P listening is toggled off.
	relayMu       sync.Mutex
	relayStreamLn *streamListener
	relayHTTP     *http.Server
}

func newP2PListenerService(s *Server, cert tls.Certificate, fp string) *p2pListenerService {
	return &p2pListenerService{
		owner: s,
		cert:  cert,
		fp:    fp,
	}
}

func (p *p2pListenerService) LastProbe() p2p.ProbeResult {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.lastProbe
}

func (p *p2pListenerService) IrohInfo() irohp2p.EndpointInfo {
	p.mu.Lock()
	ep := p.irohEP
	cached := p.irohInfo
	p.mu.Unlock()
	if ep != nil {
		if live, err := ep.Info(); err == nil && live.EndpointID != "" {
			p.mu.Lock()
			p.irohInfo = live
			p.mu.Unlock()
			return live
		}
	}
	return cached
}

// NotifyNetworkChanged tells the running Iroh endpoint (if active) that OS network
// interfaces changed so it immediately re-probes direct UDP and home relay paths.
func (p *p2pListenerService) NotifyNetworkChanged() {
	p.mu.Lock()
	ep := p.irohEP
	p.mu.Unlock()
	if ep != nil {
		_ = ep.NetworkChanged()
	}
}

func loadOrCreateIrohSecretKey(serverDir string) (string, error) {
	path := filepath.Join(serverDir, "iroh-secret.key")
	if raw, err := os.ReadFile(path); err == nil {
		trimmed := strings.ToLower(strings.TrimSpace(string(raw)))
		if decoded, dErr := hex.DecodeString(trimmed); dErr == nil && len(decoded) == 32 {
			return trimmed, nil
		}
	}
	var key [32]byte
	if _, err := rand.Read(key[:]); err != nil {
		return "", err
	}
	encoded := hex.EncodeToString(key[:])
	if err := os.MkdirAll(serverDir, 0700); err != nil {
		return "", err
	}
	if err := writeFileAtomic(path, []byte(encoded+"\n"), 0600); err != nil {
		return "", err
	}
	return encoded, nil
}

func (p *p2pListenerService) ensureIrohLocked(customRelayURL string, disablePublicDiscovery bool) {
	trimmedRelay := strings.TrimSpace(customRelayURL)
	if p.irohEP != nil {
		if p.irohCustomRelayURL == trimmedRelay && p.irohDisableDiscovery == disablePublicDiscovery {
			return
		}
		p.stopLocked()
	}
	if isTestBinary() && !p.owner.cfg.IrohP2PEnabled {
		return
	}
	ep, err := irohp2p.NewEndpoint()
	if err != nil {
		if !errors.Is(err, errors.ErrUnsupported) {
			p.owner.logger.Printf("iroh P2P unavailable: %v", err)
		}
		return
	}
	secretHex, err := loadOrCreateIrohSecretKey(p.owner.cfg.ServerDir())
	if err != nil {
		_ = ep.Close()
		p.owner.logger.Printf("iroh secret key: %v", err)
		return
	}
	startCtx, cancelStart := context.WithTimeout(context.Background(), 8*time.Second)
	info, err := ep.Start(startCtx, irohp2p.EndpointConfig{
		SecretKeyHex:         secretHex,
		ALPN:                 p2p.ALPN,
		RelayURL:             trimmedRelay,
		DisableDefaultRelays: p.owner.cfg.IrohDisableDefaultRelay,
		DisableDiscovery:     p.owner.cfg.IrohDisableDiscovery || disablePublicDiscovery,
	})
	cancelStart()
	if err != nil {
		_ = ep.Close()
		p.owner.logger.Printf("start iroh P2P endpoint: %v", err)
		return
	}

	acceptCtx, acceptCancel := context.WithCancel(context.Background())
	streamLn := newStreamListener(&net.UDPAddr{IP: net.IPv4zero, Port: 0})
	httpSrv := &http.Server{
		Handler:           p.owner.remoteServeHandler(p.owner.authorizeP2PRequest),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
		ConnContext: func(ctx context.Context, c net.Conn) context.Context {
			if sc, ok := c.(*irohStreamConn); ok && sc.hub != nil {
				return withIrohDatagramHub(ctx, sc.hub)
			}
			return ctx
		},
	}

	p.irohEP = ep
	p.irohCancel = acceptCancel
	p.irohInfo = info
	p.irohCustomRelayURL = trimmedRelay
	p.irohDisableDiscovery = disablePublicDiscovery
	p.irohStreamLn = streamLn
	p.irohHTTP = httpSrv

	go func() {
		if sErr := httpSrv.Serve(streamLn); sErr != nil && !errors.Is(sErr, http.ErrServerClosed) && !errors.Is(sErr, net.ErrClosed) {
			p.owner.logger.Printf("iroh P2P HTTP server error: %v", sErr)
		}
	}()
	go p.acceptIrohLoop(acceptCtx, ep, info.EndpointID, streamLn)

	if !p.owner.cfg.IrohDisableDefaultRelay || trimmedRelay != "" {
		go func() {
			onlineCtx, cancelOnline := context.WithTimeout(acceptCtx, 12*time.Second)
			defer cancelOnline()
			if onlineInfo, oErr := ep.WaitOnline(onlineCtx); oErr == nil && onlineInfo.EndpointID != "" {
				p.mu.Lock()
				same := p.irohEP == ep
				if same {
					p.irohInfo = onlineInfo
				}
				p.mu.Unlock()
				if same {
					p.owner.applyIrohEndpointInfo(onlineInfo)
				}
			}
		}()
	}
}

func (p *p2pListenerService) acceptIrohLoop(ctx context.Context, ep irohp2p.Endpoint, localID string, streamLn *streamListener) {
	sem := make(chan struct{}, p2pMaxConcurrentIrohConns)
	for {
		conn, err := ep.Accept(ctx)
		if err != nil {
			return
		}
		select {
		case sem <- struct{}{}:
		default:
			_ = conn.Close()
			continue
		}
		go func(c irohp2p.Conn) {
			hub := newIrohDatagramHub(c)
			defer func() {
				<-sem
				hub.Close()
				_ = c.Close()
			}()
			ci, _ := c.Info()
			remoteID := ci.RemoteID
			for {
				st, sErr := c.AcceptStream(ctx)
				if sErr != nil {
					return
				}
				sc := &irohStreamConn{
					Conn: irohp2p.NewStreamConn(st, localID, remoteID),
					hub:  hub,
				}
				if !streamLn.Push(sc) {
					return
				}
			}
		}(conn)
	}
}

// Reconcile starts, stops, or updates Kong's Iroh hybrid P2P listener according to settings.
func (p *p2pListenerService) Reconcile(wantP2P bool, customRelayURL string, disablePublicDiscovery bool) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil
	}
	if !wantP2P {
		p.stopLocked()
		return nil
	}
	p.ensureIrohLocked(customRelayURL, disablePublicDiscovery)
	return nil
}

// ServeRelayedConn terminates end-to-end TLS (using Kong's mesh-tls cert) over a raw
// relayed net.Conn and serves it through Kong's standard remoteServeHandler.
func (p *p2pListenerService) ServeRelayedConn(raw net.Conn) {
	if raw == nil {
		return
	}
	p.relayMu.Lock()
	if p.closed {
		p.relayMu.Unlock()
		_ = raw.Close()
		return
	}
	if p.relayStreamLn == nil {
		ln := newStreamListener(&net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
		srv := &http.Server{
			Handler:           p.owner.remoteServeHandler(p.owner.authorizeRelayRequest),
			ReadHeaderTimeout: 10 * time.Second,
			IdleTimeout:       60 * time.Second,
		}
		p.relayStreamLn = ln
		p.relayHTTP = srv
		go func() {
			_ = srv.Serve(ln)
		}()
	}
	ln := p.relayStreamLn
	p.relayMu.Unlock()

	tlsConn := tls.Server(raw, &tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{p.cert},
	})
	ln.Push(tlsConn)
}

// Probe refreshes the active Iroh endpoint's relay/direct status on demand.
func (p *p2pListenerService) Probe(ctx context.Context, force bool) p2p.ProbeResult {
	p.mu.Lock()
	irohEP := p.irohEP
	customRelay := p.irohCustomRelayURL
	if p.closed || irohEP == nil {
		p.mu.Unlock()
		return p2p.ProbeResult{}
	}
	if !force && !p.lastProbe.ProbedAt.IsZero() && time.Since(p.lastProbe.ProbedAt) < p2pProbeCacheTTL {
		cp := p.lastProbe
		p.mu.Unlock()
		return cp
	}
	p.mu.Unlock()

	if force {
		_ = irohEP.NetworkChanged()
	}
	info, err := irohEP.Info()
	if err == nil && force && !info.RelayConnected && (!p.owner.cfg.IrohDisableDefaultRelay || customRelay != "") {
		oCtx, oCancel := context.WithTimeout(ctx, 5*time.Second)
		if onlineInfo, oErr := irohEP.WaitOnline(oCtx); oErr == nil {
			info = onlineInfo
		}
		oCancel()
	}

	res := p2p.ProbeResult{
		IrohEndpointID: info.EndpointID,
		IrohRelayURL:   info.RelayURL,
		RelayConnected: info.RelayConnected,
		RelayError:     strings.TrimSpace(info.RelayError),
		DirectAddrs:    append([]string(nil), info.DirectAddrs...),
		ProbedAt:       time.Now().UTC(),
	}

	p.mu.Lock()
	if p.irohEP == irohEP && info.EndpointID != "" {
		p.irohInfo = info
	}
	p.lastProbe = res
	p.mu.Unlock()

	if info.EndpointID != "" {
		p.owner.applyIrohEndpointInfo(info)
	}
	return res
}

func (p *p2pListenerService) stopLocked() {
	if p.irohCancel != nil {
		p.irohCancel()
		p.irohCancel = nil
	}
	if p.irohHTTP != nil {
		_ = p.irohHTTP.Close()
		p.irohHTTP = nil
	}
	if p.irohStreamLn != nil {
		_ = p.irohStreamLn.Close()
		p.irohStreamLn = nil
	}
	if p.irohEP != nil {
		_ = p.irohEP.Close()
		p.irohEP = nil
	}
	p.irohInfo = irohp2p.EndpointInfo{}
	p.irohCustomRelayURL = ""
	p.irohDisableDiscovery = false
}

func (p *p2pListenerService) Close() {
	p.mu.Lock()
	p.closed = true
	p.stopLocked()
	p.mu.Unlock()

	p.relayMu.Lock()
	if p.relayHTTP != nil {
		_ = p.relayHTTP.Close()
		p.relayHTTP = nil
	}
	if p.relayStreamLn != nil {
		_ = p.relayStreamLn.Close()
		p.relayStreamLn = nil
	}
	p.relayMu.Unlock()
}

func (s *Server) authorizeP2PRequest(r *http.Request) (Principal, error) {
	return Principal{
		Kind:       "anonymous",
		Admission:  AdmissionAnonymous,
		Transport:  "p2p",
		Path:       "p2p",
		Display:    "p2p",
		RemoteAddr: r.RemoteAddr,
	}, nil
}

func (s *Server) authorizeRelayRequest(r *http.Request) (Principal, error) {
	return Principal{
		Kind:       "anonymous",
		Admission:  AdmissionAnonymous,
		Transport:  "relay",
		Path:       "relay",
		Display:    "relay",
		RemoteAddr: r.RemoteAddr,
	}, nil
}

func (s *Server) applyIrohEndpointInfo(info irohp2p.EndpointInfo) {
	s.mu.Lock()
	if !s.network.P2PEnabled {
		s.mu.Unlock()
		return
	}
	next := s.network
	if info.EndpointID != "" {
		next.IrohEndpointID = info.EndpointID
		if ep := FormatIrohP2PEndpoint(info.EndpointID); ep != "" {
			next.P2PAddresses = []string{ep}
		}
	}
	if info.RelayURL != "" {
		next.IrohRelayURL = info.RelayURL
	}
	next.IrohRelayConnected = info.RelayConnected
	next.IrohRelayError = strings.TrimSpace(info.RelayError)
	changed := next.IrohEndpointID != s.network.IrohEndpointID ||
		next.IrohRelayURL != s.network.IrohRelayURL ||
		next.IrohRelayConnected != s.network.IrohRelayConnected ||
		next.IrohRelayError != s.network.IrohRelayError ||
		strings.Join(next.P2PAddresses, ",") != strings.Join(s.network.P2PAddresses, ",")
	s.network = next
	if changed {
		s.broadcastAllLocked("network_changed", nil)
	}
	registrar := s.meshRegistrar
	s.mu.Unlock()
	if changed && registrar != nil {
		registrar.wakeNow()
	}
}
