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

func TestSplitResizeOvershootPauseSettleAndZeroIdleFrames(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	tt := newTester(t, a)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	tt.Frame()

	if !a.executeShortcut("pane.split.right") {
		t.Fatal("pane.split.right failed")
	}
	tt.Frame()

	win := a.layout.ActiveWindow()
	root := win.Layers[0].Layout
	if root.Percent != 50 {
		t.Fatalf("expected initial split percent 50, got %v", root.Percent)
	}

	leftBefore, _ := splitPaneBounds(t, tt, "Content Pane")
	divX := leftBefore.X + leftBefore.W
	divY := leftBefore.Y + leftBefore.H/2

	tt.Press(divX, divY)
	if !a.wsCtrl().SplitResize.Active || a.wsCtrl().SplitResize.Moving {
		t.Fatalf("expected Active=true Moving=false on press, got %+v", a.wsCtrl().SplitResize)
	}

	tt.Move(divX+100, divY)
	if !a.wsCtrl().SplitResize.Moving {
		t.Fatal("expected Moving=true while dragging divider")
	}
	leftMoved, _ := splitPaneBounds(t, tt, "Content Pane")
	if diff := math.Abs(float64((leftMoved.X + leftMoved.W) - (divX + 100))); diff > 2 {
		t.Fatalf("expected 1:1 divider tracking (+100), got diff=%.2f (before=%.1f after=%.1f)",
			diff, leftBefore.X+leftBefore.W, leftMoved.X+leftMoved.W)
	}

	// Overshoot past 85% and check clamping + 1:1 recovery on return.
	tt.Move(divX+500, divY)
	if root.Percent != 85 {
		t.Fatalf("expected split percent clamped at 85 on overshoot, got %v", root.Percent)
	}
	tt.Move(divX+460, divY)
	if root.Percent != 85 {
		t.Fatalf("expected split percent to hold at 85 until cursor returns inside limit, got %v", root.Percent)
	}
	tt.Move(divX+60, divY)
	if root.Percent >= 85 || root.Percent <= 50 {
		t.Fatalf("expected 1:1 return from overshoot inside (50, 85), got %v", root.Percent)
	}

	// Pause past ResizePauseSettleDelay while still held: Moving must settle to false.
	tt.Advance(kit.ResizePauseSettleDelay + 20*time.Millisecond)
	tt.Frame()
	if !a.wsCtrl().SplitResize.Active || a.wsCtrl().SplitResize.Moving {
		t.Fatalf("expected Active=true Moving=false after pause settle, got %+v", a.wsCtrl().SplitResize)
	}

	tt.Release(divX+60, divY)
	if a.wsCtrl().SplitResize.Active || a.wsCtrl().SplitResize.Moving {
		t.Fatalf("expected SplitResize cleared on release, got %+v", a.wsCtrl().SplitResize)
	}
	if tt.FramePending() {
		t.Fatal("expected zero idle pending frames after split drag release")
	}
	tt.Move(divX+10, divY)
	if a.wsCtrl().SplitResize.Active || tt.FramePending() {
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
	tt.Frame()
	root := a.layout.ActiveWindow().Layers[0].Layout

	leftBefore, _ := splitPaneBounds(t, tt, "Content Pane")
	divX := leftBefore.X + leftBefore.W
	divY := leftBefore.Y + leftBefore.H/2
	tt.Press(divX, divY)
	tt.Move(divX+90, divY)
	tt.Release(divX+90, divY)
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
	tt.ClickAt(curDivX, divY)
	tt.ClickAt(curDivX, divY)
	if root.Percent != 50 {
		t.Fatalf("expected double-click reset to 50, got %v", root.Percent)
	}

	a.prefs.Interface.GoldenSplits = true
	tt.ClickAt(leftBefore.X+leftBefore.W, divY)
	tt.ClickAt(leftBefore.X+leftBefore.W, divY)
	if math.Abs(float64(root.Percent-kit.GoldenSplitPct)) > 0.1 {
		t.Fatalf("expected double-click reset to GoldenSplitPct %.2f, got %v", kit.GoldenSplitPct, root.Percent)
	}
}

func TestSplitResizeFreezesChineseChatTranscript(t *testing.T) {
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
	var observedColW float32
	tt := testpreview.NewTester(t, func(c *ui.Context) {
		a.view(c)
		if pv := a.chatCtrl().State.EnsurePaneView(chatBlkID); pv != nil {
			observedColW = pv.MdLayout.ChatColHandle.Bounds(c).W
		}
	}, 1280, 780)
	tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt.Frame()

	if !a.executeShortcut("pane.split.right") {
		t.Fatal("pane.split.right failed")
	}
	tt.Frame()

	leftPane, _ := splitPaneBounds(t, tt, "Content Pane")
	initialColW := observedColW
	if initialColW <= 100 {
		t.Fatalf("expected valid initial chat-col width, got %v", initialColW)
	}

	divX := leftPane.X + leftPane.W
	divY := leftPane.Y + leftPane.H/2
	tt.Press(divX, divY)

	// Narrow the left Chinese chat pane across several continuous drag moves:
	// chat-col must hold its pre-drag width during active motion so CoreText does
	// zero re-shaping until pointer motion pauses or releases.
	for step := 1; step <= 4; step++ {
		tt.Move(divX-float32(step*35), divY)
		if !a.wsCtrl().SplitResize.Moving {
			t.Fatalf("step %d: expected Moving=true during drag", step)
		}
		if math.Abs(float64(observedColW-initialColW)) > 1 {
			t.Fatalf("step %d: expected frozen chat-col width %.1f during drag, got %.1f", step, initialColW, observedColW)
		}
	}

	// Pause mid-drag past ResizePauseSettleDelay -> chat transcript reflows narrower.
	tt.Advance(kit.ResizePauseSettleDelay + 20*time.Millisecond)
	tt.Frame()
	if observedColW >= initialColW-80 {
		t.Fatalf("expected chat-col width to reflow narrower after pause settle (initial=%.1f now=%.1f)", initialColW, observedColW)
	}

	tt.Release(divX-140, divY)
	if a.wsCtrl().SplitResize.Active || a.wsCtrl().SplitResize.Moving {
		t.Fatalf("expected SplitResize cleared after release, got %+v", a.wsCtrl().SplitResize)
	}
	if tt.FramePending() {
		t.Fatal("expected zero idle pending frames after release")
	}
	tt.Move(divX-100, divY)
	if a.wsCtrl().SplitResize.Active || tt.FramePending() {
		t.Fatalf("expected zero active drag or pending frames on idle pointer move after release")
	}
}
