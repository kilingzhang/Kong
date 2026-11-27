//go:build !ios && !android

package agentsvc

import (
	"context"
	"kong/internal/usagesvc"
	"path/filepath"
	"strings"
	"time"
)

func isSpinnerOnlyLine(s string) bool {
	for _, r := range s {
		switch {
		case r >= 0x2800 && r <= 0x28ff: // Braille spinner frames (gh, npm, etc.)
		case r == '|' || r == '/' || r == '-' || r == '\\' || r == '.' || r == ' ':
		default:
			return false
		}
	}
	return true
}

func antigravitySiblingDBPath(parentDBPath, childConvID string) string {
	parentDBPath = strings.TrimSpace(parentDBPath)
	childConvID = strings.TrimSpace(childConvID)
	if parentDBPath == "" || !isSafeAntigravityThreadID(childConvID) {
		return ""
	}
	return filepath.Join(filepath.Dir(parentDBPath), childConvID+".db")
}

func (s *Service) upsertAntigravityChildSubagentSession(
	parentSessionID, parentThreadID, parentTurnID string,
	fallbackStartMs int64,
	sub *SubagentStateMeta,
) (created bool, changed bool) {
	if s == nil || sub == nil || strings.TrimSpace(sub.ThreadID) == "" || strings.TrimSpace(parentSessionID) == "" {
		return false, false
	}
	convID := strings.TrimSpace(sub.ThreadID)
	status := strings.ToLower(strings.TrimSpace(sub.Status))
	if status == "" {
		status = SubagentStatusRunning
	}
	if sub.SubagentID == "" || !strings.Contains(sub.SubagentID, convID) {
		sub.SubagentID = "antigravity:" + convID
	}
	if sub.Title == "" {
		sub.Title = FormatSubagentDisplayTitle("", sub.Role, sub.Message, convID)
	}
	startMs := firstNonZeroInt64(sub.StartedAtMs, fallbackStartMs)
	completedMs := sub.CompletedAtMs
	if IsSubagentSettledStatus(status) && completedMs <= 0 {
		completedMs = time.Now().UnixMilli()
		sub.CompletedAtMs = completedMs
	}
	childSess, _, wasCreated, uErr := s.store.UpsertSubagentSession(UpsertSubagentSessionOptions{
		ParentSessionID: parentSessionID,
		ParentThreadID:  parentThreadID,
		ParentTurnID:    parentTurnID,
		ThreadID:        convID,
		SubagentID:      sub.SubagentID,
		Role:            sub.Role,
		Title:           sub.Title,
		Origin:          SubagentOriginProviderNative,
		Model:           sub.Model,
		Status:          status,
		Prompt:          sub.Message,
		Result:          sub.Result,
		StartedAtMs:     startMs,
		CompletedAtMs:   completedMs,
	})
	if uErr != nil {
		return false, false
	}
	prevSessID := sub.SessionID
	sub.SessionID = childSess.ID
	if childSess.UserSelection.Driver != DriverACP || childSess.UserSelection.ProviderInstanceID != "acp:antigravity" {
		_, _, _ = s.store.UpdateSession(childSess.ID, func(st *Session) {
			st.UserSelection.Driver = DriverACP
			st.UserSelection.ProviderInstanceID = "acp:antigravity"
		})
	}
	return wasCreated, wasCreated || prevSessID != sub.SessionID
}

func (s *Service) syncAntigravitySubagentSessions(
	parentSessionID, parentThreadID, parentTurnID string,
	fallbackStartMs int64,
	it *TurnItem,
) (anyCreated bool, anyChanged bool) {
	if it == nil || len(it.Subagents) == 0 {
		return false, false
	}
	for i := range it.Subagents {
		if strings.TrimSpace(it.Subagents[i].ThreadID) == "" {
			continue
		}
		created, changed := s.upsertAntigravityChildSubagentSession(parentSessionID, parentThreadID, parentTurnID, fallbackStartMs, &it.Subagents[i])
		if created {
			anyCreated = true
		}
		if changed {
			anyChanged = true
		}
	}
	return anyCreated, anyChanged
}

func computeAggregateAntigravitySubagentStatus(subs []SubagentStateMeta) (status string, anyActive bool, allWaiting bool) {
	if len(subs) == 0 {
		return SubagentStatusCompleted, false, false
	}
	var runningCount, waitingCount, failedCount, interruptedCount, completedCount int
	for _, sub := range subs {
		switch strings.ToLower(strings.TrimSpace(sub.Status)) {
		case SubagentStatusSpawning, SubagentStatusRunning, "":
			runningCount++
		case SubagentStatusWaiting:
			waitingCount++
		case SubagentStatusFailed:
			failedCount++
		case SubagentStatusInterrupted:
			interruptedCount++
		default:
			completedCount++
		}
	}
	if runningCount > 0 {
		return SubagentStatusRunning, true, false
	}
	if waitingCount > 0 {
		return SubagentStatusWaiting, true, true
	}
	if failedCount > 0 && completedCount == 0 {
		return SubagentStatusFailed, false, false
	}
	if interruptedCount > 0 && completedCount == 0 && failedCount == 0 {
		return SubagentStatusInterrupted, false, false
	}
	return SubagentStatusCompleted, false, false
}

func (s *Service) startAntigravityDetachedSubagentWatcher(ref *agyDetachedToolRef) {
	if ref == nil || ref.toolCallID == "" {
		return
	}
	interval := agyDetachedSubagentPollInterval
	if interval <= 0 {
		return
	}
	watchCtx, cancel := context.WithCancel(context.Background())
	s.agy.rt.mu.Lock()
	byTool := s.agy.rt.detachedTools[ref.threadID]
	if byTool == nil || byTool[ref.toolCallID] != ref {
		s.agy.rt.mu.Unlock()
		cancel()
		return
	}
	ref.tailCancel = cancel
	sessionID := ref.sessionID
	threadID := ref.threadID
	turnID := ref.turnID
	toolCallID := ref.toolCallID
	dbPath := ref.dbPath
	preStepIdx := ref.preStepIdx
	s.agy.rt.mu.Unlock()

	go func() {
		defer cancel()
		waitingSince := make(map[string]time.Time)
		waitingStep := make(map[string]int64)

		pollOnce := func() (bool, time.Duration) {
			wantInterval := interval
			s.agy.rt.mu.Lock()
			stillActive := s.agy.rt.detachedTools[threadID] != nil && s.agy.rt.detachedTools[threadID][toolCallID] == ref
			var itemSnapshot TurnItem
			var startedAt time.Time
			var prevStalledMs int64
			if stillActive {
				itemSnapshot = cloneTurnItem(ref.item)
				startedAt = ref.startedAt
				prevStalledMs = ref.stalledSinceMs
			}
			s.agy.rt.mu.Unlock()
			if !stillActive {
				return false, wantInterval
			}

			now := time.Now()
			nowMs := now.UnixMilli()
			if startedAt.IsZero() {
				if itemSnapshot.StartedAtMs > 0 {
					startedAt = time.UnixMilli(itemSnapshot.StartedAtMs)
				} else {
					startedAt = now
				}
			}

			hardTimedOut := agyDetachedCommandMaxDuration > 0 && now.Sub(startedAt) >= agyDetachedCommandMaxDuration
			swarmMembers, _ := usagesvc.InspectAntigravitySwarmMembers(dbPath)
			itemChanged := false
			indexDirty := false

			for i := range itemSnapshot.Subagents {
				sub := &itemSnapshot.Subagents[i]
				if IsSubagentSettledStatus(sub.Status) {
					continue
				}
				childID := strings.TrimSpace(sub.ThreadID)
				if childID == "" {
					if hardTimedOut {
						sub.Status = SubagentStatusFailed
						sub.CompletedAtMs = nowMs
						itemChanged = true
					}
					continue
				}
				if hardTimedOut {
					sub.Status = SubagentStatusFailed
					sub.CompletedAtMs = nowMs
					if sub.Result == "" {
						if resText := s.summarizeAntigravitySubagentTranscript(childID); resText != "" {
							sub.Result = resText
						}
					}
					s.upsertAntigravityChildSubagentSession(sessionID, threadID, turnID, itemSnapshot.StartedAtMs, sub)
					itemChanged = true
					indexDirty = true
					continue
				}
				if settledSwarm, swarmSt := applyAntigravitySwarmMemberSettlement(swarmMembers, sub, nowMs); settledSwarm {
					delete(waitingSince, childID)
					delete(waitingStep, childID)
					sub.Status = swarmSt
					if sub.Result == "" {
						if resText := s.summarizeAntigravitySubagentTranscript(childID); resText != "" {
							sub.Result = resText
						}
					}
					s.upsertAntigravityChildSubagentSession(sessionID, threadID, turnID, itemSnapshot.StartedAtMs, sub)
					itemChanged = true
					indexDirty = true
					continue
				}

				childDB := antigravitySiblingDBPath(dbPath, childID)
				st := inspectAntigravityConversationStateFn(childDB, -1)
				if !st.Known {
					childStart := startedAt
					if sub.StartedAtMs > 0 {
						childStart = time.UnixMilli(sub.StartedAtMs)
					}
					if agyDetachedSubagentSpawnGrace > 0 && now.Sub(childStart) < agyDetachedSubagentSpawnGrace {
						continue
					}
					// Child DB never appeared within spawn grace; settle cleanly so background count cannot leak.
					sub.Status = SubagentStatusCompleted
					sub.CompletedAtMs = nowMs
					if sub.Result == "" {
						if resText := s.summarizeAntigravitySubagentTranscript(childID); resText != "" {
							sub.Result = resText
						}
					}
					s.upsertAntigravityChildSubagentSession(sessionID, threadID, turnID, itemSnapshot.StartedAtMs, sub)
					itemChanged = true
					indexDirty = true
					continue
				}

				if !st.Busy {
					delete(waitingSince, childID)
					delete(waitingStep, childID)
					nextStatus := SubagentStatusCompleted
					if st.Failed {
						nextStatus = SubagentStatusFailed
					}
					sub.Status = nextStatus
					sub.CompletedAtMs = nowMs
					if resText := s.summarizeAntigravitySubagentTranscript(childID); resText != "" {
						sub.Result = resText
					}
					s.upsertAntigravityChildSubagentSession(sessionID, threadID, turnID, itemSnapshot.StartedAtMs, sub)
					itemChanged = true
					indexDirty = true
					continue
				}

				// Child is still busy; detect persistent WAITING(9) approval stalls.
				if st.WaitingApproval {
					prevStep, seen := waitingStep[childID]
					if !seen || prevStep != st.MaxStepIdx {
						waitingStep[childID] = st.MaxStepIdx
						waitingSince[childID] = now
					}
					if now.Sub(waitingSince[childID]) >= agyDetachedSubagentWaitingGrace && sub.Status != SubagentStatusWaiting {
						sub.Status = SubagentStatusWaiting
						s.upsertAntigravityChildSubagentSession(sessionID, threadID, turnID, itemSnapshot.StartedAtMs, sub)
						itemChanged = true
						indexDirty = true
					}
				} else {
					delete(waitingSince, childID)
					delete(waitingStep, childID)
					if sub.Status == SubagentStatusWaiting {
						sub.Status = SubagentStatusRunning
						s.upsertAntigravityChildSubagentSession(sessionID, threadID, turnID, itemSnapshot.StartedAtMs, sub)
						itemChanged = true
						indexDirty = true
					}
				}
			}

			aggStatus, anyActive, allWaiting := computeAggregateAntigravitySubagentStatus(itemSnapshot.Subagents)
			if itemSnapshot.Status != aggStatus {
				itemSnapshot.Status = aggStatus
				itemChanged = true
			}

			if anyActive {
				nextStalledMs := int64(0)
				if allWaiting {
					if prevStalledMs > 0 {
						nextStalledMs = prevStalledMs
					} else {
						nextStalledMs = nowMs
					}
					if backoff := agyDetachedSubagentBackoffInterval; backoff > interval {
						wantInterval = backoff
					}
				}
				stallChanged := nextStalledMs != prevStalledMs
				if itemChanged || stallChanged {
					ref.emitMu.Lock()
					if ref.settled {
						ref.emitMu.Unlock()
						return false, wantInterval
					}
					s.agy.rt.mu.Lock()
					if s.agy.rt.detachedTools[threadID] == nil || s.agy.rt.detachedTools[threadID][toolCallID] != ref {
						s.agy.rt.mu.Unlock()
						ref.emitMu.Unlock()
						return false, wantInterval
					}
					ref.item = cloneTurnItem(itemSnapshot)
					ref.stalledSinceMs = nextStalledMs
					if itemChanged {
						ref.lastOutputAt = now
					}
					s.agy.rt.mu.Unlock()
					if itemChanged {
						s.updatePersistedAntigravityTurnItem(sessionID, turnID, itemSnapshot)
						cp := cloneTurnItem(itemSnapshot)
						s.emitEvent(SessionEvent{
							Type:       "subagent_updated",
							SessionID:  sessionID,
							ThreadID:   threadID,
							TurnID:     turnID,
							ItemID:     cp.ID,
							Status:     cp.Status,
							Text:       cp.Text,
							DurationMs: cp.DurationMs,
							Item:       &cp,
						})
					}
					ref.emitMu.Unlock()
					if indexDirty || stallChanged {
						s.notifyIndexChanged(s.withPendingCounts(s.store.Snapshot()))
					}
				}
				return true, wantInterval
			}

			// All children in this detached subagent item have settled!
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
			if curByTool := s.agy.rt.detachedTools[threadID]; curByTool != nil && curByTool[toolCallID] == ref {
				removed = true
				delete(curByTool, toolCallID)
				if len(curByTool) == 0 {
					delete(s.agy.rt.detachedTools, threadID)
				}
				s.recordAntigravitySettledToolsLocked(threadID, []string{toolCallID})
			}
			for _, m := range s.agy.rt.detachedTools {
				for _, r := range m {
					if r != nil && !r.isDaemon && r.sessionID == sessionID {
						hasRemainingNonDaemonBg = true
						break
					}
				}
				if hasRemainingNonDaemonBg {
					break
				}
			}
			if removed {
				curTS := s.agy.rt.activeTurns[threadID]
				if curTS != nil && curTS.isOutOfTurn {
					activeOutOfTurn = curTS
				} else if curTS == nil && !ref.isDaemon && sessionID != "" && agyOutOfTurnWakeupGrace > 0 {
					if s.agy.rt.loadedSessions == nil {
						s.agy.rt.loadedSessions = make(map[string]agyLoadedSessionMeta)
					}
					meta, hasMeta := s.agy.rt.loadedSessions[threadID]
					if !hasMeta {
						meta.lastKnownStepIdx = -1
					}
					if !now.Before(meta.suppressOutOfTurnUntil) {
						meta.pendingWakeupSessionID = sessionID
						meta.pendingWakeupUntil = now.Add(agyOutOfTurnWakeupGrace)
						if agyPromptInactivityTimeout > 0 {
							meta.pendingWakeupMaxUntil = now.Add(agyPromptInactivityTimeout)
						} else {
							meta.pendingWakeupMaxUntil = time.Time{}
						}
						meta.pendingWakeupDBPath = dbPath
						stepIdx := max(meta.lastKnownStepIdx, preStepIdx)
						meta.pendingWakeupStepIdx = stepIdx
						s.agy.rt.loadedSessions[threadID] = meta
						armedPendingWakeup = true
						wakeupDBPath = dbPath
						wakeupStepIdx = stepIdx
					}
				}
			}
			s.agy.rt.mu.Unlock()
			if !removed {
				return false, wantInterval
			}

			promotedOutOfTurn := false
			if armedPendingWakeup && !hasRemainingNonDaemonBg && wakeupDBPath != "" {
				if busy, known := inspectAntigravityConversationBusyFn(wakeupDBPath, wakeupStepIdx); known && busy {
					if s.ensureAntigravityOutOfTurnState(threadID) != nil {
						promotedOutOfTurn = true
					}
				}
			}
			if armedPendingWakeup && !promotedOutOfTurn {
				s.ensureAntigravityPendingWakeupWatcher(sessionID)
			}
			if !armedPendingWakeup && !hasRemainingNonDaemonBg && activeOutOfTurn == nil {
				s.clearIdleAntigravityCycles([]string{sessionID})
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

			s.updatePersistedAntigravityTurnItem(sessionID, turnID, itemSnapshot)
			cp := cloneTurnItem(itemSnapshot)
			ref.emitMu.Lock()
			if !ref.settled {
				ref.settled = true
				s.emitEvent(SessionEvent{
					Type:       "subagent_updated",
					SessionID:  sessionID,
					ThreadID:   threadID,
					TurnID:     turnID,
					ItemID:     cp.ID,
					Status:     cp.Status,
					Text:       cp.Text,
					DurationMs: cp.DurationMs,
					Item:       &cp,
				})
			}
			ref.emitMu.Unlock()
			return false, wantInterval
		}

		keepGoing, currentInterval := pollOnce()
		if !keepGoing {
			return
		}
		ticker := time.NewTicker(currentInterval)
		defer ticker.Stop()
		for {
			select {
			case <-watchCtx.Done():
				return
			case <-ticker.C:
				ok, nextInterval := pollOnce()
				if !ok {
					return
				}
				if nextInterval != currentInterval {
					currentInterval = nextInterval
					ticker.Reset(currentInterval)
				}
			}
		}
	}()
}

func isAntigravitySubagentPlaceholderTitle(s string) bool {
	trimmed := strings.TrimRight(strings.ToLower(strings.TrimSpace(s)), "? ")
	switch trimmed {
	case "", "antigravity subagent", "antigravity subagent batch",
		"invoke_subagent", "run invoke_subagent", "running invoke_subagent",
		"start_subagent", "run start_subagent", "running start_subagent":
		return true
	default:
		return false
	}
}

func (s *Service) reconcileAntigravitySubagentFromDB(
	dbPath string,
	turnStartedAtMs int64,
	it *TurnItem,
	launches []usagesvc.AntigravitySubagentLaunch,
	used map[string]bool,
) bool {
	if it == nil || len(launches) == 0 {
		return false
	}
	bound := s.bindAntigravitySubagentLaunches(it, turnStartedAtMs, SubagentStatusRunning, launches, used)
	if !bound && !hasAntigravityAsyncChildThreads(*it) {
		return false
	}
	swarmMembers, _ := usagesvc.InspectAntigravitySwarmMembers(dbPath)
	now := time.Now()
	nowMs := now.UnixMilli()
	anyActive := false
	for j := range it.Subagents {
		sub := &it.Subagents[j]
		childID := strings.TrimSpace(sub.ThreadID)
		if childID == "" {
			continue
		}
		if sub.Status == SubagentStatusFailed || sub.Status == SubagentStatusInterrupted || sub.Status == "declined" {
			continue
		}
		if settledSwarm, swarmSt := applyAntigravitySwarmMemberSettlement(swarmMembers, sub, nowMs); settledSwarm {
			sub.Status = swarmSt
			if sub.Result == "" {
				if resText := s.summarizeAntigravitySubagentTranscript(childID); resText != "" {
					sub.Result = resText
				}
			}
			continue
		}
		childDB := antigravitySiblingDBPath(dbPath, childID)
		st := inspectAntigravityConversationStateFn(childDB, -1)
		if st.Known && !st.Busy {
			if st.Failed {
				sub.Status = SubagentStatusFailed
			} else {
				sub.Status = SubagentStatusCompleted
			}
			if sub.CompletedAtMs <= 0 {
				sub.CompletedAtMs = nowMs
			}
			if sub.Result == "" {
				if resText := s.summarizeAntigravitySubagentTranscript(childID); resText != "" {
					sub.Result = resText
				}
			}
			continue
		}
		if (st.Known && st.Busy) || (bound && dbPath != "") {
			childStart := time.UnixMilli(firstNonZeroInt64(sub.StartedAtMs, it.StartedAtMs, turnStartedAtMs))
			if st.Busy || agyDetachedSubagentSpawnGrace <= 0 || now.Sub(childStart) < agyDetachedSubagentSpawnGrace {
				anyActive = true
				sub.Status = SubagentStatusRunning
				sub.CompletedAtMs = 0
				continue
			}
		}
		sub.Status = SubagentStatusCompleted
		if sub.CompletedAtMs <= 0 {
			sub.CompletedAtMs = nowMs
		}
		if sub.Result == "" {
			if resText := s.summarizeAntigravitySubagentTranscript(childID); resText != "" {
				sub.Result = resText
			}
		}
	}
	if anyActive {
		it.Status = "running"
		it.CompletedAtMs = 0
		it.DurationMs = 0
		return true
	}
	aggStatus, _, _ := computeAggregateAntigravitySubagentStatus(it.Subagents)
	it.Status = aggStatus
	if it.CompletedAtMs <= 0 {
		it.CompletedAtMs = nowMs
	}
	return false
}

func (s *Service) bindAntigravitySubagentLaunches(
	it *TurnItem,
	turnStartedAtMs int64,
	defaultStatus string,
	launches []usagesvc.AntigravitySubagentLaunch,
	used map[string]bool,
) bool {
	if it == nil || len(launches) == 0 {
		return false
	}
	// Mark any ThreadIDs already attached directly from live ACP launch receipts so fallback matching never duplicates them.
	for _, sub := range it.Subagents {
		if tid := strings.TrimSpace(sub.ThreadID); tid != "" {
			used[tid] = true
		}
	}
	var matched []usagesvc.AntigravitySubagentLaunch
	for _, ln := range launches {
		if ln.ConversationID == "" || used[ln.ConversationID] {
			continue
		}
		if ln.ToolCallID != "" && ln.ToolCallID == it.ID {
			matched = append(matched, ln)
		}
	}
	if len(matched) == 0 {
		need := 0
		for _, sub := range it.Subagents {
			if strings.TrimSpace(sub.ThreadID) == "" {
				need++
			}
		}
		if len(it.Subagents) == 0 {
			need = 1
		}
		if need == 0 {
			return false
		}
		for _, ln := range launches {
			if ln.ConversationID == "" || used[ln.ConversationID] {
				continue
			}
			if ln.ToolCallID != "" && ln.ToolCallID != it.ID {
				continue
			}
			matched = append(matched, ln)
			if len(matched) >= need {
				break
			}
		}
	}
	if len(matched) == 0 {
		return false
	}

	// Count currently unbound placeholder entries before expanding.
	unbound := 0
	for _, sub := range it.Subagents {
		if strings.TrimSpace(sub.ThreadID) == "" {
			unbound++
		}
	}
	for unbound < len(matched) {
		it.Subagents = append(it.Subagents, SubagentStateMeta{
			Origin:      SubagentOriginProviderNative,
			Status:      defaultStatus,
			StartedAtMs: firstNonZeroInt64(it.StartedAtMs, turnStartedAtMs),
		})
		unbound++
	}

	bound := false
	matchIdx := 0
	for j := range it.Subagents {
		if strings.TrimSpace(it.Subagents[j].ThreadID) != "" || matchIdx >= len(matched) {
			continue
		}
		ln := matched[matchIdx]
		matchIdx++
		used[ln.ConversationID] = true
		it.Subagents[j].ThreadID = ln.ConversationID
		it.Subagents[j].SubagentID = "antigravity:" + ln.ConversationID
		if it.Subagents[j].Origin == "" {
			it.Subagents[j].Origin = SubagentOriginProviderNative
		}
		if it.Subagents[j].Role == "" && ln.Role != "" {
			it.Subagents[j].Role = ln.Role
		}
		if (it.Subagents[j].Message == "" || isAntigravitySubagentPlaceholderTitle(it.Subagents[j].Message)) && ln.Prompt != "" {
			it.Subagents[j].Message = ln.Prompt
		}
		if isAntigravitySubagentPlaceholderTitle(it.Subagents[j].Title) {
			it.Subagents[j].Title = FormatSubagentDisplayTitle("", it.Subagents[j].Role, firstNonEmptyString(ln.Prompt, it.Subagents[j].Message), ln.ConversationID)
		}
		if it.Subagents[j].Status == "" {
			it.Subagents[j].Status = defaultStatus
		}
		bound = true
	}
	if bound && isAntigravitySubagentPlaceholderTitle(it.Text) {
		var roles []string
		for _, sub := range it.Subagents {
			if r := strings.TrimSpace(sub.Role); r != "" {
				roles = append(roles, r)
			}
		}
		if len(roles) > 0 {
			it.Text = strings.Join(roles, ", ")
		}
	}
	return bound
}

func (s *Service) enrichAntigravitySubagentItem(
	sessionID, threadID, turnID string,
	turnStartedAtMs int64,
	terminalStatus string,
	it *TurnItem,
	launches []usagesvc.AntigravitySubagentLaunch,
	used map[string]bool,
) bool {
	if it == nil || len(launches) == 0 {
		return false
	}
	bound := s.bindAntigravitySubagentLaunches(it, turnStartedAtMs, terminalStatus, launches, used)
	if !bound {
		return false
	}
	nowMs := time.Now().UnixMilli()
	for j := range it.Subagents {
		convID := strings.TrimSpace(it.Subagents[j].ThreadID)
		if convID == "" {
			continue
		}
		it.Subagents[j].Status = terminalStatus
		if it.Subagents[j].CompletedAtMs <= 0 {
			it.Subagents[j].CompletedAtMs = nowMs
		}
		if it.Subagents[j].Result == "" {
			if resText := s.summarizeAntigravitySubagentTranscript(convID); resText != "" {
				it.Subagents[j].Result = resText
			}
		}
		s.upsertAntigravityChildSubagentSession(sessionID, threadID, turnID, turnStartedAtMs, &it.Subagents[j])
	}
	return true
}
