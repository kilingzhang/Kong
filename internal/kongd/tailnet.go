//go:build !kong_core && !kong_no_tailscale && !ios && !android

package kongd

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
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
	"time"

	"tailscale.com/client/local"
	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/tsnet"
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
	settings        ServerSettings
	lastStatus      *ipnstate.Status
	lastMode        string
	cancel          context.CancelFunc
	done            chan struct{}
	listener        net.Listener
	httpServer      *http.Server
	closed          bool
	directKick      atomic.Bool
	peerSnapKey     string
	hasOnlinePeers  bool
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
	smallMTUCacheLinks []SmallMTUInterface
	smallMTUCacheReq   int
	smallMTUCacheRec   int
)

func detectSmallMTUCached() ([]SmallMTUInterface, int, int) {
	smallMTUCacheMu.Lock()
	if !smallMTUCacheAt.IsZero() && time.Since(smallMTUCacheAt) < smallMTUCacheTTL {
		links := append([]SmallMTUInterface(nil), smallMTUCacheLinks...)
		req, rec := smallMTUCacheReq, smallMTUCacheRec
		smallMTUCacheMu.Unlock()
		return links, req, rec
	}
	smallMTUCacheMu.Unlock()

	links, req, rec, _ := detectSmallMTU()
	smallMTUCacheMu.Lock()
	smallMTUCacheAt = time.Now()
	smallMTUCacheLinks = append([]SmallMTUInterface(nil), links...)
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
func tailscaleSupportedOnBuild() bool             { return true }
func (t *tailnetService) publish(v NetworkStatus) {
	t.owner.mu.Lock()
	if t.owner.direct != nil {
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
	directPort := 0
	if t.owner.direct != nil {
		directPort = t.owner.direct.Port()
	}
	needDirectKick := v.ActiveTailscaleMode == "tailscaled" && v.State == "connected" &&
		t.owner.direct != nil && directPort == 0 &&
		(t.owner.cfg.DirectListenAddr != "" || !isTestBinary())
	prevConnected := t.owner.network.State == "connected"
	settingsNormalized := false
	var normalizedSettings ServerSettings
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
	if settingsNormalized {
		t.owner.broadcastAllLocked("server_settings_changed", t.owner.statusLocked(nil))
	}
	peerHubRef := t.owner.peerHub
	t.owner.mu.Unlock()
	if settingsNormalized {
		go func(next ServerSettings) {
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

func (t *tailnetService) HasEligibleOnlinePeers() bool {
	if t == nil {
		return false
	}
	t.mu.Lock()
	has := t.hasOnlinePeers
	t.mu.Unlock()
	return has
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
	key, hasEligible := tailscalePeerSnapshotKey(st, restrict, allowMembers)
	changed := key != "" && key != t.peerSnapKey
	t.peerSnapKey = key
	t.hasOnlinePeers = hasEligible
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
	return filepath.Join(serverDir, "tailnet-"+sha256Hex(strings.ToLower(norm))[:12])
}

func (t *tailnetService) Apply(ctx context.Context, v ServerSettings) error {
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
		t.publish(NetworkStatus{State: "disabled", ActiveTailscaleMode: "off"})
		return nil
	}
	if v.TailscaleMode == "auto" || v.TailscaleMode == "tailscaled" {
		t.stopLocked()
		applied := v
		applied.AuthKey = ""
		t.settings = applied
		t.lastMode = v.TailscaleMode
		t.lastStatus = nil

		hasSavedBuiltIn := hasSavedTailnetState(t.owner.cfg.ServerDir(), v.ControlURL) || strings.TrimSpace(v.AuthKey) != ""
		if v.TailscaleMode == "auto" && isTestBinary() && strings.TrimSpace(t.owner.cfg.TailscaledSocket) == "" {
			if !hasSavedBuiltIn {
				t.publish(NetworkStatus{State: "signed-out", ActiveTailscaleMode: "auto"})
				return nil
			}
		} else {
			lc := newHostTailscaleClient(t.owner.cfg.TailscaledSocket)
			probeCtx, cancelProbe := context.WithTimeout(ctx, 1500*time.Millisecond)
			st, err := lc.Status(probeCtx)
			cancelProbe()

			if err == nil && st != nil && st.BackendState == "Running" && st.HaveNodeKey {
				t.client = lc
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
					t.publish(t.reconcileHostTailscaledLocked(st, v.TailscaleMode))
				} else if err != nil {
					t.warnSmallMTU()
					t.publish(NetworkStatus{State: "error", ActiveTailscaleMode: "tailscaled", Error: err.Error()})
				} else {
					t.publish(NetworkStatus{State: "starting", ActiveTailscaleMode: "tailscaled"})
				}
				go t.monitorHostTailscaled(runCtx, lc, v.TailscaleMode, t.done)
				return nil
			}

			if !hasSavedBuiltIn {
				t.client = lc
				runCtx, cancel := context.WithCancel(context.Background())
				t.cancel = cancel
				t.done = make(chan struct{})
				t.publish(NetworkStatus{State: "signed-out", ActiveTailscaleMode: "auto"})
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
	t.publish(NetworkStatus{State: "starting"})
	go t.monitor(runCtx, node, lc, t.done)
	return nil
}

func (t *tailnetService) buildTailscaleAddresses(st *ipnstate.Status, includeDirectPortIPs bool) []string {
	if st == nil || !t.settings.Serve || st.BackendState != "Running" {
		return nil
	}
	var addrs []string
	for _, cd := range st.CertDomains {
		if d := strings.TrimSpace(cd); d != "" {
			addrs = appendUniqueString(addrs, "https://"+d)
		}
	}
	if !includeDirectPortIPs {
		return addrs
	}
	directPort := 0
	if t.owner != nil && t.owner.direct != nil {
		directPort = t.owner.direct.Port()
	}
	if directPort > 0 && st.Self != nil {
		for _, ip := range st.Self.TailscaleIPs {
			if ip.IsValid() && ip.Is4() {
				addrs = appendUniqueString(addrs, "https://"+net.JoinHostPort(ip.String(), strconv.Itoa(directPort)))
			}
		}
		for _, ip := range st.Self.TailscaleIPs {
			if ip.IsValid() && ip.Is6() {
				addrs = appendUniqueString(addrs, "https://"+net.JoinHostPort(ip.String(), strconv.Itoa(directPort)))
			}
		}
	}
	return addrs
}

func (t *tailnetService) reconcileHostTailscaledLocked(st *ipnstate.Status, mode string) NetworkStatus {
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

func (t *tailnetService) monitorHostTailscaled(ctx context.Context, lc *local.Client, mode string, done chan struct{}) {
	defer close(done)
	wait := 3 * time.Second
	if mode == "tailscaled" {
		wait = 2 * time.Second
	}
	for {
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		probeCtx, cancelProbe := context.WithTimeout(ctx, 1500*time.Millisecond)
		st, err := lc.Status(probeCtx)
		cancelProbe()
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			if mode == "auto" {
				t.publish(NetworkStatus{State: "signed-out", ActiveTailscaleMode: "auto"})
				wait = 15 * time.Second
			} else {
				t.publish(NetworkStatus{State: "error", ActiveTailscaleMode: "tailscaled", Error: err.Error()})
				wait = 2 * time.Second
			}
		} else if t.mu.TryLock() {
			peerChanged := false
			if t.client == lc && t.node == nil {
				t.lastStatus = st
				ns := t.reconcileHostTailscaledLocked(st, mode)
				t.publish(ns)
				peerChanged = t.updatePeerSnapshotLocked(st)
				if mode == "auto" && st.BackendState != "Running" {
					wait = 15 * time.Second
				} else if st.BackendState == "Running" {
					wait = 10 * time.Second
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

func networkStatus(st *ipnstate.Status) NetworkStatus {
	n := NetworkStatus{
		State:    strings.ToLower(st.BackendState),
		SignedIn: st.HaveNodeKey,
		AuthURL:  st.AuthURL,
	}
	if small, required, recommended := detectSmallMTUCached(); len(small) > 0 {
		n.SmallMTUWarning = true
		n.SmallMTURequired = required
		n.SmallMTURecommended = recommended
		n.SmallMTUInterfaces = small
	}
	if st.Self != nil {
		n.DNSName = strings.TrimSuffix(st.Self.DNSName, ".")
		n.UserID = int64(st.Self.UserID)
		n.LoginName = st.User[st.Self.UserID].LoginName
		if st.Self.Tags != nil {
			n.Tags = st.Self.Tags.AsSlice()
		}
	}
	switch st.BackendState {
	case "Running":
		n.State = "connected"
	case "NeedsLogin":
		n.State = "signed-out"
		n.SignedIn = false
	case "NeedsMachineAuth":
		n.State = "needs-approval"
		n.NeedsMachineAuth = true
	}
	return n
}

func (t *tailnetService) monitor(ctx context.Context, node *tsnet.Server, lc *local.Client, done chan struct{}) {
	defer close(done)
	wait := time.Second
	for {
		st, err := lc.Status(ctx)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			t.publish(NetworkStatus{State: "error", Error: err.Error()})
			wait = 3 * time.Second
		} else {
			// Never wait for a lifecycle lock while shutdown waits for this monitor.
			peerChanged := false
			if t.mu.TryLock() {
				if t.node == node {
					t.lastStatus = st
					t.publish(t.reconcileLocked(st, node, lc))
					peerChanged = t.updatePeerSnapshotLocked(st)
				}
				t.mu.Unlock()
			}
			if peerChanged {
				t.owner.wakeTailscaleAutoMesh()
			}
			if st.BackendState == "Running" {
				wait = 10 * time.Second
			} else {
				wait = time.Second
			}
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

// reconcileLocked advertises an address only while its TLS listener exists.
func (t *tailnetService) reconcileLocked(st *ipnstate.Status, node *tsnet.Server, lc *local.Client) NetworkStatus {
	n := networkStatus(st)
	n.ActiveTailscaleMode = "tsnet"
	if !t.settings.Serve || st.BackendState != "Running" {
		t.stopServingLocked()
		return n
	}
	if len(st.CertDomains) == 0 || st.CurrentTailnet == nil || !st.CurrentTailnet.MagicDNSEnabled {
		t.stopServingLocked()
		n.MagicDNSDisabled = st.CurrentTailnet == nil || !st.CurrentTailnet.MagicDNSEnabled
		n.Error = "Enable MagicDNS and HTTPS certificates in the tailnet DNS settings."
		return n
	}
	if t.listener == nil {
		var ln net.Listener
		var err error
		if t.listen != nil {
			ln, err = t.listen(node)
		} else {
			ln, err = node.Listen("tcp", ":443")
		}
		if err != nil {
			n.Error = err.Error()
			return n
		}
		t.listener = tls.NewListener(ln, &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: lc.GetCertificate})
		srv := &http.Server{Handler: t.owner.remoteHandler(), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second}
		t.httpServer = srv
		listener := t.listener
		go func() {
			err := srv.Serve(listener)
			if err != nil && !errors.Is(err, http.ErrServerClosed) && !errors.Is(err, net.ErrClosed) {
				t.mu.Lock()
				defer t.mu.Unlock()
				if t.httpServer == srv {
					t.httpServer = nil
					t.listener = nil
					t.owner.setNetworkError(err)
				}
			}
		}()
	}
	if t.listener != nil {
		// Built-in tsnet serves TLS only on :443 in userspace netstack; do not advertise
		// host-bound directPort on Tailscale IPs since tsnet does not listen on directPort.
		n.TailscaleAddresses = t.buildTailscaleAddresses(st, false)
		if len(n.TailscaleAddresses) == 0 {
			n.TailscaleAddresses = []string{"https://" + st.CertDomains[0]}
		}
		n.Address = n.TailscaleAddresses[0]
	}
	return n
}

func (t *tailnetService) RefreshAddresses() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.lastStatus == nil || t.client == nil {
		return nil
	}
	if t.node != nil {
		t.publish(t.reconcileLocked(t.lastStatus, t.node, t.client))
	} else {
		t.publish(t.reconcileHostTailscaledLocked(t.lastStatus, t.lastMode))
	}
	return nil
}

type tailnetProbeHit struct {
	url    string
	status ServerStatus
}

func probeTailnetPeerURLs(ctx context.Context, hc *http.Client, urls []string, selfHostID string) (tailnetProbeHit, bool) {
	if len(urls) == 0 {
		return tailnetProbeHit{}, false
	}
	probeCtx, cancelAll := context.WithCancel(ctx)
	defer cancelAll()

	hitCh := make(chan tailnetProbeHit, len(urls))
	var wg sync.WaitGroup
	launch := func(rawURL string) {
		wg.Add(1)
		go func(u string) {
			defer wg.Done()
			attemptCtx, cancelAttempt := context.WithTimeout(probeCtx, tailnetProbeAttemptTimeout)
			defer cancelAttempt()
			req, reqErr := http.NewRequestWithContext(attemptCtx, http.MethodGet, strings.TrimRight(u, "/")+"/api/status", nil)
			if reqErr != nil {
				return
			}
			resp, doErr := hc.Do(req)
			if doErr != nil {
				return
			}
			var remoteSt ServerStatus
			decErr := json.NewDecoder(resp.Body).Decode(&remoteSt)
			_ = resp.Body.Close()
			if resp.StatusCode != 200 || decErr != nil || !remoteSt.Running || remoteSt.HostID == "" {
				return
			}
			if selfHostID != "" && remoteSt.HostID == selfHostID {
				return
			}
			select {
			case hitCh <- tailnetProbeHit{url: u, status: remoteSt}:
			default:
			}
		}(rawURL)
	}

	doneCh := make(chan struct{})
	go func() {
		defer close(doneCh)
		for i, u := range urls {
			if i > 0 {
				timer := time.NewTimer(tailnetProbeStagger)
				select {
				case <-probeCtx.Done():
					timer.Stop()
					wg.Wait()
					return
				case <-timer.C:
				}
			}
			if probeCtx.Err() != nil {
				wg.Wait()
				return
			}
			launch(u)
		}
		wg.Wait()
	}()

	select {
	case hit := <-hitCh:
		cancelAll()
		return hit, true
	case <-doneCh:
		select {
		case hit := <-hitCh:
			return hit, true
		default:
			return tailnetProbeHit{}, false
		}
	case <-ctx.Done():
		cancelAll()
		return tailnetProbeHit{}, false
	}
}

func (t *tailnetService) DiscoverPeers(ctx context.Context) ([]DiscoveredHost, error) {
	t.mu.Lock()
	lc := t.client
	hc := t.probeHTTPClient
	customPorts := append([]int(nil), t.probePorts...)
	node := t.node
	t.mu.Unlock()
	if lc == nil {
		return nil, nil
	}
	st, err := lc.Status(ctx)
	if err != nil || st == nil || st.Self == nil || st.BackendState != "Running" {
		return nil, nil
	}
	restrict, allowMembers := t.effectiveAccessSettings()
	type peerTarget struct {
		label string
		urls  []string
	}
	var targets []peerTarget
	ports := customPorts
	if len(ports) == 0 {
		ports = []int{defaultDirectPort}
	}
	for _, peer := range st.Peer {
		if !peerEligibleForTailnetDiscovery(st.Self, peer, restrict, allowMembers) {
			continue
		}
		var urls []string
		dnsName := strings.TrimSuffix(peer.DNSName, ".")
		if dnsName != "" && len(customPorts) == 0 {
			urls = appendUniqueString(urls, "https://"+dnsName)
		}
		for _, ip := range peer.TailscaleIPs {
			if ip.IsValid() && ip.Is4() {
				for _, port := range ports {
					urls = appendUniqueString(urls, "https://"+net.JoinHostPort(ip.String(), strconv.Itoa(port)))
				}
			}
		}
		for _, ip := range peer.TailscaleIPs {
			if ip.IsValid() && ip.Is6() {
				for _, port := range ports {
					urls = appendUniqueString(urls, "https://"+net.JoinHostPort(ip.String(), strconv.Itoa(port)))
				}
			}
		}
		if len(urls) == 0 {
			continue
		}
		lbl := strings.TrimSpace(peer.HostName)
		if dnsName != "" {
			if short, _, ok := strings.Cut(dnsName, "."); ok && short != "" {
				lbl = short
			} else {
				lbl = dnsName
			}
		}
		targets = append(targets, peerTarget{label: lbl, urls: urls})
	}
	if len(targets) == 0 {
		return nil, nil
	}

	var ownedTr *http.Transport
	if hc == nil {
		dialContext := (&net.Dialer{Timeout: tailnetProbeDialTimeout}).DialContext
		if node != nil {
			dialContext = node.Dial
		}
		ownedTr = &http.Transport{
			TLSClientConfig: &tls.Config{
				InsecureSkipVerify: true, // WireGuard CGNAT peer metadata discovery before SPKI is learned
				MinVersion:         tls.VersionTLS12,
			},
			DialContext: dialContext,
		}
		hc = &http.Client{
			Transport: ownedTr,
		}
		defer ownedTr.CloseIdleConnections()
	}

	selfHostID := ""
	if t.owner != nil {
		selfHostID = t.owner.hostID
	}
	results := make([]*DiscoveredHost, len(targets))
	var wg sync.WaitGroup
	for i, tgt := range targets {
		wg.Add(1)
		go func(idx int, pt peerTarget) {
			defer wg.Done()
			hit, ok := probeTailnetPeerURLs(ctx, hc, pt.urls, selfHostID)
			if !ok {
				return
			}
			remoteSt := hit.status
			lbl := strings.TrimSpace(remoteSt.HostLabel)
			if lbl == "" {
				lbl = pt.label
			}
			if lbl == "" {
				lbl = remoteSt.HostID
			}
			eps := make([]string, 0, len(remoteSt.Network.TailscaleAddresses)+1)
			if verified := strings.TrimRight(strings.TrimSpace(hit.url), "/"); verified != "" {
				eps = appendUniqueString(eps, verified)
			}
			for _, a := range remoteSt.Network.TailscaleAddresses {
				if trimmed := strings.TrimRight(strings.TrimSpace(a), "/"); trimmed != "" {
					eps = appendUniqueString(eps, trimmed)
				}
			}
			fp, _ := NormalizeTLSFingerprint(remoteSt.Network.TLSFingerprint)
			results[idx] = &DiscoveredHost{
				HostID:          remoteSt.HostID,
				Label:           lbl,
				Endpoints:       eps,
				TLSFingerprint:  fp,
				Source:          "tailscale",
				RequiresPairing: false,
			}
		}(i, tgt)
	}
	wg.Wait()

	out := make([]DiscoveredHost, 0, len(results))
	for _, r := range results {
		if r != nil {
			out = append(out, *r)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Label != out[j].Label {
			return out[i].Label < out[j].Label
		}
		return out[i].HostID < out[j].HostID
	})
	return out, nil
}

func (t *tailnetService) Login(ctx context.Context) (string, error) {
	t.mu.Lock()
	lc := t.client
	t.mu.Unlock()
	if lc == nil {
		return "", errors.New("Enable Tailscale before signing in.")
	}
	if err := lc.StartLoginInteractive(ctx); err != nil {
		return "", err
	}
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		st, err := lc.StatusWithoutPeers(ctx)
		if err != nil {
			return "", err
		}
		if st.AuthURL != "" {
			return st.AuthURL, nil
		}
		if st.BackendState == "Running" {
			return "", nil
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-ticker.C:
		}
	}
}

func (t *tailnetService) Logout(ctx context.Context) error {
	t.mu.Lock()
	if t.client != nil {
		if err := t.client.Logout(ctx); err != nil {
			t.mu.Unlock()
			return err
		}
	}
	t.stopLocked()
	t.peerSnapKey = ""
	t.hasOnlinePeers = false
	owner := t.owner
	t.publish(NetworkStatus{State: "signed-out"})
	t.mu.Unlock()
	if owner != nil {
		owner.resetTailscaleOptOuts()
		if owner.hosts != nil {
			if changed, listOut := owner.hosts.clearTailscalePeers(); changed {
				owner.broadcastHostsChanged(listOut)
			}
		}
	}
	return nil
}

func (t *tailnetService) Rename(ctx context.Context, hostname string) error {
	v := t.settings
	v.Hostname = hostname
	return t.Apply(ctx, v)
}

func (t *tailnetService) Close() { t.mu.Lock(); defer t.mu.Unlock(); t.closed = true; t.stopLocked() }

func (t *tailnetService) Authorize(ctx context.Context, remote string) (Principal, error) {
	t.mu.Lock()
	lc := t.client
	t.mu.Unlock()
	if lc == nil {
		return Principal{}, errors.New("Tailnet is unavailable.")
	}
	restrict, allowMembers := t.effectiveAccessSettings()
	who, err := lc.WhoIs(ctx, remote)
	if err != nil {
		return Principal{}, errors.New("Cannot verify tailnet identity.")
	}
	st, err := lc.StatusWithoutPeers(ctx)
	if err != nil || st == nil || st.Self == nil {
		if restrict {
			return Principal{}, errors.New("Cannot verify server identity.")
		}
	}
	return classifyTailscaleCaller(who, st, remote, "tsnet", "tailscale", restrict, allowMembers)
}

func classifyTailscaleCaller(who *apitype.WhoIsResponse, st *ipnstate.Status, remote, transport, pathName string, restrict, allowMembers bool) (Principal, error) {
	var loginName, nodeName string
	var userID int64
	if who != nil && who.UserProfile != nil {
		loginName = who.UserProfile.LoginName
		userID = int64(who.UserProfile.ID)
	}
	if who != nil && who.Node != nil {
		nodeName = strings.TrimSuffix(who.Node.Name, ".")
		if nodeName == "" {
			nodeName = strings.TrimSuffix(who.Node.ComputedName, ".")
		}
	}
	// Tagged devices are authorized by device, not by the account that owns
	// the tag. Drop the shared account identity so every tagged node keeps a
	// distinct principal.
	if who != nil && who.Node != nil && len(who.Node.Tags) > 0 {
		loginName = ""
		userID = 0
	}
	display := loginName
	if display == "" {
		display = nodeName
	}
	if display == "" {
		display = "tailscale"
	}

	serverTagged := st != nil && st.Self != nil && st.Self.Tags != nil && st.Self.Tags.Len() > 0
	if !serverTagged && st != nil && st.Self != nil && authorizeAccount(who, st) == nil {
		return Principal{
			Kind:          PrincipalKindExternal,
			Admission:     AdmissionTailscale,
			Transport:     transport,
			Path:          pathName,
			Display:       display,
			RemoteAddr:    remote,
			TailnetLogin:  loginName,
			TailnetUserID: userID,
			TailnetNode:   nodeName,
		}, nil
	}

	if restrict && !serverTagged {
		return Principal{}, authorizeAccount(who, st)
	}

	if allowMembers && who != nil && who.Node != nil {
		return Principal{
			Kind:          PrincipalKindExternal,
			Admission:     AdmissionTailscale,
			Transport:     transport,
			Path:          pathName,
			Display:       display,
			RemoteAddr:    remote,
			TailnetLogin:  loginName,
			TailnetUserID: userID,
			TailnetNode:   nodeName,
		}, nil
	}

	return Principal{
		Kind:          "anonymous",
		Admission:     AdmissionAnonymous,
		Transport:     transport,
		Path:          pathName,
		Display:       display,
		RemoteAddr:    remote,
		TailnetLogin:  loginName,
		TailnetUserID: userID,
		TailnetNode:   nodeName,
	}, nil
}

func authorizeAccount(who *apitype.WhoIsResponse, st *ipnstate.Status) error {
	if st == nil || st.Self == nil {
		return errors.New("Cannot verify server identity.")
	}
	if who == nil || who.Node == nil || who.UserProfile == nil || st.Self.UserID == 0 || who.UserProfile.ID != st.Self.UserID || who.Node.User != st.Self.UserID || len(who.Node.Tags) > 0 {
		return errors.New("This client belongs to another account.")
	}
	if st.Self.Tags != nil && st.Self.Tags.Len() > 0 {
		return errors.New("Account restriction is unavailable for tagged servers.")
	}
	return nil
}
