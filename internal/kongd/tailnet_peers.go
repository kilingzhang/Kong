//go:build !kong_core && !kong_no_tailscale && !ios && !android

package kongd

import (
	"context"
	"errors"
	"kong/internal/kongproto"
	"kong/internal/pathfmt"
	"net/netip"
	"sort"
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

// DiscoverPeers reads the card of every tailnet device this server would
// trust, from its introduction service. A card carries the device key.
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
	restrict, allowMembers := t.effectiveAccessSettings()
	type peerTarget struct {
		label string
		addrs []string
	}
	var targets []peerTarget
	for _, peer := range st.Peer {
		if !peerEligibleForTailnetDiscovery(st.Self, peer, restrict, allowMembers) {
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
			card, err := fetchTailnetCard(ctx, hc, pt.addrs, selfHostID)
			if err != nil {
				return
			}
			key := strings.ToLower(strings.TrimSpace(card.Channels.P2P.EndpointID))
			if card.HostID == "" || strings.EqualFold(card.HostID, selfHostID) || !kongproto.IsIrohEndpointID(key) {
				return
			}
			lbl := firstNonEmptyString(pathfmt.DisplayHostLabel(card.Label), pathfmt.DisplayHostLabel(pt.label), card.HostID)
			results[idx] = &kongproto.DiscoveredHost{
				HostID:          card.HostID,
				Label:           lbl,
				Endpoints:       []string{kongproto.FormatIrohP2PEndpoint(key)},
				IrohEndpointID:  key,
				IrohRelayURLs:   card.Channels.P2P.RelayURLs,
				IrohDirectAddrs: card.Channels.P2P.DirectAddrs,
				Source:          "tailscale",
				Card:            &card,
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

// RequestToken asks the device at one of its tailnet road addresses for a
// token this server presents to it.
func (t *tailnetService) RequestToken(ctx context.Context, addrs []string) (string, error) {
	t.mu.Lock()
	node := t.node
	hc := t.introClient
	t.mu.Unlock()
	if hc == nil {
		var done func()
		hc, done = tailnetIntroClient(node)
		defer done()
	}
	t.owner.mu.Lock()
	self := tailnetTokenRequest{HostID: t.owner.hostID, Label: t.owner.currentHostLabelLocked()}
	t.owner.mu.Unlock()
	return fetchTailnetToken(ctx, hc, addrs, self)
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
