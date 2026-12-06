package gateway

import (
	"context"
	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"kong/internal/pathfmt"
	"slices"
	"strings"
	"time"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

func (g *Manager) CurrentKnownPeerRevisions() map[string]kongproto.PeerIndexCursor {
	if g == nil {
		return nil
	}
	g.rt.Mu.RLock()
	defer g.rt.Mu.RUnlock()
	var out map[string]kongproto.PeerIndexCursor
	for id, st := range g.rt.Nodes {
		if st == nil || st.Summary.IsIngress {
			continue
		}
		inst := strings.TrimSpace(st.Summary.InstanceID)
		rev := st.AgentIndex.Revision
		if inst == "" || rev == 0 {
			continue
		}
		if out == nil {
			out = make(map[string]kongproto.PeerIndexCursor)
		}
		out[id] = kongproto.PeerIndexCursor{InstanceID: inst, Revision: rev}
	}
	return out
}

func (g *Manager) SyncRemoteHostsFromLocalServer() {
	if !g.HasControlBackendFor(LocalServerID) {
		return
	}
	g.rt.Mu.Lock()
	if g.rt.HostsSyncState != 0 {
		g.rt.HostsSyncState = 2 // coalesce concurrent triggers into 1 follow-up sync
		g.rt.Mu.Unlock()
		return
	}
	g.rt.HostsSyncState = 1
	g.rt.Mu.Unlock()

	go func() {
		defer func() {
			g.rt.Mu.Lock()
			rerun := g.rt.HostsSyncState == 2
			g.rt.HostsSyncState = 0
			g.rt.Mu.Unlock()
			if rerun {
				g.SyncRemoteHostsFromLocalServer()
			}
		}()
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		var out kongproto.HostsListOutput
		if _, err := g.CallServerNode(ctx, LocalServerID, "hosts.list", nil, &out); err == nil {
			g.host.PostHubUIUpdate(func() {
				g.ApplyHostsListOutput(out)
			})
		}
		var meshOut kongrpc.MeshNodesListOutput
		if _, err := g.CallServerNode(ctx, LocalServerID, "mesh.nodes.list", kongrpc.MeshNodesListInput{StatusOnly: true}, &meshOut); err == nil && len(meshOut.Nodes) > 0 {
			g.host.PostHubUIUpdate(func() {
				g.ApplyMeshNodesSnapshot(meshOut.Nodes)
				g.host.InvalidateAllWindows()
			})
		}
	}()
}

// applyMeshNodesSnapshot ingests peer summaries from mesh.nodes.list or
// mesh_nodes_changed events and refreshes remote session indices.
func (g *Manager) ApplyMeshNodesSnapshot(nodes []kongrpc.MeshNodeSummary) {
	g.ApplyMeshNodesSnapshotWithOptions(nodes, false)
}

type peerOnlineTransition struct {
	id        string
	sameEpoch bool
}

type hostPolicyChange struct {
	recordID  string
	hostID    string
	prevRoute kongproto.HostRoutePolicy
	nextRoute kongproto.HostRoutePolicy
	prevP2P   kongproto.HostP2PPolicy
	nextP2P   kongproto.HostP2PPolicy
}

type peerRouteSwitch struct {
	recordID       string
	hostID         string
	activeChannel  string
	activeEndpoint string
}

func collectHostPolicyChanges(prevByID, prevByHostID map[string]kongproto.HostRecord, next []kongproto.HostRecord) []hostPolicyChange {
	var changes []hostPolicyChange
	for _, h := range next {
		prev, ok := prevByID[strings.ToLower(strings.TrimSpace(h.ID))]
		if !ok && strings.TrimSpace(h.HostID) != "" {
			prev, ok = prevByHostID[strings.ToLower(strings.TrimSpace(h.HostID))]
		}
		if !ok {
			continue
		}
		prevRoute := kongproto.NormalizeHostRoutePolicy(prev.RoutePolicy)
		nextRoute := kongproto.NormalizeHostRoutePolicy(h.RoutePolicy)
		prevP2P := kongproto.NormalizeHostP2PPolicy(prev.P2PPolicy)
		nextP2P := kongproto.NormalizeHostP2PPolicy(h.P2PPolicy)
		if prevRoute != nextRoute || prevP2P != nextP2P {
			changes = append(changes, hostPolicyChange{
				recordID:  h.ID,
				hostID:    h.HostID,
				prevRoute: prevRoute,
				nextRoute: nextRoute,
				prevP2P:   prevP2P,
				nextP2P:   nextP2P,
			})
		}
	}
	return changes
}

func (g *Manager) ApplyMeshNodesSnapshotWithOptions(nodes []kongrpc.MeshNodeSummary, deferAttach bool) {
	if g == nil {
		return
	}
	var wentOffline []string
	var cameOnline []peerOnlineTransition
	var deltaMismatchPeers []string
	var routeSwitches []peerRouteSwitch
	g.rt.Mu.Lock()
	if g.rt.Nodes == nil {
		g.rt.Nodes = make(map[string]*MeshNodeState, len(nodes))
	}
	for _, st := range g.rt.Nodes {
		if st != nil {
			st.InMesh = false
		}
	}
	hostKeep := make(map[string]bool, len(g.rt.Hosts))
	for _, h := range g.rt.Hosts {
		if strings.TrimSpace(h.ID) != "" {
			hostKeep[h.ID] = true
		}
	}
	for _, summary := range nodes {
		id := strings.TrimSpace(summary.ID)
		if id == "" {
			continue
		}
		st := g.rt.Nodes[id]
		wasConnected := false
		prevInstanceID := ""
		prevRoute := ""
		if st == nil {
			st = &MeshNodeState{ServerConnState: ServerConnState{Gen: 1}}
			g.rt.Nodes[id] = st
		} else {
			wasConnected = st.Connected
			prevInstanceID = strings.TrimSpace(st.Summary.InstanceID)
			prevRoute = strings.ToLower(strings.TrimSpace(st.TransportKind))
		}
		nextInstanceID := strings.TrimSpace(summary.InstanceID)
		if nextInstanceID == "" && prevInstanceID != "" {
			// Preserve previously known peer instance ID when a slim status-only
			// summary omits it, so transient status refreshes do not lose epoch identity.
			summary.InstanceID = prevInstanceID
			nextInstanceID = prevInstanceID
		}
		st.Summary = summary
		st.InMesh = true
		if summary.NodeConfig != nil {
			cp := *summary.NodeConfig
			kongrpc.NormalizeNodeConfig(&cp)
			st.NodeConfig = &cp
			if g.rt.NodeConfigs == nil {
				g.rt.NodeConfigs = make(map[string]kongproto.NodeConfig)
			}
			g.rt.NodeConfigs[id] = cp
		}
		if summary.IsIngress {
			g.rt.IngressPresence = HostPresenceView{
				State:      summary.PresenceState,
				Reason:     summary.PresenceReason,
				LastSeenMs: summary.LastSeenAtMs,
				Dormant:    summary.Dormant,
			}
		} else {
			if st.Record.ID == "" {
				st.Record.ID = id
			}
			if summary.HostID != "" {
				st.Record.HostID = summary.HostID
			}
			if summary.Label != "" {
				st.Record.Label = summary.Label
			}
			st.Connected = summary.Online
			st.Connecting = summary.Connecting
			st.AuthFailed = summary.AuthFailed
			st.AuthErr = summary.AuthError
			st.ChannelStatuses = slices.Clone(summary.ChannelStatuses)
			nextRoute := strings.ToLower(strings.TrimSpace(summary.ActiveRoute))
			nextEndpoint := strings.TrimSpace(summary.ActiveEndpoint)
			st.TransportKind = summary.ActiveRoute
			st.ActiveEndpoint = summary.ActiveEndpoint
			if wasConnected && summary.Online && prevRoute != "" && nextRoute != "" && prevRoute != nextRoute {
				routeSwitches = append(routeSwitches, peerRouteSwitch{
					recordID:       id,
					hostID:         strings.TrimSpace(summary.HostID),
					activeChannel:  nextRoute,
					activeEndpoint: nextEndpoint,
				})
			}
			st.IrohPathKind = summary.IrohPathKind
			st.TailscaleRelay = summary.TailscaleRelay
			st.TailscaleDirectAddr = summary.TailscaleDirectAddr
			st.RttMs = int64(summary.RTTMs)
			st.DisconnectCount = summary.DisconnectCount
			st.LastDisconnectReason = summary.LastDisconnectReason
			st.Presence = HostPresenceView{
				State:      summary.PresenceState,
				Reason:     summary.PresenceReason,
				LastSeenMs: summary.LastSeenAtMs,
				Dormant:    summary.Dormant,
			}
			st.LastErr = summary.LastError
			if wasConnected && !summary.Online {
				st.Gen++
				wentOffline = append(wentOffline, id)
			} else if !wasConnected && summary.Online {
				st.Gen++
				sameEpoch := prevInstanceID != "" && nextInstanceID != "" && prevInstanceID == nextInstanceID
				cameOnline = append(cameOnline, peerOnlineTransition{id: id, sameEpoch: sameEpoch})
			} else if wasConnected && summary.Online && prevInstanceID != "" && nextInstanceID != "" && prevInstanceID != nextInstanceID {
				st.Gen++
				cameOnline = append(cameOnline, peerOnlineTransition{id: id, sameEpoch: false})
			}
			switch {
			case summary.AgentIndexUnchanged:
				// Peer index unchanged; keep cached st.AgentIndex intact.
			case len(summary.AgentIndexDeltas) > 0:
				cur := st.AgentIndex
				appliedAll := cur.Revision > 0
				if appliedAll {
					for _, d := range summary.AgentIndexDeltas {
						qDelta := qualifyAgentIndexDelta(id, d)
						next, ok := agentproto.ApplyIndexDelta(cur, qDelta)
						if !ok {
							appliedAll = false
							break
						}
						cur = next
					}
				}
				if appliedAll {
					st.AgentIndex = cur
				} else {
					deltaMismatchPeers = append(deltaMismatchPeers, id)
				}
			case len(summary.AgentIndex.Projects) > 0 || len(summary.AgentIndex.Sessions) > 0 || len(summary.AgentIndex.ArchivedSessions) > 0 || summary.AgentIndex.Revision > 0:
				st.AgentIndex = QualifyAgentIndex(id, summary.AgentIndex)
				if g.rt.ArchivedLoaded == nil {
					g.rt.ArchivedLoaded = make(map[string]bool)
				}
				g.rt.ArchivedLoaded[id] = len(summary.AgentIndex.ArchivedSessions) > 0
			}
			if g.srv.Client != nil && nextInstanceID != "" && st.AgentIndex.Revision > 0 {
				g.srv.Client.RecordPeerAgentIndexRevision(id, nextInstanceID, st.AgentIndex.Revision)
			}
			if !summary.AgentIndexUnchanged && st.AgentIndex.Revision > 0 {
				g.ScheduleClientCacheSaveNodeIndex(id, nextInstanceID, st.AgentIndex)
			}
			if len(summary.Terminals) > 0 {
				st.Terminals = qualifyTerminalInfos(id, summary.Terminals)
			}
		}
	}
	for id, st := range g.rt.Nodes {
		if st == nil || (!st.InMesh && !hostKeep[id] && !st.Connected) {
			delete(g.rt.Nodes, id)
		}
	}
	g.rt.Mu.Unlock()
	g.BumpStateRev()
	g.finalizeMeshNodesSnapshot(nodes, deltaMismatchPeers, wentOffline, cameOnline, deferAttach)
	for _, sw := range routeSwitches {
		g.host.NotifyRemoteDesktopHostRouteChanged(sw.recordID, sw.hostID, sw.activeChannel, sw.activeEndpoint)
	}
}

func (g *Manager) finalizeMeshNodesSnapshot(
	nodes []kongrpc.MeshNodeSummary,
	deltaMismatchPeers []string,
	wentOffline []string,
	cameOnline []peerOnlineTransition,
	deferAttach bool,
) {
	for _, summary := range nodes {
		id := strings.TrimSpace(summary.ID)
		if id == "" {
			continue
		}
		if summary.NodeConfig != nil {
			cp := *summary.NodeConfig
			kongrpc.NormalizeNodeConfig(&cp)
			g.profileSync().NoteServerNodeConfig(id, cp)
		}
		if !summary.IsIngress && summary.Drafts != nil {
			g.ApplyServerDraftsSnapshot(id, summary.Drafts)
		}
		if !summary.IsIngress && len(summary.AccountLimits) > 0 {
			for _, lim := range summary.AccountLimits {
				g.host.ApplyUsageRateLimitsEvent(id, lim)
			}
		}
	}
	g.RebuildMergedAgentIndex()
	for _, id := range deltaMismatchPeers {
		g.ResyncAgentIndexAsync(id)
	}
	for _, id := range wentOffline {
		g.OnRemoteHostAgentDisconnected(id)
	}
	for _, tr := range cameOnline {
		if deferAttach {
			g.PrepareReattachSessionsForServer(tr.id, tr.sameEpoch)
		} else {
			g.ReattachDisconnectedSessionsForServer(tr.id, tr.sameEpoch)
			g.host.OnRemoteServerOnlineFlush(tr.id)
		}
		if !deferAttach && g.host.HasOpenPaneForServer(tr.id) {
			g.host.EnsureModelCatalogsForServerAsync(tr.id)
		}
	}
	if !deferAttach && len(cameOnline) > 0 && !g.host.IsDesktopPlatform() {
		g.host.SyncLiveActivityTokensToAllServers()
	}
}

// applyBootstrapSnapshot ingests server-owned MeshProfile, NodeConfig, Drafts,
// and aggregated MeshNodes returned by server.bootstrap. It defers remote
// session attachment because the caller immediately reconciles attachments in
// one pass via onAgentServerConnected / reconcileAgentServerConnected.
func (g *Manager) ApplyBootstrapSnapshot(boot kongrpc.BootstrapOutput) {
	if g == nil {
		return
	}
	if boot.MeshProfile != nil {
		g.host.ApplyServerMeshProfileLive(*boot.MeshProfile)
	}
	if boot.NodeConfig != nil {
		hid := strings.TrimSpace(boot.ServerStatus.HostID)
		g.StoreNodeConfig(hid, *boot.NodeConfig)
		g.profileSync().NoteServerNodeConfig(LocalServerID, *boot.NodeConfig)
		ApplyLocalNodeConfigToPrefs(g.prefs, *boot.NodeConfig)
		if g.host.IsDesktopPlatform() {
			g.host.ApplyLocalNodeOnboarding(*boot.NodeConfig)
		}
	}
	if g.rt.NeedLegacyDevicePreferences && boot.LegacyDevicePreferences != nil {
		// This installation last synced the moved settings through MeshProfile.
		// Adopt them once; later choices are owned by client-preferences.json.
		if g.prefs != nil {
			prefs.ApplyLegacyDeviceMeshProfile(g.prefs, boot.LegacyDevicePreferences)
		}
		g.rt.NeedLegacyDevicePreferences = false
		if gw := g.Gateway(); gw != nil {
			if c, ok := gw.(interface{ SetNeedLegacyDevicePreferences(bool) }); ok {
				c.SetNeedLegacyDevicePreferences(false)
			}
		}
		if h, ok := g.host.(interface{ OnDevicePreferencesApplied() }); ok {
			h.OnDevicePreferencesApplied()
		}
	}
	if len(boot.MeshNodes) > 0 {
		g.ApplyMeshNodesSnapshotWithOptions(boot.MeshNodes, true)
	}
	if boot.Drafts != nil {
		g.ApplyServerDraftsSnapshot(LocalServerID, boot.Drafts)
	}
	for _, lim := range boot.AccountLimits {
		g.host.ApplyUsageRateLimitsEvent(LocalServerID, lim)
	}
}

func isMeshNodeConfirmedOffline(id string, st *MeshNodeState) bool {
	if st == nil || st.Summary.IsIngress {
		return false
	}
	sid := pathfmt.NormalizeServerID(id)
	if sid == "" || sid == LocalServerID {
		return false
	}
	if st.Connected || st.Connecting || st.Installing {
		return false
	}
	if st.Presence.State == kongproto.NodePresenceRestarting {
		return false
	}
	if st.Record.Disabled || st.AuthFailed || st.Record.AuthFailed {
		return true
	}
	return st.Presence.Dormant || kongproto.IsDormantPresenceState(st.Presence.State)
}

func (g *Manager) IsRemoteHostConfirmedOffline(serverID string) bool {
	if g == nil {
		return false
	}
	sid := pathfmt.NormalizeServerID(serverID)
	if sid == "" || sid == LocalServerID {
		return false
	}
	g.rt.Mu.RLock()
	st := g.rt.Nodes[sid]
	offline := isMeshNodeConfirmedOffline(sid, st)
	g.rt.Mu.RUnlock()
	return offline
}

func (g *Manager) ConfirmedOfflineRemoteHostsHash() uint64 {
	if g == nil {
		return 0
	}
	var out uint64
	g.rt.Mu.RLock()
	for id, st := range g.rt.Nodes {
		if !isMeshNodeConfirmedOffline(id, st) {
			continue
		}
		var nh uint64 = 14695981039346656037
		for i := 0; i < len(id); i++ {
			nh ^= uint64(id[i])
			nh *= 1099511628211
		}
		out ^= nh
	}
	g.rt.Mu.RUnlock()
	return out
}
