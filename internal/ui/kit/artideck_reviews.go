package kit

import (
	"strings"

	"github.com/egoist/mygo/ui/markdown/parser"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
)

// IsInlineArtideckArtifact reports whether card is an inline document or artboard Artideck artifact.
func IsInlineArtideckArtifact(card *agentproto.ArtifactCardMeta) bool {
	if card == nil || strings.TrimSpace(card.Slug) == "" {
		return false
	}
	pluginID := strings.TrimSpace(card.PluginID)
	kind := strings.ToLower(strings.TrimSpace(card.Kind))
	return (pluginID == "" || agentproto.IsArtideckPluginID(pluginID)) && (kind == "document" || kind == "artboard")
}

// ExtractLegacyReviewCards extracts inline Artideck review cards referenced by legacy loopback URLs.
func ExtractLegacyReviewCards(text string) []agentproto.ArtifactCardMeta {
	if !strings.Contains(text, ":273") {
		return nil
	}
	doc := parser.Parse(text)
	var cards []agentproto.ArtifactCardMeta
	for i := 0; i < doc.Len(); i++ {
		for _, span := range doc.Inlines(i) {
			if span.Kind != parser.Link || span.Pending {
				continue
			}
			kind, slug, ok := kongproto.ParseArtideckArtifactURL(span.Dest)
			if !ok || (kind != "document" && kind != "artboard") {
				continue
			}
			id := "art-artideck-" + kind + "-" + slug
			cards = append(cards, agentproto.ArtifactCardMeta{
				ID: id, PluginID: agentproto.ArtideckPluginID, Kind: kind, Slug: slug, Title: kind + " / " + slug, Status: "ready",
			})
		}
	}
	return cards
}

// MergeArtideckReviewEvent merges a verified submission or matching withdrawal
// into current. Other events keep their own chronological entry.
func MergeArtideckReviewEvent(current *agentproto.ArtifactCardMeta, ev *agentproto.ExtensionEventMeta) (updated *agentproto.ArtifactCardMeta, handled bool) {
	if current == nil || ev == nil || ev.Artifact == nil {
		return nil, false
	}
	card := ev.Artifact
	if ev.Withdrawal != nil {
		if !current.Feedback.MatchesWithdrawal(ev.Withdrawal) {
			return nil, true
		}
	} else if card.Status != "submitted" || card.Feedback == nil {
		return nil, false
	}
	at := card.UpdatedAtMs
	if card.Feedback != nil {
		at = max(at, card.Feedback.SubmittedAtMs)
	}
	if at >= current.UpdatedAtMs {
		next := current.Clone()
		next.Status, next.Feedback, next.UpdatedAtMs = card.Status, card.Feedback, at
		return next, true
	}
	return nil, true
}

// IsSchedulerHandoffPromptPrefix reports whether trimmed starts with an internal scheduler prompt.
func IsSchedulerHandoffPromptPrefix(trimmed string) bool {
	return strings.HasPrefix(trimmed, "Execute the approved plan and verify your changes.") ||
		strings.HasPrefix(trimmed, "Executor handed back for planner review. Reason:") ||
		strings.HasPrefix(trimmed, "[plan review]") ||
		strings.HasPrefix(trimmed, "[plan review due]") ||
		strings.HasPrefix(trimmed, "Review the executor's changes") ||
		strings.HasPrefix(trimmed, "<kong_scheduler_context>") ||
		strings.HasPrefix(trimmed, "<kong_handoff_bundle>") ||
		strings.HasPrefix(trimmed, "Coordinate the Swarm collaboration for this goal:") ||
		strings.HasPrefix(trimmed, "Continue working on the active goal (") ||
		strings.HasPrefix(trimmed, "Goal review required (") ||
		strings.HasPrefix(trimmed, "Resume working on the active goal and call goal_complete(")
}
