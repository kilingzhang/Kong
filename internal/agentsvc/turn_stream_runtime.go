//go:build !ios && !android

package agentsvc

import (
	"container/list"
	"kong/internal/agentproto"
	"reflect"
	"strings"
	"time"
	"unicode/utf8"
	"unsafe"
)

const (
	maxReplayEvents        = 2048
	maxReplayBytes         = 2 << 20
	maxReplayCacheBytes    = 16 << 20
	maxTurnDiffBytes       = 256 * 1024
	maxAnsweredInputBySess = 64
)

type liveStreamItem struct {
	turnID      string
	item        agentproto.TurnItem
	text        strings.Builder
	summary     strings.Builder
	thoughtText strings.Builder
}

type sessionStreamState struct {
	lastSeq           uint64
	replay            sessionReplay
	activeTurnID      string
	activeTurnStartMs int64
	liveItems         map[string]*liveStreamItem
	liveOrder         []string
	turnPlans         map[string]agentproto.TurnItem
	reasoningPartIdx  map[string]int64
}

// streamReplayCache is owned by streamMu. Only sessions with cached entries
// participate in eviction, in order of their most recent replay write.
type streamReplayCache struct {
	recent list.List
	bytes  int
}

type sessionReplay struct {
	slots        []replayEntry
	head         int
	count        int
	payloadBytes int
	evictedSeq   uint64
	node         *list.Element
}

type replayEntry struct {
	event        agentproto.SessionEvent
	payloadBytes int
}

const (
	replaySlotBytes = int(unsafe.Sizeof(replayEntry{}))
	replayNodeBytes = int(unsafe.Sizeof(list.Element{}))
)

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
	if len(it.SystemEvents) > 0 {
		cp.SystemEvents = agentproto.ClonePendingSystemEventSlice(it.SystemEvents)
	}
	if it.ExitCode != nil {
		v := *it.ExitCode
		cp.ExitCode = &v
	}
	if it.SchedulerEvent != nil {
		cp.SchedulerEvent = agentproto.CloneSchedulerEventMeta(it.SchedulerEvent)
	}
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
	if len(ev.QueuedTurns) > 0 {
		cp.QueuedTurns = agentproto.CloneQueuedTurnSlice(ev.QueuedTurns)
	}
	if len(ev.PendingSystemEvents) > 0 {
		cp.PendingSystemEvents = agentproto.ClonePendingSystemEventSlice(ev.PendingSystemEvents)
	}
	if len(ev.RawEvent) > 0 {
		cp.RawEvent = append([]byte(nil), ev.RawEvent...)
	}
	return cp
}

func replayPayloadBytes(ev *agentproto.SessionEvent) int {
	if ev.Item != nil || cap(ev.TurnItems) > 0 || cap(ev.QueuedTurns) > 0 || cap(ev.PendingSystemEvents) > 0 || ev.Request != nil ||
		ev.TokenUsage != nil || ev.Goal != nil || ev.SchedulerEvent != nil || ev.SessionEventExtensions != (agentproto.SessionEventExtensions{}) {
		return replayReferencedBytes(reflect.ValueOf(ev).Elem())
	}
	// Plain deltas only need the sizes of their top-level fields.
	return len(ev.Type) + len(ev.SessionID) + len(ev.ThreadID) + len(ev.TurnID) + len(ev.ItemID) + len(ev.Phase) +
		len(ev.Delta) + len(ev.Text) + len(ev.ThoughtSummary) + len(ev.ThoughtText) + len(ev.Status) + len(ev.Title) + len(ev.Error) +
		len(ev.WarningKey) + len(ev.VerificationURL) + len(ev.ResetAt) + len(ev.RequestID) + len(ev.RequestKind) +
		len(ev.Outcome) + len(ev.HandlerAttribution) + cap(ev.RawEvent)
}

// replayReferencedBytes estimates storage reachable from an event's exported
// payload fields. The caller accounts for the inline event separately.
func replayReferencedBytes(v reflect.Value) int {
	switch v.Kind() {
	case reflect.String:
		return v.Len()
	case reflect.Pointer:
		if v.IsNil() {
			return 0
		}
		elem := v.Elem()
		return int(elem.Type().Size()) + replayReferencedBytes(elem)
	case reflect.Struct:
		size := 0
		for i := 0; i < v.NumField() && size <= maxReplayBytes; i++ {
			if field := v.Field(i); field.CanInterface() {
				size += replayReferencedBytes(field)
			}
		}
		return size
	case reflect.Slice:
		size := v.Cap() * int(v.Type().Elem().Size())
		if v.Type().Elem().Kind() != reflect.Uint8 {
			for i := 0; i < v.Len() && size <= maxReplayBytes; i++ {
				size += replayReferencedBytes(v.Index(i))
			}
		}
		return size
	case reflect.Map:
		if v.IsNil() {
			return 0
		}
		// Include spare slots and bucket overhead in the map estimate.
		size := 64 + 2*v.Len()*int(v.Type().Key().Size()+v.Type().Elem().Size()+1)
		for iter := v.MapRange(); size <= maxReplayBytes && iter.Next(); {
			size += replayReferencedBytes(iter.Key()) + replayReferencedBytes(iter.Value())
		}
		return size
	default:
		return 0
	}
}

func (r *sessionReplay) sizeBytes() int {
	if len(r.slots) == 0 {
		return 0
	}
	return len(r.slots)*replaySlotBytes + replayNodeBytes + r.payloadBytes
}

func (r *sessionReplay) dropOldest() {
	oldest := &r.slots[r.head]
	r.evictedSeq = oldest.event.Seq
	r.payloadBytes -= oldest.payloadBytes
	*oldest = replayEntry{}
	r.head = (r.head + 1) % len(r.slots)
	r.count--
}

// makeRoom enforces the session limits before the new event is stored.
func (r *sessionReplay) makeRoom(payloadBytes int) {
	for r.count > 0 && (r.count == maxReplayEvents || r.sizeBytes()+payloadBytes > maxReplayBytes) {
		r.dropOldest()
	}
	maxSlots := (maxReplayBytes - replayNodeBytes - r.payloadBytes - payloadBytes) / replaySlotBytes
	if len(r.slots) > maxSlots {
		// Even the empty backing array no longer fits alongside this event.
		r.slots = nil
		r.head = 0
	}
	if r.count < len(r.slots) {
		return
	}
	if r.count == maxSlots {
		r.dropOldest()
		return
	}
	slots := make([]replayEntry, min(maxReplayEvents, maxSlots, max(4, 2*len(r.slots))))
	copied := copy(slots, r.slots[r.head:])
	copy(slots[copied:], r.slots[:r.head])
	r.slots, r.head = slots, 0
}

func (c *streamReplayCache) record(r *sessionReplay, ev agentproto.SessionEvent) {
	payloadBytes := replayPayloadBytes(&ev)
	if payloadBytes > maxReplayBytes-replaySlotBytes-replayNodeBytes {
		// An event too large for replay leaves a gap. Older entries cannot
		// bridge it, but the event was already applied to the live state.
		c.remove(r)
		r.evictedSeq = ev.Seq
		return
	}
	before := r.sizeBytes()
	r.makeRoom(payloadBytes)
	entry := cloneSessionEventForReplay(ev)
	if ev.ChunkTotal > 1 {
		// Split deltas share the batch's backing string. An individual replay
		// entry must not pin the rest of a batch after sibling chunks are evicted.
		entry.Delta = strings.Clone(entry.Delta)
	}
	r.slots[(r.head+r.count)%len(r.slots)] = replayEntry{event: entry, payloadBytes: payloadBytes}
	r.count++
	r.payloadBytes += payloadBytes
	if r.node == nil {
		r.node = c.recent.PushBack(r)
	} else {
		c.recent.MoveToBack(r.node)
	}
	c.bytes += r.sizeBytes() - before
	for c.bytes > maxReplayCacheBytes {
		c.remove(c.recent.Front().Value.(*sessionReplay))
	}
}

func (c *streamReplayCache) remove(r *sessionReplay) {
	if r.node == nil {
		return
	}
	c.bytes -= r.sizeBytes()
	c.recent.Remove(r.node)
	last := r.slots[(r.head+r.count-1)%len(r.slots)].event.Seq
	*r = sessionReplay{evictedSeq: last}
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

func (st *sessionStreamState) lookupLiveItemLocked(turnID, itemID string) *liveStreamItem {
	if itemID == "" {
		return nil
	}
	if li := st.liveItems[streamItemMapKey(turnID, itemID)]; li != nil {
		return li
	}
	if turnID != "" {
		return st.liveItems[streamItemMapKey("", itemID)]
	}
	return nil
}

const liveTextTruncationMarker = "\n…"

// appendLiveText keeps published strings immutable as the builder grows. On
// overflow it applies truncateUTF8Bytes' cut and trim to the two inputs without
// first joining them. Reusing a previous prefix also keeps saturated items cheap.
func appendLiveText(dst *string, buf *strings.Builder, delta string, maxBytes int) {
	prefix := *dst
	marker := ""
	if maxBytes > 0 && len(delta) > maxBytes-len(prefix) {
		cut := maxBytes
		for cut > 0 {
			var next byte
			if cut < len(prefix) {
				next = prefix[cut]
			} else {
				next = delta[cut-len(prefix)]
			}
			if utf8.RuneStart(next) {
				break
			}
			cut--
		}
		delta = strings.TrimRight(delta[:max(0, cut-len(prefix))], " \t\r\n")
		if delta == "" {
			prefix = strings.TrimRight(prefix[:min(cut, len(prefix))], " \t\r\n")
		}
		marker = liveTextTruncationMarker
	}
	if delta == "" && marker == "" {
		return
	}

	// A trim can restore a shorter view of the builder, for example after a
	// reasoning paragraph separator temporarily took a summary over its limit.
	buffered := buf.String()
	if buf.Len() == 0 {
		buffered = *dst
	}
	if len(buffered) > len(prefix) {
		if rest, ok := strings.CutPrefix(buffered[len(prefix):], delta); ok && strings.HasPrefix(rest, marker) {
			*dst = buffered[:len(prefix)+len(delta)+len(marker)]
			return
		}
		buf.Reset()
	}
	if buf.Len() == 0 {
		if prefix == "" && marker == "" {
			*dst = delta
			return
		}
		buf.Grow(len(prefix) + len(delta) + len(marker))
		buf.WriteString(prefix)
	}
	buf.WriteString(delta)
	buf.WriteString(marker)
	*dst = buf.String()
}

func (li *liveStreamItem) replaceItem(item agentproto.TurnItem) {
	li.text.Reset()
	li.summary.Reset()
	li.thoughtText.Reset()
	li.item = item
}

func (st *sessionStreamState) noteLiveEventWithOutputLocked(ev agentproto.SessionEvent, cmdOutput *CommandOutputHub) {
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
			// A restricted answer stays text-less even if a late delta follows its completion.
			if agentproto.IsRestrictedAnswer(li.item) {
				break
			}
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
			appendLiveText(&li.item.Text, &li.text, ev.Delta, maxHydrateItemTextBytes)
		}
	case "plan_delta":
		if li := st.upsertLiveItemLocked(turnID, ev.ItemID); li != nil {
			li.item.Kind = "plan"
			if li.item.Source == "" {
				li.item.Source = "proposed"
			}
			appendLiveText(&li.item.Text, &li.text, ev.Delta, maxHydrateItemTextBytes)
		}
	case "reasoning_summary_part":
		if li := st.upsertLiveItemLocked(turnID, ev.ItemID); li != nil {
			li.item.Kind = "thought"
			if li.item.ThoughtSummary != "" && !strings.HasSuffix(li.item.ThoughtSummary, "\n\n") {
				appendLiveText(&li.item.ThoughtSummary, &li.summary, "\n\n", 0)
			}
		}
	case "reasoning_summary_delta":
		if li := st.upsertLiveItemLocked(turnID, ev.ItemID); li != nil {
			li.item.Kind = "thought"
			appendLiveText(&li.item.ThoughtSummary, &li.summary, ev.Delta, maxHydrateItemTextBytes)
		}
	case "reasoning_text_delta":
		if li := st.upsertLiveItemLocked(turnID, ev.ItemID); li != nil {
			li.item.Kind = "thought"
			appendLiveText(&li.item.ThoughtText, &li.thoughtText, ev.Delta, maxHydrateItemTextBytes)
		}
	case "command_output_delta":
		if li := st.lookupLiveCommandItemLocked(ev, turnID); li != nil {
			if li.item.Kind == "" {
				li.item.Kind = "command"
			}
			li.item.Output = cmdOutput.Append(ev.SessionID, ev.ItemID, li.item.Output, ev.Delta)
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
					li.replaceItem(cloneTurnItem(planCopy))
				}
			}
		}
	case "item_completed":
		st.noteLiveItemCompletedLocked(ev, turnID)
		cmdOutput.ClearItem(ev.SessionID, ev.ItemID)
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
	next := cloneTurnItem(*ev.Item)
	if next.StartedAtMs <= 0 {
		if prev.StartedAtMs > 0 {
			next.StartedAtMs = prev.StartedAtMs
		} else {
			next.StartedAtMs = time.Now().UnixMilli()
		}
	}
	if agentproto.IsRestrictedAnswer(next) {
		li.replaceItem(next)
		return
	}
	if next.Text == "" {
		next.Text = prev.Text
	}
	if next.ThoughtSummary == "" {
		next.ThoughtSummary = prev.ThoughtSummary
	}
	if next.ThoughtText == "" {
		next.ThoughtText = prev.ThoughtText
	}
	if next.Output == "" {
		next.Output = prev.Output
	}
	li.replaceItem(next)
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
	// A restricted answer must not inherit the text streamed before moderation restricted it.
	if agentproto.IsRestrictedAnswer(next) {
		li.replaceItem(next)
		return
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
	li.replaceItem(next)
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

func (s *Service) pruneLiveStreamTurnItems(sessionID, turnID, status string, promptDropped bool, discardSteerIDs, discardItemIDs []string) {
	if s == nil || sessionID == "" {
		return
	}
	discard := make(map[string]bool, len(discardSteerIDs)+len(discardItemIDs))
	for _, id := range discardSteerIDs {
		if clean := strings.TrimSpace(id); clean != "" {
			discard[clean] = true
		}
	}
	for _, id := range discardItemIDs {
		if clean := strings.TrimSpace(id); clean != "" {
			discard[clean] = true
		}
	}
	turnStatus := strings.ToLower(strings.TrimSpace(status))
	isAbort := turnStatus == "interrupted" || turnStatus == "failed" || turnStatus == "error"
	if !promptDropped && len(discard) == 0 && !isAbort {
		return
	}
	s.streams.streamMu.Lock()
	defer s.streams.streamMu.Unlock()
	st := s.streams.streamBySession[sessionID]
	if st == nil {
		return
	}
	prefix := turnID + "\x00"
	kept := st.liveOrder[:0]
	for _, k := range st.liveOrder {
		if turnID != "" && !strings.HasPrefix(k, prefix) {
			kept = append(kept, k)
			continue
		}
		li := st.liveItems[k]
		if li != nil {
			if discard[li.item.ID] || (promptDropped && li.item.Kind == "user" && li.item.Phase != "steer") {
				if s.batcher != nil {
					s.batcher.DiscardItem(sessionID, turnID, li.item.ID)
				}
				s.streams.cmdOutput.ClearItem(sessionID, li.item.ID)
				delete(st.liveItems, k)
				continue
			}
			if isAbort && li.item.Kind == "plan" && (li.item.Status == "" || li.item.Status == "running" || li.item.Status == "inProgress") {
				li.item.Status = turnStatus
			}
		}
		kept = append(kept, k)
	}
	st.liveOrder = kept
	if isAbort && turnID != "" {
		if plan, ok := st.turnPlans[turnID]; ok && (plan.Status == "" || plan.Status == "running" || plan.Status == "inProgress") {
			plan.Status = turnStatus
			st.turnPlans[turnID] = plan
		}
	}
}

func (s *Service) deliverShownEvent(ev agentproto.SessionEvent) {
	if ev.Type == "turn_completed" && ev.CompletedAtMs <= 0 {
		ev.CompletedAtMs = time.Now().UnixMilli()
	}
	switch ev.Type {
	case "queue_updated", "queued_turn_dispatched", "queued_turn_failed":
		// Snapshot at delivery so a delayed event cannot publish order from
		// before a concurrent reorder or automatic dispatch.
		ev.QueuedTurns = s.QueuedTurns(ev.SessionID)
	case "system_events_updated":
		ev.PendingSystemEvents = s.PendingSystemEvents(ev.SessionID)
	case "compacted":
		s.forgetBotTold(ev.SessionID)
	}
	if ev.Item != nil && ev.Item.Kind == "user" {
		s.DecorateTurnItemAttribution(ev.SessionID, ev.TurnID, ev.Item)
		if ev.Item.Kind == agentproto.TurnItemKindNotification {
			ev.Status = ev.Item.Kind
			ev.Text = ev.Item.Text
			ev.Phase = ev.Item.Phase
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
	if ev.Item != nil && (len(ev.Item.Text) > maxHydrateItemTextBytes || len(ev.Item.ThoughtText) > maxHydrateItemTextBytes || len(ev.Item.Output) > maxItemOutputBytes) {
		itemCopy := cloneTurnItem(*ev.Item)
		if len(itemCopy.Text) > maxHydrateItemTextBytes {
			itemCopy.Text = truncateUTF8Bytes(itemCopy.Text, maxHydrateItemTextBytes)
		}
		if len(itemCopy.ThoughtText) > maxHydrateItemTextBytes {
			itemCopy.ThoughtText = truncateUTF8Bytes(itemCopy.ThoughtText, maxHydrateItemTextBytes)
		}
		if len(itemCopy.Output) > maxItemOutputBytes {
			itemCopy.Output = truncateHeadTailUTF8Bytes(itemCopy.Output, maxItemOutputBytes)
		}
		ev.Item = &itemCopy
	}

	if ev.SessionID != "" {
		s.stallMonitor.noteSessionEvent(ev)
		s.streams.streamMu.Lock()
		st := s.ensureSessionStreamLocked(ev.SessionID)
		st.lastSeq++
		ev.Seq = st.lastSeq
		st.noteLiveEventWithOutputLocked(ev, s.streams.cmdOutput)
		s.streams.replay.record(&st.replay, ev)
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
			if st.Count > 0 || st.WakeupPending {
				seen[id] = struct{}{}
			}
		}
	}

	return s.addDriverActiveSessions(s.endingSessionIDs(seen), now)
}

// ActiveTurnCount counts sessions with a running, starting, or queue-draining turn,
// plus sessions with finite detached Antigravity background tasks (or awaiting their
// post-completion wakeup), plus sessions whose end is on its way to the chat that
// waits for it. Callers use it to decide whether restarting the service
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
	r := &st.replay
	if afterSeq > st.lastSeq || afterSeq < r.evictedSeq {
		return nil, st.lastSeq, false
	}
	if afterSeq == st.lastSeq {
		return nil, st.lastSeq, true
	}
	out := make([]agentproto.SessionEvent, st.lastSeq-afterSeq)
	start := r.head + int(afterSeq-r.evictedSeq)
	for i := range out {
		out[i] = cloneSessionEventForReplay(r.slots[(start+i)%len(r.slots)].event)
	}
	return out, st.lastSeq, true
}

func (s *Service) resetSessionLiveStreamBuffers(sessionID string) {
	if sessionID == "" {
		return
	}
	s.streams.streamMu.Lock()
	if st := s.streams.streamBySession[sessionID]; st != nil {
		st.activeTurnID = ""
		clear(st.liveItems)
		st.liveOrder = nil
		clear(st.turnPlans)
		clear(st.reasoningPartIdx)
	}
	s.streams.streamMu.Unlock()
	s.streams.cmdOutput.ClearSession(sessionID)
}

func (s *Service) clearSessionStreamState(sessionID string) {
	if sessionID == "" {
		return
	}
	s.streams.streamMu.Lock()
	if st := s.streams.streamBySession[sessionID]; st != nil {
		s.streams.replay.remove(&st.replay)
		delete(s.streams.streamBySession, sessionID)
	}
	s.streams.streamMu.Unlock()
	s.streams.cmdOutput.ClearSession(sessionID)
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
