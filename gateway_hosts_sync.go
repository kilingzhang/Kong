package main

import (
	"context"
	"kong/internal/agentproto"
	"slices"
	"strings"
	"time"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

func (a *app) currentKnownPeerRevisions() map[string]kongproto.PeerIndexCursor {
	if a == nil {
		return nil
	}
	a.gw.mu.RLock()
	defer a.gw.mu.RUnlock()
	var out map[string]kongproto.PeerIndexCursor
	for id, st := range a.gw.nodes {
		if st == nil || st.Summary.IsIngress {
			continue
		}
		inst := strings.TrimSpace(st.Summary.InstanceID)
		rev := st.agentIndex.Revision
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

func (a *app) syncRemoteHostsFromLocalServer() {
	if !a.hasControlBackendFor(localServerID) {
		return
	}
	a.gw.mu.Lock()
	if a.gw.hostsSyncState != 0 {
		a.gw.hostsSyncState = 2 // coalesce concurrent triggers into 1 follow-up sync
		a.gw.mu.Unlock()
		return
	}
	a.gw.hostsSyncState = 1
	a.gw.mu.Unlock()

	go func() {
		defer func() {
			a.gw.mu.Lock()
			rerun := a.gw.hostsSyncState == 2
			a.gw.hostsSyncState = 0
			a.gw.mu.Unlock()
			if rerun {
				a.syncRemoteHostsFromLocalServer()
			}
		}()
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		var out kongproto.HostsListOutput
		if _, err := a.callServerNode(ctx, localServerID, "hosts.list", nil, &out); err == nil {
			a.postHubUIUpdate(func() {
				a.applyHostsListOutput(out)
			})
		}
		var meshOut kongrpc.MeshNodesListOutput
		if _, err := a.callServerNode(ctx, localServerID, "mesh.nodes.list", kongrpc.MeshNodesListInput{StatusOnly: true}, &meshOut); err == nil && len(meshOut.Nodes) > 0 {
			a.postHubUIUpdate(func() {
				a.applyMeshNodesSnapshot(meshOut.Nodes)
				a.invalidateAllWindows()
			})
		}
	}()
}

// applyMeshNodesSnapshot ingests peer summaries from mesh.nodes.list or
// mesh_nodes_changed events and refreshes remote session indices.
func (a *app) applyMeshNodesSnapshot(nodes []kongrpc.MeshNodeSummary) {
	a.applyMeshNodesSnapshotWithOptions(nodes, false)
}

func (a *app) applyMeshNodesSnapshotWithOptions(nodes []kongrpc.MeshNodeSummary, deferAttach bool) {
	if a == nil {
		return
	}
	type peerOnlineTransition struct {
		id        string
		sameEpoch bool
	}
	var wentOffline []string
	var cameOnline []peerOnlineTransition
	var deltaMismatchPeers []string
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
		prevInstanceID := ""
		if st == nil {
			st = &meshNodeState{serverConnState: serverConnState{gen: 1}}
			a.gw.nodes[id] = st
		} else {
			wasConnected = st.connected
			prevInstanceID = strings.TrimSpace(st.Summary.InstanceID)
		}
		nextInstanceID := strings.TrimSpace(summary.InstanceID)
		if nextInstanceID == "" && prevInstanceID != "" {
			// Preserve previously known peer instance ID when a slim status-only
			// summary omits it, so transient status refreshes do not lose epoch identity.
			summary.InstanceID = prevInstanceID
			nextInstanceID = prevInstanceID
		}
		st.Summary = summary
		st.inMesh = true
		if summary.NodeConfig != nil {
			cp := *summary.NodeConfig
			kongrpc.NormalizeNodeConfig(&cp)
			st.NodeConfig = &cp
			if a.gw.nodeConfigs == nil {
				a.gw.nodeConfigs = make(map[string]kongproto.NodeConfig)
			}
			a.gw.nodeConfigs[id] = cp
		}
		if summary.IsIngress {
			a.gw.ingressPresence = hostPresenceView{
				state:      summary.PresenceState,
				reason:     summary.PresenceReason,
				lastSeenMs: summary.LastSeenAtMs,
				dormant:    summary.Dormant,
			}
		} else {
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
			st.presence = hostPresenceView{
				state:      summary.PresenceState,
				reason:     summary.PresenceReason,
				lastSeenMs: summary.LastSeenAtMs,
				dormant:    summary.Dormant,
			}
			st.lastErr = summary.LastError
			if wasConnected && !summary.Online {
				st.gen++
				wentOffline = append(wentOffline, id)
			} else if !wasConnected && summary.Online {
				st.gen++
				sameEpoch := prevInstanceID != "" && nextInstanceID != "" && prevInstanceID == nextInstanceID
				cameOnline = append(cameOnline, peerOnlineTransition{id: id, sameEpoch: sameEpoch})
			}
			switch {
			case summary.AgentIndexUnchanged:
				// Peer index unchanged; keep cached st.agentIndex intact.
			case len(summary.AgentIndexDeltas) > 0:
				cur := st.agentIndex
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
					st.agentIndex = cur
				} else {
					deltaMismatchPeers = append(deltaMismatchPeers, id)
				}
			case len(summary.AgentIndex.Projects) > 0 || len(summary.AgentIndex.Sessions) > 0 || len(summary.AgentIndex.ArchivedSessions) > 0 || summary.AgentIndex.Revision > 0:
				st.agentIndex = qualifyAgentIndex(id, summary.AgentIndex)
				if a.gw.archivedLoaded == nil {
					a.gw.archivedLoaded = make(map[string]bool)
				}
				a.gw.archivedLoaded[id] = len(summary.AgentIndex.ArchivedSessions) > 0
			}
			if a.server.client != nil && nextInstanceID != "" && st.agentIndex.Revision > 0 {
				a.server.client.RecordPeerAgentIndexRevision(id, nextInstanceID, st.agentIndex.Revision)
			}
			if !summary.AgentIndexUnchanged && st.agentIndex.Revision > 0 {
				a.scheduleClientCacheSaveNodeIndex(id, nextInstanceID, st.agentIndex)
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
	for _, id := range deltaMismatchPeers {
		a.resyncAgentIndexAsync(id)
	}
	for _, id := range wentOffline {
		a.onRemoteHostAgentDisconnected(id)
	}
	for _, tr := range cameOnline {
		if deferAttach {
			a.prepareReattachSessionsForServer(tr.id, tr.sameEpoch)
		} else {
			a.reattachDisconnectedSessionsForServer(tr.id, tr.sameEpoch)
		}
		if !deferAttach && a.hasOpenPaneForServer(tr.id) {
			a.ensureModelCatalogsForServerAsync(tr.id)
		}
	}
	if !deferAttach && len(cameOnline) > 0 && !a.isDesktopPlatform() {
		a.mobileRuntime().SyncLiveActivityTokensToAllServers()
	}
}

// applyBootstrapSnapshot ingests server-owned MeshProfile, NodeConfig, Drafts,
// and aggregated MeshNodes returned by server.bootstrap. It defers remote
// session attachment because the caller immediately reconciles attachments in
// one pass via onAgentServerConnected / reconcileAgentServerConnected.
func (a *app) applyBootstrapSnapshot(boot kongrpc.BootstrapOutput) {
	if a == nil {
		return
	}
	if boot.MeshProfile != nil {
		a.applyServerMeshProfileLive(*boot.MeshProfile)
	}
	if boot.NodeConfig != nil {
		hid := strings.TrimSpace(boot.ServerStatus.HostID)
		a.storeNodeConfig(hid, *boot.NodeConfig)
		a.prefs.Interface.FavoriteModels = slices.Clone(boot.NodeConfig.Integrations.FavoriteModels)
		if a.isDesktopPlatform() {
			a.shell().ApplyLocalNodeOnboarding(*boot.NodeConfig)
		}
	}
	if len(boot.MeshNodes) > 0 {
		a.applyMeshNodesSnapshotWithOptions(boot.MeshNodes, true)
	}
	if len(boot.Drafts) > 0 {
		a.applyServerDraftsSnapshot(localServerID, boot.Drafts)
	}
}

func isMeshNodeConfirmedOffline(id string, st *meshNodeState) bool {
	if st == nil || st.Summary.IsIngress {
		return false
	}
	sid := normalizeServerID(id)
	if sid == "" || sid == localServerID {
		return false
	}
	if st.connected || st.connecting || st.installing {
		return false
	}
	if st.presence.state == kongproto.NodePresenceRestarting {
		return false
	}
	if st.record.Disabled || st.authFailed || st.record.AuthFailed {
		return true
	}
	return st.presence.dormant || kongproto.IsDormantPresenceState(st.presence.state)
}

func (a *app) isRemoteHostConfirmedOffline(serverID string) bool {
	if a == nil {
		return false
	}
	sid := normalizeServerID(serverID)
	if sid == "" || sid == localServerID {
		return false
	}
	a.gw.mu.RLock()
	st := a.gw.nodes[sid]
	offline := isMeshNodeConfirmedOffline(sid, st)
	a.gw.mu.RUnlock()
	return offline
}

func (a *app) confirmedOfflineRemoteHostsHash() uint64 {
	if a == nil {
		return 0
	}
	var out uint64
	a.gw.mu.RLock()
	for id, st := range a.gw.nodes {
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
	a.gw.mu.RUnlock()
	return out
}
