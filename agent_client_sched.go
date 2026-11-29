package main

import (
	"context"
	"kong/internal/agentproto"
	orchestratorui "kong/internal/ui/orchestrator"
	"slices"
	"sort"
	"strings"
	"time"
)

// AgentSwarmBoardDeltaNotification matches kongd's dirty-checked cursor-paged `agent/swarmBoardDelta` event frame.
type AgentSwarmBoardDeltaNotification struct {
	SessionID string                     `json:"session_id"`
	Delta     agentproto.SwarmBoardDelta `json:"delta"`
}

// AgentGoalActionResult captures responses from agent.goal.{set,pause,resume,clear,status}.
type AgentGoalActionResult struct {
	Session     agentproto.Session    `json:"session"`
	Goal        *agentproto.GoalState `json:"goal,omitempty"`
	Summary     string                `json:"summary,omitempty"`
	StartPrompt string                `json:"start_prompt,omitempty"`
	TurnID      string                `json:"turn_id,omitempty"`
}

// AgentOrchestratorStatusResult captures responses from agent.orchestrator.{enable,disable,force_review,status}.
type AgentOrchestratorStatusResult struct {
	Session        agentproto.Session            `json:"session"`
	Orchestrator   *agentproto.OrchestratorState `json:"orchestrator,omitempty"`
	SoftGateActive bool                          `json:"soft_gate_active,omitempty"`
	SoftGateNotice string                        `json:"soft_gate_notice,omitempty"`
}

// AgentSwarmStartResult captures responses from agent.swarm.start.
type AgentSwarmStartResult struct {
	SwarmID string                     `json:"swarm_id"`
	Session agentproto.Session         `json:"session"`
	Delta   agentproto.SwarmBoardDelta `json:"delta"`
}

// AgentSwarmManageResult captures responses from agent.swarm.{mode,member.kill,member.model}.
type AgentSwarmManageResult struct {
	Action  string                         `json:"action"`
	SwarmID string                         `json:"swarm_id"`
	Mode    string                         `json:"mode,omitempty"`
	Title   string                         `json:"title,omitempty"`
	Member  *agentproto.SwarmMemberStatus  `json:"member,omitempty"`
	Members []agentproto.SwarmMemberStatus `json:"members,omitempty"`
	Plan    *agentproto.SwarmPlan          `json:"plan,omitempty"`
	Ended   bool                           `json:"ended,omitempty"`
}

// AgentSwarmPostResult captures responses from agent.swarm.post.
type AgentSwarmPostResult struct {
	Message agentproto.SwarmBoardMessage `json:"message"`
	Woken   []string                     `json:"woken,omitempty"`
}

// agentSwarmBoardView tracks incrementally merged cursor-paged Swarm board state for one session.
type agentSwarmBoardView = orchestratorui.SwarmBoardView

func qualifyAgentSwarmDeltaNotification(serverID string, notif AgentSwarmBoardDeltaNotification) AgentSwarmBoardDeltaNotification {
	if serverID == "" || serverID == localServerID {
		return notif
	}
	if notif.SessionID != "" {
		notif.SessionID = qualifyServerEntityID(serverID, notif.SessionID)
	}
	for i := range notif.Delta.Members {
		if notif.Delta.Members[i].SessionID != "" {
			notif.Delta.Members[i].SessionID = qualifyServerEntityID(serverID, notif.Delta.Members[i].SessionID)
		}
	}
	for i := range notif.Delta.Messages {
		if notif.Delta.Messages[i].SenderSessionID != "" {
			notif.Delta.Messages[i].SenderSessionID = qualifyServerEntityID(serverID, notif.Delta.Messages[i].SenderSessionID)
		}
	}
	return notif
}

func (a *app) applyAgentSchedulerEvent(sv *agentSessionView, ev agentproto.SessionEvent) {
	if sv == nil || ev.SchedulerEvent == nil {
		return
	}
	meta := *ev.SchedulerEvent
	sv.schedUI.schedulerEvents = append(sv.schedUI.schedulerEvents, meta)

	// Keep live Orchestrator phase and soft-gate banner synced with backend scheduler events.
	switch strings.ToLower(strings.TrimSpace(meta.EventKind)) {
	case "soft_gate":
		_, notice := orchestratorui.ResolveSchedulerEventCopy(a.msg(), &meta, meta.Title, meta.Detail)
		if notice == "" {
			notice = a.msg().SchedOrcSoftGateBanner()
		}
		sv.schedUI.orchestratorSoftGateNotice = notice
	case "phase_handoff", "two_failure_escalation", "scoped_edit_promote", "hot_promote":
		if strings.TrimSpace(meta.ToPhase) != "" {
			if sv.orchestrator != nil {
				cp := sv.orchestrator.Clone()
				cp.Phase = strings.TrimSpace(meta.ToPhase)
				if strings.EqualFold(cp.Phase, "execute") && strings.TrimSpace(meta.Detail) != "" && strings.TrimSpace(cp.ActivePlan) == "" {
					cp.ActivePlan = strings.TrimSpace(meta.Detail)
				}
				sv.orchestrator = cp
			}
			if !strings.EqualFold(strings.TrimSpace(meta.ToPhase), "execute") {
				sv.schedUI.orchestratorSoftGateNotice = ""
			}
		}
		if strings.TrimSpace(ev.SessionID) != "" {
			a.maybeAutoOpenOrchestratorSplit(ev.SessionID)
		}
	case "orchestrator_disabled":
		sv.orchestrator = nil
		sv.schedUI.orchestratorSoftGateNotice = ""
	}

	itemID := strings.TrimSpace(ev.ItemID)
	if itemID == "" {
		a.agent.localOptimistic++
		itemID = "sched-evt-" + time.Now().Format("150405.000")
	}
	if existing := sv.lookupRenderItem(ev.TurnID, itemID); existing != nil {
		existing.SchedulerEvent = &meta
		existing.Text = meta.Title
		existing.Output = meta.Detail
		existing.Completed = true
		existing.Status = "completed"
		sv.contentSeq++
		return
	}
	turnID := strings.TrimSpace(ev.TurnID)
	if turnID == "" {
		turnID = sv.activeTurnID
	}
	ri := &agentRenderItem{
		ID:             itemID,
		TurnID:         turnID,
		Kind:           "scheduler_event",
		Phase:          meta.ToPhase,
		Text:           meta.Title,
		Output:         meta.Detail,
		Status:         "completed",
		CompletedAtMs:  meta.CreatedAtMs,
		Completed:      true,
		SchedulerEvent: &meta,
	}
	sv.items = append(sv.items, ri)
	sv.indexRenderItem(ri)
	sv.contentSeq++
}

func (a *app) applyAgentExtensionTimelineEvent(sv *agentSessionView, ev agentproto.SessionEvent) {
	if sv == nil || ev.Item == nil {
		return
	}
	it := ev.Item
	itemID := strings.TrimSpace(it.ID)
	if itemID == "" {
		itemID = strings.TrimSpace(ev.ItemID)
	}
	turnID := strings.TrimSpace(ev.TurnID)
	if turnID == "" {
		turnID = sv.activeTurnID
	}
	if existing := sv.lookupRenderItem(turnID, itemID); existing != nil {
		existing.Text = it.Text
		existing.Status = it.Status
		existing.ArtifactCard = it.ArtifactCard.Clone()
		existing.ExtensionEvent = it.ExtensionEvent.Clone()
		existing.Completed = true
		sv.contentSeq++
		return
	}
	ri := &agentRenderItem{
		ID:             itemID,
		TurnID:         turnID,
		Kind:           it.Kind,
		Source:         it.Source,
		Text:           it.Text,
		Status:         "completed",
		StartedAtMs:    it.StartedAtMs,
		CompletedAtMs:  it.CompletedAtMs,
		Completed:      true,
		ArtifactCard:   it.ArtifactCard.Clone(),
		ExtensionEvent: it.ExtensionEvent.Clone(),
	}
	sv.items = append(sv.items, ri)
	sv.indexRenderItem(ri)
	sv.contentSeq++

	card := it.ArtifactCard
	if it.Kind != agentproto.TurnItemKindExtensionArtifact || card == nil || a.winLifecycle.windowMinimized || a.backgrounded {
		return
	}
	blk := a.findChatBlockForSession(ev.SessionID)
	if blk == nil || !a.subsystems.extUI.InlineArtideckBlockVisible(blk.ID) {
		return
	}
	serverID := a.blockWorkspaceServerID(blk)
	installed := a.subsystems.extUI.InstalledExtensions()
	if serverID != localServerID {
		installed = a.remoteDeviceSettings(serverID).extCatalogState.extensions
	}
	a.subsystems.extUI.AutoOpenIncomingArtifact(blk.ID, serverID, *card, installed)
}

func (a *app) findChatBlockForSession(sessionID string) *UIBlock {
	if a == nil || a.layout == nil || sessionID == "" {
		return nil
	}
	for _, blk := range a.layout.Blocks {
		if blk != nil && blk.Kind == blockKindAgentChat && blk.SessionID == sessionID && !blk.Companion {
			return blk
		}
	}
	return nil
}

func (a *app) applyAgentSwarmBoardDelta(sessionID string, delta agentproto.SwarmBoardDelta) {
	if strings.TrimSpace(sessionID) == "" || strings.TrimSpace(delta.SwarmID) == "" {
		return
	}
	sv := a.agent.ensureSessionView(sessionID)
	if sv.schedUI.swarmBoard == nil || sv.schedUI.swarmBoard.SwarmID != delta.SwarmID {
		sv.schedUI.swarmBoard = &agentSwarmBoardView{
			SwarmID: delta.SwarmID,
		}
		sv.schedUI.swarmDeltaRequestedZero = false
		sv.schedUI.swarmDeltaLastAfterSeq = 0
	}
	vb := sv.schedUI.swarmBoard
	if delta.Plan != nil {
		planCopy := *delta.Plan
		planCopy.Tasks = slices.Clone(delta.Plan.Tasks)
		planCopy.Threads = slices.Clone(delta.Plan.Threads)
		vb.Plan = &planCopy
	}
	if delta.Members != nil {
		members := make([]agentproto.SwarmMemberStatus, len(delta.Members))
		for i, m := range delta.Members {
			m.Profile = m.Profile.Clone()
			members[i] = m
		}
		vb.Members = members
	}
	vb.NeedsYouReason = delta.NeedsYouReason
	vb.WaitingOnCoordinator = slices.Clone(delta.WaitingOnCoordinator)
	vb.HasMore = delta.HasMore
	if delta.LastSeq > vb.LastSeq {
		vb.LastSeq = delta.LastSeq
	}
	if len(delta.Messages) > 0 {
		bySeq := make(map[int64]agentproto.SwarmBoardMessage, len(vb.Messages)+len(delta.Messages))
		for _, m := range vb.Messages {
			bySeq[m.Seq] = m
		}
		for _, m := range delta.Messages {
			m.Mentions = slices.Clone(m.Mentions)
			bySeq[m.Seq] = m
			if m.Seq > vb.LastSeq {
				vb.LastSeq = m.Seq
			}
		}
		merged := make([]agentproto.SwarmBoardMessage, 0, len(bySeq))
		for _, m := range bySeq {
			merged = append(merged, m)
		}
		sort.Slice(merged, func(i, j int) bool { return merged[i].Seq < merged[j].Seq })
		vb.Messages = merged
	}
	sv.contentSeq++
	a.maybeAutoOpenSwarmBoardSplit(sessionID, delta.SwarmID)
	if vb.HasMore && a.hasAttachedServerForSession(sessionID) {
		a.requestSwarmBoardDeltaOnce(sessionID, vb.SwarmID, vb.LastSeq)
	}
}

// requestSwarmBoardDeltaOnce fetches one cursor-paged SwarmBoardDelta with single-in-flight
// and monotonic after_seq guards (zero idle polling).
func (a *app) requestSwarmBoardDeltaOnce(sessionID, swarmID string, afterSeq int64) {
	if strings.TrimSpace(sessionID) == "" || strings.TrimSpace(swarmID) == "" {
		return
	}
	sv := a.agent.ensureSessionView(sessionID)
	if sv.schedUI.swarmDeltaInFlight {
		return
	}
	if afterSeq == 0 && sv.schedUI.swarmDeltaRequestedZero {
		return
	}
	if afterSeq > 0 && afterSeq <= sv.schedUI.swarmDeltaLastAfterSeq {
		return
	}
	prevAfterSeq := sv.schedUI.swarmDeltaLastAfterSeq
	prevZero := sv.schedUI.swarmDeltaRequestedZero
	sv.schedUI.swarmDeltaInFlight = true
	if afterSeq == 0 {
		sv.schedUI.swarmDeltaRequestedZero = true
	} else if afterSeq > sv.schedUI.swarmDeltaLastAfterSeq {
		sv.schedUI.swarmDeltaLastAfterSeq = afterSeq
	}
	a.agentSwarmBoardDelta(sessionID, swarmID, afterSeq, func(_ agentproto.SwarmBoardDelta, err error) {
		sv.schedUI.swarmDeltaInFlight = false
		if err != nil {
			sv.schedUI.swarmDeltaLastAfterSeq = prevAfterSeq
			sv.schedUI.swarmDeltaRequestedZero = prevZero
		}
	})
}

func (a *app) agentRunMain(fn func()) {
	a.postHubUIUpdate(fn)
}

func (a *app) agentProfiles() []agentproto.ExecutionProfile {
	if len(a.agent.profiles) > 0 {
		out := make([]agentproto.ExecutionProfile, len(a.agent.profiles))
		for i, p := range a.agent.profiles {
			out[i] = p.Clone()
		}
		return out
	}
	if len(a.agent.index.Profiles) > 0 {
		out := make([]agentproto.ExecutionProfile, len(a.agent.index.Profiles))
		for i, p := range a.agent.index.Profiles {
			out[i] = p.Clone()
		}
		return out
	}
	return nil
}

func (a *app) agentListProfiles(serverID string, onDone func([]agentproto.ExecutionProfile, error)) {
	sid := strings.TrimSpace(serverID)
	if sid == "" {
		sid = localServerID
	}
	a.ensureServerReadyForAction(sid)
	gen := a.serverGenFor(sid)
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var out struct {
			Profiles []agentproto.ExecutionProfile `json:"profiles"`
		}
		_, err := a.callAgentRPC(ctx, sid, "agent.profile.list", map[string]any{}, &out)
		a.agentRunMain(func() {
			if a.serverGenFor(sid) != gen {
				return
			}
			if err == nil {
				if sid == localServerID {
					a.agent.profiles = out.Profiles
				} else if r := a.remoteDeviceSettings(sid); r != nil {
					r.profiles = out.Profiles
					r.extCatalogState.profilesLoaded = true
				}
				a.invalidateAllWindows()
			}
			if onDone != nil {
				onDone(out.Profiles, err)
			}
		})
	})
}

func (a *app) agentUpsertProfile(serverID string, profile agentproto.ExecutionProfile, onDone func(agentproto.ExecutionProfile, error)) {
	sid := strings.TrimSpace(serverID)
	if sid == "" {
		sid = localServerID
	}
	a.ensureServerReadyForAction(sid)
	gen := a.serverGenFor(sid)
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var out struct {
			Profile agentproto.ExecutionProfile `json:"profile"`
			Index   *agentproto.IndexSnapshot   `json:"index,omitempty"`
		}
		_, err := a.callAgentRPC(ctx, sid, "agent.profile.upsert", map[string]any{
			"profile": profile,
		}, &out)
		a.agentRunMain(func() {
			if a.serverGenFor(sid) != gen {
				return
			}
			if err == nil {
				if out.Index != nil && len(out.Index.Profiles) > 0 {
					if sid == localServerID {
						a.agent.profiles = out.Index.Profiles
					} else if r := a.remoteDeviceSettings(sid); r != nil {
						r.profiles = out.Index.Profiles
						r.extCatalogState.profilesLoaded = true
					}
				}
				a.recordMutationAgentIndex(sid, out.Index)
				a.invalidateAllWindows()
			}
			if onDone != nil {
				onDone(out.Profile, err)
			}
		})
	})
}

func (a *app) agentGoalPause(sessionID, reason string, onDone func(AgentGoalActionResult, error)) {
	sid, _ := splitServerEntityID(sessionID)
	a.ensureServerReadyForAction(sid)
	gen := a.serverGenFor(sid)
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		var out AgentGoalActionResult
		_, err := a.callAgentRPC(ctx, sid, "agent.goal.pause", map[string]any{
			"session_id": sessionID,
			"reason":     reason,
		}, &out)
		a.agentRunMain(func() {
			if a.serverGenFor(sid) != gen {
				return
			}
			if err == nil {
				sv := a.agent.ensureSessionView(sessionID)
				sv.goal = out.Goal.Clone()
				a.invalidateAllWindows()
			}
			if onDone != nil {
				onDone(out, err)
			}
		})
	})
}

func (a *app) agentGoalResume(sessionID string, maxTurns int, maxTokens int64, minutes int, startTurn bool, onDone func(AgentGoalActionResult, error)) {
	sid, _ := splitServerEntityID(sessionID)
	a.ensureServerReadyForAction(sid)
	gen := a.serverGenFor(sid)
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var out AgentGoalActionResult
		_, err := a.callAgentRPC(ctx, sid, "agent.goal.resume", map[string]any{
			"session_id": sessionID,
			"max_turns":  maxTurns,
			"max_tokens": maxTokens,
			"minutes":    minutes,
			"start_turn": startTurn,
		}, &out)
		a.agentRunMain(func() {
			if a.serverGenFor(sid) != gen {
				return
			}
			if err == nil {
				sv := a.agent.ensureSessionView(sessionID)
				sv.goal = out.Goal.Clone()
				a.invalidateAllWindows()
			}
			if onDone != nil {
				onDone(out, err)
			}
		})
	})
}

func (a *app) agentGoalClear(sessionID string, onDone func(AgentGoalActionResult, error)) {
	sid, _ := splitServerEntityID(sessionID)
	a.ensureServerReadyForAction(sid)
	gen := a.serverGenFor(sid)
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		var out AgentGoalActionResult
		_, err := a.callAgentRPC(ctx, sid, "agent.goal.clear", map[string]any{"session_id": sessionID}, &out)
		a.agentRunMain(func() {
			if a.serverGenFor(sid) != gen {
				return
			}
			if err == nil {
				sv := a.agent.ensureSessionView(sessionID)
				sv.goal = nil
				a.invalidateAllWindows()
			}
			if onDone != nil {
				onDone(out, err)
			}
		})
	})
}

func (a *app) agentOrchestratorEnable(sessionID, plannerSlot, executorSlot string, onDone func(AgentOrchestratorStatusResult, error)) {
	sid, _ := splitServerEntityID(sessionID)
	a.ensureServerReadyForAction(sid)
	gen := a.serverGenFor(sid)
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		var out AgentOrchestratorStatusResult
		_, err := a.callAgentRPC(ctx, sid, "agent.orchestrator.enable", map[string]any{
			"session_id":    sessionID,
			"planner_slot":  plannerSlot,
			"executor_slot": executorSlot,
		}, &out)
		a.agentRunMain(func() {
			if sid == localServerID && a.serverGenFor(sid) != gen {
				return
			}
			if err == nil {
				sv := a.agent.ensureSessionView(sessionID)
				sv.orchestrator = out.Orchestrator.Clone()
				sv.schedUI.orchestratorSoftGateNotice = out.SoftGateNotice
				sv.contentSeq++
				a.invalidateAllWindows()
			}
			if onDone != nil {
				onDone(out, err)
			}
		})
	})
}

func (a *app) agentOrchestratorDisable(sessionID string, onDone func(AgentOrchestratorStatusResult, error)) {
	sid, _ := splitServerEntityID(sessionID)
	a.ensureServerReadyForAction(sid)
	gen := a.serverGenFor(sid)
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		var out AgentOrchestratorStatusResult
		_, err := a.callAgentRPC(ctx, sid, "agent.orchestrator.disable", map[string]any{"session_id": sessionID}, &out)
		a.agentRunMain(func() {
			if a.serverGenFor(sid) != gen {
				return
			}
			if err == nil {
				sv := a.agent.ensureSessionView(sessionID)
				sv.orchestrator = out.Orchestrator.Clone()
				sv.schedUI.orchestratorSoftGateNotice = ""
				sv.contentSeq++
				a.invalidateAllWindows()
			}
			if onDone != nil {
				onDone(out, err)
			}
		})
	})
}

func (a *app) agentOrchestratorForceReview(sessionID string, onDone func(AgentOrchestratorStatusResult, error)) {
	sid, _ := splitServerEntityID(sessionID)
	a.ensureServerReadyForAction(sid)
	gen := a.serverGenFor(sid)
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		var out AgentOrchestratorStatusResult
		_, err := a.callAgentRPC(ctx, sid, "agent.orchestrator.force_review", map[string]any{"session_id": sessionID}, &out)
		a.agentRunMain(func() {
			if a.serverGenFor(sid) != gen {
				return
			}
			if err == nil {
				sv := a.agent.ensureSessionView(sessionID)
				sv.orchestrator = out.Orchestrator.Clone()
				sv.schedUI.orchestratorSoftGateNotice = out.SoftGateNotice
				sv.contentSeq++
				a.invalidateAllWindows()
			}
			if onDone != nil {
				onDone(out, err)
			}
		})
	})
}

func (a *app) agentSwarmStart(sessionID, goalText, mode string, onDone func(AgentSwarmStartResult, error)) {
	sid, _ := splitServerEntityID(sessionID)
	a.ensureServerReadyForAction(sid)
	gen := a.serverGenFor(sid)
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var out AgentSwarmStartResult
		_, err := a.callAgentRPC(ctx, sid, "agent.swarm.start", map[string]any{
			"session_id": sessionID,
			"goal":       goalText,
			"mode":       mode,
		}, &out)
		a.agentRunMain(func() {
			if a.serverGenFor(sid) != gen {
				return
			}
			if err == nil {
				a.applyAgentSwarmBoardDelta(sessionID, out.Delta)
				a.invalidateAllWindows()
			}
			if onDone != nil {
				onDone(out, err)
			}
		})
	})
}

func (a *app) agentSwarmStop(sessionID string, onDone func(error)) {
	sid, _ := splitServerEntityID(sessionID)
	a.ensureServerReadyForAction(sid)
	gen := a.serverGenFor(sid)
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_, err := a.callAgentRPC(ctx, sid, "agent.swarm.stop", map[string]any{"session_id": sessionID}, nil)
		a.agentRunMain(func() {
			if a.serverGenFor(sid) != gen {
				return
			}
			if err == nil {
				a.invalidateAllWindows()
			}
			if onDone != nil {
				onDone(err)
			}
		})
	})
}

func (a *app) agentSwarmSetMode(sessionID, mode string, onDone func(AgentSwarmManageResult, error)) {
	sid, _ := splitServerEntityID(sessionID)
	a.ensureServerReadyForAction(sid)
	gen := a.serverGenFor(sid)
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		var out AgentSwarmManageResult
		_, err := a.callAgentRPC(ctx, sid, "agent.swarm.mode", map[string]any{
			"session_id": sessionID,
			"mode":       mode,
		}, &out)
		a.agentRunMain(func() {
			if a.serverGenFor(sid) != gen {
				return
			}
			if err == nil {
				a.invalidateAllWindows()
			}
			if onDone != nil {
				onDone(out, err)
			}
		})
	})
}

func (a *app) agentSwarmBoardDelta(sessionID, swarmID string, afterSeq int64, onDone func(agentproto.SwarmBoardDelta, error)) {
	sid, _ := splitServerEntityID(sessionID)
	a.ensureServerReadyForAction(sid)
	gen := a.serverGenFor(sid)
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var out agentproto.SwarmBoardDelta
		_, err := a.callAgentRPC(ctx, sid, "agent.swarm.board.delta", map[string]any{
			"session_id": sessionID,
			"swarm_id":   swarmID,
			"after_seq":  afterSeq,
		}, &out)
		a.agentRunMain(func() {
			if a.serverGenFor(sid) != gen {
				return
			}
			if err == nil && sessionID != "" {
				a.applyAgentSwarmBoardDelta(sessionID, out)
				a.invalidateAllWindows()
			}
			if onDone != nil {
				onDone(out, err)
			}
		})
	})
}

func (a *app) agentSwarmPost(sessionID, text string, onDone func(AgentSwarmPostResult, error)) {
	sid, _ := splitServerEntityID(sessionID)
	a.ensureServerReadyForAction(sid)
	gen := a.serverGenFor(sid)
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		var out AgentSwarmPostResult
		_, err := a.callAgentRPC(ctx, sid, "agent.swarm.post", map[string]any{
			"session_id": sessionID,
			"text":       text,
		}, &out)
		a.agentRunMain(func() {
			if a.serverGenFor(sid) != gen {
				return
			}
			if err == nil {
				a.invalidateAllWindows()
			}
			if onDone != nil {
				onDone(out, err)
			}
		})
	})
}

func (a *app) agentSwarmMemberKill(sessionID, name string, onDone func(AgentSwarmManageResult, error)) {
	sid, _ := splitServerEntityID(sessionID)
	a.ensureServerReadyForAction(sid)
	gen := a.serverGenFor(sid)
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		var out AgentSwarmManageResult
		_, err := a.callAgentRPC(ctx, sid, "agent.swarm.member.kill", map[string]any{
			"session_id": sessionID,
			"name":       name,
		}, &out)
		a.agentRunMain(func() {
			if a.serverGenFor(sid) != gen {
				return
			}
			if err == nil {
				a.invalidateAllWindows()
			}
			if onDone != nil {
				onDone(out, err)
			}
		})
	})
}

func (a *app) agentSwarmMemberModel(sessionID, name, profileID, model, effort string, onDone func(AgentSwarmManageResult, error)) {
	sid, _ := splitServerEntityID(sessionID)
	a.ensureServerReadyForAction(sid)
	gen := a.serverGenFor(sid)
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		var out AgentSwarmManageResult
		_, err := a.callAgentRPC(ctx, sid, "agent.swarm.member.model", map[string]any{
			"session_id": sessionID,
			"name":       name,
			"profile":    profileID,
			"model":      model,
			"effort":     effort,
		}, &out)
		a.agentRunMain(func() {
			if a.serverGenFor(sid) != gen {
				return
			}
			if err == nil {
				a.invalidateAllWindows()
			}
			if onDone != nil {
				onDone(out, err)
			}
		})
	})
}

func (a *app) triggerOrchestratorEnable(sessionID string, sv *agentSessionView, plannerSlot, executorSlot string) {
	if strings.TrimSpace(plannerSlot) == "" {
		plannerSlot = agentproto.ProfileSlotPlanner
	}
	if strings.TrimSpace(executorSlot) == "" {
		executorSlot = agentproto.ProfileSlotExecutor
	}
	if sv != nil {
		phase := "plan"
		if sv.orchestrator != nil && sv.orchestrator.Enabled && strings.TrimSpace(sv.orchestrator.Phase) != "" {
			phase = sv.orchestrator.Phase
		}
		sv.orchestrator = &agentproto.OrchestratorState{
			Enabled: true, Phase: phase, PlannerSlot: plannerSlot, ExecutorSlot: executorSlot,
		}
		if !strings.EqualFold(phase, "execute") {
			sv.schedUI.orchestratorSoftGateNotice = ""
		}
		sv.contentSeq++
		a.invalidateAllWindows()
	}
	if a.hasAttachedServerForSession(sessionID) {
		a.agentOrchestratorEnable(sessionID, plannerSlot, executorSlot, nil)
	}
}

func (a *app) triggerOrchestratorDisable(sessionID string, sv *agentSessionView) {
	if sv != nil {
		sv.orchestrator = nil
		sv.schedUI.orchestratorSoftGateNotice = ""
		sv.contentSeq++
		a.invalidateAllWindows()
	}
	if a.hasAttachedServerForSession(sessionID) {
		a.agentOrchestratorDisable(sessionID, nil)
	}
}

func (a *app) triggerOrchestratorForceReview(sessionID string, sv *agentSessionView) {
	if sv != nil {
		if sv.orchestrator == nil {
			sv.orchestrator = &agentproto.OrchestratorState{
				Enabled: true, Phase: "plan_review", PlannerSlot: agentproto.ProfileSlotPlanner, ExecutorSlot: agentproto.ProfileSlotExecutor,
			}
		} else {
			cp := sv.orchestrator.Clone()
			cp.Phase = "plan_review"
			sv.orchestrator = cp
		}
		sv.schedUI.orchestratorSoftGateNotice = a.msg().SchedOrcSoftGateBanner()
		sv.contentSeq++
		a.invalidateAllWindows()
	}
	if a.hasAttachedServerForSession(sessionID) {
		a.agentOrchestratorForceReview(sessionID, nil)
	}
}

func (a *app) triggerSwarmSetMode(sessionID, mode string) {
	if strings.ToLower(strings.TrimSpace(mode)) == "strict" {
		mode = "strict"
	} else {
		mode = "adaptive"
	}
	sv := a.agent.ensureSessionView(sessionID)
	if sv.schedUI.swarmBoard != nil {
		if sv.schedUI.swarmBoard.Plan == nil {
			sv.schedUI.swarmBoard.Plan = &agentproto.SwarmPlan{}
		}
		sv.schedUI.swarmBoard.Plan.Mode = mode
		sv.contentSeq++
		a.invalidateAllWindows()
	}
	if a.hasAttachedServerForSession(sessionID) {
		a.agentSwarmSetMode(sessionID, mode, nil)
	}
}

func (a *app) triggerSwarmStop(sessionID string) {
	sv := a.agent.ensureSessionView(sessionID)
	if sv.schedUI.swarmBoard != nil {
		sv.schedUI.swarmBoard = nil
		sv.contentSeq++
	}
	wl := a.ensureLayout()
	for _, win := range wl.Windows {
		if sb := a.findSwarmBoardBlockInWindow(win, sessionID); sb != nil {
			wl.closeBlock(sb.ID)
		}
	}
	a.invalidateAllWindows()
	if a.hasAttachedServerForSession(sessionID) {
		a.agentSwarmStop(sessionID, nil)
	}
}

func (a *app) triggerSwarmPost(sessionID, text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	if a.hasAttachedServerForSession(sessionID) {
		a.agentSwarmPost(sessionID, text, nil)
		return
	}
	sv := a.agent.ensureSessionView(sessionID)
	if sv.schedUI.swarmBoard == nil {
		return
	}
	nextSeq := sv.schedUI.swarmBoard.LastSeq + 1
	a.applyAgentSwarmBoardDelta(sessionID, agentproto.SwarmBoardDelta{
		SwarmID: sv.schedUI.swarmBoard.SwarmID,
		LastSeq: nextSeq,
		Messages: []agentproto.SwarmBoardMessage{{
			Seq: nextSeq, SwarmID: sv.schedUI.swarmBoard.SwarmID, Sender: "user", Kind: "message", Text: text, CreatedAtMs: time.Now().UnixMilli(),
		}},
	})
	a.invalidateAllWindows()
}

func (a *app) triggerSwarmMemberKill(sessionID, name string) {
	sv := a.agent.ensureSessionView(sessionID)
	if sv.schedUI.swarmBoard != nil {
		for i := range sv.schedUI.swarmBoard.Members {
			if sv.schedUI.swarmBoard.Members[i].Name == name {
				sv.schedUI.swarmBoard.Members[i].DerivedStatus = "killed"
				break
			}
		}
		sv.contentSeq++
		a.invalidateAllWindows()
	}
	if a.hasAttachedServerForSession(sessionID) {
		a.agentSwarmMemberKill(sessionID, name, nil)
	}
}

func (a *app) triggerSwarmMemberModel(sessionID, name, profileID string) {
	sv := a.agent.ensureSessionView(sessionID)
	var picked agentproto.ExecutionProfile
	for _, prof := range a.settings.ExecutionProfilesList() {
		if prof.ID == profileID {
			picked = prof
			break
		}
	}
	if sv.schedUI.swarmBoard != nil && picked.ID != "" {
		for i := range sv.schedUI.swarmBoard.Members {
			if sv.schedUI.swarmBoard.Members[i].Name == name {
				sv.schedUI.swarmBoard.Members[i].Profile = picked.Clone()
				break
			}
		}
		sv.contentSeq++
		a.invalidateAllWindows()
	}
	if a.hasAttachedServerForSession(sessionID) {
		a.agentSwarmMemberModel(sessionID, name, profileID, picked.Model, picked.Effort, nil)
	}
}
