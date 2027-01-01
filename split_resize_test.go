package main

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
)

// dividerMoves is the view of a's window, and whether a divider in it moves.
func dividerMoves(a *app) (view func(), moves func() bool) {
	var c *ui.Context
	return func() { c = ui.Current(); a.view() }, func() (on bool) {
		c.Do(func() { on = kit.WorkspaceResizeMoving() })
		return on
	}
}

func TestSplitResizeOvershootPauseSettleAndZeroIdleFrames(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	view, moving := dividerMoves(a)
	tt := testpreview.NewTester(t, view, 1280, 800)
	tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	tt.Frame()
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	tt.Frame()

	if !a.executeShortcut("pane.split.right") {
		t.Fatal("pane.split.right failed")
	}
	panesSettle(tt)

	win := a.layout.ActiveWindow()
	root := win.Layers[0].Layout
	if root.Percent != 50 {
		t.Fatalf("expected initial split percent 50, got %v", root.Percent)
	}

	leftBefore, _ := splitPaneBounds(t, tt, "Content Pane")
	divX := leftBefore.X + leftBefore.W
	divY := leftBefore.Y + leftBefore.H/2

	tt.Press(ui.Point{X: divX, Y: divY}, 0)
	if moving() {
		t.Fatal("a press alone moves nothing")
	}

	tt.MoveTo(ui.Point{X: divX + 100, Y: divY})
	if !moving() {
		t.Fatal("expected Moving=true while dragging divider")
	}
	leftMoved, _ := splitPaneBounds(t, tt, "Content Pane")
	if diff := math.Abs(float64((leftMoved.X + leftMoved.W) - (divX + 100))); diff > 2 {
		t.Fatalf("expected 1:1 divider tracking (+100), got diff=%.2f (before=%.1f after=%.1f)",
			diff, leftBefore.X+leftBefore.W, leftMoved.X+leftMoved.W)
	}

	// Overshoot past 85% and check clamping + 1:1 recovery on return.
	tt.MoveTo(ui.Point{X: divX + 500, Y: divY})
	if root.Percent != 85 {
		t.Fatalf("expected split percent clamped at 85 on overshoot, got %v", root.Percent)
	}
	tt.MoveTo(ui.Point{X: divX + 460, Y: divY})
	if root.Percent != 85 {
		t.Fatalf("expected split percent to hold at 85 until cursor returns inside limit, got %v", root.Percent)
	}
	tt.MoveTo(ui.Point{X: divX + 60, Y: divY})
	if root.Percent >= 85 || root.Percent <= 50 {
		t.Fatalf("expected 1:1 return from overshoot inside (50, 85), got %v", root.Percent)
	}

	// Pause past ResizePauseSettleDelay while still held: Moving must settle to false.
	tt.Advance(kit.ResizePauseSettleDelay + 20*time.Millisecond)
	tt.Frame()
	if moving() {
		t.Fatal("a pause should let the panes settle")
	}

	tt.Release(ui.Point{X: divX + 60, Y: divY})
	if moving() {
		t.Fatalf("a released divider still moves")
	}
	if tt.FrameRequested() {
		t.Fatal("expected zero idle pending frames after split drag release")
	}
	tt.MoveTo(ui.Point{X: divX + 10, Y: divY})
	if moving() || tt.FrameRequested() {
		t.Fatalf("expected zero active drag or pending frames on idle pointer move after release")
	}
}

func TestSplitResizeDoubleClickAndKeyboard(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	tt := newTester(t, a)

	if !a.executeShortcut("pane.split.right") {
		t.Fatal("pane.split.right failed")
	}
	panesSettle(tt)
	root := a.layout.ActiveWindow().Layers[0].Layout

	leftBefore, _ := splitPaneBounds(t, tt, "Content Pane")
	divX := leftBefore.X + leftBefore.W
	divY := leftBefore.Y + leftBefore.H/2
	tt.Press(ui.Point{X: divX, Y: divY}, 0)
	tt.MoveTo(ui.Point{X: divX + 90, Y: divY})
	tt.Release(ui.Point{X: divX + 90, Y: divY})
	movedPct := root.Percent
	if movedPct <= 55 {
		t.Fatalf("expected moved split percent > 55, got %v", movedPct)
	}

	// Arrow keys move the focused divider.
	tt.Key(0, ui.KeyRight)
	if root.Percent <= movedPct {
		t.Fatalf("expected KeyRight to increase percent from %v, got %v", movedPct, root.Percent)
	}
	tt.Key(0, ui.KeyLeft)
	if math.Abs(float64(root.Percent-movedPct)) > 0.5 {
		t.Fatalf("expected KeyLeft to restore percent ~%v, got %v", movedPct, root.Percent)
	}

	// Double-click resets to 50% (or golden split when enabled).
	leftMoved, _ := splitPaneBounds(t, tt, "Content Pane")
	curDivX := leftMoved.X + leftMoved.W
	tt.ClickAt(ui.Point{X: curDivX, Y: divY})
	tt.ClickCount(ui.Point{X: curDivX, Y: divY}, 2)
	if root.Percent != 50 {
		t.Fatalf("expected double-click reset to 50, got %v", root.Percent)
	}
}

func TestSplitResizeChatFollowsTheDivider(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	svc, err := agentsvc.New(agentsvc.Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	a.setTestAgentService(svc)
	proj, _, err := svc.AddProject("cn-demo", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := svc.CreateSession(proj.ID, "中文分栏拖动测试", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	var mdLines []string
	for i := range 10 {
		mdLines = append(mdLines, "- 第"+string(rune('一'+i))+"项：**表格字段定义** 与 `RenderResizeSmoothWebView` 布局缓存说明，用于验证拖动分栏时中文段落不会逐帧重排造成卡顿。")
	}
	cnBody := "# 第一阶段数值与界面检查\n\n" + strings.Join(mdLines, "\n")
	a.chatCtrl().ApplyAgentHydrateResultWithMode(agentproto.HydrateResult{
		Session: agentproto.Session{ID: sess.ID, ProjectID: proj.ID, Title: "中文分栏拖动测试", Status: "idle"},
		Turns: []agentproto.HydrateTurn{{
			TurnID: "turn-1",
			Status: "completed",
			Items: []agentproto.TurnItem{
				{ID: "u-1", Kind: "user", Status: "completed", Text: "检查中文长文本与表格并排分栏拖动性能。"},
				{ID: "a-1", Kind: "assistant", Status: "completed", Text: cnBody},
			},
		}},
	}, true)

	win := a.wsCtrl().EnsureLayout().ActiveWindow()
	chatBlkID := win.FocusedBlockID
	colW := func() float32 { return chatColumn(a.chatCtrl().State.EnsurePaneView(chatBlkID)).W }
	view, moving := dividerMoves(a)
	tt := testpreview.NewTester(t, view, 1280, 780)
	tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt.Frame()

	if !a.executeShortcut("pane.split.right") {
		t.Fatal("pane.split.right failed")
	}
	panesSettle(tt)

	leftPane, _ := splitPaneBounds(t, tt, "Content Pane")
	initialColW := colW()
	if initialColW <= 100 {
		t.Fatalf("expected valid initial chat-col width, got %v", initialColW)
	}

	divX := leftPane.X + leftPane.W
	divY := leftPane.Y + leftPane.H/2
	tt.Press(ui.Point{X: divX, Y: divY}, 0)

	// The text of the chat follows the divider at every step, and stands where the
	// drag left it once that is over.
	before := initialColW
	for step := 1; step <= 4; step++ {
		tt.MoveTo(ui.Point{X: divX - float32(step*35), Y: divY})
		tt.Frame()
		if !moving() {
			t.Fatalf("step %d: the divider does not move", step)
		}
		if now := colW(); now >= before-20 {
			t.Fatalf("step %d: the chat is still %.1f wide, it was %.1f", step, now, before)
		} else {
			before = now
		}
	}
	tt.Advance(kit.ResizePauseSettleDelay + 20*time.Millisecond)
	if now := colW(); now != before {
		t.Fatalf("a pause changed the width of the chat from %.1f to %.1f", before, now)
	}

	tt.Release(ui.Point{X: divX - 140, Y: divY})
	if moving() {
		t.Fatal("a released divider still moves")
	}
	if tt.FrameRequested() {
		t.Fatal("expected zero idle pending frames after release")
	}
	tt.MoveTo(ui.Point{X: divX - 100, Y: divY})
	if moving() || tt.FrameRequested() {
		t.Fatalf("expected zero active drag or pending frames on idle pointer move after release")
	}
}
