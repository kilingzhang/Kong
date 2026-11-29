//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

func (s *Service) handleAntigravitySessionUpdate(notif agySessionNotification) {
	var base struct {
		SessionUpdate string `json:"sessionUpdate"`
	}
	if json.Unmarshal(notif.Update, &base) != nil || base.SessionUpdate == "" {
		return
	}

	s.agy.rt.mu.Lock()
	activeTurn := s.agy.rt.activeTurns[notif.SessionID]
	isLoading := s.agy.rt.loadingSessions[notif.SessionID] > 0
	if activeTurn != nil {
		activeTurn.touchActivity()
	}
	s.agy.rt.mu.Unlock()

	if s.handleAntigravityOutOfBandSessionUpdate(notif, base.SessionUpdate, isLoading) {
		return
	}
	if isLoading {
		return
	}
	s.waitAntigravityTurnFinish(notif.SessionID)

	if base.SessionUpdate == "tool_call" || base.SessionUpdate == "tool_call_update" {
		if s.handleAntigravityDetachedToolUpdate(notif.SessionID, notif.Update) {
			return
		}
	}

	s.agy.rt.mu.Lock()
	ts := s.agy.rt.activeTurns[notif.SessionID]
	s.agy.rt.mu.Unlock()
	if ts == nil {
		if !s.shouldOpenAntigravityOutOfTurn(notif.SessionID, base.SessionUpdate, notif.Update) {
			return
		}
		ts = s.ensureAntigravityOutOfTurnState(notif.SessionID)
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
		s.handleAntigravityThoughtChunk(ts, notif.Update)
	case "agent_message_chunk":
		s.handleAntigravityMessageChunk(ts, notif.Update)
	case "plan":
		var pl struct {
			Entries []agyPlanEntry `json:"entries"`
		}
		if json.Unmarshal(notif.Update, &pl) == nil && len(pl.Entries) > 0 {
			s.applyAntigravityPlanEntries(ts, pl.Entries)
		}
	case "tool_call", "tool_call_update":
		s.handleAntigravityToolUpdate(ts, notif.Update)
	case "usage_update":
		var u struct {
			Used int64 `json:"used"`
			Size int64 `json:"size"`
		}
		if json.Unmarshal(notif.Update, &u) == nil && (u.Used > 0 || u.Size > 0) {
			s.applyAntigravityUsageUpdate(ts, u.Used, u.Size)
		}
	}

	if ts.isOutOfTurn {
		ts.mu.Lock()
		switch base.SessionUpdate {
		case "agent_thought_chunk", "tool_call", "tool_call_update":
			ts.sawAssistantAfterTool = false
			ts.sawUsageAfterAssistant = false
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

func (s *Service) markAntigravitySessionCompacted(threadID, compactionID string) {
	if strings.TrimSpace(threadID) == "" {
		return
	}
	s.agy.rt.mu.Lock()
	defer s.agy.rt.mu.Unlock()
	if s.agy.rt.loadedSessions == nil {
		s.agy.rt.loadedSessions = make(map[string]agyLoadedSessionMeta)
	}
	meta := s.agy.rt.loadedSessions[threadID]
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
	s.agy.rt.loadedSessions[threadID] = meta
}

func (s *Service) handleAntigravityCompactionItem(ts *agyActiveTurnState, compactionID, status, delta string) {
	if ts == nil {
		return
	}
	itemID := "acp-compaction:" + firstNonEmptyString(compactionID, ts.turnID)

	ts.mu.Lock()
	var preClose *agentproto.SessionEvent
	if ev, ok := s.closeOpenAntigravityStreamItemLocked(ts); ok {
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
		ti = cloneTurnItem(ts.items[idx])
	}
	if delta != "" {
		if ti.Text == "" {
			ti.Text = truncateUTF8Bytes(delta, maxHydrateItemTextBytes)
		} else {
			ti.Text = truncateUTF8Bytes(ti.Text+delta, maxHydrateItemTextBytes)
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
		s.batcher.FlushItem(ts.sessionID, ts.turnID, preClose.ItemID)
		s.emitEvent(*preClose)
	}

	cp := cloneTurnItem(ti)
	settled := cp.Status == "completed" || cp.Status == "failed"
	if isNew || (!settled && delta != "") {
		s.emitEvent(agentproto.SessionEvent{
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
		cpDone := cloneTurnItem(ti)
		s.emitEvent(agentproto.SessionEvent{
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
			s.observeStep(context.Background(), ts.sessionID, StepEvent{
				TurnID: ts.turnID,
				ItemID: cpDone.ID,
				Kind:   StepKindCompaction,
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

func (s *Service) applyAntigravityPlanEntries(ts *agyActiveTurnState, entries []agyPlanEntry) {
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
	if ev, ok := s.closeOpenAntigravityStreamItemLocked(ts); ok {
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
		s.batcher.FlushItem(ts.sessionID, ts.turnID, preClose.ItemID)
		s.emitEvent(*preClose)
	}
	cp := cloneTurnItem(ti)
	s.emitEvent(agentproto.SessionEvent{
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

func (s *Service) handleAntigravityToolUpdate(ts *agyActiveTurnState, raw json.RawMessage) {
	var u agyRawToolUpdate
	if json.Unmarshal(raw, &u) != nil || strings.TrimSpace(u.ToolCallID) == "" {
		return
	}
	// Ignore synthetic interaction_ permission questions; those render as Ask Cards via PendingRequestUserInput.
	if strings.HasPrefix(u.ToolCallID, "interaction_") {
		return
	}

	sanitizeAntigravityToolUpdatePayload(&u)

	if s.handleAntigravityUpdateStepsPlanUpdate(ts, u) {
		return
	}

	ts.mu.Lock()
	var preClose *agentproto.SessionEvent
	if ev, ok := s.closeOpenAntigravityStreamItemLocked(ts); ok {
		preClose = &ev
	}

	idx, exists := ts.toolIdxByID[u.ToolCallID]
	var prev agentproto.TurnItem
	if exists && idx >= 0 && idx < len(ts.items) {
		prev = ts.items[idx]
	} else {
		s.markThoughtStarted(ts.sessionID, ts.turnID, u.ToolCallID)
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
		merged.DurationMs = s.takeThoughtDurationMs(ts.sessionID, ts.turnID, merged.ID)
	}
	if !exists {
		idx = len(ts.items)
		ts.toolIdxByID[u.ToolCallID] = idx
		ts.items = append(ts.items, merged)
	} else {
		ts.items[idx] = merged
	}
	if diffText != "" && settled && merged.Status == "completed" {
		ts.cumulativeDif = append(ts.cumulativeDif, diffText)
	}
	cumDiffAll := strings.Join(ts.cumulativeDif, "\n")
	ts.mu.Unlock()

	if alreadyRepaired && prev.Status == "completed" && merged.Status == "completed" {
		return
	}

	if preClose != nil {
		s.batcher.FlushItem(ts.sessionID, ts.turnID, preClose.ItemID)
		s.emitEvent(*preClose)
	}

	if merged.Kind == "file_change" && len(merged.Changes) > 0 {
		s.setLiveFileChanges(ts.sessionID, ts.turnID, merged.ID, merged.Changes)
	}
	s.reconcileAntigravityLiveSubagentUpdate(ts, idx, &merged, &settled)

	cp := cloneTurnItem(merged)
	s.emitAntigravityToolUpdateEvents(ts, prev, cp, exists, settled)

	if cumDiffAll != "" {
		if capped, changed := s.setSessionTurnDiff(ts.sessionID, cumDiffAll); changed {
			s.emitEvent(agentproto.SessionEvent{
				Type:      "turn_diff_updated",
				SessionID: ts.sessionID,
				ThreadID:  ts.threadID,
				TurnID:    ts.turnID,
				Text:      capped,
			})
		}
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

func (s *Service) reconcileAntigravityLiveSubagentUpdate(ts *agyActiveTurnState, idx int, merged *agentproto.TurnItem, settled *bool) {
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
			if s.reconcileAntigravitySubagentFromDB(ts.dbPath, ts.startedAtMs, merged, launches, used) {
				*settled = false
			}
			if hasAntigravityAsyncChildThreads(*merged) {
				ts.mu.Lock()
				if idx >= 0 && idx < len(ts.items) && ts.items[idx].ID == merged.ID {
					ts.items[idx] = cloneTurnItem(*merged)
				}
				ts.mu.Unlock()
			}
		}
	}
	if merged.Kind == "subagent" && hasAntigravityAsyncChildThreads(*merged) {
		created, changed := s.syncAntigravitySubagentSessions(ts.sessionID, ts.threadID, ts.turnID, ts.startedAtMs, merged)
		if changed {
			ts.mu.Lock()
			if idx >= 0 && idx < len(ts.items) && ts.items[idx].ID == merged.ID {
				ts.items[idx] = cloneTurnItem(*merged)
			}
			ts.mu.Unlock()
		}
		if created {
			s.notifyIndexChanged(s.store.BumpRuntimeRevisionSnapshot())
		}
	}
}

func (s *Service) emitAntigravityToolUpdateEvents(ts *agyActiveTurnState, prev, cp agentproto.TurnItem, exists, settled bool) {
	if !exists {
		s.recordResourceSessionEvent(agentproto.EngineAntigravity, agentproto.SessionEvent{
			Type: "item_started", SessionID: ts.sessionID, TurnID: ts.turnID, Item: &cp,
		})
	}
	if settled {
		s.recordResourceSessionEvent(agentproto.EngineAntigravity, agentproto.SessionEvent{
			Type: "item_completed", SessionID: ts.sessionID, TurnID: ts.turnID, Item: &cp,
		})
	}
	switch {
	case cp.Kind == "subagent":
		s.emitEvent(agentproto.SessionEvent{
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
		s.emitEvent(agentproto.SessionEvent{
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
			cpDone := cloneTurnItem(cp)
			s.emitEvent(agentproto.SessionEvent{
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
			s.deleteLiveFileChanges(ts.sessionID, ts.turnID, cp.ID)
		}
		s.emitEvent(agentproto.SessionEvent{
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
			s.emitEvent(agentproto.SessionEvent{
				Type:      "file_change_updated",
				SessionID: ts.sessionID,
				ThreadID:  ts.threadID,
				TurnID:    ts.turnID,
				ItemID:    cp.ID,
				Item:      &cp,
			})
		} else if cp.Kind == "command" && len(cp.Output) > len(prev.Output) && strings.HasPrefix(cp.Output, prev.Output) {
			s.emitEvent(agentproto.SessionEvent{
				Type:      "command_output_delta",
				SessionID: ts.sessionID,
				ThreadID:  ts.threadID,
				TurnID:    ts.turnID,
				ItemID:    cp.ID,
				Delta:     cp.Output[len(prev.Output):],
			})
		} else if cp.Kind == "mcp_tool" && cp.Text != "" && cp.Text != prev.Text {
			s.emitEvent(agentproto.SessionEvent{
				Type:      "mcp_progress",
				SessionID: ts.sessionID,
				ThreadID:  ts.threadID,
				TurnID:    ts.turnID,
				ItemID:    cp.ID,
				Text:      cp.Text,
			})
		} else {
			s.emitEvent(agentproto.SessionEvent{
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
			s.observeStep(context.Background(), ts.sessionID, StepEvent{
				TurnID:     ts.turnID,
				ItemID:     cp.ID,
				Kind:       StepKindCommand,
				Command:    cp.Command,
				Cwd:        cp.Cwd,
				ExitCode:   cp.ExitCode,
				Output:     cp.Output,
				DurationMs: cp.DurationMs,
			})
		case "file_change":
			s.observeStep(context.Background(), ts.sessionID, StepEvent{
				TurnID:  ts.turnID,
				ItemID:  cp.ID,
				Kind:    StepKindFileChange,
				Changes: slices.Clone(cp.Changes),
			})
		case "mcp_tool":
			s.observeStep(context.Background(), ts.sessionID, StepEvent{
				TurnID:   ts.turnID,
				ItemID:   cp.ID,
				Kind:     StepKindToolCall,
				ToolName: cp.ToolName,
				Output:   cp.Output,
			})
		default:
			if cp.Kind != "" && cp.Kind != "reasoning" && cp.Kind != "assistant" && cp.Kind != "user" {
				s.observeStep(context.Background(), ts.sessionID, StepEvent{
					TurnID:   ts.turnID,
					ItemID:   cp.ID,
					Kind:     StepKindToolCall,
					ToolName: firstNonEmptyString(cp.ToolName, cp.Kind),
					Output:   cp.Output,
				})
			}
		}
	}
}
