//go:build !ios && !android

package agentsvc

import (
	"fmt"
	"kong/internal/agentproto"
	"strings"
)

func normalizeSystemEventTurnItem(ti *agentproto.TurnItem) bool {
	if ti == nil || ti.Kind != "user" {
		return false
	}
	evs, ok := agentproto.ParseSystemEventPrompts(ti.Text)
	if !ok || len(evs) == 0 {
		return false
	}
	first := evs[0]
	ti.Kind = agentproto.TurnItemKindNotification
	ti.Source = first.Kind
	ti.Phase = ""
	ti.Attachments = nil
	ti.Media = nil
	ti.Skills = nil
	ti.Mentions = nil
	if len(evs) == 1 {
		ti.SystemEvents = nil
		ti.Status = firstNonEmptyString(first.Status, agentproto.SubagentStatusCompleted)
		ti.Text = firstNonEmptyString(first.Title, first.Detail)
		ti.Query = strings.TrimSpace(first.SourceSessionID)
		ti.Cwd = strings.TrimSpace(first.Detail)
		ti.Output = strings.TrimSpace(first.Body)
		return true
	}

	batch := make([]agentproto.PendingSystemEvent, len(evs))
	for i, ev := range evs {
		batch[i] = agentproto.PendingSystemEvent{
			ID:              fmt.Sprintf("ev-%d", i),
			Kind:            ev.Kind,
			Status:          firstNonEmptyString(ev.Status, agentproto.SubagentStatusCompleted),
			Title:           firstNonEmptyString(ev.Title, ev.Detail),
			SourceSessionID: strings.TrimSpace(ev.SourceSessionID),
			Detail:          strings.TrimSpace(ev.Detail),
			Body:            strings.TrimSpace(ev.Body),
		}
	}
	ti.SystemEvents = batch
	ti.Status = worstBatchSystemEventStatus(batch)
	ti.Text = batch[0].Title
	ti.Query = batch[0].SourceSessionID
	ti.Cwd = batch[0].Detail
	ti.Output = formatBatchedSystemEventFallbackOutput(batch)
	return true
}

func worstBatchSystemEventStatus(batch []agentproto.PendingSystemEvent) string {
	status := agentproto.SubagentStatusCompleted
	for _, ev := range batch {
		switch strings.ToLower(strings.TrimSpace(ev.Status)) {
		case agentproto.SubagentStatusFailed:
			return agentproto.SubagentStatusFailed
		case "interrupted":
			status = "interrupted"
		}
	}
	return status
}

func formatBatchedSystemEventFallbackOutput(batch []agentproto.PendingSystemEvent) string {
	parts := make([]string, 0, len(batch))
	for _, ev := range batch {
		header := strings.TrimSpace(ev.Title)
		body := strings.TrimSpace(ev.Body)
		switch {
		case header != "" && body != "":
			parts = append(parts, header+"\n"+body)
		case body != "":
			parts = append(parts, body)
		case header != "":
			parts = append(parts, header)
		}
	}
	return strings.Join(parts, "\n\n")
}
