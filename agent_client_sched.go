package main

import (
	"context"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"kong/internal/agentsvc"
)

// AgentSwarmBoardDeltaNotification matches kongd's dirty-checked cursor-paged `agent/swarmBoardDelta` event frame.
type AgentSwarmBoardDeltaNotification struct {
	SessionID string                   `json:"session_id"`
	Delta     agentsvc.SwarmBoardDelta `json:"delta"`
}

// AgentGoalActionResult captures responses from agent.goal.{set,pause,resume,clear,status}.
type AgentGoalActionResult struct {
	Session     agentsvc.Session    `json:"session"`
	Goal        *agentsvc.GoalState `json:"goal,omitempty"`
	Summary     string              `json:"summary,omitempty"`
	StartPrompt string              `json:"start_prompt,omitempty"`
	TurnID      string              `json:"turn_id,omitempty"`
}

// AgentOrchestratorStatusResult captures responses from agent.orchestrator.{enable,disable,force_review,status}.
type AgentOrchestratorStatusResult struct {
	Session        agentsvc.Session            `json:"session"`
	Orchestrator   *agentsvc.OrchestratorState `json:"orchestrator,omitempty"`
	SoftGateActive bool                        `json:"soft_gate_active,omitempty"`
	SoftGateNotice string                      `json:"soft_gate_notice,omitempty"`
}

// AgentSwarmStartResult captures responses from agent.swarm.start.
type AgentSwarmStartResult struct {
	SwarmID string                   `json:"swarm_id"`
	Session agentsvc.Session         `json:"session"`
	Delta   agentsvc.SwarmBoardDelta `json:"delta"`
}

// AgentSwarmManageResult captures responses from agent.swarm.{mode,member.kill,member.model}.
type AgentSwarmManageResult struct {
	Action  string                       `json:"action"`
	SwarmID string                       `json:"swarm_id"`
	Mode    string                       `json:"mode,omitempty"`
	Title   string                       `json:"title,omitempty"`
	Member  *agentsvc.SwarmMemberStatus  `json:"member,omitempty"`
	Members []agentsvc.SwarmMemberStatus `json:"members,omitempty"`
	Plan    *agentsvc.SwarmPlan          `json:"plan,omitempty"`
	Ended   bool                         `json:"ended,omitempty"`
}

// AgentSwarmPostResult captures responses from agent.swarm.post.
type AgentSwarmPostResult struct {
	Message agentsvc.SwarmBoardMessage `json:"message"`
	Woken   []string                   `json:"woken,omitempty"`
}

// AgentSwarmSnapshot holds live derived Swarm board metadata returned by agent.swarm.status.
type AgentSwarmSnapshot struct {
	SwarmID              string                       `json:"swarm_id"`
	HeadSeq              int64                        `json:"head_seq"`
	Plan                 *agentsvc.SwarmPlan          `json:"plan,omitempty"`
	Members              []agentsvc.SwarmMemberStatus `json:"members,omitempty"`
	NeedsYouReason       string                       `json:"needs_you_reason,omitempty"`
	WaitingOnCoordinator []string                     `json:"waiting_on_coordinator,omitempty"`
}

// AgentSwarmStatusResult captures responses from agent.swarm.status.
type AgentSwarmStatusResult struct {
	Active   bool                `json:"active"`
	Snapshot *AgentSwarmSnapshot `json:"snapshot,omitempty"`
	Session  *agentsvc.Session   `json:"session,omitempty"`
}

// agentSwarmBoardView tracks incrementally merged cursor-paged Swarm board state for one session.
type agentSwarmBoardView struct {
	SwarmID              string
	LastSeq              int64
	HasMore              bool
	Plan                 *agentsvc.SwarmPlan
	Members              []agentsvc.SwarmMemberStatus
	Messages             []agentsvc.SwarmBoardMessage
	NeedsYouReason       string
	WaitingOnCoordinator []string
}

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

func (a *app) applyAgentSchedulerEvent(sv *agentSessionView, ev agentsvc.SessionEvent) {
	if sv == nil || ev.SchedulerEvent == nil {
		return
	}
	meta := *ev.SchedulerEvent
	sv.schedulerEvents = append(sv.schedulerEvents, meta)

	// Keep live Orchestrator phase and soft-gate banner synced with backend scheduler events.
	switch strings.ToLower(strings.TrimSpace(meta.EventKind)) {
	case "soft_gate":
		_, notice := resolveSchedulerEventCopy(a.msg(), &meta, meta.Title, meta.Detail)
		if notice == "" {
			notice = a.msg().SchedOrcSoftGateBanner()
		}
		sv.orchestratorSoftGateNotice = notice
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
				sv.orchestratorSoftGateNotice = ""
			}
		}
		if strings.TrimSpace(ev.SessionID) != "" {
			a.maybeAutoOpenOrchestratorSplit(ev.SessionID)
		}
	case "orchestrator_disabled":
		sv.orchestrator = nil
		sv.orchestratorSoftGateNotice = ""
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

func (a *app) applyAgentExtensionTimelineEvent(sv *agentSessionView, ev agentsvc.SessionEvent) {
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
	if it.Kind != agentsvc.TurnItemKindExtensionArtifact || card == nil || a.windowMinimized || a.backgrounded {
		return
	}
	blk := a.findChatBlockForSession(ev.SessionID)
	if blk == nil || !a.inlineRyugiBlockVisible(blk.ID) {
		return
	}
	serverID := a.blockWorkspaceServerID(blk)
	installed := a.extUI.extensions
	if serverID != localServerID {
		installed = a.remoteDeviceSettings(serverID).extensions
	}
	for _, ext := range installed {
		if ext.Record.ID != card.PluginID || ext.Record.EffectiveSetting(card.ProjectID, "open_mode", "timeline_card_only") != "right_panel" {
			continue
		}
		if !isInlineRyugiArtifact(card) {
			a.openExtensionArtifactPreview(blk.ID, serverID, *card)
			return
		}
		preview := a.extensionArtifactPreviewFor(blk.ID, serverID, *card)
		page := a.ensureInlineRyugiPreview(preview, a.inlineRyugiArtifactKey(preview))
		a.presentInlineRyugiPreview(blk.ID, page)
		return
	}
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

func (a *app) applyAgentSwarmBoardDelta(sessionID string, delta agentsvc.SwarmBoardDelta) {
	if strings.TrimSpace(sessionID) == "" || strings.TrimSpace(delta.SwarmID) == "" {
		return
	}
	sv := a.agent.ensureSessionView(sessionID)
	if sv.swarmBoard == nil || sv.swarmBoard.SwarmID != delta.SwarmID {
		sv.swarmBoard = &agentSwarmBoardView{
			SwarmID: delta.SwarmID,
		}
		sv.swarmDeltaRequestedZero = false
		sv.swarmDeltaLastAfterSeq = 0
	}
	vb := sv.swarmBoard
	if delta.Plan != nil {
		planCopy := *delta.Plan
		planCopy.Tasks = slices.Clone(delta.Plan.Tasks)
		planCopy.Threads = slices.Clone(delta.Plan.Threads)
		vb.Plan = &planCopy
	}
	if delta.Members != nil {
		members := make([]agentsvc.SwarmMemberStatus, len(delta.Members))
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
		bySeq := make(map[int64]agentsvc.SwarmBoardMessage, len(vb.Messages)+len(delta.Messages))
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
		merged := make([]agentsvc.SwarmBoardMessage, 0, len(bySeq))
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
	if sv.swarmDeltaInFlight {
		return
	}
	if afterSeq == 0 && sv.swarmDeltaRequestedZero {
		return
	}
	if afterSeq > 0 && afterSeq <= sv.swarmDeltaLastAfterSeq {
		return
	}
	prevAfterSeq := sv.swarmDeltaLastAfterSeq
	prevZero := sv.swarmDeltaRequestedZero
	sv.swarmDeltaInFlight = true
	if afterSeq == 0 {
		sv.swarmDeltaRequestedZero = true
	} else if afterSeq > sv.swarmDeltaLastAfterSeq {
		sv.swarmDeltaLastAfterSeq = afterSeq
	}
	a.agentSwarmBoardDelta(sessionID, swarmID, afterSeq, func(_ agentsvc.SwarmBoardDelta, err error) {
		sv.swarmDeltaInFlight = false
		if err != nil {
			sv.swarmDeltaLastAfterSeq = prevAfterSeq
			sv.swarmDeltaRequestedZero = prevZero
		}
	})
}

func (a *app) agentRunMain(fn func()) {
	if fn == nil {
		return
	}
	if a.runtimeReady {
		mygo.RunOnMain(fn)
	} else {
		fn()
	}
}

func (a *app) agentProfiles() []agentsvc.ExecutionProfile {
	if len(a.agent.profiles) > 0 {
		out := make([]agentsvc.ExecutionProfile, len(a.agent.profiles))
		for i, p := range a.agent.profiles {
			out[i] = p.Clone()
		}
		return out
	}
	if len(a.agent.index.Profiles) > 0 {
		out := make([]agentsvc.ExecutionProfile, len(a.agent.index.Profiles))
		for i, p := range a.agent.index.Profiles {
			out[i] = p.Clone()
		}
		return out
	}
	return nil
}

func (a *app) agentListProfiles(serverID string, onDone func([]agentsvc.ExecutionProfile, error)) {
	sid := strings.TrimSpace(serverID)
	if sid == "" {
		sid = localServerID
	}
	if a.agentUseLocalFallback(sid) {
		if svc := a.ensureLocalAgentSvc(); svc != nil {
			list := svc.Profiles()
			a.agent.profiles = list
			a.invalidateAllWindows()
			if onDone != nil {
				onDone(list, nil)
			}
			return
		}
	}
	a.ensureServerReadyForAction(sid)
	gen := a.serverGenFor(sid)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var out struct {
			Profiles []agentsvc.ExecutionProfile `json:"profiles"`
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
					r.profilesLoaded = true
				}
				a.invalidateAllWindows()
			}
			if onDone != nil {
				onDone(out.Profiles, err)
			}
		})
	}()
}

func (a *app) agentUpsertProfile(serverID string, profile agentsvc.ExecutionProfile, onDone func(agentsvc.ExecutionProfile, error)) {
	sid := strings.TrimSpace(serverID)
	if sid == "" {
		sid = localServerID
	}
	if a.agentUseLocalFallback(sid) {
		if svc := a.ensureLocalAgentSvc(); svc != nil {
			prof, snap, err := svc.UpsertProfile(profile)
			if err == nil {
				a.agent.profiles = snap.Profiles
				a.recordLocalAgentIndex(snap)
				a.invalidateAllWindows()
			}
			if onDone != nil {
				onDone(prof, err)
			}
			return
		}
	}
	a.ensureServerReadyForAction(sid)
	gen := a.serverGenFor(sid)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var out struct {
			Profile agentsvc.ExecutionProfile `json:"profile"`
			Index   agentsvc.IndexSnapshot    `json:"index"`
		}
		_, err := a.callAgentRPC(ctx, sid, "agent.profile.upsert", map[string]any{
			"profile": profile,
		}, &out)
		a.agentRunMain(func() {
			if a.serverGenFor(sid) != gen {
				return
			}
			if err == nil {
				if sid == localServerID {
					a.agent.profiles = out.Index.Profiles
				} else if r := a.remoteDeviceSettings(sid); r != nil {
					r.profiles = out.Index.Profiles
					r.profilesLoaded = true
				}
				a.recordServerAgentIndex(sid, out.Index)
				a.invalidateAllWindows()
			}
			if onDone != nil {
				onDone(out.Profile, err)
			}
		})
	}()
}

func (a *app) agentDeleteProfile(serverID, profileID string, onDone func(error)) {
	sid := strings.TrimSpace(serverID)
	if sid == "" {
		sid = localServerID
	}
	if a.agentUseLocalFallback(sid) {
		if svc := a.ensureLocalAgentSvc(); svc != nil {
			snap, err := svc.DeleteProfile(profileID)
			if err == nil {
				a.agent.profiles = snap.Profiles
				a.recordLocalAgentIndex(snap)
				a.invalidateAllWindows()
			}
			if onDone != nil {
				onDone(err)
			}
			return
		}
	}
	a.ensureServerReadyForAction(sid)
	gen := a.serverGenFor(sid)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var out struct {
			Index agentsvc.IndexSnapshot `json:"index"`
		}
		_, err := a.callAgentRPC(ctx, sid, "agent.profile.delete", map[string]any{"id": profileID}, &out)
		a.agentRunMain(func() {
			if a.serverGenFor(sid) != gen {
				return
			}
			if err == nil {
				if sid == localServerID {
					a.agent.profiles = out.Index.Profiles
				} else if r := a.remoteDeviceSettings(sid); r != nil {
					r.profiles = out.Index.Profiles
					r.profilesLoaded = true
				}
				a.recordServerAgentIndex(sid, out.Index)
				a.invalidateAllWindows()
			}
			if onDone != nil {
				onDone(err)
			}
		})
	}()
}

func (a *app) agentGoalSet(sessionID, objective string, maxTurns int, maxTokens int64, minutes int, startTurn bool, onDone func(AgentGoalActionResult, error)) {
	sid, _ := splitServerEntityID(sessionID)
	a.ensureServerReadyForAction(sid)
	gen := a.serverGenFor(sid)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var out AgentGoalActionResult
		_, err := a.callAgentRPC(ctx, sid, "agent.goal.set", map[string]any{
			"session_id": sessionID,
			"objective":  objective,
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
	}()
}

func (a *app) agentGoalPause(sessionID, reason string, onDone func(AgentGoalActionResult, error)) {
	sid, _ := splitServerEntityID(sessionID)
	a.ensureServerReadyForAction(sid)
	gen := a.serverGenFor(sid)
	go func() {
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
	}()
}

func (a *app) agentGoalResume(sessionID string, maxTurns int, maxTokens int64, minutes int, startTurn bool, onDone func(AgentGoalActionResult, error)) {
	sid, _ := splitServerEntityID(sessionID)
	a.ensureServerReadyForAction(sid)
	gen := a.serverGenFor(sid)
	go func() {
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
	}()
}

func (a *app) agentGoalClear(sessionID string, onDone func(AgentGoalActionResult, error)) {
	sid, _ := splitServerEntityID(sessionID)
	a.ensureServerReadyForAction(sid)
	gen := a.serverGenFor(sid)
	go func() {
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
	}()
}

func (a *app) agentGoalStatus(sessionID string, onDone func(AgentGoalActionResult, error)) {
	sid, _ := splitServerEntityID(sessionID)
	a.ensureServerReadyForAction(sid)
	gen := a.serverGenFor(sid)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var out AgentGoalActionResult
		_, err := a.callAgentRPC(ctx, sid, "agent.goal.status", map[string]any{"session_id": sessionID}, &out)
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
	}()
}

func (a *app) agentOrchestratorEnable(sessionID, plannerSlot, executorSlot string, onDone func(AgentOrchestratorStatusResult, error)) {
	sid, _ := splitServerEntityID(sessionID)
	a.ensureServerReadyForAction(sid)
	gen := a.serverGenFor(sid)
	go func() {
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
				sv.orchestratorSoftGateNotice = out.SoftGateNotice
				sv.contentSeq++
				a.invalidateAllWindows()
			}
			if onDone != nil {
				onDone(out, err)
			}
		})
	}()
}

func (a *app) agentOrchestratorDisable(sessionID string, onDone func(AgentOrchestratorStatusResult, error)) {
	sid, _ := splitServerEntityID(sessionID)
	a.ensureServerReadyForAction(sid)
	gen := a.serverGenFor(sid)
	go func() {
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
				sv.orchestratorSoftGateNotice = ""
				sv.contentSeq++
				a.invalidateAllWindows()
			}
			if onDone != nil {
				onDone(out, err)
			}
		})
	}()
}

func (a *app) agentOrchestratorForceReview(sessionID string, onDone func(AgentOrchestratorStatusResult, error)) {
	sid, _ := splitServerEntityID(sessionID)
	a.ensureServerReadyForAction(sid)
	gen := a.serverGenFor(sid)
	go func() {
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
				sv.orchestratorSoftGateNotice = out.SoftGateNotice
				sv.contentSeq++
				a.invalidateAllWindows()
			}
			if onDone != nil {
				onDone(out, err)
			}
		})
	}()
}

func (a *app) agentOrchestratorStatus(sessionID string, onDone func(AgentOrchestratorStatusResult, error)) {
	sid, _ := splitServerEntityID(sessionID)
	a.ensureServerReadyForAction(sid)
	gen := a.serverGenFor(sid)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var out AgentOrchestratorStatusResult
		_, err := a.callAgentRPC(ctx, sid, "agent.orchestrator.status", map[string]any{"session_id": sessionID}, &out)
		a.agentRunMain(func() {
			if a.serverGenFor(sid) != gen {
				return
			}
			if onDone != nil {
				onDone(out, err)
			}
		})
	}()
}

func (a *app) agentSwarmStart(sessionID, goalText, mode string, onDone func(AgentSwarmStartResult, error)) {
	sid, _ := splitServerEntityID(sessionID)
	a.ensureServerReadyForAction(sid)
	gen := a.serverGenFor(sid)
	go func() {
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
	}()
}

func (a *app) agentSwarmStop(sessionID string, onDone func(error)) {
	sid, _ := splitServerEntityID(sessionID)
	a.ensureServerReadyForAction(sid)
	gen := a.serverGenFor(sid)
	go func() {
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
	}()
}

func (a *app) agentSwarmSetMode(sessionID, mode string, onDone func(AgentSwarmManageResult, error)) {
	sid, _ := splitServerEntityID(sessionID)
	a.ensureServerReadyForAction(sid)
	gen := a.serverGenFor(sid)
	go func() {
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
	}()
}

func (a *app) agentSwarmBoardDelta(sessionID, swarmID string, afterSeq int64, onDone func(agentsvc.SwarmBoardDelta, error)) {
	sid, _ := splitServerEntityID(sessionID)
	a.ensureServerReadyForAction(sid)
	gen := a.serverGenFor(sid)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var out agentsvc.SwarmBoardDelta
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
	}()
}

func (a *app) agentSwarmPost(sessionID, text string, onDone func(AgentSwarmPostResult, error)) {
	sid, _ := splitServerEntityID(sessionID)
	a.ensureServerReadyForAction(sid)
	gen := a.serverGenFor(sid)
	go func() {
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
	}()
}

func (a *app) agentSwarmMemberKill(sessionID, name string, onDone func(AgentSwarmManageResult, error)) {
	sid, _ := splitServerEntityID(sessionID)
	a.ensureServerReadyForAction(sid)
	gen := a.serverGenFor(sid)
	go func() {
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
	}()
}

func (a *app) agentSwarmMemberModel(sessionID, name, profileID, model, effort string, onDone func(AgentSwarmManageResult, error)) {
	sid, _ := splitServerEntityID(sessionID)
	a.ensureServerReadyForAction(sid)
	gen := a.serverGenFor(sid)
	go func() {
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
	}()
}

func (a *app) agentSwarmStatus(sessionID, swarmID string, onDone func(AgentSwarmStatusResult, error)) {
	sid, _ := splitServerEntityID(sessionID)
	a.ensureServerReadyForAction(sid)
	gen := a.serverGenFor(sid)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var out AgentSwarmStatusResult
		_, err := a.callAgentRPC(ctx, sid, "agent.swarm.status", map[string]any{
			"session_id": sessionID,
			"swarm_id":   swarmID,
		}, &out)
		a.agentRunMain(func() {
			if a.serverGenFor(sid) != gen {
				return
			}
			if onDone != nil {
				onDone(out, err)
			}
		})
	}()
}
