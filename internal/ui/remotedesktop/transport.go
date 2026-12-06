package remotedesktop

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"kong/internal/client/gateway"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/meshconn"
	"kong/internal/transport/sshaskpass"
	"kong/internal/ui/kit"
)

var (
	errRemoteDesktopNoEncryptedRoute     = errors.New("remotehost: no encrypted route available")
	errRemoteDesktopPinnedRouteUnavailable = errors.New("remotehost: pinned route channel unavailable")
	errRemoteDesktopNeedsPairing         = errors.New("remotehost: bearer token required")
)

type remoteDesktopDialOptions struct {
	Record          kongproto.HostRecord
	PrimaryEndpoint string
	StateDir        string
	AllowSSH        bool
	LocalNet        meshconn.LocalNetSnapshot
	ClientLabel     string
	PairingDevice   *kongproto.PairingDeviceProof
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

	in := meshconn.HostDialInput{
		Card:         kongproto.NodeCardFromHostRecord(rec),
		RawEndpoints: slices.Clone(rec.Endpoints),
		RelaySecret:  strings.TrimSpace(rec.RelayURL),
		AllowSSH:     allowSSH,
		RoutePolicy:  rec.RoutePolicy,
		P2PPolicy:    rec.P2PPolicy,
	}
	plan := meshconn.BuildHostDialPlan(in, snap, "")
	fixed := kongproto.NormalizeHostRoutePolicy(rec.RoutePolicy).FixedChannel()
	if fixed != "" {
		allowed := make(map[string]bool)
		for _, cand := range plan.Candidates {
			for _, ep := range cand.Endpoints {
				if clean := strings.TrimSpace(ep); clean != "" {
					allowed[clean] = true
				}
			}
		}
		if cleanPrimary := strings.TrimSpace(primaryEndpoint); cleanPrimary != "" && allowed[cleanPrimary] {
			add(cleanPrimary)
		}
		for _, cand := range plan.Candidates {
			for _, ep := range cand.Endpoints {
				add(ep)
			}
		}
		return out
	}

	add(primaryEndpoint)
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

func normalizeRemoteDesktopRouteChannel(raw string) string {
	switch ch := strings.ToLower(strings.TrimSpace(raw)); ch {
	case "tsnet", "tailnet", "tailnet-serve":
		return kongproto.HostRouteChannelTailscale
	default:
		return ch
	}
}

func remoteDesktopEndpointChannel(rec kongproto.HostRecord, ep string) string {
	clean := strings.TrimSpace(ep)
	if clean == "" {
		return ""
	}
	card := kongproto.NodeCardFromHostRecord(rec)
	for _, lanEP := range card.Channels.LAN.Endpoints {
		if strings.EqualFold(strings.TrimSpace(lanEP), clean) {
			return kongproto.HostRouteChannelLAN
		}
	}
	for _, tsEP := range card.Channels.Tailscale.Endpoints {
		if strings.EqualFold(strings.TrimSpace(tsEP), clean) {
			return kongproto.HostRouteChannelTailscale
		}
	}
	if epID := strings.ToLower(strings.TrimSpace(card.Channels.P2P.EndpointID)); epID != "" {
		if strings.EqualFold("p2p://"+epID, clean) {
			return kongproto.HostRouteChannelP2P
		}
	}
	if relayEP := strings.TrimSpace(card.Channels.Relay.Endpoint); relayEP != "" {
		if strings.EqualFold(relayEP, clean) {
			return kongproto.HostRouteChannelRelay
		}
	}
	return normalizeRemoteDesktopRouteChannel(kongproto.TransportForEndpoint(clean))
}

func remoteDesktopClientChannel(rec kongproto.HostRecord, cli *kongrpc.Client) string {
	if cli == nil {
		return ""
	}
	rt := normalizeRemoteDesktopRouteChannel(cli.ResolvedTransport())
	if rt == kongproto.HostRouteChannelP2P || rt == kongproto.HostRouteChannelRelay {
		return rt
	}
	return remoteDesktopEndpointChannel(rec, cli.Endpoint())
}

func remoteDesktopClientSatisfiesRoutePolicy(rec kongproto.HostRecord, cli *kongrpc.Client) bool {
	fixed := kongproto.NormalizeHostRoutePolicy(rec.RoutePolicy).FixedChannel()
	if fixed == "" {
		return true
	}
	return remoteDesktopClientChannel(rec, cli) == fixed
}

// desktopEndpointsFor orders encrypted direct media routes for rec using the
// shared HostConnector Pre-Dial Filter, preferring the active route when known.
func (r *Controller) desktopEndpointsFor(rec kongproto.HostRecord) []string {
	primary := ""
	if conn, ok := r.host.HostConnSnapshot(rec.ID); ok {
		primary = conn.ActiveEndpoint
	}
	return planRemoteDesktopEndpoints(rec, primary, r.host.LocalNetSnapshot(), r.host.IsDesktopPlatform())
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
	var matchedID, matchedHostID, matchedLabel, matchedTLSFP, matchedIrohRelay, matchedRelayURL, matchedToken, matchedSource string
	var matchedEndpoints, matchedDirectAddrs []string
	var matchedCard *kongproto.NodeCard
	var matchedMode kongproto.RemoteDesktopMode
	var matchedAppleAddr, matchedAppleUser string
	var matchedRoutePolicy kongproto.HostRoutePolicy
	var matchedP2PPolicy kongproto.HostP2PPolicy
	found := false
	setMatched := func(g gateway.BootstrapGateway) {
		matchedID, matchedHostID, matchedLabel = g.ID, g.HostID, g.Label
		matchedTLSFP, matchedIrohRelay, matchedRelayURL, matchedToken, matchedSource = g.TLSFingerprint, g.IrohRelayURL, g.RelayURL, g.Token, g.Source
		matchedEndpoints, matchedDirectAddrs, matchedCard = g.Endpoints, g.IrohDirectAddrs, g.Card
		matchedMode, matchedAppleAddr, matchedAppleUser = g.RemoteDesktopMode, g.AppleShareAddr, g.AppleShareUser
		matchedRoutePolicy, matchedP2PPolicy = g.RoutePolicy, g.P2PPolicy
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
		if liveEps := cp.AllEndpoints(); len(liveEps) > 0 {
			eps = liveEps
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
		TLSFingerprint:    kit.FirstNonEmptyString(matchedTLSFP, snap.ServerTLSFP),
		IrohRelayURL:      kit.FirstNonEmptyString(matchedIrohRelay, snap.ServerIrohURL),
		IrohDirectAddrs:   slices.Clone(matchedDirectAddrs),
		RelayURL:          matchedRelayURL,
		Token:             matchedToken,
		Source:            matchedSource,
		Card:              card,
		RemoteDesktopMode: matchedMode,
		AppleShareAddr:    matchedAppleAddr,
		AppleShareUser:    matchedAppleUser,
		RoutePolicy:       matchedRoutePolicy,
		P2PPolicy:         matchedP2PPolicy,
	}), true
}

// enrichRemoteDesktopHostRecord fills redacted direct-dial credentials (Token,
// RelayURL, TLSFingerprint, Iroh hints, Endpoints, Card) from the client's local
// BootstrapGatewayStore, synced iCloud registry, and gateway host cache.
//
// In single-gateway mode, hosts.list / server.bootstrap redact peer tokens for
// remote callers (such as iOS) and hosts_changed broadcasts redact tokens for
// all callers, while Remote Desktop dials the target host directly for RTP media.
func (r *Controller) enrichRemoteDesktopHostRecord(rec kongproto.HostRecord) kongproto.HostRecord {
	if r == nil {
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

	mergePrefs := func(mode kongproto.RemoteDesktopMode, addr, user string, route kongproto.HostRoutePolicy, p2p kongproto.HostP2PPolicy) {
		if rec.RemoteDesktopMode == "" && mode != "" {
			rec.RemoteDesktopMode = mode
		}
		if strings.TrimSpace(string(rec.RoutePolicy.Mode)) == "" && strings.TrimSpace(string(route.Mode)) != "" {
			rec.RoutePolicy = route
		}
		if strings.TrimSpace(string(rec.P2PPolicy.Mode)) == "" && strings.TrimSpace(string(p2p.Mode)) != "" {
			rec.P2PPolicy = p2p
		}
		if strings.TrimSpace(rec.AppleShareAddr) == "" && addr != "" {
			rec.AppleShareAddr = addr
		}
		if strings.TrimSpace(rec.AppleShareUser) == "" && user != "" {
			rec.AppleShareUser = user
		}
	}

	snap := r.host.HostEnrichmentSnapshot()

	// 1. Check BootstrapGatewayStore (Keychain-backed tokens on mobile). Prefer
	// entries carrying a bearer token when multiple records match the same host.
	if snap.Store != nil {
		entries := snap.Store.List()
		for _, g := range entries {
			if matchesIdentity(g.ID, g.HostID, g.TLSFingerprint) {
				mergePrefs(g.RemoteDesktopMode, g.AppleShareAddr, g.AppleShareUser, g.RoutePolicy, g.P2PPolicy)
			}
		}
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
	for _, entry := range snap.CloudRegistry {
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
	for _, h := range snap.GatewayHosts {
		if matchesIdentity(h.ID, h.HostID, h.TLSFingerprint) {
			mergePrefs(h.RemoteDesktopMode, h.AppleShareAddr, h.AppleShareUser, h.RoutePolicy, h.P2PPolicy)
			mergeFields(h.HostID, h.Token, h.RelayURL, h.TLSFingerprint, h.IrohRelayURL, h.IrohDirectAddrs, h.Endpoints, h.Card)
		}
	}
	return rec
}

// persistRemoteDesktopPairedHost stores a newly paired Remote Desktop bearer
// token through Host so subsequent Remote Desktop sessions connect without re-pairing.
func (r *Controller) persistRemoteDesktopPairedHost(rec kongproto.HostRecord) {
	if r == nil || strings.TrimSpace(rec.Token) == "" {
		return
	}
	r.host.PersistPairedHost(rec)
}

// dialRemoteDesktopControl opens an on-demand direct encrypted control channel
// to a target host for Remote Desktop screen/audio streaming (preserving direct
// Iroh QUIC datagram RTP delivery without an extra mesh hop).
func dialRemoteDesktopControl(ctx context.Context, opts remoteDesktopDialOptions) (*kongrpc.Client, error) {
	candidates := planRemoteDesktopEndpoints(opts.Record, opts.PrimaryEndpoint, opts.LocalNet, opts.AllowSSH)
	if len(candidates) == 0 {
		if fixed := kongproto.NormalizeHostRoutePolicy(opts.Record.RoutePolicy).FixedChannel(); fixed != "" {
			return nil, fmt.Errorf("%w: %s", errRemoteDesktopPinnedRouteUnavailable, fixed)
		}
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
				PairingDevice:   opts.PairingDevice,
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
