package fakeagent

import (
	"fmt"
	"strings"
)

// IsApprovedAction reports whether decAction approves or answers an interaction request.
func IsApprovedAction(decAction string) bool {
	switch strings.ToLower(strings.TrimSpace(decAction)) {
	case "accept", "accepted", "acceptforsession", "acceptedforsession", "acceptwithrule", "acceptedwithrule", "alwaysallow":
		return true
	default:
		return false
	}
}

// OutcomeForDecision maps a UI InteractionDecision to the normalized request_resolved outcome string.
func OutcomeForDecision(kind InteractionKind, dec InteractionDecision) string {
	switch strings.ToLower(strings.TrimSpace(dec.Action)) {
	case "accept", "accepted":
		switch kind {
		case InteractionUserInput, InteractionMCPElicitation:
			return "answered"
		case InteractionCommandExecution, InteractionFileChange, InteractionPermissions, InteractionDynamicToolCall:
			switch strings.ToLower(strings.TrimSpace(dec.GrantScope)) {
			case "session":
				return "acceptedForSession"
			case "rule":
				return "acceptedWithRule"
			default:
				return "accepted"
			}
		default:
			return "accepted"
		}
	case "acceptforsession", "acceptedforsession":
		return "acceptedForSession"
	case "acceptwithrule", "acceptedwithrule", "alwaysallow":
		return "acceptedWithRule"
	case "decline", "declined", "deny":
		return "declined"
	case "cancel", "cancelled":
		return "cancelled"
	default:
		if raw := strings.TrimSpace(dec.Action); raw != "" {
			return raw
		}
		return "cancelled"
	}
}

type openTrackedItem struct {
	kind       string
	summary    string
	phase      string
	textBuf    strings.Builder
	cmd        CommandEvent
	fileChange FileChangeEvent
	mcpTool    MCPToolEvent
	webSearch  WebSearchEvent
	plan       PlanEvent
	imageView  ImageViewEvent
	subagent   SubagentEvent
}

func (c *TurnController) trackOpenItem(ev Event) {
	c.turn.mu.Lock()
	defer c.turn.mu.Unlock()
	if c.turn.openItems == nil {
		c.turn.openItems = make(map[string]*openTrackedItem)
	}
	ensure := func(id, kind string) *openTrackedItem {
		if id == "" {
			return nil
		}
		item, exists := c.turn.openItems[id]
		if !exists {
			item = &openTrackedItem{kind: kind}
			c.turn.openItems[id] = item
			c.turn.openOrder = append(c.turn.openOrder, id)
		}
		item.kind = kind
		return item
	}
	remove := func(id string) {
		if id != "" {
			delete(c.turn.openItems, id)
		}
	}

	switch e := ev.(type) {
	case ThoughtDeltaEvent:
		it := ensure(e.ItemID, "thought")
		if it != nil {
			if e.Summary != "" {
				it.summary = e.Summary
			}
			it.textBuf.WriteString(e.Delta)
		}
	case ThoughtCompletedEvent:
		remove(e.ItemID)
	case TextDeltaEvent:
		it := ensure(e.ItemID, "text")
		if it != nil {
			if e.Phase != "" {
				it.phase = e.Phase
			}
			it.textBuf.WriteString(e.Delta)
		}
	case TextCompletedEvent:
		remove(e.ItemID)
	case CommandEvent:
		// Background commands outlive individual turns and are settled by background.go.
		if e.Background {
			remove(e.ItemID)
			return
		}
		if e.Status == "" || e.Status == "running" {
			it := ensure(e.ItemID, "command")
			if it != nil {
				prevOut := it.cmd.Output
				if e.Output != "" {
					prevOut = e.Output
				}
				it.cmd = e
				it.cmd.Output = prevOut
			}
		} else {
			remove(e.ItemID)
		}
	case CommandOutputDeltaEvent:
		if it, ok := c.turn.openItems[e.ItemID]; ok && it.kind == "command" {
			it.cmd.Output += e.Delta
		}
	case FileChangeEvent:
		if e.Status == "" || e.Status == "running" {
			it := ensure(e.ItemID, "file_change")
			if it != nil {
				it.fileChange = e
			}
		} else {
			remove(e.ItemID)
		}
	case MCPToolEvent:
		if e.Status == "" || e.Status == "running" {
			it := ensure(e.ItemID, "mcp_tool")
			if it != nil {
				it.mcpTool = e
			}
		} else {
			remove(e.ItemID)
		}
	case WebSearchEvent:
		if e.Status == "" || e.Status == "running" {
			it := ensure(e.ItemID, "web_search")
			if it != nil {
				it.webSearch = e
			}
		} else {
			remove(e.ItemID)
		}
	case PlanEvent:
		kind := "plan"
		if e.Source == "proposed" {
			kind = "proposed_plan"
		}
		if e.Status == "" || e.Status == "running" {
			it := ensure(e.ItemID, kind)
			if it != nil {
				it.plan = e
			}
		} else {
			remove(e.ItemID)
		}
	case ImageViewEvent:
		if e.Status == "" || e.Status == "running" {
			it := ensure(e.ItemID, "image_view")
			if it != nil {
				it.imageView = e
			}
		} else {
			remove(e.ItemID)
		}
	case SubagentEvent:
		if e.Status == "" || e.Status == "spawning" || e.Status == "running" {
			it := ensure(e.ItemID, "subagent")
			if it != nil {
				it.subagent = e
			}
		} else {
			remove(e.ItemID)
		}
	}
}

func (c *TurnController) settleOpenItems(reason string) {
	c.turn.mu.Lock()
	order := c.turn.openOrder
	items := c.turn.openItems
	c.turn.openOrder = nil
	c.turn.openItems = make(map[string]*openTrackedItem)
	c.turn.mu.Unlock()

	if len(items) == 0 {
		return
	}
	stepStatus := "completed"
	if reason == "interrupted" || reason == "steered" {
		stepStatus = "interrupted"
	} else if reason == "failed" {
		stepStatus = "failed"
	}

	for _, id := range order {
		it, ok := items[id]
		if !ok {
			continue
		}
		switch it.kind {
		case "thought":
			c.sess.emit(ThoughtCompletedEvent{
				SessionID: c.turn.sessionID,
				TurnID:    c.turn.turnID,
				ItemID:    id,
				Summary:   it.summary,
				Text:      it.textBuf.String(),
			})
		case "text":
			c.sess.emit(TextCompletedEvent{
				SessionID: c.turn.sessionID,
				TurnID:    c.turn.turnID,
				ItemID:    id,
				Phase:     it.phase,
				Text:      it.textBuf.String(),
			})
		case "command":
			ev := it.cmd
			ev.SessionID = c.turn.sessionID
			ev.TurnID = c.turn.turnID
			ev.ItemID = id
			ev.Status = stepStatus
			if ev.ExitCode == nil {
				code := int32(0)
				if stepStatus != "completed" {
					code = -1
				}
				ev.ExitCode = &code
			}
			c.sess.emit(ev)
		case "file_change":
			ev := it.fileChange
			ev.SessionID = c.turn.sessionID
			ev.TurnID = c.turn.turnID
			ev.ItemID = id
			ev.Status = stepStatus
			c.sess.emit(ev)
		case "mcp_tool":
			ev := it.mcpTool
			ev.SessionID = c.turn.sessionID
			ev.TurnID = c.turn.turnID
			ev.ItemID = id
			ev.Status = stepStatus
			c.sess.emit(ev)
		case "web_search":
			ev := it.webSearch
			ev.SessionID = c.turn.sessionID
			ev.TurnID = c.turn.turnID
			ev.ItemID = id
			ev.Status = stepStatus
			c.sess.emit(ev)
		case "plan", "proposed_plan":
			ev := it.plan
			ev.SessionID = c.turn.sessionID
			ev.TurnID = c.turn.turnID
			ev.ItemID = id
			ev.Status = stepStatus
			c.sess.emit(ev)
		case "image_view":
			ev := it.imageView
			ev.SessionID = c.turn.sessionID
			ev.TurnID = c.turn.turnID
			ev.ItemID = id
			ev.Status = stepStatus
			c.sess.emit(ev)
		case "subagent":
			ev := it.subagent
			ev.SessionID = c.turn.sessionID
			ev.TurnID = c.turn.turnID
			ev.ItemID = id
			ev.Status = stepStatus
			c.sess.emit(ev)
		}
	}
}

func (c *TurnController) acceptSteer(in TurnInput) {
	c.settleOpenItems("steered")
	c.interruptChildSubagents()

	c.turn.mu.Lock()
	c.turn.steerSeq++
	seq := c.turn.steerSeq
	c.turn.mu.Unlock()

	itemID := fmt.Sprintf("user-%s-steer-%d", c.turn.turnID, seq)
	in.SessionID = c.turn.sessionID
	in.TurnID = c.turn.turnID
	c.sess.emit(SteerReceivedEvent{
		SessionID: c.turn.sessionID,
		TurnID:    c.turn.turnID,
		ItemID:    itemID,
		Input:     in,
	})
}
