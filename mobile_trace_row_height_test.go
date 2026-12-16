package main

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	chat "kong/internal/ui/chat"
	"kong/internal/ui/kit"
)

// TestMobileTraceStepRowsUseDenseTouchHeight keeps the expanded work steps on a
// phone from drifting back to the full 44pt touch target per row, which left
// gaps about three times the text height.
func TestMobileTraceStepRowsUseDenseTouchHeight(t *testing.T) {
	a, _, _, _, _, sv := newMobileAdaptiveTestApp(t, false)
	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Developer.ExpandDetailedSteps = true
	now := time.Now().UnixMilli()
	sv.Status, sv.ActiveTurnID = "running", "t-x"
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u", TurnID: "t-x", Kind: "user", Completed: true, Status: "completed", Text: "Open Xcodes", SentAtMs: now - 200000},
		{ID: "m1", TurnID: "t-x", Kind: "mcp_tool", ToolName: "mcp__kong__remote_exec", Completed: true, Status: "completed", StartedAtMs: now - 180000, DurationMs: 10000},
		{ID: "cp", TurnID: "t-x", Kind: "compaction", Completed: true, Status: "completed", StartedAtMs: now - 160000, DurationMs: 70000},
		{ID: "m2", TurnID: "t-x", Kind: "mcp_tool", ToolName: "ToolSearch", Completed: true, Status: "completed", StartedAtMs: now - 140000, DurationMs: 1000},
		{ID: "m3", TurnID: "t-x", Kind: "mcp_tool", ToolName: "mcp__kong__remote_exec", Completed: false, Status: "running", StartedAtMs: now - 40000},
	}
	sv.RebuildItemIndexes()
	sv.ContentSeq++
	tt := ui.NewTesterWith(func(c *ui.Context) {
		_, _, _ = a.applyTheme(c)
		a.wsCtrl().UpdateViewportProfile(c)
		a.view(c)
	}, 402, 874, ui.TesterOptions{Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}})
	tt.SetInsets(59, 0, 34, 0)
	for range 4 {
		tt.Frame()
	}

	first, ok := tt.Find("已调用 mcp__kong__remote_exec")
	if !ok {
		t.Fatalf("missing first step row; texts=%v", tt.Texts())
	}
	search, ok := tt.Find("已调用 ToolSearch")
	if !ok {
		t.Fatalf("missing ToolSearch step row; texts=%v", tt.Texts())
	}
	// Two rows sit between the labels (the step and the compaction notice), so
	// each row must stay under one full touch target.
	pitch := search.Y - first.Y
	if pitch <= 0 || pitch >= 2*kit.MinTouchTarget {
		t.Fatalf("step rows must sit closer than one %dpt touch target each; two-row pitch=%.1f", kit.MinTouchTarget, pitch)
	}
}
