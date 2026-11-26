package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"kong/internal/agentsvc"
	"kong/internal/kongd"
	"kong/locales"
)

// GatewayClient is the single transport boundary between Kong's stateless pure-UI
// client and its active ingress Kong Server (macOS local unix socket or remote/mobile
// paired gateway). Every RPC, stream, and mesh-routed event passes through this
// interface; pure UI tests inject an in-memory FakeGateway with zero processes or disk.
type GatewayClient interface {
	CallNode(ctx context.Context, nodeID, method string, params any, out any) (uint64, error)
	CallNodeRaw(ctx context.Context, nodeID, method string, params any) (json.RawMessage, uint64, error)
	Bootstrap(ctx context.Context) (kongd.BootstrapOutput, error)
	DialRaw(ctx context.Context) (net.Conn, error)
	PrepareExtensionHTTPRequest(req *http.Request)
	RawClient() *kongd.Client
	HostID() string
	Endpoint() string
	Connected() bool
	SupportsFeature(name string) bool
	Close(ctx context.Context) error
}

// realGatewayClient adapts a live *kongd.Client to GatewayClient.
type realGatewayClient struct {
	cli *kongd.Client
}

func wrapKongdClient(cli *kongd.Client) GatewayClient {
	if cli == nil {
		return nil
	}
	return &realGatewayClient{cli: cli}
}

func (g *realGatewayClient) normalizeTargetNode(nodeID string) string {
	n := strings.TrimSpace(nodeID)
	if n == "" || strings.EqualFold(n, localServerID) || strings.EqualFold(n, "self") {
		return ""
	}
	if hid := g.HostID(); hid != "" && strings.EqualFold(hid, n) {
		return ""
	}
	return n
}

func (g *realGatewayClient) CallNode(ctx context.Context, nodeID, method string, params any, out any) (uint64, error) {
	if g == nil || g.cli == nil {
		return 0, errors.New("gateway is not connected")
	}
	return g.cli.CallNode(ctx, g.normalizeTargetNode(nodeID), method, params, out)
}

func (g *realGatewayClient) CallNodeRaw(ctx context.Context, nodeID, method string, params any) (json.RawMessage, uint64, error) {
	if g == nil || g.cli == nil {
		return nil, 0, errors.New("gateway is not connected")
	}
	return g.cli.CallNodeRaw(ctx, g.normalizeTargetNode(nodeID), method, params)
}

func (g *realGatewayClient) Bootstrap(ctx context.Context) (kongd.BootstrapOutput, error) {
	if g == nil || g.cli == nil {
		return kongd.BootstrapOutput{}, errors.New("gateway is not connected")
	}
	var out kongd.BootstrapOutput
	if _, err := g.cli.Call(ctx, "server.bootstrap", kongd.BootstrapInput{}, &out); err != nil {
		return kongd.BootstrapOutput{}, err
	}
	return out, nil
}

func (g *realGatewayClient) DialRaw(ctx context.Context) (net.Conn, error) {
	if g == nil || g.cli == nil {
		return nil, errors.New("gateway is not connected")
	}
	return g.cli.DialRaw(ctx)
}

func (g *realGatewayClient) PrepareExtensionHTTPRequest(req *http.Request) {
	if g == nil || g.cli == nil || req == nil {
		return
	}
	g.cli.PrepareExtensionHTTPRequest(req)
}

func (g *realGatewayClient) RawClient() *kongd.Client {
	if g == nil {
		return nil
	}
	return g.cli
}

func (g *realGatewayClient) HostID() string {
	if g == nil || g.cli == nil {
		return ""
	}
	return g.cli.ServerHostID()
}

func (g *realGatewayClient) Endpoint() string {
	if g == nil || g.cli == nil {
		return ""
	}
	return g.cli.Endpoint()
}

func (g *realGatewayClient) Connected() bool {
	if g == nil || g.cli == nil {
		return false
	}
	return g.cli.Connected()
}

func (g *realGatewayClient) SupportsFeature(name string) bool {
	if g == nil || g.cli == nil {
		return false
	}
	return g.cli.SupportsFeature(name)
}

func (g *realGatewayClient) Close(ctx context.Context) error {
	if g == nil || g.cli == nil {
		return nil
	}
	g.cli.Close(ctx)
	return nil
}

// meshNodeState is the single unified client-side view of one Kong Server node
// in the mesh (including its PeerHub summary, NodeConfig, and UI runtime state).
type meshNodeState struct {
	Summary    kongd.MeshNodeSummary
	NodeConfig *kongd.NodeConfig
	inMesh     bool
	serverConnState
}

// gatewayRuntime owns the client's single active ingress GatewayClient and its
// unified mesh node table (`nodes[nodeID]`), replacing dual local/remote splits.
type gatewayRuntime struct {
	mu                 sync.RWMutex
	client             GatewayClient
	activeGatewayID    string
	activeGatewayLabel string
	activeGatewayRoute string
	activeGatewayRTTMs int64
	switchMenuOpen     bool
	switching          bool
	switchErr          string
	meshProfile        kongd.MeshProfile
	serverMeshProfile  kongd.MeshProfile
	meshProfileLoaded  bool
	meshProfilePushing bool
	meshProfilePending bool
	nodeConfigs        map[string]kongd.NodeConfig
	nodes              map[string]*meshNodeState
	hosts              []kongd.HostRecord
	hostsHash          string
	hostsDiags         []string
	localAgentIndex    agentsvc.IndexSnapshot
	pairedClients      []kongd.PairedClientSummary
	bootstrapStore     *BootstrapGatewayStore
	mobileConnector    any
	connectorGatewayID string
}

func newGatewayRuntime() gatewayRuntime {
	return gatewayRuntime{
		nodeConfigs: make(map[string]kongd.NodeConfig),
		nodes:       make(map[string]*meshNodeState),
	}
}

func (a *app) ensureGatewayNodeLocked(id string) *meshNodeState {
	if a.gw.nodes == nil {
		a.gw.nodes = make(map[string]*meshNodeState)
	}
	st := a.gw.nodes[id]
	if st == nil {
		st = &meshNodeState{serverConnState: serverConnState{gen: 1}}
		a.gw.nodes[id] = st
	}
	return st
}

// gateway returns the single active GatewayClient (explicitly attached gw, or the
// active local server *kongd.Client wrapped as a GatewayClient).
func (a *app) gateway() GatewayClient {
	if a == nil {
		return nil
	}
	a.gw.mu.RLock()
	cli := a.gw.client
	a.gw.mu.RUnlock()
	if cli != nil {
		return cli
	}
	if a.server.client != nil {
		return wrapKongdClient(a.server.client)
	}
	return nil
}

// activeKongdClient returns the underlying *kongd.Client of the single active
// ingress gateway for NodeWebBridge / terminal data stream dialing.
func (a *app) activeKongdClient() *kongd.Client {
	if gw := a.gateway(); gw != nil {
		return gw.RawClient()
	}
	return nil
}

// setActiveGateway attaches the single active ingress GatewayClient.
func (a *app) setActiveGateway(gw GatewayClient, gatewayID, label, route string, rttMs int64) {
	if a == nil {
		return
	}
	nextID := strings.TrimSpace(gatewayID)
	a.gw.mu.Lock()
	if nextID != "" && a.gw.activeGatewayID != "" && nextID != a.gw.activeGatewayID {
		a.gw.meshProfileLoaded = false
		a.gw.meshProfilePending = false
		a.gw.serverMeshProfile = kongd.MeshProfile{}
	}
	a.gw.client = gw
	a.gw.activeGatewayID = nextID
	a.gw.activeGatewayLabel = strings.TrimSpace(label)
	a.gw.activeGatewayRoute = strings.TrimSpace(route)
	a.gw.activeGatewayRTTMs = rttMs
	a.gw.mu.Unlock()
}

// targetNodeID maps a UI entity/server ID to the wire node_id expected by
// GatewayClient.CallNode ("" targets the active ingress gateway directly).
func (a *app) targetNodeID(serverID string) string {
	sid := strings.TrimSpace(serverID)
	if sid == "" || strings.EqualFold(sid, localServerID) || strings.EqualFold(sid, "self") {
		return ""
	}
	if gw := a.gateway(); gw != nil {
		if hid := gw.HostID(); hid != "" && strings.EqualFold(hid, sid) {
			return ""
		}
	}
	return sid
}

// callNode executes a typed RPC on target nodeID through the active gateway.
func (a *app) callNode(ctx context.Context, nodeID, method string, params any, out any) (uint64, error) {
	return a.callServerNode(ctx, nodeID, method, params, out)
}

// callNodeRaw executes a raw JSON RPC on target nodeID through the single active gateway.
func (a *app) callNodeRaw(ctx context.Context, nodeID, method string, params any) (json.RawMessage, uint64, error) {
	gw := a.gateway()
	if gw == nil {
		return nil, 0, errors.New("gateway is not connected")
	}
	return gw.CallNodeRaw(ctx, a.targetNodeID(nodeID), method, params)
}

// callServerNode executes a typed RPC on target serverID strictly via GatewayClient.
func (a *app) callServerNode(ctx context.Context, serverID, method string, params, out any) (uint64, error) {
	if gw := a.gateway(); gw != nil {
		return gw.CallNode(ctx, a.targetNodeID(serverID), method, params, out)
	}
	if cli := a.serverClientFor(serverID); cli != nil {
		return cli.Call(ctx, method, params, out)
	}
	return 0, hostNotConnectedError{serverID: normalizeServerID(serverID)}
}

// hasControlBackendFor reports whether a control backend (GatewayClient) is connected for serverID.
func (a *app) hasControlBackendFor(serverID string) bool {
	sid := normalizeServerID(serverID)
	gw := a.gateway()
	if gw != nil && gw.Connected() {
		if sid == localServerID || (gw.HostID() != "" && strings.EqualFold(sid, gw.HostID())) {
			return true
		}
		a.gw.mu.RLock()
		st, hasNode := a.gw.nodes[sid]
		a.gw.mu.RUnlock()
		if hasNode {
			return st != nil && (st.connected || (st.inMesh && st.Summary.Online))
		}
		return false
	}
	return a.serverClientFor(serverID) != nil
}

// eventServerID maps a wire event's NodeID to the local client serverID key
// (localServerID for ingress-node events, or the peer's node ID for remote events).
func (a *app) eventServerID(nodeID string) string {
	n := strings.TrimSpace(nodeID)
	if n == "" || strings.EqualFold(n, localServerID) || strings.EqualFold(n, "self") {
		return localServerID
	}
	if gw := a.gateway(); gw != nil {
		if hid := gw.HostID(); hid != "" && strings.EqualFold(hid, n) {
			return localServerID
		}
	}
	if hid := strings.TrimSpace(a.server.status.HostID); hid != "" && strings.EqualFold(hid, n) {
		return localServerID
	}
	return n
}

// applyConnectedGateway attaches a connected single-gateway client (local desktop
// unix socket or remote/mobile paired gateway) and hydrates its full mesh state.
func (a *app) applyConnectedGateway(gw GatewayClient, boot kongd.BootstrapOutput, gatewayID, label, route string, rttMs int64) {
	if a == nil || gw == nil {
		return
	}
	sameEpoch := sameKongdProcessEpoch(a.server.status, boot.ServerStatus)
	a.server.client = gw.RawClient()
	a.setActiveGateway(gw, gatewayID, label, route, rttMs)
	a.server.connecting = false
	a.server.connected = true
	a.server.lost = false
	a.server.clientID = boot.ClientID
	a.applyBootstrapV2(boot)
	a.acceptServerStatus(boot.ServerStatus)
	a.server.lastErr = ""
	a.server.plugins = boot.Plugins
	a.applyExtensionsSnapshot(boot.Extensions, boot.ExtCatalog)
	a.applyServerState(boot.State)
	a.onAgentServerConnected(boot.AgentIndex, sameEpoch)
	a.onTerminalServerConnected(boot.Terminals)
	a.syncRemoteHostsFromLocalServer()
	a.refreshIngressPairedClientsAsync()
	if !a.isDesktopPlatform() {
		if !sameEpoch {
			a.resetLiveActivitySyncState()
		}
		a.syncLiveActivityTokensToAllServers()
	}
	a.invalidateAllWindows()
	a.syncTrayMenu()
}

// applyFastResumedGateway reconciles client state after an in-place
// reconnect_token resume. Although the clientID and kongd.Client are reused,
// kongd replaces the underlying controlConn and drops all prior session and
// peerHub subscriptions on the old connection, so agent sessions and terminals
// must be re-attached on the resumed socket.
func (a *app) applyFastResumedGateway(cli *kongd.Client, boot kongd.BootstrapOutput) {
	if a == nil {
		return
	}
	sameEpoch := sameKongdProcessEpoch(a.server.status, boot.ServerStatus)
	a.server.connected = true
	a.server.lost = false
	if cli != nil {
		_, _, a.server.resumed, _ = cli.Info()
	}
	a.server.clientID = boot.ClientID
	a.applyBootstrapV2(boot)
	a.acceptServerStatus(boot.ServerStatus)
	a.server.lastErr = ""
	a.server.plugins = boot.Plugins
	a.applyExtensionsSnapshot(boot.Extensions, boot.ExtCatalog)
	a.applyServerState(boot.State)
	a.reconcileAgentServerConnected(boot.AgentIndex, sameEpoch, !sameEpoch)
	a.onTerminalServerConnected(boot.Terminals)
	a.syncRemoteHostsFromLocalServer()
	if !a.isDesktopPlatform() {
		if !sameEpoch {
			a.resetLiveActivitySyncState()
		}
		a.syncLiveActivityTokensToAllServers()
	}
	a.syncMobileKeepAlive()
	a.invalidateAllWindows()
}

func (a *app) refreshIngressPairedClientsAsync() {
	if a == nil || !a.hasControlBackendFor(localServerID) {
		return
	}
	gen := a.server.gen
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		var out struct {
			Clients []kongd.PairedClientSummary `json:"clients"`
		}
		if _, err := a.callServerNode(ctx, localServerID, "management.pairing.list", nil, &out); err != nil {
			return
		}
		a.runHubUIUpdate(func() {
			if a.server.gen != gen {
				return
			}
			a.gw.mu.Lock()
			a.gw.pairedClients = append([]kongd.PairedClientSummary(nil), out.Clients...)
			a.gw.mu.Unlock()
			a.invalidateAllWindows()
		})
	}()
}

// activeGatewaySummary returns the active ingress gateway metadata for Settings UI display.
func (a *app) activeGatewaySummary() (id, label, route string, rttMs int64, connected bool) {
	if a == nil {
		return "", "", "", 0, false
	}
	a.gw.mu.RLock()
	id = a.gw.activeGatewayID
	label = a.gw.activeGatewayLabel
	route = a.gw.activeGatewayRoute
	rttMs = a.gw.activeGatewayRTTMs
	cli := a.gw.client
	a.gw.mu.RUnlock()
	if cli != nil {
		connected = cli.Connected()
	} else {
		connected = a.server.connected
	}
	label = displayHostLabel(label)
	if label == "" || isGenericClientLabel(label) {
		if !a.isDesktopPlatform() {
			label = a.ingressGatewayDisplayLabel()
		}
		if label == "" {
			label = a.localDeviceName()
		}
	}
	if route == "" && a.server.connected {
		route = "local"
	}
	return id, label, route, rttMs, connected
}

type ingressGatewayOption struct {
	ID       string
	Label    string
	Subtitle string
	IsLocal  bool
	Active   bool
}

func (a *app) hasIngressGatewayTarget() bool {
	if a == nil {
		return false
	}
	if a.server.connected || a.server.connecting {
		return true
	}
	a.gw.mu.RLock()
	hasID := a.gw.activeGatewayID != ""
	a.gw.mu.RUnlock()
	return hasID
}

func (a *app) ingressGatewayDisplayLabel() string {
	if a == nil {
		return ""
	}
	a.gw.mu.RLock()
	lbl := displayHostLabel(a.gw.activeGatewayLabel)
	a.gw.mu.RUnlock()
	if lbl != "" && !isGenericClientLabel(lbl) {
		return lbl
	}
	if hl := displayHostLabel(a.server.status.HostLabel); hl != "" && !isGenericClientLabel(hl) {
		return hl
	}
	if hn := displayHostLabel(a.server.status.Settings.Hostname); hn != "" && !isGenericClientLabel(hn) {
		return hn
	}
	a.gw.mu.RLock()
	for _, st := range a.gw.nodes {
		if st != nil && st.Summary.IsIngress && strings.TrimSpace(st.Summary.Label) != "" {
			nl := displayHostLabel(st.Summary.Label)
			a.gw.mu.RUnlock()
			return nl
		}
	}
	a.gw.mu.RUnlock()
	return ""
}

func (a *app) hasDialableEndpointsForNode(n kongd.MeshNodeSummary) bool {
	if len(dialableEndpoints(n.Endpoints)) > 0 {
		return true
	}
	for _, h := range a.remoteHostsSnapshot() {
		if h.Disabled {
			continue
		}
		if (h.ID != "" && h.ID == n.ID) || (n.HostID != "" && h.HostID != "" && strings.EqualFold(h.HostID, n.HostID)) {
			if len(dialableEndpointsForHost(h)) > 0 {
				return true
			}
		}
	}
	a.gw.mu.RLock()
	store := a.gw.bootstrapStore
	a.gw.mu.RUnlock()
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
func (a *app) ingressGatewayCandidates(tx locales.Messages) []ingressGatewayOption {
	if a.isDesktopPlatform() {
		return []ingressGatewayOption{{
			ID:      localServerID,
			Label:   a.localSettingsTargetLabel(tx),
			IsLocal: true,
			Active:  true,
		}}
	}
	activeID, _, activeRoute, _, _ := a.activeGatewaySummary()
	activeRouteLabel := ""
	if activeRoute != "" && activeRoute != "local" {
		activeRouteLabel = transportBadgeText(tx, activeRoute)
	}

	nodes := a.meshNodesSnapshot()
	if len(nodes) > 0 {
		opts := make([]ingressGatewayOption, 0, len(nodes))
		inMeshHostIDs := make(map[string]bool, len(nodes))
		for _, n := range nodes {
			if hid := strings.ToLower(strings.TrimSpace(n.HostID)); hid != "" {
				inMeshHostIDs[hid] = true
			}
			if n.IsIngress {
				opts = append(opts, ingressGatewayOption{
					ID:       firstNonEmptyString(n.HostID, n.ID, activeID),
					Label:    displayHostLabel(n.Label),
					Subtitle: activeRouteLabel,
					Active:   true,
				})
				continue
			}
			if !a.hasDialableEndpointsForNode(n) {
				continue
			}
			sub := ""
			if n.Online && n.ActiveRoute != "" {
				sub = transportBadgeText(tx, n.ActiveRoute)
			}
			opts = append(opts, ingressGatewayOption{
				ID:       n.ID,
				Label:    displayHostLabel(n.Label),
				Subtitle: sub,
				Active:   false,
			})
		}

		a.gw.mu.RLock()
		store := a.gw.bootstrapStore
		a.gw.mu.RUnlock()
		if store != nil {
			for _, g := range store.List() {
				if g.ID == "" {
					continue
				}
				if hid := strings.ToLower(strings.TrimSpace(g.HostID)); hid != "" && inMeshHostIDs[hid] {
					continue
				}
				opts = append(opts, ingressGatewayOption{
					ID:    g.ID,
					Label: displayHostLabel(g.Label),
				})
			}
		}
		return opts
	}

	opts := make([]ingressGatewayOption, 0, 4)
	a.gw.mu.RLock()
	store := a.gw.bootstrapStore
	a.gw.mu.RUnlock()
	if store != nil {
		selectedID := store.SelectedGatewayID()
		for _, g := range store.List() {
			if g.ID == "" {
				continue
			}
			isActive := (activeID != "" && (strings.EqualFold(g.ID, activeID) || (g.HostID != "" && strings.EqualFold(g.HostID, activeID)))) ||
				(activeID == "" && selectedID != "" && strings.EqualFold(g.ID, selectedID))
			sub := ""
			if isActive {
				sub = activeRouteLabel
			}
			opts = append(opts, ingressGatewayOption{
				ID:       g.ID,
				Label:    displayHostLabel(g.Label),
				Subtitle: sub,
				Active:   isActive,
			})
		}
	}
	return opts
}

func (a *app) lookupBootstrapGatewayForSwitch(targetID string) (BootstrapGateway, kongd.HostRecord, bool) {
	var hostRec kongd.HostRecord
	hasHost := false
	for _, h := range a.remoteHostsSnapshot() {
		if h.ID == targetID || (h.HostID != "" && strings.EqualFold(h.HostID, targetID)) {
			hostRec = h
			hasHost = true
			break
		}
	}
	var meshNode kongd.MeshNodeSummary
	hasMesh := false
	for _, n := range a.meshNodesSnapshot() {
		if n.ID == targetID || (n.HostID != "" && strings.EqualFold(n.HostID, targetID)) {
			meshNode = n
			hasMesh = true
			break
		}
	}
	a.gw.mu.RLock()
	store := a.gw.bootstrapStore
	a.gw.mu.RUnlock()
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
	return BootstrapGateway{}, kongd.HostRecord{}, false
}

// switchIngressGatewayAsync pins mobile's fixed selected ingress gateway to targetID
// and connects exclusively to that host via HostConnector. Desktop ignores ingress switching.
func (a *app) switchIngressGatewayAsync(targetID string) {
	if a == nil || a.isDesktopPlatform() {
		return
	}
	targetID = strings.TrimSpace(targetID)
	if targetID == "" {
		return
	}
	a.gw.mu.Lock()
	a.gw.switchMenuOpen = false
	a.gw.switchErr = ""
	if a.gw.switching {
		a.gw.mu.Unlock()
		return
	}
	a.gw.switching = true
	store := a.gw.bootstrapStore
	a.gw.mu.Unlock()
	a.invalidateAllWindows()

	gw, _, ok := a.lookupBootstrapGatewayForSwitch(targetID)
	if !ok || len(gw.Endpoints) == 0 {
		a.gw.mu.Lock()
		a.gw.switching = false
		a.gw.switchErr = "no reachable endpoint for gateway"
		a.gw.mu.Unlock()
		a.invalidateAllWindows()
		return
	}
	if store != nil {
		_ = store.Put(gw)
		_ = store.SetSelectedGatewayID(gw.ID)
	}
	a.startOrUpdateMobileHostConnector(true)
}

type inlineTestGatewayMarker interface {
	isInlineTestDouble() bool
}

// isInlineTestGateway reports whether the active gateway is a pure in-memory
// test double (no real *kongd.Client transport) running in a headless test.
func (a *app) isInlineTestGateway() bool {
	if a == nil || a.runtimeReady {
		return false
	}
	gw := a.gateway()
	if gw == nil || !gw.Connected() {
		return false
	}
	if m, ok := gw.(inlineTestGatewayMarker); ok && m.isInlineTestDouble() {
		return true
	}
	return gw.RawClient() == nil
}

// runAgentRPC executes an RPC worker synchronously in deterministic headless
// FakeGateway tests, and asynchronously on a goroutine for real transports/runtime.
func (a *app) runAgentRPC(fn func()) {
	if a.isInlineTestGateway() {
		fn()
		return
	}
	go fn()
}

// isLocalMachineNode reports whether nodeID represents the local machine running
// this desktop client (used strictly for display labels, never for branching I/O).
func (a *app) isLocalMachineNode(nodeID string) bool {
	if a == nil || !a.isDesktopPlatform() {
		return false
	}
	n := strings.TrimSpace(nodeID)
	if n == "" || strings.EqualFold(n, localServerID) || strings.EqualFold(n, "self") {
		return true
	}
	a.gw.mu.RLock()
	st := a.gw.nodes[n]
	a.gw.mu.RUnlock()
	return st != nil && st.Summary.IsIngress && a.gw.activeGatewayRoute == "local"
}

// meshNodesSnapshot returns a deterministic sorted snapshot of all known mesh nodes.
func (a *app) meshNodesSnapshot() []kongd.MeshNodeSummary {
	if a == nil {
		return nil
	}
	a.gw.mu.RLock()
	out := make([]kongd.MeshNodeSummary, 0, len(a.gw.nodes))
	for _, st := range a.gw.nodes {
		if st != nil && st.inMesh {
			out = append(out, st.Summary)
		}
	}
	a.gw.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsIngress != out[j].IsIngress {
			return out[i].IsIngress
		}
		if out[i].Online != out[j].Online {
			return out[i].Online
		}
		return strings.ToLower(out[i].Label) < strings.ToLower(out[j].Label)
	})
	return out
}

// nodeConfigFor returns the cached NodeConfig for nodeID (or defaults if not yet fetched).
func (a *app) nodeConfigFor(nodeID string) (kongd.NodeConfig, bool) {
	if a == nil {
		return kongd.DefaultNodeConfig(kongd.ServerSettings{}), false
	}
	key := a.targetNodeID(nodeID)
	if key == "" {
		if gw := a.gateway(); gw != nil {
			key = gw.HostID()
		}
		if key == "" {
			key = localServerID
		}
	}
	a.gw.mu.RLock()
	nc, ok := a.gw.nodeConfigs[key]
	a.gw.mu.RUnlock()
	if !ok {
		return kongd.DefaultNodeConfig(kongd.ServerSettings{}), false
	}
	return nc, true
}

func (a *app) storeNodeConfig(nodeID string, nc kongd.NodeConfig) {
	if a == nil {
		return
	}
	key := a.targetNodeID(nodeID)
	if key == "" {
		if gw := a.gateway(); gw != nil {
			key = gw.HostID()
		}
		if key == "" {
			if trimmed := strings.TrimSpace(nodeID); trimmed != "" && !strings.EqualFold(trimmed, localServerID) && !strings.EqualFold(trimmed, "self") {
				key = trimmed
			} else {
				key = localServerID
			}
		}
	}
	kongd.NormalizeNodeConfig(&nc)
	a.gw.mu.Lock()
	if a.gw.nodeConfigs == nil {
		a.gw.nodeConfigs = make(map[string]kongd.NodeConfig)
	}
	a.gw.nodeConfigs[key] = nc
	if st := a.gw.nodes[key]; st != nil {
		cp := nc
		st.NodeConfig = &cp
	}
	a.gw.mu.Unlock()
}

// applyMeshNodesSnapshot updates the unified client mesh node table from bootstrap
// or mesh_nodes_changed events and refreshes remote session indices.
func (a *app) applyMeshNodesSnapshot(nodes []kongd.MeshNodeSummary) {
	if a == nil {
		return
	}
	var wentOffline, cameOnline []string
	a.gw.mu.Lock()
	if a.gw.nodes == nil {
		a.gw.nodes = make(map[string]*meshNodeState, len(nodes))
	}
	for _, st := range a.gw.nodes {
		if st != nil {
			st.inMesh = false
		}
	}
	hostKeep := make(map[string]bool, len(a.gw.hosts))
	for _, h := range a.gw.hosts {
		if strings.TrimSpace(h.ID) != "" {
			hostKeep[h.ID] = true
		}
	}
	for _, summary := range nodes {
		id := strings.TrimSpace(summary.ID)
		if id == "" {
			continue
		}
		st := a.gw.nodes[id]
		wasConnected := false
		if st == nil {
			st = &meshNodeState{serverConnState: serverConnState{gen: 1}}
			a.gw.nodes[id] = st
		} else {
			wasConnected = st.connected
		}
		st.Summary = summary
		st.inMesh = true
		if summary.NodeConfig != nil {
			cp := *summary.NodeConfig
			kongd.NormalizeNodeConfig(&cp)
			st.NodeConfig = &cp
			if a.gw.nodeConfigs == nil {
				a.gw.nodeConfigs = make(map[string]kongd.NodeConfig)
			}
			a.gw.nodeConfigs[id] = cp
		}
		if !summary.IsIngress {
			if st.record.ID == "" {
				st.record.ID = id
			}
			if summary.HostID != "" {
				st.record.HostID = summary.HostID
			}
			if summary.Label != "" {
				st.record.Label = summary.Label
			}
			st.connected = summary.Online
			st.connecting = summary.Connecting
			st.authFailed = summary.AuthFailed
			st.authErr = summary.AuthError
			st.channelStatuses = slices.Clone(summary.ChannelStatuses)
			st.transportKind = summary.ActiveRoute
			st.activeEndpoint = summary.ActiveEndpoint
			st.irohPathKind = summary.IrohPathKind
			st.rttMs = int64(summary.RTTMs)
			st.disconnectCount = summary.DisconnectCount
			st.lastDisconnectReason = summary.LastDisconnectReason
			st.lastErr = summary.LastError
			if wasConnected && !summary.Online {
				st.gen++
				wentOffline = append(wentOffline, id)
			} else if !wasConnected && summary.Online {
				st.gen++
				cameOnline = append(cameOnline, id)
			}
			if len(summary.AgentIndex.Projects) > 0 || len(summary.AgentIndex.Sessions) > 0 || len(summary.AgentIndex.ArchivedSessions) > 0 || summary.AgentIndex.Revision > 0 {
				st.agentIndex = qualifyAgentIndex(id, summary.AgentIndex)
			}
			if len(summary.Terminals) > 0 {
				st.terminals = qualifyTerminalInfos(id, summary.Terminals)
			}
		}
	}
	for id, st := range a.gw.nodes {
		if st == nil || (!st.inMesh && !hostKeep[id] && !st.connected) {
			delete(a.gw.nodes, id)
		}
	}
	a.gw.mu.Unlock()

	for _, summary := range nodes {
		id := strings.TrimSpace(summary.ID)
		if id != "" && !summary.IsIngress && len(summary.Drafts) > 0 {
			a.applyServerDraftsSnapshot(id, summary.Drafts)
		}
	}
	a.rebuildMergedAgentIndex()
	for _, id := range wentOffline {
		a.onRemoteHostAgentDisconnected(id)
	}
	for _, id := range cameOnline {
		a.reattachDisconnectedSessionsForServer(id, false)
		if a.hasOpenPaneForServer(id) {
			a.ensureModelCatalogsForServerAsync(id)
		}
	}
	if len(cameOnline) > 0 && !a.isDesktopPlatform() {
		a.syncLiveActivityTokensToAllServers()
	}
}

// applyBootstrapV2 ingests v2 server-owned MeshProfile, NodeConfig, Drafts, and
// aggregated MeshNodes returned by server.bootstrap.
func (a *app) applyBootstrapV2(boot kongd.BootstrapOutput) {
	if a == nil {
		return
	}
	if boot.MeshProfile != nil {
		a.applyServerMeshProfileLive(*boot.MeshProfile)
	}
	if boot.NodeConfig != nil {
		hid := strings.TrimSpace(boot.ServerStatus.HostID)
		a.storeNodeConfig(hid, *boot.NodeConfig)
		if a.isDesktopPlatform() {
			a.applyLocalNodeOnboarding(*boot.NodeConfig)
		}
	}
	if len(boot.MeshNodes) > 0 {
		a.applyMeshNodesSnapshot(boot.MeshNodes)
	}
	if len(boot.Drafts) > 0 {
		a.applyServerDraftsSnapshot(localServerID, boot.Drafts)
	}
}

func (a *app) applyServerDraftsSnapshot(serverID string, drafts map[string]agentsvc.ComposerDraft) {
	if a == nil || len(drafts) == 0 {
		return
	}
	sid := normalizeServerID(serverID)
	st := &a.agent.composerDrafts
	st.writeMu.Lock()
	defer st.writeMu.Unlock()
	st.loaded = true
	if st.entries == nil {
		st.entries = make(map[string]persistedComposerDraft, len(drafts))
	}
	for k, d := range drafts {
		qKey := qualifyComposerDraftKey(sid, k)
		if _, pending := st.pendingKeys[qKey]; pending || st.inFlightKeys[qKey] > 0 {
			continue
		}
		if d.UpdatedAtMs > 0 {
			if localAt := st.lastLocalAtMs[qKey]; localAt > 0 && d.UpdatedAtMs < localAt {
				continue
			}
			if existing, ok := st.entries[qKey]; ok && existing.UpdatedAtMs > d.UpdatedAtMs {
				continue
			}
		}
		qSess := strings.TrimSpace(d.SessionID)
		if sid != localServerID && qSess != "" {
			qSess = qualifyServerEntityID(sid, qSess)
		}
		qProj := strings.TrimSpace(d.ProjectID)
		if sid != localServerID && qProj != "" {
			qProj = qualifyServerEntityID(sid, qProj)
		}
		st.entries[qKey] = persistedComposerDraft{
			Key:                      qKey,
			SessionID:                qSess,
			ProjectID:                qProj,
			Draft:                    d.Draft,
			EngineOverride:           d.EngineOverride,
			ModelOverride:            d.ModelOverride,
			EffortOverride:           d.EffortOverride,
			SandboxOverride:          d.SandboxOverride,
			ContextWindowOverride:    d.ContextWindowOverride,
			AlwaysThinkingOverride:   d.AlwaysThinkingOverride,
			UltracodeOverride:        d.UltracodeOverride,
			ProviderInstanceOverride: d.ProviderInstanceOverride,
			Attachments:              append([]string(nil), d.Attachments...),
			Media:                    append([]agentsvc.MediaInput(nil), d.Media...),
			SelectedSkills:           append([]agentsvc.SkillInput(nil), d.SelectedSkills...),
			Mentions:                 append([]agentsvc.MentionInput(nil), d.Mentions...),
			ReqActiveID:              d.ReqActiveID,
			ReqQuestionIdx:           d.ReqQuestionIdx,
			ReqScopeSession:          d.ReqScopeSession,
			ReqDraftAnswers:          d.ReqDraftAnswers,
			ReqOtherSelected:         d.ReqOtherSelected,
			ReqOtherText:             d.ReqOtherText,
			ReqMultiSelect:           d.ReqMultiSelect,
			UpdatedAtMs:              d.UpdatedAtMs,
		}
	}
}

// remoteMediaStreamURL delegates media Range streaming for any mesh node to
// Kong's unified NodeWebBridge over the single active ingress gateway.
func (a *app) remoteMediaStreamURL(serverID, remotePath string) string {
	if a == nil {
		return ""
	}
	provider := func() *kongd.Client {
		if cli := a.activeKongdClient(); cli != nil {
			return cli
		}
		return a.serverClientFor(serverID)
	}
	return a.nodeBridge.MediaStreamURL(provider, a.targetNodeID(serverID), remotePath)
}

// handleServerOverlayUpdatedEvent applies a server-generated TurnItemOverlay
// broadcast (from kongd's translatePlugin) onto the matching session view item.
func (a *app) handleServerOverlayUpdatedEvent(nodeID string, raw json.RawMessage) {
	if a == nil || len(raw) == 0 {
		return
	}
	var ev kongd.SessionOverlayUpdatedEvent
	if err := json.Unmarshal(raw, &ev); err != nil || ev.SessionID == "" {
		return
	}
	if ev.ItemID == "" && ev.Overlay.Kind != "user_translation" {
		return
	}
	sid := ev.SessionID
	if target := normalizeServerID(nodeID); target != localServerID {
		sid = qualifyServerEntityID(target, sid)
	}
	if ev.Overlay.Kind == "user_translation" {
		sentClean := restoreAssistantCitationsInPrompt(ev.Overlay.Translated)
		origCopy := ev.Overlay
		origCopy.OriginalText = restoreAssistantCitationsInPrompt(origCopy.OriginalText)
		a.recordPendingUserTranslation(sid, "", sentClean, &origCopy, "")
	}
	sv := a.agent.sessions[sid]
	if sv == nil {
		return
	}
	beforeSeq := sv.contentSeq
	a.applyAgentExtensionOverlayEvent(sv, agentsvc.SessionEvent{
		SessionID: sid,
		ItemID:    ev.ItemID,
		Type:      agentsvc.SessionEventExtensionOverlay,
		Overlay:   ev.Overlay.Clone(),
	})
	if sv.contentSeq != beforeSeq {
		a.invalidateAllWindows()
	}
}
