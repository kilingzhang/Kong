package remotedesktop

import (
	"context"
	"errors"
	"slices"
	"strings"

	"kong/internal/client/gateway"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
)

var (
	errRemoteDesktopNoEncryptedRoute = errors.New("remotehost: the computer has no device key")
)

type remoteDesktopDialOptions struct {
	Record          kongproto.HostRecord
	PrimaryEndpoint string
	StateDir        string
	// ViaServer reaches the computer through this computer's own server,
	// which owns the link to it (the desktop app). Otherwise the session
	// uses the app's own link (the phone app).
	ViaServer   bool
	ClientLabel string
}

// remoteDesktopEndpoints lists how a phone session reaches rec: preferred
// first, then the computer's device link.
func remoteDesktopEndpoints(rec kongproto.HostRecord, preferred string) []string {
	var out []string
	add := func(ep string) {
		clean := strings.TrimSpace(ep)
		if clean == "" || slices.Contains(out, clean) || !strings.HasPrefix(clean, "p2p://") {
			return
		}
		if _, ok := kongproto.ParseP2PEndpoint(clean); ok {
			out = append(out, clean)
		}
	}
	add(preferred)
	if key := kongproto.NodeCardFromHostRecord(rec).DeviceKey(); key != "" {
		add(kongproto.FormatIrohP2PEndpoint(key))
	}
	return out
}

// desktopEndpointsFor lists how a phone session reaches rec.
func (r *Controller) desktopEndpointsFor(rec kongproto.HostRecord) []string {
	return remoteDesktopEndpoints(rec, "")
}

func (r *Controller) desktopEndpointFor(rec kongproto.HostRecord) string {
	eps := r.desktopEndpointsFor(rec)
	if len(eps) == 0 {
		return ""
	}
	return eps[0]
}

// mobileIngressRemoteDesktopHost constructs the dialable HostRecord for the
// mobile client's active remote ingress gateway from BootstrapGatewayStore.
// On desktop, the ingress gateway is the local machine itself and returns false.
func (r *Controller) mobileIngressRemoteDesktopHost() (kongproto.HostRecord, bool) {
	if r == nil || r.host.IsDesktopPlatform() {
		return kongproto.HostRecord{}, false
	}
	snap := r.host.IngressHostSnapshot()
	if snap.Store == nil {
		return kongproto.HostRecord{}, false
	}
	hostID := strings.TrimSpace(snap.ServerHostID)
	selectedID := strings.TrimSpace(snap.Store.SelectedGatewayID())
	var matchedID, matchedHostID, matchedLabel, matchedSource string
	var matchedEndpoints, matchedRelays, matchedDirectAddrs []string
	var matchedCard *kongproto.NodeCard
	var matchedMode kongproto.RemoteDesktopMode
	var matchedAppleAddr, matchedAppleUser string
	found := false
	setMatched := func(g gateway.BootstrapGateway) {
		matchedID, matchedHostID, matchedLabel = g.ID, g.HostID, g.Label
		matchedRelays, matchedSource = g.IrohRelayURLs, g.Source
		matchedEndpoints, matchedDirectAddrs, matchedCard = g.Endpoints, g.IrohDirectAddrs, g.Card
		matchedMode, matchedAppleAddr, matchedAppleUser = g.RemoteDesktopMode, g.AppleShareAddr, g.AppleShareUser
		found = true
	}
	for _, g := range snap.Store.List() {
		if snap.ActiveID != "" && (strings.EqualFold(g.ID, snap.ActiveID) || (g.HostID != "" && strings.EqualFold(g.HostID, snap.ActiveID))) {
			setMatched(g)
			break
		}
		if hostID != "" && g.HostID != "" && strings.EqualFold(g.HostID, hostID) {
			setMatched(g)
			break
		}
		if !found && selectedID != "" && strings.EqualFold(g.ID, selectedID) {
			setMatched(g)
		}
	}
	if !found {
		return kongproto.HostRecord{}, false
	}
	eps := slices.Clone(matchedEndpoints)
	var card *kongproto.NodeCard
	if matchedCard != nil {
		cp := *matchedCard
		card = &cp
	}
	if snap.ServerNodeCard != nil {
		cp := snap.ServerNodeCard.Normalized()
		card = &cp
		if key := cp.DeviceKey(); key != "" {
			eps = []string{kongproto.FormatIrohP2PEndpoint(key)}
		}
	}
	var cardLabel, cardHostname string
	if card != nil {
		cardLabel = card.Label
		cardHostname = card.Capabilities.Hostname
	}
	lbl := kit.FirstDisplayHostLabel(snap.ActiveLabel, matchedLabel, cardLabel, cardHostname, snap.ServerLabel)
	return r.enrichRemoteDesktopHostRecord(kongproto.HostRecord{
		ID:                matchedID,
		HostID:            kit.FirstNonEmptyString(matchedHostID, hostID),
		Label:             lbl,
		Endpoints:         eps,
		IrohRelayURLs:     firstNonEmptyList(matchedRelays, snap.ServerRelays),
		IrohDirectAddrs:   slices.Clone(matchedDirectAddrs),
		Source:            matchedSource,
		Card:              card,
		RemoteDesktopMode: matchedMode,
		AppleShareAddr:    matchedAppleAddr,
		AppleShareUser:    matchedAppleUser,
	}), true
}

// enrichRemoteDesktopHostRecord fills redacted credentials (Token, device
// key and roads, Card) from the client's local BootstrapGatewayStore, synced
// iCloud registry, and gateway host cache.
//
// In single-gateway mode, hosts.list / server.bootstrap redact peer tokens for
// remote callers (such as iOS) and hosts_changed broadcasts redact tokens for
// all callers, while Remote Desktop connects to the target host itself.
func (r *Controller) enrichRemoteDesktopHostRecord(rec kongproto.HostRecord) kongproto.HostRecord {
	if r == nil {
		return rec
	}
	wantID := strings.TrimSpace(rec.ID)
	wantHostID := strings.TrimSpace(rec.HostID)
	wantKey := kongproto.NodeCardFromHostRecord(rec).DeviceKey()
	matchesIdentity := func(id, hostID, key string) bool {
		if wantHostID != "" && hostID != "" && strings.EqualFold(wantHostID, hostID) {
			return true
		}
		if wantID != "" && id != "" && strings.EqualFold(wantID, id) {
			return true
		}
		if wantID != "" && hostID != "" && strings.EqualFold(wantID, hostID) {
			return true
		}
		if wantHostID != "" && id != "" && strings.EqualFold(wantHostID, id) {
			return true
		}
		return wantKey != "" && key != "" && wantKey == key
	}
	mergeFields := func(hostID string, relays, directAddrs, endpoints []string, card *kongproto.NodeCard) {
		if strings.TrimSpace(rec.HostID) == "" && strings.TrimSpace(hostID) != "" {
			rec.HostID = strings.TrimSpace(hostID)
			wantHostID = rec.HostID
		}
		if len(rec.IrohRelayURLs) == 0 && len(relays) > 0 {
			rec.IrohRelayURLs = slices.Clone(relays)
		}
		if len(rec.IrohDirectAddrs) == 0 && len(directAddrs) > 0 {
			rec.IrohDirectAddrs = slices.Clone(directAddrs)
		}
		if len(rec.Endpoints) == 0 && len(endpoints) > 0 {
			rec.Endpoints = slices.Clone(endpoints)
		}
		if rec.Card == nil && card != nil {
			cp := *card
			rec.Card = &cp
		}
		if wantKey == "" {
			wantKey = kongproto.NodeCardFromHostRecord(rec).DeviceKey()
		}
	}
	mergePrefs := func(mode kongproto.RemoteDesktopMode, addr, user string) {
		if rec.RemoteDesktopMode == "" && mode != "" {
			rec.RemoteDesktopMode = mode
		}
		if strings.TrimSpace(rec.AppleShareAddr) == "" && addr != "" {
			rec.AppleShareAddr = addr
		}
		if strings.TrimSpace(rec.AppleShareUser) == "" && user != "" {
			rec.AppleShareUser = user
		}
	}
	recordKey := func(r kongproto.HostRecord) string { return kongproto.NodeCardFromHostRecord(r).DeviceKey() }
	gatewayKey := func(g gateway.BootstrapGateway) string {
		return recordKey(kongproto.HostRecord{HostID: g.HostID, Endpoints: g.Endpoints, IrohRelayURLs: g.IrohRelayURLs, IrohDirectAddrs: g.IrohDirectAddrs, Card: g.Card})
	}

	snap := r.host.HostEnrichmentSnapshot()

	// 1. Check the phone's saved computers.
	if snap.Store != nil {
		entries := snap.Store.List()
		for _, g := range entries {
			if matchesIdentity(g.ID, g.HostID, gatewayKey(g)) {
				mergePrefs(g.RemoteDesktopMode, g.AppleShareAddr, g.AppleShareUser)
			}
		}
		for _, g := range entries {
			if matchesIdentity(g.ID, g.HostID, gatewayKey(g)) {
				mergeFields(g.HostID, g.IrohRelayURLs, g.IrohDirectAddrs, g.Endpoints, g.Card)
			}
		}
	}

	// 2. Check in-memory iCloud Mesh registry (same-Apple-Account peers).
	for _, entry := range snap.CloudRegistry {
		if matchesIdentity("icloud:"+entry.HostID, entry.HostID, entry.Card.DeviceKey()) {
			cardCopy := entry.Card
			var cardPtr *kongproto.NodeCard
			if cardCopy.HostID != "" || cardCopy.DeviceKey() != "" {
				cardPtr = &cardCopy
			}
			mergeFields(entry.HostID, entry.IrohRelayURLs, entry.IrohDirectAddrs, entry.Endpoints, cardPtr)
		}
	}

	// 3. Fall back to the gateway host list cache (preserves desktop tokens).
	for _, h := range snap.GatewayHosts {
		if matchesIdentity(h.ID, h.HostID, recordKey(h)) {
			mergePrefs(h.RemoteDesktopMode, h.AppleShareAddr, h.AppleShareUser)
			mergeFields(h.HostID, h.IrohRelayURLs, h.IrohDirectAddrs, h.Endpoints, h.Card)
		}
	}
	return rec
}

func (r *Controller) remoteHostRecord(hostID string) kongproto.HostRecord {
	want := strings.TrimSpace(hostID)
	if ingress, ok := r.mobileIngressRemoteDesktopHost(); ok {
		if (want != "" && strings.EqualFold(strings.TrimSpace(ingress.HostID), want)) ||
			(want != "" && strings.EqualFold(strings.TrimSpace(ingress.ID), want)) {
			return ingress
		}
	}
	for _, rec := range r.host.RemoteHostsSnapshot() {
		if strings.EqualFold(strings.TrimSpace(rec.HostID), want) || strings.EqualFold(strings.TrimSpace(rec.ID), want) {
			return r.enrichRemoteDesktopHostRecord(rec)
		}
	}
	return r.enrichRemoteDesktopHostRecord(kongproto.HostRecord{HostID: hostID, ID: hostID})
}

// dialRemoteDesktopControl opens the control session remote desktop streams
// over: through this computer's server on a desktop, on the app's own link
// to the computer on a phone.
func dialRemoteDesktopControl(ctx context.Context, opts remoteDesktopDialOptions) (*kongrpc.Client, error) {
	if opts.ViaServer {
		node := strings.TrimSpace(opts.Record.HostID)
		if node == "" {
			node = strings.TrimSpace(opts.Record.ID)
		}
		if node == "" {
			return nil, errRemoteDesktopNoEncryptedRoute
		}
		return kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
			Config:      daemonctl.Config{StateDir: opts.StateDir},
			Node:        node,
			ClientLabel: opts.ClientLabel,
			ClientKind:  "app",
		})
	}
	candidates := remoteDesktopEndpoints(opts.Record, opts.PrimaryEndpoint)
	if len(candidates) == 0 {
		return nil, errRemoteDesktopNoEncryptedRoute
	}
	card := kongproto.NodeCardFromHostRecord(opts.Record)
	var lastErr error
	for _, ep := range candidates {
		client, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
			Config:        daemonctl.Config{StateDir: opts.StateDir},
			Endpoint:      ep,
			HostLabel:     opts.Record.Label,
			Card:        &card,
			ClientLabel: opts.ClientLabel,
			ClientKind:  "app",
		})
		if err == nil {
			return client, nil
		}
		lastErr = err
		if remoteDesktopIsNotYours(err) || ctx.Err() != nil {
			return nil, err
		}
	}
	return nil, lastErr
}

// firstNonEmptyList returns a copy of the first list that is not empty.
func firstNonEmptyList(lists ...[]string) []string {
	for _, l := range lists {
		if len(l) > 0 {
			return slices.Clone(l)
		}
	}
	return nil
}
