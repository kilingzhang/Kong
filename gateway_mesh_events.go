package main

import (
	"encoding/json"
	"strings"

	"kong/internal/agentsvc"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/termsvc"
	"kong/internal/usagesvc"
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
		var snap agentsvc.IndexSnapshot
		if json.Unmarshal(ev.Data, &snap) == nil {
			a.recordServerAgentIndex(sid, snap)
			if st := a.settings.remoteDevices[sid]; st != nil && len(snap.Profiles) > 0 {
				st.profiles = snap.Profiles
				st.extCatalogState.profilesLoaded = true
			}
			a.syncAgentAttachments()
		}
	case "agent_index_delta":
		var delta agentsvc.IndexDelta
		if json.Unmarshal(ev.Data, &delta) == nil {
			qDelta := qualifyAgentIndexDelta(sid, delta)
			var applied, stale, profilesReplaced bool
			var appliedProfiles []agentsvc.ExecutionProfile
			var appliedSnap agentsvc.IndexSnapshot
			var appliedInst string
			a.gw.mu.Lock()
			st := a.gw.nodes[sid]
			if st == nil {
				st = &meshNodeState{serverConnState: serverConnState{gen: 1, connected: true}}
				a.gw.nodes[sid] = st
			}
			if qDelta.Revision > 0 && (qDelta.Revision < st.agentIndex.Revision || (qDelta.Revision == st.agentIndex.Revision && !agentsvc.IndexDeltaHasChanges(qDelta))) {
				stale = true
			} else if next, ok := agentsvc.ApplyIndexDelta(st.agentIndex, qDelta); ok {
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
					if st := a.settings.remoteDevices[sid]; st != nil {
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
		var tev agentsvc.TitleEvent
		if json.Unmarshal(ev.Data, &tev) == nil {
			a.handleAgentTitleEvent(tev)
		}
	case "agent_scheduled_tasks_changed":
		needRedraw = a.handleScheduledTasksServerEvent(sid, ev.Data)
	case "device_state_changed":
		a.handleDeviceStateChangedEvent(sid, ev.Data)
	case "agent_session_event":
		var sev agentsvc.SessionEvent
		if json.Unmarshal(ev.Data, &sev) == nil {
			q := qualifyAgentSessionEvent(sid, sev)
			a.applyAgentSessionEvent(q)
			needRedraw = a.agentSessionEventRequiresRedraw(q)
		}
	case "agent_session_events_batch":
		var batch []agentsvc.SessionEvent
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
			SessionID string                          `json:"session_id"`
			Snapshot  *agentsvc.WorktreeSetupSnapshot `json:"snapshot"`
		}
		if json.Unmarshal(ev.Data, &wEv) == nil && strings.TrimSpace(wEv.SessionID) != "" {
			a.setAgentWorktreeSetupSnapshot(qualifyServerEntityID(sid, wEv.SessionID), wEv.Snapshot)
		}
	case "terminal_index_changed":
		var payload struct {
			Terminals []termsvc.SessionInfo `json:"terminals"`
		}
		if json.Unmarshal(ev.Data, &payload) == nil {
			a.applyRemoteTerminalSessionIndex(sid, payload.Terminals)
		}
	case "terminal_event":
		var tev termsvc.Event
		if json.Unmarshal(ev.Data, &tev) == nil {
			tev.TerminalID = qualifyServerEntityID(sid, tev.TerminalID)
			a.handleTerminalEvent(tev)
		}
	case "usage_settings_changed":
		var st usagesvc.UsageSettings
		if json.Unmarshal(ev.Data, &st) == nil {
			a.applyUsageSettingsEvent(sid, st)
		}
	case "account_rate_limits_updated":
		var lim usagesvc.ProviderAccountLimits
		if json.Unmarshal(ev.Data, &lim) == nil {
			a.applyUsageRateLimitsEvent(sid, lim)
		}
	case "provider_status_changed":
		var snap agentsvc.ProviderStatusSnapshot
		if json.Unmarshal(ev.Data, &snap) == nil {
			a.applyProviderStatusSnapshot(sid, snap)
		}
	case "provider_binary_changed":
		var bin agentsvc.ProviderBinaryState
		if json.Unmarshal(ev.Data, &bin) == nil && bin.Driver != "" {
			if bin.Driver != agentsvc.EngineCodex && bin.Driver != agentsvc.EngineAntigravity {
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
