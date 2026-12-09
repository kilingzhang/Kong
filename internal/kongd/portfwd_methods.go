//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/meshconn"
	"kong/internal/transport/portfwd"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const portfwdMaxTicketStoreSize = 512

type portfwdTicketEntry struct {
	principalKey string
	targetHost   string
	targetPort   int
	expiresAt    time.Time
}

type portfwdModule struct {
	owner         *Server
	mu            sync.Mutex
	tickets       map[string]portfwdTicketEntry
	activeConns   map[io.Closer]struct{}
	closed        bool
	activeStreams atomic.Int64
	browseStreams atomic.Int64
	streamSeq     atomic.Uint64
	idleTimeoutNs atomic.Int64
	listeners     *portfwd.ListenerManager
}

func newPortfwdModule(s *Server) *portfwdModule {
	pm := &portfwdModule{
		owner:       s,
		tickets:     make(map[string]portfwdTicketEntry),
		activeConns: make(map[io.Closer]struct{}),
	}
	pm.idleTimeoutNs.Store(int64(portfwd.DefaultIdleTimeout))
	pm.listeners = portfwd.NewListenerManager(portfwd.ListenerManagerOptions{
		DialTunnel:       pm.dialRuleTunnel,
		IdleTimeout:      portfwd.DefaultIdleTimeout,
		MaxActiveStreams: portfwd.DefaultMaxConcurrentStreams,
	})
	return pm
}

func (m *portfwdModule) Name() string           { return "portfwd" }
func (m *portfwdModule) Register(*Server) error { return nil }

func (m *portfwdModule) Close() error {
	m.mu.Lock()
	m.closed = true
	m.tickets = make(map[string]portfwdTicketEntry)
	conns := make([]io.Closer, 0, len(m.activeConns))
	for c := range m.activeConns {
		conns = append(conns, c)
	}
	m.activeConns = nil
	listeners := m.listeners
	m.mu.Unlock()

	for _, c := range conns {
		_ = c.Close()
	}
	if listeners != nil {
		listeners.CloseAll()
	}
	return nil
}

func (m *portfwdModule) idleTimeout() time.Duration {
	if ns := m.idleTimeoutNs.Load(); ns > 0 {
		return time.Duration(ns)
	}
	return portfwd.DefaultIdleTimeout
}

func (m *portfwdModule) tryAcquireStream() bool {
	for {
		cur := m.activeStreams.Load()
		if cur >= portfwd.DefaultMaxConcurrentStreams {
			return false
		}
		if m.activeStreams.CompareAndSwap(cur, cur+1) {
			return true
		}
	}
}

func (m *portfwdModule) releaseStream() {
	m.activeStreams.Add(-1)
}

func (m *portfwdModule) nextStreamID() string {
	return "pf-" + strconv.FormatUint(m.streamSeq.Add(1), 10)
}

func (m *portfwdModule) trackConns(a, b io.Closer) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return false
	}
	if m.activeConns == nil {
		m.activeConns = make(map[io.Closer]struct{})
	}
	m.activeConns[a] = struct{}{}
	m.activeConns[b] = struct{}{}
	return true
}

func (m *portfwdModule) untrackConns(a, b io.Closer) {
	m.mu.Lock()
	delete(m.activeConns, a)
	delete(m.activeConns, b)
	m.mu.Unlock()
}

func (m *portfwdModule) issueTicket(principalKey, targetHost string, targetPort int, now time.Time) (string, time.Time) {
	tok := randomHex(20)
	exp := now.Add(portfwd.DefaultTicketTTL)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return "", time.Time{}
	}
	for k, v := range m.tickets {
		if !now.Before(v.expiresAt) {
			delete(m.tickets, k)
		}
	}
	if len(m.tickets) >= portfwdMaxTicketStoreSize {
		var oldestKey string
		var oldestExp time.Time
		for k, v := range m.tickets {
			if oldestKey == "" || v.expiresAt.Before(oldestExp) {
				oldestKey = k
				oldestExp = v.expiresAt
			}
		}
		if oldestKey != "" {
			delete(m.tickets, oldestKey)
		}
	}
	m.tickets[tok] = portfwdTicketEntry{
		principalKey: principalKey,
		targetHost:   targetHost,
		targetPort:   targetPort,
		expiresAt:    exp,
	}
	return tok, exp
}

func (m *portfwdModule) consumeTicket(tok, principalKey, reqHost string, reqPort int, now time.Time) (portfwdTicketEntry, bool) {
	tok = strings.TrimSpace(tok)
	if tok == "" || principalKey == "" {
		return portfwdTicketEntry{}, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return portfwdTicketEntry{}, false
	}
	ent, ok := m.tickets[tok]
	if !ok {
		return portfwdTicketEntry{}, false
	}
	if !now.Before(ent.expiresAt) {
		delete(m.tickets, tok)
		return portfwdTicketEntry{}, false
	}
	if ent.principalKey != principalKey {
		return portfwdTicketEntry{}, false
	}
	if reqHost != "" && !strings.EqualFold(ent.targetHost, reqHost) {
		return portfwdTicketEntry{}, false
	}
	if reqPort > 0 && ent.targetPort != reqPort {
		return portfwdTicketEntry{}, false
	}
	delete(m.tickets, tok)
	return ent, true
}

func (m *portfwdModule) dialRuleTunnel(ctx context.Context, spec kongproto.PortForwardSpec) (net.Conn, error) {
	s := m.owner
	if s == nil {
		return nil, errors.New("portfwd: server unavailable")
	}
	if !s.IsLocalNodeID(spec.NodeID) {
		if s.transports.peerHub == nil {
			return nil, errors.New("portfwd: peer hub unavailable")
		}
		cli, ok := s.transports.peerHub.PeerClient(spec.NodeID)
		if !ok || cli == nil {
			return nil, fmt.Errorf("portfwd: mesh node %q is offline", spec.NodeID)
		}
		directSpec := spec
		directSpec.NodeID = ""
		return kongrpc.PortForwardDialFunc(cli)(ctx, directSpec)
	}
	if s.isOwnListeningPort(spec.TargetPort) {
		return nil, errors.New("portfwd: refusing to bridge kong server listening port")
	}
	allowLAN := s.remoteHost != nil && s.remoteHost.PortForwardAllowLAN()
	if err := portfwd.ValidateTarget(spec.TargetHost, spec.TargetPort, allowLAN); err != nil {
		return nil, err
	}
	if !m.tryAcquireStream() {
		return nil, portfwd.ErrStreamLimitReached
	}
	conn, err := dialPortfwdTarget(ctx, spec.TargetHost, spec.TargetPort)
	if err != nil {
		m.releaseStream()
		return nil, err
	}
	return &releaseStreamConn{Conn: conn, release: m.releaseStream}, nil
}

type releaseStreamConn struct {
	net.Conn
	releaseOnce sync.Once
	release     func()
}

func (c *releaseStreamConn) Close() error {
	err := c.Conn.Close()
	c.releaseOnce.Do(func() {
		if c.release != nil {
			c.release()
		}
	})
	return err
}

func (c *releaseStreamConn) CloseWrite() error {
	if cw, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return errors.ErrUnsupported
}

// PortForwardAllowLAN reports whether node policy permits forwarding to private LAN addresses.
func (m *RemoteHostManager) PortForwardAllowLAN() bool {
	if m == nil {
		return false
	}
	return m.Settings().PortForwardAllowLAN
}

// SetPortForwardIdleTimeout configures the idle inactivity timeout for portfwd tunnels on s.
func (s *Server) SetPortForwardIdleTimeout(d time.Duration) {
	if s == nil || d <= 0 {
		return
	}
	s.portfwdState().idleTimeoutNs.Store(int64(d))
}

func (s *Server) portfwdState() *portfwdModule {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, mod := range s.modules {
		if pm, ok := mod.(*portfwdModule); ok {
			return pm
		}
	}
	pm := newPortfwdModule(s)
	s.modules = append(s.modules, pm)
	return pm
}

func portfwdPrincipalKey(p kongproto.Principal) string {
	if id := strings.TrimSpace(p.PairedClientID); id != "" {
		return "paired:" + id
	}
	if isPrincipalLocal(p) {
		if p.UID != nil {
			return "local:uid:" + strconv.Itoa(*p.UID)
		}
		return "local:internal"
	}
	if p.TailnetUserID != 0 {
		return "ts:uid:" + strconv.FormatInt(p.TailnetUserID, 10)
	}
	if login := strings.ToLower(strings.TrimSpace(p.TailnetLogin)); login != "" {
		return "ts:login:" + login
	}
	if node := strings.ToLower(strings.TrimSpace(p.TailnetNode)); node != "" {
		return "ts:node:" + node
	}
	return "unverified"
}

func (s *Server) auditPortfwd(event string, p kongproto.Principal, streamID, target, result, detail string) {
	if s == nil || s.remoteHost == nil {
		return
	}
	s.remoteHost.Audit(kongproto.RemoteHostAuditRecord{
		Event:           event,
		PrincipalKind:   p.Kind,
		DesktopDeviceID: p.PairedClientID,
		SessionID:       streamID,
		Target:          target,
		Result:          result,
		Detail:          detail,
	})
}

func (s *Server) portfwdTicket(_ context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	if !canManageDevice(p) {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Issuing a port forward ticket requires an authenticated owner or paired device.")
	}
	var in struct {
		TargetHost string `json:"target_host"`
		TargetPort int    `json:"target_port"`
	}
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	targetHost := portfwd.NormalizeHost(in.TargetHost)
	if targetHost == "" {
		targetHost = "127.0.0.1"
	}
	if s.isOwnListeningPort(in.TargetPort) {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "refusing to bridge kong server listening port")
	}
	allowLAN := s.remoteHost != nil && s.remoteHost.PortForwardAllowLAN()
	if err := portfwd.ValidateTarget(targetHost, in.TargetPort, allowLAN); err != nil {
		if errors.Is(err, portfwd.ErrInvalidTarget) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, err.Error())
	}
	pm := s.portfwdState()
	tok, exp := pm.issueTicket(portfwdPrincipalKey(p), targetHost, in.TargetPort, time.Now())
	if tok == "" {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, "portfwd service unavailable")
	}
	return kongproto.PortForwardTicket{
		Ticket:      tok,
		TargetHost:  targetHost,
		TargetPort:  in.TargetPort,
		ExpiresAtMs: exp.UnixMilli(),
	}, nil
}

func (s *Server) portfwdList(_ context.Context, p kongproto.Principal, _ json.RawMessage) (any, *kongproto.APIError) {
	if !canManageDevice(p) {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Listing port forwards requires an authenticated owner or paired device.")
	}
	return s.portfwdState().listeners.List(), nil
}

func (s *Server) portfwdOpen(_ context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	if !canManageDevice(p) {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Opening a port forward requires an authenticated owner or paired device.")
	}
	var spec kongproto.PortForwardSpec
	if err := json.Unmarshal(payload, &spec); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	spec.TargetHost = portfwd.NormalizeHost(spec.TargetHost)
	if spec.TargetHost == "" {
		spec.TargetHost = "127.0.0.1"
	}
	if s.IsLocalNodeID(spec.NodeID) {
		if s.isOwnListeningPort(spec.TargetPort) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "refusing to bridge kong server listening port")
		}
		allowLAN := s.remoteHost != nil && s.remoteHost.PortForwardAllowLAN()
		if err := portfwd.ValidateTarget(spec.TargetHost, spec.TargetPort, allowLAN); err != nil {
			if errors.Is(err, portfwd.ErrInvalidTarget) {
				return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
			}
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, err.Error())
		}
	} else if err := portfwd.ValidateTarget(spec.TargetHost, spec.TargetPort, true); err != nil {
		if errors.Is(err, portfwd.ErrInvalidTarget) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, err.Error())
	}
	st, err := s.portfwdState().listeners.Open(spec)
	if err != nil {
		if errors.Is(err, portfwd.ErrRuleExists) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeConflict, 409, err.Error())
		}
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	return st, nil
}

func (s *Server) portfwdClose(_ context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	if !canManageDevice(p) {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Closing a port forward requires an authenticated owner or paired device.")
	}
	var in struct {
		RuleID string `json:"rule_id"`
	}
	if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.RuleID) == "" {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "rule_id is required")
	}
	if err := s.portfwdState().listeners.Close(in.RuleID); err != nil {
		if errors.Is(err, portfwd.ErrRuleNotFound) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, err.Error())
		}
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	return map[string]bool{"ok": true}, nil
}

func (s *Server) handlePortfwdTunnelHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	p := principalFromContext(r.Context())
	if !s.checkAdmission(p) || !canManageDevice(p) {
		http.Error(w, "forbidden portfwd caller", http.StatusForbidden)
		return
	}
	if err := portfwd.ValidateUpgradeRequest(r); err != nil {
		w.Header().Set("Upgrade", portfwd.UpgradeProtocol)
		w.Header().Set("Connection", "Upgrade")
		http.Error(w, "upgrade to "+portfwd.UpgradeProtocol+" required", http.StatusUpgradeRequired)
		return
	}

	q := r.URL.Query()
	ticket := strings.TrimSpace(q.Get("ticket"))
	if ticket == "" {
		ticket = strings.TrimSpace(r.Header.Get("X-Kong-Portfwd-Ticket"))
	}
	reqHost := portfwd.NormalizeHost(q.Get("target_host"))
	reqPort := 0
	if rawPort := strings.TrimSpace(q.Get("target_port")); rawPort != "" {
		parsedPort, pErr := strconv.Atoi(rawPort)
		if pErr != nil || parsedPort < 1 || parsedPort > 65535 {
			http.Error(w, "invalid target_port", http.StatusBadRequest)
			return
		}
		reqPort = parsedPort
	}

	pm := s.portfwdState()
	ent, ok := pm.consumeTicket(ticket, portfwdPrincipalKey(p), reqHost, reqPort, time.Now())
	if !ok {
		s.auditPortfwd("portfwd.connect", p, "", reqHost, "denied", "invalid_or_expired_ticket")
		http.Error(w, "invalid or expired portfwd ticket", http.StatusForbidden)
		return
	}

	targetAddr := net.JoinHostPort(ent.targetHost, strconv.Itoa(ent.targetPort))
	allowLAN := s.remoteHost != nil && s.remoteHost.PortForwardAllowLAN()
	if s.isOwnListeningPort(ent.targetPort) || portfwd.ValidateTarget(ent.targetHost, ent.targetPort, allowLAN) != nil {
		s.auditPortfwd("portfwd.connect", p, "", targetAddr, "denied", "policy_denied")
		http.Error(w, "forbidden portfwd target", http.StatusForbidden)
		return
	}
	if !pm.tryAcquireStream() {
		s.auditPortfwd("portfwd.connect", p, "", targetAddr, "denied", "stream_limit")
		http.Error(w, "portfwd active stream limit exceeded", http.StatusTooManyRequests)
		return
	}
	defer pm.releaseStream()

	targetConn, err := dialPortfwdTarget(r.Context(), ent.targetHost, ent.targetPort)
	if err != nil {
		s.auditPortfwd("portfwd.connect", p, "", targetAddr, "error", "dial_failed")
		http.Error(w, "target dial failed", http.StatusBadGateway)
		return
	}

	meshconn.SetRequestLane(r.Context(), kongproto.LaneInteractive)
	clientConn, err := portfwd.ServeUpgrade(w, r)
	if err != nil {
		_ = targetConn.Close()
		s.auditPortfwd("portfwd.connect", p, "", targetAddr, "error", "upgrade_failed")
		return
	}
	clientConn = wrapPortfwdIrohCloseWrite(clientConn)
	if !pm.trackConns(clientConn, targetConn) {
		_ = clientConn.Close()
		_ = targetConn.Close()
		return
	}
	defer pm.untrackConns(clientConn, targetConn)

	streamID := pm.nextStreamID()
	s.auditPortfwd("portfwd.connect", p, streamID, targetAddr, "ok", "")

	started := time.Now()
	pipeErr := portfwd.PipeHalfClose(clientConn, targetConn, pm.idleTimeout())
	closeRes := "closed"
	if errors.Is(pipeErr, portfwd.ErrIdleTimeout) {
		closeRes = "timeout"
	} else if pipeErr != nil {
		closeRes = "error"
	}
	s.auditPortfwd("portfwd.close", p, streamID, targetAddr, closeRes, fmt.Sprintf("duration_ms=%d", time.Since(started).Milliseconds()))
}

func dialPortfwdTarget(ctx context.Context, host string, port int) (net.Conn, error) {
	d := &net.Dialer{Timeout: portfwd.DefaultDialTimeout}
	portStr := strconv.Itoa(port)
	if strings.EqualFold(host, "localhost") {
		conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort("127.0.0.1", portStr))
		if err == nil {
			return conn, nil
		}
		if conn6, err6 := d.DialContext(ctx, "tcp", net.JoinHostPort("::1", portStr)); err6 == nil {
			return conn6, nil
		}
		return nil, err
	}
	return d.DialContext(ctx, "tcp", net.JoinHostPort(host, portStr))
}

// wrapPortfwdIrohCloseWrite lets a forwarded connection that arrived on a
// link half-close its stream, so the far side sees EOF while replies flow.
func wrapPortfwdIrohCloseWrite(conn net.Conn) net.Conn {
	cur := conn
	for cur != nil {
		if lc, ok := cur.(*meshconn.LinkConn); ok {
			return &portfwdCloseWriteConn{Conn: conn, closeWrite: lc.Stream.CloseWrite}
		}
		unwrapped, ok := cur.(interface{ NetConn() net.Conn })
		if !ok {
			break
		}
		cur = unwrapped.NetConn()
	}
	return conn
}

type portfwdCloseWriteConn struct {
	net.Conn
	closeWrite func() error
}

func (c *portfwdCloseWriteConn) CloseWrite() error {
	if c.closeWrite != nil {
		return c.closeWrite()
	}
	return errors.ErrUnsupported
}
