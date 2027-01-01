package chat

import (
	"slices"
	"time"

	"kong/internal/client/agentchat"
)

type agentWorkGroupStats struct {
	toolCount          int
	compactionCount    int
	thoughtSpans       int
	hasFailed          bool
	failedExitCode     *int32
	failedCount        int
	activeTool         *AgentRenderItem
	activeCompaction   *AgentRenderItem
	lastTool           *AgentRenderItem
	runningTailThought *AgentRenderItem
}

func agentLatestActiveWorkItem(items []*AgentRenderItem) *AgentRenderItem {
	var activeTool *AgentRenderItem
	for i := len(items) - 1; i >= 0; i-- {
		it := items[i]
		if it == nil || it.Kind == "thought" || (it.Kind == "plan" && it.Source != "proposed") || agentchat.ItemBackgroundRunning(it) {
			continue
		}
		if !it.Completed || it.Status == "running" {
			if it.Kind != "compaction" && activeTool == nil {
				activeTool = it
			}
		}
	}
	return activeTool
}

func inspectAgentWorkGroup(items []*AgentRenderItem) agentWorkGroupStats {
	var st agentWorkGroupStats
	inThought := false
	for _, it := range items {
		if it == nil {
			continue
		}
		if it.Kind == "thought" {
			if !inThought && agentThoughtHasRenderableContent(it) {
				st.thoughtSpans++
				inThought = true
			}
			continue
		}
		if it.Kind == "compaction" {
			inThought = false
			st.compactionCount++
			if !it.Completed || it.Status == "running" {
				st.activeCompaction = it
			}
			continue
		}
		inThought = false
		st.toolCount++
		st.lastTool = it
		if !(it.Kind == "plan" && it.Source != "proposed") && (!it.Completed || it.Status == "running") {
			st.activeTool = it
		}
		if it.Status == "failed" || (it.ExitCode != nil && *it.ExitCode != 0) {
			st.hasFailed = true
			st.failedCount++
			if it.ExitCode != nil && *it.ExitCode != 0 {
				st.failedExitCode = it.ExitCode
			}
		}
	}
	for i := len(items) - 1; i >= 0; i-- {
		it := items[i]
		if it == nil {
			continue
		}
		if it.Kind == "thought" && (!it.Completed || it.Status == "running") {
			st.runningTailThought = it
		}
		break
	}
	return st
}

// beganAt is when item began, zero when that is not known.
func beganAt(item *AgentRenderItem) time.Time {
	ms := item.StartedAtMs
	if ms <= 0 {
		ms = item.SentAtMs
	}
	if ms <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms)
}

// clock is since when what is named of goes on. begin says it the first time.
func (gs *AgentTimelineGroupState) clock(of string, begin func() time.Time) time.Time {
	if gs.activeItemID != of || gs.started.IsZero() {
		gs.activeItemID, gs.started = of, begin()
	}
	return gs.started
}

// thinksFor is how many milliseconds the last of items, the thought activeID, goes
// on at now.
func (gs *AgentTimelineGroupState) thinksFor(now time.Time, activeID string, items []*AgentRenderItem) int64 {
	since := gs.clock(activeID, func() time.Time {
		for _, item := range slices.Backward(items) {
			if item == nil {
				continue
			}
			if at := beganAt(item); !at.IsZero() {
				return at
			}
		}
		return now
	})
	return max(0, now.Sub(since).Milliseconds())
}

// worksFor is how many milliseconds the work in items, known as of, goes on at now.
func (gs *AgentTimelineGroupState) worksFor(now time.Time, of string, items []*AgentRenderItem) int64 {
	var sum int64
	for _, item := range items {
		if item != nil && item.DurationMs > 0 {
			sum += item.DurationMs
		}
	}
	since := gs.clock(of, func() time.Time {
		begin := now
		for _, item := range items {
			if item == nil {
				continue
			}
			if at := beganAt(item); !at.IsZero() && at.Before(begin) {
				begin = at
			}
		}
		if before := now.Add(-time.Duration(sum) * time.Millisecond); before.Before(begin) {
			begin = before
		}
		return begin
	})
	return max(sum, now.Sub(since).Milliseconds())
}
