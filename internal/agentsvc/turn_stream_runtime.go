//go:build !ios && !android

package agentsvc

import (
	"kong/internal/agentproto"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	maxReplayEvents        = 2048
	maxReplayBytes         = 2 * 1024 * 1024
	maxTurnDiffBytes       = 256 * 1024
	maxAnsweredInputBySess = 64
)

type liveStreamItem struct {
	turnID string
	item   agentproto.TurnItem
}

type sessionStreamState struct {
	lastSeq           uint64
	evictedSeq        uint64
	ring              []agentproto.SessionEvent
	ringBytes         int
	activeTurnID      string
	activeTurnStartMs int64
	liveItems         map[string]*liveStreamItem
	liveOrder         []string
	turnPlans         map[string]agentproto.TurnItem
	reasoningPartIdx  map[string]int64
}

func streamItemMapKey(turnID, itemID string) string {
	return turnID + "\x00" + itemID
}

func cloneTurnItem(it agentproto.TurnItem) agentproto.TurnItem {
	cp := it
	if len(it.Actions) > 0 {
		cp.Actions = append([]agentproto.CommandActionMeta(nil), it.Actions...)
	}
	if len(it.Changes) > 0 {
		cp.Changes = append([]agentproto.FileChangeMeta(nil), it.Changes...)
	}
	if len(it.Attachments) > 0 {
		cp.Attachments = append([]string(nil), it.Attachments...)
	}
	if len(it.Media) > 0 {
		cp.Media = append([]agentproto.MediaInput(nil), it.Media...)
	}
	if len(it.Skills) > 0 {
		cp.Skills = append([]agentproto.SkillInput(nil), it.Skills...)
	}
	if len(it.Mentions) > 0 {
		cp.Mentions = append([]agentproto.MentionInput(nil), it.Mentions...)
	}
	if it.Citations != nil {
		cit := *it.Citations
		if len(cit.Entries) > 0 {
			cit.Entries = append([]agentproto.MemoryCitationEntryMeta(nil), cit.Entries...)
		}
		if len(cit.ThreadIDs) > 0 {
			cit.ThreadIDs = append([]string(nil), cit.ThreadIDs...)
		}
		cp.Citations = &cit
	}
	if len(it.Subagents) > 0 {
		cp.Subagents = make([]agentproto.SubagentStateMeta, len(it.Subagents))
		for i, sub := range it.Subagents {
			sub.Workflow = sub.Workflow.Clone()
			cp.Subagents[i] = sub
		}
	}
	if it.ExitCode != nil {
		v := *it.ExitCode
		cp.ExitCode = &v
	}
	if it.SchedulerEvent != nil {
		cp.SchedulerEvent = agentproto.CloneSchedulerEventMeta(it.SchedulerEvent)
	}
	cp.ArtifactCard = it.ArtifactCard.Clone()
	cp.ExtensionEvent = it.ExtensionEvent.Clone()
	if it.AnsweredInput != nil {
		recCopy := cloneAnsweredInputRecord(*it.AnsweredInput)
		cp.AnsweredInput = &recCopy
	}
	return cp
}

func cloneSessionEventForReplay(ev agentproto.SessionEvent) agentproto.SessionEvent {
	cp := ev
	if ev.Item != nil {
		itemCopy := cloneTurnItem(*ev.Item)
		cp.Item = &itemCopy
	}
	if ev.SchedulerEvent != nil {
		cp.SchedulerEvent = agentproto.CloneSchedulerEventMeta(ev.SchedulerEvent)
	}
	if ev.Request != nil {
		reqCopy := clonePendingRequest(*ev.Request)
		cp.Request = &reqCopy
	}
	if ev.TokenUsage != nil {
		cp.TokenUsage = cloneTokenUsage(ev.TokenUsage)
	}
	if ev.Goal != nil {
		cp.Goal = agentproto.CloneGoal(ev.Goal)
	}
	if len(ev.TurnItems) > 0 {
		cp.TurnItems = make([]agentproto.TurnItem, len(ev.TurnItems))
		for i, ti := range ev.TurnItems {
			cp.TurnItems[i] = cloneTurnItem(ti)
		}
	}
	if len(ev.RawEvent) > 0 {
		cp.RawEvent = append([]byte(nil), ev.RawEvent...)
	}
	return cp
}

func approxSessionEventBytes(ev agentproto.SessionEvent) int {
	sz := 160 + len(ev.Type) + len(ev.SessionID) + len(ev.ThreadID) + len(ev.TurnID) +
		len(ev.ItemID) + len(ev.Delta) + len(ev.Text) + len(ev.WarningKey) + len(ev.ThoughtSummary) +
		len(ev.ThoughtText) + len(ev.Error) + len(ev.RawEvent)
	if ev.Item != nil {
		sz += 128 + len(ev.Item.Text) + len(ev.Item.ThoughtSummary) + len(ev.Item.ThoughtText) +
			len(ev.Item.Command) + len(ev.Item.Output) + len(ev.Item.Query)
		for _, ch := range ev.Item.Changes {
			sz += 48 + len(ch.Path) + len(ch.Diff)
		}
	}
	for i := range ev.TurnItems {
		ti := &ev.TurnItems[i]
		sz += 128 + len(ti.Text) + len(ti.ThoughtSummary) + len(ti.ThoughtText) +
			len(ti.Command) + len(ti.Output) + len(ti.Query)
		for _, ch := range ti.Changes {
			sz += 48 + len(ch.Path) + len(ch.Diff)
		}
	}
	return sz
}

func truncateHeadTailUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	const marker = "\n… [truncated] …\n"
	if maxBytes <= len(marker)+32 {
		return truncateUTF8Bytes(s, maxBytes)
	}
	avail := maxBytes - len(marker)
	headBudget := (avail * 35) / 100
	if headBudget < 16 {
		headBudget = 16
	}
	tailBudget := avail - headBudget

	headCut := headBudget
	for headCut > 0 && !utf8.RuneStart(s[headCut]) {
		headCut--
	}
	if nl := strings.LastIndexByte(s[:headCut], '\n'); nl > headCut/2 {
		headCut = nl
	}

	tailStart := len(s) - tailBudget
	if tailStart < headCut {
		tailStart = headCut
	}
	for tailStart < len(s) && !utf8.RuneStart(s[tailStart]) {
		tailStart++
	}
	if nl := strings.IndexByte(s[tailStart:], '\n'); nl >= 0 && nl < tailBudget/2 {
		tailStart += nl + 1
	}

	return strings.TrimRight(s[:headCut], " \t\r\n") + marker + strings.TrimLeft(s[tailStart:], "\r\n")
}

func (s *Service) ensureSessionStreamLocked(sessionID string) *sessionStreamState {
	if s.streams.streamBySession == nil {
		s.streams.streamBySession = make(map[string]*sessionStreamState)
	}
	st := s.streams.streamBySession[sessionID]
	if st == nil {
		st = &sessionStreamState{
			liveItems:        make(map[string]*liveStreamItem),
			turnPlans:        make(map[string]agentproto.TurnItem),
			reasoningPartIdx: make(map[string]int64),
		}
		s.streams.streamBySession[sessionID] = st
	}
	return st
}

func (st *sessionStreamState) upsertLiveItemLocked(turnID, itemID string) *liveStreamItem {
	if itemID == "" {
		return nil
	}
	key := streamItemMapKey(turnID, itemID)
	li := st.liveItems[key]
	if li == nil {
		li = &liveStreamItem{
			turnID: turnID,
			item: agentproto.TurnItem{
				ID:          itemID,
				Status:      "running",
				StartedAtMs: time.Now().UnixMilli(),
			},
		}
		st.liveItems[key] = li
		st.liveOrder = append(st.liveOrder, key)
	}
	return li
}

func (st *sessionStreamState) noteLiveEventLocked(ev agentproto.SessionEvent) {
	turnID := ev.TurnID
	if turnID == "" {
		turnID = st.activeTurnID
	}
	switch ev.Type {
	case "turn_started":
		if ev.TurnID != "" {
			if st.activeTurnID != ev.TurnID || st.activeTurnStartMs <= 0 {
				st.activeTurnStartMs = time.Now().UnixMilli()
			}
			st.activeTurnID = ev.TurnID
		}
	case "item_started", "subagent_updated":
		st.noteLiveItemStartedLocked(ev, turnID)
	case "agent_delta":
		if li := st.upsertLiveItemLocked(turnID, ev.ItemID); li != nil {
			if ev.Phase != "" {
				li.item.Phase = ev.Phase
			}
			if ev.Status != "" {
				li.item.Kind = ev.Status
			} else if li.item.Kind == "" {
				if li.item.Phase == "commentary" {
					li.item.Kind = "commentary"
				} else {
					li.item.Kind = "assistant"
				}
			}
			li.item.Text = truncateUTF8Bytes(li.item.Text+ev.Delta, maxHydrateItemTextBytes)
		}
	case "plan_delta":
		if li := st.upsertLiveItemLocked(turnID, ev.ItemID); li != nil {
			li.item.Kind = "plan"
			if li.item.Source == "" {
				li.item.Source = "proposed"
			}
			li.item.Text = truncateUTF8Bytes(li.item.Text+ev.Delta, maxHydrateItemTextBytes)
		}
	case "reasoning_summary_part":
		if li := st.upsertLiveItemLocked(turnID, ev.ItemID); li != nil {
			li.item.Kind = "thought"
			if li.item.ThoughtSummary != "" && !strings.HasSuffix(li.item.ThoughtSummary, "\n\n") {
				li.item.ThoughtSummary += "\n\n"
			}
		}
	case "reasoning_summary_delta":
		if li := st.upsertLiveItemLocked(turnID, ev.ItemID); li != nil {
			li.item.Kind = "thought"
			li.item.ThoughtSummary = truncateUTF8Bytes(li.item.ThoughtSummary+ev.Delta, maxHydrateItemTextBytes)
		}
	case "reasoning_text_delta":
		if li := st.upsertLiveItemLocked(turnID, ev.ItemID); li != nil {
			li.item.Kind = "thought"
			li.item.ThoughtText = truncateUTF8Bytes(li.item.ThoughtText+ev.Delta, maxHydrateItemTextBytes)
		}
	case "command_output_delta":
		if ev.TurnID != "" && (st.activeTurnID == "" || ev.TurnID != st.activeTurnID) {
			break
		}
		if li := st.upsertLiveItemLocked(turnID, ev.ItemID); li != nil {
			if li.item.Kind == "" {
				li.item.Kind = "command"
			}
			li.item.Output = truncateHeadTailUTF8Bytes(li.item.Output+ev.Delta, maxItemOutputBytes)
		}
	case "file_change_delta":
		if li := st.upsertLiveItemLocked(turnID, ev.ItemID); li != nil {
			li.item.Kind = "file_change"
			li.item.Output = truncateHeadTailUTF8Bytes(li.item.Output+ev.Delta, maxItemOutputBytes)
		}
	case "file_change_updated":
		if ev.Item != nil && ev.ItemID != "" {
			if li := st.upsertLiveItemLocked(turnID, ev.ItemID); li != nil {
				li.item.Kind = "file_change"
				if len(ev.Item.Changes) > 0 {
					li.item.Changes = append([]agentproto.FileChangeMeta(nil), ev.Item.Changes...)
				}
			}
		}
	case "mcp_progress":
		if li := st.upsertLiveItemLocked(turnID, ev.ItemID); li != nil {
			if li.item.Kind == "" {
				li.item.Kind = "mcp_tool"
			}
			if msg := strings.TrimSpace(ev.Text); msg != "" {
				li.item.Output = msg
			}
		}
	case "turn_plan_updated":
		if ev.Item != nil && turnID != "" {
			planCopy := cloneTurnItem(*ev.Item)
			if planCopy.Source == "" {
				planCopy.Source = "checklist"
			}
			st.turnPlans[turnID] = planCopy
			if planCopy.ID != "" {
				if li := st.upsertLiveItemLocked(turnID, planCopy.ID); li != nil {
					li.item = cloneTurnItem(planCopy)
				}
			}
		}
	case "item_completed":
		st.noteLiveItemCompletedLocked(ev, turnID)
	case "turn_completed":
		st.noteLiveTurnCompletedLocked(ev)
	case "thread_reverted":
		st.activeTurnID = ""
		clear(st.liveItems)
		st.liveOrder = nil
		clear(st.turnPlans)
		clear(st.reasoningPartIdx)
	}
}

func (st *sessionStreamState) noteLiveItemStartedLocked(ev agentproto.SessionEvent, turnID string) {
	if ev.Type == "subagent_updated" && (st.activeTurnID == "" || (ev.TurnID != "" && ev.TurnID != st.activeTurnID)) {
		return
	}
	if ev.TurnID != "" && st.activeTurnID == "" && ev.Type != "subagent_updated" {
		st.activeTurnID = ev.TurnID
	}
	if ev.Item == nil || ev.Item.ID == "" {
		return
	}
	li := st.upsertLiveItemLocked(turnID, ev.Item.ID)
	if li == nil {
		return
	}
	prev := li.item
	if ev.Type == "subagent_updated" && agentproto.IsSubagentSettledStatus(prev.Status) && agentproto.IsSubagentActiveStatus(ev.Item.Status) && ev.Item.StartedAtMs <= prev.StartedAtMs {
		return
	}
	li.item = cloneTurnItem(*ev.Item)
	if li.item.StartedAtMs <= 0 {
		if prev.StartedAtMs > 0 {
			li.item.StartedAtMs = prev.StartedAtMs
		} else {
			li.item.StartedAtMs = time.Now().UnixMilli()
		}
	}
	if li.item.Text == "" && prev.Text != "" {
		li.item.Text = prev.Text
	}
	if li.item.ThoughtSummary == "" && prev.ThoughtSummary != "" {
		li.item.ThoughtSummary = prev.ThoughtSummary
	}
	if li.item.ThoughtText == "" && prev.ThoughtText != "" {
		li.item.ThoughtText = prev.ThoughtText
	}
	if li.item.Output == "" && prev.Output != "" {
		li.item.Output = prev.Output
	}
}

func (st *sessionStreamState) noteLiveItemCompletedLocked(ev agentproto.SessionEvent, turnID string) {
	if st.activeTurnID == "" || (ev.TurnID != "" && ev.TurnID != st.activeTurnID) {
		return
	}
	if ev.Item == nil || ev.Item.ID == "" {
		return
	}
	li := st.upsertLiveItemLocked(turnID, ev.Item.ID)
	if li == nil {
		return
	}
	prev := li.item
	next := cloneTurnItem(*ev.Item)
	if next.StartedAtMs <= 0 && prev.StartedAtMs > 0 {
		next.StartedAtMs = prev.StartedAtMs
	}
	if next.CompletedAtMs <= 0 {
		next.CompletedAtMs = time.Now().UnixMilli()
	}
	if next.DurationMs <= 0 {
		if ev.DurationMs > 0 {
			next.DurationMs = ev.DurationMs
		} else if next.StartedAtMs > 0 && next.CompletedAtMs > next.StartedAtMs {
			next.DurationMs = next.CompletedAtMs - next.StartedAtMs
		}
	}
	if next.Status != "failed" {
		if len(prev.Text) > len(next.Text) && (next.Text == "" || strings.HasSuffix(next.Text, "\n…")) {
			next.Text = prev.Text
		}
		if len(prev.ThoughtSummary) > len(next.ThoughtSummary) && (next.ThoughtSummary == "" || strings.HasSuffix(next.ThoughtSummary, "\n…")) {
			next.ThoughtSummary = prev.ThoughtSummary
		}
		if len(prev.ThoughtText) > len(next.ThoughtText) && (next.ThoughtText == "" || strings.HasSuffix(next.ThoughtText, "\n…")) {
			next.ThoughtText = prev.ThoughtText
		}
		if next.Output == "" && prev.Output != "" {
			next.Output = prev.Output
		}
	}
	li.item = next
}

func (st *sessionStreamState) noteLiveTurnCompletedLocked(ev agentproto.SessionEvent) {
	if ev.TurnID == "" {
		st.activeTurnID = ""
		st.activeTurnStartMs = 0
		clear(st.liveItems)
		st.liveOrder = nil
		clear(st.reasoningPartIdx)
		return
	}
	if st.activeTurnID == ev.TurnID {
		st.activeTurnID = ""
		st.activeTurnStartMs = 0
	}
	prefix := ev.TurnID + "\x00"
	kept := st.liveOrder[:0]
	for _, k := range st.liveOrder {
		if strings.HasPrefix(k, prefix) {
			delete(st.liveItems, k)
			continue
		}
		kept = append(kept, k)
	}
	st.liveOrder = kept
	for k := range st.reasoningPartIdx {
		if strings.HasPrefix(k, prefix) {
			delete(st.reasoningPartIdx, k)
		}
	}
}

func (s *Service) deliverSessionEvent(ev agentproto.SessionEvent) {
	if ev.Type == "turn_completed" && ev.CompletedAtMs <= 0 {
		ev.CompletedAtMs = time.Now().UnixMilli()
	}
	switch ev.Type {
	case "queue_updated", "queued_turn_dispatched", "queued_turn_failed":
		// Snapshot at delivery so a delayed event cannot publish order from
		// before a concurrent reorder or automatic dispatch.
		ev.QueuedTurns = s.QueuedTurns(ev.SessionID)
	}
	if ev.Item != nil && ev.Item.Kind == "user" {
		s.DecorateTurnItemAttribution(ev.SessionID, ev.TurnID, ev.Item)
		if ev.Item.Kind == agentproto.TurnItemKindNotification {
			ev.Status = ev.Item.Kind
			ev.Text = ev.Item.Text
		}
	}
	if len(ev.Text) > maxHydrateItemTextBytes {
		if ev.Type == "turn_diff_updated" {
			ev.Text = truncateHeadTailUTF8Bytes(ev.Text, maxTurnDiffBytes)
		} else {
			ev.Text = truncateUTF8Bytes(ev.Text, maxHydrateItemTextBytes)
		}
	}
	if len(ev.Delta) > maxHydrateItemTextBytes {
		ev.Delta = truncateUTF8Bytes(ev.Delta, maxHydrateItemTextBytes)
	}
	if ev.Item != nil && len(ev.Item.Text) > maxHydrateItemTextBytes {
		itemCopy := cloneTurnItem(*ev.Item)
		itemCopy.Text = truncateUTF8Bytes(itemCopy.Text, maxHydrateItemTextBytes)
		ev.Item = &itemCopy
	}

	if ev.SessionID != "" {
		s.stallMonitor.noteSessionEvent(ev)
		s.streams.streamMu.Lock()
		st := s.ensureSessionStreamLocked(ev.SessionID)
		st.lastSeq++
		ev.Seq = st.lastSeq
		st.noteLiveEventLocked(ev)

		entry := cloneSessionEventForReplay(ev)
		entryBytes := approxSessionEventBytes(entry)
		st.ring = append(st.ring, entry)
		st.ringBytes += entryBytes
		for len(st.ring) > maxReplayEvents || (len(st.ring) > 1 && st.ringBytes > maxReplayBytes) {
			oldest := st.ring[0]
			st.evictedSeq = oldest.Seq
			st.ringBytes -= approxSessionEventBytes(oldest)
			st.ring[0] = agentproto.SessionEvent{}
			st.ring = st.ring[1:]
		}
		if st.ringBytes < 0 {
			st.ringBytes = 0
		}
		s.streams.streamMu.Unlock()
	}

	if s.callbacks.onSessionEvent != nil {
		s.callbacks.onSessionEvent(ev)
	}
}

// SessionLastSeq returns the highest monotonic SessionEvent sequence number emitted for sessionID.
func (s *Service) SessionLastSeq(sessionID string) uint64 {
	if sessionID == "" {
		return 0
	}
	s.streams.streamMu.Lock()
	defer s.streams.streamMu.Unlock()
	st := s.streams.streamBySession[sessionID]
	if st == nil {
		return 0
	}
	return st.lastSeq
}

// ActiveTurnID returns the currently running turn ID for sessionID, if any.
func (s *Service) ActiveTurnID(sessionID string) string {
	return s.activeTurn(sessionID)
}

func (s *Service) activeSessionIDs(now time.Time) map[string]struct{} {
	s.turnRT.runtimeMu.Lock()
	activeCount := len(s.turnRT.activeTurnBySession)
	startingCount := len(s.turnRT.startingTurnBySession)
	var seen map[string]struct{}
	if activeCount > 0 || startingCount > 0 {
		seen = make(map[string]struct{}, activeCount+startingCount)
		for id := range s.turnRT.activeTurnBySession {
			seen[id] = struct{}{}
		}
		for id := range s.turnRT.startingTurnBySession {
			seen[id] = struct{}{}
		}
	}
	s.turnRT.runtimeMu.Unlock()

	s.queue.queueMu.Lock()
	if len(s.queue.drainingBySession) > 0 {
		if seen == nil {
			seen = make(map[string]struct{}, len(s.queue.drainingBySession))
		}
		for id, draining := range s.queue.drainingBySession {
			if draining {
				seen[id] = struct{}{}
			}
		}
	}
	s.queue.queueMu.Unlock()

	s.sched.schedMu.Lock()
	if len(s.sched.turnActiveBySess) > 0 || len(s.sched.heldCompletionBySess) > 0 || len(s.sched.crossEngineSteerBySess) > 0 {
		if seen == nil {
			seen = make(map[string]struct{}, len(s.sched.turnActiveBySess)+len(s.sched.heldCompletionBySess)+len(s.sched.crossEngineSteerBySess))
		}
		for id, active := range s.sched.turnActiveBySess {
			if active {
				seen[id] = struct{}{}
			}
		}
		for id := range s.sched.heldCompletionBySess {
			seen[id] = struct{}{}
		}
		for id := range s.sched.crossEngineSteerBySess {
			seen[id] = struct{}{}
		}
	}
	s.sched.schedMu.Unlock()

	if provBg := s.providerBackgroundStatesBySession(); len(provBg) > 0 {
		if seen == nil {
			seen = make(map[string]struct{}, len(provBg))
		}
		for id, st := range provBg {
			if st.count > 0 || st.wakeupPending {
				seen[id] = struct{}{}
			}
		}
	}

	return s.addAntigravityActiveSessions(seen, now)
}

// ActiveTurnCount counts sessions with a running, starting, or queue-draining turn,
// plus sessions with finite detached Antigravity background tasks (or awaiting their
// post-completion wakeup). Callers use it to decide whether restarting the service
// would interrupt work without allocating a per-poll slice.
func (s *Service) ActiveTurnCount() int {
	return len(s.activeSessionIDs(time.Now()))
}

// TokenUsageForSession returns a snapshot of the session's latest token usage counters.
func (s *Service) TokenUsageForSession(sessionID string) *agentproto.TokenUsageSnapshot {
	return s.tokenUsageForSession(sessionID)
}

// AnsweredInputsForSession returns answered user-input prompt records stored for sessionID.
func (s *Service) AnsweredInputsForSession(sessionID string) []agentproto.AnsweredInputRecord {
	return s.answeredInputsForSession(sessionID)
}

// FlushSession drains any buffered streaming deltas for sessionID synchronously.
func (s *Service) FlushSession(sessionID string) {
	if sessionID == "" || s.batcher == nil {
		return
	}
	s.batcher.FlushSession(sessionID)
}

// ReplayEventsSince flushes pending deltas for sessionID and returns buffered SessionEvents strictly newer than afterSeq.
func (s *Service) ReplayEventsSince(sessionID string, afterSeq uint64) ([]agentproto.SessionEvent, uint64, bool) {
	s.FlushSession(sessionID)
	return s.ReplayCommittedEventsSince(sessionID, afterSeq)
}

// ReplayCommittedEventsSince returns already-committed SessionEvents strictly newer than afterSeq
// without triggering synchronous batcher callbacks, making it safe to call under subscriber locks.
func (s *Service) ReplayCommittedEventsSince(sessionID string, afterSeq uint64) ([]agentproto.SessionEvent, uint64, bool) {
	if sessionID == "" {
		return nil, 0, false
	}
	s.streams.streamMu.Lock()
	defer s.streams.streamMu.Unlock()
	st := s.streams.streamBySession[sessionID]
	if st == nil {
		if afterSeq == 0 {
			return nil, 0, true
		}
		return nil, 0, false
	}
	if afterSeq > st.lastSeq || afterSeq < st.evictedSeq {
		return nil, st.lastSeq, false
	}
	if afterSeq == st.lastSeq {
		return nil, st.lastSeq, true
	}
	out := make([]agentproto.SessionEvent, 0, len(st.ring))
	for _, ev := range st.ring {
		if ev.Seq > afterSeq {
			out = append(out, cloneSessionEventForReplay(ev))
		}
	}
	return out, st.lastSeq, true
}

func (s *Service) clearSessionStreamState(sessionID string) {
	if sessionID == "" {
		return
	}
	s.streams.streamMu.Lock()
	delete(s.streams.streamBySession, sessionID)
	s.streams.streamMu.Unlock()
}

func (s *Service) resetAllStreamState() {
	s.streams.streamMu.Lock()
	for _, st := range s.streams.streamBySession {
		st.activeTurnID = ""
		clear(st.liveItems)
		st.liveOrder = nil
		clear(st.reasoningPartIdx)
	}
	s.streams.streamMu.Unlock()
}

// noteReasoningContentChunk returns a leading separator if item/reasoning/textDelta moved to a new ContentIndex.
func (s *Service) noteReasoningContentChunk(sessionID, turnID, itemID string, contentIndex int64) string {
	if sessionID == "" || itemID == "" {
		return ""
	}
	s.streams.streamMu.Lock()
	defer s.streams.streamMu.Unlock()
	st := s.ensureSessionStreamLocked(sessionID)
	key := streamItemMapKey(turnID, itemID)
	prev, exists := st.reasoningPartIdx[key]
	st.reasoningPartIdx[key] = contentIndex
	if exists && contentIndex != prev {
		return "\n\n"
	}
	return ""
}
