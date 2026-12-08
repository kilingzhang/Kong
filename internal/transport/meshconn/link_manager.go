package meshconn

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"sort"
	"strings"
	"sync"
	"time"

	"kong/internal/irohp2p"
	"kong/internal/kongproto"
)

// LinkALPN is the QUIC protocol of the device-to-device link.
const LinkALPN = "kong-link/1"

const (
	// linkDialTimeout bounds one dial attempt.
	linkDialTimeout = 10 * time.Second
	// linkGlareWindow is how close two connections between the same pair
	// must be to count as dialed at once; then the one dialed by the lower
	// device key stays. A newer connection replaces an older one otherwise,
	// because the older one is most likely half-open after a restart.
	linkGlareWindow = 5 * time.Second
	// linkPathPoll is how often the path in use is read for the journal.
	linkPathPoll = time.Second
	// maxUnregisteredLinks bounds links from devices not in the registry
	// (pairing, first contact); registered devices are never refused.
	maxUnregisteredLinks = 64
)

// reconnectSchedule is the wait before each redial: at once, then 1, 2, 5
// and 15 seconds, then every 60 seconds with jitter, for as long as the
// device is in the registry.
var reconnectSchedule = []time.Duration{0, time.Second, 2 * time.Second, 5 * time.Second, 15 * time.Second}

const reconnectSteady = 60 * time.Second

// SessionRetryDelay is the wait before each new session attempt on a link
// that is up while the session fails (the server is starting, or refused
// the request): the reconnect schedule after its immediate first step.
func SessionRetryDelay(attempt int) time.Duration { return reconnectDelay(attempt + 1) }

func reconnectDelay(attempt int) time.Duration {
	if attempt < len(reconnectSchedule) {
		return reconnectSchedule[attempt]
	}
	// 60 s +/- 20%.
	jitter := time.Duration(rand.Int64N(int64(reconnectSteady/5)*2)) - reconnectSteady/5
	return reconnectSteady + jitter
}

// Device is what the link manager knows of another device: its key and the
// roads it can be reached on. Introduction channels (iCloud registry,
// pairing, LAN discovery, tailnet membership) fill it.
type Device struct {
	Key          string // device key: the Ed25519 Iroh endpoint ID, 64 hex
	RelayURL     string
	DirectAddrs  []string
	TailnetAddrs []string
}

// DeviceFromCard returns the device a card introduces: its key and roads.
// A card without a device key introduces none.
func DeviceFromCard(c kongproto.NodeCard) (Device, bool) {
	key := c.DeviceKey()
	if key == "" {
		return Device{}, false
	}
	return Device{
		Key:          key,
		RelayURL:     strings.TrimSpace(c.Channels.P2P.RelayURL),
		DirectAddrs:  kongproto.FilterDialableIrohDirectAddrs(c.Channels.P2P.DirectAddrs),
		TailnetAddrs: c.Channels.Tailscale.LinkAddrs(),
	}, true
}

func (d Device) peerAddr() irohp2p.PeerAddr {
	return irohp2p.PeerAddr{
		EndpointID:   d.Key,
		RelayURL:     d.RelayURL,
		DirectAddrs:  d.DirectAddrs,
		TailnetAddrs: d.TailnetAddrs,
	}
}

// LinkEvent is one link transition or path change, for the link journal.
type LinkEvent struct {
	At   time.Time
	Peer string
	// Event is "up", "down", "path_changed", "measured" (the path's delay
	// or loss moved noticeably), "connecting", "restarting" or
	// "update_required".
	Event string
	// State is where the link stands after the event, so a listener never
	// has to ask the manager back.
	State        LinkState
	Reason       string
	Path         string // "direct", "tailnet", "relay"
	Addr         string
	RTTMs        int64
	LossPermille int64
	// PeerBuild and PeerKind come from the other device's hello ("up").
	PeerBuild string
	PeerKind  string
}

// LinkStatus is a snapshot of one link.
type LinkStatus struct {
	Peer         string
	Registered   bool
	State        LinkState
	Since        time.Time
	Path         string
	Addr         string
	RTTMs        int64
	LossPermille int64
	Paths        []irohp2p.PathInfo
	Attempts     int
	LastError    string
	// PeerProtocol, PeerBuild and PeerKind come from the other device's
	// hello on the current connection.
	PeerProtocol int
	PeerBuild    string
	PeerKind     string
}

// ManagerConfig configures the link owner of a device.
type ManagerConfig struct {
	// Endpoint is the device's started Iroh endpoint.
	Endpoint irohp2p.Endpoint
	// LocalKey is this device's key.
	LocalKey string
	// OnStream receives every stream another device opens. Without it,
	// streams queue for Link.AcceptStream.
	OnStream func(l Link, s Stream)
	// OnEvent receives every transition and path change.
	OnEvent func(LinkEvent)
	// Hello states this device in the hello of every new connection: its
	// build, kind and the methods it serves. Without it the hello names
	// only the protocol.
	Hello func() kongproto.Hello
}

// Manager owns every link of a device: exactly one connection per device
// pair, used for both directions and by every feature. The server owns it on
// a computer and the app on a phone.
type Manager struct {
	cfg    ManagerConfig
	ctx    context.Context
	cancel context.CancelFunc

	mu    sync.Mutex
	links map[string]*peerLink

	// streamsMu guards the planned-stop state: while back is not nil the
	// device announced a stop, refuses new connections and streams, and
	// dials nobody; Return closes back. inflight counts the streams other
	// devices opened that are still open, and idle is closed while there
	// are none.
	streamsMu sync.Mutex
	back      chan struct{}
	inflight  int
	idle      chan struct{}
}

// NewManager starts the link owner and its accept loop.
func NewManager(cfg ManagerConfig) *Manager {
	cfg.LocalKey = normalizeKey(cfg.LocalKey)
	ctx, cancel := context.WithCancel(context.Background())
	idle := make(chan struct{})
	close(idle)
	m := &Manager{cfg: cfg, ctx: ctx, cancel: cancel, links: make(map[string]*peerLink), idle: idle}
	go m.acceptLoop()
	return m
}

func (m *Manager) allLinks() []*peerLink {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]*peerLink, 0, len(m.links))
	for _, l := range m.links {
		out = append(out, l)
	}
	return out
}

func normalizeKey(k string) string { return strings.ToLower(strings.TrimSpace(k)) }

// LocalKey is this device's key.
func (m *Manager) LocalKey() string { return m.cfg.LocalKey }

// SetDevices replaces the registry. Every device in it is kept linked, and
// redialed for as long as it stays; a device that left is never dialed again
// and its link is closed.
func (m *Manager) SetDevices(devs []Device) {
	want := make(map[string]Device, len(devs))
	for _, d := range devs {
		d.Key = normalizeKey(d.Key)
		if d.Key == "" || d.Key == m.cfg.LocalKey {
			continue
		}
		want[d.Key] = d
	}
	m.mu.Lock()
	var gone []*peerLink
	for key, l := range m.links {
		if _, ok := want[key]; !ok && l.isRegistered() {
			delete(m.links, key)
			gone = append(gone, l)
		}
	}
	var added []*peerLink
	for key, d := range want {
		l := m.links[key]
		if l == nil {
			l = newPeerLink(m, key)
			m.links[key] = l
		}
		added = append(added, l)
		l.setDevice(d)
	}
	m.mu.Unlock()
	for _, l := range gone {
		l.unregister("left the registry")
	}
	for _, l := range added {
		l.register()
	}
}

// Ensure adds one device to the registry, for pairing and first contact.
func (m *Manager) Ensure(d Device) {
	d.Key = normalizeKey(d.Key)
	if d.Key == "" || d.Key == m.cfg.LocalKey {
		return
	}
	m.mu.Lock()
	l := m.links[d.Key]
	if l == nil {
		l = newPeerLink(m, d.Key)
		m.links[d.Key] = l
	}
	m.mu.Unlock()
	l.setDevice(d)
	l.register()
}

// Remove takes one device out of the registry: it is not dialed again and
// its link closes.
func (m *Manager) Remove(key string) {
	key = normalizeKey(key)
	m.mu.Lock()
	l := m.links[key]
	if l != nil {
		delete(m.links, key)
	}
	m.mu.Unlock()
	if l != nil {
		l.unregister("removed")
	}
}

// Link returns the link to a device. Streams opened on the link of a device
// that is neither registered nor connected fail with ErrLinkDown.
func (m *Manager) Link(key string) Link {
	key = normalizeKey(key)
	m.mu.Lock()
	defer m.mu.Unlock()
	if l := m.links[key]; l != nil {
		return l
	}
	return &absentLink{key: key}
}

// Kick redials a device at once, for a contact, a push, or a registry
// update.
func (m *Manager) Kick(key string) {
	key = normalizeKey(key)
	m.mu.Lock()
	l := m.links[key]
	m.mu.Unlock()
	if l != nil {
		l.kickNow()
	}
}

// NetworkChanged tells the endpoint the local network changed and redials
// every link that is down.
func (m *Manager) NetworkChanged() {
	if m.cfg.Endpoint != nil {
		_ = m.cfg.Endpoint.NetworkChanged()
	}
	m.mu.Lock()
	links := make([]*peerLink, 0, len(m.links))
	for _, l := range m.links {
		links = append(links, l)
	}
	m.mu.Unlock()
	for _, l := range links {
		l.kickNow()
	}
}

// SetTailnet switches how the tailnet path reaches the Tailscale network.
func (m *Manager) SetTailnet(ctx context.Context, cfg irohp2p.TailnetConfig) (irohp2p.TailnetInfo, error) {
	return m.cfg.Endpoint.SetTailnet(ctx, cfg)
}

// Statuses snapshots every link, sorted by device key.
func (m *Manager) Statuses() []LinkStatus {
	m.mu.Lock()
	links := make([]*peerLink, 0, len(m.links))
	for _, l := range m.links {
		links = append(links, l)
	}
	m.mu.Unlock()
	out := make([]LinkStatus, 0, len(links))
	for _, l := range links {
		out = append(out, l.status())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Peer < out[j].Peer })
	return out
}

// Status is the snapshot of the link to the device with key, if there is one.
func (m *Manager) Status(key string) (LinkStatus, bool) {
	m.mu.Lock()
	l := m.links[normalizeKey(key)]
	m.mu.Unlock()
	if l == nil {
		return LinkStatus{}, false
	}
	return l.status(), true
}

// Close tears every link down and stops the manager. The endpoint stays
// the caller's to close.
func (m *Manager) Close() {
	m.cancel()
	m.mu.Lock()
	links := m.links
	m.links = map[string]*peerLink{}
	m.mu.Unlock()
	for _, l := range links {
		l.unregister("closed")
	}
}

func (m *Manager) emit(ev LinkEvent) {
	if m.cfg.OnEvent != nil {
		ev.At = time.Now()
		m.cfg.OnEvent(ev)
	}
}

func (m *Manager) acceptLoop() {
	var backoff time.Duration
	for {
		conn, err := m.cfg.Endpoint.Accept(m.ctx)
		if err != nil {
			if m.ctx.Err() != nil {
				return
			}
			backoff = min(max(backoff*2, 50*time.Millisecond), time.Second)
			select {
			case <-m.ctx.Done():
				return
			case <-time.After(backoff):
			}
			continue
		}
		backoff = 0
		info, err := conn.Info()
		remote := normalizeKey(info.RemoteID)
		if err != nil || remote == "" || remote == m.cfg.LocalKey || m.leavingUntil() != nil {
			_ = conn.Close()
			continue
		}
		m.mu.Lock()
		l := m.links[remote]
		if l == nil {
			if m.unregisteredCountLocked() >= maxUnregisteredLinks {
				m.mu.Unlock()
				_ = conn.Close()
				continue
			}
			l = newPeerLink(m, remote)
			m.links[remote] = l
		}
		m.mu.Unlock()
		qc := newQUICConn(conn, m.cfg.LocalKey, remote, remote)
		go func() {
			if _, err := m.handshake(m.ctx, qc); err != nil {
				l.handshakeFailed(qc, err)
				return
			}
			l.adopt(qc)
		}()
	}
}

func (m *Manager) unregisteredCountLocked() int {
	n := 0
	for _, l := range m.links {
		if !l.isRegistered() {
			n++
		}
	}
	return n
}

// forget drops an unregistered link whose connection ended.
func (m *Manager) forget(l *peerLink) {
	m.mu.Lock()
	gone := m.links[l.key] == l && !l.isRegistered()
	if gone {
		delete(m.links, l.key)
	}
	m.mu.Unlock()
	if gone {
		l.hub.Close()
	}
}

// peerLink is the stable handle of the link to one device. Its connection
// is replaced when the link reconnects.
type peerLink struct {
	m   *Manager
	key string

	mu         sync.Mutex
	state      LinkState
	since      time.Time
	conn       *quicConn
	changed    chan struct{}
	registered bool
	device     Device
	dialing    bool
	stopDial   context.CancelFunc
	kick       chan struct{}
	attempts   int
	lastErr    string
	path       irohp2p.ConnInfo
	// reported is the delay and loss last sent in an event.
	reportedRTT  int64
	reportedLoss int64
	accepted     chan Stream
	hub          *DatagramHub
	// restartUntil is when a device that announced a restart said it would
	// be back; until then its link stays Restarting and redials every
	// linkRestartRedial.
	restartUntil time.Time
}

func newPeerLink(m *Manager, key string) *peerLink {
	l := &peerLink{
		m:        m,
		key:      key,
		state:    LinkDown,
		since:    time.Now(),
		changed:  make(chan struct{}),
		kick:     make(chan struct{}, 1),
		accepted: make(chan Stream, 16),
	}
	l.hub = NewDatagramHub(l)
	return l
}

func (l *peerLink) datagramHub() *DatagramHub { return l.hub }

func (l *peerLink) stateChanged() <-chan struct{} {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.changed
}

func (l *peerLink) upSince() time.Time {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.state != LinkUp {
		return time.Time{}
	}
	return l.since
}

func (l *peerLink) livePath() (irohp2p.ConnInfo, bool) {
	l.mu.Lock()
	c := l.conn
	l.mu.Unlock()
	if c == nil || c.closed() {
		return irohp2p.ConnInfo{}, false
	}
	info, err := c.conn.Info()
	return info, err == nil
}

func (l *peerLink) connStats() (irohp2p.ConnStats, bool) {
	l.mu.Lock()
	c := l.conn
	l.mu.Unlock()
	if c == nil || c.closed() {
		return irohp2p.ConnStats{}, false
	}
	st, err := c.conn.Stats()
	return st, err == nil
}

func (l *peerLink) isRegistered() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.registered
}

// setStateLocked moves the link and wakes everyone waiting on a change.
func (l *peerLink) setStateLocked(s LinkState) {
	if l.state != s {
		l.state = s
		l.since = time.Now()
	}
	close(l.changed)
	l.changed = make(chan struct{})
}

func (l *peerLink) setDevice(d Device) {
	l.mu.Lock()
	changed := !sameDevice(l.device, d)
	l.device = d
	l.mu.Unlock()
	if changed && l.m.cfg.Endpoint != nil {
		_ = l.m.cfg.Endpoint.AddPeerAddr(d.peerAddr())
		l.kickNow()
	}
}

func sameDevice(a, b Device) bool {
	return a.Key == b.Key && a.RelayURL == b.RelayURL &&
		strings.Join(a.DirectAddrs, ",") == strings.Join(b.DirectAddrs, ",") &&
		strings.Join(a.TailnetAddrs, ",") == strings.Join(b.TailnetAddrs, ",")
}

func (l *peerLink) register() {
	l.mu.Lock()
	l.registered = true
	if l.dialing {
		l.mu.Unlock()
		return
	}
	l.dialing = true
	if l.conn == nil && l.state == LinkDown {
		// The first dial starts at once; nobody should read this as down.
		l.setStateLocked(LinkConnecting)
	}
	ctx, cancel := context.WithCancel(l.m.ctx)
	l.stopDial = cancel
	l.mu.Unlock()
	go l.dialLoop(ctx)
}

func (l *peerLink) unregister(reason string) {
	l.mu.Lock()
	l.registered = false
	if l.stopDial != nil {
		l.stopDial()
		l.stopDial = nil
	}
	l.dialing = false
	c := l.conn
	l.conn = nil
	l.setStateLocked(LinkDown)
	l.mu.Unlock()
	l.hub.Close()
	if c != nil {
		c.close()
		l.m.emit(LinkEvent{Peer: l.key, Event: "down", State: LinkDown, Reason: reason})
	}
}

func (l *peerLink) kickNow() {
	select {
	case l.kick <- struct{}{}:
	default:
	}
}

func (l *peerLink) dialLoop(ctx context.Context) {
	for {
		// Unregistered or closed: a dial on a cancelled context fails at once
		// without counting as an attempt, so looping on would spin.
		if ctx.Err() != nil {
			return
		}
		l.mu.Lock()
		c := l.conn
		ch := l.changed
		attempt := l.attempts
		st := l.state
		restartUntil := l.restartUntil
		l.mu.Unlock()
		if c != nil && !c.closed() {
			select {
			case <-ctx.Done():
				return
			case <-c.done:
			case <-ch:
			}
			continue
		}
		if back := l.m.leavingUntil(); back != nil {
			// This device announced a stop: it dials nobody until Return.
			select {
			case <-ctx.Done():
				return
			case <-back:
			}
			continue
		}
		var wait time.Duration
		var timer <-chan time.Time
		switch {
		case st == LinkUpdateRequired:
			// Nothing is attempted until something changes: the other
			// device dials once it updated, or a contact kicks.
		case st == LinkRestarting:
			left := time.Until(restartUntil)
			if left <= 0 {
				l.restartOver()
				continue
			}
			wait = min(linkRestartRedial, left)
		default:
			wait = reconnectDelay(attempt)
		}
		if st == LinkUpdateRequired || wait > 0 {
			var t *time.Timer
			if st != LinkUpdateRequired {
				t = time.NewTimer(wait)
				timer = t.C
			}
			stop := func() {
				if t != nil {
					t.Stop()
				}
			}
			select {
			case <-ctx.Done():
				stop()
				return
			case <-l.kick:
				stop()
				l.mu.Lock()
				l.attempts = 0
				l.mu.Unlock()
			case <-ch:
				stop()
				continue
			case <-timer:
			}
		}
		l.dialOnce(ctx)
	}
}

func (l *peerLink) dialOnce(ctx context.Context) {
	// This dial answers any kick that asked for one.
	select {
	case <-l.kick:
	default:
	}
	l.mu.Lock()
	if ctx.Err() != nil || (l.conn != nil && !l.conn.closed()) {
		l.mu.Unlock()
		return
	}
	d := l.device
	restarting := l.state == LinkRestarting
	if !restarting && l.state != LinkConnecting {
		l.setStateLocked(LinkConnecting)
	}
	l.mu.Unlock()
	if !restarting {
		l.m.emit(LinkEvent{Peer: l.key, Event: "connecting", State: LinkConnecting})
	}

	dctx, cancel := context.WithTimeout(ctx, linkDialTimeout)
	conn, err := l.m.cfg.Endpoint.Connect(dctx, d.peerAddr(), LinkALPN)
	cancel()
	if err != nil {
		if ctx.Err() != nil {
			return
		}
		l.mu.Lock()
		l.attempts++
		l.lastErr = err.Error()
		live := l.conn != nil && !l.conn.closed()
		down := !live && l.state != LinkRestarting
		if down {
			l.setStateLocked(LinkDown)
		}
		l.mu.Unlock()
		if down {
			l.m.emit(LinkEvent{Peer: l.key, Event: "down", State: LinkDown, Reason: "dial: " + err.Error()})
		}
		return
	}
	qc := newQUICConn(conn, l.m.cfg.LocalKey, l.key, l.m.cfg.LocalKey)
	if _, err := l.m.handshake(ctx, qc); err != nil {
		l.handshakeFailed(qc, err)
		return
	}
	l.adopt(qc)
}

// keepNew decides between the connection a link has and a new one: within
// the glare window the one dialed by the lower device key stays; otherwise
// the newer replaces the older, which is most likely half-open.
func keepNew(existing, fresh *quicConn, localKey, remoteKey string) bool {
	if existing.initiator == fresh.initiator {
		return true
	}
	if fresh.createdAt.Sub(existing.createdAt) > linkGlareWindow {
		return true
	}
	lower := min(localKey, remoteKey)
	return fresh.initiator == lower
}

func (l *peerLink) adopt(qc *quicConn) {
	l.mu.Lock()
	old := l.conn
	if old != nil && !old.closed() && !keepNew(old, qc, l.m.cfg.LocalKey, l.key) {
		l.mu.Unlock()
		qc.close()
		return
	}
	l.conn = qc
	l.attempts = 0
	l.lastErr = ""
	l.restartUntil = time.Time{}
	l.path = irohp2p.ConnInfo{}
	l.setStateLocked(LinkUp)
	l.mu.Unlock()
	if old != nil {
		old.close()
	}
	info, _ := qc.conn.Info()
	l.m.emit(LinkEvent{
		Peer: l.key, Event: "up", State: LinkUp, Reason: "dialed by " + shortKey(qc.initiator),
		Path: info.PathKind, Addr: info.SelectedAddr, RTTMs: info.RTTMs,
		PeerBuild: qc.peer.Build, PeerKind: qc.peer.Kind,
	})
	go l.acceptLoop(qc)
	go l.watchPath(qc)
	if qc.controlR != nil {
		go l.controlLoop(qc)
	}
}

func shortKey(k string) string {
	if len(k) > 8 {
		return k[:8]
	}
	return k
}

func (l *peerLink) acceptLoop(qc *quicConn) {
	for {
		s, err := qc.acceptStream(l.m.ctx)
		if err != nil {
			l.connEnded(qc, err)
			return
		}
		tracked, ok := l.m.admitStream(s)
		if !ok {
			// This device is stopping: the caller's link layer retries the
			// request once the device is back.
			_ = s.Reset()
			continue
		}
		s = tracked
		if h := l.m.cfg.OnStream; h != nil {
			go h(l, s)
			continue
		}
		select {
		case l.accepted <- s:
		case <-qc.done:
			_ = s.Reset()
			return
		}
	}
}

func (l *peerLink) connEnded(qc *quicConn, err error) {
	l.mu.Lock()
	current := l.conn == qc
	quiet := false
	if current {
		l.conn = nil
		switch {
		case l.state == LinkRestarting && time.Now().Before(l.restartUntil):
			// The device restarts as it said: wait for it.
			l.setStateLocked(LinkRestarting)
			quiet = true
		case l.state == LinkDown:
			// Already down: it said it was going away.
			l.setStateLocked(LinkDown)
			quiet = true
		default:
			l.setStateLocked(LinkDown)
		}
	}
	registered := l.registered
	l.mu.Unlock()
	qc.close()
	if !current || quiet {
		if current && !registered {
			l.m.forget(l)
		}
		return
	}
	reason := "closed"
	if err != nil && l.m.ctx.Err() == nil {
		reason = err.Error()
	}
	l.m.emit(LinkEvent{Peer: l.key, Event: "down", State: LinkDown, Reason: reason})
	if !registered {
		l.m.forget(l)
	}
}

func (l *peerLink) status() LinkStatus {
	l.mu.Lock()
	defer l.mu.Unlock()
	st := LinkStatus{
		Peer:       l.key,
		Registered: l.registered,
		State:      l.state,
		Since:      l.since,
		Path:       l.path.PathKind,
		Addr:       l.path.SelectedAddr,
		RTTMs:      l.path.RTTMs,
		Paths:      append([]irohp2p.PathInfo(nil), l.path.Paths...),
		Attempts:   l.attempts,
		LastError:  l.lastErr,
	}
	if l.conn != nil {
		st.PeerProtocol, st.PeerBuild, st.PeerKind = l.conn.peer.Protocol, l.conn.peer.Build, l.conn.peer.Kind
	}
	st.LossPermille = selectedLoss(l.path)
	return st
}

// current waits until the link has a connection to open streams on, for as
// long as ctx allows. It fails at once when the link is down, needs an
// update, or the device is neither registered nor connected.
func (l *peerLink) current(ctx context.Context) (*quicConn, error) {
	for {
		l.mu.Lock()
		c, st, ch, reg, lastErr := l.conn, l.state, l.changed, l.registered, l.lastErr
		l.mu.Unlock()
		if c != nil && !c.closed() && st == LinkUp {
			return c, nil
		}
		switch {
		case st == LinkUpdateRequired:
			if lastErr != "" {
				return nil, updateRequiredError(strings.TrimPrefix(lastErr, "hello: "))
			}
			return nil, updateRequiredError("the other device needs an update")
		case st == LinkDown || !reg && c == nil:
			if lastErr != "" {
				return nil, fmt.Errorf("%w: %s", ErrLinkDown, lastErr)
			}
			return nil, ErrLinkDown
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-ch:
		}
	}
}

func (l *peerLink) OpenStream(ctx context.Context, lane kongproto.Lane) (Stream, error) {
	c, err := l.current(ctx)
	if err != nil {
		return nil, err
	}
	return c.openStream(ctx, lane)
}

func (l *peerLink) AcceptStream(ctx context.Context) (Stream, error) {
	select {
	case s := <-l.accepted:
		return s, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (l *peerLink) SendDatagram(b []byte) error {
	l.mu.Lock()
	c := l.conn
	l.mu.Unlock()
	if c == nil || c.closed() {
		return ErrLinkDown
	}
	return c.conn.SendDatagram(b)
}

func (l *peerLink) ReadDatagram(ctx context.Context) ([]byte, error) {
	c, err := l.current(ctx)
	if err != nil {
		return nil, err
	}
	return c.conn.ReadDatagram(ctx)
}

func (l *peerLink) MaxDatagramSize() int {
	l.mu.Lock()
	c := l.conn
	l.mu.Unlock()
	if c == nil {
		return 0
	}
	n, err := c.conn.MaxDatagramSize()
	if err != nil {
		return 0
	}
	return n
}

func (l *peerLink) State() LinkState {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.state
}

func (l *peerLink) Peer() string { return l.key }
func (l *peerLink) Kind() string { return "quic" }

// Done is closed when the current connection ends.
func (l *peerLink) Done() <-chan struct{} {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.conn == nil {
		ch := make(chan struct{})
		close(ch)
		return ch
	}
	return l.conn.done
}

// Close ends the current connection; a registered device is redialed.
func (l *peerLink) Close() error {
	l.mu.Lock()
	c := l.conn
	l.mu.Unlock()
	if c != nil {
		l.connEnded(c, errors.New("closed locally"))
	}
	return nil
}

// absentLink is the link to a device the manager neither knows nor is
// connected to.
type absentLink struct{ key string }

// AbsentLink returns a link to key that fails every stream, for when no link
// owner runs.
func AbsentLink(key string) Link { return &absentLink{key: normalizeKey(key)} }

func (a *absentLink) OpenStream(context.Context, kongproto.Lane) (Stream, error) {
	return nil, ErrLinkDown
}
func (a *absentLink) AcceptStream(context.Context) (Stream, error) { return nil, ErrLinkDown }
func (a *absentLink) SendDatagram([]byte) error                    { return ErrLinkDown }
func (a *absentLink) ReadDatagram(context.Context) ([]byte, error) { return nil, ErrLinkDown }
func (a *absentLink) MaxDatagramSize() int                         { return 0 }
func (a *absentLink) State() LinkState                             { return LinkDown }
func (a *absentLink) Peer() string                                 { return a.key }
func (a *absentLink) Kind() string                                 { return "quic" }
func (a *absentLink) Close() error                                 { return nil }
func (a *absentLink) Done() <-chan struct{} {
	ch := make(chan struct{})
	close(ch)
	return ch
}
