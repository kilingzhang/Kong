//go:build !kong_core && !kong_no_tailscale && !ios && !android

package kongd

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"kong/internal/kongproto"
	"kong/internal/pathfmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"tailscale.com/client/local"
	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/tsnet"
	"time"
)

func networkStatus(st *ipnstate.Status) kongproto.NetworkStatus {
	n := kongproto.NetworkStatus{
		State:    strings.ToLower(st.BackendState),
		SignedIn: st.HaveNodeKey,
		AuthURL:  st.AuthURL,
	}
	if st.BackendState == "Running" {
		localPrefixes := make([]netip.Prefix, 0, 2)
		for _, entry := range lanIPv4Inventory() {
			localPrefixes = append(localPrefixes, entry.prefix)
		}
		n.SubnetRoutes = advertisedSubnetRoutes(st, localPrefixes)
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

// advertisedSubnetRoutes lists approved subnet routes offered by other peers
// that are not already attached to this host. A private address inside one of
// these prefixes is reached through Tailscale rather than the local LAN.
func advertisedSubnetRoutes(st *ipnstate.Status, localPrefixes []netip.Prefix) []string {
	if st == nil {
		return nil
	}
	seen := make(map[netip.Prefix]struct{})
	routes := make([]string, 0, 4)
	for _, peer := range st.Peer {
		if peer == nil || !peer.Online || peer.PrimaryRoutes == nil {
			continue
		}
		for _, prefix := range peer.PrimaryRoutes.All() {
			if !prefix.IsValid() {
				continue
			}
			prefix = prefix.Masked()
			if prefix.Bits() == 0 || prefixOverlapsAny(prefix, localPrefixes) {
				continue
			}
			if _, dup := seen[prefix]; dup {
				continue
			}
			seen[prefix] = struct{}{}
			routes = append(routes, prefix.String())
		}
	}
	sort.Strings(routes)
	if len(routes) == 0 {
		return nil
	}
	return routes
}

func prefixOverlapsAny(prefix netip.Prefix, others []netip.Prefix) bool {
	for _, other := range others {
		if prefix.Overlaps(other) {
			return true
		}
	}
	return false
}

func (t *tailnetService) monitor(ctx context.Context, node *tsnet.Server, lc *local.Client, done chan struct{}) {
	defer close(done)
	busCtx, busCancel := context.WithCancel(ctx)
	defer busCancel()
	var busCh <-chan struct{}

	wait := time.Second
	for {
		st, err := lc.Status(ctx)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			t.publish(kongproto.NetworkStatus{State: "error", Error: err.Error()})
			wait = 3 * time.Second
		} else {
			// Never wait for a lifecycle lock while shutdown waits for this monitor.
			peerChanged := false
			if t.mu.TryLock() {
				if t.node == node {
					t.lastStatus = st
					t.lastStatusAt = time.Now()
					t.publish(t.reconcileLocked(st, node, lc))
					peerChanged = t.updatePeerSnapshotLocked(st)
				}
				t.mu.Unlock()
			}
			if peerChanged {
				t.owner.wakeTailscaleAutoMesh()
			}
			if st.BackendState == "Running" {
				if busCh == nil {
					busCh, _ = watchTailnetBusEvents(busCtx, lc)
				}
				if busCh != nil {
					wait = 60 * time.Second
				} else {
					wait = 10 * time.Second
				}
			} else {
				wait = time.Second
			}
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
			if !busClosed {
				break
			}
		}
	}
}

// reconcileLocked advertises an address only while its TLS listener exists.
func (t *tailnetService) reconcileLocked(st *ipnstate.Status, node *tsnet.Server, lc *local.Client) kongproto.NetworkStatus {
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
	status kongproto.ServerStatus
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
			var remoteSt kongproto.ServerStatus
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

func (t *tailnetService) DiscoverPeers(ctx context.Context) ([]kongproto.DiscoveredHost, error) {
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
		for _, ip := range peer.TailscaleIPs {
			if ip.IsValid() && ip.Is4() {
				for _, port := range ports {
					urls = kongproto.AppendUniqueString(urls, "https://"+net.JoinHostPort(ip.String(), strconv.Itoa(port)))
				}
			}
		}
		for _, ip := range peer.TailscaleIPs {
			if ip.IsValid() && ip.Is6() {
				for _, port := range ports {
					urls = kongproto.AppendUniqueString(urls, "https://"+net.JoinHostPort(ip.String(), strconv.Itoa(port)))
				}
			}
		}
		dnsName := strings.TrimSuffix(peer.DNSName, ".")
		if dnsName != "" && len(customPorts) == 0 {
			urls = kongproto.AppendUniqueString(urls, "https://"+dnsName)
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
	results := make([]*kongproto.DiscoveredHost, len(targets))
	sem := make(chan struct{}, 8)
	var wg sync.WaitGroup
	for i, tgt := range targets {
		wg.Add(1)
		go func(idx int, pt peerTarget) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-sem }()
			hit, ok := probeTailnetPeerURLs(ctx, hc, pt.urls, selfHostID)
			if !ok {
				return
			}
			remoteSt := hit.status
			lbl := strings.TrimSpace(pathfmt.DisplayHostLabel(remoteSt.HostLabel))
			if lbl == "" {
				lbl = strings.TrimSpace(pathfmt.DisplayHostLabel(pt.label))
			}
			if lbl == "" {
				lbl = remoteSt.HostID
			}
			eps := make([]string, 0, len(remoteSt.Network.TailscaleAddresses)+1)
			if verified := strings.TrimRight(strings.TrimSpace(hit.url), "/"); verified != "" {
				eps = kongproto.AppendUniqueString(eps, verified)
			}
			for _, a := range remoteSt.Network.TailscaleAddresses {
				if trimmed := strings.TrimRight(strings.TrimSpace(a), "/"); trimmed != "" {
					eps = kongproto.AppendUniqueString(eps, trimmed)
				}
			}
			fp, _ := kongproto.NormalizeTLSFingerprint(remoteSt.Network.TLSFingerprint)
			results[idx] = &kongproto.DiscoveredHost{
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

	out := make([]kongproto.DiscoveredHost, 0, len(results))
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
	owner := t.owner
	t.publish(kongproto.NetworkStatus{State: "signed-out"})
	t.mu.Unlock()
	if owner != nil {
		owner.resetTailscaleOptOuts()
		if owner.transports.hosts != nil {
			if changed, listOut := owner.transports.hosts.clearTailscalePeers(); changed {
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

func (t *tailnetService) Authorize(ctx context.Context, remote string) (kongproto.Principal, error) {
	t.mu.Lock()
	lc := t.client
	t.mu.Unlock()
	if lc == nil {
		return kongproto.Principal{}, errors.New("Tailnet is unavailable.")
	}
	restrict, allowMembers := t.effectiveAccessSettings()
	who, err := lc.WhoIs(ctx, remote)
	if err != nil {
		return kongproto.Principal{}, errors.New("Cannot verify tailnet identity.")
	}
	st, err := lc.StatusWithoutPeers(ctx)
	if err != nil || st == nil || st.Self == nil {
		if restrict {
			return kongproto.Principal{}, errors.New("Cannot verify server identity.")
		}
	}
	return classifyTailscaleCaller(who, st, remote, "tsnet", "tailscale", restrict, allowMembers)
}

func classifyTailscaleCaller(who *apitype.WhoIsResponse, st *ipnstate.Status, remote, transport, pathName string, restrict, allowMembers bool) (kongproto.Principal, error) {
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
		return kongproto.Principal{
			Kind:          kongproto.PrincipalKindExternal,
			Admission:     kongproto.AdmissionTailscale,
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
		return kongproto.Principal{}, authorizeAccount(who, st)
	}

	if allowMembers && who != nil && who.Node != nil {
		return kongproto.Principal{
			Kind:          kongproto.PrincipalKindExternal,
			Admission:     kongproto.AdmissionTailscale,
			Transport:     transport,
			Path:          pathName,
			Display:       display,
			RemoteAddr:    remote,
			TailnetLogin:  loginName,
			TailnetUserID: userID,
			TailnetNode:   nodeName,
		}, nil
	}

	return kongproto.Principal{
		Kind:          "anonymous",
		Admission:     kongproto.AdmissionAnonymous,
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

// RefreshStatusOnce fetches a fresh Tailscale status snapshot at most once per
// ~900ms so on-demand link stats inspection gets current CurAddr/Relay values
// without spawning per-peer status calls inside loops.
func (t *tailnetService) RefreshStatusOnce(ctx context.Context) {
	if t == nil {
		return
	}
	t.mu.Lock()
	lc := t.client
	lastAt := t.lastStatusAt
	hasLast := t.lastStatus != nil
	closed := t.closed
	t.mu.Unlock()
	if closed || lc == nil || (hasLast && time.Since(lastAt) < 900*time.Millisecond) {
		return
	}
	probeCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	st, err := lc.Status(probeCtx)
	cancel()
	if err != nil || st == nil {
		return
	}
	t.mu.Lock()
	if t.client == lc && !t.closed {
		t.lastStatus = st
		t.lastStatusAt = time.Now()
	}
	t.mu.Unlock()
}

// PeerLinkInfo looks up cached Tailscale Direct (CurAddr) vs DERP relay state
// for a peer matching any of the supplied endpoint URLs or host addresses.
func (t *tailnetService) PeerLinkInfo(endpoints []string) tailnetPeerLinkInfo {
	if t == nil || len(endpoints) == 0 {
		return tailnetPeerLinkInfo{}
	}
	hosts := extractTailscaleLookupHosts(endpoints)
	if len(hosts) == 0 {
		return tailnetPeerLinkInfo{}
	}
	t.mu.Lock()
	st := t.lastStatus
	t.mu.Unlock()
	if st == nil || len(st.Peer) == 0 {
		return tailnetPeerLinkInfo{}
	}

	var shortFallback *ipnstate.PeerStatus
	for _, peer := range st.Peer {
		if peer == nil {
			continue
		}
		if matchTailscalePeerExact(peer, hosts) {
			return tailnetInfoFromPeerStatus(peer)
		}
		if shortFallback == nil && matchTailscalePeerShort(peer, hosts) {
			shortFallback = peer
		}
	}
	if shortFallback != nil {
		return tailnetInfoFromPeerStatus(shortFallback)
	}
	return tailnetPeerLinkInfo{}
}

func extractTailscaleLookupHosts(endpoints []string) []string {
	out := make([]string, 0, len(endpoints))
	seen := make(map[string]bool, len(endpoints))
	add := func(h string) {
		h = strings.ToLower(strings.TrimSuffix(strings.Trim(strings.TrimSpace(h), "[]"), "."))
		if h == "" || seen[h] {
			return
		}
		seen[h] = true
		out = append(out, h)
	}
	for _, raw := range endpoints {
		clean := strings.TrimSpace(raw)
		if clean == "" {
			continue
		}
		if strings.Contains(clean, "://") {
			if u, err := url.Parse(clean); err == nil && u.Hostname() != "" {
				add(u.Hostname())
				continue
			}
		}
		if h, _, err := net.SplitHostPort(clean); err == nil && h != "" {
			add(h)
			continue
		}
		add(clean)
	}
	return out
}

func matchTailscalePeerExact(peer *ipnstate.PeerStatus, hosts []string) bool {
	dns := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(peer.DNSName), "."))
	for _, cand := range hosts {
		if dns != "" && cand == dns {
			return true
		}
		for _, ip := range peer.TailscaleIPs {
			if ip.IsValid() && strings.EqualFold(ip.String(), cand) {
				return true
			}
		}
	}
	return false
}

func matchTailscalePeerShort(peer *ipnstate.PeerStatus, hosts []string) bool {
	dns := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(peer.DNSName), "."))
	shortDNS := ""
	if dns != "" {
		shortDNS, _, _ = strings.Cut(dns, ".")
	}
	hostName := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(peer.HostName), "."))
	for _, cand := range hosts {
		if shortDNS != "" && cand == shortDNS {
			return true
		}
		if hostName != "" && cand == hostName {
			return true
		}
	}
	return false
}

func tailnetInfoFromPeerStatus(peer *ipnstate.PeerStatus) tailnetPeerLinkInfo {
	curAddr := strings.TrimSpace(peer.CurAddr)
	return tailnetPeerLinkInfo{
		Found:      true,
		Direct:     curAddr != "",
		DirectAddr: curAddr,
		Relay:      strings.TrimSpace(peer.Relay),
		RxBytes:    peer.RxBytes,
		TxBytes:    peer.TxBytes,
	}
}
