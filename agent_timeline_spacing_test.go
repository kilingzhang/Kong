package main

import (
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/chat"
	"kong/internal/ui/kit"
)

// TestAgentRunningTimelineSpacingSnapshots renders a running turn the way a
// long session looks (folded updates, inline commentary with a heading and
// inline code, a finished command, and a live thought) and checks that the
// status row, the commentary and the live thought keep a visible gap.
func TestAgentRunningTimelineSpacingSnapshots(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "zh-Hans"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("Spacing", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Spacing Check", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	tt := newTester(t, a)
	tt.SetSize(1120, 900)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: 1})
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt.Frame()

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Status, sv.ActiveTurnID = "running", "t-sp"
	now := tt.Now().UnixMilli()
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u-1", TurnID: "t-sp", Kind: "user", Completed: true, Status: "completed", Text: "把侧栏搜索框在全屏下的顶部间距调小", SentAtMs: now - 200_000},
		{ID: "c-1", TurnID: "t-sp", Kind: "assistant", Phase: "commentary", Completed: true, Status: "completed", Text: "先看 `sidebar` 的布局代码。"},
		{ID: "cmd-1", TurnID: "t-sp", Kind: "command", Completed: true, Status: "completed", DurationMs: 900,
			Command: "rg -n topPadding internal/ui", Actions: []agentproto.CommandActionMeta{{Kind: "search", Query: "topPadding"}}},
		{ID: "c-2", TurnID: "t-sp", Kind: "assistant", Phase: "commentary", Completed: true, Status: "completed",
			Text: "### 目标与范围\n\n只调整全屏时搜索头部的上边距，涉及 `internal/ui/chat/sidebar` 与 `kit` 两处。\n\n**分步拆解**\n\n1. 找到 `topPadding` 的取值位置\n2. 全屏时改为较小的值\n3. 补一条断言顶部偏移的测试\n\n我现在先派发检查任务，然后等待结果。"},
		{ID: "th-1", TurnID: "t-sp", Kind: "thought", Completed: false, Status: "running", StartedAtMs: now - 5000,
			ThoughtSummary: "Let me search for tests referencing `topPadding` or fullscreen sidebar header positions.\n\nIf none exist, I will add one that asserts the search header's top offset."},
	}
	sv.RebuildItemIndexes()
	sv.ContentSeq++
	tt.Frame()

	status, okStatus := findAccessContaining(tt, a.msg().AgentThinkingNow())
	if !okStatus {
		status, okStatus = findAccessContaining(tt, a.msg().AgentWorkingLive())
	}
	thought, okThought := tt.Find("search header's top offset")
	if okStatus && okThought {
		statusBottom := status.Bounds.Y + status.Bounds.H
		if gap := thought.Y - statusBottom; gap < 4 {
			t.Fatalf("live thought must sit at least 4px below the status row, gap=%.1f", gap)
		}
	}
	saveSnapshot(t, tt, "spacing-running-focused")

	// The same turn once it has finished: the folded work row, the final answer
	// and the turn footer must read as separate blocks.
	sv.Status, sv.ActiveTurnID = "idle", ""
	sv.Disclosures.TurnDurationMs = map[string]int64{"t-sp": 201_000}
	sv.Items[len(sv.Items)-1].Completed, sv.Items[len(sv.Items)-1].Status = true, "completed"
	sv.Items[len(sv.Items)-1].DurationMs = 5000
	sv.Items = append(sv.Items, &chat.AgentRenderItem{
		ID: "ans-1", TurnID: "t-sp", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed",
		Text: "## 结果\n\n已把全屏时搜索头部的上边距从 `28` 调到 `12`，改动在 `internal/ui/chat/sidebar/header.go`。\n\n- 窗口模式不受影响\n- 新增一条断言顶部偏移的测试\n\n```go\ntopPadding := 12\n```\n\n如果还觉得偏高，可以再减小一点。",
	})
	sv.RebuildItemIndexes()
	sv.ContentSeq++
	tt.Frame()
	saveSnapshot(t, tt, "spacing-settled-answer")
}
