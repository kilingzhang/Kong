package chat

import (
	"kong/internal/ui/kit"
	"kong/internal/client/gateway"
	"context"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"slices"
	"sort"
	"strings"
	"time"
)

// AgentSwarmBoardDeltaNotification matches kongd's dirty-checked cursor-paged `agent/swarmBoardDelta` event frame.
type AgentSwarmBoardDeltaNotification = agentchat.SwarmBoardDeltaNotification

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
type agentSwarmBoardView = agentchat.SwarmBoardView

func (a *Controller) ApplyAgentSchedulerEvent(sv *SessionView, ev agentproto.SessionEvent) {
	if sv == nil || ev.SchedulerEvent == nil {
		return
	}
	meta := *ev.SchedulerEvent
	sv.Sched.SchedulerEvents = append(sv.Sched.SchedulerEvents, meta)

	// Keep live Orchestrator phase and soft-gate banner synced with backend scheduler events.
	switch strings.ToLower(strings.TrimSpace(meta.EventKind)) {
	case "soft_gate":
		_, notice := a.Host.ResolveSchedulerEventCopy(a.Host.Msg(), &meta, meta.Title, meta.Detail)
		if notice == "" {
			notice = a.Host.Msg().SchedOrcSoftGateBanner()
		}
		sv.Sched.OrchestratorSoftGateNotice = notice
	case "phase_handoff", "two_failure_escalation", "scoped_edit_promote", "hot_promote":
		if strings.TrimSpace(meta.ToPhase) != "" {
			if sv.Orchestrator != nil {
				cp := sv.Orchestrator.Clone()
				cp.Phase = strings.TrimSpace(meta.ToPhase)
				if strings.EqualFold(cp.Phase, "execute") && strings.TrimSpace(meta.Detail) != "" && strings.TrimSpace(cp.ActivePlan) == "" {
					cp.ActivePlan = strings.TrimSpace(meta.Detail)
				}
				sv.Orchestrator = cp
			}
			if !strings.EqualFold(strings.TrimSpace(meta.ToPhase), "execute") {
				sv.Sched.OrchestratorSoftGateNotice = ""
			}
		}
		if strings.TrimSpace(ev.SessionID) != "" {
			a.Host.MaybeAutoOpenOrchestratorSplit(ev.SessionID)
		}
	case "orchestrator_disabled":
		sv.Orchestrator = nil
		sv.Sched.OrchestratorSoftGateNotice = ""
	}

	itemID := strings.TrimSpace(ev.ItemID)
	if itemID == "" {
		a.State.LocalOptimistic++
		itemID = "sched-evt-" + time.Now().Format("150405.000")
	}
	if existing := sv.LookupRenderItem(ev.TurnID, itemID); existing != nil {
		existing.SchedulerEvent = &meta
		existing.Text = meta.Title
		existing.Output = meta.Detail
		existing.Completed = true
		existing.Status = "completed"
		sv.ContentSeq++
		return
	}
	turnID := strings.TrimSpace(ev.TurnID)
	if turnID == "" {
		turnID = sv.ActiveTurnID
	}
	ri := &AgentRenderItem{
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
	sv.Items = append(sv.Items, ri)
	sv.IndexRenderItem(ri)
	sv.ContentSeq++
}

func (a *Controller) applyAgentExtensionTimelineEvent(sv *SessionView, ev agentproto.SessionEvent) {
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
		turnID = sv.ActiveTurnID
	}
	if existing := sv.LookupRenderItem(turnID, itemID); existing != nil {
		existing.Text = it.Text
		existing.Status = it.Status
		existing.ArtifactCard = it.ArtifactCard.Clone()
		existing.ExtensionEvent = it.ExtensionEvent.Clone()
		existing.SessionProposal = it.SessionProposal.Clone()
		existing.Completed = true
		sv.ContentSeq++
		return
	}
	ri := &AgentRenderItem{
		ID:              itemID,
		TurnID:          turnID,
		Kind:            it.Kind,
		Source:          it.Source,
		Text:            it.Text,
		Status:          "completed",
		StartedAtMs:     it.StartedAtMs,
		CompletedAtMs:   it.CompletedAtMs,
		Completed:       true,
		ArtifactCard:    it.ArtifactCard.Clone(),
		ExtensionEvent:  it.ExtensionEvent.Clone(),
		SessionProposal: it.SessionProposal.Clone(),
	}
	sv.Items = append(sv.Items, ri)
	sv.IndexRenderItem(ri)
	sv.ContentSeq++

	card := it.ArtifactCard
	if it.Kind != agentproto.TurnItemKindExtensionArtifact || card == nil || a.Host.WindowMinimized() || a.Host.IsBackgrounded() {
		return
	}
	blk := a.findChatBlockForSession(ev.SessionID)
	if blk == nil || !a.Host.InlineArtideckBlockVisible(blk.ID) {
		return
	}
	serverID := a.Host.BlockWorkspaceServerID(blk)
	installed := a.Host.InstalledExtensions()
	if serverID != gateway.LocalServerID {
		if a.Host.HasRemoteDeviceSettings(serverID) {
		installed = a.Host.RemoteInstalledExtensions(serverID)
	}
	}
	a.Host.AutoOpenIncomingArtifact(blk.ID, serverID, *card, installed)
}

func (a *Controller) findChatBlockForSession(sessionID string) *kit.UIBlock {
	if a == nil || a.Host.WorkspaceLayout() == nil || sessionID == "" {
		return nil
	}
	for _, blk := range a.Host.WorkspaceLayout().Blocks {
		if blk != nil && blk.Kind == kit.BlockKindAgentChat && blk.SessionID == sessionID && !blk.Companion {
			return blk
		}
	}
	return nil
}

func (a *Controller) ApplyAgentSwarmBoardDelta(sessionID string, delta agentproto.SwarmBoardDelta) {
	if strings.TrimSpace(sessionID) == "" || strings.TrimSpace(delta.SwarmID) == "" {
		return
	}
	sv := a.State.EnsureSessionView(sessionID)
	if sv.SwarmBoard == nil || sv.SwarmBoard.SwarmID != delta.SwarmID {
		sv.SwarmBoard = &agentSwarmBoardView{
			SwarmID: delta.SwarmID,
		}
		sv.Sched.SwarmDeltaRequestedZero = false
		sv.Sched.SwarmDeltaLastAfterSeq = 0
	}
	vb := sv.SwarmBoard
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
	sv.ContentSeq++
	a.Host.MaybeAutoOpenSwarmBoardSplit(sessionID, delta.SwarmID)
	if vb.HasMore && a.HasAttachedServerForSession(sessionID) {
		a.RequestSwarmBoardDeltaOnce(sessionID, vb.SwarmID, vb.LastSeq)
	}
}

// requestSwarmBoardDeltaOnce fetches one cursor-paged SwarmBoardDelta with single-in-flight
// and monotonic after_seq guards (zero idle polling).
func (a *Controller) RequestSwarmBoardDeltaOnce(sessionID, swarmID string, afterSeq int64) {
	if strings.TrimSpace(sessionID) == "" || strings.TrimSpace(swarmID) == "" {
		return
	}
	sv := a.State.EnsureSessionView(sessionID)
	if sv.Sched.SwarmDeltaInFlight {
		return
	}
	if afterSeq == 0 && sv.Sched.SwarmDeltaRequestedZero {
		return
	}
	if afterSeq > 0 && afterSeq <= sv.Sched.SwarmDeltaLastAfterSeq {
		return
	}
	prevAfterSeq := sv.Sched.SwarmDeltaLastAfterSeq
	prevZero := sv.Sched.SwarmDeltaRequestedZero
	sv.Sched.SwarmDeltaInFlight = true
	if afterSeq == 0 {
		sv.Sched.SwarmDeltaRequestedZero = true
	} else if afterSeq > sv.Sched.SwarmDeltaLastAfterSeq {
		sv.Sched.SwarmDeltaLastAfterSeq = afterSeq
	}
	a.agentSwarmBoardDelta(sessionID, swarmID, afterSeq, func(_ agentproto.SwarmBoardDelta, err error) {
		sv.Sched.SwarmDeltaInFlight = false
		if err != nil {
			sv.Sched.SwarmDeltaLastAfterSeq = prevAfterSeq
			sv.Sched.SwarmDeltaRequestedZero = prevZero
		}
	})
}

func (a *Controller) AgentRunMain(fn func()) {
	a.Host.PostHubUIUpdate(fn)
}

func (a *Controller) AgentProfiles() []agentproto.ExecutionProfile {
	if len(a.State.Profiles) > 0 {
		out := make([]agentproto.ExecutionProfile, len(a.State.Profiles))
		for i, p := range a.State.Profiles {
			out[i] = p.Clone()
		}
		return out
	}
	if len(a.State.Index.Profiles) > 0 {
		out := make([]agentproto.ExecutionProfile, len(a.State.Index.Profiles))
		for i, p := range a.State.Index.Profiles {
			out[i] = p.Clone()
		}
		return out
	}
	return nil
}

func (a *Controller) AgentListProfiles(serverID string, onDone func([]agentproto.ExecutionProfile, error)) {
	sid := strings.TrimSpace(serverID)
	if sid == "" {
		sid = gateway.LocalServerID
	}
	a.gwMgr.EnsureServerReadyForAction(sid)
	gen := a.gwMgr.ServerGenFor(sid)
	a.gwMgr.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var out struct {
			Profiles []agentproto.ExecutionProfile `json:"profiles"`
		}
		_, err := a.gwMgr.CallAgentRPC(ctx, sid, "agent.profile.list", map[string]any{}, &out)
		a.AgentRunMain(func() {
			if a.gwMgr.ServerGenFor(sid) != gen {
				return
			}
			if err == nil {
				if sid == gateway.LocalServerID {
					a.State.Profiles = out.Profiles
				} else {
					a.Host.SetRemoteExecutionProfiles(sid, out.Profiles)
				}
				a.Host.InvalidateAllWindows()
			}
			if onDone != nil {
				onDone(out.Profiles, err)
			}
		})
	})
}

func (a *Controller) AgentUpsertProfile(serverID string, profile agentproto.ExecutionProfile, onDone func(agentproto.ExecutionProfile, error)) {
	sid := strings.TrimSpace(serverID)
	if sid == "" {
		sid = gateway.LocalServerID
	}
	a.gwMgr.EnsureServerReadyForAction(sid)
	gen := a.gwMgr.ServerGenFor(sid)
	a.gwMgr.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var out struct {
			Profile agentproto.ExecutionProfile `json:"profile"`
			Index   *agentproto.IndexSnapshot   `json:"index,omitempty"`
		}
		_, err := a.gwMgr.CallAgentRPC(ctx, sid, "agent.profile.upsert", map[string]any{
			"profile": profile,
		}, &out)
		a.AgentRunMain(func() {
			if a.gwMgr.ServerGenFor(sid) != gen {
				return
			}
			if err == nil {
				if out.Index != nil && len(out.Index.Profiles) > 0 {
					if sid == gateway.LocalServerID {
						a.State.Profiles = out.Index.Profiles
					} else {
					a.Host.SetRemoteExecutionProfiles(sid, out.Index.Profiles)
				}
				}
				a.gwMgr.RecordMutationAgentIndex(sid, out.Index)
				a.Host.InvalidateAllWindows()
			}
			if onDone != nil {
				onDone(out.Profile, err)
			}
		})
	})
}

func (a *Controller) agentGoalPause(sessionID, reason string, onDone func(AgentGoalActionResult, error)) {
	sid, _ := kit.SplitServerEntityID(sessionID)
	a.gwMgr.EnsureServerReadyForAction(sid)
	gen := a.gwMgr.ServerGenFor(sid)
	a.gwMgr.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		var out AgentGoalActionResult
		_, err := a.gwMgr.CallAgentRPC(ctx, sid, "agent.goal.pause", map[string]any{
			"session_id": sessionID,
			"reason":     reason,
		}, &out)
		a.AgentRunMain(func() {
			if a.gwMgr.ServerGenFor(sid) != gen {
				return
			}
			if err == nil {
				sv := a.State.EnsureSessionView(sessionID)
				sv.Goal = out.Goal.Clone()
				a.Host.InvalidateAllWindows()
			}
			if onDone != nil {
				onDone(out, err)
			}
		})
	})
}

func (a *Controller) agentGoalResume(sessionID string, maxTurns int, maxTokens int64, minutes int, startTurn bool, onDone func(AgentGoalActionResult, error)) {
	sid, _ := kit.SplitServerEntityID(sessionID)
	a.gwMgr.EnsureServerReadyForAction(sid)
	gen := a.gwMgr.ServerGenFor(sid)
	a.gwMgr.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var out AgentGoalActionResult
		_, err := a.gwMgr.CallAgentRPC(ctx, sid, "agent.goal.resume", map[string]any{
			"session_id": sessionID,
			"max_turns":  maxTurns,
			"max_tokens": maxTokens,
			"minutes":    minutes,
			"start_turn": startTurn,
		}, &out)
		a.AgentRunMain(func() {
			if a.gwMgr.ServerGenFor(sid) != gen {
				return
			}
			if err == nil {
				sv := a.State.EnsureSessionView(sessionID)
				sv.Goal = out.Goal.Clone()
				a.Host.InvalidateAllWindows()
			}
			if onDone != nil {
				onDone(out, err)
			}
		})
	})
}

func (a *Controller) agentGoalClear(sessionID string, onDone func(AgentGoalActionResult, error)) {
	sid, _ := kit.SplitServerEntityID(sessionID)
	a.gwMgr.EnsureServerReadyForAction(sid)
	gen := a.gwMgr.ServerGenFor(sid)
	a.gwMgr.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		var out AgentGoalActionResult
		_, err := a.gwMgr.CallAgentRPC(ctx, sid, "agent.goal.clear", map[string]any{"session_id": sessionID}, &out)
		a.AgentRunMain(func() {
			if a.gwMgr.ServerGenFor(sid) != gen {
				return
			}
			if err == nil {
				sv := a.State.EnsureSessionView(sessionID)
				sv.Goal = nil
				a.Host.InvalidateAllWindows()
			}
			if onDone != nil {
				onDone(out, err)
			}
		})
	})
}

func (a *Controller) agentOrchestratorEnable(sessionID, plannerSlot, executorSlot string, onDone func(AgentOrchestratorStatusResult, error)) {
	sid, _ := kit.SplitServerEntityID(sessionID)
	a.gwMgr.EnsureServerReadyForAction(sid)
	gen := a.gwMgr.ServerGenFor(sid)
	a.gwMgr.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		var out AgentOrchestratorStatusResult
		_, err := a.gwMgr.CallAgentRPC(ctx, sid, "agent.orchestrator.enable", map[string]any{
			"session_id":    sessionID,
			"planner_slot":  plannerSlot,
			"executor_slot": executorSlot,
		}, &out)
		a.AgentRunMain(func() {
			if sid == gateway.LocalServerID && a.gwMgr.ServerGenFor(sid) != gen {
				return
			}
			if err == nil {
				sv := a.State.EnsureSessionView(sessionID)
				sv.Orchestrator = out.Orchestrator.Clone()
				sv.Sched.OrchestratorSoftGateNotice = out.SoftGateNotice
				sv.ContentSeq++
				a.Host.InvalidateAllWindows()
			}
			if onDone != nil {
				onDone(out, err)
			}
		})
	})
}

func (a *Controller) agentOrchestratorDisable(sessionID string, onDone func(AgentOrchestratorStatusResult, error)) {
	sid, _ := kit.SplitServerEntityID(sessionID)
	a.gwMgr.EnsureServerReadyForAction(sid)
	gen := a.gwMgr.ServerGenFor(sid)
	a.gwMgr.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		var out AgentOrchestratorStatusResult
		_, err := a.gwMgr.CallAgentRPC(ctx, sid, "agent.orchestrator.disable", map[string]any{"session_id": sessionID}, &out)
		a.AgentRunMain(func() {
			if a.gwMgr.ServerGenFor(sid) != gen {
				return
			}
			if err == nil {
				sv := a.State.EnsureSessionView(sessionID)
				sv.Orchestrator = out.Orchestrator.Clone()
				sv.Sched.OrchestratorSoftGateNotice = ""
				sv.ContentSeq++
				a.Host.InvalidateAllWindows()
			}
			if onDone != nil {
				onDone(out, err)
			}
		})
	})
}

func (a *Controller) agentOrchestratorForceReview(sessionID string, onDone func(AgentOrchestratorStatusResult, error)) {
	sid, _ := kit.SplitServerEntityID(sessionID)
	a.gwMgr.EnsureServerReadyForAction(sid)
	gen := a.gwMgr.ServerGenFor(sid)
	a.gwMgr.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		var out AgentOrchestratorStatusResult
		_, err := a.gwMgr.CallAgentRPC(ctx, sid, "agent.orchestrator.force_review", map[string]any{"session_id": sessionID}, &out)
		a.AgentRunMain(func() {
			if a.gwMgr.ServerGenFor(sid) != gen {
				return
			}
			if err == nil {
				sv := a.State.EnsureSessionView(sessionID)
				sv.Orchestrator = out.Orchestrator.Clone()
				sv.Sched.OrchestratorSoftGateNotice = out.SoftGateNotice
				sv.ContentSeq++
				a.Host.InvalidateAllWindows()
			}
			if onDone != nil {
				onDone(out, err)
			}
		})
	})
}

func (a *Controller) AgentSwarmStart(sessionID, goalText, mode string, onDone func(AgentSwarmStartResult, error)) {
	sid, _ := kit.SplitServerEntityID(sessionID)
	a.gwMgr.EnsureServerReadyForAction(sid)
	gen := a.gwMgr.ServerGenFor(sid)
	a.gwMgr.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var out AgentSwarmStartResult
		_, err := a.gwMgr.CallAgentRPC(ctx, sid, "agent.swarm.start", map[string]any{
			"session_id": sessionID,
			"goal":       goalText,
			"mode":       mode,
		}, &out)
		a.AgentRunMain(func() {
			if a.gwMgr.ServerGenFor(sid) != gen {
				return
			}
			if err == nil {
				a.ApplyAgentSwarmBoardDelta(sessionID, out.Delta)
				a.Host.InvalidateAllWindows()
			}
			if onDone != nil {
				onDone(out, err)
			}
		})
	})
}

func (a *Controller) agentSwarmStop(sessionID string, onDone func(error)) {
	sid, _ := kit.SplitServerEntityID(sessionID)
	a.gwMgr.EnsureServerReadyForAction(sid)
	gen := a.gwMgr.ServerGenFor(sid)
	a.gwMgr.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_, err := a.gwMgr.CallAgentRPC(ctx, sid, "agent.swarm.stop", map[string]any{"session_id": sessionID}, nil)
		a.AgentRunMain(func() {
			if a.gwMgr.ServerGenFor(sid) != gen {
				return
			}
			if err == nil {
				a.Host.InvalidateAllWindows()
			}
			if onDone != nil {
				onDone(err)
			}
		})
	})
}

func (a *Controller) agentSwarmSetMode(sessionID, mode string, onDone func(AgentSwarmManageResult, error)) {
	sid, _ := kit.SplitServerEntityID(sessionID)
	a.gwMgr.EnsureServerReadyForAction(sid)
	gen := a.gwMgr.ServerGenFor(sid)
	a.gwMgr.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		var out AgentSwarmManageResult
		_, err := a.gwMgr.CallAgentRPC(ctx, sid, "agent.swarm.mode", map[string]any{
			"session_id": sessionID,
			"mode":       mode,
		}, &out)
		a.AgentRunMain(func() {
			if a.gwMgr.ServerGenFor(sid) != gen {
				return
			}
			if err == nil {
				a.Host.InvalidateAllWindows()
			}
			if onDone != nil {
				onDone(out, err)
			}
		})
	})
}

func (a *Controller) agentSwarmBoardDelta(sessionID, swarmID string, afterSeq int64, onDone func(agentproto.SwarmBoardDelta, error)) {
	sid, _ := kit.SplitServerEntityID(sessionID)
	a.gwMgr.EnsureServerReadyForAction(sid)
	gen := a.gwMgr.ServerGenFor(sid)
	a.gwMgr.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var out agentproto.SwarmBoardDelta
		_, err := a.gwMgr.CallAgentRPC(ctx, sid, "agent.swarm.board.delta", map[string]any{
			"session_id": sessionID,
			"swarm_id":   swarmID,
			"after_seq":  afterSeq,
		}, &out)
		a.AgentRunMain(func() {
			if a.gwMgr.ServerGenFor(sid) != gen {
				return
			}
			if err == nil && sessionID != "" {
				a.ApplyAgentSwarmBoardDelta(sessionID, out)
				a.Host.InvalidateAllWindows()
			}
			if onDone != nil {
				onDone(out, err)
			}
		})
	})
}

func (a *Controller) agentSwarmPost(sessionID, text string, onDone func(AgentSwarmPostResult, error)) {
	sid, _ := kit.SplitServerEntityID(sessionID)
	a.gwMgr.EnsureServerReadyForAction(sid)
	gen := a.gwMgr.ServerGenFor(sid)
	a.gwMgr.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		var out AgentSwarmPostResult
		_, err := a.gwMgr.CallAgentRPC(ctx, sid, "agent.swarm.post", map[string]any{
			"session_id": sessionID,
			"text":       text,
		}, &out)
		a.AgentRunMain(func() {
			if a.gwMgr.ServerGenFor(sid) != gen {
				return
			}
			if err == nil {
				a.Host.InvalidateAllWindows()
			}
			if onDone != nil {
				onDone(out, err)
			}
		})
	})
}

func (a *Controller) agentSwarmMemberKill(sessionID, name string, onDone func(AgentSwarmManageResult, error)) {
	sid, _ := kit.SplitServerEntityID(sessionID)
	a.gwMgr.EnsureServerReadyForAction(sid)
	gen := a.gwMgr.ServerGenFor(sid)
	a.gwMgr.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		var out AgentSwarmManageResult
		_, err := a.gwMgr.CallAgentRPC(ctx, sid, "agent.swarm.member.kill", map[string]any{
			"session_id": sessionID,
			"name":       name,
		}, &out)
		a.AgentRunMain(func() {
			if a.gwMgr.ServerGenFor(sid) != gen {
				return
			}
			if err == nil {
				a.Host.InvalidateAllWindows()
			}
			if onDone != nil {
				onDone(out, err)
			}
		})
	})
}

func (a *Controller) agentSwarmMemberModel(sessionID, name, profileID, model, effort string, onDone func(AgentSwarmManageResult, error)) {
	sid, _ := kit.SplitServerEntityID(sessionID)
	a.gwMgr.EnsureServerReadyForAction(sid)
	gen := a.gwMgr.ServerGenFor(sid)
	a.gwMgr.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		var out AgentSwarmManageResult
		_, err := a.gwMgr.CallAgentRPC(ctx, sid, "agent.swarm.member.model", map[string]any{
			"session_id": sessionID,
			"name":       name,
			"profile":    profileID,
			"model":      model,
			"effort":     effort,
		}, &out)
		a.AgentRunMain(func() {
			if a.gwMgr.ServerGenFor(sid) != gen {
				return
			}
			if err == nil {
				a.Host.InvalidateAllWindows()
			}
			if onDone != nil {
				onDone(out, err)
			}
		})
	})
}

func (a *Controller) TriggerOrchestratorEnable(sessionID string, sv *SessionView, plannerSlot, executorSlot string) {
	if strings.TrimSpace(plannerSlot) == "" {
		plannerSlot = agentproto.ProfileSlotPlanner
	}
	if strings.TrimSpace(executorSlot) == "" {
		executorSlot = agentproto.ProfileSlotExecutor
	}
	if sv != nil {
		phase := "plan"
		if sv.Orchestrator != nil && sv.Orchestrator.Enabled && strings.TrimSpace(sv.Orchestrator.Phase) != "" {
			phase = sv.Orchestrator.Phase
		}
		sv.Orchestrator = &agentproto.OrchestratorState{
			Enabled: true, Phase: phase, PlannerSlot: plannerSlot, ExecutorSlot: executorSlot,
		}
		if !strings.EqualFold(phase, "execute") {
			sv.Sched.OrchestratorSoftGateNotice = ""
		}
		sv.ContentSeq++
		a.Host.InvalidateAllWindows()
	}
	if a.HasAttachedServerForSession(sessionID) {
		a.agentOrchestratorEnable(sessionID, plannerSlot, executorSlot, nil)
	}
}

func (a *Controller) TriggerOrchestratorDisable(sessionID string, sv *SessionView) {
	if sv != nil {
		sv.Orchestrator = nil
		sv.Sched.OrchestratorSoftGateNotice = ""
		sv.ContentSeq++
		a.Host.InvalidateAllWindows()
	}
	if a.HasAttachedServerForSession(sessionID) {
		a.agentOrchestratorDisable(sessionID, nil)
	}
}

func (a *Controller) TriggerOrchestratorForceReview(sessionID string, sv *SessionView) {
	if sv != nil {
		if sv.Orchestrator == nil {
			sv.Orchestrator = &agentproto.OrchestratorState{
				Enabled: true, Phase: "plan_review", PlannerSlot: agentproto.ProfileSlotPlanner, ExecutorSlot: agentproto.ProfileSlotExecutor,
			}
		} else {
			cp := sv.Orchestrator.Clone()
			cp.Phase = "plan_review"
			sv.Orchestrator = cp
		}
		sv.Sched.OrchestratorSoftGateNotice = a.Host.Msg().SchedOrcSoftGateBanner()
		sv.ContentSeq++
		a.Host.InvalidateAllWindows()
	}
	if a.HasAttachedServerForSession(sessionID) {
		a.agentOrchestratorForceReview(sessionID, nil)
	}
}

func (a *Controller) TriggerSwarmSetMode(sessionID, mode string) {
	if strings.ToLower(strings.TrimSpace(mode)) == "strict" {
		mode = "strict"
	} else {
		mode = "adaptive"
	}
	sv := a.State.EnsureSessionView(sessionID)
	if sv.SwarmBoard != nil {
		if sv.SwarmBoard.Plan == nil {
			sv.SwarmBoard.Plan = &agentproto.SwarmPlan{}
		}
		sv.SwarmBoard.Plan.Mode = mode
		sv.ContentSeq++
		a.Host.InvalidateAllWindows()
	}
	if a.HasAttachedServerForSession(sessionID) {
		a.agentSwarmSetMode(sessionID, mode, nil)
	}
}

func (a *Controller) TriggerSwarmStop(sessionID string) {
	sv := a.State.EnsureSessionView(sessionID)
	if sv.SwarmBoard != nil {
		sv.SwarmBoard = nil
		sv.ContentSeq++
	}
	wl := a.Host.EnsureLayout()
	for _, win := range wl.Windows {
		if sb := a.Host.FindSwarmBoardBlockInWindow(win, sessionID); sb != nil {
			wl.CloseBlock(sb.ID)
		}
	}
	a.Host.InvalidateAllWindows()
	if a.HasAttachedServerForSession(sessionID) {
		a.agentSwarmStop(sessionID, nil)
	}
}

func (a *Controller) TriggerSwarmPost(sessionID, text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	if a.HasAttachedServerForSession(sessionID) {
		a.agentSwarmPost(sessionID, text, nil)
		return
	}
	sv := a.State.EnsureSessionView(sessionID)
	if sv.SwarmBoard == nil {
		return
	}
	nextSeq := sv.SwarmBoard.LastSeq + 1
	a.ApplyAgentSwarmBoardDelta(sessionID, agentproto.SwarmBoardDelta{
		SwarmID: sv.SwarmBoard.SwarmID,
		LastSeq: nextSeq,
		Messages: []agentproto.SwarmBoardMessage{{
			Seq: nextSeq, SwarmID: sv.SwarmBoard.SwarmID, Sender: "user", Kind: "message", Text: text, CreatedAtMs: time.Now().UnixMilli(),
		}},
	})
	a.Host.InvalidateAllWindows()
}

func (a *Controller) TriggerSwarmMemberKill(sessionID, name string) {
	sv := a.State.EnsureSessionView(sessionID)
	if sv.SwarmBoard != nil {
		for i := range sv.SwarmBoard.Members {
			if sv.SwarmBoard.Members[i].Name == name {
				sv.SwarmBoard.Members[i].DerivedStatus = "killed"
				break
			}
		}
		sv.ContentSeq++
		a.Host.InvalidateAllWindows()
	}
	if a.HasAttachedServerForSession(sessionID) {
		a.agentSwarmMemberKill(sessionID, name, nil)
	}
}

func (a *Controller) TriggerSwarmMemberModel(sessionID, name, profileID string) {
	sv := a.State.EnsureSessionView(sessionID)
	var picked agentproto.ExecutionProfile
	for _, prof := range a.Host.ExecutionProfilesList() {
		if prof.ID == profileID {
			picked = prof
			break
		}
	}
	if sv.SwarmBoard != nil && picked.ID != "" {
		for i := range sv.SwarmBoard.Members {
			if sv.SwarmBoard.Members[i].Name == name {
				sv.SwarmBoard.Members[i].Profile = picked.Clone()
				break
			}
		}
		sv.ContentSeq++
		a.Host.InvalidateAllWindows()
	}
	if a.HasAttachedServerForSession(sessionID) {
		a.agentSwarmMemberModel(sessionID, name, profileID, picked.Model, picked.Effort, nil)
	}
}
