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
			return cleanAgentLabel(AgentSessionTitleText(qt.Prompt))
		}
		return a.agentPromptReferenceLabel(tx, refs[0])
	}
	trimmed := strings.TrimSpace(qt.Prompt)
	if trimmed != "" {
		collapsed := strings.Join(strings.Fields(trimmed), " ")
		if collapsed != "" {
			return cleanAgentLabel(collapsed)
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
// transcript helper, or through the citation chip renderer when the line
// carries inline references.
const maxQueuedTurnPreviewRunes = 240

func (a *Controller) agentQueuedTurnPreviewLine(qt agentproto.QueuedTurn) string {
	text := a.agentQueuedTurnPreviewSource(qt)
	if text == "" {
		return ""
	}
	cut := false
	if nl := strings.IndexByte(text, '\n'); nl >= 0 {
		text = strings.TrimSpace(text[:nl])
		cut = true
	}
	// A serialized reference must stay whole. Cutting one apart leaves text that
	// can no longer be parsed back into a chip, so the collapsed queue row would
	// show raw JSON instead of the referenced session.
	if refs := CollectAgentPromptReferences(text); len(refs) > 0 {
		last := refs[len(refs)-1]
		tail := strings.TrimSpace(text[last.End:])
		if tail == "" {
			if cut {
				return text[:last.End] + "…"
			}
			return text[:last.End]
		}
		if runes := []rune(tail); len(runes) > maxQueuedTurnPreviewRunes {
			tail = strings.TrimSpace(string(runes[:maxQueuedTurnPreviewRunes-3])) + "…"
			cut = false
		}
		if cut {
			tail += "…"
		}
		return text[:last.End] + tail
	}
	runes := []rune(text)
	if len(runes) > maxQueuedTurnPreviewRunes {
		return strings.TrimSpace(string(runes[:maxQueuedTurnPreviewRunes-3])) + "…"
	}
	if cut {
		return text + "…"
	}
	return text
}
