//go:build !ios && !android

package codex

import (
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"slices"
	"strings"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/agentsvc"
	"kong/internal/redact"
)

func (s *Session) emitSessionEvent(ev agentproto.SessionEvent) {
	if s == nil || s.onEvent == nil {
		return
	}
	if ev.SessionID == "" {
		ev.SessionID = s.sessionID
	}
	if ev.ThreadID == "" {
		ev.ThreadID = s.nativeThreadID
	}
	s.onEvent(ev)
}

func (s *Session) emitSessionStep(step agentsvc.StepEvent) {
	if s == nil || s.onStep == nil {
		return
	}
	s.onStep(step)
}

func (d *Driver) emitForResolvedSession(sessionID, threadID string, ev agentproto.SessionEvent) {
	ev.SessionID = sessionID
	if ev.ThreadID == "" {
		ev.ThreadID = threadID
	}
	openSess := d.resolveSessionByIDOrThread(sessionID, threadID)
	if openSess != nil && openSess.Alive() && openSess.onEvent != nil {
		tid := openSess.NativeThreadID()
		if tid == "" || tid == threadID {
			openSess.emitSessionEvent(ev)
			return
		}
	}
	if d.svc != nil {
		d.svc.DispatchDriverSessionEvent(sessionID, ev)
	}
}

func (s *Session) noteItemPhaseAndChanges(turnID, itemID, phase, kind string, changes []agentproto.FileChangeMeta) {
	if s == nil || itemID == "" {
		return
	}
	s.mu.Lock()
	if s.liveItems == nil {
		s.liveItems = make(map[string]*liveItemTrack)
	}
	key := turnID + "\x00" + itemID
	tr := s.liveItems[key]
	if tr == nil {
		tr = &liveItemTrack{}
		s.liveItems[key] = tr
	}
	if phase != "" {
		tr.phase = phase
	}
	if kind != "" {
		tr.kind = kind
	}
	if len(changes) > 0 {
		tr.changes = append([]agentproto.FileChangeMeta(nil), changes...)
	}
	s.mu.Unlock()
}

func (s *Session) lookupLivePhaseAndKind(turnID, itemID string) (string, string) {
	if s == nil || itemID == "" {
		return "", ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if tr := s.liveItems[turnID+"\x00"+itemID]; tr != nil {
		return tr.phase, tr.kind
	}
	return "", ""
}

func (s *Session) noteReasoningContentChunk(turnID, itemID string, idx int64) string {
	if s == nil || itemID == "" {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.liveItems == nil {
		s.liveItems = make(map[string]*liveItemTrack)
	}
	key := turnID + "\x00" + itemID
	tr := s.liveItems[key]
	if tr == nil {
		tr = &liveItemTrack{}
		s.liveItems[key] = tr
	}
	sep := ""
	if tr.hasReasoning && tr.contentIndex != idx {
		sep = "\n\n"
	}
	tr.hasReasoning = true
	tr.contentIndex = idx
	return sep
}

func (s *Session) lookupFileChanges(turnID, itemID string) []agentproto.FileChangeMeta {
	if s == nil || itemID == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if tr := s.liveItems[turnID+"\x00"+itemID]; tr != nil && len(tr.changes) > 0 {
		return append([]agentproto.FileChangeMeta(nil), tr.changes...)
	}
	return nil
}

func (s *Session) setTurnRuntimeMeta(usage *agentproto.TokenUsageSnapshot, turnDiff string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if usage != nil {
		s.tokenUsage = agentproto.CloneTokenUsage(usage)
	}
	if turnDiff != "" {
		s.turnDiff = turnDiff
	}
	s.mu.Unlock()
}

func (s *Session) snapshotRuntimeMeta() (*agentproto.TokenUsageSnapshot, string) {
	if s == nil {
		return nil, ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return agentproto.CloneTokenUsage(s.tokenUsage), s.turnDiff
}

func (d *Driver) attachClientListeners(client *protocol.Client, acceptLegacy bool) []func() {
	out := make([]func(), 0, 32)
	out = append(out,
		client.AddThreadStartedListener(d.onThreadStarted),
		client.AddTurnStartedListener(d.onTurnStarted),
		client.AddItemStartedListener(d.onItemStarted),
		client.AddItemCompletedListener(d.onItemCompleted),
		client.AddTurnCompletedListener(d.onTurnCompleted),
		func() func() {
			client.OnAccountRateLimitsUpdated(d.onAccountRateLimitsUpdated)
			return func() { client.OnAccountRateLimitsUpdated(nil) }
		}(),
		func() func() {
			client.OnAccountLoginCompleted(d.onAccountLoginCompleted)
			return func() { client.OnAccountLoginCompleted(nil) }
		}(),
		client.AddSkillsChangedListener(func(protocol.SkillsChangedNotification) {
			if d.svc != nil {
				d.svc.InvalidateSkillsCache()
			}
		}),
		client.AddNotificationListener(protocol.NotifyItemCompleted, d.onRawItemCompleted),
	)
	out = append(out, d.attachDeltaAndMetaListeners(client)...)
	out = append(out, d.attachNotificationListeners(client, acceptLegacy)...)
	return out
}

func (d *Driver) onThreadStarted(n protocol.ThreadStartedNotification) {
	parent := extractParentThreadFromThread(n.Thread)
	if parent == "" {
		return
	}
	d.registerChildThread(parent, n.Thread.ID)
	if d.svc == nil {
		if sess, _ := d.resolveSessionByThreadID(parent); sess != nil {
			item := agentproto.TurnItem{
				ID:     "subagent:" + n.Thread.ID,
				Kind:   "subagent",
				Status: "running",
				Subagents: []agentproto.SubagentStateMeta{{
					SubagentID: "codex:" + n.Thread.ID,
					ThreadID:   n.Thread.ID,
					Title:      strings.TrimSpace(derefStr(n.Thread.Name)),
					Origin:     "provider_native",
					Status:     "running",
				}},
			}
			sess.emitSessionEvent(agentproto.SessionEvent{
				Type: "subagent_updated", TurnID: sess.currentActiveTurnID(), ItemID: item.ID, Status: item.Status, Item: &item,
			})
		}
		return
	}
	d.svc.RegisterChildThread(parent, n.Thread.ID)
	parentSess, _, found := d.svc.FindSessionByThreadIDAny(parent)
	if !found {
		return
	}
	agentPath, role, nickname := extractSubagentMetaFromThread(n.Thread)
	model := strings.TrimSpace(derefStr(n.Thread.Model))
	effort := ""
	if n.Thread.ReasoningEffort != nil {
		effort = string(*n.Thread.ReasoningEffort)
	}
	title := firstNonEmpty(
		strings.TrimSpace(derefStr(n.Thread.Name)),
		agentproto.FormatSubagentDisplayTitle(agentPath, firstNonEmpty(role, nickname), "", n.Thread.ID),
	)
	_, _, _, _ = d.svc.UpsertSubagentSession(agentproto.UpsertSubagentSessionOptions{
		ParentSessionID: parentSess.ID,
		ParentThreadID:  parent,
		ParentTurnID:    d.svc.ActiveTurnForSession(parentSess.ID),
		ThreadID:        n.Thread.ID,
		SubagentID:      "codex:" + n.Thread.ID,
		AgentPath:       agentPath,
		Role:            firstNonEmpty(role, nickname),
		Title:           title,
		Origin:          agentproto.SubagentOriginProviderNative,
		Status:          agentproto.SubagentStatusSpawning,
		Model:           model,
		ReasoningEffort: effort,
		StartedAtMs:     agentsvc.UnixSecOrMsToMs(n.Thread.CreatedAt),
	})
}

func (d *Driver) onTurnStarted(n protocol.TurnStartedNotification) {
	if d.svc == nil {
		sess, isSubagent := d.resolveSessionByThreadID(n.ThreadID)
		if sess == nil || isSubagent {
			return
		}
		sess.mu.Lock()
		if sess.activeTurnID == "" && n.Turn.ID != "" {
			sess.activeTurnID = n.Turn.ID
		}
		sess.mu.Unlock()
		sess.emitSessionEvent(agentproto.SessionEvent{
			Type:     "turn_started",
			ThreadID: n.ThreadID,
			TurnID:   n.Turn.ID,
			Status:   string(n.Turn.Status),
		})
		return
	}

	sessID, isSubagent, wantInterrupt, found := d.svc.HandleUpstreamTurnStarted(n.ThreadID, n.Turn.ID)
	if !found || isSubagent {
		return
	}
	if openSess := d.resolveSessionByIDOrThread(sessID, n.ThreadID); openSess != nil {
		openSess.mu.Lock()
		if openSess.activeTurnID == "" && n.Turn.ID != "" {
			openSess.activeTurnID = n.Turn.ID
		}
		openSess.mu.Unlock()
	}
	d.emitForResolvedSession(sessID, n.ThreadID, agentproto.SessionEvent{
		Type:     "turn_started",
		ThreadID: n.ThreadID,
		TurnID:   n.Turn.ID,
		Status:   string(n.Turn.Status),
	})
	if wantInterrupt && n.Turn.ID != "" {
		if proc, _, ok := d.currentProc(); ok && proc != nil && proc.Client != nil {
			go func(c *protocol.Client, threadID, turnID string) {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				_, _ = c.Turn.Interrupt(ctx, protocol.TurnInterruptParams{
					ThreadID: threadID,
					TurnID:   turnID,
				})
			}(proc.Client, n.ThreadID, n.Turn.ID)
		}
	}
}

func (d *Driver) attachDeltaAndMetaListeners(client *protocol.Client) []func() {
	return []func(){
		client.AddAgentMessageDeltaListener(d.onAgentMessageDelta),
		client.AddPlanDeltaListener(func(n protocol.PlanDeltaNotification) {
			d.emitThreadDelta(n.ThreadID, agentproto.SessionEvent{
				Type: "plan_delta", ThreadID: n.ThreadID, TurnID: n.TurnID, ItemID: n.ItemID, Delta: n.Delta,
			})
		}),
		client.AddReasoningSummaryPartAddedListener(func(n protocol.ReasoningSummaryPartAddedNotification) {
			d.emitThreadDelta(n.ThreadID, agentproto.SessionEvent{
				Type: "reasoning_summary_part", ThreadID: n.ThreadID, TurnID: n.TurnID, ItemID: n.ItemID, SummaryIndex: n.SummaryIndex,
			})
		}),
		client.AddReasoningSummaryTextDeltaListener(func(n protocol.ReasoningSummaryTextDeltaNotification) {
			d.emitThreadDelta(n.ThreadID, agentproto.SessionEvent{
				Type: "reasoning_summary_delta", ThreadID: n.ThreadID, TurnID: n.TurnID, ItemID: n.ItemID, SummaryIndex: n.SummaryIndex, Delta: n.Delta,
			})
		}),
		client.AddReasoningTextDeltaListener(func(n protocol.ReasoningTextDeltaNotification) {
			if d.svc != nil {
				if sess, _, ok := d.svc.FindSessionByThreadID(n.ThreadID); ok {
					sep := d.svc.NoteReasoningContentChunk(sess.ID, n.TurnID, n.ItemID, n.ContentIndex)
					d.emitForResolvedSession(sess.ID, n.ThreadID, agentproto.SessionEvent{
						Type: "reasoning_text_delta", ThreadID: n.ThreadID, TurnID: n.TurnID, ItemID: n.ItemID, Delta: sep + n.Delta,
					})
				}
				return
			}
			if sess, isSub := d.resolveSessionByThreadID(n.ThreadID); sess != nil && !isSub {
				sep := sess.noteReasoningContentChunk(n.TurnID, n.ItemID, n.ContentIndex)
				sess.emitSessionEvent(agentproto.SessionEvent{
					Type: "reasoning_text_delta", ThreadID: n.ThreadID, TurnID: n.TurnID, ItemID: n.ItemID, Delta: sep + n.Delta,
				})
			}
		}),
		client.AddCommandExecutionOutputDeltaListener(func(n protocol.CommandExecutionOutputDeltaNotification) {
			d.emitThreadDelta(n.ThreadID, agentproto.SessionEvent{
				Type: "command_output_delta", ThreadID: n.ThreadID, TurnID: n.TurnID, ItemID: n.ItemID, Delta: n.Delta,
			})
		}),
		client.AddFileChangePatchUpdatedListener(d.onFileChangePatchUpdated),
		client.AddMcpToolCallProgressListener(func(n protocol.McpToolCallProgressNotification) {
			d.emitThreadDelta(n.ThreadID, agentproto.SessionEvent{
				Type: "mcp_progress", ThreadID: n.ThreadID, TurnID: n.TurnID, ItemID: n.ItemID, Text: n.Message,
			})
		}),
		client.AddTurnPlanUpdatedListener(onPlanUpdated(d)),
		client.AddThreadTokenUsageUpdatedListener(d.onThreadTokenUsageUpdated),
		client.AddErrorListener(func(n protocol.ErrorNotification) {
			d.emitThreadDelta(n.ThreadID, agentproto.SessionEvent{
				Type: "error", ThreadID: n.ThreadID, TurnID: n.TurnID, Error: n.Error.Message, WillRetry: n.WillRetry,
			})
		}),
	}
}

func (d *Driver) emitThreadDelta(threadID string, ev agentproto.SessionEvent) {
	if d.svc != nil {
		if sess, _, ok := d.svc.FindSessionByThreadID(threadID); ok {
			d.emitForResolvedSession(sess.ID, threadID, ev)
		}
		return
	}
	if openSess, isSub := d.resolveSessionByThreadID(threadID); openSess != nil && !isSub {
		openSess.emitSessionEvent(ev)
	}
}

func (d *Driver) onAgentMessageDelta(n protocol.AgentMessageDeltaNotification) {
	ev := agentproto.SessionEvent{
		Type:     "agent_delta",
		ThreadID: n.ThreadID,
		TurnID:   n.TurnID,
		ItemID:   n.ItemID,
		Delta:    n.Delta,
	}
	if openSess, isSub := d.resolveSessionByThreadID(n.ThreadID); openSess != nil && !isSub {
		if phase, kind := openSess.lookupLivePhaseAndKind(n.TurnID, n.ItemID); phase != "" || kind != "" {
			ev.Phase = phase
			ev.Status = kind
		}
	}
	if d.svc != nil {
		if sess, _, ok := d.svc.FindSessionByThreadID(n.ThreadID); ok {
			d.emitForResolvedSession(sess.ID, n.ThreadID, ev)
		}
		return
	}
	if openSess, isSub := d.resolveSessionByThreadID(n.ThreadID); openSess != nil && !isSub {
		openSess.emitSessionEvent(ev)
	}
}

func (d *Driver) onFileChangePatchUpdated(n protocol.FileChangePatchUpdatedNotification) {
	ti := agentproto.TurnItem{ID: n.ItemID, Kind: "file_change", Changes: convertFileChanges(n.Changes)}
	if openSess, isSub := d.resolveSessionByThreadID(n.ThreadID); openSess != nil && !isSub {
		openSess.noteItemPhaseAndChanges(n.TurnID, n.ItemID, "", "file_change", ti.Changes)
	}
	if d.svc != nil {
		sess, _, ok := d.svc.FindSessionByThreadID(n.ThreadID)
		if !ok {
			return
		}
		d.svc.SetLiveFileChanges(sess.ID, n.TurnID, n.ItemID, ti.Changes)
		d.emitForResolvedSession(sess.ID, n.ThreadID, agentproto.SessionEvent{
			Type: "file_change_updated", ThreadID: n.ThreadID, TurnID: n.TurnID, ItemID: n.ItemID, Item: &ti,
		})
		return
	}
	if openSess, isSub := d.resolveSessionByThreadID(n.ThreadID); openSess != nil && !isSub {
		openSess.emitSessionEvent(agentproto.SessionEvent{
			Type: "file_change_updated", ThreadID: n.ThreadID, TurnID: n.TurnID, ItemID: n.ItemID, Item: &ti,
		})
	}
}

func (d *Driver) onThreadTokenUsageUpdated(n protocol.ThreadTokenUsageUpdatedNotification) {
	snap := &agentproto.TokenUsageSnapshot{
		TotalTokens:               n.TokenUsage.Total.TotalTokens,
		InputTokens:               n.TokenUsage.Total.InputTokens,
		CachedInputTokens:         n.TokenUsage.Total.CachedInputTokens,
		OutputTokens:              n.TokenUsage.Total.OutputTokens,
		ReasoningOutputTokens:     n.TokenUsage.Total.ReasoningOutputTokens,
		LastTurnTotalTokens:       n.TokenUsage.Last.TotalTokens,
		LastInputTokens:           n.TokenUsage.Last.InputTokens,
		LastCachedInputTokens:     n.TokenUsage.Last.CachedInputTokens,
		LastOutputTokens:          n.TokenUsage.Last.OutputTokens,
		LastReasoningOutputTokens: n.TokenUsage.Last.ReasoningOutputTokens,
	}
	if n.TokenUsage.ModelContextWindow != nil {
		v := *n.TokenUsage.ModelContextWindow
		snap.ModelContextWindow = &v
	}
	if d.svc != nil {
		d.svc.RecordCodexTokenUsage(n.ThreadID, *snap)
		return
	}
	if openSess, isSub := d.resolveSessionByThreadID(n.ThreadID); openSess != nil && !isSub {
		openSess.setTurnRuntimeMeta(snap, "")
		openSess.emitSessionEvent(agentproto.SessionEvent{
			Type: "token_usage_updated", ThreadID: n.ThreadID, TurnID: n.TurnID, TokenUsage: snap,
		})
	}
}

func onPlanUpdated(d *Driver) func(protocol.TurnPlanUpdatedNotification) {
	return func(n protocol.TurnPlanUpdatedNotification) {
		var lines []string
		if n.Explanation != nil {
			if expl := strings.TrimSpace(*n.Explanation); expl != "" {
				lines = append(lines, expl)
			}
		}
		for _, st := range n.Plan {
			text := strings.TrimSpace(st.Step)
			if text == "" {
				continue
			}
			mark := "[ ]"
			switch st.Status {
			case protocol.TurnPlanStepStatusCompleted:
				mark = "[x]"
			case protocol.TurnPlanStepStatusInProgress:
				mark = "[-]"
			}
			lines = append(lines, "- "+mark+" "+text)
		}
		if len(lines) == 0 {
			return
		}
		planText := strings.Join(lines, "\n")
		planID := firstNonEmpty(n.TurnID+"-plan", "codex-plan")
		item := agentproto.TurnItem{
			ID:     planID,
			Kind:   "plan",
			Source: "checklist",
			Text:   planText,
			Status: "completed",
		}
		ev := agentproto.SessionEvent{
			Type:     "turn_plan_updated",
			ThreadID: n.ThreadID,
			TurnID:   n.TurnID,
			ItemID:   item.ID,
			Status:   item.Status,
			Text:     planText,
			Item:     &item,
		}
		d.emitThreadDelta(n.ThreadID, ev)
	}
}

func (d *Driver) onItemStarted(n protocol.ItemStartedNotification) {
	d.recordChildThreadsFromItem(n.ThreadID, n.Item.Value)
	if d.svc == nil {
		d.onStandaloneItemStarted(n)
		return
	}
	sess, _, ok := d.svc.FindSessionByThreadID(n.ThreadID)
	if !ok {
		return
	}
	if d.handleParentSubagentWireItem(sess, n.ThreadID, n.TurnID, n.Item.Value) {
		return
	}
	clientID := userMessageClientID(n.Item.Value)
	ti, ok := convertThreadItem(n.Item.Value)
	if !ok {
		return
	}
	if ti.Kind == "user" {
		if clientID != "" && d.svc.IsSteeredClientID(sess.ID, clientID) {
			return
		}
		if clientID == "" && (d.svc.HasLiveUserItemForTurn(sess.ID, n.TurnID, ti.ID) || d.svc.HasTrackedTurnStart(sess.ID, n.TurnID)) {
			d.svc.BindTrackedTurnUserItemID(sess.ID, n.TurnID, ti.ID)
			return
		}
	}
	d.enrichSessionThreadItem(sess.ID, n.ThreadID, n.Item.Value, &ti)
	if ti.Kind == "user" {
		ti.Text = agentproto.StripConversationContext(ti.Text, sess)
	}
	if ti.Kind != "user" && ti.ID != "" {
		d.svc.MarkThoughtStarted(sess.ID, n.TurnID, ti.ID)
	}
	if ti.StartedAtMs <= 0 {
		ti.StartedAtMs = time.Now().UnixMilli()
	}
	if ti.Kind == "file_change" && ti.ID != "" {
		d.svc.SetLiveFileChanges(sess.ID, n.TurnID, ti.ID, ti.Changes)
	}
	d.svc.ApplyTrackedItemMeta(sess.ID, n.TurnID, clientID, &ti)
	if ti.Kind == "compaction" {
		ti.Status = "running"
		d.svc.NoteCompactionItemStarted(sess.ID, &ti)
		d.svc.MarkCompactionItemRunning(sess.ID, n.TurnID, ti.ID)
	}
	if openSess := d.resolveSessionByIDOrThread(sess.ID, n.ThreadID); openSess != nil {
		openSess.noteItemPhaseAndChanges(n.TurnID, ti.ID, ti.Phase, ti.Kind, ti.Changes)
	}
	d.svc.DiagEvent("agent", "item.started", map[string]any{
		"session_id":  sess.ID,
		"thread_id":   n.ThreadID,
		"turn_id":     n.TurnID,
		"item_id":     ti.ID,
		"kind":        ti.Kind,
		"duration_ms": ti.DurationMs,
	})
	if sess.IsSubagent() {
		d.svc.ReportSubagentProgress(sess, ti)
	}
	tiCopy := ti
	d.emitForResolvedSession(sess.ID, n.ThreadID, agentproto.SessionEvent{
		Type:               "item_started",
		SessionID:          sess.ID,
		ThreadID:           n.ThreadID,
		TurnID:             n.TurnID,
		ItemID:             ti.ID,
		Status:             ti.Kind,
		Phase:              ti.Phase,
		Text:               ti.Text,
		ThoughtSummary:     ti.ThoughtSummary,
		ThoughtText:        ti.ThoughtText,
		DurationMs:         ti.DurationMs,
		HandlerAttribution: ti.HandlerAttribution,
		Item:               &tiCopy,
	})
}

func (d *Driver) onStandaloneItemStarted(n protocol.ItemStartedNotification) {
	sess, isSubagent := d.resolveSessionByThreadID(n.ThreadID)
	if sess == nil {
		return
	}
	ti, ok := convertThreadItem(n.Item.Value)
	if !ok {
		return
	}
	if isSubagent {
		subItem := agentproto.TurnItem{
			ID:     "subagent:" + n.ThreadID,
			Kind:   "subagent",
			Status: "running",
			Subagents: []agentproto.SubagentStateMeta{{
				SubagentID: "codex:" + n.ThreadID,
				ThreadID:   n.ThreadID,
				Origin:     "provider_native",
				Status:     "running",
				Message:    ti.Text,
			}},
		}
		sess.emitSessionEvent(agentproto.SessionEvent{
			Type: "subagent_updated", TurnID: sess.currentActiveTurnID(), ItemID: subItem.ID, Status: "running", Item: &subItem,
		})
		return
	}
	sess.noteItemPhaseAndChanges(n.TurnID, ti.ID, ti.Phase, ti.Kind, ti.Changes)
	if ti.Kind == "compaction" {
		ti.Status = "running"
	}
	tiCopy := ti
	sess.emitSessionEvent(agentproto.SessionEvent{
		Type:           "item_started",
		ThreadID:       n.ThreadID,
		TurnID:         n.TurnID,
		ItemID:         ti.ID,
		Status:         ti.Kind,
		Phase:          ti.Phase,
		Text:           ti.Text,
		ThoughtSummary: ti.ThoughtSummary,
		ThoughtText:    ti.ThoughtText,
		DurationMs:     ti.DurationMs,
		Item:           &tiCopy,
	})
}

func (d *Driver) onItemCompleted(n protocol.ItemCompletedNotification) {
	d.recordChildThreadsFromItem(n.ThreadID, n.Item.Value)
	if d.svc == nil {
		d.onStandaloneItemCompleted(n)
		return
	}
	sess, _, ok := d.svc.FindSessionByThreadID(n.ThreadID)
	if !ok {
		return
	}
	if itemID := threadItemID(n.Item.Value); itemID != "" {
		d.svc.FlushItem(sess.ID, n.TurnID, itemID)
	}
	if d.handleParentSubagentWireItem(sess, n.ThreadID, n.TurnID, n.Item.Value) {
		return
	}
	clientID := userMessageClientID(n.Item.Value)
	ti, ok := convertThreadItem(n.Item.Value)
	if !ok {
		return
	}
	if ti.Kind == "user" {
		if clientID != "" && d.svc.IsSteeredClientID(sess.ID, clientID) {
			return
		}
		if clientID == "" && (d.svc.HasLiveUserItemForTurn(sess.ID, n.TurnID, ti.ID) || d.svc.HasTrackedTurnStart(sess.ID, n.TurnID)) {
			d.svc.BindTrackedTurnUserItemID(sess.ID, n.TurnID, ti.ID)
			return
		}
	}
	d.enrichSessionThreadItem(sess.ID, n.ThreadID, n.Item.Value, &ti)
	if ti.Kind == "user" {
		ti.Text = agentproto.StripConversationContext(ti.Text, sess)
	}
	if ti.Kind != "user" && ti.ID != "" {
		elapsedMs := d.svc.TakeThoughtDurationMs(sess.ID, n.TurnID, ti.ID)
		if ti.DurationMs <= 0 {
			ti.DurationMs = elapsedMs
		}
	}
	if ti.CompletedAtMs <= 0 {
		ti.CompletedAtMs = time.Now().UnixMilli()
	}
	if ti.Kind == "file_change" && ti.ID != "" {
		d.svc.DeleteLiveFileChanges(sess.ID, n.TurnID, ti.ID)
		if ti.Status != "failed" && ti.Status != "declined" {
			d.recordTurnDiffChanges(n.ThreadID, n.TurnID, ti.Changes)
		}
	}
	d.svc.ApplyTrackedItemMeta(sess.ID, n.TurnID, clientID, &ti)
	if ti.Kind == "compaction" {
		d.svc.UnmarkCompactionItemRunning(sess.ID, n.TurnID, ti.ID)
		d.svc.NoteCompactionItemCompleted(sess.ID, &ti)
		if !d.ProtocolProfile().PreservesDevInstrAcrossCompaction {
			d.svc.NoteCompactionContextRestoreNeeded(sess.ID)
		}
	}
	d.svc.DiagEvent("agent", "item.completed", map[string]any{
		"session_id":  sess.ID,
		"thread_id":   n.ThreadID,
		"turn_id":     n.TurnID,
		"item_id":     ti.ID,
		"kind":        ti.Kind,
		"duration_ms": ti.DurationMs,
	})
	if sess.IsSubagent() {
		d.svc.ReportSubagentProgress(sess, ti)
	}
	d.emitStepForSession(sess.ID, n.ThreadID, n.TurnID, ti)
	tiCopy := ti
	d.emitForResolvedSession(sess.ID, n.ThreadID, agentproto.SessionEvent{
		Type:               "item_completed",
		SessionID:          sess.ID,
		ThreadID:           n.ThreadID,
		TurnID:             n.TurnID,
		ItemID:             ti.ID,
		Status:             ti.Kind,
		Phase:              ti.Phase,
		Text:               ti.Text,
		ThoughtSummary:     ti.ThoughtSummary,
		ThoughtText:        ti.ThoughtText,
		DurationMs:         ti.DurationMs,
		HandlerAttribution: ti.HandlerAttribution,
		Item:               &tiCopy,
	})
}

func (d *Driver) onStandaloneItemCompleted(n protocol.ItemCompletedNotification) {
	sess, isSubagent := d.resolveSessionByThreadID(n.ThreadID)
	if sess == nil {
		return
	}
	ti, ok := convertThreadItem(n.Item.Value)
	if !ok {
		return
	}
	if isSubagent {
		subItem := agentproto.TurnItem{
			ID:     "subagent:" + n.ThreadID,
			Kind:   "subagent",
			Status: "running",
			Subagents: []agentproto.SubagentStateMeta{{
				SubagentID: "codex:" + n.ThreadID,
				ThreadID:   n.ThreadID,
				Origin:     "provider_native",
				Status:     "running",
				Message:    ti.Text,
			}},
		}
		sess.emitSessionEvent(agentproto.SessionEvent{
			Type: "subagent_updated", TurnID: sess.currentActiveTurnID(), ItemID: subItem.ID, Status: "running", Item: &subItem,
		})
		return
	}
	sess.noteItemPhaseAndChanges(n.TurnID, ti.ID, ti.Phase, ti.Kind, ti.Changes)
	if ti.Kind == "file_change" && ti.Status != "failed" && ti.Status != "declined" {
		d.recordTurnDiffChanges(n.ThreadID, n.TurnID, ti.Changes)
	}
	emitStandaloneStep(sess, n.TurnID, ti)
	tiCopy := ti
	sess.emitSessionEvent(agentproto.SessionEvent{
		Type:           "item_completed",
		ThreadID:       n.ThreadID,
		TurnID:         n.TurnID,
		ItemID:         ti.ID,
		Status:         ti.Kind,
		Phase:          ti.Phase,
		Text:           ti.Text,
		ThoughtSummary: ti.ThoughtSummary,
		ThoughtText:    ti.ThoughtText,
		DurationMs:     ti.DurationMs,
		Item:           &tiCopy,
	})
}

func (d *Driver) emitStepForSession(sessionID, threadID, turnID string, ti agentproto.TurnItem) {
	openSess := d.resolveSessionByIDOrThread(sessionID, threadID)
	var step *agentsvc.StepEvent
	switch ti.Kind {
	case "command":
		step = &agentsvc.StepEvent{
			TurnID: turnID, ItemID: ti.ID, Kind: agentsvc.StepKindCommand,
			Command: ti.Command, Cwd: ti.Cwd, ExitCode: ti.ExitCode,
			Output: ti.Output, StderrTail: ti.Output, DurationMs: ti.DurationMs,
		}
	case "file_change":
		step = &agentsvc.StepEvent{
			TurnID: turnID, ItemID: ti.ID, Kind: agentsvc.StepKindFileChange, Changes: slices.Clone(ti.Changes),
		}
	case "mcp_tool":
		step = &agentsvc.StepEvent{
			TurnID: turnID, ItemID: ti.ID, Kind: agentsvc.StepKindToolCall, ToolName: ti.ToolName, Output: ti.Output,
		}
	}
	if step == nil {
		return
	}
	if openSess != nil && openSess.onStep != nil {
		openSess.emitSessionStep(*step)
		return
	}
	if d.svc != nil {
		d.svc.ObserveDriverStep(sessionID, *step)
	}
}

func emitStandaloneStep(sess *Session, turnID string, ti agentproto.TurnItem) {
	if sess == nil {
		return
	}
	switch ti.Kind {
	case "command":
		sess.emitSessionStep(agentsvc.StepEvent{
			TurnID: turnID, ItemID: ti.ID, Kind: agentsvc.StepKindCommand,
			Command: ti.Command, Cwd: ti.Cwd, ExitCode: ti.ExitCode,
			Output: ti.Output, StderrTail: ti.Output, DurationMs: ti.DurationMs,
		})
	case "file_change":
		sess.emitSessionStep(agentsvc.StepEvent{
			TurnID: turnID, ItemID: ti.ID, Kind: agentsvc.StepKindFileChange, Changes: slices.Clone(ti.Changes),
		})
	case "mcp_tool":
		sess.emitSessionStep(agentsvc.StepEvent{
			TurnID: turnID, ItemID: ti.ID, Kind: agentsvc.StepKindToolCall, ToolName: ti.ToolName, Output: ti.Output,
		})
	}
}

func (d *Driver) onTurnCompleted(n protocol.TurnCompletedNotification) {
	if d.svc == nil {
		d.onStandaloneTurnCompleted(n)
		return
	}
	sess, _, ok := d.svc.FindSessionByThreadID(n.ThreadID)
	if !ok {
		return
	}
	d.svc.FlushTurn(sess.ID, n.Turn.ID)
	d.svc.SettleAbortedCompactionItems(sess.ID, n.ThreadID, n.Turn.ID, compactionTerminalStatusFromTurn(n.Turn.Status))
	durMs := derefInt64Ptr(n.Turn.DurationMs)
	errMsg := ""
	if n.Turn.Error != nil {
		errMsg = n.Turn.Error.Message
	}
	completedTurnItems := d.collectCompletedTurnItems(sess, n, durMs, errMsg)
	if openSess := d.resolveSessionByIDOrThread(sess.ID, n.ThreadID); openSess != nil {
		openSess.clearActiveTurn()
	}
	d.emitForResolvedSession(sess.ID, n.ThreadID, agentproto.SessionEvent{
		Type:       "turn_completed",
		SessionID:  sess.ID,
		ThreadID:   n.ThreadID,
		TurnID:     n.Turn.ID,
		Status:     string(n.Turn.Status),
		DurationMs: durMs,
		Error:      errMsg,
		TurnItems:  completedTurnItems,
	})
}

func (d *Driver) onStandaloneTurnCompleted(n protocol.TurnCompletedNotification) {
	sess, isSubagent := d.resolveSessionByThreadID(n.ThreadID)
	if sess == nil {
		return
	}
	status := normalizedTurnStatus(n.Turn.Status)
	if isSubagent {
		subItem := agentproto.TurnItem{
			ID:     "subagent:" + n.ThreadID,
			Kind:   "subagent",
			Status: status,
			Subagents: []agentproto.SubagentStateMeta{{
				SubagentID: "codex:" + n.ThreadID,
				ThreadID:   n.ThreadID,
				Origin:     "provider_native",
				Status:     status,
			}},
		}
		sess.emitSessionEvent(agentproto.SessionEvent{
			Type: "subagent_updated", TurnID: sess.currentActiveTurnID(), ItemID: subItem.ID, Status: status, Item: &subItem,
		})
		return
	}
	turns := convertProtocolTurns(n.ThreadID, []protocol.Turn{n.Turn}, func(tid string, item protocol.ThreadItem) {
		d.recordChildThreadsFromItem(tid, item)
	})
	var items []agentproto.TurnItem
	if len(turns) == 1 {
		items = turns[0].Items
	}
	if len(items) == 0 {
		sess.mu.Lock()
		for k, tr := range sess.liveItems {
			if tr != nil && len(tr.changes) > 0 && strings.Contains(k, "\x00") {
				itemID := strings.SplitN(k, "\x00", 2)[1]
				items = append(items, agentproto.TurnItem{ID: itemID, Kind: "file_change", Changes: append([]agentproto.FileChangeMeta(nil), tr.changes...), Status: "completed"})
			}
		}
		sess.mu.Unlock()
	}
	errMsg := ""
	if n.Turn.Error != nil {
		errMsg = n.Turn.Error.Message
	}
	sess.clearActiveTurn()
	sess.emitSessionEvent(agentproto.SessionEvent{
		Type:       "turn_completed",
		ThreadID:   n.ThreadID,
		TurnID:     n.Turn.ID,
		Status:     status,
		DurationMs: derefInt64Ptr(n.Turn.DurationMs),
		Error:      errMsg,
		TurnItems:  items,
	})
}

func (d *Driver) collectCompletedTurnItems(sess agentproto.Session, n protocol.TurnCompletedNotification, durMs int64, errMsg string) []agentproto.TurnItem {
	turnTurns := convertTurns([]protocol.Turn{n.Turn})
	if len(turnTurns) != 1 {
		return nil
	}
	d.enrichHydratedTurns(sess.ID, n.ThreadID, []protocol.Turn{n.Turn}, turnTurns)
	d.svc.OverlayHydratedTurnMeta(sess.ID, clientIDMapFromTurns([]protocol.Turn{n.Turn}), turnTurns)
	d.svc.ApplyFoldedSubagentTurns(sess, "", turnTurns, extractFoldedSubagentTurns(n.ThreadID, []protocol.Turn{n.Turn}, turnTurns))
	agentsvc.StripConversationContextFromTurns(turnTurns, sess)
	kinds, hasAnswer, answerLen, lastKind := agentsvc.DiagTurnItemStats(turnTurns[0].Items)
	fields := map[string]any{
		"session_id":    sess.ID,
		"thread_id":     n.ThreadID,
		"turn_id":       n.Turn.ID,
		"status":        string(n.Turn.Status),
		"duration_ms":   durMs,
		"items":         len(turnTurns[0].Items),
		"item_kinds":    kinds,
		"has_answer":    hasAnswer,
		"last_kind":     lastKind,
		"turns_persist": true,
	}
	if hasAnswer {
		fields["answer_len"] = answerLen
	}
	if errMsg != "" {
		fields["error"] = redact.Line(errMsg)
	}
	d.svc.DiagEvent("agent", "turn.completed", fields)
	if n.Turn.Status == protocol.TurnStatusCompleted && !hasAnswer && len(turnTurns[0].Items) > 0 {
		d.svc.DiagEvent("agent", "turn.answer_missing", fields)
	}
	if len(turnTurns[0].Items) > 0 {
		if trimmed, _ := agentsvc.TrimHydrateTurnsToBudget(sess, "", turnTurns, 256*1024); len(trimmed) == 1 {
			return trimmed[0].Items
		}
	}
	return nil
}

func (d *Driver) onRawItemCompleted(_ context.Context, notif protocol.Notification) {
	if d.svc == nil {
		return
	}
	var raw struct {
		ThreadID string `json:"threadId"`
		TurnID   string `json:"turnId"`
		Item     struct {
			ID   string `json:"id"`
			Type string `json:"type"`
		} `json:"item"`
	}
	if err := json.Unmarshal(notif.Params, &raw); err != nil {
		d.svc.DiagEvent("agent", "sdk.item_completed_raw", map[string]any{
			"decode_error": redact.Line(err.Error()),
		})
		return
	}
	d.svc.DiagEvent("agent", "sdk.item_completed_raw", map[string]any{
		"thread_id": raw.ThreadID,
		"turn_id":   raw.TurnID,
		"item_id":   raw.Item.ID,
		"item_type": raw.Item.Type,
	})
}

func derefStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
