package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"kong/internal/agentproto"
	"kong/internal/pathfmt"
	"reflect"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/netproxy"
	"kong/locales"
)

// MeshNodeState is the single unified client-side view of one Kong Server node
// in the mesh (including its PeerHub summary, NodeConfig, and UI runtime state).
type MeshNodeState struct {
	Summary    kongrpc.MeshNodeSummary
	NodeConfig *kongproto.NodeConfig
	InMesh     bool
	ServerConnState
}

// Runtime owns the client's single active ingress GatewayClient and its
// unified mesh node table (`nodes[nodeID]`), replacing dual local/remote splits.
type Runtime struct {
	Mu                 sync.RWMutex
	Client             Client
	ActiveGatewayID    string
	ActiveGatewayLabel string
	ActiveGatewayRoute string
	ActiveGatewayRTTMs int64
	IngressPresence    HostPresenceView
	SwitchMenuOpen     bool
	Switching          bool
	SwitchErr          string
	ProfileSync        *ProfileSync
	// NeedLegacyDevicePreferences asks the ingress server once for the raw
	// pre-migration MeshProfile so this installation can adopt its own copy of
	// the settings that moved to client-preferences.json.
	NeedLegacyDevicePreferences bool
	NodeConfigs                 map[string]kongproto.NodeConfig
	Nodes                       map[string]*MeshNodeState
	Hosts                       []kongproto.HostRecord
	HostsHash                   string
	HostsDiags                  []string
	HostsSyncState              uint8 // 0=idle, 1=in-flight, 2=in-flight+pending
	LocalAgentIndex             agentproto.IndexSnapshot
	ArchivedLoaded              map[string]bool
	ArchivedLoading             map[string]bool
	PairedClients               []kongproto.PairedClientSummary
	PairedFetchSeq              uint64
	BootstrapStore              *BootstrapGatewayStore
	MobileConnector             any
	ConnectorGatewayID          string
	// MobileLostRetryGen invalidates pending sparse re-probes once the mobile
	// gateway reconnects or the connector is replaced.
	MobileLostRetryGen uint64
	Cache              ClientCacheRuntime
	stateRev           atomic.Uint64
}

func (g *Manager) StateRev() uint64 {
	if g == nil || g.rt == nil {
		return 0
	}
	return g.rt.stateRev.Load()
}

func (g *Manager) BumpStateRev() uint64 {
	if g == nil || g.rt == nil {
		return 0
	}
	return g.rt.stateRev.Add(1)
}

// IngressConnEpoch returns a monotonic counter bumped whenever the active
// ingress control connection is established or replaced (resetting server-side
// session subscriptions on the new socket).
func (g *Manager) IngressConnEpoch() uint64 {
	if g == nil || g.srv == nil {
		return 0
	}
	return g.srv.ConnLife.ConnEpoch.Load()
}

func (g *Manager) BumpIngressConnEpoch() uint64 {
	if g == nil || g.srv == nil {
		return 0
	}
	return g.srv.ConnLife.ConnEpoch.Add(1)
}

func NewRuntime() Runtime {
	return Runtime{
		NodeConfigs: make(map[string]kongproto.NodeConfig),
		Nodes:       make(map[string]*MeshNodeState),
	}
}

func (g *Manager) EnsureGatewayNodeLocked(id string) *MeshNodeState {
	if g.rt.Nodes == nil {
		g.rt.Nodes = make(map[string]*MeshNodeState)
	}
	st := g.rt.Nodes[id]
	if st == nil {
		st = &MeshNodeState{ServerConnState: ServerConnState{Gen: 1}}
		g.rt.Nodes[id] = st
	}
	return st
}

// gateway returns the single active GatewayClient (explicitly attached gw, or the
// active local server *kongd.Client wrapped as a GatewayClient).
func (g *Manager) Gateway() Client {
	if g == nil {
		return nil
	}
	g.rt.Mu.RLock()
	cli := g.rt.Client
	g.rt.Mu.RUnlock()
	if cli != nil {
		return cli
	}
	if g.srv.Client != nil {
		return WrapKongdClient(g.srv.Client)
	}
	return nil
}

// activeKongdClient returns the underlying *kongd.Client of the single active
// ingress gateway for NodeWebBridge / terminal data stream dialing.
func (g *Manager) ActiveKongdClient() *kongrpc.Client {
	if gw := g.Gateway(); gw != nil {
		return gw.RawClient()
	}
	return nil
}

// setActiveGateway attaches the single active ingress GatewayClient.
func (g *Manager) SetActiveGateway(gw Client, gatewayID, label, route string, rttMs int64) {
	if g == nil {
		return
	}
	nextID := strings.TrimSpace(gatewayID)
	switched := false
	g.rt.Mu.Lock()
	if nextID != "" && g.rt.ActiveGatewayID != "" && nextID != g.rt.ActiveGatewayID {
		switched = true
		clear(g.rt.NodeConfigs)
	}
	g.rt.Client = gw
	g.rt.ActiveGatewayID = nextID
	g.rt.ActiveGatewayLabel = strings.TrimSpace(label)
	g.rt.ActiveGatewayRoute = strings.TrimSpace(route)
	g.rt.ActiveGatewayRTTMs = rttMs
	g.rt.Mu.Unlock()
	if gw != nil {
		g.BumpIngressConnEpoch()
	}
	g.BumpStateRev()
	if switched {
		g.profileSync().ResetOnGatewaySwitch()
	}
}

// updateActiveGatewayRTT updates the live RTT display when the active gateway
// matches gatewayID and reports a non-negative measurement.
func (g *Manager) UpdateActiveGatewayRTT(gatewayID string, rttMs int64) {
	if g == nil || rttMs < 0 {
		return
	}
	gid := strings.TrimSpace(gatewayID)
	g.rt.Mu.Lock()
	changed := (gid == "" || strings.EqualFold(g.rt.ActiveGatewayID, gid)) && g.rt.ActiveGatewayRTTMs != rttMs
	if changed {
		g.rt.ActiveGatewayRTTMs = rttMs
	}
	g.rt.Mu.Unlock()
	if changed {
		g.BumpStateRev()
		g.host.PostHubUIUpdate(g.host.InvalidateAllWindows)
	}
}

// targetNodeID maps a UI entity/server ID to the wire node_id expected by
// GatewayClient.CallNode ("" targets the active ingress gateway directly).
func (g *Manager) TargetNodeID(serverID string) string {
	sid := strings.TrimSpace(serverID)
	if sid == "" || strings.EqualFold(sid, LocalServerID) || strings.EqualFold(sid, "self") {
		return ""
	}
	if gw := g.Gateway(); gw != nil {
		if hid := gw.HostID(); hid != "" && strings.EqualFold(hid, sid) {
			return ""
		}
	}
	return sid
}

// callNode executes a typed RPC on target nodeID through the active gateway.
func (g *Manager) CallNode(ctx context.Context, nodeID, method string, params any, out any) (uint64, error) {
	return g.CallServerNode(ctx, nodeID, method, params, out)
}

// callNodeRaw executes a raw JSON RPC on target nodeID through the single active gateway.
func (g *Manager) CallNodeRaw(ctx context.Context, nodeID, method string, params any) (json.RawMessage, uint64, error) {
	gw := g.Gateway()
	if gw == nil {
		return nil, 0, errors.New("gateway is not connected")
	}
	return gw.CallNodeRaw(ctx, g.TargetNodeID(nodeID), method, params)
}

// callServerNode executes a typed RPC on target serverID strictly via GatewayClient.
func (g *Manager) CallServerNode(ctx context.Context, serverID, method string, params, out any) (uint64, error) {
	if gw := g.Gateway(); gw != nil {
		return gw.CallNode(ctx, g.TargetNodeID(serverID), method, params, out)
	}
	if cli := g.ServerClientFor(serverID); cli != nil {
		return cli.Call(ctx, method, params, out)
	}
	return 0, HostNotConnectedError{ServerID: pathfmt.NormalizeServerID(serverID)}
}

// hasControlBackendFor reports whether a control backend (GatewayClient) is connected for serverID.
func (g *Manager) HasControlBackendFor(serverID string) bool {
	sid := pathfmt.NormalizeServerID(serverID)
	gw := g.Gateway()
	if gw != nil && gw.Connected() {
		if sid == LocalServerID || (gw.HostID() != "" && strings.EqualFold(sid, gw.HostID())) {
			return true
		}
		g.rt.Mu.RLock()
		st, hasNode := g.rt.Nodes[sid]
		g.rt.Mu.RUnlock()
		if hasNode {
			return st != nil && (st.Connected || (st.InMesh && st.Summary.Online))
		}
		return false
	}
	return g.ServerClientFor(serverID) != nil
}

// eventServerID maps a wire event's NodeID to the local client serverID key
// (LocalServerID for ingress-node events, or the peer's node ID for remote events).
func (g *Manager) EventServerID(nodeID string) string {
	n := strings.TrimSpace(nodeID)
	if n == "" || strings.EqualFold(n, LocalServerID) || strings.EqualFold(n, "self") {
		return LocalServerID
	}
	if gw := g.Gateway(); gw != nil {
		if hid := gw.HostID(); hid != "" && strings.EqualFold(hid, n) {
			return LocalServerID
		}
	}
	if hid := strings.TrimSpace(g.srv.Status.HostID); hid != "" && strings.EqualFold(hid, n) {
		return LocalServerID
	}
	return n
}

// applyConnectedGateway attaches a connected single-gateway client (local desktop
// unix socket or remote/mobile paired gateway) and hydrates its full mesh state.
func (g *Manager) ApplyConnectedGateway(gw Client, boot kongrpc.BootstrapOutput, gatewayID, label, route string, rttMs int64) {
	if g == nil || gw == nil {
		return
	}
	prevGW := g.Gateway()
	sameEpoch := SameKongdProcessEpoch(g.srv.Status, boot.ServerStatus)
	g.srv.Client = gw.RawClient()
	g.SetActiveGateway(gw, gatewayID, label, route, rttMs)
	if prevGW != nil && prevGW != gw {
		go func(old Client) {
			_ = old.Close(context.Background())
		}(prevGW)
	}
	g.srv.Connecting = false
	g.srv.Connected = true
	g.srv.ConnLife.Lost = false
	g.srv.ClientID = boot.ClientID
	g.ApplyBootstrapSnapshot(boot)
	g.AcceptServerStatus(boot.ServerStatus)
	g.srv.LastErr = ""
	g.srv.Plugins = boot.Plugins
	g.host.ApplyExtensionsSnapshot(boot.Extensions, boot.ExtCatalog)
	g.ApplyServerState(boot.State)
	g.host.OnAgentServerConnected(g.ResolveBootstrapAgentIndex(boot), sameEpoch)
	g.host.OnTerminalsServerConnected(boot.Terminals)
	if len(boot.Hosts) > 0 {
		g.ApplyHostsListOutput(kongproto.HostsListOutput{Hosts: boot.Hosts})
	} else if len(boot.MeshNodes) == 0 {
		g.SyncRemoteHostsFromLocalServer()
	}
	g.RefreshIngressPairedClientsAsync()
	g.FlushServerEdits()
	g.profileSync().FlushPending()
	g.host.OnGatewayConnectedFlush()
	if !g.host.IsDesktopPlatform() {
		if !sameEpoch {
			g.host.ResetLiveActivitySyncState()
		}
		g.host.SyncLiveActivityTokensToAllServers()
	}
	g.host.InvalidateAllWindows()
	g.host.SyncTrayMenu()
}

// applyFastResumedGateway reconciles client state after an in-place
// reconnect_token resume. Although the clientID and kongd.Client are reused,
// kongd replaces the underlying controlConn and drops all prior session and
// peerHub subscriptions on the old connection, so agent sessions and terminals
// must be re-attached on the resumed socket.
func (g *Manager) ApplyFastResumedGateway(cli *kongrpc.Client, boot kongrpc.BootstrapOutput) {
	if g == nil {
		return
	}
	sameEpoch := SameKongdProcessEpoch(g.srv.Status, boot.ServerStatus)
	g.BumpIngressConnEpoch()
	g.srv.Connected = true
	g.srv.ConnLife.Lost = false
	if cli != nil {
		_, _, g.srv.ConnLife.Resumed, _ = cli.Info()
	}
	g.srv.ClientID = boot.ClientID
	g.ApplyBootstrapSnapshot(boot)
	g.AcceptServerStatus(boot.ServerStatus)
	g.srv.LastErr = ""
	g.srv.Plugins = boot.Plugins
	g.host.ApplyExtensionsSnapshot(boot.Extensions, boot.ExtCatalog)
	g.ApplyServerState(boot.State)
	g.host.ReconcileAgentServerConnected(g.ResolveBootstrapAgentIndex(boot), sameEpoch, !sameEpoch)
	g.host.OnTerminalsServerConnected(boot.Terminals)
	if len(boot.Hosts) > 0 {
		g.ApplyHostsListOutput(kongproto.HostsListOutput{Hosts: boot.Hosts})
	} else if len(boot.MeshNodes) == 0 {
		g.SyncRemoteHostsFromLocalServer()
	}
	if !g.host.IsDesktopPlatform() {
		if !sameEpoch {
			g.host.ResetLiveActivitySyncState()
		}
		g.host.SyncLiveActivityTokensToAllServers()
	}
	g.RefreshIngressPairedClientsAsync()
	g.FlushServerEdits()
	g.profileSync().FlushPending()
	g.host.OnGatewayConnectedFlush()
	g.host.SyncKeepAlive()
	g.host.InvalidateAllWindows()
}

func (g *Manager) RefreshIngressPairedClientsAsync() {
	if g == nil || !g.HasControlBackendFor(LocalServerID) {
		return
	}
	gen := g.srv.Gen
	g.rt.Mu.Lock()
	g.rt.PairedFetchSeq++
	seq := g.rt.PairedFetchSeq
	g.rt.Mu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		var out struct {
			Clients []kongproto.PairedClientSummary `json:"clients"`
		}
		if _, err := g.CallServerNode(ctx, LocalServerID, "management.pairing.list", nil, &out); err != nil {
			return
		}
		g.RunHubUIUpdate(func() {
			if g.srv.Gen != gen {
				return
			}
			g.rt.Mu.Lock()
			changed := g.rt.PairedFetchSeq == seq && !reflect.DeepEqual(g.rt.PairedClients, out.Clients)
			if changed {
				g.rt.PairedClients = out.Clients
			}
			g.rt.Mu.Unlock()
			if changed {
				g.host.InvalidateAllWindows()
			}
		})
	}()
}

func (g *Manager) BootstrapStore() *BootstrapGatewayStore {
	if g == nil {
		return nil
	}
	g.rt.Mu.RLock()
	defer g.rt.Mu.RUnlock()
	return g.rt.BootstrapStore
}

// ActiveIngressHostID returns the canonical host or gateway ID for the active ingress server.
func (g *Manager) ActiveIngressHostID() string {
	if g == nil {
		return ""
	}
	if gw := g.Gateway(); gw != nil {
		if hid := strings.TrimSpace(gw.HostID()); hid != "" {
			return hid
		}
	}
	if hid := strings.TrimSpace(g.srv.Status.HostID); hid != "" {
		return hid
	}
	g.rt.Mu.RLock()
	activeID := strings.TrimSpace(g.rt.ActiveGatewayID)
	store := g.rt.BootstrapStore
	g.rt.Mu.RUnlock()
	if store != nil {
		sel := pathfmt.FirstNonEmptyString(activeID, strings.TrimSpace(store.SelectedGatewayID()))
		if sel != "" {
			for _, rec := range store.List() {
				if strings.EqualFold(strings.TrimSpace(rec.ID), sel) ||
					(rec.HostID != "" && strings.EqualFold(strings.TrimSpace(rec.HostID), sel)) {
					return pathfmt.FirstNonEmptyString(strings.TrimSpace(rec.HostID), strings.TrimSpace(rec.ID))
				}
			}
		}
	}
	return activeID
}

// MatchesIngressHostID reports whether a persisted gateway host ID belongs to the current ingress server.
func (g *Manager) MatchesIngressHostID(saved string) bool {
	saved = strings.TrimSpace(saved)
	if saved == "" {
		// Entries queued before a host ID was known stay usable; the outbox
		// cannot attribute them to a different host.
		return true
	}
	if g == nil {
		return false
	}
	active := g.ActiveIngressHostID()
	if active == "" {
		// Cold start before any gateway is connected: keep persisted entries
		// instead of hiding them until the first connection resolves a host.
		return true
	}
	if strings.EqualFold(saved, active) || strings.EqualFold(saved, strings.TrimSpace(g.srv.Status.HostID)) {
		return true
	}
	if gw := g.Gateway(); gw != nil {
		if hid := strings.TrimSpace(gw.HostID()); hid != "" && strings.EqualFold(saved, hid) {
			return true
		}
	}
	g.rt.Mu.RLock()
	activeID := strings.TrimSpace(g.rt.ActiveGatewayID)
	store := g.rt.BootstrapStore
	g.rt.Mu.RUnlock()
	if activeID != "" && strings.EqualFold(saved, activeID) {
		return true
	}
	if store != nil {
		sel := pathfmt.FirstNonEmptyString(activeID, strings.TrimSpace(store.SelectedGatewayID()))
		if sel != "" {
			for _, rec := range store.List() {
				if strings.EqualFold(strings.TrimSpace(rec.ID), sel) ||
					(rec.HostID != "" && strings.EqualFold(strings.TrimSpace(rec.HostID), sel)) {
					if strings.EqualFold(saved, strings.TrimSpace(rec.ID)) ||
						(rec.HostID != "" && strings.EqualFold(saved, strings.TrimSpace(rec.HostID))) {
						return true
					}
				}
			}
		}
	}
	return false
}

// activeGatewaySummary returns the active ingress gateway metadata for Settings UI display.
func (g *Manager) ActiveGatewaySummary() (id, label, route string, rttMs int64, connected bool) {
	if g == nil {
		return "", "", "", 0, false
	}
	g.rt.Mu.RLock()
	id = g.rt.ActiveGatewayID
	label = g.rt.ActiveGatewayLabel
	route = g.rt.ActiveGatewayRoute
	rttMs = g.rt.ActiveGatewayRTTMs
	cli := g.rt.Client
	g.rt.Mu.RUnlock()
	if cli != nil {
		connected = cli.Connected()
		if !g.host.IsDesktopPlatform() && !g.srv.Connected {
			connected = false
		}
	} else {
		connected = g.srv.Connected
	}
	if !g.host.IsDesktopPlatform() {
		if id == "" {
			if gw, ok := g.selectedBootstrapGateway(); ok {
				id = gw.ID
			}
		}
		label = g.IngressGatewayDisplayLabel()
	} else {
		label = pathfmt.DisplayHostLabel(label)
		if label == "" || IsGenericClientLabel(label) {
			label = g.LocalDeviceName()
		}
	}
	if route == "" && g.srv.Connected {
		route = "local"
	}
	return id, label, route, rttMs, connected
}

type IngressGatewayOption struct {
	ID       string
	Label    string
	Subtitle string
	IsLocal  bool
	Active   bool
}

func (g *Manager) HasIngressGatewayTarget() bool {
	if g == nil {
		return false
	}
	if g.srv.Connected || g.srv.Connecting {
		return true
	}
	g.rt.Mu.RLock()
	hasID := g.rt.ActiveGatewayID != "" || strings.TrimSpace(g.rt.ConnectorGatewayID) != ""
	g.rt.Mu.RUnlock()
	if hasID {
		return true
	}
	_, ok := g.selectedBootstrapGateway()
	return ok
}

func (g *Manager) IngressGatewayDisplayLabel() string {
	if g == nil {
		return ""
	}
	if g.host != nil && g.host.IsDesktopPlatform() {
		if name := pathfmt.DisplayDeviceLabel(g.LocalDeviceName()); name != "" {
			return name
		}
	}
	g.rt.Mu.RLock()
	lbl := hostDisplayName(g.rt.ActiveGatewayLabel)
	g.rt.Mu.RUnlock()
	if g.srv != nil && g.srv.Connected {
		if name := hostDisplayName(g.srv.Status.HostLabel, g.srv.Status.Settings.Hostname); name != "" {
			return name
		}
	}
	if lbl != "" && !IsGenericClientLabel(lbl) {
		return lbl
	}
	if g.srv != nil {
		if name := hostDisplayName(g.srv.Status.HostLabel, g.srv.Status.Settings.Hostname); name != "" {
			return name
		}
	}
	g.rt.Mu.RLock()
	var ingress *MeshNodeState
	ingressKey := ""
	for key, st := range g.rt.Nodes {
		if st == nil || !st.Summary.IsIngress {
			continue
		}
		if meshNodeDisplayLabel(st) == "" {
			continue
		}
		if ingress == nil || meshNodeCandidateLess(key, st, ingressKey, ingress) {
			ingress = st
			ingressKey = key
		}
	}
	ingressLabel := meshNodeDisplayLabel(ingress)
	g.rt.Mu.RUnlock()
	if ingressLabel != "" {
		return ingressLabel
	}
	if gw, ok := g.selectedBootstrapGateway(); ok {
		if bl := bootstrapGatewayDisplayLabel(gw); bl != "" {
			return bl
		}
	}
	return ""
}

func (g *Manager) HasDialableEndpointsForNode(n kongrpc.MeshNodeSummary) bool {
	if len(dialableEndpoints(n.Endpoints)) > 0 {
		return true
	}
	for _, h := range g.RemoteHostsSnapshot() {
		if h.Disabled {
			continue
		}
		if (h.ID != "" && h.ID == n.ID) || (n.HostID != "" && h.HostID != "" && strings.EqualFold(h.HostID, n.HostID)) {
			if len(dialableEndpointsForHost(h)) > 0 {
				return true
			}
		}
	}
	g.rt.Mu.RLock()
	store := g.rt.BootstrapStore
	g.rt.Mu.RUnlock()
	if store != nil {
		for _, g := range store.List() {
			if (g.ID != "" && g.ID == n.ID) || (n.HostID != "" && g.HostID != "" && strings.EqualFold(g.HostID, n.HostID)) {
				if len(dialableEndpoints(g.Endpoints)) > 0 {
					return true
				}
			}
		}
	}
	return false
}

// ingressGatewayCandidates returns explicit mobile ingress server options.
// Desktop always uses its fixed local unix:// server and never switches ingress.
func (g *Manager) IngressGatewayCandidates(tx locales.Messages) []IngressGatewayOption {
	if g.host.IsDesktopPlatform() {
		return []IngressGatewayOption{{
			ID:      LocalServerID,
			Label:   g.host.LocalSettingsTargetLabel(tx),
			IsLocal: true,
			Active:  true,
		}}
	}
	activeID, _, activeRoute, _, _ := g.ActiveGatewaySummary()
	activeRouteLabel := ""
	if activeRoute != "" && activeRoute != "local" {
		activeRouteLabel = g.host.TransportBadgeText(tx, activeRoute)
	}

	nodes := g.MeshNodesSnapshot()
	if len(nodes) > 0 {
		opts := make([]IngressGatewayOption, 0, len(nodes))
		inMeshHostIDs := make(map[string]bool, len(nodes))
		for _, n := range nodes {
			if hid := strings.ToLower(strings.TrimSpace(n.HostID)); hid != "" {
				inMeshHostIDs[hid] = true
			}
			if n.IsIngress {
				opts = append(opts, IngressGatewayOption{
					ID:       pathfmt.FirstNonEmptyString(n.HostID, n.ID, activeID),
					Label:    pathfmt.FirstNonEmptyString(meshNodeSummaryDisplayLabel(n), g.IngressGatewayDisplayLabel()),
					Subtitle: activeRouteLabel,
					Active:   true,
				})
				continue
			}
			if !g.HasDialableEndpointsForNode(n) {
				continue
			}
			sub := ""
			if n.Online && n.ActiveRoute != "" {
				sub = g.host.TransportBadgeText(tx, n.ActiveRoute)
			}
			opts = append(opts, IngressGatewayOption{
				ID:       n.ID,
				Label:    pathfmt.FirstNonEmptyString(meshNodeSummaryDisplayLabel(n), g.ServerLabel(n.ID)),
				Subtitle: sub,
				Active:   false,
			})
		}

		g.rt.Mu.RLock()
		store := g.rt.BootstrapStore
		g.rt.Mu.RUnlock()
		if store != nil {
			for _, bootstrap := range store.List() {
				if bootstrap.ID == "" {
					continue
				}
				if hid := strings.ToLower(strings.TrimSpace(bootstrap.HostID)); hid != "" && inMeshHostIDs[hid] {
					continue
				}
				opts = append(opts, IngressGatewayOption{
					ID:    bootstrap.ID,
					Label: pathfmt.FirstNonEmptyString(bootstrapGatewayDisplayLabel(bootstrap), g.host.Msg().DevicesPairedUnnamed()),
				})
			}
		}
		return opts
	}

	opts := make([]IngressGatewayOption, 0, 4)
	g.rt.Mu.RLock()
	store := g.rt.BootstrapStore
	g.rt.Mu.RUnlock()
	if store != nil {
		selectedID := store.SelectedGatewayID()
		for _, bootstrap := range store.List() {
			if bootstrap.ID == "" {
				continue
			}
			isActive := (activeID != "" && (strings.EqualFold(bootstrap.ID, activeID) || (bootstrap.HostID != "" && strings.EqualFold(bootstrap.HostID, activeID)))) ||
				(activeID == "" && selectedID != "" && strings.EqualFold(bootstrap.ID, selectedID))
			sub := ""
			if isActive {
				sub = activeRouteLabel
			}
			opts = append(opts, IngressGatewayOption{
				ID:       bootstrap.ID,
				Label:    pathfmt.FirstNonEmptyString(bootstrapGatewayDisplayLabel(bootstrap), g.host.Msg().DevicesPairedUnnamed()),
				Subtitle: sub,
				Active:   isActive,
			})
		}
	}
	return opts
}

func (g *Manager) LookupBootstrapGatewayForSwitch(targetID string) (BootstrapGateway, kongproto.HostRecord, bool) {
	var hostRec kongproto.HostRecord
	hasHost := false
	for _, h := range g.RemoteHostsSnapshot() {
		if h.ID == targetID || (h.HostID != "" && strings.EqualFold(h.HostID, targetID)) {
			hostRec = h
			hasHost = true
			break
		}
	}
	var meshNode kongrpc.MeshNodeSummary
	hasMesh := false
	for _, n := range g.MeshNodesSnapshot() {
		if n.ID == targetID || (n.HostID != "" && strings.EqualFold(n.HostID, targetID)) {
			meshNode = n
			hasMesh = true
			break
		}
	}
	g.rt.Mu.RLock()
	store := g.rt.BootstrapStore
	g.rt.Mu.RUnlock()
	if store != nil {
		for _, g := range store.List() {
			if g.ID == targetID ||
				(g.HostID != "" && strings.EqualFold(g.HostID, targetID)) ||
				(hasMesh && meshNode.HostID != "" && strings.EqualFold(g.HostID, meshNode.HostID)) ||
				(hasHost && hostRec.HostID != "" && strings.EqualFold(g.HostID, hostRec.HostID)) {
				return g, hostRec, true
			}
		}
	}
	if hasHost {
		return BootstrapGateway{
			ID:             hostRec.ID,
			HostID:         hostRec.HostID,
			Label:          hostRec.Label,
			Endpoints:      dialableEndpointsForHost(hostRec),
			TLSFingerprint: hostRec.TLSFingerprint,
			IrohRelayURL:   hostRec.IrohRelayURL,
			Token:          hostRec.Token,
		}, hostRec, true
	}
	if hasMesh && len(dialableEndpoints(meshNode.Endpoints)) > 0 {
		return BootstrapGateway{
			ID:              meshNode.ID,
			HostID:          meshNode.HostID,
			Label:           meshNode.Label,
			Endpoints:       dialableEndpoints(meshNode.Endpoints),
			TLSFingerprint:  meshNode.TLSFingerprint,
			IrohRelayURL:    meshNode.IrohRelayURL,
			IrohDirectAddrs: append([]string(nil), meshNode.IrohDirectAddrs...),
		}, hostRec, true
	}
	return BootstrapGateway{}, kongproto.HostRecord{}, false
}

// switchIngressGatewayAsync pins mobile's fixed selected ingress gateway to targetID
// and connects exclusively to that host via HostConnector. Desktop ignores ingress switching.
func (g *Manager) SwitchIngressGatewayAsync(targetID string) {
	if g == nil || g.host.IsDesktopPlatform() {
		return
	}
	targetID = strings.TrimSpace(targetID)
	if targetID == "" {
		return
	}
	g.rt.Mu.Lock()
	g.rt.SwitchMenuOpen = false
	g.rt.SwitchErr = ""
	if g.rt.Switching {
		g.rt.Mu.Unlock()
		return
	}
	g.rt.Switching = true
	store := g.rt.BootstrapStore
	g.rt.Mu.Unlock()
	g.host.InvalidateAllWindows()

	gw, _, ok := g.LookupBootstrapGatewayForSwitch(targetID)
	if !ok || len(gw.Endpoints) == 0 {
		g.rt.Mu.Lock()
		g.rt.Switching = false
		g.rt.SwitchErr = "no reachable endpoint for gateway"
		g.rt.Mu.Unlock()
		g.host.InvalidateAllWindows()
		return
	}
	if store != nil {
		_ = store.Put(gw)
		_ = store.SetSelectedGatewayID(gw.ID)
	}
	g.StartOrUpdateMobileHostConnector(true)
}

type InlineTestGatewayMarker interface {
	IsInlineTestDouble() bool
}

// isInlineTestGateway reports whether the active gateway is a pure in-memory
// test double (no real *kongd.Client transport) running in a headless test.
func (g *Manager) IsInlineTestGateway() bool {
	if g == nil || g.host.IsRuntimeReady() {
		return false
	}
	gw := g.Gateway()
	if gw == nil || !gw.Connected() {
		return false
	}
	if m, ok := gw.(InlineTestGatewayMarker); ok && m.IsInlineTestDouble() {
		return true
	}
	return gw.RawClient() == nil
}

// runAgentRPC executes an RPC worker synchronously in deterministic headless
// FakeGateway tests, and asynchronously on a goroutine for real transports/runtime.
func (g *Manager) RunAgentRPC(fn func()) {
	if g.IsInlineTestGateway() {
		fn()
		return
	}
	go fn()
}

// isLocalMachineNode reports whether nodeID represents the local machine running
// this desktop client (used strictly for display labels, never for branching I/O).
func (g *Manager) IsLocalMachineNode(nodeID string) bool {
	if g == nil || !g.host.IsDesktopPlatform() {
		return false
	}
	n := strings.TrimSpace(nodeID)
	if n == "" || strings.EqualFold(n, LocalServerID) || strings.EqualFold(n, "self") {
		return true
	}
	g.rt.Mu.RLock()
	st := g.rt.Nodes[n]
	g.rt.Mu.RUnlock()
	return st != nil && st.Summary.IsIngress && g.rt.ActiveGatewayRoute == "local"
}

// meshNodesSnapshot returns a deterministic sorted snapshot of all known mesh nodes.
func (g *Manager) MeshNodesSnapshot() []kongrpc.MeshNodeSummary {
	if g == nil {
		return nil
	}
	type entry struct {
		key     string
		summary kongrpc.MeshNodeSummary
	}
	g.rt.Mu.RLock()
	entries := make([]entry, 0, len(g.rt.Nodes))
	for key, st := range g.rt.Nodes {
		if st != nil && st.InMesh {
			summary := st.Summary
			summary.Label = meshNodeDisplayLabel(st)
			entries = append(entries, entry{key: key, summary: summary})
		}
	}
	g.rt.Mu.RUnlock()
	sort.Slice(entries, func(i, j int) bool {
		a, b := entries[i], entries[j]
		if a.summary.IsIngress != b.summary.IsIngress {
			return a.summary.IsIngress
		}
		aKey := strings.ToLower(strings.TrimSpace(pathfmt.FirstNonEmptyString(a.summary.HostID, a.summary.ID, a.key)))
		bKey := strings.ToLower(strings.TrimSpace(pathfmt.FirstNonEmptyString(b.summary.HostID, b.summary.ID, b.key)))
		if aKey != bKey {
			return aKey < bKey
		}
		if a.summary.HostID != b.summary.HostID {
			return strings.ToLower(a.summary.HostID) < strings.ToLower(b.summary.HostID)
		}
		if a.summary.ID != b.summary.ID {
			return strings.ToLower(a.summary.ID) < strings.ToLower(b.summary.ID)
		}
		if a.summary.Label != b.summary.Label {
			return strings.ToLower(a.summary.Label) < strings.ToLower(b.summary.Label)
		}
		return a.key < b.key
	})
	out := make([]kongrpc.MeshNodeSummary, len(entries))
	for i, entry := range entries {
		out[i] = entry.summary
	}
	return out
}

// nodeConfigFor returns the cached NodeConfig for nodeID (or defaults if not yet fetched).
func (g *Manager) NodeConfigFor(nodeID string) (kongproto.NodeConfig, bool) {
	if g == nil {
		return kongproto.DefaultNodeConfig(kongproto.ServerSettings{}), false
	}
	key := g.TargetNodeID(nodeID)
	if key == "" {
		if gw := g.Gateway(); gw != nil {
			key = gw.HostID()
		}
		if key == "" {
			key = LocalServerID
		}
	}
	g.rt.Mu.RLock()
	nc, ok := g.rt.NodeConfigs[key]
	g.rt.Mu.RUnlock()
	if !ok {
		return kongproto.DefaultNodeConfig(kongproto.ServerSettings{}), false
	}
	return nc, true
}

func (g *Manager) StoreNodeConfig(nodeID string, nc kongproto.NodeConfig) {
	if g == nil {
		return
	}
	key := g.TargetNodeID(nodeID)
	if key == "" {
		if gw := g.Gateway(); gw != nil {
			key = gw.HostID()
		}
		if key == "" {
			if trimmed := strings.TrimSpace(nodeID); trimmed != "" && !strings.EqualFold(trimmed, LocalServerID) && !strings.EqualFold(trimmed, "self") {
				key = trimmed
			} else {
				key = LocalServerID
			}
		}
	}
	kongrpc.NormalizeNodeConfig(&nc)
	g.rt.Mu.Lock()
	if g.rt.NodeConfigs == nil {
		g.rt.NodeConfigs = make(map[string]kongproto.NodeConfig)
	}
	g.rt.NodeConfigs[key] = nc
	if st := g.rt.Nodes[key]; st != nil {
		cp := nc
		st.NodeConfig = &cp
	}
	g.rt.Mu.Unlock()
	g.BumpStateRev()
	if g.CanOpenInLocalHostShell(nodeID) {
		netproxy.ApplyConfig(nc.Proxy)
	}
}

// remoteMediaStreamURL delegates media Range streaming for any mesh node to
// Kong's unified NodeWebBridge over the single active ingress gateway.
func (g *Manager) RemoteMediaStreamURL(serverID, remotePath string) string {
	if g == nil {
		return ""
	}
	provider := func() *kongrpc.Client {
		if cli := g.ActiveKongdClient(); cli != nil {
			return cli
		}
		return g.ServerClientFor(serverID)
	}
	return g.nodeBridge.MediaStreamURL(provider, g.TargetNodeID(serverID), remotePath)
}

// handleServerOverlayUpdatedEvent applies a server-generated TurnItemOverlay
// broadcast (from kongd's translatePlugin) onto the matching session view item.
func (g *Manager) HandleServerOverlayUpdatedEvent(nodeID string, raw json.RawMessage) {
	if g == nil || len(raw) == 0 {
		return
	}
	g.host.HandleServerOverlayUpdatedRaw(pathfmt.NormalizeServerID(nodeID), raw)
}
