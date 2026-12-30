//go:build !ios && !android

package antigravity

import (
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/resourcediag"
	"strings"
	"time"
)

type agyWatcherTickState struct {
	sessionID    string
	threadID     string
	turnID       string
	toolCallID   string
	dbPath       string
	preStepIdx   int64
	interval     time.Duration
	waitingSince map[string]time.Time
	waitingStep  map[string]int64
	progressStep map[string]int64
	progressAt   map[string]time.Time
}

type agyWatcherEvalResult struct {
	itemChanged  bool
	indexDirty   bool
	stallSinceMs int64
	stallState   *agentproto.SessionStallState
}

func (d *Driver) evaluateAntigravityWatcherChildren(
	ts agyWatcherTickState,
	itemSnapshot *agentproto.TurnItem,
	startedAt, extendedUntil, now time.Time,
) agyWatcherEvalResult {
	var res agyWatcherEvalResult
	nowMs := now.UnixMilli()
	maxDur := d.detachedRunLimit(ts.sessionID)
	hardTimedOut := maxDur > 0 && !now.Before(agentsvc.StallStopAt(startedAt.Add(maxDur), extendedUntil, maxDur))
	extended := !extendedUntil.IsZero() && now.Before(extendedUntil)
	act, actOK := d.svc.SessionResourceActivity(ts.sessionID)
	warnAfter, stallTimeout, stallKind := d.detachedStallPolicy(ts.sessionID, act, actOK)
	swarmMembers, _ := InspectAntigravitySwarmMembers(ts.dbPath)
	inboxReports := InspectAntigravityParentInboxReports(ts.dbPath)

	// Rebind any unbound placeholder subagent entries from DB before settling them.
	hasUnbound := false
	for i := range itemSnapshot.Subagents {
		if !agentproto.IsSubagentSettledStatus(itemSnapshot.Subagents[i].Status) && strings.TrimSpace(itemSnapshot.Subagents[i].ThreadID) == "" {
			hasUnbound = true
			break
		}
	}
	if hasUnbound && ts.dbPath != "" {
		if launches := inspectAntigravityAllSubagentLaunches(ts.dbPath, ts.preStepIdx, []string{ts.toolCallID}); len(launches) > 0 {
			if d.bindAntigravitySubagentLaunches(itemSnapshot, startedAt.UnixMilli(), agentproto.SubagentStatusRunning, launches, make(map[string]bool)) {
				res.itemChanged = true
				res.indexDirty = true
			}
		}
	}

	for i := range itemSnapshot.Subagents {
		sub := &itemSnapshot.Subagents[i]
		if agentproto.IsSubagentSettledStatus(sub.Status) {
			continue
		}
		childID := strings.TrimSpace(sub.ThreadID)
		if childID == "" {
			childStart := startedAt
			if sub.StartedAtMs > 0 {
				childStart = time.UnixMilli(sub.StartedAtMs)
			}
			if hardTimedOut {
				sub.Status = agentproto.SubagentStatusFailed
				sub.CompletedAtMs = nowMs
				res.itemChanged = true
			} else if agyDetachedSubagentSpawnGrace <= 0 || now.Sub(childStart) >= agyDetachedSubagentSpawnGrace {
				sub.Status = agentproto.SubagentStatusCompleted
				sub.CompletedAtMs = nowMs
				res.itemChanged = true
			}
			continue
		}
		if hardTimedOut {
			sub.Status = agentproto.SubagentStatusFailed
			sub.CompletedAtMs = nowMs
			if sub.Result == "" {
				if resText := d.summarizeAntigravitySubagentTranscript(childID); resText != "" {
					sub.Result = resText
				}
			}
			d.upsertAntigravityChildSubagentSession(ts.sessionID, ts.threadID, ts.turnID, itemSnapshot.StartedAtMs, sub)
			res.itemChanged = true
			res.indexDirty = true
			continue
		}
		if d.settleAntigravityWatcherChildFromInboxOrSwarm(agyWatcherChildSettleInput{
			ts: ts, itemSnapshot: itemSnapshot, sub: sub, childID: childID,
			swarmMembers: swarmMembers, inboxReports: inboxReports, nowMs: nowMs,
		}, &res) {
			continue
		}

		childDB := antigravitySiblingDBPath(ts.dbPath, childID)
		if sub.Model == "" && childDB != "" {
			if execModel := ReadAntigravityExecutedModel(childDB); execModel != "" {
				sub.Model = execModel
				res.itemChanged = true
			}
		}
		st := inspectAntigravityConversationStateFn(childDB, -1)
		if !st.Known {
			childStart := startedAt
			if sub.StartedAtMs > 0 {
				childStart = time.UnixMilli(sub.StartedAtMs)
			}
			if agyDetachedSubagentSpawnGrace > 0 && now.Sub(childStart) < agyDetachedSubagentSpawnGrace {
				continue
			}
			sub.Status = agentproto.SubagentStatusCompleted
			sub.CompletedAtMs = nowMs
			if sub.Result == "" {
				if resText := d.summarizeAntigravitySubagentTranscript(childID); resText != "" {
					sub.Result = resText
				}
			}
			d.upsertAntigravityChildSubagentSession(ts.sessionID, ts.threadID, ts.turnID, itemSnapshot.StartedAtMs, sub)
			res.itemChanged = true
			res.indexDirty = true
			continue
		}

		if !st.Busy {
			delete(ts.waitingSince, childID)
			delete(ts.waitingStep, childID)
			delete(ts.progressStep, childID)
			delete(ts.progressAt, childID)
			sub.Status = antigravitySettledSubagentStatus(st)
			sub.CompletedAtMs = nowMs
			if resText := d.summarizeAntigravitySubagentTranscript(childID); resText != "" {
				sub.Result = resText
			}
			d.upsertAntigravityChildSubagentSession(ts.sessionID, ts.threadID, ts.turnID, itemSnapshot.StartedAtMs, sub)
			res.itemChanged = true
			res.indexDirty = true
			continue
		}

		if st.WaitingApproval {
			delete(ts.progressStep, childID)
			delete(ts.progressAt, childID)
			prevStep, seen := ts.waitingStep[childID]
			if !seen || prevStep != st.MaxStepIdx {
				ts.waitingStep[childID] = st.MaxStepIdx
				ts.waitingSince[childID] = now
			}
			if now.Sub(ts.waitingSince[childID]) >= agyDetachedSubagentWaitingGrace && sub.Status != agentproto.SubagentStatusWaiting {
				sub.Status = agentproto.SubagentStatusWaiting
				d.upsertAntigravityChildSubagentSession(ts.sessionID, ts.threadID, ts.turnID, itemSnapshot.StartedAtMs, sub)
				res.itemChanged = true
				res.indexDirty = true
			}
			continue
		}

		delete(ts.waitingSince, childID)
		delete(ts.waitingStep, childID)
		if sub.Status == agentproto.SubagentStatusWaiting {
			sub.Status = agentproto.SubagentStatusRunning
			d.upsertAntigravityChildSubagentSession(ts.sessionID, ts.threadID, ts.turnID, itemSnapshot.StartedAtMs, sub)
			res.itemChanged = true
			res.indexDirty = true
		}
		d.evaluateAntigravityWatcherChildStall(agyWatcherChildStallInput{
			ts: ts, itemSnapshot: itemSnapshot, sub: sub, childID: childID,
			maxStepIdx: st.MaxStepIdx, extended: extended,
			warnAfter: warnAfter, stallTimeout: stallTimeout, stallKind: stallKind,
			act: act, actOK: actOK, now: now,
		}, &res)
	}

	aggStatus, _, _ := computeAggregateAntigravitySubagentStatus(itemSnapshot.Subagents)
	if itemSnapshot.Status != aggStatus {
		itemSnapshot.Status = aggStatus
		res.itemChanged = true
	}
	return res
}

type agyWatcherChildSettleInput struct {
	ts           agyWatcherTickState
	itemSnapshot *agentproto.TurnItem
	sub          *agentproto.SubagentStateMeta
	childID      string
	swarmMembers map[string]AntigravitySwarmMember
	inboxReports map[string]AntigravityInboxChildReport
	nowMs        int64
}

func (d *Driver) settleAntigravityWatcherChildFromInboxOrSwarm(in agyWatcherChildSettleInput, res *agyWatcherEvalResult) bool {
	ts, itemSnapshot, sub, childID, nowMs := in.ts, in.itemSnapshot, in.sub, in.childID, in.nowMs
	var nextStatus string
	if settledSwarm, swarmSt := applyAntigravitySwarmMemberSettlement(in.swarmMembers, sub, nowMs); settledSwarm {
		nextStatus = swarmSt
	} else if rep, ok := in.inboxReports[childID]; ok && rep.Reported {
		if rep.Errored {
			nextStatus = agentproto.SubagentStatusFailed
		} else {
			nextStatus = agentproto.SubagentStatusCompleted
		}
	} else {
		return false
	}
	delete(ts.waitingSince, childID)
	delete(ts.waitingStep, childID)
	delete(ts.progressStep, childID)
	delete(ts.progressAt, childID)
	sub.Status = nextStatus
	if sub.CompletedAtMs <= 0 {
		sub.CompletedAtMs = nowMs
	}
	if sub.Model == "" {
		if execModel := ReadAntigravityExecutedModel(antigravitySiblingDBPath(ts.dbPath, childID)); execModel != "" {
			sub.Model = execModel
		}
	}
	if sub.Result == "" {
		if resText := d.summarizeAntigravitySubagentTranscript(childID); resText != "" {
			sub.Result = resText
		}
	}
	d.upsertAntigravityChildSubagentSession(ts.sessionID, ts.threadID, ts.turnID, itemSnapshot.StartedAtMs, sub)
	res.itemChanged = true
	res.indexDirty = true
	return true
}

type agyWatcherChildStallInput struct {
	ts           agyWatcherTickState
	itemSnapshot *agentproto.TurnItem
	sub          *agentproto.SubagentStateMeta
	childID      string
	maxStepIdx   int64
	extended     bool
	warnAfter    time.Duration
	stallTimeout time.Duration
	stallKind    string
	act          resourcediag.SessionActivity
	actOK        bool
	now          time.Time
}

func (d *Driver) evaluateAntigravityWatcherChildStall(in agyWatcherChildStallInput, res *agyWatcherEvalResult) {
	ts, itemSnapshot, sub, childID, now := in.ts, in.itemSnapshot, in.sub, in.childID, in.now
	prevProgStep, seenProg := ts.progressStep[childID]
	if !seenProg || in.maxStepIdx > prevProgStep || in.extended {
		ts.progressStep[childID] = in.maxStepIdx
		ts.progressAt[childID] = now
		return
	}
	lastProg := ts.progressAt[childID]
	silentFor := now.Sub(lastProg)
	subTitle := strings.TrimSpace(agentsvc.FirstNonEmptyString(sub.Title, sub.Role, itemSnapshot.Text))
	if in.stallTimeout > 0 && silentFor >= in.stallTimeout {
		nowMs := now.UnixMilli()
		reason := agentsvc.FormatDetachedStallTimeoutReason(
			agentsvc.BuildSessionStallState(in.stallKind, lastProg, now, lastProg.Add(in.stallTimeout), subTitle, in.act, in.actOK),
			in.stallTimeout,
		)
		d.svc.EmitSchedulerEventWithID(ts.sessionID, agentsvc.NewEntityID("stall"), agentproto.SchedulerEventMeta{
			Module:       "turn_stall",
			EventKind:    "stall_timeout",
			TargetTurnID: ts.turnID,
			ReasonCode:   in.stallKind,
			Title:        "Auto-stopped stalled background subagent",
			Detail:       reason,
			CreatedAtMs:  nowMs,
		})
		sub.Status = agentproto.SubagentStatusFailed
		sub.CompletedAtMs = nowMs
		if sub.Result == "" {
			sub.Result = reason
		}
		d.upsertAntigravityChildSubagentSession(ts.sessionID, ts.threadID, ts.turnID, itemSnapshot.StartedAtMs, sub)
		res.itemChanged = true
		res.indexDirty = true
		return
	}
	if in.warnAfter > 0 && silentFor >= in.warnAfter {
		var timeoutAt time.Time
		if in.stallTimeout > 0 {
			timeoutAt = lastProg.Add(in.stallTimeout)
		}
		cand := agentsvc.BuildSessionStallState(in.stallKind, lastProg, now, timeoutAt, subTitle, in.act, in.actOK)
		res.stallState = agentsvc.PickEarlierSessionStall(res.stallState, cand)
		if sinceMs := lastProg.UnixMilli(); sinceMs > 0 && (res.stallSinceMs == 0 || sinceMs < res.stallSinceMs) {
			res.stallSinceMs = sinceMs
		}
	}
}

type agyActiveSubagentUpdateArgs struct {
	itemSnapshot  agentproto.TurnItem
	prevStalledMs int64
	prevStall     *agentproto.SessionStallState
	now           time.Time
	allWaiting    bool
	itemChanged   bool
	indexDirty    bool
	stallSinceMs  int64
	stallState    *agentproto.SessionStallState
}

func (d *Driver) emitActiveAntigravitySubagentUpdate(
	ref *agyDetachedToolRef,
	ts agyWatcherTickState,
	args agyActiveSubagentUpdateArgs,
) (bool, time.Duration) {
	wantInterval := ts.interval
	nowMs := args.now.UnixMilli()
	nextStalledMs := args.stallSinceMs
	nextStall := args.stallState
	if args.allWaiting {
		if args.prevStalledMs > 0 {
			nextStalledMs = args.prevStalledMs
		} else {
			nextStalledMs = nowMs
		}
		nextStall = nil
		if backoff := agyDetachedSubagentBackoffInterval; backoff > ts.interval {
			wantInterval = backoff
		}
	} else if nextStalledMs > 0 {
		if backoff := agyDetachedSubagentBackoffInterval; backoff > ts.interval {
			wantInterval = backoff
		}
		if nextStall != nil && nextStall.TimeoutAtMs > 0 {
			// Zero is possible: a wake a hair before the deadline truncates to it.
			if rem := time.Duration(nextStall.TimeoutAtMs-nowMs) * time.Millisecond; rem < wantInterval {
				wantInterval = max(rem, 10*time.Millisecond)
			}
		}
	}
	stallChanged := nextStalledMs != args.prevStalledMs || !agentsvc.EqualSessionStallState(nextStall, args.prevStall)
	if !args.itemChanged && !stallChanged {
		return true, wantInterval
	}

	ref.emitMu.Lock()
	if ref.settled {
		ref.emitMu.Unlock()
		return false, wantInterval
	}
	d.agy.rt.mu.Lock()
	if d.agy.rt.detachedTools[ts.threadID] == nil || d.agy.rt.detachedTools[ts.threadID][ts.toolCallID] != ref {
		d.agy.rt.mu.Unlock()
		ref.emitMu.Unlock()
		return false, wantInterval
	}
	ref.item = agentsvc.CloneTurnItem(args.itemSnapshot)
	ref.stalledSinceMs = nextStalledMs
	ref.stallState = agentproto.CloneSessionStallState(nextStall)
	if args.itemChanged {
		ref.lastOutputAt = args.now
	}
	d.agy.rt.mu.Unlock()
	if args.itemChanged {
		d.updatePersistedAntigravityTurnItem(ts.sessionID, ts.turnID, args.itemSnapshot)
		cp := agentsvc.CloneTurnItem(args.itemSnapshot)
		d.svc.EmitSessionEvent(agentproto.SessionEvent{
			Type: "subagent_updated", SessionID: ts.sessionID, ThreadID: ts.threadID,
			TurnID: ts.turnID, ItemID: cp.ID, Status: cp.Status,
			Text: cp.Text, DurationMs: cp.DurationMs, Item: &cp,
		})
	}
	ref.emitMu.Unlock()
	if args.indexDirty || stallChanged {
		d.svc.NotifyIndexChanged(d.svc.Store().BumpRuntimeRevisionSnapshot())
	}
	return true, wantInterval
}

func (d *Driver) settleAntigravityDetachedSubagent(
	ref *agyDetachedToolRef,
	ts agyWatcherTickState,
	itemSnapshot agentproto.TurnItem,
	now time.Time,
) {
	nowMs := now.UnixMilli()
	if itemSnapshot.CompletedAtMs <= 0 {
		itemSnapshot.CompletedAtMs = nowMs
	}
	if itemSnapshot.DurationMs <= 0 && itemSnapshot.StartedAtMs > 0 && nowMs > itemSnapshot.StartedAtMs {
		itemSnapshot.DurationMs = nowMs - itemSnapshot.StartedAtMs
	}

	var activeOutOfTurn *agyActiveTurnState
	hasRemainingNonDaemonBg := false
	armedPendingWakeup := false
	wakeupDBPath := ""
	wakeupStepIdx := int64(-1)
	removed := false

	d.agy.rt.mu.Lock()
	if curByTool := d.agy.rt.detachedTools[ts.threadID]; curByTool != nil && curByTool[ts.toolCallID] == ref {
		removed = true
		delete(curByTool, ts.toolCallID)
		if len(curByTool) == 0 {
			delete(d.agy.rt.detachedTools, ts.threadID)
		}
		d.recordAntigravitySettledToolsLocked(ts.threadID, []string{ts.toolCallID})
	}
	for _, m := range d.agy.rt.detachedTools {
		for _, r := range m {
			if r != nil && !r.isDaemon && r.sessionID == ts.sessionID {
				hasRemainingNonDaemonBg = true
				break
			}
		}
		if hasRemainingNonDaemonBg {
			break
		}
	}
	if removed {
		curTS := d.agy.rt.activeTurns[ts.threadID]
		if curTS != nil && curTS.isOutOfTurn {
			activeOutOfTurn = curTS
		} else if curTS == nil && !ref.isDaemon && ts.sessionID != "" && agyOutOfTurnWakeupGrace > 0 && itemSnapshot.Status != agentproto.SubagentStatusInterrupted {
			if d.agy.rt.loadedSessions == nil {
				d.agy.rt.loadedSessions = make(map[string]agyLoadedSessionMeta)
			}
			meta, hasMeta := d.agy.rt.loadedSessions[ts.threadID]
			if !hasMeta {
				meta.lastKnownStepIdx = -1
			}
			if !now.Before(meta.suppressOutOfTurnUntil) {
				meta.pendingWakeupSessionID = ts.sessionID
				meta.pendingWakeupUntil = now.Add(agyOutOfTurnWakeupGrace)
				if agyPromptInactivityTimeout > 0 {
					meta.pendingWakeupMaxUntil = now.Add(agyPromptInactivityTimeout)
				} else {
					meta.pendingWakeupMaxUntil = time.Time{}
				}
				meta.pendingWakeupDBPath = ts.dbPath
				stepIdx := max(meta.lastKnownStepIdx, ts.preStepIdx)
				meta.pendingWakeupStepIdx = stepIdx
				d.agy.rt.loadedSessions[ts.threadID] = meta
				armedPendingWakeup = true
				wakeupDBPath = ts.dbPath
				wakeupStepIdx = stepIdx
			}
		}
	}
	d.agy.rt.mu.Unlock()
	if !removed {
		return
	}

	// Persist the settled item before the session can flip back to running, so
	// whoever sees it running again also sees the finished subagent.
	d.updatePersistedAntigravityTurnItem(ts.sessionID, ts.turnID, itemSnapshot)

	promotedOutOfTurn := false
	if armedPendingWakeup && !hasRemainingNonDaemonBg && wakeupDBPath != "" {
		if busy, known := inspectAntigravityConversationBusyFn(wakeupDBPath, wakeupStepIdx); known && busy {
			if d.ensureAntigravityOutOfTurnState(ts.threadID) != nil {
				promotedOutOfTurn = true
			}
		}
	}
	if armedPendingWakeup && !promotedOutOfTurn {
		d.ensureAntigravityPendingWakeupWatcher(ts.sessionID)
	}
	if !armedPendingWakeup && !hasRemainingNonDaemonBg && activeOutOfTurn == nil {
		d.clearIdleAntigravityCycles([]string{ts.sessionID})
	}
	if !promotedOutOfTurn {
		d.svc.NotifyBackgroundWorkChanged()
	}
	if activeOutOfTurn != nil {
		activeOutOfTurn.touchActivity()
		activeOutOfTurn.mu.Lock()
		activeOutOfTurn.sawAssistantAfterTool = false
		activeOutOfTurn.sawUsageAfterAssistant = false
		activeOutOfTurn.mu.Unlock()
		activeOutOfTurn.signalOutOfTurn()
	}

	cp := agentsvc.CloneTurnItem(itemSnapshot)
	ref.emitMu.Lock()
	if !ref.settled {
		ref.settled = true
		d.svc.EmitSessionEvent(agentproto.SessionEvent{
			Type: "subagent_updated", SessionID: ts.sessionID, ThreadID: ts.threadID,
			TurnID: ts.turnID, ItemID: cp.ID, Status: cp.Status,
			Text: cp.Text, DurationMs: cp.DurationMs, Item: &cp,
		})
	}
	ref.emitMu.Unlock()
}
