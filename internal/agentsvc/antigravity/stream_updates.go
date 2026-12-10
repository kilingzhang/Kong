//go:build !ios && !android

package antigravity

import (
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

var agyConversationUUIDRe = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// antigravityChildToolSessionID detects `agy acp` forwarded child-session tool call IDs
// (`<childConversationUuid>:<toolCallId>`) distinct from rootSessionID (#46160).
func antigravityChildToolSessionID(toolCallID, rootSessionID string) (string, bool) {
	prefix, suffix, ok := strings.Cut(toolCallID, ":")
	if !ok || prefix == "" || strings.TrimSpace(suffix) == "" {
		return "", false
	}
	if !agyConversationUUIDRe.MatchString(prefix) {
		return "", false
	}
	if strings.EqualFold(prefix, strings.TrimSpace(rootSessionID)) {
		return "", false
	}
	return prefix, true
}

func isAntigravityForwardedChildToolUpdate(raw json.RawMessage, rootSessionID string) bool {
	var head struct {
		ToolCallID string `json:"toolCallId"`
	}
	if json.Unmarshal(raw, &head) != nil {
		return false
	}
	_, ok := antigravityChildToolSessionID(head.ToolCallID, rootSessionID)
	return ok
}

func (d *Driver) handleAntigravitySessionUpdate(notif agySessionNotification) {
	var base struct {
		SessionUpdate string `json:"sessionUpdate"`
	}
	if json.Unmarshal(notif.Update, &base) != nil || base.SessionUpdate == "" {
		return
	}

	d.agy.rt.mu.Lock()
	activeTurn := d.agy.rt.activeTurns[notif.SessionID]
	isLoading := d.agy.rt.loadingSessions[notif.SessionID] > 0
	if activeTurn != nil {
		activeTurn.touchActivity()
	}
	d.agy.rt.mu.Unlock()

	if d.handleAntigravityOutOfBandSessionUpdate(notif, base.SessionUpdate, isLoading) {
		return
	}
	if isLoading {
		return
	}
	d.waitAntigravityTurnFinish(notif.SessionID)

	if base.SessionUpdate == "tool_call" || base.SessionUpdate == "tool_call_update" {
		if d.handleAntigravityDetachedToolUpdate(notif.SessionID, notif.Update) {
			return
		}
	}

	d.agy.rt.mu.Lock()
	ts := d.agy.rt.activeTurns[notif.SessionID]
	d.agy.rt.mu.Unlock()
	if ts == nil {
		if !d.shouldOpenAntigravityOutOfTurn(notif.SessionID, base.SessionUpdate, notif.Update) {
			return
		}
		ts = d.ensureAntigravityOutOfTurnState(notif.SessionID)
		if ts == nil {
			return
		}
	}
	ts.touchActivity()
	if ts.silentCollector != nil {
		if base.SessionUpdate == "agent_message_chunk" {
			var chunk struct {
				Content struct {
					Text string `json:"text"`
				} `json:"content"`
			}
			if json.Unmarshal(notif.Update, &chunk) == nil && chunk.Content.Text != "" {
				ts.silentCollector(chunk.Content.Text)
			}
		}
		return
	}

	switch base.SessionUpdate {
	case "agent_thought_chunk":
		d.handleAntigravityThoughtChunk(ts, notif.Update)
	case "agent_message_chunk":
		d.handleAntigravityMessageChunk(ts, notif.Update)
	case "plan":
		var pl struct {
			Entries []agyPlanEntry `json:"entries"`
		}
		if json.Unmarshal(notif.Update, &pl) == nil && len(pl.Entries) > 0 {
			d.applyAntigravityPlanEntries(ts, pl.Entries)
		}
	case "tool_call", "tool_call_update":
		d.handleAntigravityToolUpdate(ts, notif.Update)
	case "usage_update":
		var u struct {
			Used int64 `json:"used"`
			Size int64 `json:"size"`
		}
		if json.Unmarshal(notif.Update, &u) == nil && (u.Used > 0 || u.Size > 0) {
			d.applyAntigravityUsageUpdate(ts, u.Used, u.Size)
		}
		d.reconcileAntigravityMidTurnSubagents(ts)
	}

	if ts.isOutOfTurn {
		ts.mu.Lock()
		switch base.SessionUpdate {
		case "agent_thought_chunk":
			ts.sawAssistantAfterTool = false
			ts.sawUsageAfterAssistant = false
		case "tool_call", "tool_call_update":
			if !isAntigravityForwardedChildToolUpdate(notif.Update, notif.SessionID) {
				ts.sawAssistantAfterTool = false
				ts.sawUsageAfterAssistant = false
			}
		case "agent_message_chunk":
			ts.sawAssistantAfterTool = true
		case "usage_update":
			if ts.sawAssistantAfterTool {
				ts.sawUsageAfterAssistant = true
			}
		}
		ts.mu.Unlock()
		ts.signalOutOfTurn()
	}
}

func (d *Driver) markAntigravitySessionCompacted(threadID, compactionID string) {
	if strings.TrimSpace(threadID) == "" {
		return
	}
	d.agy.rt.mu.Lock()
	defer d.agy.rt.mu.Unlock()
	if d.agy.rt.loadedSessions == nil {
		d.agy.rt.loadedSessions = make(map[string]agyLoadedSessionMeta)
	}
	meta := d.agy.rt.loadedSessions[threadID]
	if compactionID != "" {
		if meta.completedCompactions == nil {
			meta.completedCompactions = make(map[string]bool)
		}
		if meta.completedCompactions[compactionID] {
			return
		}
		meta.completedCompactions[compactionID] = true
	}
	meta.compactionSeq++
	d.agy.rt.loadedSessions[threadID] = meta
}

func (d *Driver) handleAntigravityCompactionItem(ts *agyActiveTurnState, compactionID, status, delta string) {
	if ts == nil {
		return
	}
	itemID := "acp-compaction:" + agentsvc.FirstNonEmptyString(compactionID, ts.turnID)

	ts.mu.Lock()
	var preClose *agentproto.SessionEvent
	if ev, ok := d.closeOpenAntigravityStreamItemLocked(ts); ok {
		preClose = &ev
	}
	idx := -1
	for i := range ts.items {
		if ts.items[i].ID == itemID {
			idx = i
			break
		}
	}
	isNew := idx < 0
	var ti agentproto.TurnItem
	if isNew {
		ti = agentproto.TurnItem{
			ID:          itemID,
			Kind:        "compaction",
			Status:      "running",
			StartedAtMs: time.Now().UnixMilli(),
		}
	} else {
		ti = agentsvc.CloneTurnItem(ts.items[idx])
	}
	if delta != "" {
		if ti.Text == "" {
			ti.Text = agentsvc.TruncateUTF8Bytes(delta, agentsvc.MaxHydrateItemTextBytes())
		} else {
			ti.Text = agentsvc.TruncateUTF8Bytes(ti.Text+delta, agentsvc.MaxHydrateItemTextBytes())
		}
	}
	switch status {
	case "completed":
		ti.Status = "completed"
		nowMs := time.Now().UnixMilli()
		if ti.CompletedAtMs <= 0 {
			ti.CompletedAtMs = nowMs
		}
		if ti.DurationMs <= 0 && ti.StartedAtMs > 0 && ti.CompletedAtMs > ti.StartedAtMs {
			ti.DurationMs = ti.CompletedAtMs - ti.StartedAtMs
		}
	case "failed":
		ti.Status = "failed"
		nowMs := time.Now().UnixMilli()
		if ti.CompletedAtMs <= 0 {
			ti.CompletedAtMs = nowMs
		}
		if ti.DurationMs <= 0 && ti.StartedAtMs > 0 && ti.CompletedAtMs > ti.StartedAtMs {
			ti.DurationMs = ti.CompletedAtMs - ti.StartedAtMs
		}
	default:
		if ti.Status == "" {
			ti.Status = "running"
		}
	}
	if isNew {
		ts.items = append(ts.items, ti)
	} else {
		ts.items[idx] = ti
	}
	ts.mu.Unlock()

	if preClose != nil {
		d.svc.FlushItem(ts.sessionID, ts.turnID, preClose.ItemID)
		d.svc.EmitSessionEvent(*preClose)
	}

	cp := agentsvc.CloneTurnItem(ti)
	settled := cp.Status == "completed" || cp.Status == "failed"
	if isNew || (!settled && delta != "") {
		d.svc.EmitSessionEvent(agentproto.SessionEvent{
			Type:      "item_started",
			SessionID: ts.sessionID,
			ThreadID:  ts.threadID,
			TurnID:    ts.turnID,
			ItemID:    cp.ID,
			Status:    "compaction",
			Text:      cp.Text,
			Item:      &cp,
		})
	}
	if settled {
		cpDone := agentsvc.CloneTurnItem(ti)
		d.svc.EmitSessionEvent(agentproto.SessionEvent{
			Type:      "item_completed",
			SessionID: ts.sessionID,
			ThreadID:  ts.threadID,
			TurnID:    ts.turnID,
			ItemID:    cpDone.ID,
			Status:    "compaction",
			Text:      cpDone.Text,
			Item:      &cpDone,
		})
		if cpDone.Status == "completed" {
			d.svc.ObserveStep(context.Background(), ts.sessionID, agentsvc.StepEvent{
				TurnID: ts.turnID,
				ItemID: cpDone.ID,
				Kind:   agentsvc.StepKindCompaction,
			})
		}
	}
}

type agyRawToolUpdate struct {
	SessionUpdate string          `json:"sessionUpdate"`
	ToolCallID    string          `json:"toolCallId"`
	Title         *string         `json:"title,omitempty"`
	Kind          *string         `json:"kind,omitempty"`
	Status        *string         `json:"status,omitempty"`
	RawInput      json.RawMessage `json:"rawInput,omitempty"`
	RawOutput     json.RawMessage `json:"rawOutput,omitempty"`
	Content       json.RawMessage `json:"content,omitempty"`
	Locations     []struct {
		Path string `json:"path"`
		Line *int   `json:"line,omitempty"`
	} `json:"locations,omitempty"`
	Meta map[string]any `json:"_meta,omitempty"`
}

func formatAntigravityPlanLines(entries []agyPlanEntry) string {
	var lines []string
	for _, e := range entries {
		c := strings.TrimSpace(e.Content)
		if c == "" {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(e.Status)) {
		case "cancelled", "canceled", "skipped":
			continue
		case "completed", "done":
			lines = append(lines, "- [x] "+c)
		case "in_progress", "inprogress", "running":
			lines = append(lines, "- [-] "+c)
		default:
			lines = append(lines, "- [ ] "+c)
		}
	}
	return strings.Join(lines, "\n")
}

func (d *Driver) applyAntigravityPlanEntries(ts *agyActiveTurnState, entries []agyPlanEntry) {
	if ts == nil || len(entries) == 0 {
		return
	}
	planText := formatAntigravityPlanLines(entries)
	if planText == "" {
		return
	}
	planID := ts.turnID + "-plan"
	planStatus := "completed"

	ts.mu.Lock()
	var preClose *agentproto.SessionEvent
	if ev, ok := d.closeOpenAntigravityStreamItemLocked(ts); ok {
		preClose = &ev
	}
	planIdx := -1
	for i := range ts.items {
		if ts.items[i].ID == planID {
			planIdx = i
			break
		}
	}
	ti := agentproto.TurnItem{
		ID:     planID,
		Kind:   "plan",
		Source: "checklist",
		Text:   planText,
		Status: planStatus,
	}
	if planIdx < 0 {
		ts.items = append(ts.items, ti)
	} else {
		ts.items[planIdx] = ti
	}
	ts.mu.Unlock()

	if preClose != nil {
		d.svc.FlushItem(ts.sessionID, ts.turnID, preClose.ItemID)
		d.svc.EmitSessionEvent(*preClose)
	}
	cp := agentsvc.CloneTurnItem(ti)
	d.svc.EmitSessionEvent(agentproto.SessionEvent{
		Type:      "turn_plan_updated",
		SessionID: ts.sessionID,
		ThreadID:  ts.threadID,
		TurnID:    ts.turnID,
		ItemID:    cp.ID,
		Status:    cp.Status,
		Text:      cp.Text,
		Item:      &cp,
	})
}

func (d *Driver) handleAntigravityToolUpdate(ts *agyActiveTurnState, raw json.RawMessage) {
	var u agyRawToolUpdate
	if json.Unmarshal(raw, &u) != nil || strings.TrimSpace(u.ToolCallID) == "" {
		return
	}
	// Ignore synthetic interaction_ permission questions; those render as Ask Cards via PendingRequestUserInput.
	if strings.HasPrefix(u.ToolCallID, "interaction_") {
		return
	}

	sanitizeAntigravityToolUpdatePayload(&u)

	_, isChildTool := antigravityChildToolSessionID(u.ToolCallID, ts.threadID)
	if !isChildTool && d.handleAntigravityUpdateStepsPlanUpdate(ts, u) {
		return
	}

	ts.mu.Lock()
	var preClose *agentproto.SessionEvent
	// Forwarded background child tool updates (<childUUID>:<toolCallId>) must not split
	// the parent session's active streaming Markdown or reasoning segment (#46160).
	if !isChildTool {
		if ev, ok := d.closeOpenAntigravityStreamItemLocked(ts); ok {
			preClose = &ev
		}
	}

	idx, exists := ts.toolIdxByID[u.ToolCallID]
	var prev agentproto.TurnItem
	if exists && idx >= 0 && idx < len(ts.items) {
		prev = ts.items[idx]
	} else {
		d.svc.MarkThoughtStarted(ts.sessionID, ts.turnID, u.ToolCallID)
		prev = agentproto.TurnItem{
			ID:          u.ToolCallID,
			Kind:        "command",
			Status:      "running",
			StartedAtMs: time.Now().UnixMilli(),
		}
	}
	if extractAntigravityToolIsDaemon(u.RawInput) {
		if ts.toolIsDaemonByID == nil {
			ts.toolIsDaemonByID = make(map[string]bool)
		}
		ts.toolIsDaemonByID[u.ToolCallID] = true
	}
	var cachedEdit *agyCachedEditDiff
	if ts.editPatchCache != nil {
		if ce, ok := ts.editPatchCache[u.ToolCallID]; ok {
			cp := ce
			cachedEdit = &cp
		}
	}

	merged, diffText, newCachedEdit := mergeAntigravityToolItemWithEditCache(prev, u, ts.projectRoot, cachedEdit)
	if newCachedEdit != nil {
		if ts.editPatchCache == nil {
			ts.editPatchCache = make(map[string]agyCachedEditDiff)
		}
		ts.editPatchCache[u.ToolCallID] = *newCachedEdit
	}
	alreadyRepaired := ts.repairedClientReadIDs[u.ToolCallID]
	repairSubagentClientReadStatusLocked(ts, u, &merged)
	settled := merged.Status == "completed" || merged.Status == "failed" || merged.Status == "declined" || merged.Status == "interrupted"
	if settled {
		removeOpenClientReadLocked(ts, u.ToolCallID)
	} else if isClientViewFileToolUpdate(u) {
		if cand := extractClientViewFilePath(u); cand != "" {
			upsertOpenClientReadLocked(ts, u.ToolCallID, filepath.Clean(cand))
		}
	}
	if settled && merged.DurationMs <= 0 {
		merged.DurationMs = d.svc.TakeThoughtDurationMs(ts.sessionID, ts.turnID, merged.ID)
	}
	if !exists {
		idx = len(ts.items)
		ts.toolIdxByID[u.ToolCallID] = idx
		ts.items = append(ts.items, merged)
	} else {
		ts.items[idx] = merged
	}
	if diffText != "" && settled && merged.Status == "completed" {
		var withDiff []agentproto.FileChangeMeta
		for _, ch := range merged.Changes {
			if strings.TrimSpace(ch.Diff) != "" {
				withDiff = append(withDiff, ch)
			}
		}
		ts.cumulativeDiff.Record(withDiff)
	}
	cumDiffAll := ts.cumulativeDiff.Render()
	ts.mu.Unlock()

	if alreadyRepaired && prev.Status == "completed" && merged.Status == "completed" {
		return
	}

	if preClose != nil {
		d.svc.FlushItem(ts.sessionID, ts.turnID, preClose.ItemID)
		d.svc.EmitSessionEvent(*preClose)
	}

	if merged.Kind == "file_change" && len(merged.Changes) > 0 {
		d.svc.SetLiveFileChanges(ts.sessionID, ts.turnID, merged.ID, merged.Changes)
	}
	if !isChildTool {
		d.reconcileAntigravityLiveSubagentUpdate(ts, idx, &merged, &settled)
	}

	cp := agentsvc.CloneTurnItem(merged)
	d.emitAntigravityToolUpdateEvents(ts, prev, cp, exists, settled)

	if cumDiffAll != "" {
		if capped, changed := d.svc.SetSessionTurnDiff(ts.sessionID, cumDiffAll); changed {
			d.svc.EmitSessionEvent(agentproto.SessionEvent{
				Type:      "turn_diff_updated",
				SessionID: ts.sessionID,
				ThreadID:  ts.threadID,
				TurnID:    ts.turnID,
				Text:      capped,
			})
		}
	}
}

// reconcileAntigravityMidTurnSubagents checks active async subagent items whenever a reply
// segment ends (usage_update) so children that already reported back, went idle, errored, or were
// killed stop showing as running mid-turn (#44099, #45102, #45769).
func (d *Driver) reconcileAntigravityMidTurnSubagents(ts *agyActiveTurnState) {
	if ts == nil || ts.dbPath == "" {
		return
	}
	ts.mu.Lock()
	var activeIdxs []int
	for i := range ts.items {
		it := ts.items[i]
		if it.Kind == "subagent" && hasAntigravityAsyncChildThreads(it) && (it.Status == "running" || it.Status == "inProgress" || it.Status == "pending") {
			activeIdxs = append(activeIdxs, i)
		}
	}
	ts.mu.Unlock()
	if len(activeIdxs) == 0 {
		return
	}
	swarmMembers, _ := InspectAntigravitySwarmMembers(ts.dbPath)
	inboxReports := InspectAntigravityParentInboxReports(ts.dbPath)
	nowMs := time.Now().UnixMilli()

	var events []agentproto.SessionEvent
	anyIndexDirty := false
	ts.mu.Lock()
	for _, idx := range activeIdxs {
		if idx < 0 || idx >= len(ts.items) {
			continue
		}
		it := &ts.items[idx]
		itemChanged := false
		for j := range it.Subagents {
			sub := &it.Subagents[j]
			if agentproto.IsSubagentSettledStatus(sub.Status) {
				continue
			}
			childID := strings.TrimSpace(sub.ThreadID)
			if childID == "" {
				continue
			}
			childDB := antigravitySiblingDBPath(ts.dbPath, childID)
			if strings.TrimSpace(sub.Model) == "" && childDB != "" {
				if execModel := ReadAntigravityExecutedModel(childDB); execModel != "" {
					sub.Model = execModel
					itemChanged = true
				}
			}
			var settledStatus string
			if settledSwarm, swarmSt := applyAntigravitySwarmMemberSettlement(swarmMembers, sub, nowMs); settledSwarm {
				settledStatus = swarmSt
			} else if rep, ok := inboxReports[childID]; ok && rep.Reported {
				if rep.Errored {
					settledStatus = agentproto.SubagentStatusFailed
				} else {
					settledStatus = agentproto.SubagentStatusCompleted
				}
			} else if st := inspectAntigravityConversationStateFn(childDB, -1); st.Known && !st.Busy {
				settledStatus = antigravitySettledSubagentStatus(st)
			}
			if settledStatus == "" {
				continue
			}
			if d.settleAntigravitySubagentEntry(sub, childID, settledStatus, nowMs, true, false) {
				itemChanged = true
			}
			if _, changed := d.upsertAntigravityChildSubagentSession(ts.sessionID, ts.threadID, ts.turnID, ts.startedAtMs, sub); changed {
				anyIndexDirty = true
			}
		}
		if !itemChanged {
			continue
		}
		aggStatus, anyActive, _ := computeAggregateAntigravitySubagentStatus(it.Subagents)
		it.Status = aggStatus
		if !anyActive && it.CompletedAtMs <= 0 {
			it.CompletedAtMs = nowMs
			if it.DurationMs <= 0 && it.StartedAtMs > 0 && nowMs > it.StartedAtMs {
				it.DurationMs = nowMs - it.StartedAtMs
			}
		}
		cp := agentsvc.CloneTurnItem(*it)
		events = append(events, agentproto.SessionEvent{
			Type:       "subagent_updated",
			SessionID:  ts.sessionID,
			ThreadID:   ts.threadID,
			TurnID:     ts.turnID,
			ItemID:     cp.ID,
			Status:     cp.Status,
			Text:       cp.Text,
			DurationMs: cp.DurationMs,
			Item:       &cp,
		})
	}
	ts.mu.Unlock()
	for _, ev := range events {
		d.svc.EmitSessionEvent(ev)
	}
	if anyIndexDirty {
		d.svc.NotifyIndexChanged(d.svc.Store().BumpRuntimeRevisionSnapshot())
	}
}

func sanitizeAntigravityToolUpdatePayload(u *agyRawToolUpdate) {
	// Sanitize unbounded tool payloads (strip base64 images, duplicate formatted_output, bound text/nodes).
	if u.Title != nil {
		bounded := boundAntigravityToolText(*u.Title, agyToolTextLimit)
		u.Title = &bounded
	}
	if len(u.RawInput) > 0 {
		rawInOrig := u.RawInput
		u.RawInput = preserveAntigravityRawInputPaths(rawInOrig, sanitizeAntigravityJSONPayload(rawInOrig, agyPayloadTextBudget))
	}
	if len(u.RawOutput) > 0 {
		u.RawOutput = sanitizeAntigravityJSONPayload(u.RawOutput, agyPayloadTextBudget)
	}
	if len(u.Content) > 0 {
		u.Content = sanitizeAntigravityContentWithPathSentinel(u.Content, 32_000)
	}
	if len(u.Meta) > 0 {
		u.Meta = sanitizeAntigravityMetaMap(u.Meta)
	}
}

func (d *Driver) reconcileAntigravityLiveSubagentUpdate(ts *agyActiveTurnState, idx int, merged *agentproto.TurnItem, settled *bool) {
	if merged.Kind == "subagent" && merged.Status == "completed" && !hasAntigravityAsyncChildThreads(*merged) && ts.dbPath != "" {
		// Real agy 1.5+ ACP tool_call_update for Run invoke_subagent omits rawOutput/content
		// and reports status="completed" immediately after launching the async child conversation.
		// Resolve the launched child conversation from the trajectory DB right away so the card
		// stays running with real role/title and registers its live child session during the turn.
		used := make(map[string]bool)
		ts.mu.Lock()
		for _, existing := range ts.items {
			for _, sub := range existing.Subagents {
				if tid := strings.TrimSpace(sub.ThreadID); tid != "" {
					used[tid] = true
				}
			}
		}
		ts.mu.Unlock()
		if launches := inspectAntigravityAllSubagentLaunches(ts.dbPath, ts.preStepIdx, []string{merged.ID}); len(launches) > 0 {
			if d.reconcileAntigravitySubagentFromDB(ts.dbPath, ts.startedAtMs, merged, launches, used) {
				*settled = false
			}
			if hasAntigravityAsyncChildThreads(*merged) {
				ts.mu.Lock()
				if idx >= 0 && idx < len(ts.items) && ts.items[idx].ID == merged.ID {
					ts.items[idx] = agentsvc.CloneTurnItem(*merged)
				}
				ts.mu.Unlock()
			}
		}
	}
	if merged.Kind == "subagent" && hasAntigravityAsyncChildThreads(*merged) {
		created, changed := d.syncAntigravitySubagentSessions(ts.sessionID, ts.threadID, ts.turnID, ts.startedAtMs, merged)
		if changed {
			ts.mu.Lock()
			if idx >= 0 && idx < len(ts.items) && ts.items[idx].ID == merged.ID {
				ts.items[idx] = agentsvc.CloneTurnItem(*merged)
			}
			ts.mu.Unlock()
		}
		if created {
			d.svc.NotifyIndexChanged(d.svc.Store().BumpRuntimeRevisionSnapshot())
		}
	}
}

func (d *Driver) emitAntigravityToolUpdateEvents(ts *agyActiveTurnState, prev, cp agentproto.TurnItem, exists, settled bool) {
	if !exists {
		d.svc.RecordResourceSessionEvent(agentproto.EngineAntigravity, agentproto.SessionEvent{
			Type: "item_started", SessionID: ts.sessionID, TurnID: ts.turnID, Item: &cp,
		})
	}
	if settled {
		d.svc.RecordResourceSessionEvent(agentproto.EngineAntigravity, agentproto.SessionEvent{
			Type: "item_completed", SessionID: ts.sessionID, TurnID: ts.turnID, Item: &cp,
		})
	}
	switch {
	case cp.Kind == "subagent":
		d.svc.EmitSessionEvent(agentproto.SessionEvent{
			Type:       "subagent_updated",
			SessionID:  ts.sessionID,
			ThreadID:   ts.threadID,
			TurnID:     ts.turnID,
			ItemID:     cp.ID,
			Status:     cp.Status,
			Text:       cp.Text,
			DurationMs: cp.DurationMs,
			Item:       &cp,
		})
	case !exists:
		d.svc.EmitSessionEvent(agentproto.SessionEvent{
			Type:       "item_started",
			SessionID:  ts.sessionID,
			ThreadID:   ts.threadID,
			TurnID:     ts.turnID,
			ItemID:     cp.ID,
			Status:     cp.Kind,
			Text:       cp.Text,
			DurationMs: cp.DurationMs,
			Item:       &cp,
		})
		if settled {
			cpDone := agentsvc.CloneTurnItem(cp)
			d.svc.EmitSessionEvent(agentproto.SessionEvent{
				Type:       "item_completed",
				SessionID:  ts.sessionID,
				ThreadID:   ts.threadID,
				TurnID:     ts.turnID,
				ItemID:     cpDone.ID,
				Status:     cpDone.Kind,
				Text:       cpDone.Text,
				DurationMs: cpDone.DurationMs,
				Item:       &cpDone,
			})
		}
	case settled:
		if cp.Kind == "file_change" {
			d.svc.DeleteLiveFileChanges(ts.sessionID, ts.turnID, cp.ID)
		}
		d.svc.EmitSessionEvent(agentproto.SessionEvent{
			Type:       "item_completed",
			SessionID:  ts.sessionID,
			ThreadID:   ts.threadID,
			TurnID:     ts.turnID,
			ItemID:     cp.ID,
			Status:     cp.Kind,
			Text:       cp.Text,
			DurationMs: cp.DurationMs,
			Item:       &cp,
		})
	default:
		if cp.Kind == "file_change" {
			d.svc.EmitSessionEvent(agentproto.SessionEvent{
				Type:      "file_change_updated",
				SessionID: ts.sessionID,
				ThreadID:  ts.threadID,
				TurnID:    ts.turnID,
				ItemID:    cp.ID,
				Item:      &cp,
			})
		} else if cp.Kind == "command" && len(cp.Output) > len(prev.Output) && strings.HasPrefix(cp.Output, prev.Output) {
			d.svc.EmitSessionEvent(agentproto.SessionEvent{
				Type:      "command_output_delta",
				SessionID: ts.sessionID,
				ThreadID:  ts.threadID,
				TurnID:    ts.turnID,
				ItemID:    cp.ID,
				Delta:     cp.Output[len(prev.Output):],
			})
		} else if cp.Kind == "mcp_tool" && cp.Text != "" && cp.Text != prev.Text {
			d.svc.EmitSessionEvent(agentproto.SessionEvent{
				Type:      "mcp_progress",
				SessionID: ts.sessionID,
				ThreadID:  ts.threadID,
				TurnID:    ts.turnID,
				ItemID:    cp.ID,
				Text:      cp.Text,
			})
		} else {
			d.svc.EmitSessionEvent(agentproto.SessionEvent{
				Type:      "item_started",
				SessionID: ts.sessionID,
				ThreadID:  ts.threadID,
				TurnID:    ts.turnID,
				ItemID:    cp.ID,
				Status:    cp.Kind,
				Text:      cp.Text,
				Item:      &cp,
			})
		}
	}

	if settled {
		switch cp.Kind {
		case "command":
			stderrTail := ""
			if cp.Status == "failed" || (cp.ExitCode != nil && *cp.ExitCode != 0) {
				stderrTail = agentsvc.CapUTF8BytesTail(cp.Output, agentsvc.MaxHandoffCommandTailBytes)
			}
			d.svc.ObserveStep(context.Background(), ts.sessionID, agentsvc.StepEvent{
				TurnID:     ts.turnID,
				ItemID:     cp.ID,
				Kind:       agentsvc.StepKindCommand,
				Command:    cp.Command,
				Cwd:        cp.Cwd,
				ExitCode:   cp.ExitCode,
				Output:     cp.Output,
				StderrTail: stderrTail,
				DurationMs: cp.DurationMs,
			})
		case "file_change":
			d.svc.ObserveStep(context.Background(), ts.sessionID, agentsvc.StepEvent{
				TurnID:  ts.turnID,
				ItemID:  cp.ID,
				Kind:    agentsvc.StepKindFileChange,
				Changes: slices.Clone(cp.Changes),
			})
		case "mcp_tool":
			d.svc.ObserveStep(context.Background(), ts.sessionID, agentsvc.StepEvent{
				TurnID:   ts.turnID,
				ItemID:   cp.ID,
				Kind:     agentsvc.StepKindToolCall,
				ToolName: cp.ToolName,
				Output:   cp.Output,
			})
		default:
			if cp.Kind != "" && cp.Kind != "reasoning" && cp.Kind != "assistant" && cp.Kind != "user" {
				d.svc.ObserveStep(context.Background(), ts.sessionID, agentsvc.StepEvent{
					TurnID:   ts.turnID,
					ItemID:   cp.ID,
					Kind:     agentsvc.StepKindToolCall,
					ToolName: agentsvc.FirstNonEmptyString(cp.ToolName, cp.Kind),
					Output:   cp.Output,
				})
			}
		}
	}
}
