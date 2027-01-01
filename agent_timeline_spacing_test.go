package main

import (
	"fmt"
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
	tt.Resize(1120, 900)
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

	status, okStatus := findAccessContaining(tt, a.tx().AgentThinkingNow())
	if !okStatus {
		status, okStatus = findAccessContaining(tt, a.tx().AgentWorkingLive())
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

func TestAgentTurnMinimapClearanceSnapshot(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Interface.ContentMaxWidth = 1040
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("Minimap", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Minimap Clearance", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	tt := newTester(t, a)
	tt.Resize(1480, 900)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: 1})
	a.wsCtrl().ToggleSidebar()
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt.Frame()

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Status = "idle"
	now := tt.Now().UnixMilli()
	exitCode := int32(1)
	// Short 2-turn conversation that fits on one screen must not show inert dots.
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u-short-1", TurnID: "ts-1", Kind: "user", Completed: true, Status: "completed", Text: "检查订阅白名单提交", SentAtMs: now - 300_000},
		{ID: "a-short-1", TurnID: "ts-1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", Text: "已核对提交。"},
		{ID: "u-short-2", TurnID: "ts-2", Kind: "user", Completed: true, Status: "completed", Text: "确认，立即提交", SentAtMs: now - 200_000},
		{ID: "a-short-2", TurnID: "ts-2", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", Text: "已完成本地提交。"},
	}
	sv.RebuildItemIndexes()
	sv.ContentSeq++
	tt.Frame()
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, "检查订阅白名单提交"); ok {
		t.Fatal("expected turn minimap hidden when a short conversation fits without scrolling")
	}

	// Scrollable multi-turn conversation (natural overflow > 40pt).
	var items []*chat.AgentRenderItem
	for i := 1; i <= 7; i++ {
		tid := fmt.Sprintf("t-%d", i)
		items = append(items,
			&chat.AgentRenderItem{
				ID: fmt.Sprintf("u-%d", i), TurnID: tid, Kind: "user", Completed: true, Status: "completed",
				Text: fmt.Sprintf("第 %d 轮：核查实时群消息监听逻辑", i), SentAtMs: now - int64(8-i)*60_000,
			},
			&chat.AgentRenderItem{
				ID: fmt.Sprintf("a-%d", i), TurnID: tid, Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed",
				Text: fmt.Sprintf("已完成第 %d 轮排查：\n\n- 检查了建群回调与白名单订阅时序\n- 确认重连后不会丢弃未读事件", i),
			},
		)
	}
	items = append(items,
		&chat.AgentRenderItem{ID: "u-last", TurnID: "t-last", Kind: "user", Completed: true, Status: "completed", Text: "推送到远端", SentAtMs: now - 10_000},
		&chat.AgentRenderItem{ID: "cmd-last", TurnID: "t-last", Kind: "command", Completed: true, Status: "failed", ExitCode: &exitCode, DurationMs: 1200, Command: "git push origin develop"},
		&chat.AgentRenderItem{
			ID: "a-last", TurnID: "t-last", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed",
			Text: "已提交并推送到 `origin/develop`。\n\n- 远端提交：`516a6d377` feat(popo): #174104\n- 只提交了本次 6 个相关文件\n\n如果还需要调整，请告诉我。",
		},
	)
	sv.Items = items
	sv.RebuildItemIndexes()
	sv.ContentSeq++
	tt.Frame()
	tt.Frame()

	firstLabel := "第 1 轮：核查实时群消息监听逻辑"
	lastLabel := "推送到远端"
	dot1, ok1 := tt.AccessByRole(ui.RoleButton, firstLabel)
	dotLast, okLast := tt.AccessByRole(ui.RoleButton, lastLabel)
	if !ok1 || !okLast {
		t.Fatalf("expected turn minimap dots in wide scrollable chat, ok1=%v okLast=%v", ok1, okLast)
	}
	if dotLast.Bounds.X != dot1.Bounds.X {
		t.Fatalf("expected vertically aligned minimap dots, dot1.X=%.1f dotLast.X=%.1f", dot1.Bounds.X, dotLast.Bounds.X)
	}
	colR, okCol := tt.Find("如果还需要调整，请告诉我。")
	if !okCol {
		t.Fatalf("expected final answer text bounds, texts=%v", tt.Texts())
	}
	// colLeft for 1480w / 1040colMaxW = 220 -> dot center = 72 (148pt clear of colLeft).
	dotCenterX := dot1.Bounds.X + dot1.Bounds.W/2
	if gap := colR.X - dotCenterX; gap < 140 || gap > 156 {
		t.Fatalf("expected minimap dot center ~148pt left of column (colX=%.1f dotCenter=%.1f gap=%.1f)", colR.X, dotCenterX, gap)
	}
	saveSnapshot(t, tt, "turn-minimap-wide-1480")

	// Wide window with docked sidebar open (1632w - 48 sides - 288 sidebar = 1296 paneW, colLeft=128):
	// rail anchors near the outer edge at 20pt from sidebar (~108pt from column).
	tt.Resize(1632, 900)
	a.wsCtrl().ToggleSidebar()
	tt.Frame()
	tt.Frame()
	wideSideDot1, okWideSide1 := tt.AccessByRole(ui.RoleButton, firstLabel)
	wideSideColR, okWideSideCol := tt.Find("如果还需要调整，请告诉我。")
	if !okWideSide1 || !okWideSideCol {
		t.Fatalf("expected minimap dot visible with sidebar open at 1632w, okDot=%v okCol=%v", okWideSide1, okWideSideCol)
	}
	if gap := wideSideColR.X - (wideSideDot1.Bounds.X + wideSideDot1.Bounds.W/2); gap < 100 || gap > 116 {
		t.Fatalf("expected sidebar-open minimap dot ~108pt left of column (colX=%.1f dot=%+v gap=%.1f)", wideSideColR.X, wideSideDot1.Bounds, gap)
	}
	saveSnapshot(t, tt, "turn-minimap-sidebar-1632")

	// Dark theme rail hover capsule check.
	a.prefs.Interface.Scheme = 2
	tt.SetDark(true)
	tt.MoveTo(ui.Point{X: wideSideDot1.Bounds.X + wideSideDot1.Bounds.W/2, Y: wideSideDot1.Bounds.Y + wideSideDot1.Bounds.H/2})
	tt.Frame()
	saveSnapshot(t, tt, "turn-minimap-dark-hover")
	a.prefs.Interface.Scheme = 1
	tt.SetDark(false)
	tt.MoveTo(ui.Point{X: 800, Y: 100})
	tt.Frame()

	// Small desktop window (700x800, narrower than colMaxW=1040): compact quiet rail
	// inside the 34pt margin, waking up with hover capsule and click-to-jump.
	a.wsCtrl().ToggleSidebar()
	tt.Resize(700, 800)
	tt.Frame()
	tt.Frame()
	smallDot1, okSmall1 := tt.AccessByRole(ui.RoleButton, firstLabel)
	smallColR, okSmallCol := tt.Find("如果还需要调整，请告诉我。")
	if !okSmall1 || !okSmallCol {
		t.Fatalf("expected minimap dot visible in 700px small window, okDot=%v okCol=%v", okSmall1, okSmallCol)
	}
	smallCenterX := smallDot1.Bounds.X + smallDot1.Bounds.W/2
	if smallDot1.Bounds.X < 2 || smallCenterX >= smallColR.X-16 {
		t.Fatalf("expected small-window minimap dot cleanly inside free left gutter (dot=%+v colX=%.1f)", smallDot1.Bounds, smallColR.X)
	}
	saveSnapshot(t, tt, "turn-minimap-small-700")

	tt.MoveTo(ui.Point{X: smallCenterX, Y: smallDot1.Bounds.Y + smallDot1.Bounds.H/2})
	tt.Frame()
	saveSnapshot(t, tt, "turn-minimap-small-700-hover")

	pv := a.chatCtrl().State.EnsurePaneView(a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID)
	beforeY := pv.Scroll.Y()
	tt.ClickAt(ui.Point{X: smallCenterX, Y: smallDot1.Bounds.Y + smallDot1.Bounds.H/2})
	tt.Frame()
	if pv.Scroll.Y() >= beforeY {
		t.Fatalf("expected clicking first dot in 700px small window to scroll up from %.1f, got %.1f", beforeY, pv.Scroll.Y())
	}
	tt.Frame()
	if pv.Scroll.Y() != 0 {
		t.Fatalf("the first dot goes %.1f below the top of the chat", pv.Scroll.Y())
	}

	// Narrow desktop window with docked sidebar open (760w - 288 sidebar = 472 paneW).
	tt.MoveTo(ui.Point{X: 500, Y: 100})
	tt.Resize(760, 800)
	a.wsCtrl().ToggleSidebar()
	tt.Frame()
	tt.Frame()
	sidebarDot1, okSide1 := tt.AccessByRole(ui.RoleButton, firstLabel)
	sidebarColR := chatColumn(pv)
	if !okSide1 {
		t.Fatal("expected minimap dot visible with sidebar open at 760w")
	}
	if sidebarDot1.Bounds.X+sidebarDot1.Bounds.W >= sidebarColR.X {
		t.Fatalf("expected sidebar-open minimap dot left of column (dot=%+v colX=%.1f)", sidebarDot1.Bounds, sidebarColR.X)
	}
	saveSnapshot(t, tt, "turn-minimap-sidebar-760")

	// Short viewport (1200x360) keeps rail comfortably inside viewport bounds.
	a.wsCtrl().ToggleSidebar()
	tt.Resize(1200, 360)
	tt.Frame()
	tt.Frame()
	shortDot1, okShort1 := tt.AccessByRole(ui.RoleButton, firstLabel)
	shortDotLast, okShortLast := tt.AccessByRole(ui.RoleButton, lastLabel)
	if !okShort1 || !okShortLast {
		t.Fatalf("expected minimap visible in short 360pt window, ok1=%v okLast=%v", okShort1, okShortLast)
	}
	if shortDot1.Bounds.Y < 40 || shortDotLast.Bounds.Y+shortDotLast.Bounds.H > 320 {
		t.Fatalf("expected short-window minimap rail vertically clear of top/bottom chrome: top=%.1f bot=%.1f",
			shortDot1.Bounds.Y, shortDotLast.Bounds.Y+shortDotLast.Bounds.H)
	}
	saveSnapshot(t, tt, "turn-minimap-short-360")
}
