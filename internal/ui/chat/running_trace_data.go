package chat

import (
	"slices"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	companionui "kong/internal/ui/chat/companion"
)

// focusedTraceData is what a running turn shows, sorted by where it stands.
type focusedTraceData struct {
	leadingScheduler  []AgentTimelineGroup
	foldedText        []AgentTimelineGroup
	inlineText        []AgentTimelineGroup
	trailingScheduler []AgentTimelineGroup
	chronological     []*AgentRenderItem
	activeSubagents   []*AgentRenderItem
	bgRunning         []*AgentRenderItem
	deliverables      []*AgentRenderItem
	activeTool        *AgentRenderItem
	workStats         agentWorkGroupStats
	activeSubKeys     map[string]bool
	totalSubagents    int
	settledSubagents  int
}

func (a *Controller) collectFocusedTraceData(groups []AgentTimelineGroup) focusedTraceData {
	var d focusedTraceData
	d.activeSubKeys = make(map[string]bool)
	lastTextIdx, texts, steps := -1, 0, 0
	for i, g := range groups {
		if g.Kind != AgentTimelineText {
			steps += len(g.Items)
		} else if len(g.Items) > 0 && strings.TrimSpace(g.Items[0].Text) != "" {
			lastTextIdx = i
			texts++
		}
	}
	d.foldedText = make([]AgentTimelineGroup, 0, texts)
	d.chronological = make([]*AgentRenderItem, 0, steps)
	seenNonScheduler := false
	for i, g := range groups {
		switch g.Kind {
		case AgentTimelineSchedulerEvent, agentTimelineAnsweredInput:
			if !seenNonScheduler {
				d.leadingScheduler = append(d.leadingScheduler, g)
			} else {
				d.trailingScheduler = append(d.trailingScheduler, g)
			}
		case agentTimelineSubagents:
			seenNonScheduler = true
			appendTraceItems(&d.chronological, g.Items)
		case AgentTimelineText:
			if len(g.Items) == 0 || strings.TrimSpace(g.Items[0].Text) == "" {
				continue
			}
			seenNonScheduler = true
			if i == lastTextIdx || AgentIsRichCommentary(g.Items[0].Text) {
				d.inlineText = append(d.inlineText, g)
			} else {
				d.foldedText = append(d.foldedText, g)
			}
		default:
			if g.Kind == AgentTimelineTools && len(g.Items) == 1 && g.Items[0] != nil && g.Items[0].Kind == "plan" {
				seenNonScheduler = true
				d.inlineText = append(d.inlineText, g)
				continue
			}
			seenNonScheduler = true
			appendTraceItems(&d.chronological, g.Items)
		}
	}
	for _, it := range d.chronological {
		if it.Kind != "subagent" {
			continue
		}
		d.totalSubagents++
		isActive := !it.Completed || agentproto.IsSubagentActiveStatus(it.Status)
		if a.Host != nil && a.Host.Companion() != nil {
			compIt := ToCompanionRenderItem(it)
			meta, sess := a.Host.Companion().SubagentMetaForItem(compIt)
			isActive = agentproto.IsSubagentActiveStatus(companionui.SubagentEffectiveStatus(compIt, meta, sess))
		}
		if isActive {
			d.activeSubagents = append(d.activeSubagents, it)
			if k := agentchat.ItemKey(it); k != "" {
				d.activeSubKeys[k] = true
			}
		} else {
			d.settledSubagents++
		}
	}
	nonSub := d.chronological
	if d.totalSubagents > 0 {
		nonSub = traceItemsExcept(d.chronological, func(it *AgentRenderItem) bool { return it.Kind == "subagent" })
	}
	d.activeTool = agentLatestActiveWorkItem(nonSub)
	d.workStats = inspectAgentWorkGroup(nonSub)
	d.bgRunning = agentBackgroundRunningItems(nonSub)
	d.deliverables = agentGroupCollapsedDeliverableItems(nonSub)
	return d
}

func appendTraceItems(to *[]*AgentRenderItem, items []*AgentRenderItem) {
	for _, it := range items {
		if it != nil {
			*to = append(*to, it)
		}
	}
}

// traceItemsExcept returns items without those that are out, and items itself
// when there are none.
func traceItemsExcept(items []*AgentRenderItem, out func(*AgentRenderItem) bool) []*AgentRenderItem {
	first := slices.IndexFunc(items, out)
	if first < 0 {
		return items
	}
	kept := append(make([]*AgentRenderItem, 0, len(items)-1), items[:first]...)
	for _, it := range items[first+1:] {
		if !out(it) {
			kept = append(kept, it)
		}
	}
	return kept
}
