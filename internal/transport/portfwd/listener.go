package portfwd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"kong/internal/kongproto"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var (
	// ErrRuleExists indicates a rule with the same RuleID is already active.
	ErrRuleExists = errors.New("portfwd: rule already exists")

	// ErrRuleNotFound indicates no active forwarding rule matches the requested RuleID.
	ErrRuleNotFound = errors.New("portfwd: rule not found")

	// ErrStreamLimitReached indicates the concurrent active stream limit has been reached.
	ErrStreamLimitReached = errors.New("portfwd: active stream limit reached")
)

// TunnelDialFunc dials an authenticated remote duplex stream for spec.
type TunnelDialFunc func(ctx context.Context, spec kongproto.PortForwardSpec) (net.Conn, error)

// ListenerManagerOptions configures a client-side on-demand TCP ListenerManager.
type ListenerManagerOptions struct {
	DialTunnel       TunnelDialFunc
	IdleTimeout      time.Duration
	DialTimeout      time.Duration
	MaxActiveStreams int
}

type managedRule struct {
	spec          kongproto.PortForwardSpec
	localAddr     string
	ln            net.Listener
	ctx           context.Context
	cancel        context.CancelFunc
	done          chan struct{}
	activeStreams atomic.Int64
	totalStreams  atomic.Uint64
	mu            sync.Mutex
	closed        bool
	conns         map[io.Closer]struct{}
}

func (r *managedRule) status() kongproto.PortForwardRuleStatus {
	return kongproto.PortForwardRuleStatus{
		RuleID:        r.spec.RuleID,
		LocalAddr:     r.localAddr,
		TargetHost:    r.spec.TargetHost,
		TargetPort:    r.spec.TargetPort,
		NodeID:        r.spec.NodeID,
		ActiveStreams: int(r.activeStreams.Load()),
		TotalStreams:  r.totalStreams.Load(),
	}
}

func (r *managedRule) trackConns(a, b io.Closer) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return false
	}
	if r.conns == nil {
		r.conns = make(map[io.Closer]struct{})
	}
	r.conns[a] = struct{}{}
	r.conns[b] = struct{}{}
	return true
}

func (r *managedRule) untrackConns(a, b io.Closer) {
	r.mu.Lock()
	delete(r.conns, a)
	delete(r.conns, b)
	r.mu.Unlock()
}

func (r *managedRule) closeAllConns() {
	r.mu.Lock()
	r.closed = true
	conns := make([]io.Closer, 0, len(r.conns))
	for c := range r.conns {
		conns = append(conns, c)
	}
	r.conns = nil
	r.mu.Unlock()
	for _, c := range conns {
		_ = c.Close()
	}
}

// ListenerManager manages on-demand loopback TCP listeners for port forwarding rules.
// When zero rules are open, zero listeners are bound and zero goroutines run.
type ListenerManager struct {
	dialTunnel       TunnelDialFunc
	idleTimeout      time.Duration
	dialTimeout      time.Duration
	maxActiveStreams int64
	activeStreams    atomic.Int64
	nextRuleSeq      atomic.Uint64
	mu               sync.Mutex
	rules            map[string]*managedRule
}

// NewListenerManager constructs an idle ListenerManager with zero goroutines and listeners.
func NewListenerManager(opts ListenerManagerOptions) *ListenerManager {
	idle := opts.IdleTimeout
	if idle <= 0 {
		idle = DefaultIdleTimeout
	}
	dialTimeout := opts.DialTimeout
	if dialTimeout <= 0 {
		dialTimeout = 15 * time.Second
	}
	maxStreams := opts.MaxActiveStreams
	if maxStreams <= 0 {
		maxStreams = DefaultMaxConcurrentStreams
	}
	return &ListenerManager{
		dialTunnel:       opts.DialTunnel,
		idleTimeout:      idle,
		dialTimeout:      dialTimeout,
		maxActiveStreams: int64(maxStreams),
		rules:            make(map[string]*managedRule),
	}
}

// Open validates spec, binds a loopback listener on 127.0.0.1:<localPort> (or :0),
// and starts accepting connections for that rule on demand.
func (m *ListenerManager) Open(spec kongproto.PortForwardSpec) (kongproto.PortForwardRuleStatus, error) {
	if m == nil || m.dialTunnel == nil {
		return kongproto.PortForwardRuleStatus{}, errors.New("portfwd: tunnel dialer unavailable")
	}
	targetHost := NormalizeHost(spec.TargetHost)
	if targetHost == "" {
		targetHost = "127.0.0.1"
	}
	if err := ValidateTarget(targetHost, spec.TargetPort, true); err != nil {
		return kongproto.PortForwardRuleStatus{}, err
	}
	bindAddr, err := NormalizeLocalBind(spec.LocalBind, spec.TargetPort)
	if err != nil {
		return kongproto.PortForwardRuleStatus{}, err
	}

	ruleID := strings.TrimSpace(spec.RuleID)
	if ruleID == "" {
		ruleID = "pf-" + strconv.FormatUint(m.nextRuleSeq.Add(1), 10)
	}
	normSpec := kongproto.PortForwardSpec{
		RuleID:     ruleID,
		LocalBind:  bindAddr,
		TargetHost: targetHost,
		TargetPort: spec.TargetPort,
		NodeID:     strings.TrimSpace(spec.NodeID),
	}

	m.mu.Lock()
	if _, exists := m.rules[ruleID]; exists {
		m.mu.Unlock()
		return kongproto.PortForwardRuleStatus{}, fmt.Errorf("%w: %s", ErrRuleExists, ruleID)
	}
	ln, err := net.Listen("tcp", bindAddr)
	if err != nil {
		m.mu.Unlock()
		return kongproto.PortForwardRuleStatus{}, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	rule := &managedRule{
		spec:      normSpec,
		localAddr: ln.Addr().String(),
		ln:        ln,
		ctx:       ctx,
		cancel:    cancel,
		done:      make(chan struct{}),
	}
	rule.spec.LocalBind = rule.localAddr
	m.rules[ruleID] = rule
	m.mu.Unlock()

	go m.acceptLoop(rule)
	return rule.status(), nil
}

// Close stops one forwarding rule, closes its listener, and terminates active streams.
func (m *ListenerManager) Close(ruleID string) error {
	if m == nil {
		return ErrRuleNotFound
	}
	id := strings.TrimSpace(ruleID)
	m.mu.Lock()
	rule, ok := m.rules[id]
	if ok {
		delete(m.rules, id)
	}
	m.mu.Unlock()
	if !ok {
		return fmt.Errorf("%w: %s", ErrRuleNotFound, id)
	}
	m.stopRule(rule)
	return nil
}

// CloseAll closes all open forwarding rules and returns to 0 listeners and 0 goroutines.
func (m *ListenerManager) CloseAll() {
	if m == nil {
		return
	}
	m.mu.Lock()
	rules := make([]*managedRule, 0, len(m.rules))
	for _, r := range m.rules {
		rules = append(rules, r)
	}
	m.rules = make(map[string]*managedRule)
	m.mu.Unlock()
	for _, r := range rules {
		m.stopRule(r)
	}
}

// List returns the live status of all open forwarding rules sorted by RuleID.
func (m *ListenerManager) List() []kongproto.PortForwardRuleStatus {
	if m == nil {
		return []kongproto.PortForwardRuleStatus{}
	}
	m.mu.Lock()
	out := make([]kongproto.PortForwardRuleStatus, 0, len(m.rules))
	for _, r := range m.rules {
		out = append(out, r.status())
	}
	m.mu.Unlock()
	sort.Slice(out, func(i, j int) bool {
		return out[i].RuleID < out[j].RuleID
	})
	return out
}

// ActiveStreamCount returns the total number of active streams across all rules.
func (m *ListenerManager) ActiveStreamCount() int {
	if m == nil {
		return 0
	}
	return int(m.activeStreams.Load())
}

func (m *ListenerManager) stopRule(rule *managedRule) {
	rule.cancel()
	_ = rule.ln.Close()
	rule.closeAllConns()
	<-rule.done
}

func (m *ListenerManager) tryAcquireStreamSlot() bool {
	for {
		cur := m.activeStreams.Load()
		if cur >= m.maxActiveStreams {
			return false
		}
		if m.activeStreams.CompareAndSwap(cur, cur+1) {
			return true
		}
	}
}

// acceptRetryBase and acceptRetryMaxWait pace retries after a transient
// accept error. They are variables so tests can shorten the wait.
var (
	acceptRetryBase    = 20 * time.Millisecond
	acceptRetryMaxWait = time.Second
)

func (m *ListenerManager) acceptLoop(rule *managedRule) {
	defer close(rule.done)
	failures := 0
	for {
		conn, err := rule.ln.Accept()
		if err != nil {
			if rule.ctx.Err() != nil {
				return // stopping the rule closes the listener on purpose
			}
			if errors.Is(err, net.ErrClosed) {
				m.retireRule(rule)
				return
			}
			// The listener is still open, so the failure is transient:
			// descriptor pressure or an aborted handshake. Back off and keep
			// serving, as net/http does, rather than drop a rule the user set
			// up because the system ran short of descriptors for a while.
			delay := acceptRetryMaxWait
			if shifted := acceptRetryBase << failures; failures < 8 && shifted < acceptRetryMaxWait {
				delay = shifted
			}
			failures++
			select {
			case <-time.After(delay):
			case <-rule.ctx.Done():
				return
			}
			continue
		}
		failures = 0
		if !m.tryAcquireStreamSlot() {
			_ = conn.Close()
			continue
		}
		rule.activeStreams.Add(1)
		rule.totalStreams.Add(1)
		go m.serveAcceptedConn(rule, conn)
	}
}

// retireRule removes a rule whose accept loop ended on its own, so List() no
// longer reports it as open. Callers stopping a rule remove it from the map
// first, so this is a no-op for them.
func (m *ListenerManager) retireRule(rule *managedRule) {
	m.mu.Lock()
	if m.rules[rule.spec.RuleID] == rule {
		delete(m.rules, rule.spec.RuleID)
	}
	m.mu.Unlock()
	rule.cancel()
	_ = rule.ln.Close()
	rule.closeAllConns()
}

func (m *ListenerManager) serveAcceptedConn(rule *managedRule, localConn net.Conn) {
	defer func() {
		_ = localConn.Close()
		rule.activeStreams.Add(-1)
		m.activeStreams.Add(-1)
	}()

	dCtx, cancel := context.WithTimeout(rule.ctx, m.dialTimeout)
	remoteConn, err := m.dialTunnel(dCtx, rule.spec)
	cancel()
	if err != nil {
		return
	}
	defer func() { _ = remoteConn.Close() }()

	if !rule.trackConns(localConn, remoteConn) {
		return
	}
	defer rule.untrackConns(localConn, remoteConn)

	_ = PipeHalfClose(localConn, remoteConn, m.idleTimeout)
}
