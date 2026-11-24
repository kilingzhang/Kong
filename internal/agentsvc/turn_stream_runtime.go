//go:build !ios && !android

package agentsvc

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"hash/fnv"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
)

const (
	maxReplayEvents        = 2048
	maxReplayBytes         = 2 * 1024 * 1024
	maxTurnDiffBytes       = 256 * 1024
	maxAnsweredInputBySess = 64
)

type liveStreamItem struct {
	turnID string
	item   TurnItem
}

type sessionStreamState struct {
	lastSeq          uint64
	evictedSeq       uint64
	ring              []SessionEvent
	ringBytes         int
	activeTurnID      string
	activeTurnStartMs int64
	liveItems         map[string]*liveStreamItem
	liveOrder        []string
	turnPlans        map[string]TurnItem
	reasoningPartIdx map[string]int64
}

func streamItemMapKey(turnID, itemID string) string {
	return turnID + "\x00" + itemID
}

func cloneTurnItem(it TurnItem) TurnItem {
	cp := it
	if len(it.Actions) > 0 {
		cp.Actions = append([]CommandActionMeta(nil), it.Actions...)
	}
	if len(it.Changes) > 0 {
		cp.Changes = append([]FileChangeMeta(nil), it.Changes...)
	}
	if len(it.Attachments) > 0 {
		cp.Attachments = append([]string(nil), it.Attachments...)
	}
	if len(it.Media) > 0 {
		cp.Media = append([]MediaInput(nil), it.Media...)
	}
	if len(it.Skills) > 0 {
		cp.Skills = append([]SkillInput(nil), it.Skills...)
	}
	if len(it.Mentions) > 0 {
		cp.Mentions = append([]MentionInput(nil), it.Mentions...)
	}
	if it.Citations != nil {
		cit := *it.Citations
		if len(cit.Entries) > 0 {
			cit.Entries = append([]MemoryCitationEntryMeta(nil), cit.Entries...)
		}
		if len(cit.ThreadIDs) > 0 {
			cit.ThreadIDs = append([]string(nil), cit.ThreadIDs...)
		}
		cp.Citations = &cit
	}
	if len(it.Subagents) > 0 {
		cp.Subagents = append([]SubagentStateMeta(nil), it.Subagents...)
	}
	if it.ExitCode != nil {
		v := *it.ExitCode
		cp.ExitCode = &v
	}
	if it.SchedulerEvent != nil {
		cp.SchedulerEvent = cloneSchedulerEventMeta(it.SchedulerEvent)
	}
	cp.ArtifactCard = it.ArtifactCard.Clone()
	cp.ExtensionEvent = it.ExtensionEvent.Clone()
	return cp
}

func cloneSessionEventForReplay(ev SessionEvent) SessionEvent {
	cp := ev
	if ev.Item != nil {
		itemCopy := cloneTurnItem(*ev.Item)
		cp.Item = &itemCopy
	}
	if ev.SchedulerEvent != nil {
		cp.SchedulerEvent = cloneSchedulerEventMeta(ev.SchedulerEvent)
	}
	if ev.Request != nil {
		reqCopy := clonePendingRequest(*ev.Request)
		cp.Request = &reqCopy
	}
	if ev.TokenUsage != nil {
		cp.TokenUsage = cloneTokenUsage(ev.TokenUsage)
	}
	if ev.Goal != nil {
		cp.Goal = cloneGoal(ev.Goal)
	}
	if len(ev.TurnItems) > 0 {
		cp.TurnItems = make([]TurnItem, len(ev.TurnItems))
		for i, ti := range ev.TurnItems {
			cp.TurnItems[i] = cloneTurnItem(ti)
		}
	}
	if len(ev.RawEvent) > 0 {
		cp.RawEvent = append([]byte(nil), ev.RawEvent...)
	}
	return cp
}

func approxSessionEventBytes(ev SessionEvent) int {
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
	if s.streamBySession == nil {
		s.streamBySession = make(map[string]*sessionStreamState)
	}
	st := s.streamBySession[sessionID]
	if st == nil {
		st = &sessionStreamState{
			liveItems:        make(map[string]*liveStreamItem),
			turnPlans:        make(map[string]TurnItem),
			reasoningPartIdx: make(map[string]int64),
		}
		s.streamBySession[sessionID] = st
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
			item: TurnItem{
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

func (st *sessionStreamState) noteLiveEventLocked(ev SessionEvent) {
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
		if ev.TurnID != "" && st.activeTurnID == "" && !(ev.Type == "subagent_updated" && IsSubagentSettledStatus(ev.Status)) {
			st.activeTurnID = ev.TurnID
		}
		if ev.Type == "subagent_updated" && IsSubagentSettledStatus(ev.Status) && (st.activeTurnID == "" || (ev.TurnID != "" && ev.TurnID != st.activeTurnID)) {
			break
		}
		if ev.Item != nil && ev.Item.ID != "" {
			li := st.upsertLiveItemLocked(turnID, ev.Item.ID)
			if li != nil {
				prev := li.item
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
		}
	case "agent_delta":
		if li := st.upsertLiveItemLocked(turnID, ev.ItemID); li != nil {
			if ev.Phase != "" {
				li.item.Phase = ev.Phase
			}
			if ev.Status != "" {
				li.item.Kind = ev.Status
			} else if li.item.Kind == "" {
				if li.item.Phase == string(protocol.MessagePhaseCommentary) {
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
					li.item.Changes = append([]FileChangeMeta(nil), ev.Item.Changes...)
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
		if st.activeTurnID == "" || (ev.TurnID != "" && ev.TurnID != st.activeTurnID) {
			break
		}
		if ev.Item != nil && ev.Item.ID != "" {
			li := st.upsertLiveItemLocked(turnID, ev.Item.ID)
			if li != nil {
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
		}
	case "turn_completed":
		if ev.TurnID != "" {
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
		} else {
			st.activeTurnID = ""
			st.activeTurnStartMs = 0
			clear(st.liveItems)
			st.liveOrder = nil
			clear(st.reasoningPartIdx)
		}
	case "thread_reverted":
		st.activeTurnID = ""
		clear(st.liveItems)
		st.liveOrder = nil
		clear(st.turnPlans)
		clear(st.reasoningPartIdx)
	}
}

func (s *Service) deliverSessionEvent(ev SessionEvent) {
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
		s.streamMu.Lock()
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
			st.ring[0] = SessionEvent{}
			st.ring = st.ring[1:]
		}
		if st.ringBytes < 0 {
			st.ringBytes = 0
		}
		s.streamMu.Unlock()
	}

	if s.onSessionEvent != nil {
		s.onSessionEvent(ev)
	}
}

// SessionLastSeq returns the highest monotonic SessionEvent sequence number emitted for sessionID.
func (s *Service) SessionLastSeq(sessionID string) uint64 {
	if sessionID == "" {
		return 0
	}
	s.streamMu.Lock()
	defer s.streamMu.Unlock()
	st := s.streamBySession[sessionID]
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
	s.runtimeMu.Lock()
	activeCount := len(s.activeTurnBySession)
	startingCount := len(s.startingTurnBySession)
	var seen map[string]struct{}
	if activeCount > 0 || startingCount > 0 {
		seen = make(map[string]struct{}, activeCount+startingCount)
		for id := range s.activeTurnBySession {
			seen[id] = struct{}{}
		}
		for id := range s.startingTurnBySession {
			seen[id] = struct{}{}
		}
	}
	s.runtimeMu.Unlock()

	s.queueMu.Lock()
	if len(s.drainingBySession) > 0 {
		if seen == nil {
			seen = make(map[string]struct{}, len(s.drainingBySession))
		}
		for id, draining := range s.drainingBySession {
			if draining {
				seen[id] = struct{}{}
			}
		}
	}
	s.queueMu.Unlock()

	s.schedMu.Lock()
	if len(s.heldCompletionBySess) > 0 {
		if seen == nil {
			seen = make(map[string]struct{}, len(s.heldCompletionBySess))
		}
		for id := range s.heldCompletionBySess {
			seen[id] = struct{}{}
		}
	}
	s.schedMu.Unlock()

	if provBg := s.providerBackgroundTaskCountsBySession(); len(provBg) > 0 {
		if seen == nil {
			seen = make(map[string]struct{}, len(provBg))
		}
		for id, count := range provBg {
			if count > 0 {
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
func (s *Service) TokenUsageForSession(sessionID string) *TokenUsageSnapshot {
	return s.tokenUsageForSession(sessionID)
}

// AnsweredInputsForSession returns answered user-input prompt records stored for sessionID.
func (s *Service) AnsweredInputsForSession(sessionID string) []AnsweredInputRecord {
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
func (s *Service) ReplayEventsSince(sessionID string, afterSeq uint64) ([]SessionEvent, uint64, bool) {
	s.FlushSession(sessionID)
	return s.ReplayCommittedEventsSince(sessionID, afterSeq)
}

// ReplayCommittedEventsSince returns already-committed SessionEvents strictly newer than afterSeq
// without triggering synchronous batcher callbacks, making it safe to call under subscriber locks.
func (s *Service) ReplayCommittedEventsSince(sessionID string, afterSeq uint64) ([]SessionEvent, uint64, bool) {
	if sessionID == "" {
		return nil, 0, false
	}
	s.streamMu.Lock()
	defer s.streamMu.Unlock()
	st := s.streamBySession[sessionID]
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
	out := make([]SessionEvent, 0, len(st.ring))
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
	s.streamMu.Lock()
	delete(s.streamBySession, sessionID)
	s.streamMu.Unlock()
}

func (s *Service) resetAllStreamState() {
	s.streamMu.Lock()
	for _, st := range s.streamBySession {
		st.activeTurnID = ""
		clear(st.liveItems)
		st.liveOrder = nil
		clear(st.reasoningPartIdx)
	}
	s.streamMu.Unlock()
}

// noteReasoningContentChunk returns a leading separator if item/reasoning/textDelta moved to a new ContentIndex.
func (s *Service) noteReasoningContentChunk(sessionID, turnID, itemID string, contentIndex int64) string {
	if sessionID == "" || itemID == "" {
		return ""
	}
	s.streamMu.Lock()
	defer s.streamMu.Unlock()
	st := s.ensureSessionStreamLocked(sessionID)
	key := streamItemMapKey(turnID, itemID)
	prev, exists := st.reasoningPartIdx[key]
	st.reasoningPartIdx[key] = contentIndex
	if exists && contentIndex != prev {
		return "\n\n"
	}
	return ""
}

// lookupLiveItemPhaseAndKind returns the known Phase and Kind for an active item so agent_delta preserves commentary/final_answer identity.
func (s *Service) lookupLiveItemPhaseAndKind(sessionID, turnID, itemID string) (phase, kind string) {
	if sessionID == "" || itemID == "" {
		return "", ""
	}
	s.streamMu.Lock()
	defer s.streamMu.Unlock()
	st := s.streamBySession[sessionID]
	if st == nil {
		return "", ""
	}
	if li := st.liveItems[streamItemMapKey(turnID, itemID)]; li != nil {
		return li.item.Phase, li.item.Kind
	}
	return "", ""
}

func (s *Service) overlayLiveStreamOnHydrate(sessionID, activeTurnID string, turns []HydrateTurn) ([]HydrateTurn, string) {
	if sessionID == "" {
		return turns, activeTurnID
	}
	s.streamMu.Lock()
	st := s.streamBySession[sessionID]
	if st == nil {
		s.streamMu.Unlock()
		return turns, activeTurnID
	}
	effActive := activeTurnID
	if effActive == "" && st.activeTurnID != "" {
		effActive = st.activeTurnID
	}
	plans := make(map[string]TurnItem, len(st.turnPlans))
	for tid, p := range st.turnPlans {
		plans[tid] = cloneTurnItem(p)
	}
	var liveForActive []TurnItem
	liveTurnStartMs := st.activeTurnStartMs
	if effActive != "" {
		prefix := effActive + "\x00"
		for _, k := range st.liveOrder {
			if !strings.HasPrefix(k, prefix) {
				continue
			}
			if li := st.liveItems[k]; li != nil && li.item.ID != "" {
				if li.item.Kind == "user" && li.item.StartedAtMs > 0 && (liveTurnStartMs <= 0 || li.item.StartedAtMs < liveTurnStartMs) {
					liveTurnStartMs = li.item.StartedAtMs
				}
				liveForActive = append(liveForActive, cloneTurnItem(li.item))
			}
		}
	}
	s.streamMu.Unlock()
	if liveTurnStartMs <= 0 {
		if cycleStart := s.currentTurnCycleStartedAt(sessionID); cycleStart > 0 {
			liveTurnStartMs = cycleStart
		}
	}

	for i := range turns {
		tid := turns[i].TurnID
		if p, ok := plans[tid]; ok && p.ID != "" {
			found := false
			for j := range turns[i].Items {
				if turns[i].Items[j].ID == p.ID {
					turns[i].Items[j] = p
					found = true
					break
				}
			}
			if !found {
				turns[i].Items = insertChecklistPlanItem(turns[i].Items, p)
			}
		}
	}

	if effActive == "" || len(liveForActive) == 0 {
		return turns, effActive
	}

	turnIdx := -1
	for i := range turns {
		if turns[i].TurnID == effActive {
			turnIdx = i
			break
		}
	}
	if turnIdx < 0 {
		turns = append(turns, HydrateTurn{
			TurnID:      effActive,
			Status:      string(protocol.TurnStatusInProgress),
			StartedAtMs: liveTurnStartMs,
		})
		turnIdx = len(turns) - 1
	} else if turns[turnIdx].StartedAtMs <= 0 && liveTurnStartMs > 0 {
		turns[turnIdx].StartedAtMs = liveTurnStartMs
	}

	ht := &turns[turnIdx]
	idxByID := make(map[string]int, len(ht.Items))
	for i := range ht.Items {
		if ht.Items[i].ID != "" {
			idxByID[ht.Items[i].ID] = i
		}
	}
	matchedSteerIdx := make(map[int]bool)
	for _, live := range liveForActive {
		idx, exists := idxByID[live.ID]
		if !exists && live.Kind == "user" && strings.HasPrefix(live.ID, "steer-") {
			for i := range ht.Items {
				if matchedSteerIdx[i] || ht.Items[i].Kind != "user" || ht.Items[i].Phase != "steer" {
					continue
				}
				if strings.TrimSpace(ht.Items[i].Text) == strings.TrimSpace(live.Text) && len(ht.Items[i].Media) == len(live.Media) {
					idx = i
					exists = true
					matchedSteerIdx[i] = true
					break
				}
			}
		}
		if exists {
			cur := &ht.Items[idx]
			if len(live.Text) > len(cur.Text) {
				cur.Text = live.Text
			}
			if len(live.ThoughtSummary) > len(cur.ThoughtSummary) {
				cur.ThoughtSummary = live.ThoughtSummary
			}
			if len(live.ThoughtText) > len(cur.ThoughtText) {
				cur.ThoughtText = live.ThoughtText
			}
			if len(live.Output) > len(cur.Output) {
				cur.Output = live.Output
			}
			if len(cur.Changes) == 0 && len(live.Changes) > 0 {
				cur.Changes = append([]FileChangeMeta(nil), live.Changes...)
			}
			if len(cur.Mentions) == 0 && len(live.Mentions) > 0 {
				cur.Mentions = append([]MentionInput(nil), live.Mentions...)
			}
			if cur.Phase == "" && live.Phase != "" {
				cur.Phase = live.Phase
			}
			if cur.Source == "" && live.Source != "" {
				cur.Source = live.Source
			}
			if ht.Status == string(protocol.TurnStatusInProgress) && live.Status == "running" {
				cur.Status = "running"
			}
		} else if live.Kind == "user" && live.Phase != "steer" {
			if existingIdx := findMatchingTurnUserItem(ht.Items, live.ID, live.Text); existingIdx >= 0 {
				idxByID[live.ID] = existingIdx
			} else {
				ht.Items = insertPrimaryUserItem(ht.Items, live)
				clear(idxByID)
				for i := range ht.Items {
					if ht.Items[i].ID != "" {
						idxByID[ht.Items[i].ID] = i
					}
				}
			}
		} else {
			idxByID[live.ID] = len(ht.Items)
			ht.Items = append(ht.Items, live)
		}
	}
	return turns, effActive
}

func insertChecklistPlanItem(items []TurnItem, plan TurnItem) []TurnItem {
	// Place turn/plan/updated checklist before the trailing final assistant answer if one exists,
	// so it never trails the final answer or breaks segment extraction.
	insertAt := len(items)
	if insertAt > 0 && items[insertAt-1].Kind == "assistant" && items[insertAt-1].Phase != string(protocol.MessagePhaseCommentary) {
		insertAt--
	}
	out := make([]TurnItem, 0, len(items)+1)
	out = append(out, items[:insertAt]...)
	out = append(out, plan)
	out = append(out, items[insertAt:]...)
	return out
}

// --- Subagent Thread -> Parent Session Routing ---

func extractParentThreadFromThread(th protocol.Thread) string {
	if th.ParentThreadID != nil && strings.TrimSpace(*th.ParentThreadID) != "" {
		return strings.TrimSpace(*th.ParentThreadID)
	}
	if sub, ok := th.Source.Value.(*protocol.SessionSourceSubAgent); ok && sub != nil {
		if sp, ok := sub.SubAgent.(*protocol.SubAgentSourceThreadSpawn); ok && sp != nil {
			if p := strings.TrimSpace(sp.ThreadSpawn.ParentThreadID); p != "" {
				return p
			}
		}
		if spVal, ok := sub.SubAgent.(protocol.SubAgentSourceThreadSpawn); ok {
			if p := strings.TrimSpace(spVal.ThreadSpawn.ParentThreadID); p != "" {
				return p
			}
		}
	}
	if subVal, ok := th.Source.Value.(protocol.SessionSourceSubAgent); ok {
		if sp, ok := subVal.SubAgent.(*protocol.SubAgentSourceThreadSpawn); ok && sp != nil {
			if p := strings.TrimSpace(sp.ThreadSpawn.ParentThreadID); p != "" {
				return p
			}
		}
		if spVal, ok := subVal.SubAgent.(protocol.SubAgentSourceThreadSpawn); ok {
			if p := strings.TrimSpace(spVal.ThreadSpawn.ParentThreadID); p != "" {
				return p
			}
		}
	}
	return ""
}

func (s *Service) registerChildThread(parentThreadID, childThreadID string) {
	parent := strings.TrimSpace(parentThreadID)
	child := strings.TrimSpace(childThreadID)
	if parent == "" || child == "" || parent == child {
		return
	}
	s.subagentMu.Lock()
	if s.parentThreadByChild == nil {
		s.parentThreadByChild = make(map[string]string)
	}
	s.parentThreadByChild[child] = parent
	s.subagentMu.Unlock()
}

func (s *Service) resolveSessionByThreadID(threadID string) (Session, Project, bool) {
	cur := strings.TrimSpace(threadID)
	if cur == "" {
		return Session{}, Project{}, false
	}
	if sess, proj, ok := s.store.FindSessionByThreadID(cur); ok {
		return sess, proj, true
	}
	for depth := 0; depth < 8; depth++ {
		s.subagentMu.RLock()
		parent := s.parentThreadByChild[cur]
		s.subagentMu.RUnlock()
		if parent == "" || parent == cur {
			return Session{}, Project{}, false
		}
		if sess, proj, ok := s.store.FindSessionByThreadID(parent); ok {
			return sess, proj, true
		}
		cur = parent
	}
	return Session{}, Project{}, false
}

func (s *Service) resolveTurnIDForThread(sess Session, rawThreadID, rawTurnID string) string {
	if rawThreadID == "" || sess.HasNativeThreadID(rawThreadID) {
		return rawTurnID
	}
	if active := s.activeTurn(sess.ID); active != "" {
		return active
	}
	return rawTurnID
}

func extractSubagentStates(it *protocol.CollabAgentToolCallThreadItem) []SubagentStateMeta {
	if it == nil {
		return nil
	}
	seen := make(map[string]SubagentStateMeta, len(it.AgentsStates)+len(it.ReceiverThreadIds))
	order := make([]string, 0, len(it.AgentsStates)+len(it.ReceiverThreadIds))
	for _, rcv := range it.ReceiverThreadIds {
		id := strings.TrimSpace(rcv)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; !ok {
			seen[id] = SubagentStateMeta{ThreadID: id, Status: "running"}
			order = append(order, id)
		}
	}
	if len(it.AgentsStates) > 0 {
		extra := make([]string, 0, len(it.AgentsStates))
		for k := range it.AgentsStates {
			id := strings.TrimSpace(k)
			if id == "" {
				continue
			}
			if _, ok := seen[id]; !ok {
				extra = append(extra, id)
			}
		}
		sort.Strings(extra)
		order = append(order, extra...)
		for k, st := range it.AgentsStates {
			id := strings.TrimSpace(k)
			if id == "" {
				continue
			}
			seen[id] = SubagentStateMeta{
				ThreadID: id,
				Status:   string(st.Status),
				Message:  strings.TrimSpace(derefString(st.Message)),
			}
		}
	}
	if len(order) == 0 {
		return nil
	}
	out := make([]SubagentStateMeta, 0, len(order))
	for _, id := range order {
		out = append(out, seen[id])
	}
	return out
}

func (s *Service) noteSubagentLinksFromItem(threadID string, raw protocol.ThreadItem) {
	switch it := raw.(type) {
	case *protocol.CollabAgentToolCallThreadItem:
		if it == nil {
			return
		}
		parent := strings.TrimSpace(it.SenderThreadId)
		if parent == "" {
			parent = strings.TrimSpace(threadID)
		}
		for _, rcv := range it.ReceiverThreadIds {
			s.registerChildThread(parent, rcv)
		}
		for agentID := range it.AgentsStates {
			s.registerChildThread(parent, agentID)
		}
	case *protocol.SubAgentActivityThreadItem:
		if it != nil {
			s.registerChildThread(threadID, it.AgentThreadID)
		}
	}
}

// --- Inline Base64 ImageGeneration Materialization ---

func decodeInlineImageResult(raw string) ([]byte, string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, "", false
	}
	payload := trimmed
	extHint := ""
	if strings.HasPrefix(strings.ToLower(trimmed), "data:image/") {
		comma := strings.IndexByte(trimmed, ',')
		if comma < 0 {
			return nil, "", false
		}
		header := strings.ToLower(trimmed[:comma])
		switch {
		case strings.Contains(header, "image/png"):
			extHint = ".png"
		case strings.Contains(header, "image/jpeg"), strings.Contains(header, "image/jpg"):
			extHint = ".jpg"
		case strings.Contains(header, "image/webp"):
			extHint = ".webp"
		case strings.Contains(header, "image/gif"):
			extHint = ".gif"
		}
		payload = strings.TrimSpace(trimmed[comma+1:])
	}
	// Strip any embedded whitespace/newlines inside base64 payloads.
	cleanB64 := strings.Map(func(r rune) rune {
		if r == ' ' || r == '\t' || r == '\r' || r == '\n' {
			return -1
		}
		return r
	}, payload)
	if cleanB64 == "" {
		return nil, "", false
	}
	data, err := base64.StdEncoding.DecodeString(cleanB64)
	if err != nil {
		data, err = base64.RawStdEncoding.DecodeString(cleanB64)
		if err != nil || len(data) == 0 {
			return nil, "", false
		}
	}
	if len(data) < 8 {
		return nil, "", false
	}
	ext := detectImageMagicExt(data)
	if ext == "" {
		ext = extHint
	}
	if ext == "" {
		return nil, "", false
	}
	return data, ext, true
}

func detectImageMagicExt(data []byte) string {
	switch {
	case len(data) >= 8 && bytes.Equal(data[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}):
		return ".png"
	case len(data) >= 3 && data[0] == 0xff && data[1] == 0xd8 && data[2] == 0xff:
		return ".jpg"
	case len(data) >= 12 && bytes.Equal(data[:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")):
		return ".webp"
	case len(data) >= 6 && (bytes.Equal(data[:6], []byte("GIF87a")) || bytes.Equal(data[:6], []byte("GIF89a"))):
		return ".gif"
	default:
		return ""
	}
}

func (s *Service) materializeInlineImage(sessionID, source, itemID, rawResult string) (string, bool) {
	data, ext, ok := decodeInlineImageResult(rawResult)
	if !ok {
		return "", false
	}
	return s.storeSessionMedia(sessionID, source, itemID, ext, data)
}

func (s *Service) storeSessionMedia(sessionID, source, itemID, ext string, data []byte) (string, bool) {
	baseDir := s.stateDir
	if baseDir == "" {
		baseDir = os.TempDir()
	}
	targetDir := filepath.Join(baseDir, "pasted-images", cleanSessionMediaKey(sessionID))
	if err := os.MkdirAll(targetDir, 0o700); err != nil {
		return "", false
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(itemID))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write(data)
	targetPath := filepath.Join(targetDir, fmt.Sprintf("%s-%016x%s", source, h.Sum64(), ext))
	if st, err := os.Stat(targetPath); err == nil && st.Size() == int64(len(data)) {
		if abs, aErr := filepath.Abs(targetPath); aErr == nil {
			return abs, true
		}
		return targetPath, true
	}
	tmpFile, err := os.CreateTemp(targetDir, source+"-*.tmp")
	if err != nil {
		return "", false
	}
	tmpPath := tmpFile.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	_ = tmpFile.Chmod(0o600)
	if _, err := tmpFile.Write(data); err != nil {
		_ = tmpFile.Close()
		return "", false
	}
	if err := tmpFile.Close(); err != nil {
		return "", false
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		return "", false
	}
	cleanup = false
	if abs, err := filepath.Abs(targetPath); err == nil {
		targetPath = abs
	}
	return targetPath, true
}

func (s *Service) enrichSessionThreadItem(sessionID, threadID string, raw protocol.ThreadItem, ti *TurnItem) {
	if ti == nil {
		return
	}
	s.noteSubagentLinksFromItem(threadID, raw)
	if img, ok := raw.(*protocol.ImageGenerationThreadItem); ok && img != nil {
		if len(ti.Media) == 0 && img.Result != nil && *img.Result != "" {
			if saved, ok := s.materializeInlineImage(sessionID, "generated", img.ID, *img.Result); ok {
				ti.Media = []MediaInput{{
					Kind: MediaKindLocalImage,
					Path: saved,
					Name: filepath.Base(saved),
				}}
				if ti.Query == "" {
					ti.Query = saved
				}
				if ti.Status != "failed" {
					ti.Output = ""
				}
			}
		}
	}
}

// --- Persisted Answered User-Input Records ---

func cloneAnsweredInputRecord(r AnsweredInputRecord) AnsweredInputRecord {
	cp := r
	if len(r.Questions) > 0 {
		cp.Questions = make([]PendingQuestion, len(r.Questions))
		for i, q := range r.Questions {
			qc := q
			if len(q.Options) > 0 {
				qc.Options = append([]PendingQuestionOption(nil), q.Options...)
			}
			cp.Questions[i] = qc
		}
	}
	if len(r.Answers) > 0 {
		cp.Answers = make(map[string][]string, len(r.Answers))
		for k, vals := range r.Answers {
			cp.Answers[k] = append([]string(nil), vals...)
		}
	}
	return cp
}

func buildAnsweredInputRecord(req PendingRequest, decision RequestDecision, attribution string) AnsweredInputRecord {
	secretByID := make(map[string]bool, len(req.Questions))
	for _, q := range req.Questions {
		if q.IsSecret {
			secretByID[q.ID] = true
		}
	}
	masked := make(map[string][]string, len(decision.Answers))
	for qid, vals := range decision.Answers {
		if secretByID[qid] {
			if len(vals) > 0 && strings.TrimSpace(vals[0]) != "" {
				masked[qid] = []string{"••••••"}
			}
			continue
		}
		cp := make([]string, 0, len(vals))
		for _, v := range vals {
			if s := strings.TrimSpace(v); s != "" {
				cp = append(cp, s)
			}
		}
		if len(cp) > 0 {
			masked[qid] = cp
		}
	}
	rec := AnsweredInputRecord{
		ID:                 req.ID,
		TurnID:             req.TurnID,
		ItemID:             req.ItemID,
		AtMs:               time.Now().UnixMilli(),
		Questions:          req.Questions,
		Answers:            masked,
		HandlerAttribution: attribution,
	}
	return cloneAnsweredInputRecord(rec)
}

func (s *Service) recordAnsweredInput(sessionID string, rec AnsweredInputRecord) {
	if sessionID == "" || len(rec.Questions) == 0 {
		return
	}
	cp := cloneAnsweredInputRecord(rec)
	s.itemMetaMu.Lock()
	defer s.itemMetaMu.Unlock()
	if s.answeredInputsBySess == nil {
		s.answeredInputsBySess = make(map[string][]AnsweredInputRecord)
	}
	list := s.answeredInputsBySess[sessionID]
	replaced := false
	for i := range list {
		if cp.ID != "" && list[i].ID == cp.ID {
			list[i] = cp
			replaced = true
			break
		}
	}
	if !replaced {
		list = append(list, cp)
		if len(list) > maxAnsweredInputBySess {
			list = append([]AnsweredInputRecord(nil), list[len(list)-maxAnsweredInputBySess:]...)
		}
	}
	s.answeredInputsBySess[sessionID] = list
}

func (s *Service) answeredInputsForSession(sessionID string) []AnsweredInputRecord {
	if sessionID == "" {
		return nil
	}
	s.itemMetaMu.Lock()
	defer s.itemMetaMu.Unlock()
	src := s.answeredInputsBySess[sessionID]
	if len(src) == 0 {
		return nil
	}
	out := make([]AnsweredInputRecord, len(src))
	for i, r := range src {
		out[i] = cloneAnsweredInputRecord(r)
	}
	return out
}

func isSchemeURI(raw string) bool {
	s := strings.TrimSpace(raw)
	idx := strings.Index(s, "://")
	if idx <= 0 {
		return false
	}
	for i := 0; i < idx; i++ {
		ch := s[i]
		if i == 0 {
			if !((ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z')) {
				return false
			}
			continue
		}
		if !((ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '+' || ch == '-' || ch == '.') {
			return false
		}
	}
	return true
}

func cleanPathPreservingURI(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || isSchemeURI(trimmed) {
		return trimmed
	}
	return filepath.Clean(trimmed)
}

func baseNamePreservingURI(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if isSchemeURI(trimmed) {
		idx := strings.Index(trimmed, "://")
		rest := strings.TrimRight(trimmed[idx+3:], "/")
		if slash := strings.LastIndexByte(rest, '/'); slash >= 0 && slash+1 < len(rest) {
			return rest[slash+1:]
		}
		if rest != "" {
			return rest
		}
		return trimmed
	}
	return filepath.Base(trimmed)
}
