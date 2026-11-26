//go:build !ios && !android

package agentsvc

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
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

func isRootAgentPath(agentPath string) bool {
	trimmed := strings.TrimSpace(agentPath)
	return trimmed == "/root" || trimmed == "root"
}

// FormatSubagentDisplayTitle converts a wire agentPath like "/root/shared_markup_entry"
// or fallback role/title into a readable label ("Shared Markup Entry").
func FormatSubagentDisplayTitle(agentPath, role, fallbackTitle, threadID string) string {
	if formatted := formatAgentPathSegment(agentPath); formatted != "" {
		return formatted
	}
	if cleanRole := formatSubagentTokenWords(role); cleanRole != "" && !strings.EqualFold(cleanRole, "root") {
		return cleanRole
	}
	fb := strings.TrimSpace(fallbackTitle)
	if fb != "" && !isRootAgentPath(fb) {
		return fb
	}
	tid := strings.TrimSpace(threadID)
	if len(tid) > 6 {
		return "Agent " + tid[len(tid)-6:]
	}
	if tid != "" {
		return "Agent " + tid
	}
	return "Subagent"
}

func formatAgentPathSegment(rawPath string) string {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" || isRootAgentPath(trimmed) {
		return ""
	}
	parts := strings.Split(trimmed, "/")
	var nonEmpty []string
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			nonEmpty = append(nonEmpty, p)
		}
	}
	if len(nonEmpty) == 0 {
		return ""
	}
	if len(nonEmpty) == 1 && strings.EqualFold(nonEmpty[0], "root") {
		return ""
	}
	seg := nonEmpty[len(nonEmpty)-1]
	return formatSubagentTokenWords(seg)
}

func formatSubagentTokenWords(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	fields := strings.FieldsFunc(trimmed, func(r rune) bool {
		return r == '_' || r == '-' || unicode.IsSpace(r)
	})
	if len(fields) == 0 {
		return ""
	}
	for i, w := range fields {
		runes := []rune(w)
		if len(runes) == 0 {
			continue
		}
		runes[0] = unicode.ToUpper(runes[0])
		fields[i] = string(runes)
	}
	return strings.Join(fields, " ")
}

// CleanSubagentResultPreview strips common markdown markers and collapses whitespace
// into a bounded preview suitable for inline subagent rows and tooltips.
func CleanSubagentResultPreview(raw string, maxRunes int) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	lines := strings.Split(s, "\n")
	cleaned := make([]string, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		for strings.HasPrefix(line, "#") || strings.HasPrefix(line, ">") {
			line = strings.TrimSpace(strings.TrimLeft(line, "#>"))
		}
		if strings.HasPrefix(line, "- ") || strings.HasPrefix(line, "* ") {
			line = strings.TrimSpace(line[2:])
		}
		if line != "" {
			cleaned = append(cleaned, line)
		}
	}
	joined := strings.Join(cleaned, " ")
	joined = strings.ReplaceAll(joined, "**", "")
	joined = strings.ReplaceAll(joined, "__", "")
	joined = strings.ReplaceAll(joined, "`", "")
	joined = strings.Join(strings.Fields(joined), " ")
	if maxRunes <= 0 {
		return joined
	}
	runes := []rune(joined)
	if len(runes) <= maxRunes {
		return joined
	}
	if maxRunes <= 3 {
		return string(runes[:maxRunes])
	}
	return strings.TrimSpace(string(runes[:maxRunes-3])) + "..."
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
	if s.parentThreadByChild == nil {
		s.parentThreadByChild = make(map[string]string)
	}
	if s.subagentEntries == nil {
		s.subagentEntries = make(map[string]*liveSubagentEntry)
	}
	if s.pendingChildTurns == nil {
		s.pendingChildTurns = make(map[string]*pendingChildTurn)
	}
	if s.interruptedNativeTurns == nil {
		s.interruptedNativeTurns = make(map[string]int64)
	}
	if s.wokenSubagents == nil {
		s.wokenSubagents = make(map[string]int64)
	}
	if s.subagentBackfillInFlight == nil {
		s.subagentBackfillInFlight = make(map[string]bool)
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
			s.subagentMu.RLock()
			parentThread = s.parentThreadByChild[cur.ActiveNativeThreadID()]
			s.subagentMu.RUnlock()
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
	s.subagentMu.Lock()
	defer s.subagentMu.Unlock()
	s.ensureSubagentMapsLocked()

	cutoff := now.Add(-pendingChildTurnTTL)
	for k, v := range s.pendingChildTurns {
		if v == nil || v.seenAt.Before(cutoff) {
			delete(s.pendingChildTurns, k)
		}
	}
	if len(s.pendingChildTurns) >= maxPendingChildTurns {
		var oldestKey string
		var oldestTime time.Time
		for k, v := range s.pendingChildTurns {
			if oldestKey == "" || v.seenAt.Before(oldestTime) {
				oldestKey = k
				oldestTime = v.seenAt
			}
		}
		if oldestKey != "" {
			delete(s.pendingChildTurns, oldestKey)
		}
	}
	s.pendingChildTurns[tid] = &pendingChildTurn{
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
	s.subagentMu.Lock()
	defer s.subagentMu.Unlock()
	if s.pendingChildTurns == nil {
		return pendingChildTurn{}, false
	}
	p, ok := s.pendingChildTurns[tid]
	delete(s.pendingChildTurns, tid)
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
	s.subagentMu.Lock()
	s.ensureSubagentMapsLocked()
	cutoff := nowMs - interruptedTurnTTLMs
	for k, ts := range s.interruptedNativeTurns {
		if ts < cutoff {
			delete(s.interruptedNativeTurns, k)
		}
	}
	if strings.TrimSpace(turnID) != "" {
		s.interruptedNativeTurns[interruptedTurnKey(tid, turnID)] = nowMs
	}
	s.interruptedNativeTurns[interruptedTurnKey(tid, "")] = nowMs
	s.subagentMu.Unlock()
}

func (s *Service) clearInterruptedThreadMarker(threadID string) {
	tid := strings.TrimSpace(threadID)
	if tid == "" {
		return
	}
	s.subagentMu.Lock()
	delete(s.interruptedNativeTurns, interruptedTurnKey(tid, ""))
	s.subagentMu.Unlock()
}

func (s *Service) isAncestorTurnInterrupted(threadID, turnID string) bool {
	tid := strings.TrimSpace(threadID)
	if tid == "" {
		return false
	}
	nowMs := time.Now().UnixMilli()
	s.subagentMu.RLock()
	defer s.subagentMu.RUnlock()
	if len(s.interruptedNativeTurns) == 0 {
		return false
	}
	if strings.TrimSpace(turnID) != "" {
		if ts, ok := s.interruptedNativeTurns[interruptedTurnKey(tid, turnID)]; ok && nowMs-ts <= interruptedTurnTTLMs {
			return true
		}
	}
	if ts, ok := s.interruptedNativeTurns[interruptedTurnKey(tid, "")]; ok && nowMs-ts <= interruptedTurnTTLMs {
		return true
	}
	return false
}

func (s *Service) hasLiveOrStoredSubagent(childThreadID string) bool {
	tid := strings.TrimSpace(childThreadID)
	if tid == "" {
		return false
	}
	s.subagentMu.RLock()
	_, hasLive := s.subagentEntries[tid]
	s.subagentMu.RUnlock()
	if hasLive {
		return true
	}
	sess, _, ok := s.store.FindSessionByThreadIDAny(tid)
	return ok && sess.IsSubagent()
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
	s.subagentMu.RLock()
	if s.subagentEntries != nil {
		curEntry = s.subagentEntries[childTID]
	}
	s.subagentMu.RUnlock()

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
	s.subagentMu.Lock()
	s.ensureSubagentMapsLocked()
	entry := s.subagentEntries[childTID]
	if entry == nil {
		entry = &liveSubagentEntry{
			childThreadID:   childTID,
			childSessionID:  childSess.ID,
			parentSessionID: parentSessID,
			parentThreadID:  parentTID,
			parentTurnID:    parentTurn,
			emittedTurns:    make(map[string]bool),
		}
		s.subagentEntries[childTID] = entry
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
	s.subagentMu.Unlock()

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

func collectCollabChildIDs(it *protocol.CollabAgentToolCallThreadItem, parentThreadID, sessionThreadID string) []string {
	if it == nil {
		return nil
	}
	seen := make(map[string]bool, len(it.ReceiverThreadIds)+len(it.AgentsStates))
	var out []string
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id == "" || id == parentThreadID || id == sessionThreadID || seen[id] {
			return
		}
		seen[id] = true
		out = append(out, id)
	}
	for _, id := range it.ReceiverThreadIds {
		add(id)
	}
	if len(it.AgentsStates) > 0 {
		keys := make([]string, 0, len(it.AgentsStates))
		for id := range it.AgentsStates {
			keys = append(keys, id)
		}
		sort.Strings(keys)
		for _, id := range keys {
			add(id)
		}
	}
	return out
}

type rolloutSubagentInputRecord struct {
	id       string
	turnID   string
	text     string
	sentAtMs int64
}

func looksLikeEncryptedSubagentBlob(s string) bool {
	trimmed := strings.TrimSpace(s)
	return strings.HasPrefix(trimmed, "gAAAAAB") && len(trimmed) > 40 && !strings.ContainsAny(trimmed, " \t\r\n")
}

func cleanSubagentPromptText(s string) string {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" || looksLikeEncryptedSubagentBlob(trimmed) {
		return ""
	}
	return truncateUTF8Bytes(trimmed, maxHydrateItemTextBytes)
}

func extractSubagentEnvelopePayload(raw string, hasEncrypted bool) (msgType, payload string, ok bool) {
	norm := strings.ReplaceAll(raw, "\r\n", "\n")
	trimmed := strings.TrimLeft(norm, " \t\n")
	if strings.HasPrefix(trimmed, "Message Type:") {
		firstLine := trimmed
		if nl := strings.IndexByte(trimmed, '\n'); nl >= 0 {
			firstLine = trimmed[:nl]
		}
		msgType = strings.TrimSpace(strings.TrimPrefix(firstLine, "Message Type:"))
		if strings.EqualFold(msgType, "FINAL_ANSWER") {
			return "", "", false
		}
		idx := strings.Index(trimmed, "\nPayload:")
		if idx < 0 {
			return "", "", false
		}
		rest := trimmed[idx+len("\nPayload:"):]
		if strings.HasPrefix(rest, "\n") {
			rest = rest[1:]
		} else {
			rest = strings.TrimLeft(rest, " \t")
		}
		payload = strings.TrimRight(rest, " \t\r\n")
	} else {
		payload = strings.TrimSpace(norm)
	}
	if strings.TrimSpace(payload) == "" || (hasEncrypted && strings.TrimSpace(payload) == "") || looksLikeEncryptedSubagentBlob(payload) {
		return "", "", false
	}
	return msgType, truncateUTF8Bytes(payload, maxHydrateItemTextBytes), true
}

func readRolloutSubagentInputRecords(rolloutPath, subagentPath string) []rolloutSubagentInputRecord {
	p := strings.TrimSpace(rolloutPath)
	if p == "" {
		return nil
	}
	f, err := os.Open(p)
	if err != nil {
		return nil
	}
	defer f.Close()

	targetPath := strings.TrimSpace(subagentPath)
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 2<<20)

	var (
		curTurnID string
		records   []rolloutSubagentInputRecord
	)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var top struct {
			Timestamp string          `json:"timestamp"`
			Type      string          `json:"type"`
			Payload   json.RawMessage `json:"payload"`
		}
		if json.Unmarshal([]byte(line), &top) != nil || len(top.Payload) == 0 {
			continue
		}
		switch top.Type {
		case "turn_context":
			var tc struct {
				TurnID string `json:"turn_id"`
			}
			if json.Unmarshal(top.Payload, &tc) == nil && strings.TrimSpace(tc.TurnID) != "" {
				curTurnID = strings.TrimSpace(tc.TurnID)
			}
		case "response_item":
			var am struct {
				Type      string `json:"type"`
				ID        string `json:"id"`
				Author    string `json:"author"`
				Recipient string `json:"recipient"`
				Content   []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
				Passthrough struct {
					TurnID     string  `json:"turn_id"`
					CreateTime float64 `json:"create_time"`
				} `json:"internal_chat_message_metadata_passthrough"`
			}
			if json.Unmarshal(top.Payload, &am) != nil || am.Type != "agent_message" {
				continue
			}
			recipient := strings.TrimSpace(am.Recipient)
			author := strings.TrimSpace(am.Author)
			if isRootAgentPath(recipient) {
				continue
			}
			if targetPath != "" {
				if recipient != "" && recipient != targetPath {
					continue
				}
				if author != "" && (author == targetPath || strings.HasPrefix(author, targetPath+"/")) {
					continue
				}
			}
			var parts []string
			hasEncrypted := false
			for _, part := range am.Content {
				switch part.Type {
				case "input_text", "text":
					if part.Text != "" {
						parts = append(parts, part.Text)
					}
				case "encrypted_content":
					hasEncrypted = true
				}
			}
			_, body, ok := extractSubagentEnvelopePayload(strings.Join(parts, "\n"), hasEncrypted)
			if !ok {
				continue
			}
			turnID := firstNonEmptyString(strings.TrimSpace(am.Passthrough.TurnID), curTurnID)
			var sentAtMs int64
			if am.Passthrough.CreateTime > 0 {
				sentAtMs = int64(am.Passthrough.CreateTime * 1000)
			} else if ts, err := time.Parse(time.RFC3339Nano, top.Timestamp); err == nil {
				sentAtMs = ts.UnixMilli()
			}
			recID := firstNonEmptyString(strings.TrimSpace(am.ID), fmt.Sprintf("subagent-in-%s-%d", turnID, len(records)))
			records = append(records, rolloutSubagentInputRecord{
				id:       recID,
				turnID:   turnID,
				text:     body,
				sentAtMs: sentAtMs,
			})
		}
	}
	return records
}

func readRolloutParentSpawnPrompts(rolloutPath string) (byCallID map[string]string, byAgentPath map[string]string) {
	p := strings.TrimSpace(rolloutPath)
	if p == "" {
		return nil, nil
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, nil
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 2<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var top struct {
			Type    string          `json:"type"`
			Payload json.RawMessage `json:"payload"`
		}
		if json.Unmarshal([]byte(line), &top) != nil || top.Type != "response_item" || len(top.Payload) == 0 {
			continue
		}
		var fc struct {
			Type      string `json:"type"`
			Name      string `json:"name"`
			Namespace string `json:"namespace"`
			CallID    string `json:"call_id"`
			Arguments string `json:"arguments"`
		}
		if json.Unmarshal(top.Payload, &fc) != nil || fc.Type != "function_call" || fc.Namespace != "collaboration" {
			continue
		}
		if fc.Name != "spawn_agent" && fc.Name != "followup_task" {
			continue
		}
		var args struct {
			TaskName string `json:"task_name"`
			Message  string `json:"message"`
			Prompt   string `json:"prompt"`
		}
		if json.Unmarshal([]byte(fc.Arguments), &args) != nil {
			continue
		}
		msg := cleanSubagentPromptText(firstNonEmptyString(args.Message, args.Prompt))
		if msg == "" {
			continue
		}
		if callID := strings.TrimSpace(fc.CallID); callID != "" {
			if byCallID == nil {
				byCallID = make(map[string]string)
			}
			byCallID[callID] = msg
		}
		if fc.Name == "spawn_agent" {
			if taskName := strings.TrimSpace(args.TaskName); taskName != "" {
				if !strings.HasPrefix(taskName, "/") {
					taskName = "/root/" + taskName
				}
				if byAgentPath == nil {
					byAgentPath = make(map[string]string)
				}
				if byAgentPath[taskName] == "" {
					byAgentPath[taskName] = msg
				}
			}
		}
	}
	return byCallID, byAgentPath
}

func matchingRolloutTurnInputs(recs []rolloutSubagentInputRecord, turnID string) []rolloutSubagentInputRecord {
	tid := strings.TrimSpace(turnID)
	if tid == "" {
		return recs
	}
	var out []rolloutSubagentInputRecord
	for _, rec := range recs {
		if rec.turnID == tid || (rec.turnID == "" && len(recs) == 1) {
			out = append(out, rec)
		}
	}
	return out
}

func findMatchingTurnUserItem(items []TurnItem, id, text string) int {
	trimmed := strings.TrimSpace(text)
	for i := range items {
		it := &items[i]
		if id != "" && it.ID == id {
			return i
		}
		if it.Kind == "user" && it.Phase != "steer" && trimmed != "" && strings.TrimSpace(it.Text) == trimmed {
			return i
		}
	}
	return -1
}

func findMatchingTurnUserItemWithInput(items []TurnItem, live TurnItem) int {
	if idx := findMatchingTurnUserItem(items, live.ID, live.Text); idx >= 0 {
		return idx
	}
	if strings.TrimSpace(live.Text) != "" {
		return -1
	}
	for i := range items {
		it := &items[i]
		if it.Kind == "user" && it.Phase != "steer" && strings.TrimSpace(it.Text) == "" && userItemsShareResourceInput(*it, live) {
			return i
		}
	}
	return -1
}

func turnHasPrimaryUserItem(items []TurnItem) bool {
	for i := range items {
		if items[i].Kind == "user" && items[i].Phase != "steer" {
			return true
		}
	}
	return false
}

func insertPrimaryUserItem(items []TurnItem, item TurnItem) []TurnItem {
	insertAt := 0
	for insertAt < len(items) && items[insertAt].Kind == "user" && items[insertAt].Phase != "steer" {
		insertAt++
	}
	return slices.Insert(items, insertAt, item)
}

func (s *Service) readSubagentThreadHeader(ctx context.Context, childThreadID string) (th protocol.Thread, explicitModel, explicitEffort string, ok bool) {
	proc, _, curOK := s.currentProc()
	if !curOK || proc == nil || proc.Client == nil {
		return protocol.Thread{}, "", "", false
	}
	readResp, err := proc.Client.Thread.Read(ctx, protocol.ThreadReadParams{
		ThreadID:     childThreadID,
		IncludeTurns: protocol.Ptr(false),
	})
	if err == nil {
		th = readResp.Thread
		explicitModel = strings.TrimSpace(derefString(th.Model))
		if th.ReasoningEffort != nil {
			explicitEffort = string(*th.ReasoningEffort)
		}
		return th, explicitModel, explicitEffort, true
	}
	resumeResp, rErr := proc.Client.Thread.Resume(ctx, protocol.ThreadResumeParams{
		ThreadID:     childThreadID,
		ExcludeTurns: protocol.Ptr(true),
	})
	if rErr != nil {
		return protocol.Thread{}, "", "", false
	}
	th = resumeResp.Thread
	explicitModel = firstNonEmptyString(strings.TrimSpace(resumeResp.Model), strings.TrimSpace(derefString(th.Model)))
	if resumeResp.ReasoningEffort != nil {
		explicitEffort = string(*resumeResp.ReasoningEffort)
	} else if th.ReasoningEffort != nil {
		explicitEffort = string(*th.ReasoningEffort)
	}
	return th, explicitModel, explicitEffort, true
}

func (s *Service) emitChildTurnInputItemIfMissing(sessionID, threadID string, rec rolloutSubagentInputRecord) {
	text := cleanSubagentPromptText(rec.text)
	if sessionID == "" || text == "" {
		return
	}
	var (
		turnID string
		item   TurnItem
		emit   bool
	)
	s.streamMu.Lock()
	st := s.ensureSessionStreamLocked(sessionID)
	turnID = firstNonEmptyString(strings.TrimSpace(rec.turnID), st.activeTurnID)
	if turnID != "" {
		itemID := firstNonEmptyString(strings.TrimSpace(rec.id), "subagent-in-"+turnID)
		key := streamItemMapKey(turnID, itemID)
		dup := st.liveItems[key] != nil
		turnPrefix := turnID + "\x00"
		trimmed := strings.TrimSpace(text)
		insertAt := len(st.liveOrder)
		foundNonUser := false
		for i, k := range st.liveOrder {
			if !strings.HasPrefix(k, turnPrefix) {
				continue
			}
			li := st.liveItems[k]
			if li != nil && li.item.Kind == "user" && li.item.Phase != "steer" && strings.TrimSpace(li.item.Text) == trimmed {
				dup = true
				break
			}
			if !foundNonUser && (li == nil || li.item.Kind != "user" || li.item.Phase == "steer") {
				insertAt = i
				foundNonUser = true
			}
		}
		if !dup {
			item = TurnItem{
				ID:          itemID,
				Kind:        "user",
				Text:        text,
				StartedAtMs: rec.sentAtMs,
				Status:      "completed",
			}
			st.liveItems[key] = &liveStreamItem{
				turnID: turnID,
				item:   cloneTurnItem(item),
			}
			st.liveOrder = slices.Insert(st.liveOrder, insertAt, key)
			emit = true
		}
	}
	s.streamMu.Unlock()

	if emit {
		itemCopy := cloneTurnItem(item)
		s.emitEvent(SessionEvent{
			Type:      "item_completed",
			SessionID: sessionID,
			ThreadID:  threadID,
			TurnID:    turnID,
			ItemID:    itemCopy.ID,
			Status:    "completed",
			Text:      itemCopy.Text,
			Item:      &itemCopy,
		})
	}
}

func (s *Service) backfillChildTurnInput(sessionID, childThreadID, turnID string) {
	ctx, cancel := context.WithTimeout(context.Background(), subagentMetaReadTimeout)
	defer cancel()

	th, _, _, ok := s.readSubagentThreadHeader(ctx, childThreadID)
	if !ok || th.Path == nil || strings.TrimSpace(*th.Path) == "" {
		return
	}
	rolloutPath := strings.TrimSpace(*th.Path)
	childSess, _, found := s.store.FindSession(sessionID)
	if !found || !childSess.IsSubagent() {
		return
	}
	childSM := subMetaVal(childSess)
	agentPath, _, _ := extractSubagentMetaFromThread(th)
	targetPath := firstNonEmptyString(agentPath, childSM.AgentPath)
	recs := readRolloutSubagentInputRecords(rolloutPath, targetPath)
	matched := matchingRolloutTurnInputs(recs, turnID)
	if len(matched) == 0 {
		select {
		case <-ctx.Done():
			return
		case <-time.After(120 * time.Millisecond):
		}
		recs = readRolloutSubagentInputRecords(rolloutPath, targetPath)
		matched = matchingRolloutTurnInputs(recs, turnID)
	}
	if len(recs) > 0 && strings.TrimSpace(childSM.Prompt) == "" {
		if updated, snap, changed, uErr := s.store.UpsertSubagentSession(UpsertSubagentSessionOptions{
			ParentSessionID: childSess.Lineage.ParentSessionID,
			ParentThreadID:  childSM.ParentThreadID,
			ParentTurnID:    childSM.ParentTurn,
			ThreadID:        childSess.ActiveNativeThreadID(),
			AgentPath:       targetPath,
			Prompt:          recs[0].text,
		}); uErr == nil {
			childSess = updated
			if changed {
				s.notifyIndexChanged(snap)
			}
			s.emitParentSubagentSnapshot(updated)
		}
	}
	for _, rec := range matched {
		if rec.turnID == "" {
			rec.turnID = turnID
		}
		s.emitChildTurnInputItemIfMissing(sessionID, childThreadID, rec)
	}
}

func (s *Service) hydrateSubagentInputItemsFromRollout(sess Session, rolloutPath, activeTurnID string, turns []HydrateTurn) ([]HydrateTurn, Session) {
	if !sess.IsSubagent() {
		return turns, sess
	}
	sm := subMetaVal(sess)
	recs := readRolloutSubagentInputRecords(rolloutPath, sm.AgentPath)
	if len(recs) > 0 && strings.TrimSpace(sm.Prompt) == "" {
		if updated, snap, changed, uErr := s.store.UpsertSubagentSession(UpsertSubagentSessionOptions{
			ParentSessionID: sess.Lineage.ParentSessionID,
			ParentThreadID:  sm.ParentThreadID,
			ParentTurnID:    sm.ParentTurn,
			ThreadID:        sess.ActiveNativeThreadID(),
			Prompt:          recs[0].text,
		}); uErr == nil {
			sess = updated
			sm = subMetaVal(sess)
			if changed {
				s.notifyIndexChanged(snap)
			}
		}
	}

	if len(recs) > 0 {
		for idx, rec := range recs {
			text := cleanSubagentPromptText(rec.text)
			if text == "" {
				continue
			}
			targetTurnID := strings.TrimSpace(rec.turnID)
			if targetTurnID == "" && len(turns) > 0 {
				targetTurnID = turns[0].TurnID
			}
			if targetTurnID == "" {
				targetTurnID = firstNonEmptyString(activeTurnID, "subagent-turn-"+sess.ID)
			}
			turnIdx := -1
			for i := range turns {
				if turns[i].TurnID == targetTurnID {
					turnIdx = i
					break
				}
			}
			if turnIdx < 0 {
				st := string(protocol.TurnStatusCompleted)
				if targetTurnID == activeTurnID {
					st = string(protocol.TurnStatusInProgress)
				}
				turns = append(turns, HydrateTurn{
					TurnID: targetTurnID,
					Status: st,
				})
				turnIdx = len(turns) - 1
			}
			if findMatchingTurnUserItem(turns[turnIdx].Items, rec.id, text) >= 0 {
				continue
			}
			itemID := firstNonEmptyString(rec.id, fmt.Sprintf("subagent-in-%s-%d", targetTurnID, idx))
			turns[turnIdx].Items = insertPrimaryUserItem(turns[turnIdx].Items, TurnItem{
				ID:          itemID,
				Kind:        "user",
				Text:        text,
				StartedAtMs: rec.sentAtMs,
				Status:      "completed",
			})
		}
		return turns, sess
	}

	if fallbackPrompt := cleanSubagentPromptText(sm.Prompt); fallbackPrompt != "" {
		if len(turns) == 0 {
			st := string(protocol.TurnStatusCompleted)
			if activeTurnID != "" {
				st = string(protocol.TurnStatusInProgress)
			}
			turns = append(turns, HydrateTurn{
				TurnID: firstNonEmptyString(activeTurnID, "subagent-turn-"+sess.ID),
				Status: st,
			})
		}
		if !turnHasPrimaryUserItem(turns[0].Items) {
			turns[0].Items = insertPrimaryUserItem(turns[0].Items, TurnItem{
				ID:          "subagent-prompt-" + sess.ID,
				Kind:        "user",
				Text:        fallbackPrompt,
				StartedAtMs: derefInt64Ptr(sm.StartedAt),
				Status:      "completed",
			})
		}
	}
	return turns, sess
}

func (s *Service) maybeTriggerSubagentMetaBackfill(childThreadID string) {
	tid := strings.TrimSpace(childThreadID)
	if tid == "" {
		return
	}
	s.subagentMu.Lock()
	s.ensureSubagentMapsLocked()
	if s.subagentBackfillInFlight[tid] {
		s.subagentMu.Unlock()
		return
	}
	if e := s.subagentEntries[tid]; e != nil && e.modelExplicit && e.promptBackfilled {
		s.subagentMu.Unlock()
		return
	}
	s.subagentBackfillInFlight[tid] = true
	s.subagentMu.Unlock()

	go func() {
		defer func() {
			s.subagentMu.Lock()
			if s.subagentBackfillInFlight != nil {
				delete(s.subagentBackfillInFlight, tid)
			}
			s.subagentMu.Unlock()
		}()
		s.backfillSubagentThreadMeta(tid)
	}()
}

func (s *Service) backfillSubagentThreadMeta(childThreadID string) {
	ctx, cancel := context.WithTimeout(context.Background(), subagentMetaReadTimeout)
	defer cancel()

	th, explicitModel, explicitEffort, ok := s.readSubagentThreadHeader(ctx, childThreadID)
	if !ok {
		return
	}

	childSess, _, found := s.store.FindSessionByThreadIDAny(childThreadID)
	if !found || !childSess.IsSubagent() {
		return
	}
	childSM := subMetaVal(childSess)
	agentPath, role, nickname := extractSubagentMetaFromThread(th)
	resolvedRole := firstNonEmptyString(role, nickname)
	targetPath := firstNonEmptyString(agentPath, childSM.AgentPath)
	title := ""
	if name := strings.TrimSpace(derefString(th.Name)); name != "" {
		title = name
	} else if agentPath != "" || resolvedRole != "" {
		title = FormatSubagentDisplayTitle(agentPath, resolvedRole, childSess.Title, childThreadID)
	}

	var recs []rolloutSubagentInputRecord
	if th.Path != nil && strings.TrimSpace(*th.Path) != "" {
		rolloutPath := strings.TrimSpace(*th.Path)
		recs = readRolloutSubagentInputRecords(rolloutPath, targetPath)
		if len(recs) == 0 && IsSubagentActiveStatus(childSM.Status) {
			select {
			case <-ctx.Done():
			case <-time.After(120 * time.Millisecond):
				recs = readRolloutSubagentInputRecords(rolloutPath, targetPath)
			}
		}
	}
	firstPrompt := ""
	if len(recs) > 0 {
		firstPrompt = recs[0].text
	}

	updated, snap, changed, uErr := s.store.UpsertSubagentSession(UpsertSubagentSessionOptions{
		ParentSessionID: childSess.Lineage.ParentSessionID,
		ParentThreadID:  childSM.ParentThreadID,
		ParentTurnID:    childSM.ParentTurn,
		ThreadID:        childThreadID,
		AgentPath:       agentPath,
		Role:            resolvedRole,
		Title:           title,
		Model:           explicitModel,
		ReasoningEffort: explicitEffort,
		Prompt:          firstPrompt,
	})
	if uErr != nil {
		return
	}
	if changed {
		s.notifyIndexChanged(snap)
	}
	for _, rec := range recs {
		s.emitChildTurnInputItemIfMissing(updated.ID, updated.ActiveNativeThreadID(), rec)
	}

	s.subagentMu.Lock()
	entry := s.subagentEntries[childThreadID]
	if entry != nil {
		if explicitModel != "" {
			entry.modelExplicit = true
		}
		entry.promptBackfilled = true
	}
	var parentSessID, parentTID, parentTurnID, progress string
	if entry != nil {
		parentSessID = entry.parentSessionID
		parentTID = entry.parentThreadID
		parentTurnID = entry.parentTurnID
		if len(entry.item.Subagents) > 0 {
			progress = entry.item.Subagents[0].Progress
		}
	}
	s.subagentMu.Unlock()

	if changed && parentSessID != "" {
		item := buildSubagentMetaAndItem(updated, entry, firstPrompt, progress)
		s.subagentMu.Lock()
		if entry != nil {
			entry.item = cloneTurnItem(item)
		}
		s.subagentMu.Unlock()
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
	s.subagentMu.Lock()
	s.ensureSubagentMapsLocked()
	entry := s.subagentEntries[childTID]
	if entry == nil {
		entry = &liveSubagentEntry{
			childThreadID:   childTID,
			childSessionID:  childSess.ID,
			parentSessionID: childSess.Lineage.ParentSessionID,
			parentThreadID:  childSM.ParentThreadID,
			parentTurnID:    childSM.ParentTurn,
			emittedTurns:    make(map[string]bool),
		}
		s.subagentEntries[childTID] = entry
	}
	if IsSubagentSettledStatus(childSM.Status) || IsSubagentSettledStatus(entry.item.Status) {
		s.subagentMu.Unlock()
		return
	}
	if entry.lastProgress == line {
		s.subagentMu.Unlock()
		return
	}
	entry.lastProgress = line
	parentSessID := firstNonEmptyString(entry.parentSessionID, childSess.Lineage.ParentSessionID)
	parentTID := firstNonEmptyString(entry.parentThreadID, childSM.ParentThreadID)
	parentTurnID := firstNonEmptyString(entry.parentTurnID, childSM.ParentTurn)
	item := buildSubagentMetaAndItem(childSess, entry, "", line)
	entry.item = cloneTurnItem(item)
	s.subagentMu.Unlock()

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

	if subStatus == SubagentStatusCompleted {
		s.maybeWakeIdleParentForSubagent(sess, rawResult)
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
	s.subagentMu.Lock()
	s.ensureSubagentMapsLocked()
	entry := s.subagentEntries[childTID]
	if entry == nil {
		entry = &liveSubagentEntry{
			childThreadID:   childTID,
			childSessionID:  childSess.ID,
			parentSessionID: childSess.Lineage.ParentSessionID,
			parentThreadID:  childSM.ParentThreadID,
			parentTurnID:    childSM.ParentTurn,
			emittedTurns:    make(map[string]bool),
		}
		s.subagentEntries[childTID] = entry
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
	s.subagentMu.Unlock()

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
		Status:          SubagentStatusInterrupted,
		CompletedAtMs:   nowMs,
	})
	if changed {
		child = updated
		childTID = child.ActiveNativeThreadID()
		s.notifyIndexChanged(snap)
	}
	s.emitParentSubagentSnapshot(child)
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

func (s *Service) maybeWakeIdleParentForSubagent(childSess Session, rawResult string) {
	childTID := childSess.ActiveNativeThreadID()
	if s.disableSubagentParentWake || !childSess.IsSubagent() || childTID == "" {
		return
	}
	childSM := subMetaVal(childSess)
	rootParent, ok := s.resolveRootParentSession(childSess)
	if !ok || rootParent.ArchivedAt != nil {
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
	s.subagentMu.Lock()
	s.ensureSubagentMapsLocked()
	cutoff := nowMs - wokenSubagentTTLMs
	for k, ts := range s.wokenSubagents {
		if ts < cutoff {
			delete(s.wokenSubagents, k)
		}
	}
	if _, already := s.wokenSubagents[wakeKey]; already {
		s.subagentMu.Unlock()
		return
	}
	s.wokenSubagents[wakeKey] = nowMs
	s.subagentMu.Unlock()

	title := FormatSubagentDisplayTitle(childSM.AgentPath, childSM.Role, childSess.Title, childTID)
	preview := CleanSubagentResultPreview(firstNonEmptyString(rawResult, childSM.Result), 1200)
	if preview == "" {
		preview = "Completed."
	}
	wakePrompt := fmt.Sprintf("Subagent %s completed while idle:\n\n%s\n\nReview this output and continue if further work is needed.", title, preview)

	go func(parentID, prompt string) {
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
		_, _ = s.EnqueueTurn(wakeCtx, StartTurnOptions{
			SessionID: parentID,
			Prompt:    prompt,
		})
	}(rootParent.ID, wakePrompt)
}

func (s *Service) clearSubagentRuntimeForSession(sessionID string) {
	if strings.TrimSpace(sessionID) == "" {
		return
	}
	s.subagentMu.Lock()
	defer s.subagentMu.Unlock()
	for tid, entry := range s.subagentEntries {
		if entry == nil || entry.childSessionID == sessionID || entry.parentSessionID == sessionID {
			delete(s.subagentEntries, tid)
		}
	}
}

// foldHydratedSubagentItems normalizes raw collabAgentToolCall and subAgentActivity
// wire items into deduplicated canonical Kind:"subagent" items while suppressing
// /root callbacks, interacted chatter, and duplicate spawn/wait noise.
func (s *Service) foldHydratedSubagentItems(parentSess Session, rawTurns []protocol.Turn, turns []HydrateTurn) {
	s.foldHydratedSubagentItemsWithRollout(parentSess, "", rawTurns, turns)
}

func (s *Service) foldHydratedSubagentItemsWithRollout(parentSess Session, rolloutPath string, rawTurns []protocol.Turn, turns []HydrateTurn) {
	if parentSess.IsSubagent() || len(turns) == 0 {
		return
	}
	parentTID := parentSess.ActiveNativeThreadID()
	var (
		spawnPromptsLoaded bool
		byCallID           map[string]string
		byAgentPath        map[string]string
		latestSnap         IndexSnapshot
		indexChanged       bool
	)
	loadSpawnPrompts := func() {
		if spawnPromptsLoaded || strings.TrimSpace(rolloutPath) == "" {
			return
		}
		spawnPromptsLoaded = true
		byCallID, byAgentPath = readRolloutParentSpawnPrompts(rolloutPath)
	}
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

		type foldedEntry struct {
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
		byChild := make(map[string]*foldedEntry)
		var slotOrder []string
		drop := make(map[int]bool)

		mergeChild := func(slot int, childTID string, apply func(f *foldedEntry)) bool {
			tid := strings.TrimSpace(childTID)
			if tid == "" || tid == parentTID {
				return false
			}
			f, exists := byChild[tid]
			if !exists {
				f = &foldedEntry{slot: slot, thread: tid}
				byChild[tid] = f
				slotOrder = append(slotOrder, tid)
			}
			apply(f)
			return !exists
		}

		for idx, it := range turn.Items {
			raw := rawByID[it.ID]
			switch r := raw.(type) {
			case *protocol.SubAgentActivityThreadItem:
				drop[idx] = true
				if r == nil || r.Kind == protocol.SubAgentActivityKindInteracted || isRootAgentPath(r.AgentPath) {
					continue
				}
				childTID := strings.TrimSpace(r.AgentThreadID)
				if childTID == "" || childTID == parentTID {
					continue
				}
				create := r.Kind == protocol.SubAgentActivityKindStarted
				if !create && byChild[childTID] == nil {
					if _, _, found := s.store.FindSessionByThreadIDAny(childTID); !found {
						continue
					}
				}
				loadSpawnPrompts()
				actPrompt := firstNonEmptyString(byCallID[strings.TrimSpace(r.ID)], byAgentPath[strings.TrimSpace(r.AgentPath)])
				mergeChild(idx, childTID, func(f *foldedEntry) {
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
				drop[idx] = true
				if r == nil {
					continue
				}
				senderTID := firstNonEmptyString(strings.TrimSpace(r.SenderThreadId), parentTID)
				childIDs := collectCollabChildIDs(r, senderTID, parentTID)
				if len(childIDs) == 0 {
					continue
				}
				isSpawn := r.Tool == protocol.CollabAgentToolSpawnAgent
				for _, childTID := range childIDs {
					if !isSpawn && byChild[childTID] == nil {
						if _, _, found := s.store.FindSessionByThreadIDAny(childTID); !found {
							continue
						}
					}
					state, hasState := r.AgentsStates[childTID]
					mergeChild(idx, childTID, func(f *foldedEntry) {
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
					drop[idx] = true
					mergeChild(idx, childTID, func(f *foldedEntry) {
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

		if len(byChild) == 0 && len(drop) == 0 {
			continue
		}

		insertAtSlot := make(map[int][]TurnItem)
		for _, childTID := range slotOrder {
			f := byChild[childTID]
			s.registerChildThread(parentTID, childTID)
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
					ParentThreadID:  parentTID,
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
						latestSnap = snap
						indexChanged = true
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
			if drop[idx] {
				continue
			}
			rebuilt = append(rebuilt, it)
		}
		turn.Items = rebuilt
	}
	if indexChanged {
		s.notifyIndexChanged(latestSnap)
	}
}
