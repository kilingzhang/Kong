//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"
)

func (s *Service) handleAntigravityDetachedToolUpdate(threadID string, raw json.RawMessage) bool {
	var u agyRawToolUpdate
	if json.Unmarshal(raw, &u) != nil || strings.TrimSpace(u.ToolCallID) == "" {
		return false
	}

	s.agy.rt.mu.Lock()
	byTool := s.agy.rt.detachedTools[threadID]
	ref := byTool[u.ToolCallID]
	if ref == nil {
		s.agy.rt.mu.Unlock()
		return false
	}
	prev := cloneTurnItem(ref.item)
	var cachedEdit *agyCachedEditDiff
	if ref.cachedEdit != nil {
		cp := *ref.cachedEdit
		cachedEdit = &cp
	}
	projectRoot := ref.projectRoot
	sessionID := ref.sessionID
	turnID := ref.turnID
	dbPath := ref.dbPath
	preStepIdx := ref.preStepIdx
	isDaemon := ref.isDaemon
	s.agy.rt.mu.Unlock()

	if u.Title != nil {
		bounded := boundAntigravityToolText(*u.Title, agyToolTextLimit)
		u.Title = &bounded
	}
	if len(u.RawInput) > 0 {
		if extractAntigravityToolIsDaemon(u.RawInput) {
			isDaemon = true
		}
		u.RawInput = sanitizeAntigravityJSONPayload(u.RawInput, agyPayloadTextBudget)
	}
	if len(u.RawOutput) > 0 {
		u.RawOutput = sanitizeAntigravityJSONPayload(u.RawOutput, agyPayloadTextBudget)
	}
	if len(u.Content) > 0 {
		u.Content = sanitizeAntigravityJSONPayload(u.Content, 32_000)
	}
	if len(u.Meta) > 0 {
		u.Meta = sanitizeAntigravityMetaMap(u.Meta)
	}

	merged, _, newCachedEdit := mergeAntigravityToolItemWithEditCache(prev, u, projectRoot, cachedEdit)
	settled := merged.Status == "completed" || merged.Status == "failed" || merged.Status == "declined" || merged.Status == "interrupted"
	if settled && merged.DurationMs <= 0 {
		merged.DurationMs = s.takeThoughtDurationMs(sessionID, turnID, merged.ID)
		if merged.DurationMs <= 0 && merged.StartedAtMs > 0 {
			if dur := time.Now().UnixMilli() - merged.StartedAtMs; dur > 0 {
				merged.DurationMs = dur
			}
		}
	}
	if settled && (merged.Kind == "subagent" || merged.Kind == "collab") && dbPath != "" {
		if launches := inspectAntigravityAllSubagentLaunches(dbPath, preStepIdx, []string{merged.ID}); len(launches) > 0 {
			if merged.Kind == "subagent" && merged.Status == "completed" {
				if s.reconcileAntigravitySubagentFromDB(dbPath, merged.StartedAtMs, &merged, launches, make(map[string]bool)) {
					settled = false
				} else if hasAntigravityAsyncChildThreads(merged) {
					s.syncAntigravitySubagentSessions(sessionID, threadID, turnID, merged.StartedAtMs, &merged)
				}
			} else {
				s.enrichAntigravitySubagentItem(antigravitySubagentEnrichInput{
					sessionID: sessionID, threadID: threadID, turnID: turnID,
					turnStartedAtMs: merged.StartedAtMs, terminalStatus: merged.Status,
					item: &merged, launches: launches, used: make(map[string]bool),
				})
			}
		}
	}

	var activeOutOfTurn *agyActiveTurnState
	var tailCancel context.CancelFunc
	var watchSubagentRef *agyDetachedToolRef
	bgCountChanged := false
	hasRemainingNonDaemonBg := false
	wakeupDBPath := ""
	wakeupStepIdx := int64(-1)
	if !settled && merged.Kind == "subagent" && hasAntigravityAsyncChildThreads(merged) {
		if created, _ := s.syncAntigravitySubagentSessions(sessionID, threadID, turnID, merged.StartedAtMs, &merged); created {
			bgCountChanged = true
		}
	}
	s.agy.rt.mu.Lock()
	if curByTool := s.agy.rt.detachedTools[threadID]; curByTool != nil {
		if settled {
			if curRef := curByTool[u.ToolCallID]; curRef != nil {
				tailCancel = curRef.tailCancel
				if !curRef.isDaemon {
					bgCountChanged = true
				}
				if merged.Output == "" && curRef.item.Output != "" {
					merged.Output = curRef.item.Output
				}
			}
			delete(curByTool, u.ToolCallID)
			if len(curByTool) == 0 {
				delete(s.agy.rt.detachedTools, threadID)
			}
			s.recordAntigravitySettledToolsLocked(threadID, []string{u.ToolCallID})
		} else if curRef := curByTool[u.ToolCallID]; curRef != nil {
			wasDaemon := curRef.isDaemon
			if merged.Output == prev.Output && len(curRef.item.Output) > len(prev.Output) {
				merged.Output = curRef.item.Output
			}
			hadProgress := merged.Output != curRef.item.Output || merged.Text != curRef.item.Text
			curRef.item = cloneTurnItem(merged)
			curRef.isDaemon = curRef.isDaemon || isDaemon
			if merged.Kind == "subagent" && hasAntigravityAsyncChildThreads(merged) {
				curRef.asyncSubagent = true
				if curRef.tailCancel == nil {
					watchSubagentRef = curRef
				}
			}
			if hadProgress {
				curRef.lastOutputAt = time.Now()
				if curRef.stalledSinceMs != 0 {
					curRef.stalledSinceMs = 0
					bgCountChanged = true
				}
			}
			if !wasDaemon && curRef.isDaemon {
				curRef.stalledSinceMs = 0
				bgCountChanged = true
			}
			if newCachedEdit != nil {
				cp := *newCachedEdit
				curRef.cachedEdit = &cp
			}
		}
	}
	for _, byTool := range s.agy.rt.detachedTools {
		for _, r := range byTool {
			if r != nil && !r.isDaemon && r.sessionID == sessionID {
				hasRemainingNonDaemonBg = true
				break
			}
		}
		if hasRemainingNonDaemonBg {
			break
		}
	}
	armedPendingWakeup := false
	if settled {
		curTS := s.agy.rt.activeTurns[threadID]
		if curTS != nil && curTS.isOutOfTurn {
			activeOutOfTurn = curTS
		} else if curTS == nil && !isDaemon && sessionID != "" && agyOutOfTurnWakeupGrace > 0 {
			if s.agy.rt.loadedSessions == nil {
				s.agy.rt.loadedSessions = make(map[string]agyLoadedSessionMeta)
			}
			meta, hasMeta := s.agy.rt.loadedSessions[threadID]
			if !hasMeta {
				meta.lastKnownStepIdx = -1
			}
			now := time.Now()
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
	if tailCancel != nil {
		tailCancel()
	}
	if watchSubagentRef != nil {
		s.startAntigravityDetachedSubagentWatcher(watchSubagentRef)
	}
	// If the last finite detached background tool just settled and the conversation DB already
	// confirms an active wakeup/planner turn, promote directly to out-of-turn running state before
	// emitting a BackgroundTaskCount=0 + idle index snapshot so the sidebar never flickers to Recents.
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
	if !armedPendingWakeup && !hasRemainingNonDaemonBg && activeOutOfTurn == nil && bgCountChanged {
		s.clearIdleAntigravityCycles([]string{sessionID})
	}
	if bgCountChanged && !promotedOutOfTurn {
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

	s.updatePersistedAntigravityTurnItem(sessionID, turnID, merged)

	cp := cloneTurnItem(merged)
	if settled {
		ref.emitMu.Lock()
		ref.settled = true
		if merged.Kind == "subagent" {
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
		} else {
			s.emitEvent(SessionEvent{
				Type:       "item_completed",
				SessionID:  sessionID,
				ThreadID:   threadID,
				TurnID:     turnID,
				ItemID:     cp.ID,
				Status:     cp.Kind,
				Text:       cp.Text,
				DurationMs: cp.DurationMs,
				Item:       &cp,
			})
		}
		ref.emitMu.Unlock()
		return true
	}
	switch {
	case merged.Kind == "subagent":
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
	case merged.Kind == "command" && len(merged.Output) > len(prev.Output) && strings.HasPrefix(merged.Output, prev.Output):
		ref.emitMu.Lock()
		if !ref.settled {
			s.emitEvent(SessionEvent{
				Type:      "command_output_delta",
				SessionID: sessionID,
				ThreadID:  threadID,
				TurnID:    turnID,
				ItemID:    cp.ID,
				Delta:     merged.Output[len(prev.Output):],
			})
		}
		ref.emitMu.Unlock()
	}
	return true
}

func (s *Service) settleAntigravityDetachedTools(threadID, status string) {
	tid := strings.TrimSpace(threadID)
	if tid == "" {
		return
	}
	var refs []*agyDetachedToolRef
	hadNonDaemon := false
	s.agy.rt.mu.Lock()
	if byTool := s.agy.rt.detachedTools[tid]; len(byTool) > 0 {
		for _, ref := range byTool {
			if ref != nil {
				refs = append(refs, ref)
				if !ref.isDaemon {
					hadNonDaemon = true
				}
			}
		}
		delete(s.agy.rt.detachedTools, tid)
	}
	s.agy.rt.mu.Unlock()
	for _, ref := range refs {
		if ref.tailCancel != nil {
			ref.tailCancel()
		}
	}
	if hadNonDaemon {
		s.notifyBackgroundWorkChanged()
	}

	nowMs := time.Now().UnixMilli()
	for _, ref := range refs {
		it := cloneTurnItem(ref.item)
		it.Status = status
		if it.Kind == "subagent" {
			if it.CompletedAtMs <= 0 {
				it.CompletedAtMs = nowMs
			}
			for j := range it.Subagents {
				if IsSubagentActiveStatus(it.Subagents[j].Status) || it.Subagents[j].Status == "" {
					it.Subagents[j].Status = status
					if it.Subagents[j].CompletedAtMs <= 0 {
						it.Subagents[j].CompletedAtMs = nowMs
					}
					if strings.TrimSpace(it.Subagents[j].ThreadID) != "" {
						if it.Subagents[j].Result == "" {
							if resText := s.summarizeAntigravitySubagentTranscript(it.Subagents[j].ThreadID); resText != "" {
								it.Subagents[j].Result = resText
							}
						}
						s.upsertAntigravityChildSubagentSession(ref.sessionID, tid, ref.turnID, it.StartedAtMs, &it.Subagents[j])
					}
				}
			}
		}
		if it.DurationMs <= 0 && it.StartedAtMs > 0 && nowMs > it.StartedAtMs {
			it.DurationMs = nowMs - it.StartedAtMs
		}
		s.updatePersistedAntigravityTurnItem(ref.sessionID, ref.turnID, it)
		cp := cloneTurnItem(it)
		ref.emitMu.Lock()
		ref.settled = true
		if it.Kind == "subagent" {
			s.emitEvent(SessionEvent{
				Type:       "subagent_updated",
				SessionID:  ref.sessionID,
				ThreadID:   tid,
				TurnID:     ref.turnID,
				ItemID:     cp.ID,
				Status:     cp.Status,
				Text:       cp.Text,
				DurationMs: cp.DurationMs,
				Item:       &cp,
			})
		} else {
			s.emitEvent(SessionEvent{
				Type:       "item_completed",
				SessionID:  ref.sessionID,
				ThreadID:   tid,
				TurnID:     ref.turnID,
				ItemID:     cp.ID,
				Status:     cp.Kind,
				Text:       cp.Text,
				DurationMs: cp.DurationMs,
				Item:       &cp,
			})
		}
		ref.emitMu.Unlock()
	}
}

func (s *Service) timeoutAntigravityDetachedTool(ref *agyDetachedToolRef, reason string) {
	if ref == nil {
		return
	}
	tid := strings.TrimSpace(ref.threadID)
	toolCallID := strings.TrimSpace(ref.toolCallID)
	if tid == "" || toolCallID == "" {
		return
	}

	var tailCancel context.CancelFunc
	var curClient *agyACPClient
	var it TurnItem
	otherFiniteOnThread := false
	otherFiniteOnSession := false
	sessionID := ref.sessionID
	turnID := ref.turnID

	s.agy.rt.mu.Lock()
	byTool := s.agy.rt.detachedTools[tid]
	if byTool == nil || byTool[toolCallID] != ref {
		s.agy.rt.mu.Unlock()
		return
	}
	tailCancel = ref.tailCancel
	curClient = ref.client
	if curClient == nil {
		curClient = s.antigravityClientForThreadLocked(tid)
	}
	it = cloneTurnItem(ref.item)
	delete(byTool, toolCallID)
	if len(byTool) == 0 {
		delete(s.agy.rt.detachedTools, tid)
	}
	s.recordAntigravitySettledToolsLocked(tid, []string{toolCallID})

	for _, r := range s.agy.rt.detachedTools[tid] {
		if r != nil && !r.isDaemon {
			otherFiniteOnThread = true
			break
		}
	}
	for _, m := range s.agy.rt.detachedTools {
		for _, r := range m {
			if r != nil && !r.isDaemon && r.sessionID == sessionID {
				otherFiniteOnSession = true
				break
			}
		}
		if otherFiniteOnSession {
			break
		}
	}
	if !otherFiniteOnThread {
		if s.agy.rt.loadedSessions == nil {
			s.agy.rt.loadedSessions = make(map[string]agyLoadedSessionMeta)
		}
		meta := s.agy.rt.loadedSessions[tid]
		meta.suppressOutOfTurnUntil = time.Now().Add(3 * time.Second)
		meta.clearPendingWakeup()
		s.agy.rt.loadedSessions[tid] = meta
	}
	s.agy.rt.mu.Unlock()

	if tailCancel != nil {
		tailCancel()
	}

	nowMs := time.Now().UnixMilli()
	it.Status = "failed"
	if it.DurationMs <= 0 && it.StartedAtMs > 0 && nowMs > it.StartedAtMs {
		it.DurationMs = nowMs - it.StartedAtMs
	}
	if trimmed := strings.TrimSpace(reason); trimmed != "" {
		if strings.TrimSpace(it.Output) != "" {
			it.Output = truncateHeadTailUTF8Bytes(strings.TrimRight(it.Output, "\n")+"\n\n"+trimmed, maxItemOutputBytes)
		} else {
			it.Output = trimmed
		}
	}
	s.updatePersistedAntigravityTurnItem(sessionID, turnID, it)

	cp := cloneTurnItem(it)
	ref.emitMu.Lock()
	ref.settled = true
	s.emitEvent(SessionEvent{
		Type:       "item_completed",
		SessionID:  sessionID,
		ThreadID:   tid,
		TurnID:     turnID,
		ItemID:     cp.ID,
		Status:     cp.Kind,
		Text:       cp.Text,
		DurationMs: cp.DurationMs,
		Item:       &cp,
	})
	ref.emitMu.Unlock()

	if !otherFiniteOnSession && sessionID != "" {
		s.clearIdleAntigravityCycles([]string{sessionID})
	}
	s.notifyBackgroundWorkChanged()

	if !otherFiniteOnThread && curClient != nil {
		_ = curClient.SessionCancel(tid)
	}
}

func (s *Service) startAntigravityDetachedLogTailer(ref *agyDetachedToolRef) {
	if ref == nil || ref.toolCallID == "" {
		return
	}
	if ref.isDaemon && ref.dbPath == "" {
		return
	}
	interval := agyDetachedLogTailInterval
	if interval <= 0 {
		return
	}
	tailCtx, cancel := context.WithCancel(context.Background())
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
		var logPath string
		var offset int64
		var initializedLog bool
		const maxChunkBytes = 32 * 1024

		pollOnce := func() (bool, time.Duration) {
			wantInterval := interval
			s.agy.rt.mu.Lock()
			stillActive := s.agy.rt.detachedTools[threadID] != nil && s.agy.rt.detachedTools[threadID][toolCallID] == ref
			isDaemon := false
			if stillActive {
				isDaemon = ref.isDaemon
			}
			s.agy.rt.mu.Unlock()
			if !stillActive {
				return false, wantInterval
			}

			readNewBytes := false
			if dbPath != "" {
				if logPath == "" {
					if logs, err := inspectAntigravityBackgroundTaskLogsFn(dbPath, preStepIdx); err == nil {
						logPath = logs[toolCallID]
					}
				}
				if logPath != "" {
					if fi, err := os.Stat(logPath); err == nil {
						size := fi.Size()
						modTime := fi.ModTime()
						if size < offset {
							offset = 0
						}
						if !initializedLog && size == 0 {
							initializedLog = true
						}
						if size > offset {
							if f, err := os.Open(logPath); err == nil {
								isInitialRead := !initializedLog
								initializedLog = true
								toRead := size - offset
								if toRead > maxChunkBytes {
									// Skip ahead if a burst wrote far more than one chunk so we stay near the live tail.
									offset = size - maxChunkBytes
									toRead = maxChunkBytes
								}
								buf := make([]byte, toRead)
								n, rErr := f.ReadAt(buf, offset)
								_ = f.Close()
								if n > 0 || rErr == nil {
									offset += int64(n)
									if n > 0 {
										now := time.Now()
										// On the initial read of a pre-existing task log, seed lastOutputAt from
										// the file's real ModTime instead of resetting the stall clock to now.
										outputAt := now
										if isInitialRead && !modTime.IsZero() && modTime.Before(now) {
											outputAt = modTime
										} else {
											readNewBytes = true
										}
										delta := sanitizeAntigravityTaskLogDelta(buf[:n])
										clearedStall := false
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
										if isInitialRead {
											if !ref.startedAt.IsZero() && outputAt.Before(ref.startedAt) {
												outputAt = ref.startedAt
											}
											ref.lastOutputAt = outputAt
										} else {
											ref.lastOutputAt = now
											if ref.stalledSinceMs != 0 {
												ref.stalledSinceMs = 0
												clearedStall = true
											}
										}
										if delta != "" {
											ref.item.Output = truncateHeadTailUTF8Bytes(ref.item.Output+delta, maxItemOutputBytes)
										}
										s.agy.rt.mu.Unlock()
										if delta != "" {
											s.emitEvent(SessionEvent{
												Type:      "command_output_delta",
												SessionID: sessionID,
												ThreadID:  threadID,
												TurnID:    turnID,
												ItemID:    toolCallID,
												Delta:     delta,
											})
										}
										ref.emitMu.Unlock()
										if clearedStall {
											s.notifyIndexChanged(s.store.BumpRuntimeRevisionSnapshot())
										}
									}
								}
							}
						}
					}
				}
			}

			if isDaemon {
				return true, wantInterval
			}

			now := time.Now()
			var startedAt, lastOutputAt time.Time
			var wasStalled bool
			s.agy.rt.mu.Lock()
			if s.agy.rt.detachedTools[threadID] == nil || s.agy.rt.detachedTools[threadID][toolCallID] != ref {
				s.agy.rt.mu.Unlock()
				return false, wantInterval
			}
			if ref.isDaemon {
				s.agy.rt.mu.Unlock()
				return true, wantInterval
			}
			if ref.startedAt.IsZero() {
				ref.startedAt = now
			}
			if ref.lastOutputAt.IsZero() {
				ref.lastOutputAt = now
			}
			startedAt = ref.startedAt
			lastOutputAt = ref.lastOutputAt
			wasStalled = ref.stalledSinceMs != 0
			s.agy.rt.mu.Unlock()

			silentFor := now.Sub(lastOutputAt)
			totalElapsed := now.Sub(startedAt)

			if stallTimeout := agyDetachedCommandStallTimeout; stallTimeout > 0 && silentFor >= stallTimeout {
				s.timeoutAntigravityDetachedTool(ref, fmt.Sprintf("Background command timed out after %v without output.", stallTimeout))
				return false, wantInterval
			}
			if maxDur := agyDetachedCommandMaxDuration; maxDur > 0 && totalElapsed >= maxDur {
				s.timeoutAntigravityDetachedTool(ref, fmt.Sprintf("Background command timed out after %v.", maxDur))
				return false, wantInterval
			}

			if warnAfter := agyDetachedCommandStallWarnAfter; warnAfter > 0 && silentFor >= warnAfter && !readNewBytes {
				becameStalled := false
				if !wasStalled {
					s.agy.rt.mu.Lock()
					if s.agy.rt.detachedTools[threadID] != nil && s.agy.rt.detachedTools[threadID][toolCallID] == ref && !ref.isDaemon && ref.stalledSinceMs == 0 {
						ref.stalledSinceMs = lastOutputAt.UnixMilli()
						becameStalled = true
					}
					s.agy.rt.mu.Unlock()
				}
				if becameStalled {
					s.notifyIndexChanged(s.store.BumpRuntimeRevisionSnapshot())
				}
				if backoff := agyDetachedLogTailBackoffInterval; backoff > interval {
					wantInterval = backoff
				}
			}
			if stallTimeout := agyDetachedCommandStallTimeout; stallTimeout > 0 {
				if rem := stallTimeout - silentFor; rem > 0 && rem < wantInterval {
					wantInterval = max(rem, 10*time.Millisecond)
				}
			}
			if maxDur := agyDetachedCommandMaxDuration; maxDur > 0 {
				if rem := maxDur - totalElapsed; rem > 0 && rem < wantInterval {
					wantInterval = max(rem, 10*time.Millisecond)
				}
			}
			return true, wantInterval
		}

		keepGoing, currentInterval := pollOnce()
		if !keepGoing {
			return
		}
		ticker := time.NewTicker(currentInterval)
		defer ticker.Stop()
		for {
			select {
			case <-tailCtx.Done():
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

// sanitizeAntigravityTaskLogDelta normalizes raw PTY task logs into clean UTF-8 lines,
// stripping ANSI CSI/OSC escape sequences and spinner-only carriage-return frames.
func sanitizeAntigravityTaskLogDelta(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	var cleaned strings.Builder
	cleaned.Grow(len(raw))
	for i := 0; i < len(raw); {
		b := raw[i]
		if b == 0x1b && i+1 < len(raw) {
			next := raw[i+1]
			if next == '[' {
				i += 2
				for i < len(raw) && !(raw[i] >= 0x40 && raw[i] <= 0x7e) {
					i++
				}
				if i < len(raw) {
					i++
				}
				continue
			}
			if next == ']' {
				i += 2
				for i < len(raw) {
					if raw[i] == 0x07 {
						i++
						break
					}
					if raw[i] == 0x1b && i+1 < len(raw) && raw[i+1] == '\\' {
						i += 2
						break
					}
					i++
				}
				continue
			}
		}
		if b == '\r' {
			if i+1 < len(raw) && raw[i+1] == '\n' {
				cleaned.WriteByte('\n')
				i += 2
				continue
			}
			cleaned.WriteByte('\n')
			i++
			continue
		}
		cleaned.WriteByte(b)
		i++
	}
	s := strings.ToValidUTF8(cleaned.String(), "")
	lines := strings.Split(s, "\n")
	var kept []string
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if isSpinnerOnlyLine(trimmed) {
			continue
		}
		kept = append(kept, line)
	}
	if len(kept) == 0 {
		return ""
	}
	return strings.Join(kept, "\n") + "\n"
}
