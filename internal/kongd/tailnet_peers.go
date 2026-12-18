//go:build !kong_core && !kong_no_tailscale && !ios && !android

package kongd

import (
	"context"
	"errors"
	"kong/internal/kongproto"
	"net/netip"
	"sort"
	"strings"
	"sync"
	"tailscale.com/client/local"
	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/tailcfg"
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

// reconcileLocked reports the embedded node's status and keeps the tailnet
// road on its addresses.
func (t *tailnetService) reconcileLocked(st *ipnstate.Status, node *tsnet.Server, _ *local.Client) kongproto.NetworkStatus {
	n := networkStatus(st)
	n.ActiveTailscaleMode = "tsnet"
	n.TailscaleAddresses = t.serveRoadLocked(st, node)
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

// DiscoverPeers swaps cards with every tailnet device Tailscale shows to be
// the user's, through its introduction service. A card carries the device
// key.
func (t *tailnetService) DiscoverPeers(ctx context.Context) ([]kongproto.DiscoveredHost, error) {
	t.mu.Lock()
	lc := t.client
	node := t.node
	hc := t.introClient
	t.mu.Unlock()
	if lc == nil {
		return nil, nil
	}
	st, err := lc.Status(ctx)
	if err != nil || st == nil || st.Self == nil || st.BackendState != "Running" {
		return nil, nil
	}
	type peerTarget struct {
		label string
		addrs []string
	}
	var targets []peerTarget
	for _, peer := range st.Peer {
		if !tailnetPeerIsYours(st, peer) {
			continue
		}
		addrs := tailnetLinkAddrs(peer.TailscaleIPs)
		if len(addrs) == 0 {
			continue
		}
		lbl := strings.TrimSpace(peer.HostName)
		if dnsName := strings.TrimSuffix(peer.DNSName, "."); dnsName != "" {
			if short, _, ok := strings.Cut(dnsName, "."); ok && short != "" {
				lbl = short
			} else {
				lbl = dnsName
			}
		}
		targets = append(targets, peerTarget{label: lbl, addrs: addrs})
	}
	if len(targets) == 0 {
		return nil, nil
	}
	if hc == nil {
		var done func()
		hc, done = tailnetIntroClient(node)
		defer done()
	}

	t.owner.mu.Lock()
	self := t.owner.currentNodeCardLocked()
	selfHostID := t.owner.hostID
	t.owner.mu.Unlock()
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
			card, err := swapTailnetCards(ctx, hc, pt.addrs, self)
			if err != nil {
				return
			}
			if h, ok := tailnetDiscoveredHost(card, pt.label, selfHostID); ok {
				results[idx] = &h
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
	who, err := lc.WhoIs(ctx, remote)
	if err != nil {
		return kongproto.Principal{}, errors.New("Cannot verify tailnet identity.")
	}
	st, _ := lc.Status(ctx)
	return classifyTailscaleCaller(who, st, remote, "tsnet", "tailscale"), nil
}

// classifyTailscaleCaller admits a tailnet caller Tailscale shows to be the
// user's (tailnetIsYours) and leaves any other one anonymous.
func classifyTailscaleCaller(who *apitype.WhoIsResponse, st *ipnstate.Status, remote, transport, pathName string) kongproto.Principal {
	var loginName, nodeName string
	var userID tailcfg.UserID
	tagged, sharee := false, false
	if who != nil && who.UserProfile != nil {
		loginName = who.UserProfile.LoginName
		userID = who.UserProfile.ID
	}
	if who != nil && who.Node != nil {
		nodeName = strings.TrimSuffix(who.Node.Name, ".")
		if nodeName == "" {
			nodeName = strings.TrimSuffix(who.Node.ComputedName, ".")
		}
		tagged = len(who.Node.Tags) > 0
		sharee = !who.Node.Sharer.IsZero()
		if !tagged {
			userID = who.Node.User
		}
	}
	// A tagged node has no person behind it: it is known by its node, and
	// every tagged node keeps a distinct principal.
	if tagged {
		loginName = ""
		userID = 0
	}
	display := firstNonEmptyString(loginName, nodeName, "tailscale")
	p := kongproto.Principal{
		Kind:          "anonymous",
		Admission:     kongproto.AdmissionAnonymous,
		Transport:     transport,
		Path:          pathName,
		Display:       display,
		RemoteAddr:    remote,
		TailnetLogin:  loginName,
		TailnetUserID: int64(userID),
		TailnetNode:   nodeName,
	}
	if who != nil && who.Node != nil && tailnetIsYours(st, userID, tagged, sharee) {
		p.Kind = kongproto.PrincipalKindExternal
		p.Admission = kongproto.AdmissionTailscale
	}
	return p
}
