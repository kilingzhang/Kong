package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"kong/internal/agentproto"
	"kong/internal/pathfmt"
	"net/http"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"kong/internal/client/filestore"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/nodebridge"
	"kong/internal/transport/netproxy"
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
	// ActiveGatewayLossPermille is the loss on the link to the active
	// gateway, kept current with its route and RTT while the session lasts.
	ActiveGatewayLossPermille int64
	IngressPresence           HostPresenceView
	Switching                 bool
	SwitchErr                 string
	ProfileSync               *ProfileSync
	// NeedLegacyDevicePreferences asks the ingress server once for the raw
	// pre-migration MeshProfile so this installation can adopt its own copy of
	// the settings that moved to client-preferences.json.
	NeedLegacyDevicePreferences bool
	NodeConfigs                 map[string]kongproto.NodeConfig
	Nodes                       map[string]*MeshNodeState
	MeshSnapshotApplied         bool
	Hosts                       []kongproto.HostRecord
	HostsHash                   string
	HostsDiags                  []string
	HostsSyncState              uint8 // 0=idle, 1=in-flight, 2=in-flight+pending
	LocalAgentIndex             agentproto.IndexSnapshot
	// LocalAgentInstance is the server process LocalAgentIndex is from.
	LocalAgentInstance string
	ArchivedLoaded     map[string]bool
	ArchivedLoading    map[string]bool
	// Devices is the connected server's copy of the user's devices list.
	Devices         kongproto.DevicesListOutput
	DevicesFetchSeq uint64
	BootstrapStore  *BootstrapGatewayStore
	// MobileIngress keeps the phone's session with its selected computer.
	MobileIngress    *mobileIngress
	IngressGatewayID string
	Cache            ClientCacheRuntime
	stateRev         atomic.Uint64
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
	g.rt.ActiveGatewayLossPermille = 0
	g.rt.Mu.Unlock()
	if gw != nil {
		g.BumpIngressConnEpoch()
	}
	g.BumpStateRev()
	if switched {
		g.profileSync().ResetOnGatewaySwitch()
	}
}

// UpdateActiveGatewayLink takes the path, RTT and loss of the link to the
// active gateway when it matches gatewayID.
func (g *Manager) UpdateActiveGatewayLink(gatewayID, route string, rttMs, lossPermille int64) {
	if g == nil || rttMs < 0 {
		return
	}
	gid := strings.TrimSpace(gatewayID)
	route = strings.TrimSpace(route)
	g.rt.Mu.Lock()
	changed := (gid == "" || strings.EqualFold(g.rt.ActiveGatewayID, gid)) &&
		(g.rt.ActiveGatewayRTTMs != rttMs || g.rt.ActiveGatewayLossPermille != lossPermille || (route != "" && g.rt.ActiveGatewayRoute != route))
	if changed {
		g.rt.ActiveGatewayRTTMs = rttMs
		g.rt.ActiveGatewayLossPermille = lossPermille
		if route != "" {
			g.rt.ActiveGatewayRoute = route
		}
	}
	g.rt.Mu.Unlock()
	if changed {
		g.BumpStateRev()
		g.host.PostHubUIUpdate(g.host.InvalidateAllWindows)
	}
}

// recordFlood notes a flood_detected alarm: a feature of this app put more
// calls on one device and method than the link takes.
func (g *Manager) recordFlood(rec kongrpc.FloodRecord) {
	g.host.RecordDiag("mesh", "flood_detected", map[string]any{
		"node":     rec.Node,
		"method":   rec.Method,
		"feature":  rec.Feature,
		"rejected": rec.Rejected,
	})
}

// recordPause notes calls of this app's links to one method of a device
// being paused after the device left several unanswered.
func (g *Manager) recordPause(rec kongrpc.PauseRecord) {
	g.host.RecordDiag("mesh", "paused", map[string]any{
		"node":    rec.Node,
		"method":  rec.Method,
		"feature": rec.Feature,
		"for_ms":  rec.For.Milliseconds(),
		"cause":   rec.Cause,
	})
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
func (g *Manager) CallNode(ctx context.Context, nodeID, method string, params any, out any) error {
	return g.CallServerNode(ctx, nodeID, method, params, out)
}

// callNodeRaw executes a raw JSON RPC on target nodeID through the single active gateway.
func (g *Manager) CallNodeRaw(ctx context.Context, nodeID, method string, params any) (json.RawMessage, error) {
	gw := g.Gateway()
	if gw == nil {
		return nil, errors.New("gateway is not connected")
	}
	return gw.CallNodeRaw(ctx, g.TargetNodeID(nodeID), method, params)
}

// callServerNode executes a typed RPC on target serverID strictly via GatewayClient.
func (g *Manager) CallServerNode(ctx context.Context, serverID, method string, params, out any) error {
	if gw := g.Gateway(); gw != nil {
		return gw.CallNode(ctx, g.TargetNodeID(serverID), method, params, out)
	}
	if cli := g.ServerClientFor(serverID); cli != nil {
		return cli.Call(ctx, method, params, out)
	}
	return HostNotConnectedError{ServerID: pathfmt.NormalizeServerID(serverID)}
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
	g.ApplyServerState(boot.State)
	g.host.OnAgentServerConnected(g.ResolveBootstrapAgentIndex(boot, sameEpoch), sameEpoch)
	g.host.OnTerminalsServerConnected(boot.Terminals)
	if len(boot.Hosts) > 0 {
		g.ApplyHostsListOutput(kongproto.HostsListOutput{Hosts: boot.Hosts})
	} else if len(boot.MeshNodes) == 0 {
		g.SyncRemoteHostsFromLocalServer()
	}
	g.RefreshDevicesAsync()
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

// ApplyResetBootstrap reconciles client state after the session's events
// stream came back without the events it missed: the server restarted, or it
// dropped them. boot is a fresh bootstrap; agent sessions and terminals
// attach again.
func (g *Manager) ApplyResetBootstrap(boot kongrpc.BootstrapOutput) {
	if g == nil {
		return
	}
	sameEpoch := SameKongdProcessEpoch(g.srv.Status, boot.ServerStatus)
	g.BumpIngressConnEpoch()
	// A restarting computer marked the session connecting; it is back.
	g.srv.Connecting = false
	g.srv.Connected = true
	g.srv.ConnLife.Lost = false
	g.srv.ConnLife.Resumed = false
	g.srv.ClientID = boot.ClientID
	g.ApplyBootstrapSnapshot(boot)
	g.AcceptServerStatus(boot.ServerStatus)
	g.srv.LastErr = ""
	g.ApplyServerState(boot.State)
	g.host.ReconcileAgentServerConnected(g.ResolveBootstrapAgentIndex(boot, sameEpoch), sameEpoch, !sameEpoch)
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
	g.RefreshDevicesAsync()
	g.FlushServerEdits()
	g.profileSync().FlushPending()
	g.host.OnGatewayConnectedFlush()
	g.host.SyncKeepAlive()
	g.host.InvalidateAllWindows()
}

// RefreshDevicesAsync fetches the connected server's devices list.
func (g *Manager) RefreshDevicesAsync() {
	if g == nil || !g.HasControlBackendFor(LocalServerID) {
		return
	}
	gen := g.srv.Gen
	g.rt.Mu.Lock()
	g.rt.DevicesFetchSeq++
	seq := g.rt.DevicesFetchSeq
	g.rt.Mu.Unlock()
	go func() {
		var out kongproto.DevicesListOutput
		if err := g.CallServerNode(context.Background(), LocalServerID, kongproto.DevicesListMethod, nil, &out); err != nil {
			return
		}
		g.RunHubUIUpdate(func() { g.applyDevicesList(gen, seq, out) })
	}()
}

// ApplyDevicesChanged takes the list a devices_changed event carries.
func (g *Manager) ApplyDevicesChanged(out kongproto.DevicesListOutput) {
	if g == nil {
		return
	}
	g.rt.Mu.Lock()
	g.rt.DevicesFetchSeq++
	seq := g.rt.DevicesFetchSeq
	g.rt.Mu.Unlock()
	g.applyDevicesList(g.srv.Gen, seq, out)
}

func (g *Manager) applyDevicesList(gen, seq uint64, out kongproto.DevicesListOutput) {
	if g.srv.Gen != gen {
		return
	}
	g.rt.Mu.Lock()
	changed := g.rt.DevicesFetchSeq == seq && !reflect.DeepEqual(g.rt.Devices, out)
	if changed {
		g.rt.Devices = out
	}
	g.rt.Mu.Unlock()
	if changed {
		g.host.NoteDevicesList(out)
		g.host.InvalidateAllWindows()
	}
}

// DevicesSnapshot returns a copy of the connected server's devices list.
func (g *Manager) DevicesSnapshot() kongproto.DevicesListOutput {
	if g == nil || g.rt == nil {
		return kongproto.DevicesListOutput{}
	}
	g.rt.Mu.RLock()
	defer g.rt.Mu.RUnlock()
	out := g.rt.Devices
	out.Devices = slices.Clone(out.Devices)
	return out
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
// ActiveGatewayLossPermille is the loss on the link to the active gateway.
func (g *Manager) ActiveGatewayLossPermille() int64 {
	if g == nil {
		return 0
	}
	g.rt.Mu.RLock()
	defer g.rt.Mu.RUnlock()
	return g.rt.ActiveGatewayLossPermille
}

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
	// A computer's own server is local; the computer a phone goes through
	// is not, and has a road only once its link reports one.
	if route == "" && g.srv.Connected && g.host.IsDesktopPlatform() {
		route = "local"
	}
	return id, label, route, rttMs, connected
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

// RemoteMediaStreamURL is the local address that streams a media file of any
// computer over the active gateway.
func (g *Manager) RemoteMediaStreamURL(serverID, remotePath string) string {
	if g == nil {
		return ""
	}
	client := g.mediaGateway(serverID)
	return g.nodeBridge.MediaStreamURL(client, playerFiles{g, client}, g.TargetNodeID(serverID), remotePath)
}

// RemoteLightVideoURL is the local address of a video's lighter version.
func (g *Manager) RemoteLightVideoURL(serverID, remotePath string) string {
	if g == nil {
		return ""
	}
	client := g.mediaGateway(serverID)
	return g.nodeBridge.LightVideoURL(client, playerFiles{g, client}, g.TargetNodeID(serverID), remotePath)
}

// RemoteVideoLook asks the computer that has a video for its lighter sizes.
func (g *Manager) RemoteVideoLook(ctx context.Context, serverID, remotePath string) (kongproto.VideoLook, bool, error) {
	cli := g.mediaGateway(serverID)()
	if cli == nil {
		return kongproto.VideoLook{}, false, kongrpc.ErrNotConnected
	}
	node := g.TargetNodeID(serverID)
	// RemoteMediaProgress knows from here on what this device has of it.
	g.keptFiles().Look(g.fileKey(node, remotePath))
	return cli.VideoLook(ctx, node, remotePath)
}

// RemoteMediaProgress tells how a file that plays from another computer
// arrives: what the line carries in bits per second, 0 while nobody knows, and
// which parts of the file are on this device.
func (g *Manager) RemoteMediaProgress(serverID, remotePath string) (bps int, here []filestore.Part) {
	node := g.TargetNodeID(serverID)
	line := g.nodeBridge.MediaProgress(node, remotePath)
	if here = g.keptFiles().Held(g.fileKey(node, remotePath)); len(here) == 0 && line.Loaded > 0 {
		// Nothing can be kept, and what the player read is all there is.
		here = []filestore.Part{{To: line.Loaded}}
	}
	return line.Bps, here
}

func (g *Manager) mediaGateway(serverID string) nodebridge.GatewayProvider {
	return func() *kongrpc.Client {
		if cli := g.ActiveKongdClient(); cli != nil {
			return cli
		}
		return g.ServerClientFor(serverID)
	}
}

// ProxyNodeFile answers a web view's request for remotePath on serverID.
func (g *Manager) ProxyNodeFile(ctx context.Context, w http.ResponseWriter, r *http.Request, serverID, remotePath string) error {
	if g == nil {
		http.Error(w, "gateway unavailable", http.StatusBadGateway)
		return kongrpc.ErrNotConnected
	}
	cli := g.ActiveKongdClient()
	if cli == nil {
		cli = g.ServerClientFor(serverID)
	}
	if cli == nil {
		http.Error(w, "host disconnected", http.StatusBadGateway)
		return kongrpc.ErrNotConnected
	}
	node := g.TargetNodeID(serverID)
	answered, err := nodebridge.ServeFile(w, r, kongrpc.FileAsk{Node: node, Path: remotePath}, func(ask kongrpc.FileAsk, dst io.Writer) (kongrpc.FileSent, error) {
		return g.readKept(ctx, ask, dst, throughBreaks(cli))
	})
	if answered {
		return err
	}
	return cli.ProxyNodeFileDownload(ctx, w, r, node, remotePath)
}

// handleServerOverlayUpdatedEvent applies a server-generated TurnItemOverlay
// broadcast (from kongd's translatePlugin) onto the matching session view item.
func (g *Manager) HandleServerOverlayUpdatedEvent(nodeID string, raw json.RawMessage) {
	if g == nil || len(raw) == 0 {
		return
	}
	g.host.HandleServerOverlayUpdatedRaw(pathfmt.NormalizeServerID(nodeID), raw)
}
