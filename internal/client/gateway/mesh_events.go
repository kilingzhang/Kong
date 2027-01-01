package gateway

import (
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"kong/internal/pathfmt"
	"reflect"
	"strings"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

// handleMeshNodeEvent applies a peer-attributed event forwarded by the single
// ingress Kong Server's PeerHub (`ev.NodeID == serverID`).
func (g *Manager) HandleMeshNodeEvent(serverID string, ev kongrpc.SequencedEvent) {
	sid := pathfmt.NormalizeServerID(serverID)
	if sid == LocalServerID {
		return
	}
	needRedraw := true
	switch ev.Type {
	case "agent_index_changed":
		var snap agentproto.IndexSnapshot
		if json.Unmarshal(ev.Data, &snap) == nil {
			g.rt.Mu.RLock()
			var prevRev uint64
			if st := g.rt.Nodes[sid]; st != nil {
				prevRev = st.AgentIndex.Revision
			}
			g.rt.Mu.RUnlock()
			if snap.Revision > 0 && snap.Revision < prevRev {
				needRedraw = false
				break
			}
			g.RecordServerAgentIndex(sid, snap)
			g.host.PruneStaleBlockSessions()
			g.host.SyncAgentAttachments()
		} else {
			needRedraw = false
		}
	case "agent_index_delta":
		needRedraw = g.handleMeshIndexDeltaEvent(sid, ev.Data)
	case "agent_title_event":
		var tev agentproto.TitleEvent
		if json.Unmarshal(ev.Data, &tev) == nil {
			g.host.HandleAgentTitleEvent(tev)
		} else {
			needRedraw = false
		}
	case "agent_scheduled_tasks_changed":
		needRedraw = g.host.HandleScheduledTasksServerEvent(sid, ev.Data)
	case "agent_bots_changed", "agent_bot_notice", "agent_bot_device_call", "agent_bot_screen":
		needRedraw = g.host.HandleBotsServerEvent(sid, ev.Type, ev.Data)
	case "agent_room_changed":
		needRedraw = g.host.HandleRoomServerEvent(sid, ev.Data)
	case "agent_issue_changed":
		needRedraw = g.host.HandleIssueServerEvent(sid, ev.Data)
	case "agent_flow_changed", "agent_flow_shelf_changed", "agent_flow_notice":
		needRedraw = g.host.HandleFlowServerEvent(sid, ev.Type, ev.Data)
	case "device_state_changed":
		g.host.HandleDeviceStateChangedEvent(sid, ev.Data)
	case "agent_session_event":
		var sev agentproto.SessionEvent
		if json.Unmarshal(ev.Data, &sev) == nil {
			q := qualifyAgentSessionEvent(sid, sev)
			g.host.ApplyAgentSessionEvent(q)
			needRedraw = g.host.SessionEventRedrawsNow(q)
		} else {
			needRedraw = false
		}
	case "agent_session_events_batch":
		var batch []agentproto.SessionEvent
		if json.Unmarshal(ev.Data, &batch) == nil {
			for i := range batch {
				batch[i] = qualifyAgentSessionEvent(sid, batch[i])
			}
			_, needRedraw = g.host.ApplyAgentReplayedEvents(batch)
		} else {
			needRedraw = false
		}
	case "worktree_setup_changed":
		var wEv struct {
			SessionID string                            `json:"session_id"`
			Snapshot  *agentproto.WorktreeSetupSnapshot `json:"snapshot"`
		}
		if json.Unmarshal(ev.Data, &wEv) == nil && strings.TrimSpace(wEv.SessionID) != "" {
			g.host.SetWorktreeSetupSnapshot(pathfmt.QualifyServerEntityID(sid, wEv.SessionID), wEv.Snapshot)
		} else {
			needRedraw = false
		}
	case "terminal_index_changed":
		var payload struct {
			Terminals []kongproto.SessionInfo `json:"terminals"`
		}
		if json.Unmarshal(ev.Data, &payload) == nil {
			g.ApplyRemoteTerminalSessionIndex(sid, payload.Terminals)
		} else {
			needRedraw = false
		}
	case "terminal_event":
		var tev kongproto.Event
		if json.Unmarshal(ev.Data, &tev) == nil {
			tev.TerminalID = pathfmt.QualifyServerEntityID(sid, tev.TerminalID)
			g.host.HandleTerminalEvent(tev)
		} else {
			needRedraw = false
		}
	case "usage_settings_changed":
		var st kongproto.UsageSettings
		if json.Unmarshal(ev.Data, &st) == nil {
			g.host.ApplyUsageSettingsEvent(sid, st)
		} else {
			needRedraw = false
		}
	case "account_rate_limits_updated":
		var lim kongproto.ProviderAccountLimits
		if json.Unmarshal(ev.Data, &lim) == nil {
			g.host.ApplyUsageRateLimitsEvent(sid, lim)
		} else {
			needRedraw = false
		}
	case "provider_status_changed":
		var snap agentproto.ProviderStatusSnapshot
		if json.Unmarshal(ev.Data, &snap) == nil {
			g.host.ApplyProviderStatusSnapshot(sid, snap)
		} else {
			needRedraw = false
		}
	case "provider_binary_changed":
		var bin agentproto.ProviderBinaryState
		if json.Unmarshal(ev.Data, &bin) == nil && bin.Driver != "" {
			if bin.Driver != agentproto.EngineCodex && bin.Driver != agentproto.EngineAntigravity {
				g.host.MirrorRemoteExternalCLIBinary(sid, bin)
			}
		}
		needRedraw = g.host.HandleRemoteDeviceSettingsEvent(sid, ev) || bin.Driver != ""
	case "draft_changed":
		g.host.HandleServerDraftChangedEvent(sid, ev.Data)
	case "drafts_snapshot":
		var snap struct {
			Drafts map[string]agentproto.ComposerDraft `json:"drafts"`
		}
		if json.Unmarshal(ev.Data, &snap) == nil {
			if snap.Drafts == nil {
				snap.Drafts = make(map[string]agentproto.ComposerDraft)
			}
			g.ApplyServerDraftsSnapshot(sid, snap.Drafts)
			needRedraw = true
		} else {
			needRedraw = false
		}
	case "session_overlay_updated":
		g.HandleServerOverlayUpdatedEvent(sid, ev.Data)
	case "node_config_changed":
		var nc kongproto.NodeConfig
		if json.Unmarshal(ev.Data, &nc) == nil {
			if prev, ok := g.NodeConfigFor(sid); ok && reflect.DeepEqual(prev, nc) {
				needRedraw = false
				break
			}
			g.StoreNodeConfig(sid, nc)
			g.profileSync().NoteServerNodeConfig(sid, nc)
		} else {
			needRedraw = false
		}
	default:
		needRedraw = g.host.HandleRemoteDeviceSettingsEvent(sid, ev)
	}
	if needRedraw {
		g.host.InvalidateAllWindows()
	}
}

func (g *Manager) handleMeshIndexDeltaEvent(sid string, raw json.RawMessage) bool {
	var delta agentproto.IndexDelta
	if json.Unmarshal(raw, &delta) != nil {
		return false
	}
	qDelta := qualifyAgentIndexDelta(sid, delta)
	var applied, stale bool
	var appliedSnap agentproto.IndexSnapshot
	var appliedInst string
	g.rt.Mu.Lock()
	st := g.rt.Nodes[sid]
	if st == nil {
		st = &MeshNodeState{ServerConnState: ServerConnState{Gen: 1, Connected: true}}
		g.rt.Nodes[sid] = st
	}
	if agentproto.IndexDeltaKnown(st.AgentIndex.Revision, qDelta) {
		stale = true
	} else if next, ok := agentproto.ApplyIndexDelta(st.AgentIndex, qDelta); ok {
		st.AgentIndex = next
		applied = true
		appliedSnap = next
		appliedInst = strings.TrimSpace(st.Summary.InstanceID)
	}
	g.rt.Mu.Unlock()
	switch {
	case stale:
		return false
	case applied:
		if appliedSnap.Revision > 0 {
			g.ScheduleClientCacheSaveNodeIndex(sid, appliedInst, appliedSnap)
		}
		g.RebuildMergedAgentIndex()
		g.host.PruneStaleBlockSessions()
		g.host.SyncAgentAttachments()
		return true
	default:
		g.ResyncAgentIndexAsync(sid)
		return false
	}
}

// ResolveBootstrapAgentIndex is the index of the connected server, from what
// its bootstrap carries. sameServer is whether the index held so far came from
// the same server process: each server counts its own revisions, so one held
// from another server says nothing about how new this one is, and is dropped.
func (g *Manager) ResolveBootstrapAgentIndex(boot kongrpc.BootstrapOutput, sameServer bool) agentproto.IndexSnapshot {
	if boot.AgentIndexUnchanged {
		g.rt.Mu.RLock()
		cached := g.rt.LocalAgentIndex
		g.rt.Mu.RUnlock()
		return cached
	}
	if len(boot.AgentIndexDeltas) > 0 {
		g.rt.Mu.RLock()
		cur := g.rt.LocalAgentIndex
		g.rt.Mu.RUnlock()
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
			// The archive loads when it is looked at; what changed in it
			// did not come along.
			g.MarkArchivedSessionsStale(LocalServerID, false)
			return cur
		}
		g.ResyncAgentIndexAsync(LocalServerID)
		return cur
	}
	if !sameServer {
		g.rt.Mu.Lock()
		g.rt.LocalAgentIndex = agentproto.IndexSnapshot{}
		g.rt.Mu.Unlock()
	}
	g.MarkArchivedSessionsStale(LocalServerID, len(boot.AgentIndex.ArchivedSessions) > 0)
	return boot.AgentIndex
}

func (g *Manager) MarkArchivedSessionsStale(serverID string, loaded bool) {
	if g == nil {
		return
	}
	sid := pathfmt.NormalizeServerID(serverID)
	g.rt.Mu.Lock()
	if g.rt.ArchivedLoaded == nil {
		g.rt.ArchivedLoaded = make(map[string]bool)
	}
	if g.rt.ArchivedLoading == nil {
		g.rt.ArchivedLoading = make(map[string]bool)
	}
	g.rt.ArchivedLoaded[sid] = loaded
	g.rt.ArchivedLoading[sid] = false
	g.rt.Mu.Unlock()
}

// ArchivedOf asks a computer for the chats in its archive that belong to an
// owner, named as this client names it: those archived last first and limit at
// most, and how many there are.
func (g *Manager) ArchivedOf(ctx context.Context, serverID string, owner agentproto.SessionOwner, limit int) ([]agentproto.Session, int, error) {
	sid := pathfmt.NormalizeServerID(serverID)
	in := kongproto.AgentArchivedListInput{OwnerKind: owner.Kind, OwnerID: owner.ID, Limit: limit}
	if owner.Kind == agentproto.OwnerSession {
		var home string
		if home, in.OwnerID = pathfmt.SplitServerEntityID(owner.ID); home != sid {
			if in.OwnerDevice = g.DeviceForServer(home); in.OwnerDevice == "" {
				return nil, 0, nil // nothing there can name a computer we cannot
			}
		}
	}
	var out struct {
		Sessions []agentproto.Session `json:"archived_sessions"`
		Total    int                  `json:"total"`
	}
	if err := g.CallServerNode(ctx, sid, "agent.index.archived.list", in, &out); err != nil {
		return nil, 0, err
	}
	if out.Total < len(out.Sessions) {
		return nil, 0, nil // an older Kong there sends its whole archive
	}
	for i, s := range out.Sessions {
		out.Sessions[i] = qualifyAgentSessionStruct(sid, s)
	}
	return g.withChatsInProjects(agentproto.IndexSnapshot{ArchivedSessions: out.Sessions}).ArchivedSessions, out.Total, nil
}

func (g *Manager) EnsureArchivedSessionsLoadedAsync(serverID string) {
	if g == nil {
		return
	}
	sid := pathfmt.NormalizeServerID(serverID)
	if !g.HasControlBackendFor(sid) {
		return
	}
	g.rt.Mu.Lock()
	if g.rt.ArchivedLoaded == nil {
		g.rt.ArchivedLoaded = make(map[string]bool)
	}
	if g.rt.ArchivedLoading == nil {
		g.rt.ArchivedLoading = make(map[string]bool)
	}
	if g.rt.ArchivedLoaded[sid] || g.rt.ArchivedLoading[sid] {
		g.rt.Mu.Unlock()
		return
	}
	g.rt.ArchivedLoading[sid] = true
	g.rt.Mu.Unlock()

	go func() {
		ctx := context.Background()
		var out struct {
			Revision         uint64               `json:"revision"`
			ArchivedSessions []agentproto.Session `json:"archived_sessions"`
		}
		err := g.CallServerNode(ctx, sid, "agent.index.archived.list", nil, &out)
		g.host.PostHubUIUpdate(func() {
			g.rt.Mu.Lock()
			if g.rt.ArchivedLoading != nil {
				g.rt.ArchivedLoading[sid] = false
			}
			if err != nil {
				g.rt.Mu.Unlock()
				return
			}
			if g.rt.ArchivedLoaded == nil {
				g.rt.ArchivedLoaded = make(map[string]bool)
			}
			g.rt.ArchivedLoaded[sid] = true
			if sid == LocalServerID {
				g.rt.LocalAgentIndex.ArchivedSessions = out.ArchivedSessions
			} else {
				st := g.EnsureGatewayNodeLocked(sid)
				qualified := make([]agentproto.Session, len(out.ArchivedSessions))
				for i, s := range out.ArchivedSessions {
					qualified[i] = qualifyAgentSessionStruct(sid, s)
				}
				st.AgentIndex.ArchivedSessions = qualified
			}
			g.rt.Mu.Unlock()
			g.RebuildMergedAgentIndex()
			g.host.InvalidateAllWindows()
		})
	}()
}
