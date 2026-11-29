package main

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"kong/internal/transport/sshaskpass"

	"kong/internal/client/gateway"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/meshconn"
)

var (
	errRemoteDesktopNoEncryptedRoute = errors.New("remotehost: no encrypted route available")
	errRemoteDesktopNeedsPairing     = errors.New("remotehost: bearer token required")
)

type remoteDesktopDialOptions struct {
	Record          kongproto.HostRecord
	PrimaryEndpoint string
	StateDir        string
	AllowSSH        bool
	LocalNet        meshconn.LocalNetSnapshot
	ClientLabel     string
	AskpassHandler  sshaskpass.PromptHandler
	P2PDialFor      func(rec kongproto.HostRecord, ep string) func(context.Context) (meshconn.P2PDialResult, error)
}

// planRemoteDesktopEndpoints builds the ordered list of encrypted routes for an
// on-demand direct Remote Desktop media connection using kongd's shared
// BuildHostDialPlan Pre-Dial Filter (skipping unavailable LAN/Tailscale routes
// and disabling SSH on mobile), while preferring an already-active encrypted
// control endpoint when provided.
func planRemoteDesktopEndpoints(rec kongproto.HostRecord, primaryEndpoint string, snap meshconn.LocalNetSnapshot, allowSSH bool) []string {
	var out []string
	seen := make(map[string]bool, len(rec.Endpoints)+1)
	add := func(ep string) {
		clean := strings.TrimSpace(ep)
		if clean == "" || seen[clean] {
			return
		}
		if !allowSSH && strings.HasPrefix(clean, "ssh://") {
			return
		}
		if !kongproto.EndpointCarriesEncryption(clean) {
			return
		}
		seen[clean] = true
		out = append(out, clean)
	}

	add(primaryEndpoint)

	in := meshconn.HostDialInput{
		Card:         kongproto.NodeCardFromHostRecord(rec),
		RawEndpoints: slices.Clone(rec.Endpoints),
		RelaySecret:  strings.TrimSpace(rec.RelayURL),
		AllowSSH:     allowSSH,
	}
	plan := meshconn.BuildHostDialPlan(in, snap, "")
	for _, cand := range plan.Candidates {
		for _, ep := range cand.Endpoints {
			add(ep)
		}
	}

	// Preserve any custom encrypted endpoint not classified into the standard
	// NodeCard channels when Pre-Dial Filter produced no candidates.
	if len(out) == 0 {
		for _, ep := range rec.Endpoints {
			add(ep)
		}
	}
	return out
}

// desktopEndpointsFor orders encrypted direct media routes for rec using the
// shared HostConnector Pre-Dial Filter, preferring the active route when known.
func (a *app) desktopEndpointsFor(rec kongproto.HostRecord) []string {
	primary := ""
	if conn, ok := a.remoteConnSnapshot(rec.ID); ok {
		primary = conn.activeEndpoint
	}
	return planRemoteDesktopEndpoints(rec, primary, a.remoteDesktopLocalNetSnapshot(), a.isDesktopPlatform())
}

func (a *app) desktopEndpointFor(rec kongproto.HostRecord) string {
	eps := a.desktopEndpointsFor(rec)
	if len(eps) == 0 {
		return ""
	}
	return eps[0]
}

// mobileIngressRemoteDesktopHost constructs the dialable HostRecord for the
// mobile client's active remote ingress gateway from BootstrapGatewayStore.
// On desktop, the ingress gateway is the local machine itself and returns false.
func (a *app) mobileIngressRemoteDesktopHost() (kongproto.HostRecord, bool) {
	if a == nil || a.isDesktopPlatform() {
		return kongproto.HostRecord{}, false
	}
	a.gw.mu.RLock()
	store := a.gw.bootstrapStore
	activeID := strings.TrimSpace(a.gw.activeGatewayID)
	activeLabel := strings.TrimSpace(a.gw.activeGatewayLabel)
	a.gw.mu.RUnlock()
	if store == nil {
		return kongproto.HostRecord{}, false
	}
	hostID := strings.TrimSpace(a.server.status.HostID)
	selectedID := strings.TrimSpace(store.SelectedGatewayID())
	var matched *gateway.BootstrapGateway
	for _, g := range store.List() {
		if activeID != "" && (strings.EqualFold(g.ID, activeID) || (g.HostID != "" && strings.EqualFold(g.HostID, activeID))) {
			cp := g
			matched = &cp
			break
		}
		if hostID != "" && g.HostID != "" && strings.EqualFold(g.HostID, hostID) {
			cp := g
			matched = &cp
			break
		}
		if matched == nil && selectedID != "" && strings.EqualFold(g.ID, selectedID) {
			cp := g
			matched = &cp
		}
	}
	if matched == nil {
		return kongproto.HostRecord{}, false
	}
	eps := slices.Clone(matched.Endpoints)
	var card *kongproto.NodeCard
	if matched.Card != nil {
		cp := *matched.Card
		card = &cp
	}
	if a.server.status.NodeCard != nil {
		cp := a.server.status.NodeCard.Normalized()
		card = &cp
		if liveEps := cp.AllEndpoints(); len(liveEps) > 0 {
			eps = liveEps
		}
	}
	lbl := firstNonEmptyString(activeLabel, matched.Label, a.server.status.HostLabel)
	return a.enrichRemoteDesktopHostRecord(kongproto.HostRecord{
		ID:              matched.ID,
		HostID:          firstNonEmptyString(matched.HostID, hostID),
		Label:           lbl,
		Endpoints:       eps,
		TLSFingerprint:  firstNonEmptyString(matched.TLSFingerprint, a.server.status.Network.TLSFingerprint),
		IrohRelayURL:    firstNonEmptyString(matched.IrohRelayURL, a.server.status.Network.IrohRelayURL),
		IrohDirectAddrs: slices.Clone(matched.IrohDirectAddrs),
		RelayURL:        matched.RelayURL,
		Token:           matched.Token,
		Source:          matched.Source,
		Card:            card,
	}), true
}

// enrichRemoteDesktopHostRecord fills redacted direct-dial credentials (Token,
// RelayURL, TLSFingerprint, Iroh hints, Endpoints, Card) from the client's local
// BootstrapGatewayStore, synced iCloud registry, and gateway host cache.
//
// In single-gateway mode, hosts.list / server.bootstrap redact peer tokens for
// remote callers (such as iOS) and hosts_changed broadcasts redact tokens for
// all callers, while Remote Desktop dials the target host directly for RTP media.
func (a *app) enrichRemoteDesktopHostRecord(rec kongproto.HostRecord) kongproto.HostRecord {
	if a == nil {
		return rec
	}
	wantID := strings.TrimSpace(rec.ID)
	wantHostID := strings.TrimSpace(rec.HostID)
	wantFP := strings.TrimSpace(rec.TLSFingerprint)
	matchesIdentity := func(id, hostID, fp string) bool {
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
		if wantFP != "" && fp != "" && strings.EqualFold(wantFP, fp) {
			return true
		}
		return false
	}
	mergeFields := func(hostID, token, relayURL, tlsFP, irohRelay string, directAddrs, endpoints []string, card *kongproto.NodeCard) {
		if strings.TrimSpace(rec.HostID) == "" && strings.TrimSpace(hostID) != "" {
			rec.HostID = strings.TrimSpace(hostID)
			wantHostID = rec.HostID
		}
		if strings.TrimSpace(rec.Token) == "" && strings.TrimSpace(token) != "" {
			rec.Token = strings.TrimSpace(token)
		}
		if strings.TrimSpace(rec.RelayURL) == "" && strings.TrimSpace(relayURL) != "" {
			rec.RelayURL = strings.TrimSpace(relayURL)
		}
		if strings.TrimSpace(rec.TLSFingerprint) == "" && strings.TrimSpace(tlsFP) != "" {
			rec.TLSFingerprint = strings.TrimSpace(tlsFP)
			wantFP = rec.TLSFingerprint
		}
		if strings.TrimSpace(rec.IrohRelayURL) == "" && strings.TrimSpace(irohRelay) != "" {
			rec.IrohRelayURL = strings.TrimSpace(irohRelay)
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
	}

	a.gw.mu.RLock()
	store := a.gw.bootstrapStore
	hostsCopy := slices.Clone(a.gw.hosts)
	a.gw.mu.RUnlock()

	// 1. Check BootstrapGatewayStore (Keychain-backed tokens on mobile). Prefer
	// entries carrying a bearer token when multiple records match the same host.
	if store != nil {
		entries := store.List()
		for _, g := range entries {
			if strings.TrimSpace(g.Token) == "" {
				continue
			}
			if matchesIdentity(g.ID, g.HostID, g.TLSFingerprint) {
				mergeFields(g.HostID, g.Token, g.RelayURL, g.TLSFingerprint, g.IrohRelayURL, g.IrohDirectAddrs, g.Endpoints, g.Card)
				break
			}
		}
		for _, g := range entries {
			if matchesIdentity(g.ID, g.HostID, g.TLSFingerprint) {
				mergeFields(g.HostID, g.Token, g.RelayURL, g.TLSFingerprint, g.IrohRelayURL, g.IrohDirectAddrs, g.Endpoints, g.Card)
			}
		}
	}

	// 2. Check in-memory iCloud Mesh registry (same-Apple-Account peers).
	a.subsystems.cloudMesh.mu.Lock()
	regCopy := slices.Clone(a.subsystems.cloudMesh.registry)
	a.subsystems.cloudMesh.mu.Unlock()
	for _, entry := range regCopy {
		if matchesIdentity("icloud:"+entry.HostID, entry.HostID, entry.TLSFingerprint) {
			cardCopy := entry.Card
			var cardPtr *kongproto.NodeCard
			if cardCopy.HostID != "" || len(cardCopy.AllEndpoints()) > 0 {
				cardPtr = &cardCopy
			}
			mergeFields(entry.HostID, entry.Token, entry.RelayURL, entry.TLSFingerprint, entry.IrohRelayURL, entry.IrohDirectAddrs, entry.Endpoints, cardPtr)
		}
	}

	// 3. Fall back to the gateway host list cache (preserves desktop tokens).
	for _, h := range hostsCopy {
		if matchesIdentity(h.ID, h.HostID, h.TLSFingerprint) {
			mergeFields(h.HostID, h.Token, h.RelayURL, h.TLSFingerprint, h.IrohRelayURL, h.IrohDirectAddrs, h.Endpoints, h.Card)
		}
	}
	return rec
}

// persistRemoteDesktopPairedHost stores a newly paired Remote Desktop bearer
// token into BootstrapGatewayStore (on mobile) and the in-memory host cache so
// subsequent Remote Desktop sessions connect directly without re-pairing.
func (a *app) persistRemoteDesktopPairedHost(rec kongproto.HostRecord) {
	if a == nil || strings.TrimSpace(rec.Token) == "" {
		return
	}
	a.gw.mu.Lock()
	store := a.gw.bootstrapStore
	for i := range a.gw.hosts {
		h := &a.gw.hosts[i]
		if (rec.HostID != "" && strings.EqualFold(h.HostID, rec.HostID)) ||
			(rec.ID != "" && strings.EqualFold(h.ID, rec.ID)) {
			h.Token = strings.TrimSpace(rec.Token)
			if strings.TrimSpace(h.RelayURL) == "" && strings.TrimSpace(rec.RelayURL) != "" {
				h.RelayURL = strings.TrimSpace(rec.RelayURL)
			}
			if strings.TrimSpace(h.TLSFingerprint) == "" && strings.TrimSpace(rec.TLSFingerprint) != "" {
				h.TLSFingerprint = strings.TrimSpace(rec.TLSFingerprint)
			}
		}
	}
	a.gw.mu.Unlock()

	if store != nil {
		gwID := firstNonEmptyString(strings.TrimSpace(rec.ID), strings.TrimSpace(rec.HostID))
		if gwID != "" {
			_ = store.Put(gateway.BootstrapGateway{
				ID:              gwID,
				HostID:          strings.TrimSpace(rec.HostID),
				Label:           strings.TrimSpace(rec.Label),
				Endpoints:       slices.Clone(rec.Endpoints),
				TLSFingerprint:  strings.TrimSpace(rec.TLSFingerprint),
				IrohRelayURL:    strings.TrimSpace(rec.IrohRelayURL),
				IrohDirectAddrs: slices.Clone(rec.IrohDirectAddrs),
				Card:            rec.Card,
				Source:          firstNonEmptyString(strings.TrimSpace(rec.Source), "paired"),
				Token:           strings.TrimSpace(rec.Token),
				RelayURL:        strings.TrimSpace(rec.RelayURL),
			})
		}
	}
}

func (a *app) remoteDesktopLocalNetSnapshot() meshconn.LocalNetSnapshot {
	if a != nil && !a.isDesktopPlatform() {
		if svc := a.ensureAppleCloudService(); svc != nil {
			if np, ok := svc.(cloudNetSnapshotProvider); ok {
				ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
				st, err := np.CurrentNetwork(ctx)
				cancel()
				if err == nil {
					return meshconn.LocalNetSnapshot{
						HasAnyNetwork:  st.HasAnyNetwork,
						HasLAN:         st.HasLAN,
						TailscaleReady: st.TailscaleReady,
						PathSignature:  st.PathSignature,
					}
				}
			}
		}
	}
	return meshconn.DetectLocalNetSnapshot()
}

// dialRemoteDesktopControl opens an on-demand direct encrypted control channel
// to a target host for Remote Desktop screen/audio streaming (preserving direct
// Iroh QUIC datagram RTP delivery without an extra mesh hop).
func dialRemoteDesktopControl(ctx context.Context, opts remoteDesktopDialOptions) (*kongrpc.Client, error) {
	candidates := planRemoteDesktopEndpoints(opts.Record, opts.PrimaryEndpoint, opts.LocalNet, opts.AllowSSH)
	if len(candidates) == 0 {
		return nil, errRemoteDesktopNoEncryptedRoute
	}
	bearerToken := strings.TrimSpace(opts.Record.Token)
	if bearerToken == "" {
		return nil, errRemoteDesktopNeedsPairing
	}
	type dialResult struct {
		idx    int
		client *kongrpc.Client
		err    error
	}
	raceCtx, raceCancel := context.WithCancel(ctx)
	defer raceCancel()

	resCh := make(chan dialResult, len(candidates))
	var won atomic.Bool

	launchAttempt := func(i int, ep string) {
		var p2pDial func(context.Context) (meshconn.P2PDialResult, error)
		if opts.P2PDialFor != nil {
			p2pDial = opts.P2PDialFor(opts.Record, ep)
		}
		perTimeout := 12 * time.Second
		if len(candidates) > 1 && i < len(candidates)-1 && !strings.HasPrefix(ep, "p2p://") && !strings.HasPrefix(ep, "relay://") {
			perTimeout = 2500 * time.Millisecond
		}
		go func() {
			dialCtx, cancelDial := context.WithTimeout(raceCtx, perTimeout)
			client, err := kongrpc.ConnectControl(dialCtx, kongrpc.ClientOptions{
				Config:          daemonctl.Config{StateDir: opts.StateDir},
				Endpoint:        ep,
				HostLabel:       opts.Record.Label,
				TLSFingerprint:  opts.Record.TLSFingerprint,
				IrohRelayURL:    opts.Record.IrohRelayURL,
				IrohDirectAddrs: slices.Clone(opts.Record.IrohDirectAddrs),
				RelayURL:        opts.Record.RelayURL,
				SSHAgent:        opts.Record.SSHAgent,
				AskpassHandler:  opts.AskpassHandler,
				BearerToken:     bearerToken,
				P2PDial:         p2pDial,
				ClientLabel:     opts.ClientLabel,
				ClientKind:      "app",
				AutoStart:       false,
			})
			cancelDial()
			if err == nil && client != nil {
				if !won.CompareAndSwap(false, true) || raceCtx.Err() != nil {
					client.Close(context.Background())
					return
				}
			}
			select {
			case resCh <- dialResult{idx: i, client: client, err: err}:
			case <-raceCtx.Done():
				if client != nil {
					client.Close(context.Background())
				}
			}
		}()
	}

	const staggerDelay = 250 * time.Millisecond
	launched := 0
	completed := 0
	var lastErr error
	var timer *time.Timer
	stopTimer := func() {
		if timer != nil {
			timer.Stop()
			timer = nil
		}
	}
	defer stopTimer()

	for launched < len(candidates) {
		launchAttempt(launched, candidates[launched])
		launched++
		if launched >= len(candidates) {
			break
		}
		stopTimer()
		timer = time.NewTimer(staggerDelay)
		select {
		case res := <-resCh:
			completed++
			stopTimer()
			if res.err == nil && res.client != nil {
				raceCancel()
				return res.client, nil
			}
			lastErr = res.err
			if remoteDesktopLooksUnauthorized(res.err) {
				raceCancel()
				return nil, res.err
			}
		case <-timer.C:
			stopTimer()
		case <-ctx.Done():
			raceCancel()
			if lastErr != nil {
				return nil, lastErr
			}
			return nil, ctx.Err()
		}
	}

	for completed < launched {
		select {
		case res := <-resCh:
			completed++
			if res.err == nil && res.client != nil {
				raceCancel()
				return res.client, nil
			}
			lastErr = res.err
			if remoteDesktopLooksUnauthorized(res.err) {
				raceCancel()
				return nil, res.err
			}
		case <-ctx.Done():
			raceCancel()
			if lastErr != nil {
				return nil, lastErr
			}
			return nil, ctx.Err()
		}
	}
	return nil, lastErr
}
