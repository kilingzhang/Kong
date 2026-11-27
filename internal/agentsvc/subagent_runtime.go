//go:build !ios && !android

package agentsvc

import (
	"bytes"
	"encoding/json"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
	"strings"
	"time"
)

const (
	subagentItemIDPrefix    = "subagent:"
	maxPendingChildTurns    = 32
	pendingChildTurnTTL     = 30 * time.Second
	interruptedTurnTTLMs    = int64(5 * time.Minute / time.Millisecond)
	wokenSubagentTTLMs      = int64(10 * time.Minute / time.Millisecond)
	subagentMetaReadTimeout = 5 * time.Second
	subagentResultMaxChars  = 2000
	subagentPreviewMaxRunes = 280
)

type liveSubagentEntry struct {
	childThreadID    string
	childSessionID   string
	parentSessionID  string
	parentThreadID   string
	parentTurnID     string
	modelExplicit    bool
	promptBackfilled bool
	lastProgress     string
	emittedTurns     map[string]bool
	item             TurnItem
}

type pendingChildTurn struct {
	threadID string
	turnID   string
	seenAt   time.Time
}

func subagentCanonicalItemID(childThreadID string) string {
	return subagentItemIDPrefix + strings.TrimSpace(childThreadID)
}

func isSubagentThreadSource(th protocol.Thread) bool {
	if th.ParentThreadID != nil && strings.TrimSpace(*th.ParentThreadID) != "" {
		return true
	}
	switch th.Source.Value.(type) {
	case *protocol.SessionSourceSubAgent, protocol.SessionSourceSubAgent:
		return true
	default:
		return false
	}
}

func localHistoryTurnsEqual(a, b []HydrateTurn) bool {
	if len(a) == 0 && len(b) == 0 {
		return true
	}
	ra, ea := json.Marshal(a)
	rb, eb := json.Marshal(b)
	return ea == nil && eb == nil && bytes.Equal(ra, rb)
}

// SyncSubagentChildTranscript persists a Claude subagent or workflow member's projected turns
// to local SQLite history when changed and emits live SessionEvents for open panes.
func (s *Service) SyncSubagentChildTranscript(childSessionID string, turns []HydrateTurn, liveEvents []SessionEvent) {
	sid := strings.TrimSpace(childSessionID)
	if s == nil || sid == "" {
		return
	}
	doc := s.loadLocalHistory(localHistoryNamespaceClaude, sid)
	if !localHistoryTurnsEqual(doc.Turns, turns) {
		cloned := make([]HydrateTurn, len(turns))
		for i, t := range turns {
			cloned[i] = cloneTurnForBudget(t)
		}
		doc.Turns = cloned
		s.saveLocalHistory(localHistoryNamespaceClaude, sid, doc)
	}
	for _, ev := range liveEvents {
		ev.SessionID = sid
		s.emitEvent(ev)
	}
}

func (s *Service) persistUpdatedSubagentTurnItem(sessionID, turnID string, item TurnItem) {
	sid := strings.TrimSpace(sessionID)
	if s == nil || sid == "" || item.ID == "" {
		return
	}
	sess, _, ok := s.store.FindSessionAny(sid)
	if !ok {
		return
	}
	ns, ok := s.localHistoryNamespaceForSession(sess)
	if !ok || ns == localHistoryNamespaceAntigravity {
		return
	}
	doc := s.loadLocalHistory(ns, sid)
	if len(doc.Turns) == 0 {
		return
	}
	turnIdx := -1
	tid := strings.TrimSpace(turnID)
	if tid != "" {
		for i := len(doc.Turns) - 1; i >= 0; i-- {
			if doc.Turns[i].TurnID == tid {
				turnIdx = i
				break
			}
		}
	}
	if turnIdx < 0 {
		for i := len(doc.Turns) - 1; i >= 0; i-- {
			for j := range doc.Turns[i].Items {
				if doc.Turns[i].Items[j].ID == item.ID {
					turnIdx = i
					break
				}
			}
			if turnIdx >= 0 {
				break
			}
		}
	}
	if turnIdx < 0 {
		return
	}
	items := doc.Turns[turnIdx].Items
	itemIdx := -1
	for i := range items {
		if items[i].ID == item.ID {
			itemIdx = i
			break
		}
	}
	incoming := cloneTurnItem(item)
	if itemIdx >= 0 {
		existing := items[itemIdx]
		if IsSubagentSettledStatus(existing.Status) && IsSubagentActiveStatus(incoming.Status) && incoming.StartedAtMs <= existing.StartedAtMs {
			return
		}
		prevRaw, pErr := json.Marshal(existing)
		nextRaw, nErr := json.Marshal(incoming)
		if pErr == nil && nErr == nil && bytes.Equal(prevRaw, nextRaw) {
			return
		}
		items[itemIdx] = incoming
	} else if tid != "" && doc.Turns[turnIdx].TurnID == tid {
		items = append(items, incoming)
	} else {
		return
	}
	doc.Turns[turnIdx].Items = items
	s.saveLocalHistory(ns, sid, doc)
}

func extractSubagentMetaFromThread(th protocol.Thread) (agentPath, role, nickname string) {
	role = strings.TrimSpace(derefString(th.AgentRole))
	nickname = strings.TrimSpace(derefString(th.AgentNickname))
	extractSpawn := func(sub protocol.SubAgentSource) {
		switch sp := sub.(type) {
		case *protocol.SubAgentSourceThreadSpawn:
			if sp != nil {
				agentPath = firstNonEmptyString(agentPath, strings.TrimSpace(derefString(sp.ThreadSpawn.AgentPath)))
				role = firstNonEmptyString(role, strings.TrimSpace(derefString(sp.ThreadSpawn.AgentRole)))
				nickname = firstNonEmptyString(nickname, strings.TrimSpace(derefString(sp.ThreadSpawn.AgentNickname)))
			}
		case protocol.SubAgentSourceThreadSpawn:
			agentPath = firstNonEmptyString(agentPath, strings.TrimSpace(derefString(sp.ThreadSpawn.AgentPath)))
			role = firstNonEmptyString(role, strings.TrimSpace(derefString(sp.ThreadSpawn.AgentRole)))
			nickname = firstNonEmptyString(nickname, strings.TrimSpace(derefString(sp.ThreadSpawn.AgentNickname)))
		}
	}
	switch src := th.Source.Value.(type) {
	case *protocol.SessionSourceSubAgent:
		if src != nil {
			extractSpawn(src.SubAgent)
		}
	case protocol.SessionSourceSubAgent:
		extractSpawn(src.SubAgent)
	}
	return agentPath, role, nickname
}

func subagentStatusFromThreadStatus(ts protocol.ThreadStatus) string {
	switch v := ts.(type) {
	case *protocol.ThreadStatusActive:
		return SubagentStatusRunning
	case protocol.ThreadStatusActive:
		_ = v
		return SubagentStatusRunning
	case *protocol.ThreadStatusSystemError:
		return SubagentStatusFailed
	case protocol.ThreadStatusSystemError:
		return SubagentStatusFailed
	default:
		return SubagentStatusCompleted
	}
}

func mapCollabAgentStatusToSubagent(st protocol.CollabAgentStatus, currentStatus string) string {
	switch st {
	case protocol.CollabAgentStatusPendingInit:
		return SubagentStatusSpawning
	case protocol.CollabAgentStatusRunning:
		return SubagentStatusRunning
	case protocol.CollabAgentStatusCompleted:
		return SubagentStatusCompleted
	case protocol.CollabAgentStatusInterrupted:
		return SubagentStatusInterrupted
	case protocol.CollabAgentStatusErrored, protocol.CollabAgentStatusNotFound:
		return SubagentStatusFailed
	case protocol.CollabAgentStatusShutdown:
		if currentStatus == SubagentStatusCompleted || currentStatus == SubagentStatusFailed {
			return currentStatus
		}
		return SubagentStatusInterrupted
	default:
		return ""
	}
}

func derefInt64Ptr(ptr *int64) int64 {
	if ptr == nil {
		return 0
	}
	return *ptr
}

func (s *Service) ensureSubagentMapsLocked() {
	if s.subagents.parentThreadByChild == nil {
		s.subagents.parentThreadByChild = make(map[string]string)
	}
	if s.subagents.subagentEntries == nil {
		s.subagents.subagentEntries = make(map[string]*liveSubagentEntry)
	}
	if s.subagents.pendingChildTurns == nil {
		s.subagents.pendingChildTurns = make(map[string]*pendingChildTurn)
	}
	if s.subagents.interruptedNativeTurns == nil {
		s.subagents.interruptedNativeTurns = make(map[string]int64)
	}
	if s.subagents.wokenSubagents == nil {
		s.subagents.wokenSubagents = make(map[string]int64)
	}
	if s.subagents.subagentBackfillInFlight == nil {
		s.subagents.subagentBackfillInFlight = make(map[string]bool)
	}
}

func subMetaVal(s Session) ProviderSubagentMeta {
	if s.ProviderSubagent == nil {
		return ProviderSubagentMeta{}
	}
	return *s.ProviderSubagent
}

func applySubagentAttribution(req *PendingRequest, sub *Session) {
	if req == nil || sub == nil {
		return
	}
	sm := subMetaVal(*sub)
	req.SubagentSessionID = sub.ID
	req.SubagentTitle = FormatSubagentDisplayTitle(sm.AgentPath, sm.Role, sub.Title, sub.ActiveNativeThreadID())
}

// UpsertSubagentSession inserts or updates a child subagent session record and
// broadcasts an updated index snapshot when persisted state changed.
func (s *Service) UpsertSubagentSession(opts UpsertSubagentSessionOptions) (Session, IndexSnapshot, bool, error) {
	sess, snap, changed, err := s.store.UpsertSubagentSession(opts)
	if err == nil && changed {
		s.notifyIndexChanged(snap)
	}
	return sess, snap, changed, err
}

func (s *Service) resolveApprovalOwnerByThreadID(threadID string) (Session, Project, *Session, bool) {
	sess, proj, ok := s.resolveSessionByThreadID(threadID)
	if !ok {
		return Session{}, Project{}, nil, false
	}
	if !sess.IsSubagent() {
		return sess, proj, nil, true
	}
	originSubagent := cloneSession(sess)
	cur := sess
	curProj := proj
	for depth := 0; depth < 8 && cur.IsSubagent(); depth++ {
		if parentID := strings.TrimSpace(cur.Lineage.ParentSessionID); parentID != "" {
			if pSess, pProj, found := s.store.FindSessionAny(parentID); found {
				cur = pSess
				curProj = pProj
				continue
			}
		}
		sm := subMetaVal(cur)
		parentThread := strings.TrimSpace(sm.ParentThreadID)
		if parentThread == "" && cur.ActiveNativeThreadID() != "" {
			s.subagents.subagentMu.RLock()
			parentThread = s.subagents.parentThreadByChild[cur.ActiveNativeThreadID()]
			s.subagents.subagentMu.RUnlock()
		}
		if parentThread != "" {
			if pSess, pProj, found := s.store.FindSessionByThreadIDAny(parentThread); found {
				cur = pSess
				curProj = pProj
				continue
			}
		}
		break
	}
	return cur, curProj, &originSubagent, true
}

func (s *Service) resolveRootParentSession(child Session) (Session, bool) {
	cur := child
	for depth := 0; depth < 8 && cur.IsSubagent(); depth++ {
		parentID := strings.TrimSpace(cur.Lineage.ParentSessionID)
		if parentID == "" {
			break
		}
		parent, _, ok := s.store.FindSession(parentID)
		if !ok {
			return Session{}, false
		}
		cur = parent
	}
	if cur.IsSubagent() {
		return Session{}, false
	}
	return cur, true
}

func (s *Service) registerPendingChildTurn(threadID, turnID string) {
	tid := strings.TrimSpace(threadID)
	turnID = strings.TrimSpace(turnID)
	if tid == "" || turnID == "" {
		return
	}
	now := time.Now()
	s.subagents.subagentMu.Lock()
	defer s.subagents.subagentMu.Unlock()
	s.ensureSubagentMapsLocked()

	cutoff := now.Add(-pendingChildTurnTTL)
	for k, v := range s.subagents.pendingChildTurns {
		if v == nil || v.seenAt.Before(cutoff) {
			delete(s.subagents.pendingChildTurns, k)
		}
	}
	if len(s.subagents.pendingChildTurns) >= maxPendingChildTurns {
		var oldestKey string
		var oldestTime time.Time
		for k, v := range s.subagents.pendingChildTurns {
			if oldestKey == "" || v.seenAt.Before(oldestTime) {
				oldestKey = k
				oldestTime = v.seenAt
			}
		}
		if oldestKey != "" {
			delete(s.subagents.pendingChildTurns, oldestKey)
		}
	}
	s.subagents.pendingChildTurns[tid] = &pendingChildTurn{
		threadID: tid,
		turnID:   turnID,
		seenAt:   now,
	}
}

func (s *Service) takePendingChildTurn(threadID string) (pendingChildTurn, bool) {
	tid := strings.TrimSpace(threadID)
	if tid == "" {
		return pendingChildTurn{}, false
	}
	now := time.Now()
	s.subagents.subagentMu.Lock()
	defer s.subagents.subagentMu.Unlock()
	if s.subagents.pendingChildTurns == nil {
		return pendingChildTurn{}, false
	}
	p, ok := s.subagents.pendingChildTurns[tid]
	delete(s.subagents.pendingChildTurns, tid)
	if !ok || p == nil || now.Sub(p.seenAt) > pendingChildTurnTTL {
		return pendingChildTurn{}, false
	}
	return *p, true
}

func interruptedTurnKey(threadID, turnID string) string {
	return strings.TrimSpace(threadID) + "|" + strings.TrimSpace(turnID)
}

func (s *Service) markAncestorTurnInterrupted(threadID, turnID string) {
	tid := strings.TrimSpace(threadID)
	if tid == "" {
		return
	}
	nowMs := time.Now().UnixMilli()
	s.subagents.subagentMu.Lock()
	s.ensureSubagentMapsLocked()
	cutoff := nowMs - interruptedTurnTTLMs
	for k, ts := range s.subagents.interruptedNativeTurns {
		if ts < cutoff {
			delete(s.subagents.interruptedNativeTurns, k)
		}
	}
	if strings.TrimSpace(turnID) != "" {
		s.subagents.interruptedNativeTurns[interruptedTurnKey(tid, turnID)] = nowMs
	}
	s.subagents.interruptedNativeTurns[interruptedTurnKey(tid, "")] = nowMs
	s.subagents.subagentMu.Unlock()
}

func (s *Service) clearInterruptedThreadMarker(threadID string) {
	tid := strings.TrimSpace(threadID)
	if tid == "" {
		return
	}
	s.subagents.subagentMu.Lock()
	delete(s.subagents.interruptedNativeTurns, interruptedTurnKey(tid, ""))
	s.subagents.subagentMu.Unlock()
}

func (s *Service) isAncestorTurnInterrupted(threadID, turnID string) bool {
	tid := strings.TrimSpace(threadID)
	if tid == "" {
		return false
	}
	nowMs := time.Now().UnixMilli()
	s.subagents.subagentMu.RLock()
	defer s.subagents.subagentMu.RUnlock()
	if len(s.subagents.interruptedNativeTurns) == 0 {
		return false
	}
	if strings.TrimSpace(turnID) != "" {
		if ts, ok := s.subagents.interruptedNativeTurns[interruptedTurnKey(tid, turnID)]; ok && nowMs-ts <= interruptedTurnTTLMs {
			return true
		}
	}
	if ts, ok := s.subagents.interruptedNativeTurns[interruptedTurnKey(tid, "")]; ok && nowMs-ts <= interruptedTurnTTLMs {
		return true
	}
	return false
}

func buildSubagentMetaAndItem(sess Session, entry *liveSubagentEntry, fallbackPrompt, progress string) TurnItem {
	nowMs := time.Now().UnixMilli()
	sm := subMetaVal(sess)
	threadID := sess.ActiveNativeThreadID()
	startedMs := derefInt64Ptr(sm.StartedAt)
	if startedMs <= 0 && entry != nil {
		startedMs = entry.item.StartedAtMs
	}
	if startedMs <= 0 {
		startedMs = sess.CreatedAt
	}
	if startedMs <= 0 {
		startedMs = nowMs
	}
	completedMs := derefInt64Ptr(sm.CompletedAt)
	if completedMs <= 0 && entry != nil {
		completedMs = entry.item.CompletedAtMs
	}
	status := firstNonEmptyString(sm.Status, SubagentStatusRunning)
	var durMs int64
	if startedMs > 0 && completedMs > startedMs {
		durMs = completedMs - startedMs
	}
	title := FormatSubagentDisplayTitle(sm.AgentPath, sm.Role, sess.Title, threadID)
	msg := firstNonEmptyString(cleanSubagentPromptText(fallbackPrompt), cleanSubagentPromptText(sm.Prompt))
	if msg == "" && entry != nil && len(entry.item.Subagents) > 0 {
		msg = cleanSubagentPromptText(entry.item.Subagents[0].Message)
	}
	resultPreview := CleanSubagentResultPreview(sm.Result, subagentPreviewMaxRunes)
	text := resultPreview
	if text == "" {
		text = strings.TrimSpace(progress)
	}
	if text == "" && msg != "" {
		text = CleanSubagentResultPreview(msg, subagentPreviewMaxRunes)
	}
	if progress == "" && entry != nil && len(entry.item.Subagents) > 0 {
		progress = entry.item.Subagents[0].Progress
	}
	meta := SubagentStateMeta{
		SubagentID:             firstNonEmptyString(sm.SubagentID, "codex:"+threadID),
		SessionID:              sess.ID,
		ThreadID:               threadID,
		AgentPath:              sm.AgentPath,
		Role:                   sm.Role,
		Title:                  title,
		Origin:                 firstNonEmptyString(sm.Origin, SubagentOriginProviderNative),
		Model:                  sess.UserSelection.Model,
		ReasoningEffort:        sess.UserSelection.Effort,
		Status:                 status,
		Message:                msg,
		Result:                 resultPreview,
		Progress:               progress,
		StartedAtMs:            startedMs,
		CompletedAtMs:          completedMs,
		WorktreePath:           sm.WorktreePath,
		Branch:                 sm.Branch,
		RemoteEnvironmentID:    sm.RemoteEnvironmentID,
		RemoteEnvironmentLabel: sm.RemoteEnvironmentLabel,
		RemoteThreadID:         sm.RemoteThreadID,
	}
	return TurnItem{
		ID:            subagentCanonicalItemID(threadID),
		Kind:          "subagent",
		Status:        status,
		StartedAtMs:   startedMs,
		CompletedAtMs: completedMs,
		DurationMs:    durMs,
		Text:          text,
		Subagents:     []SubagentStateMeta{meta},
	}
}

type subagentSyncParams struct {
	parentSess     Session
	parentThreadID string
	parentTurnID   string
	childThreadID  string
	agentPath      string
	role           string
	title          string
	status         string
	model          string
	modelExplicit  bool
	effort         string
	prompt         string
	result         string
	startedAtMs    int64
	completedAtMs  int64
	createMissing  bool
}

func (s *Service) syncSubagentAndEmit(p subagentSyncParams) {
	childTID := strings.TrimSpace(p.childThreadID)
	parentActiveTID := p.parentSess.ActiveNativeThreadID()
	if childTID == "" || childTID == p.parentThreadID || childTID == parentActiveTID {
		return
	}
	parentTID := firstNonEmptyString(strings.TrimSpace(p.parentThreadID), parentActiveTID)
	s.registerChildThread(parentTID, childTID)

	existing, _, hasExisting := s.store.FindSessionByThreadIDAny(childTID)
	if !hasExisting && !p.createMissing {
		return
	}

	var curEntry *liveSubagentEntry
	s.subagents.subagentMu.RLock()
	if s.subagents.subagentEntries != nil {
		curEntry = s.subagents.subagentEntries[childTID]
	}
	s.subagents.subagentMu.RUnlock()

	if p.parentSess.ID != "" && s.isAncestorTurnInterrupted(parentTID, p.parentTurnID) && IsSubagentActiveStatus(p.status) {
		p.status = SubagentStatusInterrupted
		if p.completedAtMs <= 0 {
			p.completedAtMs = time.Now().UnixMilli()
		}
		go s.interruptChildThreadByID(childTID, "")
	}

	existingSM := subMetaVal(existing)
	resolvedTitle := strings.TrimSpace(p.title)
	if resolvedTitle == "" {
		existingPath := existingSM.AgentPath
		if p.agentPath != "" && !isRootAgentPath(p.agentPath) {
			existingPath = p.agentPath
		}
		existingRole := firstNonEmptyString(p.role, existingSM.Role)
		existingTitle := existing.Title
		if existingPath != "" || existingRole != "" || existingTitle == "" {
			resolvedTitle = FormatSubagentDisplayTitle(existingPath, existingRole, existingTitle, childTID)
		}
	}

	opts := UpsertSubagentSessionOptions{
		ParentSessionID: p.parentSess.ID,
		ParentThreadID:  parentTID,
		ParentTurnID:    p.parentTurnID,
		ThreadID:        childTID,
		SubagentID:      "codex:" + childTID,
		AgentPath:       p.agentPath,
		Role:            p.role,
		Title:           resolvedTitle,
		Origin:          SubagentOriginProviderNative,
		Status:          p.status,
		Model:           p.model,
		ReasoningEffort: p.effort,
		Prompt:          cleanSubagentPromptText(p.prompt),
		Result:          CleanSubagentResultPreview(p.result, subagentResultMaxChars),
		StartedAtMs:     p.startedAtMs,
		CompletedAtMs:   p.completedAtMs,
	}
	childSess, snap, changed, err := s.store.UpsertSubagentSession(opts)
	if err != nil {
		return
	}
	if changed {
		s.notifyIndexChanged(snap)
	}

	childSM := subMetaVal(childSess)
	if pendingTurn, hadPending := s.takePendingChildTurn(childTID); hadPending {
		if s.isAncestorTurnInterrupted(childSM.ParentThreadID, childSM.ParentTurn) {
			go s.interruptChildThreadByID(childTID, pendingTurn.turnID)
		} else if !IsSubagentSettledStatus(childSM.Status) {
			_ = s.onNotificationTurnStarted(childSess.ID, pendingTurn.turnID)
			if updated, uSnap, _, uErr := s.store.UpsertSubagentSession(UpsertSubagentSessionOptions{
				ParentSessionID: childSess.Lineage.ParentSessionID,
				ParentThreadID:  childSM.ParentThreadID,
				ParentTurnID:    childSM.ParentTurn,
				ThreadID:        childTID,
				Status:          SubagentStatusRunning,
			}); uErr == nil {
				childSess = updated
				childSM = subMetaVal(childSess)
				s.notifyIndexChanged(uSnap)
			}
		}
	}

	parentSessID := firstNonEmptyString(p.parentSess.ID, childSess.Lineage.ParentSessionID)
	parentTurn := strings.TrimSpace(p.parentTurnID)
	if parentTurn == "" && curEntry != nil {
		parentTurn = curEntry.parentTurnID
	}
	item := buildSubagentMetaAndItem(childSess, curEntry, p.prompt, "")

	var eventType string
	s.subagents.subagentMu.Lock()
	s.ensureSubagentMapsLocked()
	entry := s.subagents.subagentEntries[childTID]
	if entry == nil {
		entry = &liveSubagentEntry{
			childThreadID:   childTID,
			childSessionID:  childSess.ID,
			parentSessionID: parentSessID,
			parentThreadID:  parentTID,
			parentTurnID:    parentTurn,
			emittedTurns:    make(map[string]bool),
		}
		s.subagents.subagentEntries[childTID] = entry
	}
	entry.childSessionID = childSess.ID
	if parentSessID != "" {
		entry.parentSessionID = parentSessID
	}
	if parentTurn != "" {
		entry.parentTurnID = parentTurn
	}
	if p.modelExplicit {
		entry.modelExplicit = true
	}
	entry.item = cloneTurnItem(item)
	turnKey := firstNonEmptyString(parentTurn, "_default")
	if !entry.emittedTurns[turnKey] {
		entry.emittedTurns[turnKey] = true
		eventType = "item_started"
	} else {
		eventType = "subagent_updated"
	}
	needBackfill := !entry.modelExplicit || (!entry.promptBackfilled && strings.TrimSpace(childSM.Prompt) == "")
	s.subagents.subagentMu.Unlock()

	if needBackfill {
		s.maybeTriggerSubagentMetaBackfill(childTID)
	}

	if parentSessID != "" {
		tiCopy := cloneTurnItem(item)
		s.emitEvent(SessionEvent{
			Type:       eventType,
			SessionID:  parentSessID,
			ThreadID:   parentTID,
			TurnID:     parentTurn,
			ItemID:     tiCopy.ID,
			Status:     tiCopy.Status,
			DurationMs: tiCopy.DurationMs,
			Text:       tiCopy.Text,
			Item:       &tiCopy,
		})
	}
}

func (s *Service) handleParentSubagentWireItem(sess Session, threadID, turnID string, raw protocol.ThreadItem) bool {
	if raw == nil {
		return false
	}
	sessTID := sess.ActiveNativeThreadID()
	switch it := raw.(type) {
	case *protocol.SubAgentActivityThreadItem:
		if it == nil {
			return true
		}
		agentPath := strings.TrimSpace(it.AgentPath)
		childTID := strings.TrimSpace(it.AgentThreadID)
		if it.Kind == protocol.SubAgentActivityKindInteracted || isRootAgentPath(agentPath) || childTID == "" || childTID == threadID || childTID == sessTID {
			return true
		}
		var subStatus string
		createMissing := false
		switch it.Kind {
		case protocol.SubAgentActivityKindStarted:
			subStatus = SubagentStatusRunning
			createMissing = true
		case protocol.SubAgentActivityKindCompleted:
			subStatus = SubagentStatusCompleted
		case protocol.SubAgentActivityKindInterrupted:
			subStatus = SubagentStatusInterrupted
		}
		model := strings.TrimSpace(derefString(it.Model))
		effort := ""
		if it.ReasoningEffort != nil {
			effort = string(*it.ReasoningEffort)
		}
		s.syncSubagentAndEmit(subagentSyncParams{
			parentSess:     sess,
			parentThreadID: threadID,
			parentTurnID:   turnID,
			childThreadID:  childTID,
			agentPath:      agentPath,
			status:         subStatus,
			model:          model,
			modelExplicit:  model != "",
			effort:         effort,
			startedAtMs:    derefInt64Ptr(it.StartedAtMs),
			completedAtMs:  derefInt64Ptr(it.CompletedAtMs),
			createMissing:  createMissing,
		})
		return true

	case *protocol.CollabAgentToolCallThreadItem:
		if it == nil {
			return true
		}
		senderTID := firstNonEmptyString(strings.TrimSpace(it.SenderThreadId), threadID)
		childIDs := collectCollabChildIDs(it, senderTID, sessTID)
		if len(childIDs) == 0 {
			return true
		}
		isSpawn := it.Tool == protocol.CollabAgentToolSpawnAgent
		prompt := strings.TrimSpace(derefString(it.Prompt))
		model := strings.TrimSpace(derefString(it.Model))
		effort := ""
		if it.ReasoningEffort != nil {
			effort = string(*it.ReasoningEffort)
		}
		for _, childTID := range childIDs {
			existing, _, _ := s.store.FindSessionByThreadIDAny(childTID)
			existingSM := subMetaVal(existing)
			state, hasState := it.AgentsStates[childTID]
			var subStatus string
			if hasState {
				subStatus = mapCollabAgentStatusToSubagent(state.Status, existingSM.Status)
			} else if isSpawn {
				switch it.Status {
				case protocol.CollabAgentToolCallStatusFailed:
					subStatus = SubagentStatusFailed
				case protocol.CollabAgentToolCallStatusInterrupted:
					subStatus = SubagentStatusInterrupted
				default:
					subStatus = SubagentStatusSpawning
				}
			} else {
				switch it.Tool {
				case protocol.CollabAgentToolCloseAgent:
					if it.Status == protocol.CollabAgentToolCallStatusCompleted && existingSM.Status != "" && !IsSubagentSettledStatus(existingSM.Status) {
						subStatus = SubagentStatusInterrupted
					}
				case protocol.CollabAgentToolInterruptAgent:
					if it.Status == protocol.CollabAgentToolCallStatusCompleted {
						subStatus = SubagentStatusInterrupted
					}
				}
			}
			var resultMsg string
			if hasState && state.Message != nil {
				resultMsg = strings.TrimSpace(*state.Message)
			}
			completedMs := derefInt64Ptr(it.CompletedAtMs)
			if !IsSubagentSettledStatus(subStatus) {
				completedMs = 0
			}
			s.syncSubagentAndEmit(subagentSyncParams{
				parentSess:     sess,
				parentThreadID: senderTID,
				parentTurnID:   turnID,
				childThreadID:  childTID,
				status:         subStatus,
				model:          model,
				modelExplicit:  model != "",
				effort:         effort,
				prompt:         prompt,
				result:         resultMsg,
				startedAtMs:    derefInt64Ptr(it.StartedAtMs),
				completedAtMs:  completedMs,
				createMissing:  isSpawn,
			})
		}
		return true

	default:
		return false
	}
}
