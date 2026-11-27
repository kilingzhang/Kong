//go:build !ios && !android

package agentsvc

import (
	"context"
	"fmt"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
	"strings"
	"time"
)

func (s *Service) handleChildTurnStarted(sess Session, n protocol.TurnStartedNotification) {
	sm := subMetaVal(sess)
	if s.isAncestorTurnInterrupted(sm.ParentThreadID, sm.ParentTurn) {
		go s.interruptChildThreadByID(n.ThreadID, n.Turn.ID)
		pSess := Session{ID: sess.Lineage.ParentSessionID}
		if sm.ParentThreadID != "" {
			pSess.BindProviderThread(DriverCodex, "codex:default", "", sm.ParentThreadID, 0)
		}
		s.syncSubagentAndEmit(subagentSyncParams{
			parentSess:     pSess,
			parentThreadID: sm.ParentThreadID,
			parentTurnID:   sm.ParentTurn,
			childThreadID:  n.ThreadID,
			status:         SubagentStatusInterrupted,
			completedAtMs:  time.Now().UnixMilli(),
		})
		return
	}
	wantInterrupt := s.onNotificationTurnStarted(sess.ID, n.Turn.ID)
	if wantInterrupt {
		go s.interruptChildThreadByID(n.ThreadID, n.Turn.ID)
		return
	}
	nowMs := time.Now().UnixMilli()
	updated, snap, _, err := s.store.UpsertSubagentSession(UpsertSubagentSessionOptions{
		ParentSessionID: sess.Lineage.ParentSessionID,
		ParentThreadID:  sm.ParentThreadID,
		ParentTurnID:    sm.ParentTurn,
		ThreadID:        sess.ActiveNativeThreadID(),
		Status:          SubagentStatusRunning,
		StartedAtMs:     nowMs,
	})
	if err == nil {
		sess = updated
		s.notifyIndexChanged(snap)
	}
	s.emitParentSubagentSnapshot(sess)
	go s.backfillChildTurnInput(sess.ID, n.ThreadID, n.Turn.ID)
}

func formatSubagentProgressLine(ti TurnItem) string {
	switch ti.Kind {
	case "command":
		for _, act := range ti.Actions {
			switch act.Kind {
			case "read":
				if act.Path != "" {
					return "Reading " + act.Path
				}
			case "search":
				if q := firstNonEmptyString(act.Query, act.Path); q != "" {
					return "Searching " + q
				}
			case "list_files":
				if act.Path != "" {
					return "Listing " + act.Path
				}
			}
		}
		if cmd := strings.TrimSpace(ti.Command); cmd != "" {
			return "Running " + CleanSubagentResultPreview(cmd, 96)
		}
	case "file_change":
		if len(ti.Changes) > 0 && strings.TrimSpace(ti.Changes[0].Path) != "" {
			if len(ti.Changes) > 1 {
				return fmt.Sprintf("Editing %s (+%d)", ti.Changes[0].Path, len(ti.Changes)-1)
			}
			return "Editing " + ti.Changes[0].Path
		}
		return "Editing files"
	case "mcp_tool":
		tool := joinNonEmpty([]string{strings.TrimSpace(ti.ToolServer), strings.TrimSpace(ti.ToolName)}, ":")
		if tool != "" {
			return "Tool " + tool
		}
	case "web_search":
		if q := strings.TrimSpace(ti.Query); q != "" {
			return "Searching " + CleanSubagentResultPreview(q, 80)
		}
	}
	return ""
}

func (s *Service) reportSubagentProgress(childSess Session, ti TurnItem) {
	childTID := childSess.ActiveNativeThreadID()
	if !childSess.IsSubagent() || childTID == "" {
		return
	}
	line := formatSubagentProgressLine(ti)
	if line == "" {
		return
	}
	childSM := subMetaVal(childSess)
	s.subagents.subagentMu.Lock()
	s.ensureSubagentMapsLocked()
	entry := s.subagents.subagentEntries[childTID]
	if entry == nil {
		entry = &liveSubagentEntry{
			childThreadID:   childTID,
			childSessionID:  childSess.ID,
			parentSessionID: childSess.Lineage.ParentSessionID,
			parentThreadID:  childSM.ParentThreadID,
			parentTurnID:    childSM.ParentTurn,
			emittedTurns:    make(map[string]bool),
		}
		s.subagents.subagentEntries[childTID] = entry
	}
	if IsSubagentSettledStatus(childSM.Status) || IsSubagentSettledStatus(entry.item.Status) {
		s.subagents.subagentMu.Unlock()
		return
	}
	if entry.lastProgress == line {
		s.subagents.subagentMu.Unlock()
		return
	}
	entry.lastProgress = line
	parentSessID := firstNonEmptyString(entry.parentSessionID, childSess.Lineage.ParentSessionID)
	parentTID := firstNonEmptyString(entry.parentThreadID, childSM.ParentThreadID)
	parentTurnID := firstNonEmptyString(entry.parentTurnID, childSM.ParentTurn)
	item := buildSubagentMetaAndItem(childSess, entry, "", line)
	entry.item = cloneTurnItem(item)
	s.subagents.subagentMu.Unlock()

	if parentSessID != "" {
		tiCopy := cloneTurnItem(item)
		s.emitEvent(SessionEvent{
			Type:       "subagent_updated",
			SessionID:  parentSessID,
			ThreadID:   parentTID,
			TurnID:     parentTurnID,
			ItemID:     tiCopy.ID,
			Status:     tiCopy.Status,
			DurationMs: tiCopy.DurationMs,
			Text:       tiCopy.Text,
			Item:       &tiCopy,
		})
	}
}

func extractFinalSubagentReply(items []TurnItem, errMsg string) string {
	for i := len(items) - 1; i >= 0; i-- {
		if items[i].Kind == "assistant" && strings.TrimSpace(items[i].Text) != "" {
			return strings.TrimSpace(items[i].Text)
		}
	}
	return strings.TrimSpace(errMsg)
}

func (s *Service) handleChildTurnCompleted(sess Session, status protocol.TurnStatus, completedItems []TurnItem, errMsg string) {
	subStatus := SubagentStatusCompleted
	switch status {
	case protocol.TurnStatusInterrupted:
		subStatus = SubagentStatusInterrupted
	case protocol.TurnStatusFailed:
		subStatus = SubagentStatusFailed
	}
	rawResult := extractFinalSubagentReply(completedItems, errMsg)
	storedResult := CleanSubagentResultPreview(rawResult, subagentResultMaxChars)
	nowMs := time.Now().UnixMilli()
	sm := subMetaVal(sess)

	updated, snap, changed, err := s.store.UpsertSubagentSession(UpsertSubagentSessionOptions{
		ParentSessionID: sess.Lineage.ParentSessionID,
		ParentThreadID:  sm.ParentThreadID,
		ParentTurnID:    sm.ParentTurn,
		ThreadID:        sess.ActiveNativeThreadID(),
		Status:          subStatus,
		Result:          storedResult,
		CompletedAtMs:   nowMs,
	})
	if err == nil {
		sess = updated
		if changed {
			s.notifyIndexChanged(snap)
		}
	}
	s.emitParentSubagentSnapshot(sess)

	if subStatus == SubagentStatusCompleted || subStatus == SubagentStatusFailed {
		s.maybeWakeIdleParentForSubagent(sess, subStatus, rawResult)
	}
}

func (s *Service) setSubagentWaitingState(subagentSessionID string, waiting bool) {
	sess, _, ok := s.store.FindSessionAny(subagentSessionID)
	sm := subMetaVal(sess)
	if !ok || !sess.IsSubagent() || IsSubagentSettledStatus(sm.Status) {
		return
	}
	nextStatus := SubagentStatusRunning
	if waiting {
		if sm.Status == SubagentStatusWaiting {
			return
		}
		nextStatus = SubagentStatusWaiting
	} else if sm.Status != SubagentStatusWaiting {
		return
	}
	updated, snap, changed, err := s.store.UpsertSubagentSession(UpsertSubagentSessionOptions{
		ParentSessionID: sess.Lineage.ParentSessionID,
		ParentThreadID:  sm.ParentThreadID,
		ParentTurnID:    sm.ParentTurn,
		ThreadID:        sess.ActiveNativeThreadID(),
		Status:          nextStatus,
	})
	if err != nil {
		return
	}
	if changed {
		s.notifyIndexChanged(snap)
	}
	s.emitParentSubagentSnapshot(updated)
}

func (s *Service) updateSubagentTitleAndEmit(sess Session, newTitle string) {
	if !sess.IsSubagent() || strings.TrimSpace(newTitle) == "" {
		return
	}
	if updated, snap, err := s.store.UpdateSession(sess.ID, func(st *Session) {
		st.Title = strings.TrimSpace(newTitle)
		st.TitleAuto = false
		st.TitlePending = false
	}); err == nil {
		sess = updated
		s.notifyIndexChanged(snap)
	}
	s.emitParentSubagentSnapshot(sess)
}

func (s *Service) emitParentSubagentSnapshot(childSess Session) {
	childTID := childSess.ActiveNativeThreadID()
	if !childSess.IsSubagent() || childTID == "" {
		return
	}
	childSM := subMetaVal(childSess)
	s.subagents.subagentMu.Lock()
	s.ensureSubagentMapsLocked()
	entry := s.subagents.subagentEntries[childTID]
	if entry == nil {
		entry = &liveSubagentEntry{
			childThreadID:   childTID,
			childSessionID:  childSess.ID,
			parentSessionID: childSess.Lineage.ParentSessionID,
			parentThreadID:  childSM.ParentThreadID,
			parentTurnID:    childSM.ParentTurn,
			emittedTurns:    make(map[string]bool),
		}
		s.subagents.subagentEntries[childTID] = entry
	}
	parentSessID := firstNonEmptyString(entry.parentSessionID, childSess.Lineage.ParentSessionID)
	parentTID := firstNonEmptyString(entry.parentThreadID, childSM.ParentThreadID)
	parentTurnID := firstNonEmptyString(entry.parentTurnID, childSM.ParentTurn)
	progress := ""
	if !IsSubagentSettledStatus(childSM.Status) {
		progress = entry.lastProgress
	}
	item := buildSubagentMetaAndItem(childSess, entry, "", progress)
	entry.item = cloneTurnItem(item)
	turnKey := firstNonEmptyString(parentTurnID, "_default")
	eventType := "subagent_updated"
	if !entry.emittedTurns[turnKey] {
		entry.emittedTurns[turnKey] = true
		eventType = "item_started"
	}
	s.subagents.subagentMu.Unlock()

	if parentSessID != "" {
		tiCopy := cloneTurnItem(item)
		s.emitEvent(SessionEvent{
			Type:       eventType,
			SessionID:  parentSessID,
			ThreadID:   parentTID,
			TurnID:     parentTurnID,
			ItemID:     tiCopy.ID,
			Status:     tiCopy.Status,
			DurationMs: tiCopy.DurationMs,
			Text:       tiCopy.Text,
			Item:       &tiCopy,
		})
	}
}

func (s *Service) interruptChildThreadByID(childThreadID, explicitTurnID string) {
	childTID := strings.TrimSpace(childThreadID)
	if childTID == "" {
		return
	}
	proc, _, ok := s.currentProc()
	if !ok || proc == nil || proc.Client == nil {
		return
	}
	turnID := strings.TrimSpace(explicitTurnID)
	if turnID == "" {
		if childSess, _, found := s.store.FindSessionByThreadIDAny(childTID); found {
			turnID = s.activeTurn(childSess.ID)
		}
	}
	if turnID == "" {
		return
	}
	rpcCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, _ = proc.Client.Turn.Interrupt(rpcCtx, protocol.TurnInterruptParams{
		ThreadID: childTID,
		TurnID:   turnID,
	})
}

func (s *Service) interruptSubagentChild(ctx context.Context, child Session) error {
	if !child.IsSubagent() {
		return nil
	}
	if child.EffectiveEngine() == EngineClaude {
		childSM := subMetaVal(child)
		taskID := ""
		if strings.HasPrefix(childSM.SubagentID, "claude:") {
			taskID = strings.TrimSpace(strings.TrimPrefix(childSM.SubagentID, "claude:"))
		} else if childSM.TaskType == "workflow_member" || strings.HasPrefix(childSM.SubagentID, "claude-wf-member:") {
			if coord, _, ok := s.store.FindSessionAny(child.Lineage.ParentSessionID); ok && coord.ProviderSubagent != nil {
				coordSubID := strings.TrimSpace(coord.ProviderSubagent.SubagentID)
				if strings.HasPrefix(coordSubID, "claude:") {
					taskID = strings.TrimSpace(strings.TrimPrefix(coordSubID, "claude:"))
				}
			}
		}
		if rootSess, ok := s.resolveRootParentSession(child); ok && rootSess.ID != "" && taskID != "" {
			if err := s.StopClaudeTask(ctx, rootSess.ID, taskID); err == nil {
				return nil
			}
		}
	}
	s.cancelPendingRequestsForSession(child.ID, "cancelled")
	turnID, _ := s.activeOrRequestInterrupt(child.ID)
	nowMs := time.Now().UnixMilli()
	childSM := subMetaVal(child)
	childTID := child.ActiveNativeThreadID()
	updated, snap, changed, _ := s.store.UpsertSubagentSession(UpsertSubagentSessionOptions{
		ParentSessionID: child.Lineage.ParentSessionID,
		ParentThreadID:  childSM.ParentThreadID,
		ParentTurnID:    childSM.ParentTurn,
		ThreadID:        childTID,
		SubagentID:      childSM.SubagentID,
		Status:          SubagentStatusInterrupted,
		CompletedAtMs:   nowMs,
	})
	if changed {
		child = updated
		childTID = child.ActiveNativeThreadID()
		s.notifyIndexChanged(snap)
	}
	if childTID != "" {
		s.emitParentSubagentSnapshot(child)
	} else if strings.HasPrefix(childSM.SubagentID, "claude:") && child.Lineage.ParentSessionID != "" {
		tid := strings.TrimSpace(strings.TrimPrefix(childSM.SubagentID, "claude:"))
		if tid != "" {
			it := buildSubagentMetaAndItem(child, nil, "", "")
			it.ID = "subagent:" + tid
			if len(it.Subagents) > 0 {
				it.Subagents[0].ThreadID = tid
			}
			s.persistUpdatedSubagentTurnItem(child.Lineage.ParentSessionID, childSM.ParentTurn, it)
			s.emitEvent(SessionEvent{
				Type:       "subagent_updated",
				SessionID:  child.Lineage.ParentSessionID,
				ThreadID:   childSM.ParentThreadID,
				TurnID:     childSM.ParentTurn,
				ItemID:     it.ID,
				Status:     it.Status,
				DurationMs: it.DurationMs,
				Text:       it.Text,
				Item:       &it,
			})
		}
	}
	if childTID == "" || turnID == "" {
		return nil
	}
	proc, _, ok := s.currentProc()
	if !ok {
		return nil
	}
	rpcCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	_, err := proc.Client.Turn.Interrupt(rpcCtx, protocol.TurnInterruptParams{
		ThreadID: childTID,
		TurnID:   turnID,
	})
	return err
}

func (s *Service) maybeWakeIdleParentForSubagent(childSess Session, outcome, rawResult string) {
	childTID := childSess.ActiveNativeThreadID()
	if s.subagents.disableSubagentParentWake || !childSess.IsSubagent() || childTID == "" {
		return
	}
	childSM := subMetaVal(childSess)
	rootParent, ok := s.resolveRootParentSession(childSess)
	if !ok || rootParent.ArchivedAt != nil {
		return
	}
	if strings.TrimSpace(childSess.Lineage.ParentSessionID) != rootParent.ID {
		return
	}
	if rootParent.Status == "interrupted" || rootParent.Status == "error" {
		return
	}
	if s.isAncestorTurnInterrupted(childSM.ParentThreadID, childSM.ParentTurn) {
		return
	}
	if s.isSessionBusyForQueue(rootParent.ID, rootParent) || s.hasQueuedTurns(rootParent.ID) || len(s.PendingRequests(rootParent.ID)) > 0 {
		return
	}
	wakeKey := interruptedTurnKey(firstNonEmptyString(childSM.ParentTurn, childSess.Lineage.ParentSessionID), childTID)
	nowMs := time.Now().UnixMilli()
	s.subagents.subagentMu.Lock()
	s.ensureSubagentMapsLocked()
	cutoff := nowMs - wokenSubagentTTLMs
	for k, ts := range s.subagents.wokenSubagents {
		if ts < cutoff {
			delete(s.subagents.wokenSubagents, k)
		}
	}
	if _, already := s.subagents.wokenSubagents[wakeKey]; already {
		s.subagents.subagentMu.Unlock()
		return
	}
	s.subagents.wokenSubagents[wakeKey] = nowMs
	s.subagents.subagentMu.Unlock()

	title := FormatSubagentDisplayTitle(childSM.AgentPath, childSM.Role, childSess.Title, childTID)
	rawBody := firstNonEmptyString(rawResult, childSM.Result)
	promptPreview := CleanSubagentResultPreview(rawBody, 1200)
	wakePrompt := formatSubagentIdleWakePrompt(title, outcome, promptPreview)

	var wakeMeta SubagentStateMeta
	if built := buildSubagentMetaAndItem(childSess, nil, "", ""); len(built.Subagents) > 0 {
		wakeMeta = built.Subagents[0]
	}
	wakeMeta.Title = title
	wakeMeta.Status = firstNonEmptyString(outcome, wakeMeta.Status, SubagentStatusCompleted)
	if resPreview := CleanSubagentResultPreview(rawBody, subagentPreviewMaxRunes); resPreview != "" {
		wakeMeta.Result = resPreview
	}

	go func(parentID, prompt string, meta SubagentStateMeta) {
		// Brief yield lets turn_completed bookkeeping finish settling before checking idle again.
		time.Sleep(150 * time.Millisecond)
		latest, _, ok := s.store.FindSession(parentID)
		if !ok || latest.ArchivedAt != nil || latest.Status != "idle" {
			return
		}
		if s.isSessionBusyForQueue(latest.ID, latest) || s.hasQueuedTurns(latest.ID) || len(s.PendingRequests(latest.ID)) > 0 {
			return
		}
		wakeCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		metaCopy := cloneWakeSubagentMeta(meta)
		_, _, _ = s.StartTurnWithOptions(wakeCtx, parentID, prompt, TurnOptions{
			RuntimeMode:     latest.RuntimeMode,
			IsSchedulerTurn: true,
			SkipTranslation: true,
			subagentWake:    &metaCopy,
		})
	}(rootParent.ID, wakePrompt, wakeMeta)
}

func (s *Service) clearSubagentRuntimeForSession(sessionID string) {
	if strings.TrimSpace(sessionID) == "" {
		return
	}
	s.subagents.subagentMu.Lock()
	defer s.subagents.subagentMu.Unlock()
	for tid, entry := range s.subagents.subagentEntries {
		if entry == nil || entry.childSessionID == sessionID || entry.parentSessionID == sessionID {
			delete(s.subagents.subagentEntries, tid)
		}
	}
	prefix := sessionID + "\x00"
	for k := range s.subagents.wakeAttrByTurn {
		if strings.HasPrefix(k, prefix) {
			delete(s.subagents.wakeAttrByTurn, k)
		}
	}
	delete(s.subagents.pendingWakes, sessionID)
}

// foldHydratedSubagentItems normalizes raw collabAgentToolCall and subAgentActivity
// wire items into deduplicated canonical Kind:"subagent" items while suppressing
// /root callbacks, interacted chatter, and duplicate spawn/wait noise.
func (s *Service) foldHydratedSubagentItems(parentSess Session, rawTurns []protocol.Turn, turns []HydrateTurn) {
	s.foldHydratedSubagentItemsWithRollout(parentSess, "", rawTurns, turns)
}

type foldedSubagentEntry struct {
	slot   int
	thread string
	status string
	model  string
	effort string
	path   string
	prompt string
	result string
	start  int64
	end    int64
}

type foldedSubagentTurnState struct {
	parentTID          string
	rolloutPath        string
	spawnPromptsLoaded bool
	byCallID           map[string]string
	byAgentPath        map[string]string
	byChild            map[string]*foldedSubagentEntry
	slotOrder          []string
	drop               map[int]bool
}

func (f *foldedSubagentTurnState) loadSpawnPrompts() {
	if f.spawnPromptsLoaded || strings.TrimSpace(f.rolloutPath) == "" {
		return
	}
	f.spawnPromptsLoaded = true
	f.byCallID, f.byAgentPath = readRolloutParentSpawnPrompts(f.rolloutPath)
}

func (f *foldedSubagentTurnState) mergeChild(slot int, childTID string, apply func(e *foldedSubagentEntry)) bool {
	tid := strings.TrimSpace(childTID)
	if tid == "" || tid == f.parentTID {
		return false
	}
	entry, exists := f.byChild[tid]
	if !exists {
		entry = &foldedSubagentEntry{slot: slot, thread: tid}
		f.byChild[tid] = entry
		f.slotOrder = append(f.slotOrder, tid)
	}
	apply(entry)
	return !exists
}

func (s *Service) foldHydratedSubagentItemsWithRollout(parentSess Session, rolloutPath string, rawTurns []protocol.Turn, turns []HydrateTurn) {
	if parentSess.IsSubagent() || len(turns) == 0 {
		return
	}
	parentTID := parentSess.ActiveNativeThreadID()
	st := &foldedSubagentTurnState{
		parentTID:   parentTID,
		rolloutPath: rolloutPath,
	}
	var (
		latestSnap   IndexSnapshot
		indexChanged bool
	)
	for tIdx := range turns {
		turn := &turns[tIdx]
		rawByID := make(map[string]protocol.ThreadItem)
		if tIdx < len(rawTurns) {
			for _, rw := range rawTurns[tIdx].Items {
				if rw.Value == nil {
					continue
				}
				if id := threadItemID(rw.Value); id != "" {
					rawByID[id] = rw.Value
				}
			}
		}

		st.byChild = make(map[string]*foldedSubagentEntry)
		st.slotOrder = nil
		st.drop = make(map[int]bool)

		s.collectFoldedTurnSubagents(st, turn, rawByID)
		if len(st.byChild) == 0 && len(st.drop) == 0 {
			continue
		}
		s.applyFoldedSubagentsToTurn(parentSess, turn, st, &latestSnap, &indexChanged)
	}
	if indexChanged {
		s.notifyIndexChanged(latestSnap)
	}
}

func (s *Service) collectFoldedTurnSubagents(st *foldedSubagentTurnState, turn *HydrateTurn, rawByID map[string]protocol.ThreadItem) {
	for idx, it := range turn.Items {
		raw := rawByID[it.ID]
		switch r := raw.(type) {
		case *protocol.SubAgentActivityThreadItem:
			st.drop[idx] = true
			if r == nil || r.Kind == protocol.SubAgentActivityKindInteracted || isRootAgentPath(r.AgentPath) {
				continue
			}
			childTID := strings.TrimSpace(r.AgentThreadID)
			if childTID == "" || childTID == st.parentTID {
				continue
			}
			create := r.Kind == protocol.SubAgentActivityKindStarted
			if !create && st.byChild[childTID] == nil {
				if _, _, found := s.store.FindSessionByThreadIDAny(childTID); !found {
					continue
				}
			}
			st.loadSpawnPrompts()
			actPrompt := firstNonEmptyString(st.byCallID[strings.TrimSpace(r.ID)], st.byAgentPath[strings.TrimSpace(r.AgentPath)])
			st.mergeChild(idx, childTID, func(f *foldedSubagentEntry) {
				f.path = firstNonEmptyString(strings.TrimSpace(r.AgentPath), f.path)
				f.model = firstNonEmptyString(strings.TrimSpace(derefString(r.Model)), f.model)
				f.prompt = firstNonEmptyString(actPrompt, f.prompt)
				if r.ReasoningEffort != nil && f.effort == "" {
					f.effort = string(*r.ReasoningEffort)
				}
				if sMs := derefInt64Ptr(r.StartedAtMs); sMs > 0 && (f.start == 0 || sMs < f.start) {
					f.start = sMs
				}
				if eMs := derefInt64Ptr(r.CompletedAtMs); eMs > 0 && r.Kind != protocol.SubAgentActivityKindStarted {
					f.end = eMs
				}
				switch r.Kind {
				case protocol.SubAgentActivityKindStarted:
					if f.status == "" {
						f.status = SubagentStatusRunning
					}
				case protocol.SubAgentActivityKindCompleted:
					if f.status == "" || !IsSubagentSettledStatus(f.status) {
						f.status = SubagentStatusCompleted
					}
				case protocol.SubAgentActivityKindInterrupted:
					f.status = SubagentStatusInterrupted
				}
			})

		case *protocol.CollabAgentToolCallThreadItem:
			st.drop[idx] = true
			if r == nil {
				continue
			}
			senderTID := firstNonEmptyString(strings.TrimSpace(r.SenderThreadId), st.parentTID)
			childIDs := collectCollabChildIDs(r, senderTID, st.parentTID)
			if len(childIDs) == 0 {
				continue
			}
			isSpawn := r.Tool == protocol.CollabAgentToolSpawnAgent
			for _, childTID := range childIDs {
				if !isSpawn && st.byChild[childTID] == nil {
					if _, _, found := s.store.FindSessionByThreadIDAny(childTID); !found {
						continue
					}
				}
				state, hasState := r.AgentsStates[childTID]
				st.mergeChild(idx, childTID, func(f *foldedSubagentEntry) {
					f.model = firstNonEmptyString(strings.TrimSpace(derefString(r.Model)), f.model)
					if r.ReasoningEffort != nil && f.effort == "" {
						f.effort = string(*r.ReasoningEffort)
					}
					f.prompt = firstNonEmptyString(strings.TrimSpace(derefString(r.Prompt)), f.prompt)
					if sMs := derefInt64Ptr(r.StartedAtMs); sMs > 0 && (f.start == 0 || sMs < f.start) {
						f.start = sMs
					}
					if hasState {
						if mapped := mapCollabAgentStatusToSubagent(state.Status, f.status); mapped != "" {
							if !IsSubagentSettledStatus(f.status) || IsSubagentSettledStatus(mapped) {
								f.status = mapped
							}
						}
						if state.Message != nil && strings.TrimSpace(*state.Message) != "" {
							f.result = strings.TrimSpace(*state.Message)
						}
					} else if isSpawn && f.status == "" {
						switch r.Status {
						case protocol.CollabAgentToolCallStatusFailed:
							f.status = SubagentStatusFailed
						case protocol.CollabAgentToolCallStatusInterrupted:
							f.status = SubagentStatusInterrupted
						default:
							f.status = SubagentStatusSpawning
						}
					}
					if IsSubagentSettledStatus(f.status) {
						if eMs := derefInt64Ptr(r.CompletedAtMs); eMs > 0 && f.end == 0 {
							f.end = eMs
						}
					}
				})
			}

		default:
			if it.Kind == "subagent" && len(it.Subagents) > 0 && it.Subagents[0].ThreadID != "" {
				childTID := it.Subagents[0].ThreadID
				st.drop[idx] = true
				st.mergeChild(idx, childTID, func(f *foldedSubagentEntry) {
					f.path = firstNonEmptyString(it.Subagents[0].AgentPath, f.path)
					f.model = firstNonEmptyString(it.Subagents[0].Model, f.model)
					f.effort = firstNonEmptyString(it.Subagents[0].ReasoningEffort, f.effort)
					f.prompt = firstNonEmptyString(it.Subagents[0].Message, f.prompt)
					f.status = firstNonEmptyString(it.Status, f.status)
					f.result = firstNonEmptyString(it.Subagents[0].Result, f.result)
					if it.StartedAtMs > 0 && f.start == 0 {
						f.start = it.StartedAtMs
					}
					if it.CompletedAtMs > 0 {
						f.end = it.CompletedAtMs
					}
				})
			}
		}
	}
}

func (s *Service) applyFoldedSubagentsToTurn(parentSess Session, turn *HydrateTurn, st *foldedSubagentTurnState, latestSnap *IndexSnapshot, indexChanged *bool) {
	insertAtSlot := make(map[int][]TurnItem)
	for _, childTID := range st.slotOrder {
		f := st.byChild[childTID]
		s.registerChildThread(st.parentTID, childTID)
		childSess, _, found := s.store.FindSessionByThreadIDAny(childTID)
		childSM := subMetaVal(childSess)
		cleanPrompt := cleanSubagentPromptText(f.prompt)
		if (!found || f.path != "" || f.model != "" || cleanPrompt != "" || f.result != "") && parentSess.ID != "" {
			status := f.status
			if status == "" {
				if IsSubagentSettledStatus(childSM.Status) {
					status = childSM.Status
				} else if turn.Status != "inProgress" && turn.Status != "running" {
					status = SubagentStatusCompleted
				} else {
					status = SubagentStatusRunning
				}
			}
			title := FormatSubagentDisplayTitle(f.path, childSM.Role, childSess.Title, childTID)
			upserted, snap, changed, err := s.store.UpsertSubagentSession(UpsertSubagentSessionOptions{
				ParentSessionID: parentSess.ID,
				ParentThreadID:  st.parentTID,
				ParentTurnID:    turn.TurnID,
				ThreadID:        childTID,
				SubagentID:      "codex:" + childTID,
				AgentPath:       f.path,
				Title:           title,
				Origin:          SubagentOriginProviderNative,
				Status:          status,
				Model:           f.model,
				ReasoningEffort: f.effort,
				Prompt:          cleanPrompt,
				Result:          CleanSubagentResultPreview(f.result, subagentResultMaxChars),
				StartedAtMs:     f.start,
				CompletedAtMs:   f.end,
			})
			if err == nil {
				childSess = upserted
				if changed {
					*latestSnap = snap
					*indexChanged = true
				}
			}
		}
		if childSess.ActiveNativeThreadID() == "" {
			childSess = Session{
				Lineage: SessionLineage{Kind: LineageKindSubagent},
				ProviderSubagent: &ProviderSubagentMeta{
					Origin:     SubagentOriginProviderNative,
					SubagentID: "codex:" + childTID,
					AgentPath:  f.path,
					Status:     firstNonEmptyString(f.status, SubagentStatusCompleted),
					Prompt:     cleanPrompt,
					Result:     f.result,
				},
				UserSelection: ExecutionProfile{
					Driver:             DriverCodex,
					ProviderInstanceID: "codex:default",
					Model:              firstNonEmptyString(f.model, parentSess.UserSelection.Model),
					Effort:             firstNonEmptyString(f.effort, parentSess.UserSelection.Effort),
				},
			}
			childSess.BindProviderThread(DriverCodex, "codex:default", "", childTID, f.start)
		}
		item := buildSubagentMetaAndItem(childSess, nil, f.prompt, "")
		if item.StartedAtMs == 0 && f.start > 0 {
			item.StartedAtMs = f.start
		}
		if item.CompletedAtMs == 0 && f.end > 0 {
			item.CompletedAtMs = f.end
		}
		if item.DurationMs == 0 && item.StartedAtMs > 0 && item.CompletedAtMs > item.StartedAtMs {
			item.DurationMs = item.CompletedAtMs - item.StartedAtMs
		}
		insertAtSlot[f.slot] = append(insertAtSlot[f.slot], item)
	}

	rebuilt := make([]TurnItem, 0, len(turn.Items))
	for idx, it := range turn.Items {
		if inserted := insertAtSlot[idx]; len(inserted) > 0 {
			rebuilt = append(rebuilt, inserted...)
		}
		if st.drop[idx] {
			continue
		}
		rebuilt = append(rebuilt, it)
	}
	turn.Items = rebuilt
}
