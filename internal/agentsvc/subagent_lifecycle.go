//go:build !ios && !android

package agentsvc

import (
	"context"
	"fmt"
	"kong/internal/agentproto"
	"strings"
	"time"
)

var (
	subagentIdleWakeYieldDelay = 150 * time.Millisecond
	subagentIdleWakeRetryDelay = 250 * time.Millisecond
)

func (s *Service) handleChildTurnStarted(sess agentproto.Session, threadID, turnID string) {
	sm := subMetaVal(sess)
	if s.isAncestorTurnInterrupted(sm.ParentThreadID, sm.ParentTurn) {
		go s.interruptChildThreadByID(threadID, turnID)
		pSess := agentproto.Session{ID: sess.Lineage.ParentSessionID}
		if sm.ParentThreadID != "" {
			pSess.BindProviderThread(agentproto.DriverCodex, "codex:default", "", sm.ParentThreadID, 0)
		}
		s.syncSubagentAndEmit(subagentSyncParams{
			parentSess:     pSess,
			parentThreadID: sm.ParentThreadID,
			parentTurnID:   sm.ParentTurn,
			childThreadID:  threadID,
			status:         agentproto.SubagentStatusInterrupted,
			completedAtMs:  time.Now().UnixMilli(),
		})
		return
	}
	wantInterrupt := s.onNotificationTurnStarted(sess.ID, turnID)
	if wantInterrupt {
		go s.interruptChildThreadByID(threadID, turnID)
		return
	}
	nowMs := time.Now().UnixMilli()
	updated, snap, _, err := s.store.UpsertSubagentSession(agentproto.UpsertSubagentSessionOptions{
		ParentSessionID: sess.Lineage.ParentSessionID,
		ParentThreadID:  sm.ParentThreadID,
		ParentTurnID:    sm.ParentTurn,
		ThreadID:        sess.ActiveNativeThreadID(),
		Status:          agentproto.SubagentStatusRunning,
		StartedAtMs:     nowMs,
	})
	if err == nil {
		sess = updated
		s.notifyIndexChanged(snap)
	}
	s.emitParentSubagentSnapshot(sess)
	go s.backfillChildTurnInput(sess.ID, threadID, turnID)
}

func formatSubagentProgressLine(ti agentproto.TurnItem) string {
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
			return "Running " + agentproto.CleanSubagentResultPreview(cmd, 96)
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
			return "Searching " + agentproto.CleanSubagentResultPreview(q, 80)
		}
	}
	return ""
}

func (s *Service) reportSubagentProgress(childSess agentproto.Session, ti agentproto.TurnItem) {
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
	if agentproto.IsSubagentSettledStatus(childSM.Status) || agentproto.IsSubagentSettledStatus(entry.item.Status) {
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
		s.emitEvent(agentproto.SessionEvent{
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

func extractFinalSubagentReply(items []agentproto.TurnItem, errMsg string) string {
	for i := len(items) - 1; i >= 0; i-- {
		if items[i].Kind == "assistant" && strings.TrimSpace(items[i].Text) != "" {
			return strings.TrimSpace(items[i].Text)
		}
	}
	return strings.TrimSpace(errMsg)
}

func (s *Service) handleChildTurnCompleted(sess agentproto.Session, turnStatus string, completedItems []agentproto.TurnItem, errMsg string) {
	if s.hasQueuedTurns(sess.ID) {
		return
	}
	subStatus := agentproto.SubagentStatusCompleted
	switch turnStatus {
	case "interrupted":
		subStatus = agentproto.SubagentStatusInterrupted
	case "failed":
		subStatus = agentproto.SubagentStatusFailed
	}
	rawResult := extractFinalSubagentReply(completedItems, errMsg)
	storedResult := agentproto.PreviewMarkdownSourceWithBudget(rawResult, subagentResultMaxChars)
	nowMs := time.Now().UnixMilli()
	sm := subMetaVal(sess)

	updated, snap, changed, err := s.store.UpsertSubagentSession(agentproto.UpsertSubagentSessionOptions{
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

	if subStatus == agentproto.SubagentStatusCompleted || subStatus == agentproto.SubagentStatusFailed {
		s.maybeWakeIdleParentForSubagent(sess, subStatus, rawResult)
	}
}

func (s *Service) setSubagentWaitingState(subagentSessionID string, waiting bool) {
	sess, _, ok := s.store.FindSessionAny(subagentSessionID)
	sm := subMetaVal(sess)
	if !ok || !sess.IsSubagent() || agentproto.IsSubagentSettledStatus(sm.Status) {
		return
	}
	nextStatus := agentproto.SubagentStatusRunning
	if waiting {
		if sm.Status == agentproto.SubagentStatusWaiting {
			return
		}
		nextStatus = agentproto.SubagentStatusWaiting
	} else if sm.Status != agentproto.SubagentStatusWaiting {
		return
	}
	updated, snap, changed, err := s.store.UpsertSubagentSession(agentproto.UpsertSubagentSessionOptions{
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

func (s *Service) updateSubagentTitleAndEmit(sess agentproto.Session, newTitle string) {
	newTitle = UpstreamSessionTitle(newTitle)
	if !sess.IsSubagent() || newTitle == "" {
		return
	}
	if updated, snap, err := s.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.Title = newTitle
		st.TitleAuto = false
		st.TitlePending = false
	}); err == nil {
		sess = updated
		s.notifyIndexChanged(snap)
	}
	s.emitParentSubagentSnapshot(sess)
}

func (s *Service) emitParentSubagentSnapshot(childSess agentproto.Session) {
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
	if !agentproto.IsSubagentSettledStatus(childSM.Status) {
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
		s.emitEvent(agentproto.SessionEvent{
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
	drv, _ := s.DriverForEngine(agentproto.EngineCodex)
	ctrl, ok := drv.(SubagentTurnController)
	if !ok || ctrl == nil {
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
	_ = ctrl.InterruptChildThreadTurn(rpcCtx, childTID, turnID)
}

func (s *Service) interruptSubagentChild(ctx context.Context, child agentproto.Session) error {
	if !child.IsSubagent() {
		return nil
	}
	if child.EffectiveEngine() == agentproto.EngineClaude {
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
			if err := s.ProviderTaskStop(ctx, agentproto.DriverClaude, rootSess.ID, taskID); err == nil {
				return nil
			}
		}
	}
	s.cancelPendingRequestsForSession(child.ID, "cancelled")
	turnID, _ := s.activeOrRequestInterrupt(child.ID)
	nowMs := time.Now().UnixMilli()
	childSM := subMetaVal(child)
	childTID := child.ActiveNativeThreadID()
	updated, snap, changed, _ := s.store.UpsertSubagentSession(agentproto.UpsertSubagentSessionOptions{
		ParentSessionID: child.Lineage.ParentSessionID,
		ParentThreadID:  childSM.ParentThreadID,
		ParentTurnID:    childSM.ParentTurn,
		ThreadID:        childTID,
		SubagentID:      childSM.SubagentID,
		Status:          agentproto.SubagentStatusInterrupted,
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
			s.emitEvent(agentproto.SessionEvent{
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
	drv, _ := s.DriverForEngine(agentproto.EngineCodex)
	ctrl, ok := drv.(SubagentTurnController)
	if !ok || ctrl == nil {
		return nil
	}
	rpcCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return ctrl.InterruptChildThreadTurn(rpcCtx, childTID, turnID)
}

func (s *Service) maybeWakeIdleParentForSubagent(childSess agentproto.Session, outcome, rawResult string) {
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

	title := agentproto.FormatSubagentDisplayTitle(childSM.AgentPath, childSM.Role, childSess.Title, childTID)
	rawBody := firstNonEmptyString(rawResult, childSM.Result)
	promptPreview := agentproto.CleanSubagentResultPreview(rawBody, 1200)
	wakePrompt := formatSubagentIdleWakePrompt(title, outcome, promptPreview)

	var wakeMeta agentproto.SubagentStateMeta
	if built := buildSubagentMetaAndItem(childSess, nil, "", ""); len(built.Subagents) > 0 {
		wakeMeta = built.Subagents[0]
	}
	wakeMeta.Title = title
	wakeMeta.Status = firstNonEmptyString(outcome, wakeMeta.Status, agentproto.SubagentStatusCompleted)
	if resPreview := agentproto.PreviewMarkdownSourceWithBudget(rawBody, subagentPreviewMaxRunes); resPreview != "" {
		wakeMeta.Result = resPreview
	}

	if s.closed.Load() {
		s.releaseSubagentWakeKey(wakeKey, nowMs)
		return
	}
	s.sched.schedWG.Add(1)
	go s.runSubagentIdleParentWake(wakeKey, nowMs, rootParent.ID, childTID, wakePrompt, wakeMeta)
}

func (s *Service) releaseSubagentWakeKey(wakeKey string, expectedTS int64) {
	s.subagents.subagentMu.Lock()
	if ts, ok := s.subagents.wokenSubagents[wakeKey]; ok && ts == expectedTS {
		delete(s.subagents.wokenSubagents, wakeKey)
	}
	s.subagents.subagentMu.Unlock()
}

func (s *Service) runSubagentIdleParentWake(wakeKey string, reservedTS int64, parentID, childTID, prompt string, meta agentproto.SubagentStateMeta) {
	defer s.sched.schedWG.Done()
	baseCtx := s.sched.schedCtx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	waitCtx := func(d time.Duration) bool {
		if d <= 0 {
			return baseCtx.Err() == nil && !s.closed.Load()
		}
		timer := time.NewTimer(d)
		defer timer.Stop()
		select {
		case <-baseCtx.Done():
			return false
		case <-timer.C:
			return baseCtx.Err() == nil && !s.closed.Load()
		}
	}
	// Brief yield lets turn_completed bookkeeping finish settling before checking idle again.
	if !waitCtx(subagentIdleWakeYieldDelay) {
		s.releaseSubagentWakeKey(wakeKey, reservedTS)
		return
	}
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		if attempt > 0 && !waitCtx(subagentIdleWakeRetryDelay) {
			s.releaseSubagentWakeKey(wakeKey, reservedTS)
			return
		}
		latest, _, ok := s.store.FindSession(parentID)
		if !ok || latest.ArchivedAt != nil || (latest.Status != "idle" && !(attempt > 0 && latest.Status == "error")) {
			s.releaseSubagentWakeKey(wakeKey, reservedTS)
			return
		}
		if s.isSessionBusyForQueue(latest.ID, latest) || s.hasQueuedTurns(latest.ID) || len(s.PendingRequests(latest.ID)) > 0 {
			s.releaseSubagentWakeKey(wakeKey, reservedTS)
			return
		}
		wakeCtx, cancel := context.WithTimeout(baseCtx, 20*time.Second)
		metaCopy := cloneWakeSubagentMeta(meta)
		_, _, err := s.StartTurnWithOptions(wakeCtx, parentID, prompt, agentproto.TurnOptions{
			IsSchedulerTurn: true,
			SkipTranslation: true,
			SubagentWake:    &metaCopy,
		})
		cancel()
		if err == nil {
			return
		}
		lastErr = err
	}
	s.releaseSubagentWakeKey(wakeKey, reservedTS)
	if lastErr != nil && !s.closed.Load() {
		s.diagEvent("agent", "subagent_wake.failed", map[string]any{
			"parent_session_id": parentID,
			"child_thread_id":   childTID,
			"error":             lastErr.Error(),
		})
	}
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

// FoldedSubagentRecord describes one vendor-free subagent item extracted from a raw wire turn.
type FoldedSubagentRecord struct {
	ItemIndex             int
	CallID                string
	ChildThreadID         string
	AgentPath             string
	Status                string
	HasState              bool
	PreserveSettledStatus bool
	IsSpawn               bool
	LoadPrompts           bool
	Model                 string
	Effort                string
	Prompt                string
	Result                string
	StartedAtMs           int64
	CompletedAtMs         int64
}

// FoldedSubagentTurn carries raw subagent items extracted for one turn index so Service can
// fold them into canonical Kind:"subagent" items without importing wire types.
type FoldedSubagentTurn struct {
	TurnIndex   int
	DropIndices []int
	Records     []FoldedSubagentRecord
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

// ApplyFoldedSubagentTurns normalizes extracted raw subagent activity/collab records and existing
// Kind:"subagent" items into deduplicated canonical Kind:"subagent" timeline items.
func (s *Service) ApplyFoldedSubagentTurns(parentSess agentproto.Session, rolloutPath string, turns []agentproto.HydrateTurn, extracted []FoldedSubagentTurn) {
	if parentSess.IsSubagent() || len(turns) == 0 {
		return
	}
	extByTurn := make(map[int]FoldedSubagentTurn, len(extracted))
	for _, ext := range extracted {
		extByTurn[ext.TurnIndex] = ext
	}
	parentTID := parentSess.ActiveNativeThreadID()
	st := &foldedSubagentTurnState{
		parentTID:   parentTID,
		rolloutPath: rolloutPath,
	}
	var (
		latestSnap   agentproto.IndexSnapshot
		indexChanged bool
	)
	for tIdx := range turns {
		turn := &turns[tIdx]
		st.byChild = make(map[string]*foldedSubagentEntry)
		st.slotOrder = nil
		st.drop = make(map[int]bool)

		ext := extByTurn[tIdx]
		for _, dropIdx := range ext.DropIndices {
			st.drop[dropIdx] = true
		}
		for _, rec := range ext.Records {
			childTID := strings.TrimSpace(rec.ChildThreadID)
			if childTID == "" || childTID == st.parentTID {
				continue
			}
			if !rec.IsSpawn && st.byChild[childTID] == nil {
				if _, _, found := s.store.FindSessionByThreadIDAny(childTID); !found {
					continue
				}
			}
			prompt := rec.Prompt
			if rec.LoadPrompts {
				st.loadSpawnPrompts()
				prompt = firstNonEmptyString(st.byCallID[strings.TrimSpace(rec.CallID)], st.byAgentPath[strings.TrimSpace(rec.AgentPath)], prompt)
			}
			st.mergeChild(rec.ItemIndex, childTID, func(f *foldedSubagentEntry) {
				f.path = firstNonEmptyString(strings.TrimSpace(rec.AgentPath), f.path)
				f.model = firstNonEmptyString(strings.TrimSpace(rec.Model), f.model)
				if rec.Effort != "" && f.effort == "" {
					f.effort = rec.Effort
				}
				f.prompt = firstNonEmptyString(prompt, f.prompt)
				if rec.StartedAtMs > 0 && (f.start == 0 || rec.StartedAtMs < f.start) {
					f.start = rec.StartedAtMs
				}
				if rec.HasState {
					status := rec.Status
					if rec.PreserveSettledStatus && (f.status == agentproto.SubagentStatusCompleted || f.status == agentproto.SubagentStatusFailed) {
						status = f.status
					}
					if status != "" && (!agentproto.IsSubagentSettledStatus(f.status) || agentproto.IsSubagentSettledStatus(status)) {
						f.status = status
					}
					if strings.TrimSpace(rec.Result) != "" {
						f.result = strings.TrimSpace(rec.Result)
					}
					if agentproto.IsSubagentSettledStatus(f.status) && rec.CompletedAtMs > 0 && f.end == 0 {
						f.end = rec.CompletedAtMs
					}
				} else {
					if rec.CompletedAtMs > 0 && (!rec.IsSpawn || agentproto.IsSubagentSettledStatus(rec.Status)) && f.end == 0 {
						f.end = rec.CompletedAtMs
					}
					if rec.LoadPrompts {
						switch rec.Status {
						case agentproto.SubagentStatusRunning:
							if f.status == "" {
								f.status = agentproto.SubagentStatusRunning
							}
						case agentproto.SubagentStatusCompleted:
							if f.status == "" || !agentproto.IsSubagentSettledStatus(f.status) {
								f.status = agentproto.SubagentStatusCompleted
							}
						case agentproto.SubagentStatusInterrupted:
							f.status = agentproto.SubagentStatusInterrupted
						}
					} else if rec.Status != "" && f.status == "" {
						f.status = rec.Status
					}
				}
			})
		}

		for idx, it := range turn.Items {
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

		if len(st.byChild) == 0 && len(st.drop) == 0 {
			continue
		}
		s.applyFoldedSubagentsToTurn(parentSess, turn, st, &latestSnap, &indexChanged)
	}
	if indexChanged {
		s.notifyIndexChanged(latestSnap)
	}
}

func (s *Service) applyFoldedSubagentsToTurn(parentSess agentproto.Session, turn *agentproto.HydrateTurn, st *foldedSubagentTurnState, latestSnap *agentproto.IndexSnapshot, indexChanged *bool) {
	insertAtSlot := make(map[int][]agentproto.TurnItem)
	for _, childTID := range st.slotOrder {
		f := st.byChild[childTID]
		s.registerChildThread(st.parentTID, childTID)
		childSess, _, found := s.store.FindSessionByThreadIDAny(childTID)
		childSM := subMetaVal(childSess)
		cleanPrompt := cleanSubagentPromptText(f.prompt)
		if (!found || f.path != "" || f.model != "" || cleanPrompt != "" || f.result != "") && parentSess.ID != "" {
			status := f.status
			if status == "" {
				if agentproto.IsSubagentSettledStatus(childSM.Status) {
					status = childSM.Status
				} else if turn.Status != "inProgress" && turn.Status != "running" {
					status = agentproto.SubagentStatusCompleted
				} else {
					status = agentproto.SubagentStatusRunning
				}
			}
			title := agentproto.FormatSubagentDisplayTitle(f.path, childSM.Role, childSess.Title, childTID)
			upserted, snap, changed, err := s.store.UpsertSubagentSession(agentproto.UpsertSubagentSessionOptions{
				ParentSessionID: parentSess.ID,
				ParentThreadID:  st.parentTID,
				ParentTurnID:    turn.TurnID,
				ThreadID:        childTID,
				SubagentID:      "codex:" + childTID,
				AgentPath:       f.path,
				Title:           title,
				Origin:          agentproto.SubagentOriginProviderNative,
				Status:          status,
				Model:           f.model,
				ReasoningEffort: f.effort,
				Prompt:          cleanPrompt,
				Result:          agentproto.PreviewMarkdownSourceWithBudget(f.result, subagentResultMaxChars),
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
			parentSelection := parentSess.EffectiveUserSelection()
			childSess = agentproto.Session{
				Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindSubagent},
				ProviderSubagent: &agentproto.ProviderSubagentMeta{
					Origin:     agentproto.SubagentOriginProviderNative,
					SubagentID: "codex:" + childTID,
					AgentPath:  f.path,
					Status:     firstNonEmptyString(f.status, agentproto.SubagentStatusCompleted),
					Prompt:     cleanPrompt,
					Result:     f.result,
				},
				UserSelection: agentproto.ExecutionProfile{
					Driver:             agentproto.DriverCodex,
					ProviderInstanceID: "codex:default",
					Model:              firstNonEmptyString(f.model, parentSelection.Model),
					Effort:             firstNonEmptyString(f.effort, parentSelection.Effort),
				},
			}
			childSess.BindProviderThread(agentproto.DriverCodex, "codex:default", "", childTID, f.start)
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

	rebuilt := make([]agentproto.TurnItem, 0, len(turn.Items))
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
