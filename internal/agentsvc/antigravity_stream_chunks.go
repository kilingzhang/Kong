//go:build !ios && !android

package agentsvc

import (
	"encoding/json"
	"fmt"
	"kong/internal/agentproto"
	"slices"
	"strings"
	"time"
)

func (s *Service) handleAntigravityOutOfBandSessionUpdate(notif agySessionNotification, updateKind string, isLoading bool) bool {
	var base struct {
		SessionUpdate string
	}
	base.SessionUpdate = updateKind
	switch base.SessionUpdate {
	case "available_commands_update":
		var u struct {
			AvailableCommands []struct {
				Name string `json:"name"`
			} `json:"availableCommands"`
		}
		if json.Unmarshal(notif.Update, &u) == nil && len(u.AvailableCommands) > 0 {
			cmds := make([]string, 0, len(u.AvailableCommands))
			for _, c := range u.AvailableCommands {
				if name := strings.TrimSpace(c.Name); name != "" && !slices.Contains(cmds, name) {
					cmds = append(cmds, name)
				}
			}
			if len(cmds) > 0 {
				s.agy.rt.mu.Lock()
				s.agy.rt.slashCommands = cmds
				s.agy.rt.mu.Unlock()
			}
		}
		return true

	case "session_info_update":
		var u struct {
			Title *string `json:"title"`
		}
		if json.Unmarshal(notif.Update, &u) == nil && u.Title != nil {
			cleanTitle := strings.TrimSpace(*u.Title)
			if cleanTitle != "" {
				if sess, _, ok := s.store.FindSessionByThreadID(notif.SessionID); ok {
					if sess.Title == "" || sess.TitleAuto {
						if _, snap, uErr := s.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
							st.Title = capSessionTitle(cleanTitle)
							st.TitleAuto = false
						}); uErr == nil {
							s.notifyIndexChanged(snap)
							s.emitEvent(agentproto.SessionEvent{
								Type:      "thread_name_updated",
								SessionID: sess.ID,
								ThreadID:  notif.SessionID,
								Title:     capSessionTitle(cleanTitle),
							})
						}
					}
				}
			}
		}
		return true

	case "config_option_update":
		var u struct {
			ConfigOptions []agyConfigOption `json:"configOptions"`
		}
		if json.Unmarshal(notif.Update, &u) == nil && len(u.ConfigOptions) > 0 {
			discovered := parseModelsFromConfigOptions(u.ConfigOptions)
			s.agy.rt.mu.Lock()
			if s.agy.rt.loadedSessions != nil {
				prev := s.agy.rt.loadedSessions[notif.SessionID]
				prev.configOptions = u.ConfigOptions
				if cm := currentModelFromConfigOptions(u.ConfigOptions); cm != "" {
					prev.currentModel = cm
				}
				s.agy.rt.loadedSessions[notif.SessionID] = prev
			}
			if len(discovered) > 0 && !isLoading {
				// Live session config updates carry per-thread overrides; keep cached defaults (#42931).
				s.agy.rt.cachedModels = mergeAntigravityModelCatalog(s.agy.rt.cachedModels, discovered, u.ConfigOptions, false)
			}
			s.agy.rt.mu.Unlock()
		}
		return true

	case "compaction_update":
		var u struct {
			CompactionID string `json:"compactionId"`
			Status       string `json:"status"`
			Summary      string `json:"summary,omitempty"`
		}
		if json.Unmarshal(notif.Update, &u) != nil {
			return true
		}
		// Track completed compactions even outside active turns so the next turn re-delivers
		// Kong instructions and <runtime_info> (matching T3 Code adapter.ts:6708-6714).
		if strings.TrimSpace(u.Status) == "completed" {
			s.markAntigravitySessionCompacted(notif.SessionID, strings.TrimSpace(u.CompactionID))
		}
		if isLoading {
			return true
		}
		s.agy.rt.mu.Lock()
		ts := s.agy.rt.activeTurns[notif.SessionID]
		s.agy.rt.mu.Unlock()
		if ts == nil && strings.TrimSpace(u.Status) == "in_progress" {
			ts = s.ensureAntigravityOutOfTurnState(notif.SessionID)
		}
		if ts != nil {
			ts.touchActivity()
			s.handleAntigravityCompactionItem(ts, strings.TrimSpace(u.CompactionID), strings.TrimSpace(u.Status), u.Summary)
			ts.signalOutOfTurn()
		}
		return true

	case "compaction_summary_chunk":
		var u struct {
			CompactionID string `json:"compactionId"`
			Content      struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		}
		if json.Unmarshal(notif.Update, &u) != nil || u.Content.Text == "" || isLoading {
			return true
		}
		s.agy.rt.mu.Lock()
		ts := s.agy.rt.activeTurns[notif.SessionID]
		s.agy.rt.mu.Unlock()
		if ts == nil {
			ts = s.ensureAntigravityOutOfTurnState(notif.SessionID)
		}
		if ts != nil {
			ts.touchActivity()
			s.handleAntigravityCompactionItem(ts, strings.TrimSpace(u.CompactionID), "in_progress", u.Content.Text)
			ts.signalOutOfTurn()
		}
		return true
	}
	return false
}

func (s *Service) handleAntigravityThoughtChunk(ts *agyActiveTurnState, rawUpdate json.RawMessage) {
	notif := agySessionNotification{Update: rawUpdate}
	var chunk struct {
		Content struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if json.Unmarshal(notif.Update, &chunk) != nil || chunk.Content.Text == "" {
		return
	}
	delta := chunk.Content.Text
	ts.mu.Lock()
	var preClose *agentproto.SessionEvent
	var started *agentproto.TurnItem
	if ts.curStreamKind != "thought" {
		if ev, ok := s.closeOpenAntigravityStreamItemLocked(ts); ok {
			preClose = &ev
		}
		ts.itemSeq++
		itemID := fmt.Sprintf("%s-thought-%d", ts.turnID, ts.itemSeq)
		s.markThoughtStarted(ts.sessionID, ts.turnID, itemID)
		ti := agentproto.TurnItem{
			ID:          itemID,
			Kind:        "thought",
			ThoughtText: delta,
			Status:      "running",
			StartedAtMs: time.Now().UnixMilli(),
		}
		ts.items = append(ts.items, ti)
		ts.curStreamKind = "thought"
		ts.curStreamID = itemID
		cp := cloneTurnItem(ti)
		started = &cp
	} else {
		for i := len(ts.items) - 1; i >= 0; i-- {
			if ts.items[i].ID == ts.curStreamID {
				ts.items[i].ThoughtText = truncateUTF8Bytes(ts.items[i].ThoughtText+delta, maxHydrateItemTextBytes)
				break
			}
		}
	}
	curID := ts.curStreamID
	ts.mu.Unlock()

	if preClose != nil {
		s.batcher.FlushItem(ts.sessionID, ts.turnID, preClose.ItemID)
		s.emitEvent(*preClose)
	}
	if started != nil {
		startCopy := cloneTurnItem(*started)
		startCopy.ThoughtText = ""
		s.emitEvent(agentproto.SessionEvent{
			Type:      "item_started",
			SessionID: ts.sessionID,
			ThreadID:  ts.threadID,
			TurnID:    ts.turnID,
			ItemID:    curID,
			Status:    "thought",
			Item:      &startCopy,
		})
	}
	s.batcher.Add(agentproto.SessionEvent{
		Type:      "reasoning_text_delta",
		SessionID: ts.sessionID,
		ThreadID:  ts.threadID,
		TurnID:    ts.turnID,
		ItemID:    curID,
		Delta:     delta,
	})

}

func (s *Service) handleAntigravityMessageChunk(ts *agyActiveTurnState, rawUpdate json.RawMessage) {
	notif := agySessionNotification{Update: rawUpdate}
	var chunk struct {
		Content struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if json.Unmarshal(notif.Update, &chunk) != nil || chunk.Content.Text == "" {
		return
	}
	delta := chunk.Content.Text
	ts.mu.Lock()
	var preClose *agentproto.SessionEvent
	var started *agentproto.TurnItem
	if ts.curStreamKind != "assistant" {
		if ev, ok := s.closeOpenAntigravityStreamItemLocked(ts); ok {
			preClose = &ev
		}
		ts.itemSeq++
		itemID := fmt.Sprintf("%s-msg-%d", ts.turnID, ts.itemSeq)
		s.markThoughtStarted(ts.sessionID, ts.turnID, itemID)
		ti := agentproto.TurnItem{
			ID:          itemID,
			Kind:        "assistant",
			Text:        delta,
			Status:      "running",
			StartedAtMs: time.Now().UnixMilli(),
		}
		ts.items = append(ts.items, ti)
		ts.curStreamKind = "assistant"
		ts.curStreamID = itemID
		cp := cloneTurnItem(ti)
		started = &cp
	} else {
		for i := len(ts.items) - 1; i >= 0; i-- {
			if ts.items[i].ID == ts.curStreamID {
				ts.items[i].Text = truncateUTF8Bytes(ts.items[i].Text+delta, maxHydrateItemTextBytes)
				break
			}
		}
	}
	curID := ts.curStreamID
	ts.mu.Unlock()

	if preClose != nil {
		s.batcher.FlushItem(ts.sessionID, ts.turnID, preClose.ItemID)
		s.emitEvent(*preClose)
	}
	if started != nil {
		startCopy := cloneTurnItem(*started)
		startCopy.Text = ""
		s.emitEvent(agentproto.SessionEvent{
			Type:      "item_started",
			SessionID: ts.sessionID,
			ThreadID:  ts.threadID,
			TurnID:    ts.turnID,
			ItemID:    curID,
			Status:    "assistant",
			Item:      &startCopy,
		})
	}
	s.batcher.Add(agentproto.SessionEvent{
		Type:      "agent_delta",
		SessionID: ts.sessionID,
		ThreadID:  ts.threadID,
		TurnID:    ts.turnID,
		ItemID:    curID,
		Status:    "assistant",
		Delta:     delta,
	})

}
