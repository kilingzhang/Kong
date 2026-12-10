//go:build !ios && !android

package antigravity

import (
	"context"
	"encoding/json"
	"errors"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"slices"
	"strings"
	"time"
)

func (d *Driver) settleAntigravitySubagentEntry(sub *agentproto.SubagentStateMeta, childID, nextStatus string, nowMs int64, overwriteSettled, wasSettled bool) bool {
	changed := false
	if overwriteSettled {
		if sub.Status != nextStatus {
			sub.Status = nextStatus
			changed = true
		}
	} else if !wasSettled {
		sub.Status = nextStatus
		changed = true
	}
	if sub.CompletedAtMs <= 0 {
		sub.CompletedAtMs = nowMs
		changed = true
	}
	if sub.Result == "" {
		if resText := d.summarizeAntigravitySubagentTranscript(childID); resText != "" {
			sub.Result = resText
			changed = true
		}
	}
	return changed
}

type agyAsyncSubagentFinalizeArgs struct {
	ts                 *agyActiveTurnState
	it                 *agentproto.TurnItem
	subagentBound      bool
	preserveBackground bool
	terminalToolStatus string
	swarmMembers       map[string]AntigravitySwarmMember
	inboxReports       map[string]AntigravityInboxChildReport
	now                time.Time
	nowMs              int64
}

func (d *Driver) reconcileAntigravityAsyncSubagentsLocked(args agyAsyncSubagentFinalizeArgs) ([]agentproto.SessionEvent, *agyDetachedToolRef, bool) {
	ts, it := args.ts, args.it
	terminalToolStatus, now, nowMs := args.terminalToolStatus, args.now, args.nowMs
	var events []agentproto.SessionEvent
	if args.preserveBackground {
		isAsyncReceipt := args.subagentBound || len(ParseAntigravitySubagentLaunchOutput(it.Output)) > 0
		anyChildActive := false
		childChanged := args.subagentBound
		for j := range it.Subagents {
			sub := &it.Subagents[j]
			childID := strings.TrimSpace(sub.ThreadID)
			if childID == "" {
				continue
			}
			// Do not revive explicitly failed/interrupted/declined subagents.
			// Re-verify "completed" against the child DB because agy 1.5+ emits
			// status="completed" on invoke_subagent immediately after spawning
			// without rawOutput while the child conversation keeps running asynchronously.
			if sub.Status == agentproto.SubagentStatusFailed || sub.Status == agentproto.SubagentStatusInterrupted || sub.Status == "declined" {
				continue
			}
			wasSettled := agentproto.IsSubagentSettledStatus(sub.Status)
			childDB := antigravitySiblingDBPath(ts.dbPath, childID)
			if strings.TrimSpace(sub.Model) == "" && childDB != "" {
				if execModel := ReadAntigravityExecutedModel(childDB); execModel != "" {
					sub.Model = execModel
					childChanged = true
				}
			}
			if settledSwarm, swarmSt := applyAntigravitySwarmMemberSettlement(args.swarmMembers, sub, nowMs); settledSwarm {
				if d.settleAntigravitySubagentEntry(sub, childID, swarmSt, nowMs, true, wasSettled) {
					childChanged = true
				}
			} else if rep, ok := args.inboxReports[childID]; ok && rep.Reported {
				nextSubStatus := agentproto.SubagentStatusCompleted
				if rep.Errored {
					nextSubStatus = agentproto.SubagentStatusFailed
				}
				if d.settleAntigravitySubagentEntry(sub, childID, nextSubStatus, nowMs, true, wasSettled) {
					childChanged = true
				}
			} else {
				st := inspectAntigravityConversationStateFn(childDB, -1)
				if st.Known && st.Busy {
					anyChildActive = true
					if sub.Status != agentproto.SubagentStatusRunning && sub.Status != agentproto.SubagentStatusWaiting {
						sub.Status = agentproto.SubagentStatusRunning
						sub.CompletedAtMs = 0
						childChanged = true
					}
				} else if st.Known && !st.Busy {
					nextSubStatus := antigravitySettledSubagentStatus(st)
					if d.settleAntigravitySubagentEntry(sub, childID, nextSubStatus, nowMs, true, wasSettled) {
						childChanged = true
					}
				} else if isAsyncReceipt && ts.dbPath != "" {
					childStart := time.UnixMilli(firstNonZeroInt64(sub.StartedAtMs, it.StartedAtMs, ts.startedAtMs))
					if agyDetachedSubagentSpawnGrace > 0 && now.Sub(childStart) < agyDetachedSubagentSpawnGrace {
						anyChildActive = true
						if sub.Status != agentproto.SubagentStatusRunning {
							sub.Status = agentproto.SubagentStatusRunning
							sub.CompletedAtMs = 0
							childChanged = true
						}
					} else if d.settleAntigravitySubagentEntry(sub, childID, terminalToolStatus, nowMs, false, wasSettled) {
						childChanged = true
					}
				} else if d.settleAntigravitySubagentEntry(sub, childID, terminalToolStatus, nowMs, false, wasSettled) {
					childChanged = true
				}
			}
			if _, sessChanged := d.upsertAntigravityChildSubagentSession(ts.sessionID, ts.threadID, ts.turnID, ts.startedAtMs, sub); sessChanged {
				childChanged = true
			}
		}
		if anyChildActive {
			if it.Status != "running" {
				childChanged = true
			}
			it.Status = "running"
			it.CompletedAtMs = 0
			it.DurationMs = 0
			if it.StartedAtMs <= 0 {
				it.StartedAtMs = ts.startedAtMs
			}
			startedAt := now
			if it.StartedAtMs > 0 {
				startedAt = time.UnixMilli(it.StartedAtMs)
			}
			if childChanged {
				cp := agentsvc.CloneTurnItem(*it)
				events = append(events, agentproto.SessionEvent{
					Type:       "subagent_updated",
					SessionID:  ts.sessionID,
					ThreadID:   ts.threadID,
					TurnID:     ts.turnID,
					ItemID:     cp.ID,
					Status:     cp.Status,
					Text:       cp.Text,
					DurationMs: cp.DurationMs,
					Item:       &cp,
				})
			}
			return events, &agyDetachedToolRef{
				client:        ts.client,
				sessionID:     ts.sessionID,
				threadID:      ts.threadID,
				turnID:        ts.turnID,
				toolCallID:    it.ID,
				projectRoot:   ts.projectRoot,
				dbPath:        ts.dbPath,
				preStepIdx:    ts.preStepIdx,
				isDaemon:      false,
				asyncSubagent: true,
				startedAt:     startedAt,
				lastOutputAt:  now,
				item:          agentsvc.CloneTurnItem(*it),
			}, false
		}
		// All async children already settled before parent turn ended.
		aggStatus, _, _ := computeAggregateAntigravitySubagentStatus(it.Subagents)
		it.Status = aggStatus
		if it.CompletedAtMs <= 0 {
			it.CompletedAtMs = nowMs
		}
		if it.DurationMs <= 0 {
			it.DurationMs = d.svc.TakeThoughtDurationMs(ts.sessionID, ts.turnID, it.ID)
			if it.DurationMs <= 0 && it.StartedAtMs > 0 && nowMs > it.StartedAtMs {
				it.DurationMs = nowMs - it.StartedAtMs
			}
		}
		cp := agentsvc.CloneTurnItem(*it)
		events = append(events, agentproto.SessionEvent{
			Type:       "subagent_updated",
			SessionID:  ts.sessionID,
			ThreadID:   ts.threadID,
			TurnID:     ts.turnID,
			ItemID:     cp.ID,
			Status:     cp.Status,
			Text:       cp.Text,
			DurationMs: cp.DurationMs,
			Item:       &cp,
		})
		return events, nil, true
	}
	// Non-completed parent turn (interrupted/failed): settle children and sync child sessions.
	it.Status = terminalToolStatus
	if it.CompletedAtMs <= 0 {
		it.CompletedAtMs = nowMs
	}
	for j := range it.Subagents {
		if agentproto.IsSubagentActiveStatus(it.Subagents[j].Status) || it.Subagents[j].Status == "" {
			it.Subagents[j].Status = terminalToolStatus
			if it.Subagents[j].CompletedAtMs <= 0 {
				it.Subagents[j].CompletedAtMs = nowMs
			}
			if it.Subagents[j].Result == "" && strings.TrimSpace(it.Subagents[j].ThreadID) != "" {
				if resText := d.summarizeAntigravitySubagentTranscript(it.Subagents[j].ThreadID); resText != "" {
					it.Subagents[j].Result = resText
				}
			}
			d.upsertAntigravityChildSubagentSession(ts.sessionID, ts.threadID, ts.turnID, ts.startedAtMs, &it.Subagents[j])
		}
	}
	cp := agentsvc.CloneTurnItem(*it)
	events = append(events, agentproto.SessionEvent{
		Type:       "subagent_updated",
		SessionID:  ts.sessionID,
		ThreadID:   ts.threadID,
		TurnID:     ts.turnID,
		ItemID:     cp.ID,
		Status:     cp.Status,
		Text:       cp.Text,
		DurationMs: cp.DurationMs,
		Item:       &cp,
	})
	return events, nil, true
}

func (d *Driver) finalizeAntigravityTurnItems(ts *agyActiveTurnState, promptRes agyPromptResult, promptErr error, preserveBackground bool) ([]*agyDetachedToolRef, []string, bool) {
	subagentLaunches, swarmMembers, inboxReports, runningBgTools, convBusy, convBusyKnown := d.inspectAntigravityTurnFinalizeState(ts, preserveBackground)

	ts.mu.Lock()
	var eventsToEmit []agentproto.SessionEvent
	var detached []*agyDetachedToolRef
	var settledToolIDs []string

	cancelled := promptRes.StopReason == "cancelled" || errors.Is(promptErr, context.Canceled)
	terminalToolStatus := "completed"
	if cancelled {
		terminalToolStatus = "interrupted"
	} else if promptErr != nil {
		terminalToolStatus = "failed"
	}
	if closedEv, ok := d.closeOpenAntigravityStreamItemWithStatusLocked(ts, terminalToolStatus); ok {
		eventsToEmit = append(eventsToEmit, closedEv)
	}

	// Detect background tools (shell commands / subagents still running after a later model step)
	// so clean end_turn does not falsely mark them completed while agy is still running them.
	hasLaterModelStep := make([]bool, len(ts.items))
	seenModelStep := false
	for i := len(ts.items) - 1; i >= 0; i-- {
		hasLaterModelStep[i] = seenModelStep
		if isAntigravityModelStepKind(ts.items[i].Kind) {
			seenModelStep = true
		}
	}

	usedSubagentConvs := make(map[string]bool)
	now := time.Now()
	nowMs := now.UnixMilli()
	for i := range ts.items {
		it := &ts.items[i]
		subagentBound := false
		if (it.Kind == "subagent" || it.Kind == "collab") && len(subagentLaunches) > 0 {
			defaultSubStatus := terminalToolStatus
			if preserveBackground && (it.Status == "running" || it.Status == "inProgress" || it.Status == "pending") {
				defaultSubStatus = agentproto.SubagentStatusRunning
			}
			subagentBound = d.bindAntigravitySubagentLaunches(it, ts.startedAtMs, defaultSubStatus, subagentLaunches, usedSubagentConvs)
		}

		if it.Kind == "subagent" && hasAntigravityAsyncChildThreads(*it) {
			evts, detRef, settled := d.reconcileAntigravityAsyncSubagentsLocked(agyAsyncSubagentFinalizeArgs{
				ts: ts, it: it, subagentBound: subagentBound, preserveBackground: preserveBackground,
				terminalToolStatus: terminalToolStatus, swarmMembers: swarmMembers, inboxReports: inboxReports, now: now, nowMs: nowMs,
			})
			eventsToEmit = append(eventsToEmit, evts...)
			if detRef != nil {
				detached = append(detached, detRef)
			}
			if settled && it.ID != "" {
				settledToolIDs = append(settledToolIDs, it.ID)
			}
			continue
		}

		canDetach := preserveBackground && (hasLaterModelStep[i] || runningBgTools[it.ID]) && isAntigravityDetachableBackgroundItem(*it)
		// Match T3 Code subagentsIdleOnTurnCompletion: if DB already confirms the conversation is
		// no longer busy and there are no async child conversations, settle legacy subagent batches at turn end.
		if canDetach && it.Kind == "subagent" && convBusyKnown && !convBusy {
			canDetach = false
		}
		if canDetach {
			detached = append(detached, buildAntigravityDetachedToolRefLocked(ts, it, now))
			continue
		}
		d.finalizeSettledTurnItemLocked(ts, it, terminalToolStatus, subagentBound, nowMs, &eventsToEmit, &settledToolIDs)
	}
	ts.mu.Unlock()

	for _, ev := range eventsToEmit {
		if ev.ItemID != "" {
			d.svc.FlushItem(ts.sessionID, ts.turnID, ev.ItemID)
		}
		d.svc.EmitSessionEvent(ev)
	}
	return detached, settledToolIDs, convBusyKnown && convBusy
}

func (d *Driver) inspectAntigravityTurnFinalizeState(ts *agyActiveTurnState, preserveBackground bool) (
	subagentLaunches []AntigravitySubagentLaunch,
	swarmMembers map[string]AntigravitySwarmMember,
	inboxReports map[string]AntigravityInboxChildReport,
	runningBgTools map[string]bool,
	convBusy bool,
	convBusyKnown bool,
) {
	// Enrich any invoke_subagent / swarm items from the trajectory DB & brain state before closing items.
	if ts.dbPath == "" {
		return nil, nil, nil, nil, false, false
	}
	var subIDs []string
	ts.mu.Lock()
	for _, it := range ts.items {
		if it.Kind == "subagent" || it.Kind == "collab" {
			subIDs = append(subIDs, it.ID)
		}
	}
	ts.mu.Unlock()
	subagentLaunches = inspectAntigravityAllSubagentLaunches(ts.dbPath, ts.preStepIdx, subIDs)
	swarmMembers, _ = InspectAntigravitySwarmMembers(ts.dbPath)
	inboxReports = InspectAntigravityParentInboxReports(ts.dbPath)
	if preserveBackground {
		convBusy, convBusyKnown = inspectAntigravityConversationBusyFn(ts.dbPath, ts.preStepIdx)
		runningBgTools = inspectAntigravityRunningBackgroundToolsFn(ts.dbPath, ts.preStepIdx)
	}
	return subagentLaunches, swarmMembers, inboxReports, runningBgTools, convBusy, convBusyKnown
}

func buildAntigravityDetachedToolRefLocked(ts *agyActiveTurnState, it *agentproto.TurnItem, now time.Time) *agyDetachedToolRef {
	it.Status = "running"
	if it.StartedAtMs <= 0 {
		it.StartedAtMs = ts.startedAtMs
	}
	var cachedEdit *agyCachedEditDiff
	if ts.editPatchCache != nil {
		if ce, ok := ts.editPatchCache[it.ID]; ok {
			cp := ce
			cachedEdit = &cp
		}
	}
	startedAt := now
	if it.StartedAtMs > 0 {
		startedAt = time.UnixMilli(it.StartedAtMs)
	}
	return &agyDetachedToolRef{
		client:       ts.client,
		sessionID:    ts.sessionID,
		threadID:     ts.threadID,
		turnID:       ts.turnID,
		toolCallID:   it.ID,
		projectRoot:  ts.projectRoot,
		dbPath:       ts.dbPath,
		preStepIdx:   ts.preStepIdx,
		isDaemon:     ts.toolIsDaemonByID[it.ID],
		startedAt:    startedAt,
		lastOutputAt: now,
		item:         agentsvc.CloneTurnItem(*it),
		cachedEdit:   cachedEdit,
	}
}

func (d *Driver) finalizeSettledTurnItemLocked(ts *agyActiveTurnState, it *agentproto.TurnItem, terminalToolStatus string, subagentBound bool, nowMs int64, eventsToEmit *[]agentproto.SessionEvent, settledToolIDs *[]string) {
	isToolItem := it.Kind != "user" && it.Kind != "thought" && it.Kind != "assistant" && it.Kind != "commentary" && it.Kind != "plan"
	subagentEnriched := subagentBound
	if subagentBound {
		for j := range it.Subagents {
			if convID := strings.TrimSpace(it.Subagents[j].ThreadID); convID != "" {
				it.Subagents[j].Status = terminalToolStatus
				if it.Subagents[j].CompletedAtMs <= 0 {
					it.Subagents[j].CompletedAtMs = nowMs
				}
				if it.Subagents[j].Result == "" {
					if resText := d.summarizeAntigravitySubagentTranscript(convID); resText != "" {
						it.Subagents[j].Result = resText
					}
				}
				d.upsertAntigravityChildSubagentSession(ts.sessionID, ts.threadID, ts.turnID, ts.startedAtMs, &it.Subagents[j])
			}
		}
	}
	if it.Kind == "subagent" {
		wasRunning := it.Status == "running" || it.Status == "inProgress" || it.Status == "pending"
		if wasRunning {
			it.Status = terminalToolStatus
			if it.CompletedAtMs <= 0 {
				it.CompletedAtMs = nowMs
			}
			if it.DurationMs <= 0 {
				it.DurationMs = d.svc.TakeThoughtDurationMs(ts.sessionID, ts.turnID, it.ID)
			}
			for j := range it.Subagents {
				if agentproto.IsSubagentActiveStatus(it.Subagents[j].Status) || it.Subagents[j].Status == "" {
					it.Subagents[j].Status = terminalToolStatus
					if it.Subagents[j].CompletedAtMs <= 0 {
						it.Subagents[j].CompletedAtMs = nowMs
					}
				}
			}
		}
		if wasRunning || subagentEnriched {
			cp := agentsvc.CloneTurnItem(*it)
			*eventsToEmit = append(*eventsToEmit, agentproto.SessionEvent{
				Type:       "subagent_updated",
				SessionID:  ts.sessionID,
				ThreadID:   ts.threadID,
				TurnID:     ts.turnID,
				ItemID:     cp.ID,
				Status:     cp.Status,
				Text:       cp.Text,
				DurationMs: cp.DurationMs,
				Item:       &cp,
			})
		}
		if it.ID != "" {
			*settledToolIDs = append(*settledToolIDs, it.ID)
		}
		return
	}
	if it.Status == "running" || it.Status == "inProgress" || it.Status == "pending" {
		it.Status = terminalToolStatus
		if it.DurationMs <= 0 {
			it.DurationMs = d.svc.TakeThoughtDurationMs(ts.sessionID, ts.turnID, it.ID)
		}
		cp := agentsvc.CloneTurnItem(*it)
		*eventsToEmit = append(*eventsToEmit, agentproto.SessionEvent{
			Type:       "item_completed",
			SessionID:  ts.sessionID,
			ThreadID:   ts.threadID,
			TurnID:     ts.turnID,
			ItemID:     cp.ID,
			Status:     cp.Kind,
			Text:       cp.Text,
			DurationMs: cp.DurationMs,
			Item:       &cp,
		})
	}
	if isToolItem && it.ID != "" {
		*settledToolIDs = append(*settledToolIDs, it.ID)
	}
}

func (d *Driver) closeOpenAntigravityStreamItemLocked(ts *agyActiveTurnState) (agentproto.SessionEvent, bool) {
	return d.closeOpenAntigravityStreamItemWithStatusLocked(ts, "completed")
}

func (d *Driver) closeOpenAntigravityStreamItemWithStatusLocked(ts *agyActiveTurnState, finalStatus string) (agentproto.SessionEvent, bool) {
	if ts.curStreamKind == "" || ts.curStreamID == "" {
		return agentproto.SessionEvent{}, false
	}
	if strings.TrimSpace(finalStatus) == "" {
		finalStatus = "completed"
	}
	id := ts.curStreamID
	ts.curStreamKind = ""
	ts.curStreamID = ""

	for i := len(ts.items) - 1; i >= 0; i-- {
		if ts.items[i].ID == id {
			nowMs := time.Now().UnixMilli()
			it := &ts.items[i]
			if it.Kind == "assistant" {
				it.Text = stripAntigravityControlComments(it.Text)
			}
			it.Status = finalStatus
			if it.CompletedAtMs <= 0 {
				it.CompletedAtMs = nowMs
			}
			it.DurationMs = d.svc.TakeThoughtDurationMs(ts.sessionID, ts.turnID, it.ID)
			if it.DurationMs <= 0 && it.StartedAtMs > 0 && it.CompletedAtMs > it.StartedAtMs {
				it.DurationMs = it.CompletedAtMs - it.StartedAtMs
			}
			cp := agentsvc.CloneTurnItem(*it)
			return agentproto.SessionEvent{
				Type:           "item_completed",
				SessionID:      ts.sessionID,
				ThreadID:       ts.threadID,
				TurnID:         ts.turnID,
				ItemID:         cp.ID,
				Status:         cp.Kind,
				Text:           cp.Text,
				ThoughtSummary: cp.ThoughtSummary,
				ThoughtText:    cp.ThoughtText,
				DurationMs:     cp.DurationMs,
				Item:           &cp,
			}, true
		}
	}
	return agentproto.SessionEvent{}, false
}

func (d *Driver) shouldOpenAntigravityOutOfTurn(threadID, sessionUpdate string, raw json.RawMessage) bool {
	d.agy.rt.mu.Lock()
	loading := d.agy.rt.loadingSessions[threadID] > 0
	meta := d.agy.rt.loadedSessions[threadID]
	d.agy.rt.mu.Unlock()
	if loading || time.Now().Before(meta.suppressOutOfTurnUntil) {
		return false
	}
	switch sessionUpdate {
	case "agent_thought_chunk", "agent_message_chunk":
		var chunk struct {
			Content struct {
				Text string `json:"text"`
			} `json:"content"`
		}
		return json.Unmarshal(raw, &chunk) == nil && chunk.Content.Text != ""
	case "plan":
		var pl struct {
			Entries []json.RawMessage `json:"entries"`
		}
		return json.Unmarshal(raw, &pl) == nil && len(pl.Entries) > 0
	case "tool_call":
		var u struct {
			ToolCallID string `json:"toolCallId"`
		}
		if json.Unmarshal(raw, &u) != nil || strings.TrimSpace(u.ToolCallID) == "" {
			return false
		}
		if strings.HasPrefix(u.ToolCallID, "interaction_") {
			return false
		}
		return !slices.Contains(meta.recentSettledToolIDs, u.ToolCallID)
	case "tool_call_update":
		var u struct {
			ToolCallID string `json:"toolCallId"`
			Status     string `json:"status"`
		}
		if json.Unmarshal(raw, &u) != nil || strings.TrimSpace(u.ToolCallID) == "" {
			return false
		}
		if strings.HasPrefix(u.ToolCallID, "interaction_") {
			return false
		}
		if slices.Contains(meta.recentSettledToolIDs, u.ToolCallID) {
			return false
		}
		// Only active tool updates open a continuation turn; stray terminal frames for unknown/prior tools do not.
		st := strings.ToLower(strings.TrimSpace(u.Status))
		return st == "" || st == "in_progress" || st == "inprogress" || st == "pending" || st == "running"
	default:
		return false
	}
}
