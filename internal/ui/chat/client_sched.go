package chat

import (
	"context"
	"kong/internal/agentproto"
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

func (a *Controller) ApplyAgentSchedulerEvent(sv *SessionView, ev agentproto.SessionEvent) {
	if sv == nil || ev.SchedulerEvent == nil {
		return
	}
	meta := *ev.SchedulerEvent
	sv.Sched.SchedulerEvents = append(sv.Sched.SchedulerEvents, meta)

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
