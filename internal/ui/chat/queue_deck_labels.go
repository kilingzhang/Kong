package chat

import (
	"slices"
	"strings"

	"kong/internal/agentproto"
	"kong/locales"
)

func (a *Controller) agentQueuedTurnLabel(tx locales.Messages, qt agentproto.QueuedTurn) string {
	if refs := CollectAgentPromptReferences(qt.Prompt); len(refs) > 0 {
		// An attached file is short enough to keep the typed request beside it.
		if slices.ContainsFunc(refs, func(ref AgentPromptReference) bool { return ref.Citation.IsFile() }) {
			return strings.Join(strings.Fields(AgentSessionTitleText(qt.Prompt)), " ")
		}
		return a.agentPromptReferenceLabel(tx, refs[0])
	}
	trimmed := strings.TrimSpace(qt.Prompt)
	if trimmed != "" {
		collapsed := strings.Join(strings.Fields(trimmed), " ")
		if collapsed != "" {
			return collapsed
		}
	}
	if label := AgentOptimisticMediaLabel("", qt.Media, qt.Attachments); label != "" {
		return label
	}
	if len(qt.Skills) > 0 {
		return "$" + qt.Skills[0].Name
	}
	if len(qt.Mentions) > 0 {
		return "@" + qt.Mentions[0].Name
	}
	return "…"
}

func (a *Controller) agentQueuedTurnPreviewSource(qt agentproto.QueuedTurn) string {
	return strings.TrimSpace(qt.Prompt)
}

// agentQueuedTurnPreviewLine keeps the first visual line of a queued prompt as
// Markdown source. Collapsed queue rows render this through the shared
// transcript helper instead of flattening syntax into plain text.
func (a *Controller) agentQueuedTurnPreviewLine(qt agentproto.QueuedTurn) string {
	text := a.agentQueuedTurnPreviewSource(qt)
	if text == "" {
		return ""
	}
	if nl := strings.IndexByte(text, '\n'); nl >= 0 {
		return strings.TrimSpace(text[:nl]) + "…"
	}
	runes := []rune(text)
	const maxRunes = 240
	if len(runes) > maxRunes {
		return strings.TrimSpace(string(runes[:maxRunes-3])) + "…"
	}
	return text
}
