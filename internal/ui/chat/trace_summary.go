package chat

import (
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/chat/toolcards"
	"kong/locales"
	"strings"
)

type agentLiveThoughtSpan struct {
	key        string
	activeID   string
	items      []*AgentRenderItem
	durationMs int64
	running    bool
}

func agentThoughtHasRenderableContent(it *AgentRenderItem) bool {
	if it == nil || it.Kind != "thought" {
		return false
	}
	return strings.TrimSpace(it.ThoughtSummary) != "" ||
		strings.TrimSpace(it.ThoughtText) != "" ||
		it.DetailMeta.DetailTruncated
}

func agentItemSupersedesLiveThought(it *AgentRenderItem) bool {
	if it == nil {
		return false
	}
	switch it.Kind {
	case "commentary", "assistant":
		return strings.TrimSpace(it.Text) != "" || it.DetailMeta.DetailTruncated
	case "plan":
		return strings.TrimSpace(it.Text) != "" || it.DetailMeta.DetailTruncated
	case "scheduler_event":
		return !toolcards.IsSuppressedGoalTimelineEvent(ToToolCardItem(it))
	case agentproto.TurnItemKindSessionProposal:
		return it.SessionProposal != nil
	case agentproto.TurnItemKindAnsweredInput:
		return it.AnsweredInput != nil && len(it.AnsweredInput.Questions) > 0
	}
	return false
}

// latestLiveThoughtSpan returns the turn's latest contiguous non-empty thought
// span if no subsequent inline prose or milestone card has superseded it.
func latestLiveThoughtSpan(items []*AgentRenderItem) agentLiveThoughtSpan {
	lastStart, lastEnd := -1, -1
	curStart := -1
	for i, it := range items {
		if it == nil {
			continue
		}
		if it.Kind == "thought" {
			if agentThoughtHasRenderableContent(it) {
				if curStart < 0 {
					curStart = i
				}
				lastStart, lastEnd = curStart, i+1
			}
			continue
		}
		curStart = -1
	}
	if lastStart < 0 {
		return agentLiveThoughtSpan{}
	}
	hasLaterItem := false
	for m := lastEnd; m < len(items); m++ {
		it := items[m]
		if it == nil {
			continue
		}
		hasLaterItem = true
		if agentItemSupersedesLiveThought(it) {
			return agentLiveThoughtSpan{}
		}
	}
	var span []*AgentRenderItem
	var durationMs int64
	var fallbackMs int64
	anyRunning := false
	for _, it := range items[lastStart:lastEnd] {
		if !agentThoughtHasRenderableContent(it) {
			continue
		}
		span = append(span, it)
		if !it.Completed || it.Status == "running" {
			anyRunning = true
		}
		if it.DurationMs > 0 {
			durationMs += it.DurationMs
		} else if it.StartedAtMs > 0 && it.CompletedAtMs > it.StartedAtMs {
			fallbackMs += it.CompletedAtMs - it.StartedAtMs
		}
	}
	if len(span) == 0 {
		return agentLiveThoughtSpan{}
	}
	if durationMs <= 0 {
		durationMs = fallbackMs
	}
	return agentLiveThoughtSpan{
		key:        agentchat.ItemKey(span[0]),
		activeID:   agentchat.ItemKey(span[len(span)-1]),
		items:      span,
		durationMs: durationMs,
		running:    anyRunning && !hasLaterItem,
	}
}

func AgentToolGroupCounts(items []*AgentRenderItem) (reads, commands, edits int) {
	seenRead := make(map[string]bool)
	seenEdit := make(map[string]bool)
	for _, it := range items {
		if it == nil || it.Kind == "thought" || !agentIsToolTraceItem(it) {
			continue
		}
		switch it.Kind {
		case "command":
			readLike := false
			for _, act := range it.Actions {
				switch act.Kind {
				case "read":
					readLike = true
					if p := strings.TrimSpace(act.Path); p != "" {
						if !seenRead["r:"+p] {
							seenRead["r:"+p] = true
							reads++
						}
					} else {
						reads++
					}
				case "list_files":
					readLike = true
					if p := strings.TrimSpace(act.Path); p != "" {
						if !seenRead["d:"+p] {
							seenRead["d:"+p] = true
							reads++
						}
					} else {
						reads++
					}
				case "search":
					readLike = true
					reads++
				}
			}
			if !readLike {
				commands++
			}
		case "file_change":
			if len(it.Changes) > 0 {
				for _, ch := range it.Changes {
					p := strings.TrimSpace(ch.Path)
					if p == "" {
						p = strings.TrimSpace(ch.MovePath)
					}
					if p != "" {
						if !seenEdit[p] {
							seenEdit[p] = true
							edits++
						}
					} else {
						edits++
					}
				}
			} else {
				edits++
			}
		case "image_view":
			if q := strings.TrimSpace(it.Query); q != "" {
				if !seenRead["i:"+q] {
					seenRead["i:"+q] = true
					reads++
				}
			} else {
				reads++
			}
		case "plan":
		default:
			reads++
		}
	}
	return reads, commands, edits
}

func AgentToolGroupSummary(tx locales.Messages, projectRoot string, items []*AgentRenderItem) string {
	reads, commands, edits := AgentToolGroupCounts(items)
	var parts []string
	if reads > 0 {
		parts = append(parts, tx.AgentGroupExplored(reads))
	}
	if commands > 0 {
		parts = append(parts, tx.AgentGroupRan(commands))
	}
	if edits > 0 {
		parts = append(parts, tx.AgentGroupEdited(edits))
	}
	if len(parts) == 0 {
		for i := len(items) - 1; i >= 0; i-- {
			if items[i] != nil && items[i].Kind != "thought" && items[i].Kind != "compaction" {
				return AgentToolStepLabel(tx, projectRoot, items[i])
			}
		}
		for i := len(items) - 1; i >= 0; i-- {
			if items[i] != nil && items[i].Kind == "compaction" {
				return formatAgentCompactionNoticeText(tx, items[i])
			}
		}
		return tx.AgentThinkingLive()
	}
	return agentUpperFirst(strings.Join(parts, ", "))
}

func agentUpperFirst(s string) string {
	if s == "" {
		return s
	}
	r := []rune(s)
	if r[0] >= 'a' && r[0] <= 'z' {
		r[0] -= 'a' - 'A'
	}
	return string(r)
}
