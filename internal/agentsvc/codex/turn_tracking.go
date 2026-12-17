//go:build !ios && !android

package codex

import (
	"fmt"
	"kong/internal/agentproto"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
)

type codexRollbackAnchor struct {
	numTurns     uint32
	beforeTurnID string
	expiresAt    time.Time
}

type codexTurnTrackState struct {
	promptPending        bool
	pendingSteers        map[string]bool
	activeAssistants     map[string]bool
	retriedAssistants    map[string]bool
	supersededAssistants map[string]bool
	openLiveItems        map[string]agentproto.TurnItem
	retryItems           []agentproto.TurnItem
	retrySeq             int
	checklistPlanID      string
}

type codexTurnSettleResult struct {
	promptDropped   bool
	discardSteerIDs []string
	discardItemIDs  []string
	unfinishedItems []agentproto.TurnItem
	openCommands    []agentproto.TurnItem
	retryItems      []agentproto.TurnItem
	checklistPlanID string
}

// codexTurnTracker holds per-turn prompt/steer confirmation, retried reply
// superseding, open live items, known native turns, and retry rollback anchors.
// Its zero value is ready for concurrent use.
type codexTurnTracker struct {
	mu                 sync.Mutex
	turns              map[string]*codexTurnTrackState
	knownTurns         map[string][]string
	rollbackAnchors    map[string]codexRollbackAnchor
	unknownCommands    map[string]map[string]agentproto.TurnItem
	leftRunning        map[string]bool // commands that outlived a completed turn
	deniedRationales   map[string]string
	pinnedStdioMcp     map[string][]string
	startingMcpServers map[string]map[string]bool
	shownMcpFailures   map[string]map[string]string
}

func codexTurnTrackKey(threadID, turnID string) string {
	return strings.TrimSpace(threadID) + "\x00" + strings.TrimSpace(turnID)
}

func (t *codexTurnTracker) ensureTurnLocked(threadID, turnID string) *codexTurnTrackState {
	if t.turns == nil {
		t.turns = make(map[string]*codexTurnTrackState)
	}
	key := codexTurnTrackKey(threadID, turnID)
	st := t.turns[key]
	if st == nil {
		st = &codexTurnTrackState{}
		t.turns[key] = st
	}
	return st
}

func (t *codexTurnTracker) recordKnownTurnLocked(threadID, turnID string) {
	tid := strings.TrimSpace(threadID)
	turn := strings.TrimSpace(turnID)
	if tid == "" || turn == "" {
		return
	}
	if t.knownTurns == nil {
		t.knownTurns = make(map[string][]string)
	}
	if !slices.Contains(t.knownTurns[tid], turn) {
		t.knownTurns[tid] = append(t.knownTurns[tid], turn)
	}
}

func (t *codexTurnTracker) recordKnownTurns(threadID string, ids []string, replace bool) {
	tid := strings.TrimSpace(threadID)
	if tid == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.knownTurns == nil {
		t.knownTurns = make(map[string][]string)
	}
	if replace {
		clean := make([]string, 0, len(ids))
		for _, id := range ids {
			if c := strings.TrimSpace(id); c != "" && !slices.Contains(clean, c) {
				clean = append(clean, c)
			}
		}
		t.knownTurns[tid] = clean
		return
	}
	for _, id := range ids {
		t.recordKnownTurnLocked(tid, id)
	}
}

func (t *codexTurnTracker) knownTurnsForThread(threadID string) []string {
	tid := strings.TrimSpace(threadID)
	if tid == "" {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return slices.Clone(t.knownTurns[tid])
}

func (t *codexTurnTracker) saveRollbackAnchor(threadID string, numTurns uint32, beforeTurnID string) {
	tid := strings.TrimSpace(threadID)
	bt := strings.TrimSpace(beforeTurnID)
	if tid == "" || bt == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.rollbackAnchors == nil {
		t.rollbackAnchors = make(map[string]codexRollbackAnchor)
	}
	t.rollbackAnchors[tid] = codexRollbackAnchor{
		numTurns:     numTurns,
		beforeTurnID: bt,
		expiresAt:    time.Now().Add(5 * time.Minute),
	}
}

func (t *codexTurnTracker) lookupRollbackAnchor(threadID string, numTurns uint32) string {
	tid := strings.TrimSpace(threadID)
	if tid == "" {
		return ""
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	anchor, ok := t.rollbackAnchors[tid]
	if !ok || anchor.numTurns != numTurns || time.Now().After(anchor.expiresAt) {
		return ""
	}
	return anchor.beforeTurnID
}

func (t *codexTurnTracker) clearRollbackAnchor(threadID string) {
	tid := strings.TrimSpace(threadID)
	if tid == "" {
		return
	}
	t.mu.Lock()
	delete(t.rollbackAnchors, tid)
	t.mu.Unlock()
}

func (t *codexTurnTracker) clearRollbackState(threadID, beforeTurnID string) {
	tid := strings.TrimSpace(threadID)
	if tid == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.rollbackAnchors, tid)
	if bt := strings.TrimSpace(beforeTurnID); bt != "" {
		if list := t.knownTurns[tid]; len(list) > 0 {
			if idx := slices.Index(list, bt); idx >= 0 {
				t.knownTurns[tid] = slices.Clone(list[:idx])
			}
		}
	}
}

func (t *codexTurnTracker) markPromptPending(threadID, turnID string) {
	if strings.TrimSpace(threadID) == "" || strings.TrimSpace(turnID) == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	st := t.ensureTurnLocked(threadID, turnID)
	st.promptPending = true
	t.recordKnownTurnLocked(threadID, turnID)
	delete(t.rollbackAnchors, strings.TrimSpace(threadID))
}

func (t *codexTurnTracker) confirmPrompt(threadID, turnID string) {
	if strings.TrimSpace(threadID) == "" || strings.TrimSpace(turnID) == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if st := t.turns[codexTurnTrackKey(threadID, turnID)]; st != nil {
		st.promptPending = false
	}
}

func (t *codexTurnTracker) registerPendingSteer(threadID, turnID, clientID string) {
	cid := strings.TrimSpace(clientID)
	if strings.TrimSpace(threadID) == "" || strings.TrimSpace(turnID) == "" || cid == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	st := t.ensureTurnLocked(threadID, turnID)
	if st.pendingSteers == nil {
		st.pendingSteers = make(map[string]bool)
	}
	st.pendingSteers[cid] = true
}

func (t *codexTurnTracker) removePendingSteer(threadID, turnID, clientID string) {
	cid := strings.TrimSpace(clientID)
	if strings.TrimSpace(threadID) == "" || strings.TrimSpace(turnID) == "" || cid == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if st := t.turns[codexTurnTrackKey(threadID, turnID)]; st != nil {
		delete(st.pendingSteers, cid)
	}
}

func (t *codexTurnTracker) updateSteerTurn(threadID, oldTurnID, newTurnID, clientID string) {
	cid := strings.TrimSpace(clientID)
	if strings.TrimSpace(threadID) == "" || cid == "" || newTurnID == "" || oldTurnID == newTurnID {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if old := t.turns[codexTurnTrackKey(threadID, oldTurnID)]; old != nil {
		delete(old.pendingSteers, cid)
	}
	next := t.ensureTurnLocked(threadID, newTurnID)
	if next.pendingSteers == nil {
		next.pendingSteers = make(map[string]bool)
	}
	next.pendingSteers[cid] = true
}

func (t *codexTurnTracker) confirmPendingSteer(threadID, turnID, clientID string) {
	cid := strings.TrimSpace(clientID)
	if strings.TrimSpace(threadID) == "" || strings.TrimSpace(turnID) == "" || cid == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if st := t.turns[codexTurnTrackKey(threadID, turnID)]; st != nil {
		delete(st.pendingSteers, cid)
	}
}

func (t *codexTurnTracker) onLiveItemStarted(threadID, turnID string, ti agentproto.TurnItem) {
	if strings.TrimSpace(threadID) == "" || strings.TrimSpace(turnID) == "" || ti.ID == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	st := t.ensureTurnLocked(threadID, turnID)
	switch ti.Kind {
	case "assistant", "thought", "plan", "command", "file_change", "mcp_tool", "web_search", "collab", "subagent", "image_gen", "sleep":
		if st.openLiveItems == nil {
			st.openLiveItems = make(map[string]agentproto.TurnItem)
		}
		st.openLiveItems[ti.ID] = ti
	}
	if ti.Kind == "assistant" && ti.Phase != "commentary" {
		if st.activeAssistants == nil {
			st.activeAssistants = make(map[string]bool)
		}
		st.activeAssistants[ti.ID] = true
	}
}

func (t *codexTurnTracker) onLiveItemCompleted(threadID, turnID string, ti agentproto.TurnItem) {
	if strings.TrimSpace(threadID) == "" || strings.TrimSpace(turnID) == "" || ti.ID == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	st := t.ensureTurnLocked(threadID, turnID)
	delete(st.openLiveItems, ti.ID)
	delete(st.activeAssistants, ti.ID)
	if ti.Kind == "assistant" && ti.Phase != "commentary" && !st.retriedAssistants[ti.ID] && len(st.retriedAssistants) > 0 {
		if st.supersededAssistants == nil {
			st.supersededAssistants = make(map[string]bool)
		}
		for oldID := range st.retriedAssistants {
			st.supersededAssistants[oldID] = true
		}
	}
}

func (t *codexTurnTracker) onPlanUpdated(threadID, turnID, planID string) {
	if strings.TrimSpace(threadID) == "" || strings.TrimSpace(turnID) == "" || planID == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	st := t.ensureTurnLocked(threadID, turnID)
	st.checklistPlanID = planID
}

func (t *codexTurnTracker) recordRetryError(threadID, turnID, message string) (agentproto.TurnItem, bool) {
	tid := strings.TrimSpace(threadID)
	turn := strings.TrimSpace(turnID)
	if tid == "" || turn == "" {
		return agentproto.TurnItem{}, false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	st := t.ensureTurnLocked(tid, turn)
	if len(st.activeAssistants) > 0 {
		if st.retriedAssistants == nil {
			st.retriedAssistants = make(map[string]bool)
		}
		for id := range st.activeAssistants {
			st.retriedAssistants[id] = true
			delete(st.activeAssistants, id)
		}
	}
	msg := strings.TrimSpace(message)
	if msg == "" {
		return agentproto.TurnItem{}, false
	}
	st.retrySeq++
	item := agentproto.TurnItem{
		ID:            fmt.Sprintf("%s-retry-%d", turn, st.retrySeq),
		Kind:          agentproto.TurnItemKindNotification,
		Source:        agentproto.TurnItemSourceProviderRetry,
		Text:          msg,
		Status:        "failed",
		CompletedAtMs: time.Now().UnixMilli(),
	}
	st.retryItems = append(st.retryItems, item)
	return item, true
}

func (t *codexTurnTracker) settleTurn(threadID, turnID, turnStatus string, wireItems []protocol.ThreadItemWrapper) codexTurnSettleResult {
	tid := strings.TrimSpace(threadID)
	turn := strings.TrimSpace(turnID)
	t.mu.Lock()
	defer t.mu.Unlock()
	t.recordKnownTurnLocked(tid, turn)
	key := codexTurnTrackKey(tid, turn)
	st := t.turns[key]
	delete(t.turns, key)
	if st == nil {
		return codexTurnSettleResult{}
	}

	wireItemIDs := make(map[string]bool, len(wireItems))
	hasWirePrimaryUser := false
	confirmedWireSteers := make(map[string]bool)
	for _, w := range wireItems {
		raw := w.Value
		if raw == nil {
			continue
		}
		if id := strings.TrimSpace(threadItemID(raw)); id != "" {
			wireItemIDs[id] = true
		}
		if u, ok := raw.(*protocol.UserMessageThreadItem); ok && u != nil {
			cid := strings.TrimSpace(derefStr(u.ClientID))
			if cid != "" && st.pendingSteers[cid] {
				confirmedWireSteers[cid] = true
			} else if cid == "" || !strings.HasPrefix(cid, "internal-steer") {
				hasWirePrimaryUser = true
			}
		}
	}

	var out codexTurnSettleResult
	out.checklistPlanID = st.checklistPlanID
	out.retryItems = append([]agentproto.TurnItem(nil), st.retryItems...)

	isAbort := turnStatus == "interrupted" || turnStatus == "failed" || turnStatus == "error"
	if isAbort && st.promptPending && !hasWirePrimaryUser {
		out.promptDropped = true
	}
	if isAbort {
		for cid := range st.pendingSteers {
			if !confirmedWireSteers[cid] {
				out.discardSteerIDs = append(out.discardSteerIDs, cid)
			}
		}
		slices.Sort(out.discardSteerIDs)
	}

	discardMap := make(map[string]bool)
	for id := range st.supersededAssistants {
		discardMap[id] = true
	}
	for id := range st.retriedAssistants {
		if len(wireItems) > 0 && !wireItemIDs[id] {
			discardMap[id] = true
		}
	}
	for id := range discardMap {
		out.discardItemIDs = append(out.discardItemIDs, id)
	}
	slices.Sort(out.discardItemIDs)

	for id, item := range st.openLiveItems {
		if discardMap[id] || wireItemIDs[id] {
			continue
		}
		if item.Kind == "command" {
			out.openCommands = append(out.openCommands, item)
			continue
		}
		if isAbort {
			out.unfinishedItems = append(out.unfinishedItems, item)
		}
	}
	return out
}

func (t *codexTurnTracker) trackUnknownCommand(threadID string, item agentproto.TurnItem) {
	tid := strings.TrimSpace(threadID)
	if tid == "" || item.ID == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.unknownCommands == nil {
		t.unknownCommands = make(map[string]map[string]agentproto.TurnItem)
	}
	byID := t.unknownCommands[tid]
	if byID == nil {
		byID = make(map[string]agentproto.TurnItem)
		t.unknownCommands[tid] = byID
	}
	byID[item.ID] = item
}

func (t *codexTurnTracker) takeUnknownCommand(threadID, itemID string) (agentproto.TurnItem, bool) {
	tid := strings.TrimSpace(threadID)
	id := strings.TrimSpace(itemID)
	if tid == "" || id == "" {
		return agentproto.TurnItem{}, false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	byID := t.unknownCommands[tid]
	if byID == nil {
		return agentproto.TurnItem{}, false
	}
	item, ok := byID[id]
	if ok {
		delete(byID, id)
		if len(byID) == 0 {
			delete(t.unknownCommands, tid)
		}
	}
	return item, ok
}

// leaveRunning notes a command that goes on after its turn completed.
func (t *codexTurnTracker) leaveRunning(threadID, itemID string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.leftRunning == nil {
		t.leftRunning = make(map[string]bool)
	}
	t.leftRunning[codexTurnTrackKey(threadID, itemID)] = true
}

// takeLeftRunning reports, once, that a command had outlived its turn.
func (t *codexTurnTracker) takeLeftRunning(threadID, itemID string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	key := codexTurnTrackKey(threadID, itemID)
	left := t.leftRunning[key]
	delete(t.leftRunning, key)
	return left
}

func (t *codexTurnTracker) recordDeniedRationale(threadID, itemID, rationale string) {
	tid := strings.TrimSpace(threadID)
	id := strings.TrimSpace(itemID)
	rat := strings.TrimSpace(rationale)
	if tid == "" || id == "" || rat == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.deniedRationales == nil {
		t.deniedRationales = make(map[string]string)
	}
	if len(t.deniedRationales) >= 256 {
		clear(t.deniedRationales)
	}
	t.deniedRationales[tid+"\x00"+id] = rat
}

func (t *codexTurnTracker) deniedRationaleFor(threadID, itemID string) string {
	tid := strings.TrimSpace(threadID)
	id := strings.TrimSpace(itemID)
	if tid == "" || id == "" {
		return ""
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.deniedRationales[tid+"\x00"+id]
}

func (t *codexTurnTracker) setPinnedStdioMcp(threadID string, names []string) {
	tid := strings.TrimSpace(threadID)
	if tid == "" {
		return
	}
	cp := slices.Clone(names)
	slices.Sort(cp)
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.pinnedStdioMcp == nil {
		t.pinnedStdioMcp = make(map[string][]string)
	}
	t.pinnedStdioMcp[tid] = cp
}

func (t *codexTurnTracker) stdioMcpServerRemoved(threadID string, current []string) bool {
	tid := strings.TrimSpace(threadID)
	if tid == "" {
		return false
	}
	t.mu.Lock()
	pinned, has := t.pinnedStdioMcp[tid]
	t.mu.Unlock()
	if !has || len(pinned) == 0 {
		return false
	}
	curSet := make(map[string]bool, len(current))
	for _, n := range current {
		curSet[n] = true
	}
	for _, old := range pinned {
		if !curSet[old] {
			return true
		}
	}
	return false
}

func (t *codexTurnTracker) markMcpFailureShown(threadID, server, msg string) bool {
	tid := strings.TrimSpace(threadID)
	srv := strings.TrimSpace(server)
	if tid == "" {
		tid = "_global"
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.shownMcpFailures == nil {
		t.shownMcpFailures = make(map[string]map[string]string)
	}
	bySrv := t.shownMcpFailures[tid]
	if bySrv == nil {
		bySrv = make(map[string]string)
		t.shownMcpFailures[tid] = bySrv
	}
	if bySrv[srv] == msg {
		return false
	}
	bySrv[srv] = msg
	return true
}

func (t *codexTurnTracker) clearMcpFailureShown(threadID, server string) {
	tid := strings.TrimSpace(threadID)
	srv := strings.TrimSpace(server)
	if tid == "" {
		tid = "_global"
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if bySrv := t.shownMcpFailures[tid]; bySrv != nil {
		delete(bySrv, srv)
		if len(bySrv) == 0 {
			delete(t.shownMcpFailures, tid)
		}
	}
}

func (t *codexTurnTracker) updateStartingMcpServer(threadID, server string, starting bool) ([]string, bool) {
	tid := strings.TrimSpace(threadID)
	srv := strings.TrimSpace(server)
	if tid == "" || srv == "" {
		return nil, false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.startingMcpServers == nil {
		t.startingMcpServers = make(map[string]map[string]bool)
	}
	cur := t.startingMcpServers[tid]
	wasStarting := cur != nil && cur[srv]
	if starting {
		if cur == nil {
			cur = make(map[string]bool)
			t.startingMcpServers[tid] = cur
		}
		cur[srv] = true
	} else if cur != nil {
		delete(cur, srv)
		if len(cur) == 0 {
			delete(t.startingMcpServers, tid)
			cur = nil
		}
	}
	changed := starting != wasStarting
	if len(cur) == 0 {
		return nil, changed
	}
	names := make([]string, 0, len(cur))
	for name := range cur {
		names = append(names, name)
	}
	slices.Sort(names)
	return names, changed
}

type codexDrainedTurnItems struct {
	turnID string
	items  []agentproto.TurnItem
}

func sortTurnItemsDeterministic(items []agentproto.TurnItem) {
	slices.SortFunc(items, func(a, b agentproto.TurnItem) int {
		if a.StartedAtMs != b.StartedAtMs {
			if a.StartedAtMs < b.StartedAtMs {
				return -1
			}
			return 1
		}
		return strings.Compare(a.ID, b.ID)
	})
}

func (t *codexTurnTracker) drainOnDaemonExit() (map[string][]codexDrainedTurnItems, map[string][]agentproto.TurnItem) {
	t.mu.Lock()
	defer t.mu.Unlock()
	openByThread := make(map[string][]codexDrainedTurnItems)
	for key, st := range t.turns {
		if st == nil || len(st.openLiveItems) == 0 {
			continue
		}
		tid, turnID, _ := strings.Cut(key, "\x00")
		items := make([]agentproto.TurnItem, 0, len(st.openLiveItems))
		for _, it := range st.openLiveItems {
			items = append(items, it)
		}
		sortTurnItemsDeterministic(items)
		openByThread[tid] = append(openByThread[tid], codexDrainedTurnItems{
			turnID: turnID,
			items:  items,
		})
	}
	unknownCmdsByThread := make(map[string][]agentproto.TurnItem)
	for tid, byID := range t.unknownCommands {
		if len(byID) == 0 {
			continue
		}
		cmds := make([]agentproto.TurnItem, 0, len(byID))
		for _, cmd := range byID {
			cmds = append(cmds, cmd)
		}
		sortTurnItemsDeterministic(cmds)
		unknownCmdsByThread[tid] = cmds
	}
	t.turns = nil
	t.unknownCommands = nil
	t.leftRunning = nil
	t.startingMcpServers = nil
	return openByThread, unknownCmdsByThread
}
