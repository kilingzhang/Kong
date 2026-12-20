package chat

import (
	"context"
	"kong/internal/agentproto"
	"kong/internal/client/gateway"
	"kong/internal/ui/kit"
	"strings"
	"time"
)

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
		sv.UpdatePendingBackgroundCommand(existing)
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

func applySessionProposalEvent(sv *SessionView, ev agentproto.SessionEvent) {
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
		existing.SessionProposal = it.SessionProposal.Clone()
		existing.Completed = true
		sv.UpdatePendingBackgroundCommand(existing)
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
		SessionProposal: it.SessionProposal.Clone(),
	}
	sv.Items = append(sv.Items, ri)
	sv.IndexRenderItem(ri)
	sv.ContentSeq++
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
		ctx := context.Background()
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
		ctx := context.Background()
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
		ctx := context.Background()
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
		ctx := context.Background()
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
		ctx := context.Background()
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
		ctx := context.Background()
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
		ctx := context.Background()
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
		ctx := context.Background()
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
