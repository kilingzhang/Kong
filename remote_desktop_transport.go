package main

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"kong/internal/kongd"
	"kong/internal/kongd/sshaskpass"
)

var (
	errRemoteDesktopNoEncryptedRoute = errors.New("remotehost: no encrypted route available")
	errRemoteDesktopNeedsPairing     = errors.New("remotehost: bearer token required")
)

type remoteDesktopDialOptions struct {
	Record          kongd.HostRecord
	PrimaryEndpoint string
	StateDir        string
	AllowSSH        bool
	LocalNet        kongd.LocalNetSnapshot
	ClientLabel     string
	AskpassHandler  sshaskpass.PromptHandler
	P2PDialFor      func(rec kongd.HostRecord, ep string) func(context.Context) (kongd.P2PDialResult, error)
}

// planRemoteDesktopEndpoints builds the ordered list of encrypted routes for an
// on-demand direct Remote Desktop media connection using kongd's shared
// BuildHostDialPlan Pre-Dial Filter (skipping unavailable LAN/Tailscale routes
// and disabling SSH on mobile), while preferring an already-active encrypted
// control endpoint when provided.
func planRemoteDesktopEndpoints(rec kongd.HostRecord, primaryEndpoint string, snap kongd.LocalNetSnapshot, allowSSH bool) []string {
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
		if !kongd.EndpointCarriesEncryption(clean) {
			return
		}
		seen[clean] = true
		out = append(out, clean)
	}

	add(primaryEndpoint)

	in := kongd.HostDialInput{
		Card:         kongd.NodeCardFromHostRecord(rec),
		RawEndpoints: slices.Clone(rec.Endpoints),
		RelaySecret:  strings.TrimSpace(rec.RelayURL),
		AllowSSH:     allowSSH,
	}
	plan := kongd.BuildHostDialPlan(in, snap, "")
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
func (a *app) desktopEndpointsFor(rec kongd.HostRecord) []string {
	primary := ""
	if conn, ok := a.remoteConnSnapshot(rec.ID); ok {
		primary = conn.activeEndpoint
	}
	return planRemoteDesktopEndpoints(rec, primary, a.remoteDesktopLocalNetSnapshot(), a.isDesktopPlatform())
}

func (a *app) desktopEndpointFor(rec kongd.HostRecord) string {
	eps := a.desktopEndpointsFor(rec)
	if len(eps) == 0 {
		return ""
	}
	return eps[0]
}

// mobileIngressRemoteDesktopHost constructs the dialable HostRecord for the
// mobile client's active remote ingress gateway from BootstrapGatewayStore.
// On desktop, the ingress gateway is the local machine itself and returns false.
func (a *app) mobileIngressRemoteDesktopHost() (kongd.HostRecord, bool) {
	if a == nil || a.isDesktopPlatform() {
		return kongd.HostRecord{}, false
	}
	a.gw.mu.RLock()
	store := a.gw.bootstrapStore
	activeID := strings.TrimSpace(a.gw.activeGatewayID)
	activeLabel := strings.TrimSpace(a.gw.activeGatewayLabel)
	a.gw.mu.RUnlock()
	if store == nil {
		return kongd.HostRecord{}, false
	}
	hostID := strings.TrimSpace(a.server.status.HostID)
	selectedID := strings.TrimSpace(store.SelectedGatewayID())
	var matched *BootstrapGateway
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
		return kongd.HostRecord{}, false
	}
	eps := slices.Clone(matched.Endpoints)
	var card *kongd.NodeCard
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
	return kongd.HostRecord{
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
	}, true
}

func (a *app) remoteDesktopLocalNetSnapshot() kongd.LocalNetSnapshot {
	if a != nil && !a.isDesktopPlatform() {
		if svc := a.ensureAppleCloudService(); svc != nil {
			if np, ok := svc.(cloudNetSnapshotProvider); ok {
				ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
				st, err := np.CurrentNetwork(ctx)
				cancel()
				if err == nil {
					return kongd.LocalNetSnapshot{
						HasAnyNetwork:  st.HasAnyNetwork,
						HasLAN:         st.HasLAN,
						TailscaleReady: st.TailscaleReady,
						PathSignature:  st.PathSignature,
					}
				}
			}
		}
	}
	return kongd.DetectLocalNetSnapshot()
}

// dialRemoteDesktopControl opens an on-demand direct encrypted control channel
// to a target host for Remote Desktop screen/audio streaming (preserving direct
// Iroh QUIC datagram RTP delivery without an extra mesh hop).
func dialRemoteDesktopControl(ctx context.Context, opts remoteDesktopDialOptions) (*kongd.Client, error) {
	candidates := planRemoteDesktopEndpoints(opts.Record, opts.PrimaryEndpoint, opts.LocalNet, opts.AllowSSH)
	if len(candidates) == 0 {
		return nil, errRemoteDesktopNoEncryptedRoute
	}
	bearerToken := strings.TrimSpace(opts.Record.Token)
	if bearerToken == "" {
		return nil, errRemoteDesktopNeedsPairing
	}
	var lastErr error
	for i, ep := range candidates {
		var p2pDial func(context.Context) (kongd.P2PDialResult, error)
		if opts.P2PDialFor != nil {
			p2pDial = opts.P2PDialFor(opts.Record, ep)
		}
		perTimeout := 12 * time.Second
		if len(candidates) > 1 && i < len(candidates)-1 && !strings.HasPrefix(ep, "p2p://") && !strings.HasPrefix(ep, "relay://") {
			// Fail fast past unreachable LAN / Tailscale candidates when fallback
			// routes exist instead of stalling startup for 12s per dead address.
			perTimeout = 2500 * time.Millisecond
		}
		dialCtx, cancelDial := context.WithTimeout(ctx, perTimeout)
		client, err := kongd.ConnectControl(dialCtx, kongd.ClientOptions{
			Config:          kongd.Config{StateDir: opts.StateDir},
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
		if err == nil {
			return client, nil
		}
		lastErr = err
		if remoteDesktopLooksUnauthorized(err) {
			break
		}
	}
	return nil, lastErr
}
