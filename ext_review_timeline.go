package main

import (
	"strings"

	"github.com/egoist/mygo/ui/markdown/parser"

	"kong/internal/agentsvc"
	"kong/internal/kongd"
	"kong/locales"
)

// Keep legacy links as display data. The provider's transcript is also used for
// copying, rewinding and exporting, and must retain the original message.
type ryugiMessageLinks struct {
	text  string
	cards []*agentRenderItem
}

func (item *agentRenderItem) legacyReviewCards() []*agentRenderItem {
	if item.Kind != "assistant" || !item.Completed || !strings.Contains(item.Text, ":273") {
		return nil
	}
	if item.reviewLinks != nil && item.reviewLinks.text == item.Text {
		return item.reviewLinks.cards
	}
	links := &ryugiMessageLinks{text: item.Text}
	item.reviewLinks = links
	doc := parser.Parse(item.Text)
	for i := 0; i < doc.Len(); i++ {
		for _, span := range doc.Inlines(i) {
			if span.Kind != parser.Link || span.Pending {
				continue
			}
			kind, slug, ok := kongd.ParseRyugiArtifactURL(span.Dest)
			if !ok || (kind != "document" && kind != "artboard") {
				continue
			}
			id := "art-ryugi-" + kind + "-" + slug
			links.cards = append(links.cards, &agentRenderItem{
				ID: "artitem-" + id, Kind: agentsvc.TurnItemKindExtensionArtifact,
				TurnID: item.TurnID, Completed: true, Status: "completed",
				CompletedAtMs: item.CompletedAtMs,
				ArtifactCard: &agentsvc.ArtifactCardMeta{
					ID: id, PluginID: "ryugi", Kind: kind, Slug: slug, Title: kind + " / " + slug, Status: "ready",
				},
			})
		}
	}
	return links.cards
}

func (sv *agentSessionView) ryugiReviewItem(kind, slug string) *agentRenderItem {
	return sv.ryugiReviewItems[kind+"/"+slug]
}

func ryugiReviewStatus(card *agentsvc.ArtifactCardMeta, tx locales.Messages) string {
	if card == nil || card.Status != "submitted" {
		return ""
	}
	if card.Feedback != nil && card.Feedback.Summary != "" {
		return tx.ExtArtifactSubmittedSummary(card.Feedback.Summary)
	}
	return tx.ExtArtifactSubmitted()
}

// Merge a verified submission or its matching withdrawal into the displayed
// card. Other events keep their own chronological entry.
func mergeRyugiReviewEvent(slot *agentRenderItem, ev *agentsvc.ExtensionEventMeta) bool {
	card := ev.Artifact
	if ev.Withdrawal != nil {
		if !slot.ArtifactCard.Feedback.MatchesWithdrawal(ev.Withdrawal) {
			return true // An earlier withdrawal has already been superseded.
		}
	} else if card.Status != "submitted" || card.Feedback == nil {
		return false
	}
	at := card.UpdatedAtMs
	if card.Feedback != nil {
		at = max(at, card.Feedback.SubmittedAtMs)
	}
	if at >= slot.ArtifactCard.UpdatedAtMs {
		updated := slot.ArtifactCard.Clone()
		updated.Status, updated.Feedback, updated.UpdatedAtMs = card.Status, card.Feedback, at
		slot.ArtifactCard = updated
	}
	return true
}

// Older transcripts can contain both a Hub URL and a named CLI card. A
// later receipt may be the first record that relates those two identifiers.
func ryugiReviewAliases(items []*agentRenderItem) map[string]string {
	var aliases map[string]string
	for _, item := range items {
		if item == nil {
			continue
		}
		card := item.ArtifactCard
		if card == nil && item.ExtensionEvent != nil {
			card = item.ExtensionEvent.Artifact
		}
		if card == nil || card.OpaqueID == "" || !isInlineRyugiArtifact(card) {
			continue
		}
		if aliases == nil {
			aliases = make(map[string]string)
		}
		aliases[card.Kind+"/"+card.OpaqueID] = card.Kind + "/" + card.Slug
	}
	return aliases
}

// Build once with the display-turn cache. One slot per artifact preserves its
// first chronological position even when a later turn announces an update.
func (sv *agentSessionView) projectRyugiReviews() []*agentRenderItem {
	sv.latestRyugiReview = nil
	clear(sv.ryugiReviewItems)
	var out []*agentRenderItem
	type candidate struct {
		slot *agentRenderItem
		at   int64
		row  int
	}
	var candidates []candidate
	lastUserRow := -1
	var lastUserAtMs int64
	var aliases map[string]string
	find := func(card *agentsvc.ArtifactCardMeta) *agentRenderItem {
		path := card.Kind + "/" + card.Slug
		if canonical := aliases[path]; canonical != "" {
			path = canonical
		}
		return sv.ryugiReviewItems[path]
	}
	index := func(slot *agentRenderItem, card *agentsvc.ArtifactCardMeta) {
		path := card.Kind + "/" + card.Slug
		sv.ryugiReviewItems[path] = slot
		if canonical := aliases[path]; canonical != "" {
			sv.ryugiReviewItems[canonical] = slot
		}
		if card.OpaqueID != "" {
			sv.ryugiReviewItems[card.Kind+"/"+card.OpaqueID] = slot
		}
	}
	add := func(item *agentRenderItem, legacy bool, row int) {
		card := item.ArtifactCard
		slot := find(card)
		if slot == nil {
			projected := *item
			slot = &projected
			out = append(out, slot)
		} else if !legacy {
			slot.ArtifactCard = card
			slot.Text, slot.Status = item.Text, item.Status
		}
		index(slot, card)
		at := max(card.UpdatedAtMs, card.CreatedAtMs, item.CompletedAtMs)
		candidates = append(candidates, candidate{slot, at, row})
	}
	for i, it := range sv.items {
		if it == nil {
			if out != nil {
				out = append(out, it)
			}
			continue
		}
		if it.Kind == "user" {
			lastUserRow, lastUserAtMs = i, max(it.SentAtMs, it.StartedAtMs)
		}
		legacy := it.legacyReviewCards()
		structured := it.Kind == agentsvc.TurnItemKindExtensionArtifact && isInlineRyugiArtifact(it.ArtifactCard)
		if out == nil {
			if !structured && len(legacy) == 0 {
				continue
			}
			out = make([]*agentRenderItem, i, len(sv.items)+len(legacy))
			copy(out, sv.items[:i])
			aliases = ryugiReviewAliases(sv.items)
			if sv.ryugiReviewItems == nil {
				sv.ryugiReviewItems = make(map[string]*agentRenderItem)
			}
		}
		if structured {
			add(it, false, i)
			continue
		}
		if ev := it.ExtensionEvent; ev != nil && isInlineRyugiArtifact(ev.Artifact) {
			if slot := find(ev.Artifact); slot != nil && mergeRyugiReviewEvent(slot, ev) {
				index(slot, ev.Artifact)
				if ev.Withdrawal != nil && slot.ArtifactCard.Feedback == nil && slot.ArtifactCard.UpdatedAtMs == ev.Artifact.UpdatedAtMs {
					candidates = append(candidates, candidate{slot, ev.Artifact.UpdatedAtMs, i})
				}
				continue
			}
		}
		out = append(out, it)
		for _, card := range legacy {
			add(card, true, i)
		}
	}
	var latestAtMs int64
	for _, c := range candidates {
		if c.row < lastUserRow && (lastUserAtMs == 0 || c.at <= lastUserAtMs) {
			continue
		}
		switch c.slot.ArtifactCard.Status {
		case "", "ready", "review_requested", "commented":
			if c.at == 0 || c.at >= latestAtMs {
				sv.latestRyugiReview, latestAtMs = c.slot, c.at
			}
		}
	}
	if out == nil {
		return sv.items
	}
	return out
}
