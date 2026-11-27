//go:build !ios && !android

package agentsvc

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
	"os"
	"slices"
	"sort"
	"strings"
	"time"
)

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
	s.streams.streamMu.Lock()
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
	s.streams.streamMu.Unlock()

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
	s.subagents.subagentMu.Lock()
	s.ensureSubagentMapsLocked()
	if s.subagents.subagentBackfillInFlight[tid] {
		s.subagents.subagentMu.Unlock()
		return
	}
	if e := s.subagents.subagentEntries[tid]; e != nil && e.modelExplicit && e.promptBackfilled {
		s.subagents.subagentMu.Unlock()
		return
	}
	s.subagents.subagentBackfillInFlight[tid] = true
	s.subagents.subagentMu.Unlock()

	go func() {
		defer func() {
			s.subagents.subagentMu.Lock()
			if s.subagents.subagentBackfillInFlight != nil {
				delete(s.subagents.subagentBackfillInFlight, tid)
			}
			s.subagents.subagentMu.Unlock()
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

	s.subagents.subagentMu.Lock()
	entry := s.subagents.subagentEntries[childThreadID]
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
	s.subagents.subagentMu.Unlock()

	if changed && parentSessID != "" {
		item := buildSubagentMetaAndItem(updated, entry, firstPrompt, progress)
		s.subagents.subagentMu.Lock()
		if entry != nil {
			entry.item = cloneTurnItem(item)
		}
		s.subagents.subagentMu.Unlock()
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
