package chat

import (
	"time"

	"github.com/egoist/mygo/ui"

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

func AgentLiveThinkingRawElapsedMs(c *ui.Context, gs *AgentTimelineGroupState, activeID string, items []*AgentRenderItem) int64 {
	if gs.activeItemID != activeID || gs.started.IsZero() {
		start := c.Now()
		for i := len(items) - 1; i >= 0; i-- {
			if items[i] == nil {
				continue
			}
			ts := items[i].StartedAtMs
			if ts <= 0 {
				ts = items[i].SentAtMs
			}
			if ts > 0 {
				start = time.UnixMilli(ts)
				break
			}
		}
		gs.activeItemID = activeID
		gs.started = start
	}
	elapsedMs := c.Now().Sub(gs.started).Milliseconds()
	if elapsedMs < 0 {
		elapsedMs = 0
	}
	if !c.WindowHidden() {
		now := c.Now()
		if gs.nextTick.IsZero() || !now.Before(gs.nextTick) {
			gs.nextTick = now.Add(time.Second)
			c.After(time.Second)
		}
	}
	return elapsedMs
}

func AgentLiveGroupElapsedMs(c *ui.Context, gs *AgentTimelineGroupState, groupID string, items []*AgentRenderItem) int64 {
	if gs.activeItemID != groupID || gs.started.IsZero() {
		start := c.Now()
		var sumMs int64
		for _, it := range items {
			if it == nil {
				continue
			}
			if it.DurationMs > 0 {
				sumMs += it.DurationMs
			}
			ts := it.StartedAtMs
			if ts <= 0 {
				ts = it.SentAtMs
			}
			if ts > 0 {
				t := time.UnixMilli(ts)
				if t.Before(start) {
					start = t
				}
			}
		}
		if sumMs > 0 && c.Now().Sub(start).Milliseconds() < sumMs {
			start = c.Now().Add(-time.Duration(sumMs) * time.Millisecond)
		}
		gs.activeItemID = groupID
		gs.started = start
	}
	elapsedMs := c.Now().Sub(gs.started).Milliseconds()
	if elapsedMs < 0 {
		elapsedMs = 0
	}
	var sumMs int64
	for _, it := range items {
		if it != nil && it.DurationMs > 0 {
			sumMs += it.DurationMs
		}
	}
	if sumMs > elapsedMs {
		elapsedMs = sumMs
	}
	if !c.WindowHidden() {
		now := c.Now()
		if gs.nextTick.IsZero() || !now.Before(gs.nextTick) {
			gs.nextTick = now.Add(time.Second)
			c.After(time.Second)
		}
	}
	return elapsedMs
}
