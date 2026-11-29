package main

import (
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"strings"
	"time"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

// handleMeshNodeEvent applies a peer-attributed event forwarded by the single
// ingress Kong Server's PeerHub (`ev.NodeID == serverID`).
func (a *app) handleMeshNodeEvent(serverID string, ev kongrpc.SequencedEvent) {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		return
	}
	needRedraw := true
	switch ev.Type {
	case "agent_index_changed":
		var snap agentproto.IndexSnapshot
		if json.Unmarshal(ev.Data, &snap) == nil {
			a.recordServerAgentIndex(sid, snap)
			if st := a.settingsDeferred.remoteDevices[sid]; st != nil && len(snap.Profiles) > 0 {
				st.profiles = snap.Profiles
				st.extCatalogState.profilesLoaded = true
			}
			a.syncAgentAttachments()
		}
	case "agent_index_delta":
		var delta agentproto.IndexDelta
		if json.Unmarshal(ev.Data, &delta) == nil {
			qDelta := qualifyAgentIndexDelta(sid, delta)
			var applied, stale, profilesReplaced bool
			var appliedProfiles []agentproto.ExecutionProfile
			var appliedSnap agentproto.IndexSnapshot
			var appliedInst string
			a.gw.mu.Lock()
			st := a.gw.nodes[sid]
			if st == nil {
				st = &meshNodeState{serverConnState: serverConnState{gen: 1, connected: true}}
				a.gw.nodes[sid] = st
			}
			if qDelta.Revision > 0 && (qDelta.Revision < st.agentIndex.Revision || (qDelta.Revision == st.agentIndex.Revision && !agentproto.IndexDeltaHasChanges(qDelta))) {
				stale = true
			} else if next, ok := agentproto.ApplyIndexDelta(st.agentIndex, qDelta); ok {
				st.agentIndex = next
				applied = true
				appliedSnap = next
				appliedInst = strings.TrimSpace(st.Summary.InstanceID)
				profilesReplaced = qDelta.ProfilesReplaced
				if profilesReplaced {
					appliedProfiles = next.Profiles
				}
				if a.server.client != nil && next.Revision > 0 && appliedInst != "" {
					a.server.client.RecordPeerAgentIndexRevision(sid, appliedInst, next.Revision)
				}
			}
			a.gw.mu.Unlock()
			switch {
			case stale:
				needRedraw = false
			case applied:
				if profilesReplaced {
					if st := a.settingsDeferred.remoteDevices[sid]; st != nil {
						st.profiles = appliedProfiles
						st.extCatalogState.profilesLoaded = true
					}
				}
				if appliedSnap.Revision > 0 {
					a.scheduleClientCacheSaveNodeIndex(sid, appliedInst, appliedSnap)
				}
				a.rebuildMergedAgentIndex()
				a.pruneStaleBlockSessions()
				a.syncAgentAttachments()
			default:
				needRedraw = false
				a.resyncAgentIndexAsync(sid)
			}
		}
	case "agent_title_event":
		var tev agentproto.TitleEvent
		if json.Unmarshal(ev.Data, &tev) == nil {
			a.handleAgentTitleEvent(tev)
		}
	case "agent_scheduled_tasks_changed":
		needRedraw = a.handleScheduledTasksServerEvent(sid, ev.Data)
	case "device_state_changed":
		a.subsystems.simDevices.HandleStateChangedEvent(sid, ev.Data)
	case "agent_session_event":
		var sev agentproto.SessionEvent
		if json.Unmarshal(ev.Data, &sev) == nil {
			q := qualifyAgentSessionEvent(sid, sev)
			a.applyAgentSessionEvent(q)
			needRedraw = a.agentSessionEventRequiresRedraw(q)
		}
	case "agent_session_events_batch":
		var batch []agentproto.SessionEvent
		if json.Unmarshal(ev.Data, &batch) == nil {
			for i := range batch {
				batch[i] = qualifyAgentSessionEvent(sid, batch[i])
			}
			_, needRedraw = a.applyAgentReplayedEvents(batch)
		}
	case "agent/swarmBoardDelta":
		var notif AgentSwarmBoardDeltaNotification
		if json.Unmarshal(ev.Data, &notif) == nil && notif.SessionID != "" {
			q := qualifyAgentSwarmDeltaNotification(sid, notif)
			a.applyAgentSwarmBoardDelta(q.SessionID, q.Delta)
		}
	case "worktree_setup_changed":
		var wEv struct {
			SessionID string                            `json:"session_id"`
			Snapshot  *agentproto.WorktreeSetupSnapshot `json:"snapshot"`
		}
		if json.Unmarshal(ev.Data, &wEv) == nil && strings.TrimSpace(wEv.SessionID) != "" {
			a.setAgentWorktreeSetupSnapshot(qualifyServerEntityID(sid, wEv.SessionID), wEv.Snapshot)
		}
	case "terminal_index_changed":
		var payload struct {
			Terminals []kongproto.SessionInfo `json:"terminals"`
		}
		if json.Unmarshal(ev.Data, &payload) == nil {
			a.applyRemoteTerminalSessionIndex(sid, payload.Terminals)
		}
	case "terminal_event":
		var tev kongproto.Event
		if json.Unmarshal(ev.Data, &tev) == nil {
			tev.TerminalID = qualifyServerEntityID(sid, tev.TerminalID)
			a.handleTerminalEvent(tev)
		}
	case "usage_settings_changed":
		var st kongproto.UsageSettings
		if json.Unmarshal(ev.Data, &st) == nil {
			a.usage.ApplySettingsEvent(sid, st)
		}
	case "account_rate_limits_updated":
		var lim kongproto.ProviderAccountLimits
		if json.Unmarshal(ev.Data, &lim) == nil {
			a.usage.ApplyRateLimitsEvent(sid, lim)
		}
	case "provider_status_changed":
		var snap agentproto.ProviderStatusSnapshot
		if json.Unmarshal(ev.Data, &snap) == nil {
			a.applyProviderStatusSnapshot(sid, snap)
		}
	case "provider_binary_changed":
		var bin agentproto.ProviderBinaryState
		if json.Unmarshal(ev.Data, &bin) == nil && bin.Driver != "" {
			if bin.Driver != agentproto.EngineCodex && bin.Driver != agentproto.EngineAntigravity {
				a.mirrorRemoteExternalCLIBinary(sid, bin)
			}
		}
		needRedraw = a.handleRemoteDeviceSettingsEvent(sid, ev) || bin.Driver != ""
	case "extensions_changed":
		a.invalidateAgentSkillsForServer(sid)
		needRedraw = a.handleRemoteDeviceSettingsEvent(sid, ev)
	case "draft_changed":
		a.handleServerDraftChangedEvent(sid, ev.Data)
	case "session_overlay_updated":
		a.handleServerOverlayUpdatedEvent(sid, ev.Data)
	case "node_config_changed":
		var nc kongproto.NodeConfig
		if json.Unmarshal(ev.Data, &nc) == nil {
			a.storeNodeConfig(sid, nc)
		}
	default:
		needRedraw = a.handleRemoteDeviceSettingsEvent(sid, ev)
	}
	if needRedraw {
		a.invalidateAllWindows()
	}
}

func (a *app) resolveBootstrapAgentIndex(boot kongrpc.BootstrapOutput) agentproto.IndexSnapshot {
	if boot.AgentIndexUnchanged {
		a.gw.mu.RLock()
		cached := a.gw.localAgentIndex
		a.gw.mu.RUnlock()
		return cached
	}
	if len(boot.AgentIndexDeltas) > 0 {
		a.gw.mu.RLock()
		cur := a.gw.localAgentIndex
		a.gw.mu.RUnlock()
		appliedAll := cur.Revision > 0
		if appliedAll {
			for _, d := range boot.AgentIndexDeltas {
				next, ok := agentproto.ApplyIndexDelta(cur, d)
				if !ok {
					appliedAll = false
					break
				}
				cur = next
			}
		}
		if appliedAll {
			return cur
		}
		a.resyncAgentIndexAsync(localServerID)
		return cur
	}
	a.markArchivedSessionsStale(localServerID, len(boot.AgentIndex.ArchivedSessions) > 0)
	return boot.AgentIndex
}

func (a *app) markArchivedSessionsStale(serverID string, loaded bool) {
	if a == nil {
		return
	}
	sid := normalizeServerID(serverID)
	a.gw.mu.Lock()
	if a.gw.archivedLoaded == nil {
		a.gw.archivedLoaded = make(map[string]bool)
	}
	if a.gw.archivedLoading == nil {
		a.gw.archivedLoading = make(map[string]bool)
	}
	a.gw.archivedLoaded[sid] = loaded
	a.gw.archivedLoading[sid] = false
	a.gw.mu.Unlock()
}

func (a *app) ensureArchivedSessionsLoadedAsync(serverID string) {
	if a == nil {
		return
	}
	sid := normalizeServerID(serverID)
	if !a.hasControlBackendFor(sid) {
		return
	}
	a.gw.mu.Lock()
	if a.gw.archivedLoaded == nil {
		a.gw.archivedLoaded = make(map[string]bool)
	}
	if a.gw.archivedLoading == nil {
		a.gw.archivedLoading = make(map[string]bool)
	}
	if a.gw.archivedLoaded[sid] || a.gw.archivedLoading[sid] {
		a.gw.mu.Unlock()
		return
	}
	a.gw.archivedLoading[sid] = true
	a.gw.mu.Unlock()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var out struct {
			Revision         uint64               `json:"revision"`
			ArchivedSessions []agentproto.Session `json:"archived_sessions"`
		}
		_, err := a.callServerNode(ctx, sid, "agent.index.archived.list", nil, &out)
		a.postHubUIUpdate(func() {
			a.gw.mu.Lock()
			if a.gw.archivedLoading != nil {
				a.gw.archivedLoading[sid] = false
			}
			if err != nil {
				a.gw.mu.Unlock()
				return
			}
			if a.gw.archivedLoaded == nil {
				a.gw.archivedLoaded = make(map[string]bool)
			}
			a.gw.archivedLoaded[sid] = true
			if sid == localServerID {
				a.gw.localAgentIndex.ArchivedSessions = out.ArchivedSessions
			} else {
				st := a.ensureGatewayNodeLocked(sid)
				qualified := make([]agentproto.Session, len(out.ArchivedSessions))
				for i, s := range out.ArchivedSessions {
					qualified[i] = qualifyAgentSessionStruct(sid, s)
				}
				st.agentIndex.ArchivedSessions = qualified
			}
			a.gw.mu.Unlock()
			a.rebuildMergedAgentIndex()
			a.invalidateAllWindows()
		})
	}()
}
