//go:build !ios && !android

package kongd

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/quic-go/quic-go"

	"kong/internal/kongd/p2p"
)

const (
	p2pProbeCacheTTL          = 20 * time.Second
	p2pMaxConcurrentQUICConns = 32
	p2pHandshakeBurst         = 12
	p2pHandshakeRefillPerSec  = 4
)

// p2pRateLimiter is a lightweight token-bucket limiter that engages QUIC Retry
// address validation under scan/flood bursts without any background goroutines.
type p2pRateLimiter struct {
	mu     sync.Mutex
	tokens float64
	last   time.Time
}

func newP2PRateLimiter() *p2pRateLimiter {
	return &p2pRateLimiter{
		tokens: p2pHandshakeBurst,
		last:   time.Now(),
	}
}

// Allow reports whether a new unvalidated QUIC handshake fits inside the burst budget.
// When it returns false, quic.Transport.VerifySourceAddress enforces RFC 9000 Retry validation.
func (l *p2pRateLimiter) Allow(now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.last.IsZero() && now.After(l.last) {
		l.tokens += now.Sub(l.last).Seconds() * p2pHandshakeRefillPerSec
		if l.tokens > p2pHandshakeBurst {
			l.tokens = p2pHandshakeBurst
		}
	}
	l.last = now
	if l.tokens < 1 {
		return false
	}
	l.tokens--
	return true
}

// streamListener feeds accepted QUIC streams (and optionally relayed TLS connections)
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

// p2pListenerService manages Kong's UDP + QUIC P2P listener, STUN/NAT discovery,
// router NAT-PMP/UPnP port mapping, and authenticated UDP hole punching.
type p2pListenerService struct {
	owner *Server
	cert  tls.Certificate
	fp    string

	mu         sync.Mutex
	demux      *p2p.DemuxPacketConn
	punch      *p2p.PunchCoordinator
	mapper     *p2p.PortMapper
	transport  *quic.Transport
	qListener  *quic.Listener
	streamLn   *streamListener
	httpServer *http.Server
	port       int
	lastProbe  p2p.ProbeResult
	closed     bool

	// relayStreamLn serves end-to-end TLS connections accepted over an optional kong-relay tunnel
	// even if P2P UDP listening is toggled off.
	relayMu       sync.Mutex
	relayStreamLn *streamListener
	relayHTTP     *http.Server
}

func newP2PListenerService(s *Server, cert tls.Certificate, fp string) *p2pListenerService {
	return &p2pListenerService{
		owner:  s,
		cert:   cert,
		fp:     fp,
		mapper: p2p.NewPortMapper(),
	}
}

func (p *p2pListenerService) Port() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.port
}

func (p *p2pListenerService) LastProbe() p2p.ProbeResult {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.lastProbe
}

// Reconcile starts or stops the UDP + QUIC P2P listener according to settings.
func (p *p2pListenerService) Reconcile(wantP2P bool, preferredPort int) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return 0, nil
	}
	if !wantP2P {
		p.stopLocked()
		return 0, nil
	}
	explicitAddr := strings.TrimSpace(p.owner.cfg.P2PListenAddr)
	if isTestBinary() && explicitAddr == "" {
		return p.port, nil
	}
	if p.qListener != nil {
		return p.port, nil
	}

	var pc net.PacketConn
	var err error
	if explicitAddr != "" {
		pc, err = net.ListenPacket("udp", explicitAddr)
	} else {
		tryPorts := []int{}
		if preferredPort > 0 {
			tryPorts = append(tryPorts, preferredPort)
		} else {
			tryPorts = append(tryPorts, defaultDirectPort)
		}
		tryPorts = append(tryPorts, 0)
		for _, port := range tryPorts {
			pc, err = net.ListenPacket("udp", fmt.Sprintf(":%d", port))
			if err == nil {
				break
			}
		}
	}
	if err != nil {
		return 0, err
	}

	udpAddr, _ := pc.LocalAddr().(*net.UDPAddr)
	port := 0
	if udpAddr != nil {
		port = udpAddr.Port
	}

	demux := p2p.NewDemuxPacketConn(pc)
	punchCoord := p2p.NewPunchCoordinator(demux)
	limiter := newP2PRateLimiter()
	tr := &quic.Transport{
		Conn: demux.QUICConn(),
		VerifySourceAddress: func(_ net.Addr) bool {
			return !limiter.Allow(time.Now())
		},
	}
	tlsCfg := &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{p.cert},
		NextProtos:   []string{p2p.ALPN},
	}
	qCfg := &quic.Config{
		KeepAlivePeriod: 15 * time.Second,
		MaxIdleTimeout:  60 * time.Second,
	}
	qLn, err := tr.Listen(tlsCfg, qCfg)
	if err != nil {
		_ = tr.Close()
		_ = demux.Close()
		return 0, err
	}

	streamLn := newStreamListener(pc.LocalAddr())
	httpSrv := &http.Server{
		Handler:           p.owner.remoteServeHandler(p.owner.authorizeP2PRequest),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	p.demux = demux
	p.punch = punchCoord
	p.transport = tr
	p.qListener = qLn
	p.streamLn = streamLn
	p.httpServer = httpSrv
	p.port = port

	go func() {
		if sErr := httpSrv.Serve(streamLn); sErr != nil && !errors.Is(sErr, http.ErrServerClosed) && !errors.Is(sErr, net.ErrClosed) {
			p.owner.logger.Printf("p2p QUIC HTTP server error: %v", sErr)
		}
	}()
	go p.acceptQUICLoop(qLn, streamLn)
	return port, nil
}

func (p *p2pListenerService) acceptQUICLoop(qLn *quic.Listener, streamLn *streamListener) {
	sem := make(chan struct{}, p2pMaxConcurrentQUICConns)
	for {
		conn, err := qLn.Accept(context.Background())
		if err != nil {
			return
		}
		select {
		case sem <- struct{}{}:
		default:
			_ = conn.CloseWithError(0x01, "too many concurrent P2P connections")
			continue
		}
		go func(qc *quic.Conn) {
			defer func() {
				<-sem
				_ = qc.CloseWithError(0, "")
			}()
			for {
				stream, sErr := qc.AcceptStream(qc.Context())
				if sErr != nil {
					return
				}
				sc := p2p.NewStreamConn(stream, qc.LocalAddr(), qc.RemoteAddr())
				if !streamLn.Push(sc) {
					return
				}
			}
		}(conn)
	}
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

// Probe performs an on-demand P2P probe (global IPv6, LAN IPv4, optional NAT-PMP/UPnP,
// and multi-STUN NAT classification) without spawning background polling timers.
func (p *p2pListenerService) Probe(ctx context.Context, force bool) p2p.ProbeResult {
	p.mu.Lock()
	if p.closed || p.demux == nil || p.port <= 0 {
		p.mu.Unlock()
		return p2p.ProbeResult{NATType: p2p.NATUnknown}
	}
	if !force && !p.lastProbe.ProbedAt.IsZero() && time.Since(p.lastProbe.ProbedAt) < p2pProbeCacheTTL {
		cp := p.lastProbe
		p.mu.Unlock()
		return cp
	}
	demux := p.demux
	port := p.port
	mapper := p.mapper
	p.mu.Unlock()

	p.owner.mu.Lock()
	var stunServers []string
	if raw := strings.TrimSpace(p.owner.settings.STUNServers); raw != "" {
		for _, part := range strings.Split(raw, ",") {
			if s := strings.TrimSpace(part); s != "" {
				stunServers = append(stunServers, s)
			}
		}
	}
	if len(stunServers) == 0 && len(p.owner.cfg.STUNServers) > 0 {
		stunServers = append([]string(nil), p.owner.cfg.STUNServers...)
	}
	p.owner.mu.Unlock()

	res := p2p.ProbeResult{
		NATType:  p2p.NATUnknown,
		ProbedAt: time.Now().UTC(),
	}
	seenCand := make(map[string]struct{})
	addCand := func(kind, addr string, prio int) {
		addr = strings.TrimSpace(addr)
		if addr == "" {
			return
		}
		key := kind + "|" + addr
		if _, ok := seenCand[key]; ok {
			return
		}
		seenCand[key] = struct{}{}
		res.Candidates = append(res.Candidates, p2p.Candidate{Kind: kind, Addr: addr, Priority: prio})
	}
	seenPub := make(map[string]struct{})
	addPub := func(ep string) {
		if ep == "" {
			return
		}
		if _, ok := seenPub[ep]; !ok {
			seenPub[ep] = struct{}{}
			res.PublicEndpoints = append(res.PublicEndpoints, ep)
		}
	}

	// 1. Global IPv6 addresses (zero-NAT direct QUIC!)
	if !isTestBinary() || strings.TrimSpace(p.owner.cfg.P2PListenAddr) == "" {
		for _, ip6 := range p2p.EnumerateGlobalIPv6s() {
			hp := net.JoinHostPort(ip6.String(), strconv.Itoa(port))
			res.IPv6Addrs = append(res.IPv6Addrs, hp)
			addCand("ipv6", hp, 120)
			addPub("quic://" + hp)
		}
	}

	// 2. Router NAT-PMP / UPnP IGD port mapping (strict 1.5s budget, skipped in tests)
	if !isTestBinary() && mapper != nil {
		if m, err := mapper.EnsureMapping(ctx, port); err == nil && m != nil {
			if addr := m.Addr(); addr != "" {
				res.UPnPAddr = addr
				addCand("upnp", addr, 110)
				addPub("quic://" + addr)
			}
		}
	}

	// 3. Multi-STUN NAT classification over the shared UDP socket
	if !isTestBinary() || len(stunServers) > 0 {
		natType, mapped, err := p2p.DiscoverNAT(ctx, demux, stunServers)
		if err == nil && mapped != nil {
			res.NATType = natType
			res.PublicAddr = mapped.String()
			addCand("srflx", mapped.String(), 80)
			if natType == p2p.NATPublic {
				addPub("quic://" + mapped.String())
			}
		}
	}

	// If UPnP succeeded and STUN failed or reported cone, treat reachability as public-capable.
	if res.UPnPAddr != "" && (res.NATType == p2p.NATUnknown || res.NATType == p2p.NATCone) {
		res.NATType = p2p.NATPublic
	}

	// 4. Local bound address / LAN candidates (helpful for hairpin / test loopback / multi-VLAN)
	if localUDP, ok := demux.LocalAddr().(*net.UDPAddr); ok && localUDP.IP != nil && !localUDP.IP.IsUnspecified() {
		addCand("lan", localUDP.String(), 60)
	}
	for _, ip4 := range p2p.EnumeratePrivateLANIPv4s() {
		addCand("lan", net.JoinHostPort(ip4.String(), strconv.Itoa(port)), 50)
	}

	p.mu.Lock()
	p.lastProbe = res
	p.mu.Unlock()

	p.owner.applyP2PProbeResult(res)
	return res
}

// AcceptOffer validates a peer's PunchOffer against an active paired bearer token,
// fires bounded asynchronous UDP hole-punching packets toward the peer's candidates,
// and returns a signed PunchAnswer immediately so the caller can publish it via iCloud.
func (p *p2pListenerService) AcceptOffer(ctx context.Context, offer p2p.PunchOffer, punchToken string) (p2p.PunchAnswer, error) {
	if strings.TrimSpace(punchToken) == "" {
		return p2p.PunchAnswer{}, errors.New("missing punch token")
	}
	if p.owner.pairing == nil || p.owner.pairing.authenticate(punchToken) == "" {
		return p2p.PunchAnswer{}, errors.New("invalid or revoked punch token")
	}
	key := p2p.DerivePunchKey(punchToken)
	if !p2p.VerifyOffer(offer, key, time.Now()) {
		return p2p.PunchAnswer{}, errors.New("punch offer HMAC invalid or expired")
	}
	if strings.TrimSpace(offer.TargetHostID) != "" && strings.TrimSpace(offer.TargetHostID) != p.owner.hostID {
		return p2p.PunchAnswer{}, errors.New("punch offer target host mismatch")
	}

	p.mu.Lock()
	pc := p.punch
	p.mu.Unlock()
	if pc == nil {
		return p2p.PunchAnswer{}, errors.New("P2P listener is disabled")
	}

	probe := p.Probe(ctx, false)
	ans := p2p.PunchAnswer{
		SessionID:  offer.SessionID,
		FromHostID: p.owner.hostID,
		NATType:    probe.NATType,
		Candidates: probe.Candidates,
		SentAtUnix: time.Now().Unix(),
	}
	ans.HMAC = p2p.SignAnswer(ans, key)

	// Start bounded asynchronous hole punching (max 10s) right away so our NAT opens
	// before the peer even finishes receiving our PunchAnswer!
	go func() {
		punchCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, _ = pc.Punch(punchCtx, offer.SessionID, key, offer.Candidates, probe.NATType, offer.NATType)
	}()

	return ans, nil
}

func (p *p2pListenerService) stopLocked() {
	if p.httpServer != nil {
		_ = p.httpServer.Close()
		p.httpServer = nil
	}
	if p.streamLn != nil {
		_ = p.streamLn.Close()
		p.streamLn = nil
	}
	if p.qListener != nil {
		_ = p.qListener.Close()
		p.qListener = nil
	}
	if p.transport != nil {
		_ = p.transport.Close()
		p.transport = nil
	}
	if p.demux != nil {
		_ = p.demux.Close()
		p.demux = nil
	}
	p.punch = nil
	p.port = 0
}

func (p *p2pListenerService) Close() {
	p.mu.Lock()
	p.closed = true
	p.stopLocked()
	mapper := p.mapper
	p.mu.Unlock()
	if mapper != nil {
		mapper.Close()
	}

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

func (s *Server) applyP2PProbeResult(res p2p.ProbeResult) {
	s.mu.Lock()
	next := s.network
	next.NATType = string(res.NATType)
	next.PublicAddresses = append([]string(nil), res.PublicEndpoints...)
	changed := next.NATType != s.network.NATType || strings.Join(next.PublicAddresses, ",") != strings.Join(s.network.PublicAddresses, ",")
	s.network = next
	if changed {
		s.broadcastAllLocked("network_changed", nil)
	}
	s.mu.Unlock()
}
