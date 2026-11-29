//go:build !ios && !android

package antigravity

import (
	"encoding/json"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"slices"
	"strings"
	"time"
)

func (d *Driver) handleAntigravityOutOfBandSessionUpdate(notif agySessionNotification, updateKind string, isLoading bool) bool {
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
				d.agy.rt.mu.Lock()
				d.agy.rt.slashCommands = cmds
				d.agy.rt.mu.Unlock()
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
				if sess, _, ok := d.svc.Store().FindSessionByThreadID(notif.SessionID); ok {
					if sess.Title == "" || sess.TitleAuto {
						if _, snap, uErr := d.svc.Store().UpdateSession(sess.ID, func(st *agentproto.Session) {
							st.Title = agentsvc.CapSessionTitle(cleanTitle)
							st.TitleAuto = false
						}); uErr == nil {
							d.svc.NotifyIndexChanged(snap)
							d.svc.EmitSessionEvent(agentproto.SessionEvent{
								Type:      "thread_name_updated",
								SessionID: sess.ID,
								ThreadID:  notif.SessionID,
								Title:     agentsvc.CapSessionTitle(cleanTitle),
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
			d.agy.rt.mu.Lock()
			if d.agy.rt.loadedSessions != nil {
				prev := d.agy.rt.loadedSessions[notif.SessionID]
				prev.configOptions = u.ConfigOptions
				if cm := currentModelFromConfigOptions(u.ConfigOptions); cm != "" {
					prev.currentModel = cm
				}
				d.agy.rt.loadedSessions[notif.SessionID] = prev
			}
			if len(discovered) > 0 && !isLoading {
				// Live session config updates carry per-thread overrides; keep cached defaults (#42931).
				d.agy.rt.cachedModels = mergeAntigravityModelCatalog(d.agy.rt.cachedModels, discovered, u.ConfigOptions, false)
			}
			d.agy.rt.mu.Unlock()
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
			d.markAntigravitySessionCompacted(notif.SessionID, strings.TrimSpace(u.CompactionID))
		}
		if isLoading {
			return true
		}
		d.agy.rt.mu.Lock()
		ts := d.agy.rt.activeTurns[notif.SessionID]
		d.agy.rt.mu.Unlock()
		if ts == nil && strings.TrimSpace(u.Status) == "in_progress" {
			ts = d.ensureAntigravityOutOfTurnState(notif.SessionID)
		}
		if ts != nil {
			ts.touchActivity()
			d.handleAntigravityCompactionItem(ts, strings.TrimSpace(u.CompactionID), strings.TrimSpace(u.Status), u.Summary)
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
		d.agy.rt.mu.Lock()
		ts := d.agy.rt.activeTurns[notif.SessionID]
		d.agy.rt.mu.Unlock()
		if ts == nil {
			ts = d.ensureAntigravityOutOfTurnState(notif.SessionID)
		}
		if ts != nil {
			ts.touchActivity()
			d.handleAntigravityCompactionItem(ts, strings.TrimSpace(u.CompactionID), "in_progress", u.Content.Text)
			ts.signalOutOfTurn()
		}
		return true
	}
	return false
}

func (d *Driver) handleAntigravityThoughtChunk(ts *agyActiveTurnState, rawUpdate json.RawMessage) {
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
		if ev, ok := d.closeOpenAntigravityStreamItemLocked(ts); ok {
			preClose = &ev
		}
		ts.itemSeq++
		itemID := fmt.Sprintf("%s-thought-%d", ts.turnID, ts.itemSeq)
		d.svc.MarkThoughtStarted(ts.sessionID, ts.turnID, itemID)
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
		cp := agentsvc.CloneTurnItem(ti)
		started = &cp
	} else {
		for i := len(ts.items) - 1; i >= 0; i-- {
			if ts.items[i].ID == ts.curStreamID {
				ts.items[i].ThoughtText = agentsvc.TruncateUTF8Bytes(ts.items[i].ThoughtText+delta, agentsvc.MaxHydrateItemTextBytes())
				break
			}
		}
	}
	curID := ts.curStreamID
	ts.mu.Unlock()

	if preClose != nil {
		d.svc.FlushItem(ts.sessionID, ts.turnID, preClose.ItemID)
		d.svc.EmitSessionEvent(*preClose)
	}
	if started != nil {
		startCopy := agentsvc.CloneTurnItem(*started)
		startCopy.ThoughtText = ""
		d.svc.EmitSessionEvent(agentproto.SessionEvent{
			Type:      "item_started",
			SessionID: ts.sessionID,
			ThreadID:  ts.threadID,
			TurnID:    ts.turnID,
			ItemID:    curID,
			Status:    "thought",
			Item:      &startCopy,
		})
	}
	d.svc.BatcherAdd(agentproto.SessionEvent{
		Type:      "reasoning_text_delta",
		SessionID: ts.sessionID,
		ThreadID:  ts.threadID,
		TurnID:    ts.turnID,
		ItemID:    curID,
		Delta:     delta,
	})

}

func (d *Driver) handleAntigravityMessageChunk(ts *agyActiveTurnState, rawUpdate json.RawMessage) {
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
		if ev, ok := d.closeOpenAntigravityStreamItemLocked(ts); ok {
			preClose = &ev
		}
		ts.itemSeq++
		itemID := fmt.Sprintf("%s-msg-%d", ts.turnID, ts.itemSeq)
		d.svc.MarkThoughtStarted(ts.sessionID, ts.turnID, itemID)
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
		cp := agentsvc.CloneTurnItem(ti)
		started = &cp
	} else {
		for i := len(ts.items) - 1; i >= 0; i-- {
			if ts.items[i].ID == ts.curStreamID {
				ts.items[i].Text = agentsvc.TruncateUTF8Bytes(ts.items[i].Text+delta, agentsvc.MaxHydrateItemTextBytes())
				break
			}
		}
	}
	curID := ts.curStreamID
	ts.mu.Unlock()

	if preClose != nil {
		d.svc.FlushItem(ts.sessionID, ts.turnID, preClose.ItemID)
		d.svc.EmitSessionEvent(*preClose)
	}
	if started != nil {
		startCopy := agentsvc.CloneTurnItem(*started)
		startCopy.Text = ""
		d.svc.EmitSessionEvent(agentproto.SessionEvent{
			Type:      "item_started",
			SessionID: ts.sessionID,
			ThreadID:  ts.threadID,
			TurnID:    ts.turnID,
			ItemID:    curID,
			Status:    "assistant",
			Item:      &startCopy,
		})
	}
	d.svc.BatcherAdd(agentproto.SessionEvent{
		Type:      "agent_delta",
		SessionID: ts.sessionID,
		ThreadID:  ts.threadID,
		TurnID:    ts.turnID,
		ItemID:    curID,
		Status:    "assistant",
		Delta:     delta,
	})

}
