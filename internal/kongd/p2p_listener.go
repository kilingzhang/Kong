//go:build !ios && !android

package kongd

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"kong/internal/irohp2p"
	"kong/internal/kongdb"
	"kong/internal/transport/p2p"

	"github.com/egoist/mygo/native"
	"kong/internal/kongproto"
	"kong/internal/transport/meshconn"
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
	irohEP                   irohp2p.Endpoint
	irohCtx                  context.Context
	irohCancel               context.CancelFunc
	irohInfo                 irohp2p.EndpointInfo
	irohPool                 *irohConnPool
	irohCustomRelayURL       string
	irohActiveProxyURL       string
	irohDisableDiscovery     bool
	irohDisableDefaultRelays bool
	irohStreamLn             *streamListener
	irohHTTP                 *http.Server
	irohReprobing            atomic.Bool
	irohLastNetworkNotifyAt  time.Time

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
// interfaces changed so it immediately re-probes direct UDP and home relay paths,
// and re-evaluates direct vs proxy relay reachability/latency in the background.
func (p *p2pListenerService) NotifyNetworkChanged() {
	now := time.Now()
	p.mu.Lock()
	ep := p.irohEP
	customRelay := p.irohCustomRelayURL
	disableDisc := p.irohDisableDiscovery
	disableDefRelays := p.irohDisableDefaultRelays
	curProxy := p.irohActiveProxyURL
	closed := p.closed
	if ep == nil || closed {
		p.mu.Unlock()
		return
	}
	if !p.irohLastNetworkNotifyAt.IsZero() && now.Sub(p.irohLastNetworkNotifyAt) < meshconn.P2pNetworkNotifyCooldown {
		p.mu.Unlock()
		return
	}
	p.irohLastNetworkNotifyAt = now
	p.mu.Unlock()
	meshconn.InvalidateAdaptiveIrohProxyCache()
	_ = ep.NetworkChanged()
	if !p.irohReprobing.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer p.irohReprobing.Store(false)
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		effDisableDef := p.owner.cfg.IrohDisableDefaultRelay || disableDefRelays
		nextProxy := meshconn.ResolveAdaptiveIrohProxy(ctx, customRelay, effDisableDef)
		if nextProxy == curProxy {
			return
		}
		if live, err := ep.Info(); err == nil && live.RelayConnected {
			return
		}
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.closed || p.irohEP != ep || p.irohCustomRelayURL != customRelay || p.irohDisableDefaultRelays != disableDefRelays || p.irohActiveProxyURL != curProxy {
			return
		}
		p.ensureIrohWithProxyLocked(customRelay, disableDisc, disableDefRelays, nextProxy, true)
	}()
}

func loadOrCreateIrohSecretKey(stateOrServerDir string) (string, error) {
	db, err := kongdb.OpenStateDir(stateOrServerDir)
	if err != nil {
		return "", err
	}
	defer func() { _ = db.Close() }()
	row, _, err := ensureNodeIdentity(db)
	if err != nil {
		return "", err
	}
	return row.IrohSecretHex, nil
}

func (p *p2pListenerService) ensureIrohLocked(customRelayURL string, disablePublicDiscovery bool, disableDefaultRelays bool) {
	p.ensureIrohWithProxyLocked(customRelayURL, disablePublicDiscovery, disableDefaultRelays, "", false)
}

func (p *p2pListenerService) ensureIrohWithProxyLocked(customRelayURL string, disablePublicDiscovery bool, disableDefaultRelays bool, overrideProxyURL string, forceProxy bool) {
	trimmedRelay := strings.TrimSpace(customRelayURL)
	if p.irohEP != nil {
		if !forceProxy && p.irohCustomRelayURL == trimmedRelay && p.irohDisableDiscovery == disablePublicDiscovery && p.irohDisableDefaultRelays == disableDefaultRelays {
			return
		}
		if forceProxy && p.irohCustomRelayURL == trimmedRelay && p.irohDisableDiscovery == disablePublicDiscovery && p.irohDisableDefaultRelays == disableDefaultRelays && p.irohActiveProxyURL == overrideProxyURL {
			return
		}
		p.stopLocked()
	}
	if meshconn.IsTestBinary() && !p.owner.cfg.IrohP2PEnabled {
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
	effDisableDefault := p.owner.cfg.IrohDisableDefaultRelay || disableDefaultRelays
	startCtx, cancelStart := context.WithTimeout(context.Background(), 10*time.Second)
	chosenProxy := overrideProxyURL
	if !forceProxy {
		chosenProxy = meshconn.ResolveAdaptiveIrohProxy(startCtx, trimmedRelay, effDisableDefault)
	}
	info, err := ep.Start(startCtx, irohp2p.EndpointConfig{
		SecretKeyHex:         secretHex,
		ALPN:                 p2p.ALPN,
		RelayURL:             trimmedRelay,
		ProxyURL:             chosenProxy,
		DisableDefaultRelays: effDisableDefault,
		DisableDiscovery:     p.owner.cfg.IrohDisableDiscovery || disablePublicDiscovery,
	})
	cancelStart()
	if err != nil {
		_ = ep.Close()
		p.owner.logger.Printf("start iroh P2P endpoint: %v", err)
		return
	}
	if chosenProxy != "" {
		p.owner.logger.Printf("iroh P2P relay route selected proxy %s", chosenProxy)
	}

	acceptCtx, acceptCancel := context.WithCancel(context.Background())
	streamLn := newStreamListener(&net.UDPAddr{IP: net.IPv4zero, Port: 0})
	pool := newIrohConnPool(info.EndpointID)
	httpSrv := &http.Server{
		Handler:           p.owner.remoteServeHandler(p.owner.authorizeP2PRequest),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
		ConnContext: func(ctx context.Context, c net.Conn) context.Context {
			if sc, ok := c.(*meshconn.IrohStreamConn); ok {
				ctx = meshconn.WithIrohStreamConn(ctx, sc)
				if sc.Hub != nil {
					ctx = meshconn.WithIrohDatagramHub(ctx, sc.Hub)
				}
				if sc.Conn != nil && sc.Conn.RemoteAddr() != nil {
					if rid := strings.TrimSpace(sc.Conn.RemoteAddr().String()); kongproto.IsIrohEndpointID(rid) {
						ctx = context.WithValue(ctx, ctxKeyIrohRemoteID{}, strings.ToLower(rid))
					}
				}
			}
			return ctx
		},
	}

	p.irohEP = ep
	p.irohCtx = acceptCtx
	p.irohCancel = acceptCancel
	p.irohInfo = info
	p.irohPool = pool
	p.irohCustomRelayURL = trimmedRelay
	p.irohActiveProxyURL = chosenProxy
	p.irohDisableDiscovery = disablePublicDiscovery
	p.irohDisableDefaultRelays = disableDefaultRelays
	p.irohStreamLn = streamLn
	p.irohHTTP = httpSrv

	go func() {
		if sErr := httpSrv.Serve(streamLn); sErr != nil && !errors.Is(sErr, http.ErrServerClosed) && !errors.Is(sErr, net.ErrClosed) {
			p.owner.logger.Printf("iroh P2P HTTP server error: %v", sErr)
		}
	}()
	go p.acceptIrohLoop(acceptCtx, ep, info.EndpointID, streamLn)

	if !effDisableDefault || trimmedRelay != "" {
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
	var errBackoff time.Duration
	for {
		conn, err := ep.Accept(ctx)
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, native.ErrClosed) || errors.Is(err, net.ErrClosed) {
				return
			}
			p.mu.Lock()
			stale := p.closed || (p.irohEP != nil && p.irohEP != ep)
			p.mu.Unlock()
			if stale {
				return
			}
			if p.owner != nil && p.owner.logger != nil {
				p.owner.logger.Printf("iroh P2P accept error (continuing): %v", err)
			}
			if errBackoff == 0 {
				errBackoff = 100 * time.Millisecond
			} else {
				errBackoff = min(errBackoff*2, time.Second)
			}
			timer := time.NewTimer(errBackoff)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			continue
		}
		errBackoff = 0
		select {
		case sem <- struct{}{}:
		default:
			_ = conn.Close()
			continue
		}
		p.mu.Lock()
		pool := p.irohPool
		p.mu.Unlock()
		if pool != nil {
			ci, _ := conn.Info()
			entry := pool.TrackInbound(conn, ci.RemoteID)
			if entry == nil {
				<-sem
				continue
			}
			go pool.serveEntry(ctx, entry, streamLn, func() { <-sem })
			continue
		}
		go func(c irohp2p.Conn) {
			hub := meshconn.NewIrohDatagramHub(c)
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
				sc := &meshconn.IrohStreamConn{
					Conn: irohp2p.NewStreamConn(st, localID, remoteID),
					Hub:  hub,
				}
				if !streamLn.Push(sc) {
					return
				}
			}
		}(conn)
	}
}

// Reconcile starts, stops, or updates Kong's Iroh hybrid P2P listener according to settings.
func (p *p2pListenerService) Reconcile(wantP2P bool, customRelayURL string, disablePublicDiscovery bool, disableDefaultRelays bool) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil
	}
	if !wantP2P {
		p.stopLocked()
		return nil
	}
	p.ensureIrohLocked(customRelayURL, disablePublicDiscovery, disableDefaultRelays)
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

// AddPeerAddr injects newly discovered peer direct/relay coordinates into the
// server's live Iroh endpoint so inbound/outbound upgrades happen without restart.
func (p *p2pListenerService) AddPeerAddr(peer irohp2p.PeerAddr) {
	if p == nil {
		return
	}
	peer.EndpointID = strings.ToLower(strings.TrimSpace(peer.EndpointID))
	if !kongproto.IsIrohEndpointID(peer.EndpointID) {
		return
	}
	p.mu.Lock()
	ep := p.irohEP
	p.mu.Unlock()
	if ep != nil {
		_ = ep.AddPeerAddr(peer)
	}
}

// Probe refreshes the active Iroh endpoint's relay/direct status on demand.
func (p *p2pListenerService) Probe(ctx context.Context, force bool) p2p.ProbeResult {
	p.mu.Lock()
	irohEP := p.irohEP
	customRelay := p.irohCustomRelayURL
	disableDisc := p.irohDisableDiscovery
	disableDefRelays := p.irohDisableDefaultRelays
	curProxy := p.irohActiveProxyURL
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

	effDisableDefault := p.owner.cfg.IrohDisableDefaultRelay || disableDefRelays
	if force {
		meshconn.InvalidateAdaptiveIrohProxyCache()
		if nextProxy := meshconn.ResolveAdaptiveIrohProxy(ctx, customRelay, effDisableDefault); nextProxy != curProxy {
			p.mu.Lock()
			if !p.closed && p.irohEP == irohEP && p.irohCustomRelayURL == customRelay && p.irohDisableDefaultRelays == disableDefRelays && p.irohActiveProxyURL == curProxy {
				p.ensureIrohWithProxyLocked(customRelay, disableDisc, disableDefRelays, nextProxy, true)
				irohEP = p.irohEP
				curProxy = p.irohActiveProxyURL
			}
			p.mu.Unlock()
		} else {
			_ = irohEP.NetworkChanged()
		}
	}
	info, err := irohEP.Info()
	if err == nil && force && !info.RelayConnected && (!effDisableDefault || customRelay != "") {
		oCtx, oCancel := context.WithTimeout(ctx, 5*time.Second)
		if onlineInfo, oErr := irohEP.WaitOnline(oCtx); oErr == nil {
			info = onlineInfo
		}
		oCancel()
	}

	directAddrs := kongproto.UniqueTrimmedStrings(info.DirectAddrs)
	publicAddrs, fakeIPTUN := kongproto.ClassifyIrohDirectAddrs(directAddrs)
	var relayProbes []p2p.RelayProbeResult
	if force && (!meshconn.IsTestBinary() || strings.TrimSpace(customRelay) != "") {
		targets := meshconn.ParseIrohRelayProbeTargets(customRelay, effDisableDefault)
		relayProbes = meshconn.ProbeIrohRelaysDetailed(ctx, targets, curProxy, nil)
		for _, pr := range relayProbes {
			if pr.FakeIP {
				fakeIPTUN = true
				break
			}
		}
	}
	hasPublicAddr := len(publicAddrs) > 0
	warnings := meshconn.BuildP2PProbeWarningsInternal(info.RelayConnected, hasPublicAddr, fakeIPTUN, info.RelayURL, relayProbes)

	res := p2p.ProbeResult{
		IrohEndpointID:    info.EndpointID,
		IrohRelayURL:      info.RelayURL,
		RelayConnected:    info.RelayConnected,
		RelayError:        strings.TrimSpace(info.RelayError),
		DirectAddrs:       directAddrs,
		PublicAddrs:       publicAddrs,
		HasPublicAddr:     hasPublicAddr,
		FakeIPTUNDetected: fakeIPTUN,
		ActiveProxyURL:    curProxy,
		HolePunchReady:    hasPublicAddr,
		Warnings:          warnings,
		RelayProbes:       relayProbes,
		ProbedAt:          time.Now().UTC(),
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

// DialPeer connects to a remote Kong mesh peer over this server's persistent
// Iroh listening endpoint and bidirectional connection pool, reusing an existing
// inbound or outbound QUIC connection to opts.EndpointID when available. When
// this server's P2P listener is disabled, it falls back to the one-way shared
// client Iroh endpoint.
func (p *p2pListenerService) DialPeer(ctx context.Context, opts meshconn.IrohDialOptions) (meshconn.P2PDialResult, error) {
	if p == nil {
		return meshconn.DialIrohP2P(ctx, nil, opts)
	}
	p.mu.Lock()
	ep := p.irohEP
	pool := p.irohPool
	streamLn := p.irohStreamLn
	acceptCtx := p.irohCtx
	closed := p.closed
	p.mu.Unlock()
	if closed || ep == nil || pool == nil || streamLn == nil {
		return meshconn.DialIrohP2P(ctx, nil, opts)
	}
	return pool.DialOrReuse(ctx, ep, acceptCtx, streamLn, opts)
}

// PromoteInboundPeer promotes an authenticated inbound mesh_peer connection
// into this server's bidirectional connection pool so outbound PeerHub dials
// reuse the same QUIC connection instead of opening a second reverse tunnel.
func (p *p2pListenerService) PromoteInboundPeer(ctx context.Context) (remoteID string, promoted bool) {
	if p == nil {
		return "", false
	}
	sc := meshconn.IrohStreamConnFromContext(ctx)
	if sc == nil {
		return "", false
	}
	entry, ok := sc.Pooled.(*pooledIrohConn)
	if !ok || entry == nil || entry.pool == nil {
		return "", false
	}
	p.mu.Lock()
	activePool := p.irohPool
	p.mu.Unlock()
	if activePool == nil || entry.pool != activePool {
		return "", false
	}
	if activePool.PromoteInbound(entry) {
		return entry.remoteID, true
	}
	return entry.remoteID, false
}

// PeerLinkSnapshot returns live Iroh QUIC connection metrics for remoteID when
// present in this listener's bidirectional pool.
func (p *p2pListenerService) PeerLinkSnapshot(remoteID string) (irohp2p.ConnStats, bool, time.Time, bool) {
	if p == nil {
		return irohp2p.ConnStats{}, false, time.Time{}, false
	}
	p.mu.Lock()
	pool := p.irohPool
	closed := p.closed
	p.mu.Unlock()
	if closed || pool == nil {
		return irohp2p.ConnStats{}, false, time.Time{}, false
	}
	return pool.PeerLinkSnapshot(remoteID)
}

func (p *p2pListenerService) stopLocked() {
	if p.irohPool != nil {
		p.irohPool.CloseAll()
		p.irohPool = nil
	}
	if p.irohCancel != nil {
		p.irohCancel()
		p.irohCancel = nil
	}
	p.irohCtx = nil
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
	p.irohActiveProxyURL = ""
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

type ctxKeyIrohRemoteID struct{}

func irohRemoteIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(ctxKeyIrohRemoteID{}).(string)
	return strings.TrimSpace(v)
}

func (s *Server) authorizeP2PRequest(r *http.Request) (kongproto.Principal, error) {
	remoteAddr := r.RemoteAddr
	if id := irohRemoteIDFromContext(r.Context()); id != "" {
		remoteAddr = "p2p://" + id
	}
	return kongproto.Principal{
		Kind:       "anonymous",
		Admission:  kongproto.AdmissionAnonymous,
		Transport:  "p2p",
		Path:       "p2p",
		Display:    "p2p",
		RemoteAddr: remoteAddr,
	}, nil
}

func (s *Server) authorizeRelayRequest(r *http.Request) (kongproto.Principal, error) {
	return kongproto.Principal{
		Kind:       "anonymous",
		Admission:  kongproto.AdmissionAnonymous,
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
		if ep := kongproto.FormatIrohP2PEndpoint(info.EndpointID); ep != "" {
			next.P2PAddresses = []string{ep}
		}
	}
	if info.RelayURL != "" {
		next.IrohRelayURL = info.RelayURL
	}
	rawDirectAddrs := kongproto.UniqueTrimmedStrings(info.DirectAddrs)
	pubAddrs, fakeIPTUN := kongproto.ClassifyIrohDirectAddrs(rawDirectAddrs)
	next.IrohDirectAddrs = kongproto.FilterPublishableIrohDirectAddrs(rawDirectAddrs)
	next.IrohHasPublicAddr = len(pubAddrs) > 0
	next.IrohFakeIPTUN = fakeIPTUN
	next.IrohRelayConnected = info.RelayConnected
	next.IrohRelayError = strings.TrimSpace(info.RelayError)
	changed := next.IrohEndpointID != s.network.IrohEndpointID ||
		next.IrohRelayURL != s.network.IrohRelayURL ||
		strings.Join(next.IrohDirectAddrs, ",") != strings.Join(s.network.IrohDirectAddrs, ",") ||
		next.IrohHasPublicAddr != s.network.IrohHasPublicAddr ||
		next.IrohFakeIPTUN != s.network.IrohFakeIPTUN ||
		next.IrohRelayConnected != s.network.IrohRelayConnected ||
		next.IrohRelayError != s.network.IrohRelayError ||
		strings.Join(next.P2PAddresses, ",") != strings.Join(s.network.P2PAddresses, ",")
	s.network = next
	if changed {
		s.broadcastAllLocked("network_changed", nil)
	}
	registrar := s.meshSync.meshRegistrar
	s.mu.Unlock()
	if changed && registrar != nil {
		registrar.wakeNow()
	}
}
