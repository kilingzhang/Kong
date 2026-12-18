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
	"strings"
	"sync"
	"tailscale.com/client/local"
	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/tailcfg"
	"tailscale.com/tsnet"
	"time"
)

// tailnetService owns Kong's tailnet lifecycle (auto-adopted host tailscaled or built-in tsnet).
type tailnetService struct {
	// introClient replaces the client that reaches other devices'
	// introduction services, in tests.
	introClient  *http.Client
	mu           sync.Mutex
	owner        *Server
	road         *tailnetRoad
	node         *tsnet.Server
	client       *local.Client
	settings     kongproto.ServerSettings
	lastStatus   *ipnstate.Status
	lastStatusAt time.Time
	lastMode     string
	cancel       context.CancelFunc
	done         chan struct{}
	closed       bool
	peerSnapKey  string
	peerOnline   map[string]bool
}

const smallMTUCacheTTL = 60 * time.Second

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

func newTailnetService(s *Server) *tailnetService {
	return &tailnetService{owner: s, road: newTailnetRoad(s)}
}

func tailscaleSupportedOnBuild() bool { return true }

func (t *tailnetService) publish(v kongproto.NetworkStatus) {
	t.owner.mu.Lock()
	v.P2PAddresses = t.owner.network.P2PAddresses
	v.IrohEndpointID = t.owner.network.IrohEndpointID
	v.IrohRelays = t.owner.network.IrohRelays
	v.IrohDirectAddrs = t.owner.network.IrohDirectAddrs
	v.IrohHasPublicAddr = t.owner.network.IrohHasPublicAddr
	v.IrohFakeIPTUN = t.owner.network.IrohFakeIPTUN
	v.Address = primaryRemoteAddress(v)
	prevConnected := t.owner.network.State == "connected"
	changed := !reflect.DeepEqual(t.owner.network, v)
	if changed {
		t.owner.network = v
		t.owner.broadcastAllLocked("network_changed", nil)
	}
	t.owner.mu.Unlock()
	if prevConnected != (v.State == "connected") {
		go t.owner.transports.links.NetworkChanged()
	}
	if !prevConnected && v.State == "connected" {
		t.owner.wakeTailscaleAutoMesh()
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

// tailnetPersonIDs returns the people whose devices this node sees: the
// owners of every node that is not tagged and not shared in from another
// tailnet, this node included.
func tailnetPersonIDs(st *ipnstate.Status) map[tailcfg.UserID]struct{} {
	out := make(map[tailcfg.UserID]struct{})
	if st == nil || st.Self == nil {
		return out
	}
	add := func(p *ipnstate.PeerStatus) {
		if p == nil || p.ShareeNode || (p.Tags != nil && p.Tags.Len() > 0) || p.UserID == 0 {
			return
		}
		out[p.UserID] = struct{}{}
	}
	add(st.Self)
	for _, p := range st.Peer {
		add(p)
	}
	return out
}

// tailnetIsYours reports whether a tailnet node is one of the user's
// devices by its account (docs/specs/devices.md 2.3): it belongs to the same
// person as this node, or it is on a tailnet where every device that
// belongs to a person belongs to one person, which makes joining the tailnet
// the check, tagged nodes included. A node shared in from another tailnet
// never is. callerUser is 0 for a tagged node.
func tailnetIsYours(st *ipnstate.Status, callerUser tailcfg.UserID, callerTagged, sharee bool) bool {
	if st == nil || st.Self == nil || sharee {
		return false
	}
	selfTagged := st.Self.Tags != nil && st.Self.Tags.Len() > 0
	if !selfTagged && !callerTagged && st.Self.UserID != 0 && callerUser == st.Self.UserID {
		return true
	}
	people := tailnetPersonIDs(st)
	if !callerTagged && callerUser != 0 {
		people[callerUser] = struct{}{}
	}
	return len(people) <= 1
}

// tailnetPeerIsYours reports whether a node this node sees online is one of
// the user's devices by its account.
func tailnetPeerIsYours(st *ipnstate.Status, peer *ipnstate.PeerStatus) bool {
	if st == nil || st.Self == nil || peer == nil || !peer.Online || peer.ID == st.Self.ID {
		return false
	}
	tagged := peer.Tags != nil && peer.Tags.Len() > 0
	return tailnetIsYours(st, peer.UserID, tagged, peer.ShareeNode)
}

func tailscalePeerSnapshotKey(st *ipnstate.Status) (string, bool) {
	if st == nil || st.Self == nil || st.BackendState != "Running" || len(st.Peer) == 0 {
		return "", false
	}
	parts := make([]string, 0, len(st.Peer))
	for _, peer := range st.Peer {
		if !tailnetPeerIsYours(st, peer) {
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
	key, _ := tailscalePeerSnapshotKey(st)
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
	t.road.stop()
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

// serveRoadLocked puts the tailnet road on this device's tailnet addresses
// while the tailnet runs and serving on it is on, and reports the road's
// addresses.
func (t *tailnetService) serveRoadLocked(st *ipnstate.Status, node *tsnet.Server) []string {
	if st == nil || st.Self == nil || !t.settings.Serve || st.BackendState != "Running" {
		t.road.stop()
		return nil
	}
	t.road.apply(node, st.Self.TailscaleIPs)
	return tailnetLinkAddrs(st.Self.TailscaleIPs)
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
		t.road.stop()
		return n
	} else {
		n.ActiveTailscaleMode = "tailscaled"
	}
	n.TailscaleAddresses = t.serveRoadLocked(st, nil)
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
