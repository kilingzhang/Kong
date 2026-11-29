//go:build !ios && !android

package agentsvc

import (
	"kong/internal/agentproto"
	"kong/internal/usagesvc"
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
}

func (s *Service) evaluateAntigravityWatcherChildren(
	ts agyWatcherTickState,
	itemSnapshot *agentproto.TurnItem,
	startedAt, now time.Time,
) (itemChanged, indexDirty bool) {
	nowMs := now.UnixMilli()
	hardTimedOut := agyDetachedCommandMaxDuration > 0 && now.Sub(startedAt) >= agyDetachedCommandMaxDuration
	swarmMembers, _ := usagesvc.InspectAntigravitySwarmMembers(ts.dbPath)

	for i := range itemSnapshot.Subagents {
		sub := &itemSnapshot.Subagents[i]
		if agentproto.IsSubagentSettledStatus(sub.Status) {
			continue
		}
		childID := strings.TrimSpace(sub.ThreadID)
		if childID == "" {
			if hardTimedOut {
				sub.Status = agentproto.SubagentStatusFailed
				sub.CompletedAtMs = nowMs
				itemChanged = true
			}
			continue
		}
		if hardTimedOut {
			sub.Status = agentproto.SubagentStatusFailed
			sub.CompletedAtMs = nowMs
			if sub.Result == "" {
				if resText := s.summarizeAntigravitySubagentTranscript(childID); resText != "" {
					sub.Result = resText
				}
			}
			s.upsertAntigravityChildSubagentSession(ts.sessionID, ts.threadID, ts.turnID, itemSnapshot.StartedAtMs, sub)
			itemChanged = true
			indexDirty = true
			continue
		}
		if settledSwarm, swarmSt := applyAntigravitySwarmMemberSettlement(swarmMembers, sub, nowMs); settledSwarm {
			delete(ts.waitingSince, childID)
			delete(ts.waitingStep, childID)
			sub.Status = swarmSt
			if sub.Result == "" {
				if resText := s.summarizeAntigravitySubagentTranscript(childID); resText != "" {
					sub.Result = resText
				}
			}
			s.upsertAntigravityChildSubagentSession(ts.sessionID, ts.threadID, ts.turnID, itemSnapshot.StartedAtMs, sub)
			itemChanged = true
			indexDirty = true
			continue
		}

		childDB := antigravitySiblingDBPath(ts.dbPath, childID)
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
				if resText := s.summarizeAntigravitySubagentTranscript(childID); resText != "" {
					sub.Result = resText
				}
			}
			s.upsertAntigravityChildSubagentSession(ts.sessionID, ts.threadID, ts.turnID, itemSnapshot.StartedAtMs, sub)
			itemChanged = true
			indexDirty = true
			continue
		}

		if !st.Busy {
			delete(ts.waitingSince, childID)
			delete(ts.waitingStep, childID)
			nextStatus := agentproto.SubagentStatusCompleted
			if st.Failed {
				nextStatus = agentproto.SubagentStatusFailed
			}
			sub.Status = nextStatus
			sub.CompletedAtMs = nowMs
			if resText := s.summarizeAntigravitySubagentTranscript(childID); resText != "" {
				sub.Result = resText
			}
			s.upsertAntigravityChildSubagentSession(ts.sessionID, ts.threadID, ts.turnID, itemSnapshot.StartedAtMs, sub)
			itemChanged = true
			indexDirty = true
			continue
		}

		if st.WaitingApproval {
			prevStep, seen := ts.waitingStep[childID]
			if !seen || prevStep != st.MaxStepIdx {
				ts.waitingStep[childID] = st.MaxStepIdx
				ts.waitingSince[childID] = now
			}
			if now.Sub(ts.waitingSince[childID]) >= agyDetachedSubagentWaitingGrace && sub.Status != agentproto.SubagentStatusWaiting {
				sub.Status = agentproto.SubagentStatusWaiting
				s.upsertAntigravityChildSubagentSession(ts.sessionID, ts.threadID, ts.turnID, itemSnapshot.StartedAtMs, sub)
				itemChanged = true
				indexDirty = true
			}
		} else {
			delete(ts.waitingSince, childID)
			delete(ts.waitingStep, childID)
			if sub.Status == agentproto.SubagentStatusWaiting {
				sub.Status = agentproto.SubagentStatusRunning
				s.upsertAntigravityChildSubagentSession(ts.sessionID, ts.threadID, ts.turnID, itemSnapshot.StartedAtMs, sub)
				itemChanged = true
				indexDirty = true
			}
		}
	}

	aggStatus, _, _ := computeAggregateAntigravitySubagentStatus(itemSnapshot.Subagents)
	if itemSnapshot.Status != aggStatus {
		itemSnapshot.Status = aggStatus
		itemChanged = true
	}
	return itemChanged, indexDirty
}

type agyActiveSubagentUpdateArgs struct {
	itemSnapshot  agentproto.TurnItem
	prevStalledMs int64
	now           time.Time
	allWaiting    bool
	itemChanged   bool
	indexDirty    bool
}

func (s *Service) emitActiveAntigravitySubagentUpdate(
	ref *agyDetachedToolRef,
	ts agyWatcherTickState,
	args agyActiveSubagentUpdateArgs,
) (bool, time.Duration) {
	wantInterval := ts.interval
	nowMs := args.now.UnixMilli()
	nextStalledMs := int64(0)
	if args.allWaiting {
		if args.prevStalledMs > 0 {
			nextStalledMs = args.prevStalledMs
		} else {
			nextStalledMs = nowMs
		}
		if backoff := agyDetachedSubagentBackoffInterval; backoff > ts.interval {
			wantInterval = backoff
		}
	}
	stallChanged := nextStalledMs != args.prevStalledMs
	if !args.itemChanged && !stallChanged {
		return true, wantInterval
	}

	ref.emitMu.Lock()
	if ref.settled {
		ref.emitMu.Unlock()
		return false, wantInterval
	}
	s.agy.rt.mu.Lock()
	if s.agy.rt.detachedTools[ts.threadID] == nil || s.agy.rt.detachedTools[ts.threadID][ts.toolCallID] != ref {
		s.agy.rt.mu.Unlock()
		ref.emitMu.Unlock()
		return false, wantInterval
	}
	ref.item = cloneTurnItem(args.itemSnapshot)
	ref.stalledSinceMs = nextStalledMs
	if args.itemChanged {
		ref.lastOutputAt = args.now
	}
	s.agy.rt.mu.Unlock()
	if args.itemChanged {
		s.updatePersistedAntigravityTurnItem(ts.sessionID, ts.turnID, args.itemSnapshot)
		cp := cloneTurnItem(args.itemSnapshot)
		s.emitEvent(agentproto.SessionEvent{
			Type: "subagent_updated", SessionID: ts.sessionID, ThreadID: ts.threadID,
			TurnID: ts.turnID, ItemID: cp.ID, Status: cp.Status,
			Text: cp.Text, DurationMs: cp.DurationMs, Item: &cp,
		})
	}
	ref.emitMu.Unlock()
	if args.indexDirty || stallChanged {
		s.notifyIndexChanged(s.store.BumpRuntimeRevisionSnapshot())
	}
	return true, wantInterval
}

func (s *Service) settleAntigravityDetachedSubagent(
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

	s.agy.rt.mu.Lock()
	if curByTool := s.agy.rt.detachedTools[ts.threadID]; curByTool != nil && curByTool[ts.toolCallID] == ref {
		removed = true
		delete(curByTool, ts.toolCallID)
		if len(curByTool) == 0 {
			delete(s.agy.rt.detachedTools, ts.threadID)
		}
		s.recordAntigravitySettledToolsLocked(ts.threadID, []string{ts.toolCallID})
	}
	for _, m := range s.agy.rt.detachedTools {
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
		curTS := s.agy.rt.activeTurns[ts.threadID]
		if curTS != nil && curTS.isOutOfTurn {
			activeOutOfTurn = curTS
		} else if curTS == nil && !ref.isDaemon && ts.sessionID != "" && agyOutOfTurnWakeupGrace > 0 {
			if s.agy.rt.loadedSessions == nil {
				s.agy.rt.loadedSessions = make(map[string]agyLoadedSessionMeta)
			}
			meta, hasMeta := s.agy.rt.loadedSessions[ts.threadID]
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
				s.agy.rt.loadedSessions[ts.threadID] = meta
				armedPendingWakeup = true
				wakeupDBPath = ts.dbPath
				wakeupStepIdx = stepIdx
			}
		}
	}
	s.agy.rt.mu.Unlock()
	if !removed {
		return
	}

	promotedOutOfTurn := false
	if armedPendingWakeup && !hasRemainingNonDaemonBg && wakeupDBPath != "" {
		if busy, known := inspectAntigravityConversationBusyFn(wakeupDBPath, wakeupStepIdx); known && busy {
			if s.ensureAntigravityOutOfTurnState(ts.threadID) != nil {
				promotedOutOfTurn = true
			}
		}
	}
	if armedPendingWakeup && !promotedOutOfTurn {
		s.ensureAntigravityPendingWakeupWatcher(ts.sessionID)
	}
	if !armedPendingWakeup && !hasRemainingNonDaemonBg && activeOutOfTurn == nil {
		s.clearIdleAntigravityCycles([]string{ts.sessionID})
	}
	if !promotedOutOfTurn {
		s.notifyBackgroundWorkChanged()
	}
	if activeOutOfTurn != nil {
		activeOutOfTurn.touchActivity()
		activeOutOfTurn.mu.Lock()
		activeOutOfTurn.sawAssistantAfterTool = false
		activeOutOfTurn.sawUsageAfterAssistant = false
		activeOutOfTurn.mu.Unlock()
		activeOutOfTurn.signalOutOfTurn()
	}

	s.updatePersistedAntigravityTurnItem(ts.sessionID, ts.turnID, itemSnapshot)
	cp := cloneTurnItem(itemSnapshot)
	ref.emitMu.Lock()
	if !ref.settled {
		ref.settled = true
		s.emitEvent(agentproto.SessionEvent{
			Type: "subagent_updated", SessionID: ts.sessionID, ThreadID: ts.threadID,
			TurnID: ts.turnID, ItemID: cp.ID, Status: cp.Status,
			Text: cp.Text, DurationMs: cp.DurationMs, Item: &cp,
		})
	}
	ref.emitMu.Unlock()
}
