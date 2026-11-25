//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"kong/internal/usagesvc"
)

func (s *Service) handleAntigravityDetachedToolUpdate(threadID string, raw json.RawMessage) bool {
	var u agyRawToolUpdate
	if json.Unmarshal(raw, &u) != nil || strings.TrimSpace(u.ToolCallID) == "" {
		return false
	}

	s.agyRuntimeMu.Lock()
	byTool := s.agyDetachedTools[threadID]
	ref := byTool[u.ToolCallID]
	if ref == nil {
		s.agyRuntimeMu.Unlock()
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
	s.agyRuntimeMu.Unlock()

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
		if launches, lErr := inspectAntigravitySubagentRecordsFn(dbPath, preStepIdx); lErr == nil && len(launches) > 0 {
			if merged.Kind == "subagent" && merged.Status == "completed" {
				if s.reconcileAntigravitySubagentFromDB(dbPath, merged.StartedAtMs, &merged, launches, make(map[string]bool)) {
					settled = false
				} else if hasAntigravityAsyncChildThreads(merged) {
					s.syncAntigravitySubagentSessions(sessionID, threadID, turnID, merged.StartedAtMs, &merged)
				}
			} else {
				s.enrichAntigravitySubagentItem(sessionID, threadID, turnID, merged.StartedAtMs, merged.Status, &merged, launches, make(map[string]bool))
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
	s.agyRuntimeMu.Lock()
	if curByTool := s.agyDetachedTools[threadID]; curByTool != nil {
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
				delete(s.agyDetachedTools, threadID)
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
	for _, byTool := range s.agyDetachedTools {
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
		curTS := s.agyActiveTurns[threadID]
		if curTS != nil && curTS.isOutOfTurn {
			activeOutOfTurn = curTS
		} else if curTS == nil && !isDaemon && sessionID != "" && agyOutOfTurnWakeupGrace > 0 {
			if s.agyLoadedSessions == nil {
				s.agyLoadedSessions = make(map[string]agyLoadedSessionMeta)
			}
			meta, hasMeta := s.agyLoadedSessions[threadID]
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
				s.agyLoadedSessions[threadID] = meta
				armedPendingWakeup = true
				wakeupDBPath = dbPath
				wakeupStepIdx = stepIdx
			}
		}
	}
	s.agyRuntimeMu.Unlock()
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
	s.agyRuntimeMu.Lock()
	if byTool := s.agyDetachedTools[tid]; len(byTool) > 0 {
		for _, ref := range byTool {
			if ref != nil {
				refs = append(refs, ref)
				if !ref.isDaemon {
					hadNonDaemon = true
				}
			}
		}
		delete(s.agyDetachedTools, tid)
	}
	s.agyRuntimeMu.Unlock()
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

	s.agyRuntimeMu.Lock()
	byTool := s.agyDetachedTools[tid]
	if byTool == nil || byTool[toolCallID] != ref {
		s.agyRuntimeMu.Unlock()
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
		delete(s.agyDetachedTools, tid)
	}
	s.recordAntigravitySettledToolsLocked(tid, []string{toolCallID})

	for _, r := range s.agyDetachedTools[tid] {
		if r != nil && !r.isDaemon {
			otherFiniteOnThread = true
			break
		}
	}
	for _, m := range s.agyDetachedTools {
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
		if s.agyLoadedSessions == nil {
			s.agyLoadedSessions = make(map[string]agyLoadedSessionMeta)
		}
		meta := s.agyLoadedSessions[tid]
		meta.suppressOutOfTurnUntil = time.Now().Add(3 * time.Second)
		meta.clearPendingWakeup()
		s.agyLoadedSessions[tid] = meta
	}
	s.agyRuntimeMu.Unlock()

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
	s.agyRuntimeMu.Lock()
	byTool := s.agyDetachedTools[ref.threadID]
	if byTool == nil || byTool[ref.toolCallID] != ref {
		s.agyRuntimeMu.Unlock()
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
	s.agyRuntimeMu.Unlock()

	go func() {
		defer cancel()
		var logPath string
		var offset int64
		var initializedLog bool
		const maxChunkBytes = 32 * 1024

		pollOnce := func() (bool, time.Duration) {
			wantInterval := interval
			s.agyRuntimeMu.Lock()
			stillActive := s.agyDetachedTools[threadID] != nil && s.agyDetachedTools[threadID][toolCallID] == ref
			isDaemon := false
			if stillActive {
				isDaemon = ref.isDaemon
			}
			s.agyRuntimeMu.Unlock()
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
										s.agyRuntimeMu.Lock()
										if s.agyDetachedTools[threadID] == nil || s.agyDetachedTools[threadID][toolCallID] != ref {
											s.agyRuntimeMu.Unlock()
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
										s.agyRuntimeMu.Unlock()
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
											s.notifyIndexChanged(s.withPendingCounts(s.store.Snapshot()))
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
			s.agyRuntimeMu.Lock()
			if s.agyDetachedTools[threadID] == nil || s.agyDetachedTools[threadID][toolCallID] != ref {
				s.agyRuntimeMu.Unlock()
				return false, wantInterval
			}
			if ref.isDaemon {
				s.agyRuntimeMu.Unlock()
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
			s.agyRuntimeMu.Unlock()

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
					s.agyRuntimeMu.Lock()
					if s.agyDetachedTools[threadID] != nil && s.agyDetachedTools[threadID][toolCallID] == ref && !ref.isDaemon && ref.stalledSinceMs == 0 {
						ref.stalledSinceMs = lastOutputAt.UnixMilli()
						becameStalled = true
					}
					s.agyRuntimeMu.Unlock()
				}
				if becameStalled {
					s.notifyIndexChanged(s.withPendingCounts(s.store.Snapshot()))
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
	s.agyRuntimeMu.Lock()
	byTool := s.agyDetachedTools[ref.threadID]
	if byTool == nil || byTool[ref.toolCallID] != ref {
		s.agyRuntimeMu.Unlock()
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
	s.agyRuntimeMu.Unlock()

	go func() {
		defer cancel()
		waitingSince := make(map[string]time.Time)
		waitingStep := make(map[string]int64)

		pollOnce := func() (bool, time.Duration) {
			wantInterval := interval
			s.agyRuntimeMu.Lock()
			stillActive := s.agyDetachedTools[threadID] != nil && s.agyDetachedTools[threadID][toolCallID] == ref
			var itemSnapshot TurnItem
			var startedAt time.Time
			var prevStalledMs int64
			if stillActive {
				itemSnapshot = cloneTurnItem(ref.item)
				startedAt = ref.startedAt
				prevStalledMs = ref.stalledSinceMs
			}
			s.agyRuntimeMu.Unlock()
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
					s.agyRuntimeMu.Lock()
					if s.agyDetachedTools[threadID] == nil || s.agyDetachedTools[threadID][toolCallID] != ref {
						s.agyRuntimeMu.Unlock()
						ref.emitMu.Unlock()
						return false, wantInterval
					}
					ref.item = cloneTurnItem(itemSnapshot)
					ref.stalledSinceMs = nextStalledMs
					if itemChanged {
						ref.lastOutputAt = now
					}
					s.agyRuntimeMu.Unlock()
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

			s.agyRuntimeMu.Lock()
			if curByTool := s.agyDetachedTools[threadID]; curByTool != nil && curByTool[toolCallID] == ref {
				removed = true
				delete(curByTool, toolCallID)
				if len(curByTool) == 0 {
					delete(s.agyDetachedTools, threadID)
				}
				s.recordAntigravitySettledToolsLocked(threadID, []string{toolCallID})
			}
			for _, m := range s.agyDetachedTools {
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
				curTS := s.agyActiveTurns[threadID]
				if curTS != nil && curTS.isOutOfTurn {
					activeOutOfTurn = curTS
				} else if curTS == nil && !ref.isDaemon && sessionID != "" && agyOutOfTurnWakeupGrace > 0 {
					if s.agyLoadedSessions == nil {
						s.agyLoadedSessions = make(map[string]agyLoadedSessionMeta)
					}
					meta, hasMeta := s.agyLoadedSessions[threadID]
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
						s.agyLoadedSessions[threadID] = meta
						armedPendingWakeup = true
						wakeupDBPath = dbPath
						wakeupStepIdx = stepIdx
					}
				}
			}
			s.agyRuntimeMu.Unlock()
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
