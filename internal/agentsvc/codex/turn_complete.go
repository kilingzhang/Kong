//go:build !ios && !android

package codex

import (
	"context"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/redact"
	"strings"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
)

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
	turnStatus := normalizedTurnStatus(n.Turn.Status)
	d.svc.SettleAbortedCompactionItems(sess.ID, n.ThreadID, n.Turn.ID, compactionTerminalStatusFromTurn(n.Turn.Status))
	settled := d.turnTrack.settleTurn(n.ThreadID, n.Turn.ID, turnStatus, n.Turn.Items)
	for _, cid := range settled.discardSteerIDs {
		d.svc.RemoveSteeredTurnMarker(sess.ID, cid)
	}
	for _, u := range settled.unfinishedItems {
		uCopy := u
		uCopy.Status = turnStatus
		if uCopy.CompletedAtMs <= 0 {
			uCopy.CompletedAtMs = time.Now().UnixMilli()
		}
		d.emitForResolvedSession(sess.ID, n.ThreadID, agentproto.SessionEvent{
			Type:           "item_completed",
			SessionID:      sess.ID,
			ThreadID:       n.ThreadID,
			TurnID:         n.Turn.ID,
			ItemID:         uCopy.ID,
			Status:         uCopy.Kind,
			Phase:          uCopy.Phase,
			Text:           uCopy.Text,
			ThoughtSummary: uCopy.ThoughtSummary,
			ThoughtText:    uCopy.ThoughtText,
			Item:           &uCopy,
		})
	}
	var cancelledCmds []agentproto.TurnItem
	if len(settled.openCommands) > 0 {
		cancelledCmds = d.settleOpenCommandsOnTurnEnd(sess.ID, n.ThreadID, n.Turn.ID, settled.openCommands)
	}
	durMs := derefInt64Ptr(n.Turn.DurationMs)
	errMsg := ""
	if n.Turn.Error != nil {
		errMsg = n.Turn.Error.Message
		if formatted, ok := FormatManagedRequirementError(errMsg); ok {
			errMsg = formatted
		}
	}
	completedTurnItems := d.collectCompletedTurnItems(sess, n, durMs, errMsg, settled, cancelledCmds)
	if openSess := d.resolveSessionByIDOrThread(sess.ID, n.ThreadID); openSess != nil {
		openSess.clearActiveTurn()
	}
	d.emitForResolvedSession(sess.ID, n.ThreadID, agentproto.SessionEvent{
		Type:            "turn_completed",
		SessionID:       sess.ID,
		ThreadID:        n.ThreadID,
		TurnID:          n.Turn.ID,
		Status:          string(n.Turn.Status),
		DurationMs:      durMs,
		Error:           errMsg,
		PromptDropped:   settled.promptDropped,
		DiscardSteerIDs: settled.discardSteerIDs,
		DiscardItemIDs:  settled.discardItemIDs,
		TurnItems:       completedTurnItems,
	})
}

func (d *Driver) onStandaloneTurnCompleted(n protocol.TurnCompletedNotification) {
	sess, isSubagent := d.resolveSessionByThreadID(n.ThreadID)
	if sess == nil {
		return
	}
	status := normalizedTurnStatus(n.Turn.Status)
	if isSubagent {
		d.turnTrack.settleTurn(n.ThreadID, n.Turn.ID, status, n.Turn.Items)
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
	settled := d.turnTrack.settleTurn(n.ThreadID, n.Turn.ID, status, n.Turn.Items)
	for _, u := range settled.unfinishedItems {
		uCopy := u
		uCopy.Status = status
		if uCopy.CompletedAtMs <= 0 {
			uCopy.CompletedAtMs = time.Now().UnixMilli()
		}
		sess.emitSessionEvent(agentproto.SessionEvent{
			Type:           "item_completed",
			ThreadID:       n.ThreadID,
			TurnID:         n.Turn.ID,
			ItemID:         uCopy.ID,
			Status:         uCopy.Kind,
			Phase:          uCopy.Phase,
			Text:           uCopy.Text,
			ThoughtSummary: uCopy.ThoughtSummary,
			ThoughtText:    uCopy.ThoughtText,
			Item:           &uCopy,
		})
	}
	turns := convertProtocolTurns(n.ThreadID, []protocol.Turn{n.Turn}, func(tid string, item protocol.ThreadItem) {
		d.recordChildThreadsFromItem(tid, item)
	})
	var items []agentproto.TurnItem
	if len(turns) == 1 {
		items = filterSettledTurnItems(turns[0].Items, settled)
	} else {
		items = filterSettledTurnItems(nil, settled)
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
		if formatted, ok := FormatManagedRequirementError(errMsg); ok {
			errMsg = formatted
		}
	}
	sess.clearActiveTurn()
	sess.emitSessionEvent(agentproto.SessionEvent{
		Type:            "turn_completed",
		ThreadID:        n.ThreadID,
		TurnID:          n.Turn.ID,
		Status:          status,
		DurationMs:      derefInt64Ptr(n.Turn.DurationMs),
		Error:           errMsg,
		PromptDropped:   settled.promptDropped,
		DiscardSteerIDs: settled.discardSteerIDs,
		DiscardItemIDs:  settled.discardItemIDs,
		TurnItems:       items,
	})
}

func filterSettledTurnItems(items []agentproto.TurnItem, settled codexTurnSettleResult) []agentproto.TurnItem {
	var discard map[string]bool
	if len(settled.discardItemIDs) > 0 || len(settled.discardSteerIDs) > 0 {
		discard = make(map[string]bool, len(settled.discardItemIDs)+len(settled.discardSteerIDs))
		for _, id := range settled.discardItemIDs {
			discard[id] = true
		}
		for _, id := range settled.discardSteerIDs {
			discard[id] = true
		}
	}
	out := make([]agentproto.TurnItem, 0, len(items)+len(settled.retryItems))
	seen := make(map[string]bool, len(items)+len(settled.retryItems))
	for _, it := range items {
		if discard[it.ID] {
			continue
		}
		if settled.promptDropped && it.Kind == "user" && it.Phase != "steer" {
			continue
		}
		out = append(out, it)
		if it.ID != "" {
			seen[it.ID] = true
		}
	}
	for _, r := range settled.retryItems {
		if r.ID != "" && seen[r.ID] {
			continue
		}
		out = append(out, r)
	}
	return out
}

func (d *Driver) collectCompletedTurnItems(sess agentproto.Session, n protocol.TurnCompletedNotification, durMs int64, errMsg string, settled codexTurnSettleResult, extraItems []agentproto.TurnItem) []agentproto.TurnItem {
	turnTurns := convertTurns([]protocol.Turn{n.Turn})
	if len(turnTurns) != 1 {
		return nil
	}
	d.enrichHydratedTurns(sess.ID, n.ThreadID, []protocol.Turn{n.Turn}, turnTurns)
	d.svc.OverlayHydratedTurnMeta(sess.ID, clientIDMapFromTurns([]protocol.Turn{n.Turn}), turnTurns)
	d.svc.ApplyFoldedSubagentTurns(sess, "", turnTurns, extractFoldedSubagentTurns(n.ThreadID, []protocol.Turn{n.Turn}, turnTurns))
	agentsvc.StripConversationContextFromTurns(turnTurns, sess)
	turnTurns[0].Items = filterSettledTurnItems(turnTurns[0].Items, settled)
	if len(extraItems) > 0 {
		seen := make(map[string]bool, len(turnTurns[0].Items))
		for _, it := range turnTurns[0].Items {
			if it.ID != "" {
				seen[it.ID] = true
			}
		}
		for _, extra := range extraItems {
			if extra.ID == "" || !seen[extra.ID] {
				turnTurns[0].Items = append(turnTurns[0].Items, extra)
				if extra.ID != "" {
					seen[extra.ID] = true
				}
			}
		}
	}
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

func (d *Driver) settleOpenCommandsOnTurnEnd(sessionID, threadID, turnID string, cmds []agentproto.TurnItem) []agentproto.TurnItem {
	if d == nil || len(cmds) == 0 {
		return nil
	}
	proc, _, live := d.currentProc()
	if !live || proc == nil || proc.Client == nil {
		for _, cmd := range cmds {
			d.turnTrack.trackUnknownCommand(threadID, cmd)
		}
		return nil
	}
	rpcCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	terms, err := proc.Client.Thread.ListBackgroundTerminals(rpcCtx, protocol.ThreadBackgroundTerminalsListParams{
		ThreadID: threadID,
	})
	if err != nil {
		for _, cmd := range cmds {
			d.turnTrack.trackUnknownCommand(threadID, cmd)
		}
		return nil
	}
	activeIDs := make(map[string]bool, len(terms))
	for _, term := range terms {
		if pid := strings.TrimSpace(term.ProcessID); pid != "" {
			activeIDs[pid] = true
		}
	}
	claimed := make(map[string]bool)
	for _, cmd := range cmds {
		if cmd.ProcessID != "" && activeIDs[cmd.ProcessID] {
			claimed[cmd.ProcessID] = true
		}
	}
	unclaimedLive := false
	for pid := range activeIDs {
		if !claimed[pid] {
			unclaimedLive = true
			break
		}
	}
	nowMs := time.Now().UnixMilli()
	var cancelled []agentproto.TurnItem
	for _, cmd := range cmds {
		stillRunning := activeIDs[cmd.ID] || (cmd.ProcessID != "" && activeIDs[cmd.ProcessID])
		if cmd.ProcessID == "" && !stillRunning {
			stillRunning = unclaimedLive
		}
		if stillRunning {
			d.turnTrack.trackUnknownCommand(threadID, cmd)
			continue
		}
		cmdCopy := cmd
		cmdCopy.Status = "cancelled"
		if cmdCopy.CompletedAtMs <= 0 {
			cmdCopy.CompletedAtMs = nowMs
		}
		d.turnTrack.trackUnknownCommand(threadID, cmdCopy)
		cancelled = append(cancelled, cmdCopy)
		d.emitForResolvedSession(sessionID, threadID, agentproto.SessionEvent{
			Type:      "item_completed",
			SessionID: sessionID,
			ThreadID:  threadID,
			TurnID:    turnID,
			ItemID:    cmdCopy.ID,
			Status:    cmdCopy.Kind,
			Text:      cmdCopy.Text,
			Item:      &cmdCopy,
		})
	}
	return cancelled
}
