//go:build !ios && !android

package kongd

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"kong/internal/irohp2p"
	"kong/internal/kongdb"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/meshconn"
	"kong/internal/transport/p2p"
	"kong/internal/transport/sshtunnel"
)

const linkProbeCacheTTL = 20 * time.Second

// streamListener feeds the streams other devices open on their links into
// the HTTP server that serves them.
type streamListener struct {
	connCh chan net.Conn
	done   chan struct{}
	once   sync.Once
}

func newStreamListener() *streamListener {
	return &streamListener{connCh: make(chan net.Conn, 128), done: make(chan struct{})}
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
	l.once.Do(func() { close(l.done) })
	return nil
}

func (l *streamListener) Addr() net.Addr { return &net.UDPAddr{IP: net.IPv4zero} }

// linkConfig is what the link endpoint is started with; a change restarts it.
type linkConfig struct {
	relayCSV             string
	disableDefaultRelays bool
	disableDiscovery     bool
}

// linkService owns this computer's links to every other device: one Iroh
// endpoint whose key is the device key, the link manager on it, and the HTTP
// server that serves the streams other devices open.
type linkService struct {
	owner *Server

	mu        sync.Mutex
	cfg       linkConfig
	started   bool
	ep        irohp2p.Endpoint
	mgr       *meshconn.Manager
	info      irohp2p.EndpointInfo
	proxyURL  string
	streamLn  *streamListener
	httpSrv   *http.Server
	devices   []meshconn.Device
	held      map[string]*heldDevice
	tailnet   irohp2p.TailnetConfig
	tnSocket  atomic.Value // string: the endpoint's loopback socket in gateway mode
	lastProbe p2p.ProbeResult
	notifyAt  time.Time
	closed    bool
	reprobing atomic.Bool
}

// heldDevice is a device linked outside the registry while a pairing with it
// runs.
type heldDevice struct {
	dev  meshconn.Device
	refs int
}

func newLinkService(s *Server) *linkService {
	return &linkService{owner: s, held: map[string]*heldDevice{}}
}

// loadOrCreateIrohSecretKey returns this device's key, created once and kept
// in the node identity.
func loadOrCreateIrohSecretKey(stateOrServerDir string) (string, error) {
	db, err := kongdb.OpenStateDir(stateOrServerDir)
	if err != nil {
		return "", err
	}
	defer func() { _ = db.Close() }()
	row, err := ensureNodeIdentity(db)
	if err != nil {
		return "", err
	}
	return row.IrohSecretHex, nil
}

// Reconcile starts the endpoint, or restarts it when its relays or discovery
// settings changed. The links come back on their own.
func (l *linkService) Reconcile(cfg linkConfig) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed || (l.started && l.cfg == cfg) {
		return
	}
	l.stopLocked()
	l.cfg = cfg
	l.startLocked("", false)
}

func (l *linkService) startLocked(overrideProxy string, forceProxy bool) {
	if meshconn.IsTestBinary() && !l.owner.cfg.IrohP2PEnabled {
		return
	}
	ep, err := irohp2p.NewEndpoint()
	if err != nil {
		if !errors.Is(err, errors.ErrUnsupported) {
			l.owner.logger.Printf("link endpoint unavailable: %v", err)
		}
		return
	}
	secretHex, err := loadOrCreateIrohSecretKey(l.owner.cfg.ServerDir())
	if err != nil {
		_ = ep.Close()
		l.owner.logger.Printf("device key: %v", err)
		return
	}
	cfg := l.cfg
	disableDefault := l.owner.cfg.IrohDisableDefaultRelay || cfg.disableDefaultRelays
	startCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	proxy := overrideProxy
	if !forceProxy {
		proxy = meshconn.ResolveAdaptiveIrohProxy(startCtx, cfg.relayCSV, disableDefault)
	}
	info, err := ep.Start(startCtx, meshconn.EndpointConfigForLinks(irohp2p.EndpointConfig{
		SecretKeyHex:         secretHex,
		RelayURL:             cfg.relayCSV,
		ProxyURL:             proxy,
		DisableDefaultRelays: disableDefault,
		DisableDiscovery:     l.owner.cfg.IrohDisableDiscovery || cfg.disableDiscovery,
	}))
	cancel()
	if err != nil {
		_ = ep.Close()
		l.owner.logger.Printf("start link endpoint: %v", err)
		return
	}

	streamLn := newStreamListener()
	httpSrv := &http.Server{
		Handler:           l.owner.remoteServeHandler(l.owner.authorizeLinkRequest),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
		ConnContext: func(ctx context.Context, c net.Conn) context.Context {
			if lc, ok := c.(*meshconn.LinkConn); ok {
				ctx = meshconn.WithLinkConn(ctx, lc)
			}
			return ctx
		},
	}
	mgr := meshconn.NewManager(meshconn.ManagerConfig{
		Endpoint: ep,
		LocalKey: info.EndpointID,
		OnStream: func(link meshconn.Link, s meshconn.Stream) {
			streamLn.Push(&meshconn.LinkConn{Stream: s, Link: link})
		},
		OnEvent: l.owner.recordLinkEvent,
		Hello:   l.owner.linkHello,
	})

	l.ep = ep
	l.mgr = mgr
	l.info = info
	l.proxyURL = proxy
	l.streamLn = streamLn
	l.httpSrv = httpSrv
	l.started = true
	if proxy != "" {
		l.owner.logger.Printf("link relays reached through proxy %s", proxy)
	}
	go func() {
		if err := httpSrv.Serve(streamLn); err != nil && !errors.Is(err, http.ErrServerClosed) && !errors.Is(err, net.ErrClosed) {
			l.owner.logger.Printf("link stream server: %v", err)
		}
	}()
	if l.tailnet != (irohp2p.TailnetConfig{}) {
		l.applyTailnetLocked()
	}
	if devs := l.registryLocked(); len(devs) > 0 {
		mgr.SetDevices(devs)
	}
	if !disableDefault || cfg.relayCSV != "" {
		go l.publishWhenOnline(ep)
		go l.watchRelays(ep)
	}
}

func (l *linkService) publishWhenOnline(ep irohp2p.Endpoint) {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	info, err := ep.WaitOnline(ctx)
	if err != nil || info.EndpointID == "" {
		return
	}
	l.mu.Lock()
	same := l.ep == ep
	if same {
		l.info = info
	}
	l.mu.Unlock()
	if same {
		l.owner.applyIrohEndpointInfo(info)
	}
}

// relayStatusEvery is how often the connections to the relays are read for
// the Network page.
const relayStatusEvery = 15 * time.Second

// watchRelays keeps the shown state of the relay connections current for as
// long as ep is the endpoint. The state read when the first relay answered
// has the others still connecting.
func (l *linkService) watchRelays(ep irohp2p.Endpoint) {
	tick := time.NewTicker(relayStatusEvery)
	defer tick.Stop()
	for range tick.C {
		l.mu.Lock()
		same := l.ep == ep
		l.mu.Unlock()
		if !same {
			return
		}
		if info, err := ep.Info(); err == nil {
			l.owner.applyRelayStates(meshconn.RelayStatuses(info))
		}
	}
}

func (l *linkService) stopLocked() {
	if l.mgr != nil {
		l.mgr.Close()
		l.mgr = nil
	}
	if l.httpSrv != nil {
		_ = l.httpSrv.Close()
		l.httpSrv = nil
	}
	if l.streamLn != nil {
		_ = l.streamLn.Close()
		l.streamLn = nil
	}
	if l.ep != nil {
		_ = l.ep.Close()
		l.ep = nil
	}
	l.info = irohp2p.EndpointInfo{}
	l.tnSocket.Store("")
	l.proxyURL = ""
	l.started = false
}

// A planned stop lets the requests other devices have in flight finish for
// up to linkDrainTimeout; going to sleep allows linkSuspendDrain.
const (
	linkDrainTimeout = 3 * time.Second
	linkSuspendDrain = time.Second
	// plannedRestartBack is when a restarting server tells its devices to
	// expect it back.
	plannedRestartBack = 10 * time.Second
)

func (l *linkService) manager() *meshconn.Manager {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.mgr
}

// Leave announces this computer's planned stop to every linked device and
// refuses new streams from them; Drain waits for those in flight.
func (l *linkService) Leave(reason string, backIn time.Duration) {
	if mgr := l.manager(); mgr != nil {
		mgr.Leave(reason, backIn)
	}
}

// Drain waits up to d for the streams other devices have in flight.
func (l *linkService) Drain(d time.Duration) {
	if mgr := l.manager(); mgr != nil {
		ctx, cancel := context.WithTimeout(context.Background(), d)
		defer cancel()
		mgr.Drain(ctx)
	}
}

// Suspend tells every linked device this computer goes to sleep, lets
// requests in flight finish briefly, and ends the links until Resume.
func (l *linkService) Suspend() {
	mgr := l.manager()
	if mgr == nil {
		return
	}
	mgr.Leave(meshconn.GoingAwaySuspend, 0)
	ctx, cancel := context.WithTimeout(context.Background(), linkSuspendDrain)
	mgr.Drain(ctx)
	cancel()
	if mgr.Leaving() { // not awake again in the meantime
		mgr.Disconnect()
	}
}

// Resume links every device again after a sleep.
func (l *linkService) Resume() {
	if mgr := l.manager(); mgr != nil {
		mgr.Return()
	}
}

// Close tears every link down.
func (l *linkService) Close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.closed = true
	l.stopLocked()
}

// SetDevices replaces the set of devices kept linked.
func (l *linkService) SetDevices(devs []meshconn.Device) {
	l.mu.Lock()
	l.devices = append([]meshconn.Device(nil), devs...)
	all := l.registryLocked()
	mgr := l.mgr
	l.mu.Unlock()
	if mgr != nil {
		mgr.SetDevices(all)
	}
}

// registryLocked is the registry plus the devices held for a pairing; a
// registry entry wins over a held one with the same key.
func (l *linkService) registryLocked() []meshconn.Device {
	out := make([]meshconn.Device, 0, len(l.held)+len(l.devices))
	for _, h := range l.held {
		out = append(out, h.dev)
	}
	return append(out, l.devices...)
}

// Hold links a device outside the registry until release is called, for a
// joining a device first seen in a link or on discovery.
func (l *linkService) Hold(dev meshconn.Device) (release func()) {
	key := strings.ToLower(strings.TrimSpace(dev.Key))
	l.mu.Lock()
	h := l.held[key]
	if h == nil {
		h = &heldDevice{}
		l.held[key] = h
	}
	h.dev = dev
	h.refs++
	all := l.registryLocked()
	mgr := l.mgr
	l.mu.Unlock()
	if mgr != nil {
		mgr.SetDevices(all)
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			l.mu.Lock()
			if h.refs--; h.refs <= 0 && l.held[key] == h {
				delete(l.held, key)
			}
			all := l.registryLocked()
			mgr := l.mgr
			l.mu.Unlock()
			if mgr != nil {
				mgr.SetDevices(all)
			}
		})
	}
}

// joinLink resolves the link for a join request this server sends.
func (s *Server) joinLink(_ context.Context, dev meshconn.Device) (meshconn.Link, func(), error) {
	release := s.transports.links.Hold(dev)
	return s.transports.links.Link(dev.Key), release, nil
}

// Link returns the link to a device; it fails every stream while the
// endpoint is not running.
func (l *linkService) Link(key string) meshconn.Link {
	l.mu.Lock()
	mgr := l.mgr
	l.mu.Unlock()
	if mgr == nil {
		return meshconn.AbsentLink(key)
	}
	return mgr.Link(key)
}

// Kick redials a device at once.
func (l *linkService) Kick(key string) {
	l.mu.Lock()
	mgr := l.mgr
	l.mu.Unlock()
	if mgr != nil {
		mgr.Kick(key)
	}
}

// Status snapshots the link to the device with key, if there is one.
func (l *linkService) Status(key string) (meshconn.LinkStatus, bool) {
	l.mu.Lock()
	mgr := l.mgr
	l.mu.Unlock()
	if mgr == nil {
		return meshconn.LinkStatus{}, false
	}
	return mgr.Status(key)
}

// Statuses snapshots every link.
func (l *linkService) Statuses() []meshconn.LinkStatus {
	l.mu.Lock()
	mgr := l.mgr
	l.mu.Unlock()
	if mgr == nil {
		return nil
	}
	return mgr.Statuses()
}

// SetTailnet switches how the tailnet path reaches the Tailscale network;
// the zero config turns it off. It applies again whenever the endpoint
// restarts.
func (l *linkService) SetTailnet(cfg irohp2p.TailnetConfig) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.tailnet == cfg {
		return
	}
	l.tailnet = cfg
	if l.ep != nil {
		l.applyTailnetLocked()
	}
}

func (l *linkService) applyTailnetLocked() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	info, err := l.ep.SetTailnet(ctx, l.tailnet)
	if err != nil {
		l.owner.logger.Printf("tailnet path: %v", err)
		l.tnSocket.Store("")
		return
	}
	l.tnSocket.Store(info.LocalSocket)
}

// TailnetLocalSocket is the loopback address the endpoint sends tailnet
// packets from in gateway mode, or "". It never waits on the service lock,
// so the gateway can read it per packet.
func (l *linkService) TailnetLocalSocket() string {
	s, _ := l.tnSocket.Load().(string)
	return s
}

// Info reports the endpoint's key and observed addresses.
func (l *linkService) Info() irohp2p.EndpointInfo {
	l.mu.Lock()
	ep := l.ep
	cached := l.info
	l.mu.Unlock()
	if ep == nil {
		return cached
	}
	live, err := ep.Info()
	if err != nil || live.EndpointID == "" {
		return cached
	}
	l.mu.Lock()
	if l.ep == ep {
		l.info = live
	}
	l.mu.Unlock()
	return live
}

// NetworkChanged tells the endpoint the local network changed: it rebinds,
// re-probes every path and redials every link that is down. When the relays
// became unreachable directly, it moves them behind the system proxy.
func (l *linkService) NetworkChanged() {
	now := time.Now()
	l.mu.Lock()
	ep, mgr, cfg, proxy := l.ep, l.mgr, l.cfg, l.proxyURL
	if ep == nil || l.closed || (!l.notifyAt.IsZero() && now.Sub(l.notifyAt) < meshconn.NetworkNotifyCooldown) {
		l.mu.Unlock()
		return
	}
	l.notifyAt = now
	l.mu.Unlock()
	meshconn.InvalidateAdaptiveIrohProxyCache()
	mgr.NetworkChanged()
	if !l.reprobing.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer l.reprobing.Store(false)
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		disableDefault := l.owner.cfg.IrohDisableDefaultRelay || cfg.disableDefaultRelays
		next := meshconn.ResolveAdaptiveIrohProxy(ctx, cfg.relayCSV, disableDefault)
		if next == proxy {
			return
		}
		if live, err := ep.Info(); err == nil && live.RelayConnected() {
			return
		}
		l.mu.Lock()
		defer l.mu.Unlock()
		if l.closed || l.ep != ep || l.cfg != cfg || l.proxyURL != proxy {
			return
		}
		l.stopLocked()
		l.startLocked(next, true)
	}()
}

// LastProbe returns the most recent probe result.
func (l *linkService) LastProbe() p2p.ProbeResult {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.lastProbe
}

// Probe reports the endpoint's relay and direct reachability; force also
// probes each relay and re-checks whether they need the system proxy.
func (l *linkService) Probe(ctx context.Context, force bool) p2p.ProbeResult {
	l.mu.Lock()
	ep, cfg, proxy := l.ep, l.cfg, l.proxyURL
	if l.closed || ep == nil {
		l.mu.Unlock()
		return p2p.ProbeResult{}
	}
	if !force && !l.lastProbe.ProbedAt.IsZero() && time.Since(l.lastProbe.ProbedAt) < linkProbeCacheTTL {
		cp := l.lastProbe
		l.mu.Unlock()
		return cp
	}
	l.mu.Unlock()

	disableDefault := l.owner.cfg.IrohDisableDefaultRelay || cfg.disableDefaultRelays
	if force {
		meshconn.InvalidateAdaptiveIrohProxyCache()
		if next := meshconn.ResolveAdaptiveIrohProxy(ctx, cfg.relayCSV, disableDefault); next != proxy {
			l.mu.Lock()
			if !l.closed && l.ep == ep && l.cfg == cfg && l.proxyURL == proxy {
				l.stopLocked()
				l.startLocked(next, true)
				ep, proxy = l.ep, l.proxyURL
			}
			l.mu.Unlock()
			if ep == nil {
				return p2p.ProbeResult{}
			}
		} else {
			_ = ep.NetworkChanged()
		}
	}
	info, err := ep.Info()
	if err == nil && force && !info.RelayConnected() && (!disableDefault || cfg.relayCSV != "") {
		oCtx, oCancel := context.WithTimeout(ctx, 5*time.Second)
		if online, oErr := ep.WaitOnline(oCtx); oErr == nil {
			info = online
		}
		oCancel()
	}

	directAddrs := kongproto.UniqueTrimmedStrings(info.DirectAddrs)
	publicAddrs, fakeIPTUN := kongproto.ClassifyIrohDirectAddrs(directAddrs)
	var relayProbes []p2p.RelayProbeResult
	if force && (!meshconn.IsTestBinary() || cfg.relayCSV != "") {
		targets := meshconn.ParseIrohRelayProbeTargets(cfg.relayCSV, disableDefault)
		relayProbes = meshconn.ProbeIrohRelaysDetailed(ctx, targets, proxy, nil)
		for _, pr := range relayProbes {
			if pr.FakeIP {
				fakeIPTUN = true
				break
			}
		}
	}
	hasPublic := len(publicAddrs) > 0
	res := p2p.ProbeResult{
		IrohEndpointID:    info.EndpointID,
		Relays:            meshconn.RelayStatuses(info),
		DirectAddrs:       directAddrs,
		PublicAddrs:       publicAddrs,
		HasPublicAddr:     hasPublic,
		FakeIPTUNDetected: fakeIPTUN,
		ActiveProxyURL:    proxy,
		HolePunchReady:    hasPublic,
		Warnings:          meshconn.BuildP2PProbeWarnings(meshconn.RelayStatuses(info), hasPublic, fakeIPTUN, relayProbes),
		RelayProbes:       relayProbes,
		ProbedAt:          time.Now().UTC(),
	}
	l.mu.Lock()
	if l.ep == ep && info.EndpointID != "" {
		l.info = info
	}
	l.lastProbe = res
	l.mu.Unlock()
	if info.EndpointID != "" {
		l.owner.applyIrohEndpointInfo(info)
	}
	return res
}

// recordLinkEvent notes a link transition or path change, and tells this
// server's apps.
func (s *Server) recordLinkEvent(ev meshconn.LinkEvent) {
	s.broadcastMeshLink(ev)
	s.journalLinkEvent(ev)
	if s.logger == nil || ev.Event == "connecting" || ev.Event == "measured" {
		return
	}
	peer := ev.Peer
	if len(peer) > 8 {
		peer = peer[:8]
	}
	switch ev.Event {
	case "up":
		s.logger.Printf("link %s up: %s %s rtt=%dms (%s, %s Kong %s)", peer, ev.Path, ev.Addr, ev.RTTMs, ev.Reason, ev.PeerKind, ev.PeerBuild)
	case "path_changed":
		s.logger.Printf("link %s path_changed: %s", peer, describeMove(ev))
	default:
		s.logger.Printf("link %s %s: %s", peer, ev.Event, ev.Reason)
	}
}

// describeMove prints a path change for the log: the road taken, why, and
// the road left, each as the selector measured it.
func describeMove(ev meshconn.LinkEvent) string {
	road := func(r kongproto.PathRoad) string {
		return fmt.Sprintf("%s %s rtt=%dms loss=%d/1000", r.Path, r.Addr, r.RTTMs, r.LossPermille)
	}
	if ev.Move == nil {
		return fmt.Sprintf("%s %s rtt=%dms loss=%d/1000", ev.Path, ev.Addr, ev.RTTMs, ev.LossPermille)
	}
	out := road(ev.Move.To) + " (" + firstNonEmptyString(ev.Reason, "unexplained")
	if ev.Move.From.Path != "" {
		out += ", from " + road(ev.Move.From)
	}
	if ev.Move.HoldMs > 0 {
		out += fmt.Sprintf(", held %s", time.Duration(ev.Move.HoldMs)*time.Millisecond)
	}
	return out + ")"
}

// recordFlood notes a flood_detected alarm of one of this server's clients
// to device.
func (s *Server) recordFlood(device string, rec kongrpc.FloodRecord) {
	e := rec.Entry(device)
	s.meshJournal().AddLink(e)
	if s.logger == nil {
		return
	}
	s.logger.Printf("flood_detected: %s %s from %s (%d refused)", e.Device, rec.Method, firstNonEmptyString(rec.Feature, "forwarded"), rec.Rejected)
}

// recordPause notes calls of one of this server's links to one method of
// device being paused after the device left several unanswered.
func (s *Server) recordPause(device string, rec kongrpc.PauseRecord) {
	e := rec.Entry(device)
	s.meshJournal().AddLink(e)
	if s.logger == nil {
		return
	}
	s.logger.Printf("paused: %s %s for %s after %s (%s)", e.Device, rec.Method, rec.For, rec.Cause, firstNonEmptyString(rec.Feature, "forwarded"))
}

// sshPeerLink returns the link to a server reached only by SSH.
func (s *Server) sshPeerLink(rec kongproto.HostRecord) meshconn.Link {
	ep := recordSSHEndpoint(rec)
	if ep == "" {
		return nil
	}
	return meshconn.SSHLink(sshtunnel.Options{Endpoint: ep, HostLabel: rec.Label, SSHAgent: rec.SSHAgent})
}

// authorizeLinkRequest classifies a request that arrived on a link by the
// device key the link verified: one of the user's devices, or a device that
// may only ask to join (devices_access.go). The path is recorded for the
// ask, which works only on the local network or the tailnet.
func (s *Server) authorizeLinkRequest(r *http.Request) (kongproto.Principal, error) {
	p := kongproto.Principal{
		Kind:       "anonymous",
		Admission:  kongproto.AdmissionAnonymous,
		Transport:  "link",
		Path:       "link",
		Display:    "link",
		RemoteAddr: r.RemoteAddr,
	}
	lc := meshconn.LinkConnFromContext(r.Context())
	if lc == nil {
		return p, nil
	}
	p.RemoteAddr = "p2p://" + lc.Link.Peer()
	if info, ok := meshconn.LinkPath(lc.Link); ok {
		p.Path = info.PathKind
		p.Display = p.Path
	}
	return s.linkPrincipal(p, deviceLinkEndpointID(p)), nil
}

// relaysChanged reports whether the relays held, or their connections,
// changed; latencies move with every network check and do not count.
func relaysChanged(a, b []kongproto.IrohRelayStatus) bool {
	if len(a) != len(b) {
		return true
	}
	for i := range a {
		if a[i].URL != b[i].URL || a[i].Connected != b[i].Connected || a[i].Error != b[i].Error {
			return true
		}
	}
	return false
}

// withRelayStates returns relays with the states of now. Which relays there
// are and their order stay: the device's card lists them, and it does not
// change with a connection.
func withRelayStates(relays, now []kongproto.IrohRelayStatus) []kongproto.IrohRelayStatus {
	out := slices.Clone(relays)
	for i := range out {
		for _, r := range now {
			if r.URL == out[i].URL {
				out[i] = r
			}
		}
	}
	return out
}

func (s *Server) applyRelayStates(now []kongproto.IrohRelayStatus) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := withRelayStates(s.network.IrohRelays, now)
	changed := relaysChanged(next, s.network.IrohRelays)
	s.network.IrohRelays = next
	if changed {
		s.broadcastAllLocked("network_changed", nil)
	}
}

// applyIrohEndpointInfo publishes the endpoint's key and observed addresses
// in the network status other devices are introduced with.
func (s *Server) applyIrohEndpointInfo(info irohp2p.EndpointInfo) {
	s.mu.Lock()
	next := s.network
	if info.EndpointID != "" {
		next.IrohEndpointID = info.EndpointID
		if ep := kongproto.FormatIrohP2PEndpoint(info.EndpointID); ep != "" {
			next.P2PAddresses = []string{ep}
		}
	}
	next.IrohRelays = meshconn.RelayStatuses(info)
	raw := kongproto.UniqueTrimmedStrings(info.DirectAddrs)
	pub, fakeIPTUN := kongproto.ClassifyIrohDirectAddrs(raw)
	next.IrohDirectAddrs = kongproto.FilterPublishableIrohDirectAddrs(raw)
	next.IrohHasPublicAddr = len(pub) > 0
	next.IrohFakeIPTUN = fakeIPTUN
	changed := next.IrohEndpointID != s.network.IrohEndpointID ||
		relaysChanged(next.IrohRelays, s.network.IrohRelays) ||
		strings.Join(next.IrohDirectAddrs, ",") != strings.Join(s.network.IrohDirectAddrs, ",") ||
		next.IrohHasPublicAddr != s.network.IrohHasPublicAddr ||
		next.IrohFakeIPTUN != s.network.IrohFakeIPTUN ||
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
