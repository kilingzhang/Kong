//go:build !ios && !android

package agentsvc

import (
	"kong/internal/agentproto"
	"strings"
)

func normalizeSystemEventTurnItem(ti *agentproto.TurnItem) bool {
	if ti == nil || ti.Kind != "user" || ti.Phase == "steer" {
		return false
	}
	ev, ok := agentproto.ParseSystemEventPrompt(ti.Text)
	if !ok {
		return false
	}
	ti.Kind = agentproto.TurnItemKindNotification
	ti.Source = ev.Kind
	ti.Phase = ""
	ti.Status = firstNonEmptyString(ev.Status, agentproto.SubagentStatusCompleted)
	ti.Text = firstNonEmptyString(ev.Title, ev.Detail)
	ti.Query = strings.TrimSpace(ev.SourceSessionID)
	ti.Cwd = strings.TrimSpace(ev.Detail)
	ti.Output = strings.TrimSpace(ev.Body)
	ti.Attachments = nil
	ti.Media = nil
	ti.Skills = nil
	ti.Mentions = nil
	return true
}
