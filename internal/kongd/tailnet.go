//go:build !kong_core && !kong_no_tailscale && !ios && !android

package kongd

import (
	"context"
	"errors"
	"kong/internal/kongproto"
	"kong/internal/transport/meshconn"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"tailscale.com/client/local"
	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/tsnet"
	"time"
)

// tailnetService owns Kong's tailnet lifecycle (auto-adopted host tailscaled or built-in tsnet).
type tailnetService struct {
	listen          func(*tsnet.Server) (net.Listener, error)
	probeHTTPClient *http.Client
	probePorts      []int
	mu              sync.Mutex
	owner           *Server
	node            *tsnet.Server
	client          *local.Client
	settings        kongproto.ServerSettings
	lastStatus      *ipnstate.Status
	lastStatusAt    time.Time
	lastMode        string
	cancel          context.CancelFunc
	done            chan struct{}
	listener        net.Listener
	httpServer      *http.Server
	closed          bool
	directKick      atomic.Bool
	peerSnapKey     string
	peerOnline      map[string]bool
}

const (
	tailnetProbeAttemptTimeout = 2500 * time.Millisecond
	tailnetProbeDialTimeout    = 2 * time.Second
	tailnetProbeStagger        = 200 * time.Millisecond
	smallMTUCacheTTL           = 60 * time.Second
)

var (
	smallMTUCacheMu    sync.Mutex
	smallMTUCacheAt    time.Time
	smallMTUCacheLinks []kongproto.SmallMTUInterface
	smallMTUCacheReq   int
	smallMTUCacheRec   int
)

func detectSmallMTUCached() ([]kongproto.SmallMTUInterface, int, int) {
	smallMTUCacheMu.Lock()
	if !smallMTUCacheAt.IsZero() && time.Since(smallMTUCacheAt) < smallMTUCacheTTL {
		links := append([]kongproto.SmallMTUInterface(nil), smallMTUCacheLinks...)
		req, rec := smallMTUCacheReq, smallMTUCacheRec
		smallMTUCacheMu.Unlock()
		return links, req, rec
	}
	smallMTUCacheMu.Unlock()

	links, req, rec, _ := detectSmallMTU()
	smallMTUCacheMu.Lock()
	smallMTUCacheAt = time.Now()
	smallMTUCacheLinks = append([]kongproto.SmallMTUInterface(nil), links...)
	smallMTUCacheReq = req
	smallMTUCacheRec = rec
	smallMTUCacheMu.Unlock()
	return links, req, rec
}

func invalidateSmallMTUCache() {
	smallMTUCacheMu.Lock()
	smallMTUCacheAt = time.Time{}
	smallMTUCacheMu.Unlock()
}

func hasSavedTailnetState(serverDir, controlURL string) bool {
	info, err := os.Stat(filepath.Join(tailnetStateDir(serverDir, controlURL), "tailscaled.state"))
	return err == nil && !info.IsDir() && info.Size() > 0
}

func newTailnetService(s *Server) *tailnetService { return &tailnetService{owner: s} }

func tailscaleSupportedOnBuild() bool { return true }

func (t *tailnetService) publish(v kongproto.NetworkStatus) {
	directPort := 0
	if t.owner.transports.direct != nil {
		directPort = t.owner.transports.direct.Port()
	}
	t.owner.mu.Lock()
	if t.owner.transports.direct != nil {
		v.TLSFingerprint = t.owner.network.TLSFingerprint
		v.LANAddresses = t.owner.network.LANAddresses
	}
	v.P2PEnabled = t.owner.network.P2PEnabled
	v.P2PAddresses = t.owner.network.P2PAddresses
	v.IrohEndpointID = t.owner.network.IrohEndpointID
	v.IrohRelayURL = t.owner.network.IrohRelayURL
	v.IrohDirectAddrs = t.owner.network.IrohDirectAddrs
	v.IrohHasPublicAddr = t.owner.network.IrohHasPublicAddr
	v.IrohFakeIPTUN = t.owner.network.IrohFakeIPTUN
	v.IrohRelayConnected = t.owner.network.IrohRelayConnected
	v.IrohRelayError = t.owner.network.IrohRelayError
	v.RelayState = t.owner.network.RelayState
	v.RelayError = t.owner.network.RelayError
	if v.Address == "" {
		v.Address = primaryRemoteAddress(v)
	}
	needDirectKick := v.ActiveTailscaleMode == "tailscaled" && v.State == "connected" &&
		t.owner.transports.direct != nil && directPort == 0 &&
		(t.owner.cfg.DirectListenAddr != "" || !meshconn.IsTestBinary())
	prevConnected := t.owner.network.State == "connected"
	settingsNormalized := false
	var normalizedSettings kongproto.ServerSettings
	if len(v.Tags) > 0 && t.owner.settings.RestrictAccount && !t.owner.settings.AllowTailnetMembers {
		// Tagged nodes have no personal owner account; Tailnet ACL policy governs access.
		t.owner.settings.RestrictAccount = false
		t.owner.settings.AllowTailnetMembers = true
		normalizedSettings = t.owner.settings
		settingsNormalized = true
	}
	changed := !reflect.DeepEqual(t.owner.network, v)
	if changed {
		t.owner.network = v
		t.owner.broadcastAllLocked("network_changed", nil)
	}
	peerHubRef := t.owner.transports.peerHub
	t.owner.mu.Unlock()
	if settingsNormalized {
		st := t.owner.status(nil)
		t.owner.mu.Lock()
		t.owner.broadcastAllLocked("server_settings_changed", st)
		t.owner.mu.Unlock()
		go func(next kongproto.ServerSettings) {
			_, _, _ = t.owner.saveNetworkSettings(next)
		}(normalizedSettings)
	}
	if prevConnected != (v.State == "connected") && peerHubRef != nil {
		go peerHubRef.NotifyNetworkChanged()
	}
	if !prevConnected && v.State == "connected" {
		t.owner.wakeTailscaleAutoMesh()
	}
	if needDirectKick && t.directKick.CompareAndSwap(false, true) {
		go func() {
			t.owner.reconcileDirectAndAddresses()
			_ = t.RefreshAddresses()
		}()
	}
}

func watchTailnetBusEvents(ctx context.Context, lc *local.Client) (<-chan struct{}, bool) {
	if lc == nil {
		return nil, false
	}
	const mask = ipn.NotifyInitialState | ipn.NotifyInitialStatus | ipn.NotifyPeerChanges | ipn.NotifyPeerPatches
	watcher, err := lc.WatchIPNBus(ctx, mask)
	if err != nil {
		return nil, false
	}
	events := make(chan struct{}, 1)
	go func() {
		defer close(events)
		defer func() { _ = watcher.Close() }()
		for {
			n, wErr := watcher.Next()
			if wErr != nil {
				return
			}
			if n.State != nil || n.Prefs != nil || n.SelfChange != nil || n.InitialStatus != nil ||
				len(n.PeersChanged) > 0 || len(n.PeersRemoved) > 0 || len(n.PeerChangedPatch) > 0 {
				select {
				case events <- struct{}{}:
				default:
				}
			}
		}
	}()
	return events, true
}

func (t *tailnetService) effectiveAccessSettings() (restrict, allowMembers bool) {
	if t == nil {
		return false, false
	}
	if t.owner != nil {
		t.owner.mu.Lock()
		restrict = t.owner.settings.RestrictAccount
		allowMembers = t.owner.settings.AllowTailnetMembers
		t.owner.mu.Unlock()
		return restrict, allowMembers
	}
	t.mu.Lock()
	restrict = t.settings.RestrictAccount
	allowMembers = t.settings.AllowTailnetMembers
	t.mu.Unlock()
	return restrict, allowMembers
}

func peerEligibleForTailnetDiscovery(self, peer *ipnstate.PeerStatus, restrict, allowMembers bool) bool {
	if self == nil || peer == nil || !peer.Online || peer.ID == self.ID || peer.ShareeNode {
		return false
	}
	selfTagged := self.Tags != nil && self.Tags.Len() > 0
	peerTagged := peer.Tags != nil && peer.Tags.Len() > 0
	if selfTagged || allowMembers || !restrict || peerTagged {
		return true
	}
	return self.UserID != 0 && peer.UserID == self.UserID
}

func tailscalePeerSnapshotKey(st *ipnstate.Status, restrict, allowMembers bool) (string, bool) {
	if st == nil || st.Self == nil || st.BackendState != "Running" || len(st.Peer) == 0 {
		return "", false
	}
	parts := make([]string, 0, len(st.Peer))
	for _, peer := range st.Peer {
		if !peerEligibleForTailnetDiscovery(st.Self, peer, restrict, allowMembers) {
			continue
		}
		var b strings.Builder
		b.WriteString(string(peer.ID))
		b.WriteByte('|')
		b.WriteString(strings.TrimSuffix(peer.DNSName, "."))
		for _, ip := range peer.TailscaleIPs {
			if ip.IsValid() {
				b.WriteByte('|')
				b.WriteString(ip.String())
			}
		}
		parts = append(parts, b.String())
	}
	if len(parts) == 0 {
		return "", false
	}
	sort.Strings(parts)
	return strings.Join(parts, ";"), true
}

func (t *tailnetService) updatePeerSnapshotLocked(st *ipnstate.Status) bool {
	restrict, allowMembers := t.effectiveAccessSettings()
	key, _ := tailscalePeerSnapshotKey(st, restrict, allowMembers)
	changed := key != "" && key != t.peerSnapKey
	t.peerSnapKey = key

	type tailnetOnlinePeer struct {
		dnsName string
		ips     []string
	}
	var cameOnline []tailnetOnlinePeer
	if st != nil && st.Self != nil && st.BackendState == "Running" {
		if t.peerOnline == nil {
			t.peerOnline = make(map[string]bool, len(st.Peer))
		}
		nextOnline := make(map[string]bool, len(st.Peer))
		for _, peer := range st.Peer {
			if peer == nil || peer.ID == st.Self.ID || peer.ShareeNode {
				continue
			}
			pid := string(peer.ID)
			nextOnline[pid] = peer.Online
			if peer.Online && !t.peerOnline[pid] {
				var ips []string
				for _, ip := range peer.TailscaleIPs {
					if ip.IsValid() {
						ips = append(ips, ip.String())
					}
				}
				cameOnline = append(cameOnline, tailnetOnlinePeer{
					dnsName: strings.TrimSuffix(peer.DNSName, "."),
					ips:     ips,
				})
			}
		}
		t.peerOnline = nextOnline
	} else {
		t.peerOnline = nil
	}
	if len(cameOnline) > 0 && t.owner != nil && t.owner.transports.peerHub != nil {
		hub := t.owner.transports.peerHub
		go func() {
			for _, p := range cameOnline {
				hub.NotifyTailscalePeerOnline(p.dnsName, p.ips)
			}
		}()
	}
	return changed
}

// EmbeddedDialFunc returns the active embedded tsnet userspace dialer when
// Kong owns an in-process tsnet node, or nil when routing through the host OS.
func (t *tailnetService) EmbeddedDialFunc() func(ctx context.Context, network, addr string) (net.Conn, error) {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	node := t.node
	t.mu.Unlock()
	if node == nil {
		return nil
	}
	return node.Dial
}

func (t *tailnetService) stopServingLocked() {
	if t.httpServer != nil {
		_ = t.httpServer.Close()
		t.httpServer = nil
	}
	// Serve may not have registered the listener when Close runs.
	if t.listener != nil {
		_ = t.listener.Close()
		t.listener = nil
	}
}

func (t *tailnetService) stopLocked() {
	if t.cancel != nil {
		t.cancel()
		t.cancel = nil
	}
	t.stopServingLocked()
	if t.node != nil {
		_ = t.node.Close()
		t.node = nil
		t.client = nil
	}
	if t.done != nil {
		<-t.done
		t.done = nil
	}
}

func tailnetStateDir(serverDir, controlURL string) string {
	norm := strings.TrimRight(strings.TrimSpace(controlURL), "/")
	if norm == "" || strings.EqualFold(norm, "https://controlplane.tailscale.com") {
		return filepath.Join(serverDir, "tailnet")
	}
	return filepath.Join(serverDir, "tailnet-"+kongproto.Sha256Hex(strings.ToLower(norm))[:12])
}

func (t *tailnetService) Apply(ctx context.Context, v kongproto.ServerSettings) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	invalidateSmallMTUCache()
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return errors.New("Tailnet service is closed.")
	}
	if !v.TailscaleEnabled || v.TailscaleMode == "off" {
		t.stopLocked()
		t.settings = v
		t.lastMode = "off"
		t.lastStatus = nil
		t.lastStatusAt = time.Time{}
		t.publish(kongproto.NetworkStatus{State: "disabled", ActiveTailscaleMode: "off"})
		return nil
	}
	if v.TailscaleMode == "auto" || v.TailscaleMode == "tailscaled" {
		t.stopLocked()
		applied := v
		applied.AuthKey = ""
		t.settings = applied
		t.lastMode = v.TailscaleMode
		t.lastStatus = nil
		t.lastStatusAt = time.Time{}

		hasSavedBuiltIn := hasSavedTailnetState(t.owner.cfg.ServerDir(), v.ControlURL) || strings.TrimSpace(v.AuthKey) != ""
		if v.TailscaleMode == "auto" && meshconn.IsTestBinary() && strings.TrimSpace(t.owner.cfg.TailscaledSocket) == "" {
			if !hasSavedBuiltIn {
				t.publish(kongproto.NetworkStatus{State: "signed-out", ActiveTailscaleMode: "auto"})
				return nil
			}
		} else {
			lc := newHostTailscaleClient(t.owner.cfg.TailscaledSocket)
			probeCtx, cancelProbe := context.WithTimeout(ctx, 1500*time.Millisecond)
			st, err := lc.Status(probeCtx)
			cancelProbe()

			if err == nil && st != nil && st.BackendState == "Running" && st.HaveNodeKey {
				t.client = lc
				t.lastStatus = st
				t.lastStatusAt = time.Now()
				runCtx, cancel := context.WithCancel(context.Background())
				t.cancel = cancel
				t.done = make(chan struct{})
				t.warnSmallMTU()
				t.publish(t.reconcileHostTailscaledLocked(st, v.TailscaleMode))
				if t.updatePeerSnapshotLocked(st) {
					t.owner.wakeTailscaleAutoMesh()
				}
				go t.monitorHostTailscaled(runCtx, lc, v.TailscaleMode, t.done)
				return nil
			}

			if v.TailscaleMode == "tailscaled" {
				t.client = lc
				runCtx, cancel := context.WithCancel(context.Background())
				t.cancel = cancel
				t.done = make(chan struct{})
				if err == nil && st != nil {
					t.lastStatus = st
					t.lastStatusAt = time.Now()
					t.publish(t.reconcileHostTailscaledLocked(st, v.TailscaleMode))
				} else if err != nil {
					t.warnSmallMTU()
					t.publish(kongproto.NetworkStatus{State: "error", ActiveTailscaleMode: "tailscaled", Error: err.Error()})
				} else {
					t.publish(kongproto.NetworkStatus{State: "starting", ActiveTailscaleMode: "tailscaled"})
				}
				go t.monitorHostTailscaled(runCtx, lc, v.TailscaleMode, t.done)
				return nil
			}

			if !hasSavedBuiltIn {
				t.client = lc
				runCtx, cancel := context.WithCancel(context.Background())
				t.cancel = cancel
				t.done = make(chan struct{})
				t.publish(kongproto.NetworkStatus{State: "signed-out", ActiveTailscaleMode: "auto"})
				go t.monitorHostTailscaled(runCtx, lc, "auto", t.done)
				return nil
			}
		}
	}
	t.lastMode = "tsnet"
	if t.node != nil && v.Hostname == t.settings.Hostname && v.ControlURL == t.settings.ControlURL && v.AuthKey == "" {
		prevTags := t.settings.AdvertiseTags
		if v.AdvertiseTags != prevTags {
			if err := setAdvertiseTags(ctx, t.client, v.AdvertiseTags); err != nil {
				return err
			}
		}
		t.settings = v
		if !v.Serve {
			t.owner.mu.Lock()
			n := t.owner.network
			n.Address = ""
			t.owner.mu.Unlock()
			t.publish(n)
			t.stopServingLocked()
		}
		return nil
	}
	t.stopLocked()
	applied := v
	applied.AuthKey = "" // never retain one-time auth key in memory after Start
	t.settings = applied
	node := &tsnet.Server{
		Dir:           tailnetStateDir(t.owner.cfg.ServerDir(), v.ControlURL),
		Hostname:      v.Hostname,
		ControlURL:    v.ControlURL,
		AuthKey:       strings.TrimSpace(v.AuthKey),
		AdvertiseTags: splitAdvertiseTags(v.AdvertiseTags),
		UserLogf:      func(string, ...any) {},
	}
	if err := node.Start(); err != nil {
		_ = node.Close()
		return err
	}
	t.warnSmallMTU()
	lc, err := node.LocalClient()
	if err != nil {
		_ = node.Close()
		return err
	}
	applyAdvertiseTags(ctx, lc, v.AdvertiseTags)
	t.node = node
	t.client = lc
	runCtx, cancel := context.WithCancel(context.Background())
	t.cancel = cancel
	t.done = make(chan struct{})
	t.publish(kongproto.NetworkStatus{State: "starting"})
	go t.monitor(runCtx, node, lc, t.done)
	return nil
}

func (t *tailnetService) buildTailscaleAddresses(st *ipnstate.Status, includeDirectPortIPs bool) []string {
	if st == nil || !t.settings.Serve || st.BackendState != "Running" {
		return nil
	}
	var addrs []string
	if includeDirectPortIPs {
		directPort := 0
		if t.owner != nil && t.owner.transports.direct != nil {
			directPort = t.owner.transports.direct.Port()
		}
		if directPort > 0 && st.Self != nil {
			for _, ip := range st.Self.TailscaleIPs {
				if ip.IsValid() && ip.Is4() {
					addrs = kongproto.AppendUniqueString(addrs, "https://"+net.JoinHostPort(ip.String(), strconv.Itoa(directPort)))
				}
			}
			for _, ip := range st.Self.TailscaleIPs {
				if ip.IsValid() && ip.Is6() {
					addrs = kongproto.AppendUniqueString(addrs, "https://"+net.JoinHostPort(ip.String(), strconv.Itoa(directPort)))
				}
			}
		}
	}
	for _, cd := range st.CertDomains {
		if d := strings.TrimSpace(cd); d != "" {
			addrs = kongproto.AppendUniqueString(addrs, "https://"+d)
		}
	}
	return addrs
}

func (t *tailnetService) reconcileHostTailscaledLocked(st *ipnstate.Status, mode string) kongproto.NetworkStatus {
	n := networkStatus(st)
	if st.BackendState == "Running" && st.HaveNodeKey {
		n.State = "connected"
		n.SignedIn = true
		n.ActiveTailscaleMode = "tailscaled"
	} else if mode == "auto" {
		n.State = "signed-out"
		n.SignedIn = false
		n.ActiveTailscaleMode = "auto"
		return n
	} else {
		n.ActiveTailscaleMode = "tailscaled"
	}
	if !t.settings.Serve || st.BackendState != "Running" {
		return n
	}
	n.TailscaleAddresses = t.buildTailscaleAddresses(st, true)
	if len(n.TailscaleAddresses) == 0 && n.DNSName != "" && t.owner != nil {
		t.owner.mu.Lock()
		for _, ln := range t.owner.listeners {
			if ln.Transport == "tailnet" && len(ln.Addresses) > 0 {
				if _, port, err := net.SplitHostPort(ln.Addresses[0]); err == nil && port != "" {
					n.Address = "http://" + n.DNSName + ":" + port
					break
				}
			}
		}
		t.owner.mu.Unlock()
	}
	if len(n.TailscaleAddresses) > 0 {
		n.Address = n.TailscaleAddresses[0]
	}
	return n
}

// warnSmallMTU logs the same small-MTU diagnosis the reference app logs when its built-in
// tailnet node starts. Failures to list interfaces are logged and ignored.
func (t *tailnetService) warnSmallMTU() {
	small, required, recommended, err := detectSmallMTU()
	if err != nil {
		t.owner.logger.Printf("could not list interfaces to check their MTU: %v", err)
		return
	}
	if len(small) == 0 {
		return
	}
	t.owner.logger.Printf("%s", smallMTUMessage(small, required, recommended))
}

func waitTailnetBusDebounce(ctx context.Context, busCh <-chan struct{}) bool {
	debounce := time.NewTimer(150 * time.Millisecond)
	defer debounce.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-debounce.C:
	}
	select {
	case <-busCh:
	default:
	}
	return true
}

func (t *tailnetService) monitorHostTailscaled(ctx context.Context, lc *local.Client, mode string, done chan struct{}) {
	defer close(done)
	busCtx, busCancel := context.WithCancel(ctx)
	defer busCancel()
	var busCh <-chan struct{}

	wait := 3 * time.Second
	if mode == "tailscaled" {
		wait = 2 * time.Second
	}
	for {
		timer := time.NewTimer(wait)
		busClosed := false
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		case _, ok := <-busCh:
			timer.Stop()
			if !ok {
				busCh = nil
				wait = 10 * time.Second
				busClosed = true
			} else if !waitTailnetBusDebounce(ctx, busCh) {
				return
			}
		}
		if busClosed {
			continue
		}
		probeCtx, cancelProbe := context.WithTimeout(ctx, 1500*time.Millisecond)
		st, err := lc.Status(probeCtx)
		cancelProbe()
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			if mode == "auto" {
				t.publish(kongproto.NetworkStatus{State: "signed-out", ActiveTailscaleMode: "auto"})
				wait = 15 * time.Second
			} else {
				t.publish(kongproto.NetworkStatus{State: "error", ActiveTailscaleMode: "tailscaled", Error: err.Error()})
				wait = 2 * time.Second
			}
		} else if t.mu.TryLock() {
			peerChanged := false
			if t.client == lc && t.node == nil {
				t.lastStatus = st
				t.lastStatusAt = time.Now()
				ns := t.reconcileHostTailscaledLocked(st, mode)
				t.publish(ns)
				peerChanged = t.updatePeerSnapshotLocked(st)
				if st.BackendState == "Running" && busCh == nil {
					busCh, _ = watchTailnetBusEvents(busCtx, lc)
				}
				if mode == "auto" && st.BackendState != "Running" {
					wait = 15 * time.Second
				} else if st.BackendState == "Running" {
					if busCh != nil {
						wait = 60 * time.Second
					} else {
						wait = 10 * time.Second
					}
				} else if mode == "auto" {
					wait = 3 * time.Second
				} else {
					wait = 2 * time.Second
				}
			}
			t.mu.Unlock()
			if peerChanged {
				t.owner.wakeTailscaleAutoMesh()
			}
		}
	}
}
