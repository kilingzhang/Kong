//go:build !ios && !android

package antigravity

import (
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"strings"
	"time"
)

var agyDetachedStallPolicyFn = agentsvc.DetachedStallPolicy

type agyDetachedUpdateCommitArgs struct {
	threadID      string
	sessionID     string
	turnID        string
	dbPath        string
	preStepIdx    int64
	toolCallID    string
	ref           *agyDetachedToolRef
	prev          agentproto.TurnItem
	merged        agentproto.TurnItem
	newCachedEdit *agyCachedEditDiff
	settled       bool
	isDaemon      bool
}

func (d *Driver) handleAntigravityDetachedToolUpdate(threadID string, raw json.RawMessage) bool {
	var u agyRawToolUpdate
	if json.Unmarshal(raw, &u) != nil || strings.TrimSpace(u.ToolCallID) == "" {
		return false
	}

	d.agy.rt.mu.Lock()
	byTool := d.agy.rt.detachedTools[threadID]
	ref := byTool[u.ToolCallID]
	if ref == nil {
		d.agy.rt.mu.Unlock()
		return false
	}
	prev := agentsvc.CloneTurnItem(ref.item)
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
	d.agy.rt.mu.Unlock()

	if sanitizeAntigravityDetachedUpdate(&u) {
		isDaemon = true
	}

	merged, _, newCachedEdit := mergeAntigravityToolItemWithEditCache(prev, u, projectRoot, cachedEdit)
	settled := merged.Status == "completed" || merged.Status == "failed" || merged.Status == "declined" || merged.Status == "interrupted"
	if settled && merged.DurationMs <= 0 {
		merged.DurationMs = d.svc.TakeThoughtDurationMs(sessionID, turnID, merged.ID)
		if merged.DurationMs <= 0 && merged.StartedAtMs > 0 {
			if dur := time.Now().UnixMilli() - merged.StartedAtMs; dur > 0 {
				merged.DurationMs = dur
			}
		}
	}
	if settled && (merged.Kind == "subagent" || merged.Kind == "collab") && dbPath != "" {
		if launches := inspectAntigravityAllSubagentLaunches(dbPath, preStepIdx, []string{merged.ID}); len(launches) > 0 {
			if merged.Kind == "subagent" && merged.Status == "completed" {
				if d.reconcileAntigravitySubagentFromDB(dbPath, merged.StartedAtMs, &merged, launches, make(map[string]bool)) {
					settled = false
				} else if hasAntigravityAsyncChildThreads(merged) {
					d.syncAntigravitySubagentSessions(sessionID, threadID, turnID, merged.StartedAtMs, &merged)
				}
			} else {
				d.enrichAntigravitySubagentItem(antigravitySubagentEnrichInput{
					sessionID: sessionID, threadID: threadID, turnID: turnID,
					turnStartedAtMs: merged.StartedAtMs, terminalStatus: merged.Status,
					item: &merged, launches: launches, used: make(map[string]bool),
				})
			}
		}
	}

	d.commitAntigravityDetachedUpdate(agyDetachedUpdateCommitArgs{
		threadID:      threadID,
		sessionID:     sessionID,
		turnID:        turnID,
		dbPath:        dbPath,
		preStepIdx:    preStepIdx,
		toolCallID:    u.ToolCallID,
		ref:           ref,
		prev:          prev,
		merged:        merged,
		newCachedEdit: newCachedEdit,
		settled:       settled,
		isDaemon:      isDaemon,
	})
	d.emitAntigravityDetachedToolEvents(ref, sessionID, threadID, turnID, prev, merged, settled)
	return true
}

func sanitizeAntigravityDetachedUpdate(u *agyRawToolUpdate) bool {
	isDaemon := false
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
	return isDaemon
}

func (d *Driver) commitAntigravityDetachedUpdate(in agyDetachedUpdateCommitArgs) {
	var activeOutOfTurn *agyActiveTurnState
	var tailCancel context.CancelFunc
	var watchSubagentRef *agyDetachedToolRef
	bgCountChanged := false
	hasRemainingNonDaemonBg := false
	wakeupDBPath := ""
	wakeupStepIdx := int64(-1)
	if !in.settled && in.merged.Kind == "subagent" && hasAntigravityAsyncChildThreads(in.merged) {
		if created, _ := d.syncAntigravitySubagentSessions(in.sessionID, in.threadID, in.turnID, in.merged.StartedAtMs, &in.merged); created {
			bgCountChanged = true
		}
	}
	d.agy.rt.mu.Lock()
	if curByTool := d.agy.rt.detachedTools[in.threadID]; curByTool != nil {
		if in.settled {
			if curRef := curByTool[in.toolCallID]; curRef != nil {
				tailCancel = curRef.tailCancel
				if !curRef.isDaemon {
					bgCountChanged = true
				}
				if in.merged.Output == "" && curRef.item.Output != "" {
					in.merged.Output = curRef.item.Output
				}
			}
			delete(curByTool, in.toolCallID)
			if len(curByTool) == 0 {
				delete(d.agy.rt.detachedTools, in.threadID)
			}
			d.recordAntigravitySettledToolsLocked(in.threadID, []string{in.toolCallID})
		} else if curRef := curByTool[in.toolCallID]; curRef != nil {
			wasDaemon := curRef.isDaemon
			if in.merged.Output == in.prev.Output && len(curRef.item.Output) > len(in.prev.Output) {
				in.merged.Output = curRef.item.Output
			}
			hadProgress := in.merged.Output != curRef.item.Output || in.merged.Text != curRef.item.Text
			curRef.item = agentsvc.CloneTurnItem(in.merged)
			curRef.isDaemon = curRef.isDaemon || in.isDaemon
			if in.merged.Kind == "subagent" && hasAntigravityAsyncChildThreads(in.merged) {
				curRef.asyncSubagent = true
				if curRef.tailCancel == nil {
					watchSubagentRef = curRef
				}
			}
			if hadProgress {
				curRef.lastOutputAt = time.Now()
				if curRef.stalledSinceMs != 0 || curRef.stallState != nil {
					curRef.stalledSinceMs = 0
					curRef.stallState = nil
					bgCountChanged = true
				}
			}
			if !wasDaemon && curRef.isDaemon {
				curRef.stalledSinceMs = 0
				curRef.stallState = nil
				bgCountChanged = true
			}
			if in.newCachedEdit != nil {
				cp := *in.newCachedEdit
				curRef.cachedEdit = &cp
			}
		}
	}
	for _, byTool := range d.agy.rt.detachedTools {
		for _, r := range byTool {
			if r != nil && !r.isDaemon && r.sessionID == in.sessionID {
				hasRemainingNonDaemonBg = true
				break
			}
		}
		if hasRemainingNonDaemonBg {
			break
		}
	}
	armedPendingWakeup := false
	if in.settled {
		curTS := d.agy.rt.activeTurns[in.threadID]
		if curTS != nil && curTS.isOutOfTurn {
			activeOutOfTurn = curTS
		} else if curTS == nil && !in.isDaemon && in.sessionID != "" && agyOutOfTurnWakeupGrace > 0 &&
			in.merged.Status != "interrupted" && in.merged.Status != "declined" {
			if d.agy.rt.loadedSessions == nil {
				d.agy.rt.loadedSessions = make(map[string]agyLoadedSessionMeta)
			}
			meta, hasMeta := d.agy.rt.loadedSessions[in.threadID]
			if !hasMeta {
				meta.lastKnownStepIdx = -1
			}
			now := time.Now()
			if !now.Before(meta.suppressOutOfTurnUntil) {
				meta.pendingWakeupSessionID = in.sessionID
				meta.pendingWakeupUntil = now.Add(agyOutOfTurnWakeupGrace)
				if agyPromptInactivityTimeout > 0 {
					meta.pendingWakeupMaxUntil = now.Add(agyPromptInactivityTimeout)
				} else {
					meta.pendingWakeupMaxUntil = time.Time{}
				}
				meta.pendingWakeupDBPath = in.dbPath
				stepIdx := max(meta.lastKnownStepIdx, in.preStepIdx)
				meta.pendingWakeupStepIdx = stepIdx
				d.agy.rt.loadedSessions[in.threadID] = meta
				armedPendingWakeup = true
				wakeupDBPath = in.dbPath
				wakeupStepIdx = stepIdx
			}
		}
	}
	d.agy.rt.mu.Unlock()
	if tailCancel != nil {
		tailCancel()
	}
	if watchSubagentRef != nil {
		d.startAntigravityDetachedSubagentWatcher(watchSubagentRef)
	}
	// If the last finite detached background tool just settled and the conversation DB already
	// confirms an active wakeup/planner turn, promote directly to out-of-turn running state before
	// emitting a BackgroundTaskCount=0 + idle index snapshot so the sidebar never flickers to Recents.
	promotedOutOfTurn := false
	if armedPendingWakeup && !hasRemainingNonDaemonBg && wakeupDBPath != "" {
		if busy, known := inspectAntigravityConversationBusyFn(wakeupDBPath, wakeupStepIdx); known && busy {
			if d.ensureAntigravityOutOfTurnState(in.threadID) != nil {
				promotedOutOfTurn = true
			}
		}
	}
	if armedPendingWakeup && !promotedOutOfTurn {
		d.ensureAntigravityPendingWakeupWatcher(in.sessionID)
	}
	flushedUnread := false
	drainQueued := false
	if !armedPendingWakeup && !hasRemainingNonDaemonBg && activeOutOfTurn == nil && bgCountChanged {
		d.clearIdleAntigravityCycles([]string{in.sessionID})
		if d.svc.HasQueuedTurns(in.sessionID) {
			d.svc.ClearDeferredBackgroundUnread(in.sessionID)
			drainQueued = true
		} else {
			flushedUnread = d.svc.FlushDeferredBackgroundUnread(in.sessionID)
			d.svc.TriggerSessionWakeOnDone(in.sessionID, "completed", "")
		}
	}
	if bgCountChanged && !promotedOutOfTurn && !flushedUnread {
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

	d.updatePersistedAntigravityTurnItem(in.sessionID, in.turnID, in.merged)
	if drainQueued {
		go d.svc.DrainNextQueuedTurn(in.sessionID)
	}
}

func (d *Driver) emitAntigravityDetachedToolEvents(ref *agyDetachedToolRef, sessionID, threadID, turnID string, prev, merged agentproto.TurnItem, settled bool) {
	cp := agentsvc.CloneTurnItem(merged)
	if settled {
		ref.emitMu.Lock()
		ref.settled = true
		if merged.Kind == "subagent" {
			d.svc.EmitSessionEvent(agentproto.SessionEvent{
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
			d.svc.EmitSessionEvent(agentproto.SessionEvent{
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
		return
	}
	switch {
	case merged.Kind == "subagent":
		d.svc.EmitSessionEvent(agentproto.SessionEvent{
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
			d.svc.EmitSessionEvent(agentproto.SessionEvent{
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
}

func (d *Driver) settleAntigravityDetachedTools(threadID, status string) {
	tid := strings.TrimSpace(threadID)
	if tid == "" {
		return
	}
	var refs []*agyDetachedToolRef
	hadNonDaemon := false
	d.agy.rt.mu.Lock()
	if byTool := d.agy.rt.detachedTools[tid]; len(byTool) > 0 {
		for _, ref := range byTool {
			if ref != nil {
				refs = append(refs, ref)
				if !ref.isDaemon {
					hadNonDaemon = true
				}
			}
		}
		delete(d.agy.rt.detachedTools, tid)
	}
	d.agy.rt.mu.Unlock()
	for _, ref := range refs {
		if ref.tailCancel != nil {
			ref.tailCancel()
		}
	}
	if status == "interrupted" {
		clearedSess := make(map[string]struct{}, len(refs)+1)
		for _, ref := range refs {
			if ref != nil && ref.sessionID != "" {
				if _, seen := clearedSess[ref.sessionID]; !seen {
					clearedSess[ref.sessionID] = struct{}{}
					d.svc.ClearDeferredBackgroundUnread(ref.sessionID)
				}
			}
		}
		if sess, _, ok := d.svc.Store().FindSessionByThreadID(tid); ok {
			if _, seen := clearedSess[sess.ID]; !seen {
				d.svc.ClearDeferredBackgroundUnread(sess.ID)
			}
		}
	}
	if hadNonDaemon {
		d.svc.NotifyBackgroundWorkChanged()
	}

	nowMs := time.Now().UnixMilli()
	for _, ref := range refs {
		it := agentsvc.CloneTurnItem(ref.item)
		it.Status = status
		if it.Kind == "subagent" {
			if it.CompletedAtMs <= 0 {
				it.CompletedAtMs = nowMs
			}
			for j := range it.Subagents {
				if agentproto.IsSubagentActiveStatus(it.Subagents[j].Status) || it.Subagents[j].Status == "" {
					it.Subagents[j].Status = status
					if it.Subagents[j].CompletedAtMs <= 0 {
						it.Subagents[j].CompletedAtMs = nowMs
					}
					if strings.TrimSpace(it.Subagents[j].ThreadID) != "" {
						if it.Subagents[j].Result == "" {
							if resText := d.summarizeAntigravitySubagentTranscript(it.Subagents[j].ThreadID); resText != "" {
								it.Subagents[j].Result = resText
							}
						}
						d.upsertAntigravityChildSubagentSession(ref.sessionID, tid, ref.turnID, it.StartedAtMs, &it.Subagents[j])
					}
				}
			}
		}
		if it.DurationMs <= 0 && it.StartedAtMs > 0 && nowMs > it.StartedAtMs {
			it.DurationMs = nowMs - it.StartedAtMs
		}
		d.updatePersistedAntigravityTurnItem(ref.sessionID, ref.turnID, it)
		cp := agentsvc.CloneTurnItem(it)
		ref.emitMu.Lock()
		ref.settled = true
		if it.Kind == "subagent" {
			d.svc.EmitSessionEvent(agentproto.SessionEvent{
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
			d.svc.EmitSessionEvent(agentproto.SessionEvent{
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

func (d *Driver) timeoutAntigravityDetachedTool(ref *agyDetachedToolRef, reason string) {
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
	var it agentproto.TurnItem
	otherFiniteOnThread := false
	otherFiniteOnSession := false
	sessionID := ref.sessionID
	turnID := ref.turnID

	d.agy.rt.mu.Lock()
	byTool := d.agy.rt.detachedTools[tid]
	if byTool == nil || byTool[toolCallID] != ref {
		d.agy.rt.mu.Unlock()
		return
	}
	tailCancel = ref.tailCancel
	curClient = ref.client
	if curClient == nil {
		curClient = d.antigravityClientForThreadLocked(tid)
	}
	it = agentsvc.CloneTurnItem(ref.item)
	delete(byTool, toolCallID)
	if len(byTool) == 0 {
		delete(d.agy.rt.detachedTools, tid)
	}
	d.recordAntigravitySettledToolsLocked(tid, []string{toolCallID})

	for _, r := range d.agy.rt.detachedTools[tid] {
		if r != nil && !r.isDaemon {
			otherFiniteOnThread = true
			break
		}
	}
	for _, m := range d.agy.rt.detachedTools {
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
		if d.agy.rt.loadedSessions == nil {
			d.agy.rt.loadedSessions = make(map[string]agyLoadedSessionMeta)
		}
		meta := d.agy.rt.loadedSessions[tid]
		meta.suppressOutOfTurnUntil = time.Now().Add(3 * time.Second)
		meta.clearPendingWakeup()
		d.agy.rt.loadedSessions[tid] = meta
	}
	d.agy.rt.mu.Unlock()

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
			it.Output = agentsvc.TruncateHeadTailUTF8Bytes(strings.TrimRight(it.Output, "\n")+"\n\n"+trimmed, agentsvc.MaxItemOutputBytes)
		} else {
			it.Output = trimmed
		}
	}
	d.updatePersistedAntigravityTurnItem(sessionID, turnID, it)

	cp := agentsvc.CloneTurnItem(it)
	ref.emitMu.Lock()
	ref.settled = true
	d.svc.EmitSessionEvent(agentproto.SessionEvent{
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

	flushedUnread := false
	drainQueued := false
	if !otherFiniteOnSession && sessionID != "" {
		d.clearIdleAntigravityCycles([]string{sessionID})
		if d.svc.HasQueuedTurns(sessionID) {
			d.svc.ClearDeferredBackgroundUnread(sessionID)
			drainQueued = true
		} else {
			flushedUnread = d.svc.FlushDeferredBackgroundUnread(sessionID)
			d.svc.TriggerSessionWakeOnDone(sessionID, "completed", "")
		}
	}
	if !flushedUnread {
		d.svc.NotifyBackgroundWorkChanged()
	}

	if !otherFiniteOnThread && curClient != nil {
		_ = curClient.SessionCancel(tid)
	}
	if drainQueued {
		go d.svc.DrainNextQueuedTurn(sessionID)
	}
}

