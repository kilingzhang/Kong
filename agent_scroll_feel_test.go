package main

import (
	"context"
	"encoding/json"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	chat "kong/internal/ui/chat"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/testpreview"
	translationui "kong/internal/ui/chat/translation"
	"kong/internal/ui/kit"
)

func seedLongScrollSession(t *testing.T, a *app, sessID, repoDir string, turns int) (*chat.SessionView, *chat.PaneView) {
	t.Helper()
	// Create a real file so Markdown inline code-link resolution succeeds.
	if err := os.WriteFile(filepath.Join(repoDir, "sample.go"), []byte("package demo\nfunc Run() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	wideLine := strings.Repeat("segment_alpha_beta_gamma_1234567890_", 8)
	sv := a.chatCtrl().State.EnsureSessionView(sessID)
	sv.Hydration.Hydrated = true
	sv.Status = "idle"
	baseMs := time.Now().Add(-time.Hour).UnixMilli()
	var items []*chat.AgentRenderItem
	for i := range turns {
		tid := fmt.Sprintf("turn-%02d", i)
		sentAt := baseMs + int64(i)*15000
		items = append(items, &chat.AgentRenderItem{
			ID:        fmt.Sprintf("u-%02d", i),
			TurnID:    tid,
			Kind:      "user",
			Completed: true,
			Status:    "completed",
			SentAtMs:  sentAt,
			Text:      fmt.Sprintf("User prompt %02d asking about `sample.go` and timeline speed.", i),
		})
		items = append(items, &chat.AgentRenderItem{
			ID:          fmt.Sprintf("th-%02d", i),
			TurnID:      tid,
			Kind:        "thought",
			Completed:   true,
			Status:      "completed",
			DurationMs:  900,
			ThoughtText: fmt.Sprintf("Checked indexing step %02d for performance.", i),
		})
		items = append(items, &chat.AgentRenderItem{
			ID:         fmt.Sprintf("cmd-%02d", i),
			TurnID:     tid,
			Kind:       "command",
			Completed:  true,
			Status:     "completed",
			DurationMs: 1200,
			Command:    "go test ./...",
			Output:     "ok demo 0.12s\n" + strings.Repeat("trace line output\n", 14),
		})
		body := fmt.Sprintf("Turn %02d answer referencing `sample.go` and [docs](https://example.com/%d).", i, i)
		if i%3 == 0 {
			body += "\n\n```go\n// " + wideLine + "\nfunc f() {}\n```"
		}
		items = append(items, &chat.AgentRenderItem{
			ID:        fmt.Sprintf("a-%02d", i),
			TurnID:    tid,
			Kind:      "assistant",
			Completed: true,
			Status:    "completed",
			SentAtMs:  sentAt + 2500,
			Text:      body,
		})
	}
	sv.Items = items
	for _, it := range sv.Items {
		sv.IndexRenderItem(it)
	}
	sv.ContentSeq++
	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	pv := a.chatCtrl().State.EnsurePaneView(blkID)
	return sv, pv
}

func TestScrollFeelSessionTimelineBudgetAndWindowing(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("Scroll-Budget", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Long Scroll Thread", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.Resize(1180, 780)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: 1})
	a.chatCtrl().BindActivePaneToSession(sess.ID)

	sv, pv := seedLongScrollSession(t, a, sess.ID, h.repoDir, 40)
	tt.Frame()
	tt.Frame()

	if !pv.Follows() {
		t.Fatal("expected long session initially pinned at bottom")
	}
	if pv.Scroll.MaxY() <= 1500 {
		t.Fatalf("expected tall scrollable timeline, got MaxY=%v", pv.Scroll.MaxY())
	}
	// Verify bottom visible turns remained mounted on followBottom frames (not accidentally collapsed by math.MaxFloat32).
	if !tt.HasText("Turn 39 answer referencing sample.go and docs.") && !tt.HasText("Turn 39") {
		t.Fatalf("expected latest turn text mounted while pinned at bottom; sample texts=%v", tt.Texts()[:min(10, len(tt.Texts()))])
	}

	// Unpin into middle of timeline, warm up, and measure steady-state frame allocations.
	pv.Scroll.ScrollTo(0, max(200, pv.Scroll.MaxY()-500))
	tt.Frame()
	tt.Frame()

	allocs := testing.AllocsPerRun(15, func() {
		pv.Scroll.ScrollTo(0, pv.Scroll.Y()-8)
		if pv.Scroll.Y() < 100 {
			pv.Scroll.ScrollTo(0, max(200, pv.Scroll.MaxY()-400))
		}
		tt.Frame()
	})
	t.Logf("steady-state 40-turn session scroll frame allocs=%.1f (turns=%d)", allocs, len(sv.Items)/4)
	if allocs > 8000 {
		t.Fatalf("expected steady-state scroll frame allocs <= 8000 (down from ~186000), got %.1f", allocs)
	}
}

func TestScrollFeelThreeInputsAndReduceMotion(t *testing.T) {
	for _, motionName := range []string{"smooth", "off"} {
		t.Run(motionName, func(t *testing.T) {
			t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
			h := newAgentTestHarness(t, nil)
			a := newApp()
			a.prefs.Interface.Language = "en"
			reduce := motionName == "off"
			if reduce {
				a.motion = int(kit.MotionOff)
				a.prefs.Interface.Motion = int(kit.MotionOff)
			} else {
				a.motion = int(kit.MotionNatural)
				a.prefs.Interface.Motion = int(kit.MotionNatural)
			}
			a.setTestAgentService(h.svc)
			proj, _, err := h.svc.AddProject("Three-Input-Scroll", h.repoDir)
			if err != nil {
				t.Fatal(err)
			}
			sess, snap, err := h.svc.CreateSession(proj.ID, "Three Input Session", "", "")
			if err != nil {
				t.Fatal(err)
			}
			a.chatCtrl().ApplyAgentIndex(snap)

			tt := newTester(t, a)
			tt.Resize(1120, 760)
			tt.SetPreferences(ui.Preferences{ReduceMotion: reduce, TextScale: 1})
			a.chatCtrl().BindActivePaneToSession(sess.ID)
			sv, pv := seedLongScrollSession(t, a, sess.ID, h.repoDir, 18)
			tt.Frame()
			tt.Frame()

			vp := messagesAt(pv)
			cx, cy := vp.X+vp.W*0.5, vp.Y+vp.H*0.45

			// 1. Mouse wheel upward unpins cleanly and stays unpinned when new tokens arrive.
			tt.MoveTo(ui.Point{X: cx, Y: cy})
			tt.Wheel(ui.Point{X: cx, Y: cy}, 0, -140, false, 0)
			tt.Advance(220 * time.Millisecond)
			if pv.Follows() {
				t.Fatalf("%s: mouse wheel upward should unpin from bottom (Y=%v MaxY=%v)", motionName, pv.Scroll.Y(), pv.Scroll.MaxY())
			}
			savedY := pv.Scroll.Y()
			sv.ContentSeq++
			tt.Frame()
			if math.Abs(float64(pv.Scroll.Y()-savedY)) > 1 {
				t.Fatalf("%s: contentSeq update snapped scrolled-up wheel position from %v to %v", motionName, savedY, pv.Scroll.Y())
			}

			// Re-pin at bottom with wheel down.
			tt.Wheel(ui.Point{X: cx, Y: cy}, 0, 400, false, 0)
			tt.Advance(250 * time.Millisecond)
			if !pv.Follows() {
				t.Fatalf("%s: wheel back to bottom should re-pin (Y=%v MaxY=%v)", motionName, pv.Scroll.Y(), pv.Scroll.MaxY())
			}

			// 2. Small-step phased trackpad swipes upward unpin without snapping back.
			tt.SendScroll(ui.Point{X: cx, Y: cy}, ui.ScrollEvent{DX: 0, DY: 0, Precise: true, Phase: ui.ScrollBegan})
			for range 5 {
				tt.SendScroll(ui.Point{X: cx, Y: cy}, ui.ScrollEvent{DX: 0, DY: -12, Precise: true, Phase: ui.ScrollMoved})
			}
			tt.SendScroll(ui.Point{X: cx, Y: cy}, ui.ScrollEvent{DX: 0, DY: 0, Precise: true, Phase: ui.ScrollEnded})
			tt.SendScroll(ui.Point{X: cx, Y: cy}, ui.ScrollEvent{DX: 0, DY: 0, Precise: true, Phase: ui.ScrollNoPhase, Momentum: true})
			tt.Frame()
			if pv.Follows() || pv.Scroll.Y() >= pv.Scroll.MaxY()-20 {
				t.Fatalf("%s: phased trackpad swipe should unpin upward: Y=%v MaxY=%v pinned=%v", motionName, pv.Scroll.Y(), pv.Scroll.MaxY(), pv.Follows())
			}
			// Re-pin back to bottom with phased trackpad downward.
			tt.SendScroll(ui.Point{X: cx, Y: cy}, ui.ScrollEvent{DX: 0, DY: 200, Precise: true, Phase: ui.ScrollBegan})
			tt.SendScroll(ui.Point{X: cx, Y: cy}, ui.ScrollEvent{DX: 0, DY: 0, Precise: true, Phase: ui.ScrollEnded})
			tt.SendScroll(ui.Point{X: cx, Y: cy}, ui.ScrollEvent{DX: 0, DY: 0, Precise: true, Phase: ui.ScrollNoPhase, Momentum: true})
			tt.Frame()
			if !pv.Follows() {
				t.Fatalf("%s: phased trackpad down should re-pin (Y=%v MaxY=%v)", motionName, pv.Scroll.Y(), pv.Scroll.MaxY())
			}

			// 3. Scrollbar thumb drag upward unpins and keeps position.
			barX := vp.X + vp.W - 7
			thumbY := vp.Y + vp.H - 20
			tt.MoveTo(ui.Point{X: barX, Y: thumbY})
			tt.Frame()
			tt.Press(ui.Point{X: barX, Y: thumbY}, 0)
			tt.Frame()
			tt.MoveTo(ui.Point{X: barX, Y: thumbY - 110})
			tt.Frame()
			tt.Release(ui.Point{X: barX, Y: thumbY - 110})
			tt.Frame()
			if pv.Follows() || pv.Scroll.Y() >= pv.Scroll.MaxY()-50 {
				t.Fatalf("%s: scrollbar thumb drag upward should unpin: Y=%v MaxY=%v pinned=%v", motionName, pv.Scroll.Y(), pv.Scroll.MaxY(), pv.Follows())
			}
		})
	}
}

func TestScrollFeelCodeBlockAxisAndHistoryDisambiguation(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("Code-Swipe", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess1, _, err := h.svc.CreateSession(proj.ID, "Session One", "", "")
	if err != nil {
		t.Fatal(err)
	}
	sess2, snap, err := h.svc.CreateSession(proj.ID, "Session Two", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.Resize(1120, 760)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: 1})
	a.chatCtrl().BindActivePaneToSession(sess1.ID)
	tt.Frame()
	a.chatCtrl().BindActivePaneToSession(sess2.ID)
	sv, pv := seedLongScrollSession(t, a, sess2.ID, h.repoDir, 10)
	// Place a wide horizontal code block inside the last turn so it's visible near bottom.
	codeSnippet := `const wide = "` + strings.Repeat("wide_horizontal_scroll_segment_", 12) + `"`
	lastAns := sv.Items[len(sv.Items)-1]
	lastAns.Text = "Inspect this wide snippet:\n\n```go\n" + codeSnippet + "\n```"
	sv.ContentSeq++
	tt.Frame()
	tt.Frame()

	codeRect, ok := tt.Find(codeSnippet)
	if !ok {
		t.Fatalf("expected wide code block visible, texts=%v", tt.Texts())
	}
	cx := codeRect.X + min(codeRect.W*0.4, 180)
	cy := codeRect.Y + codeRect.H*0.5

	// 1. Diagonal-vertical swipe over the wide code block must scroll the vertical timeline (not trigger horizontal code jitter or session back).
	startY := pv.Scroll.Y()
	tt.MoveTo(ui.Point{X: cx, Y: cy})
	tt.SendScroll(ui.Point{X: cx, Y: cy}, ui.ScrollEvent{DX: -2, DY: -32, Precise: true, Phase: ui.ScrollBegan})
	tt.SendScroll(ui.Point{X: cx, Y: cy}, ui.ScrollEvent{DX: -1.5, DY: -36, Precise: true, Phase: ui.ScrollMoved})
	tt.SendScroll(ui.Point{X: cx, Y: cy}, ui.ScrollEvent{DX: 0, DY: 0, Precise: true, Phase: ui.ScrollEnded})
	tt.SendScroll(ui.Point{X: cx, Y: cy}, ui.ScrollEvent{DX: 0, DY: 0, Precise: true, Phase: ui.ScrollNoPhase, Momentum: true})
	tt.Frame()
	if pv.Scroll.Y() >= startY-30 {
		t.Fatalf("expected diagonal vertical swipe over code block to scroll timeline up: startY=%v endY=%v", startY, pv.Scroll.Y())
	}
	if cur := a.wsCtrl().EnsureLayout().Blocks[a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID].SessionID; cur != sess2.ID {
		t.Fatalf("expected diagonal swipe not to navigate session away from %s, got %s", sess2.ID, cur)
	}

	// Scroll back down so code block sits under (cx, cy) again, then swipe strongly LEFT/RIGHT to scroll the code block horizontally.
	pv.Scroll.ScrollTo(0, startY)
	tt.Frame()
	codeRect, ok = tt.Find(codeSnippet)
	if !ok {
		t.Fatal("expected wide code block visible after returning to bottom")
	}
	cx = codeRect.X + min(codeRect.W*0.4, 180)
	cy = codeRect.Y + codeRect.H*0.5
	tt.MoveTo(ui.Point{X: cx, Y: cy})
	tt.SendScroll(ui.Point{X: cx, Y: cy}, ui.ScrollEvent{DX: 45, DY: 0, Precise: true, Phase: ui.ScrollBegan})
	tt.SendScroll(ui.Point{X: cx, Y: cy}, ui.ScrollEvent{DX: 55, DY: 0, Precise: true, Phase: ui.ScrollMoved})
	tt.SendScroll(ui.Point{X: cx, Y: cy}, ui.ScrollEvent{DX: 0, DY: 0, Precise: true, Phase: ui.ScrollEnded})
	tt.Frame()
	if cur := a.wsCtrl().EnsureLayout().Blocks[a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID].SessionID; cur != sess2.ID {
		t.Fatalf("horizontal swipe over scrollable code block navigated away from %s to %s instead of scrolling code block", sess2.ID, cur)
	}
	if a.swipe.dir != 0 {
		t.Fatalf("expected content history swipe inactive while scrolling wide code block, got swipeDir=%d", a.swipe.dir)
	}
	if a.collapsed {
		t.Fatal("horizontal swipe over scrollable code block collapsed the desktop sidebar")
	}
	// Even after hitting the code block's horizontal scroll edge during the same
	// finger gesture, continuing to swipe must not suddenly collapse the sidebar.
	tt.SendScroll(ui.Point{X: cx, Y: cy}, ui.ScrollEvent{DX: 45, DY: 0, Precise: true, Phase: ui.ScrollBegan})
	for range 25 {
		tt.SendScroll(ui.Point{X: cx, Y: cy}, ui.ScrollEvent{DX: 120, DY: 0, Precise: true, Phase: ui.ScrollMoved})
	}
	tt.SendScroll(ui.Point{X: cx, Y: cy}, ui.ScrollEvent{DX: 0, DY: 0, Precise: true, Phase: ui.ScrollEnded})
	tt.Frame()
	if a.collapsed {
		t.Fatal("continuing a code-block horizontal scroll past its edge collapsed the sidebar")
	}
}

func TestScrollFeelTraditionalDirectionGesturesAndTerminalMultiplier(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("Traditional-Scroll", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess1, _, err := h.svc.CreateSession(proj.ID, "Session One", "", "")
	if err != nil {
		t.Fatal(err)
	}
	sess2, snap, err := h.svc.CreateSession(proj.ID, "Session Two", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.Resize(1120, 760)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: 1})
	a.chatCtrl().BindActivePaneToSession(sess1.ID)
	tt.Frame()
	a.chatCtrl().BindActivePaneToSession(sess2.ID)
	tt.Frame()

	// Under macOS Traditional Scrolling (Natural Scrolling OFF):
	// - physical swipe LEFT produces ev.DX < 0, ScrollDirectionTraditional
	// - physical swipe RIGHT produces ev.DX > 0, ScrollDirectionTraditional
	over := func(x, dx float32) {
		at := ui.Point{X: x, Y: 400}
		tt.SendScroll(at, ui.ScrollEvent{DX: dx, Precise: true, Phase: ui.ScrollBegan, Traditional: true})
		tt.SendScroll(at, ui.ScrollEvent{Precise: true, Phase: ui.ScrollEnded, Traditional: true})
		tt.Advance(400 * time.Millisecond)
	}
	if over(100, -95); !a.collapsed {
		t.Fatal("traditional physical swipe LEFT should collapse the left sidebar")
	}
	if over(20, 95); a.collapsed {
		t.Fatal("traditional physical swipe RIGHT should expand the left sidebar")
	}

	// Content history navigation under Traditional Scrolling: physical swipe RIGHT goes BACK (sess2 -> sess1),
	// physical swipe LEFT goes FORWARD (sess1 -> sess2).
	tt.SendScroll(ui.Point{X: 700, Y: 360}, ui.ScrollEvent{DX: 0, DY: 0, Precise: true, Phase: ui.ScrollBegan, Traditional: true})
	tt.SendScroll(ui.Point{X: 700, Y: 360}, ui.ScrollEvent{DX: 50, DY: 0, Precise: true, Phase: ui.ScrollMoved, Traditional: true})
	tt.SendScroll(ui.Point{X: 700, Y: 360}, ui.ScrollEvent{DX: 50, DY: 0, Precise: true, Phase: ui.ScrollMoved, Traditional: true})
	tt.SendScroll(ui.Point{X: 700, Y: 360}, ui.ScrollEvent{DX: 0, DY: 0, Precise: true, Phase: ui.ScrollEnded, Traditional: true})
	tt.Frame()
	if cur := a.wsCtrl().EnsureLayout().Blocks[a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID].SessionID; cur != sess1.ID {
		t.Fatalf("traditional physical swipe RIGHT should navigate back to %s, got %s", sess1.ID, cur)
	}
	tt.SendScroll(ui.Point{X: 700, Y: 360}, ui.ScrollEvent{DX: 0, DY: 0, Precise: true, Phase: ui.ScrollBegan, Traditional: true})
	tt.SendScroll(ui.Point{X: 700, Y: 360}, ui.ScrollEvent{DX: -50, DY: 0, Precise: true, Phase: ui.ScrollMoved, Traditional: true})
	tt.SendScroll(ui.Point{X: 700, Y: 360}, ui.ScrollEvent{DX: -50, DY: 0, Precise: true, Phase: ui.ScrollMoved, Traditional: true})
	tt.SendScroll(ui.Point{X: 700, Y: 360}, ui.ScrollEvent{DX: 0, DY: 0, Precise: true, Phase: ui.ScrollEnded, Traditional: true})
	tt.Frame()
	if cur := a.wsCtrl().EnsureLayout().Blocks[a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID].SessionID; cur != sess2.ID {
		t.Fatalf("traditional physical swipe LEFT should navigate forward to %s, got %s", sess2.ID, cur)
	}

	// Compact drawer under Traditional Scrolling: physical swipe RIGHT opens, physical swipe LEFT closes.
	tt.Resize(700, 760)
	tt.Frame()
	if !a.wsCtrl().NavA.CompactWorkspace || a.wsCtrl().NavA.CompactSidebarOpen {
		t.Fatalf("a narrow window should put the sidebar in a closed drawer (compact=%v open=%v)", a.wsCtrl().NavA.CompactWorkspace, a.wsCtrl().NavA.CompactSidebarOpen)
	}
	if over(20, 80); !a.wsCtrl().NavA.CompactSidebarOpen {
		t.Fatal("traditional physical swipe RIGHT should open the compact sidebar")
	}
	if over(120, -80); a.wsCtrl().NavA.CompactSidebarOpen {
		t.Fatal("traditional physical swipe LEFT should close the compact sidebar")
	}
}

func TestScrollFeelSystemScrollbarPreferences(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionNatural)
	a.prefs.Interface.Motion = int(kit.MotionNatural)
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("System-Scrollbars", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Scrollbar Prefs Session", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.Resize(1120, 760)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	_, pv := seedLongScrollSession(t, a, sess.ID, h.repoDir, 18)

	// 1. AlwaysShowScrollbars renders scrollbar pixels in the right gutter without hover or scroll activity.
	tt.SetPreferences(ui.Preferences{TextScale: 1, AlwaysShowScrollbars: false})
	tt.Frame()
	tt.Advance(2 * time.Second)
	vp := messagesAt(pv)
	if vp.W <= 0 || vp.H <= 0 {
		t.Fatalf("invalid chat viewport bounds: %+v", vp)
	}
	imgHidden := tt.Image()

	tt.SetPreferences(ui.Preferences{
		TextScale:              1,
		AlwaysShowScrollbars:   true,
		ScrollbarClickJumps:    true,
		DisableScrollAnimation: true,
	})
	tt.Frame()
	tt.Advance(2 * time.Second)
	imgAlways := tt.Image()

	gutterDiff := 0
	x0 := max(0, int(vp.X+vp.W-14))
	x1 := min(imgAlways.Bounds().Max.X, int(vp.X+vp.W))
	y0 := max(0, int(vp.Y))
	y1 := min(imgAlways.Bounds().Max.Y, int(vp.Y+vp.H))
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			if imgHidden.RGBAAt(x, y) != imgAlways.RGBAAt(x, y) {
				gutterDiff++
			}
		}
	}
	if gutterDiff == 0 {
		t.Fatalf("expected AlwaysShowScrollbars=true to paint resting scrollbar in right gutter [%d..%d, %d..%d]", x0, x1, y0, y1)
	}

	// 2. DisableScrollAnimation makes discrete mouse wheel settle immediately in 1 frame (no glide).
	startY := pv.Scroll.Y()
	cx, cy := vp.X+vp.W*0.5, vp.Y+vp.H*0.45
	tt.Wheel(ui.Point{X: cx, Y: cy}, 0, -120, false, 0)
	immediateY := pv.Scroll.Y()
	if immediateY >= startY-100 {
		t.Fatalf("expected DisableScrollAnimation=true wheel to settle immediately (startY=%v immediateY=%v)", startY, immediateY)
	}
	tt.Advance(200 * time.Millisecond)
	if math.Abs(float64(pv.Scroll.Y()-immediateY)) > 0.5 {
		t.Fatalf("expected no residual wheel glide when DisableScrollAnimation=true (immediate=%v after=%v)", immediateY, pv.Scroll.Y())
	}

	// 3. ScrollbarClickJumps jumps directly toward top of track when clicking near top.
	barX := vp.X + vp.W - 6
	topTrackY := vp.Y + 24
	tt.MoveTo(ui.Point{X: barX, Y: topTrackY})
	tt.Press(ui.Point{X: barX, Y: topTrackY}, 0)
	tt.Release(ui.Point{X: barX, Y: topTrackY})
	tt.Frame()
	if pv.Scroll.Y() > pv.Scroll.MaxY()*0.2 {
		t.Fatalf("expected ScrollbarClickJumps top track click to jump near top, got Y=%v MaxY=%v", pv.Scroll.Y(), pv.Scroll.MaxY())
	}
}

func runScrollFeelBilingualStreamCheck(t *testing.T) {
	t.Helper()
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionNatural)
	a.prefs.Interface.Motion = int(kit.MotionNatural)
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("Bilingual-Stream-Scroll", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Bilingual reveal pin check", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.Resize(402, 874)
	tt.SetPreferences(ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: false, TextScale: 1})
	a.chatCtrl().BindActivePaneToSession(sess.ID)

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Status = "idle"
	enBody := strings.Join([]string{
		"1. First architectural note explains why input event loops, layout passes, and frame presentation must agree on viewport bounds across every animation tick.",
		"2. Second detail covers markdown word-by-word reveal pacing, paragraph alignment, and line wrapping inside narrow phone screens during live translation.",
		"3. Third note describes how offscreen block height grows before reaching the visible viewport when early list items wrap onto additional Chinese lines.",
		"4. Fourth point tracks layout calculation versus paint invalidation timing so newly revealed characters do not lag one vsync behind MaxY.",
		"5. Fifth item explains bilingual alignment between English source blocks and Chinese translation subtext rails across numbered list entries.",
		"6. Sixth point verifies that mobile touch scrolling and fling momentum are never cancelled by automatic bottom-pinning updates.",
		"7. Seventh item covers idle convergence so frame callbacks drop completely to zero once markdown reveal and fade timers complete.",
		"8. Eighth point summarizes dirty checking so idle frames produce zero spurious redraws once reveal finishes cleanly.",
		"ANCHOR_BOTTOM_LINE: Memory synchronization stays anchored after all paragraphs wrap.",
	}, "\n\n")
	asst := &chat.AgentRenderItem{
		ID: "a-bi-stream", UIKey: "a-bi-stream", TurnID: "t-bi-stream",
		Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed",
		Text: enBody,
	}
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u-bi-stream", UIKey: "u-bi-stream", TurnID: "t-bi-stream", Kind: "user", Completed: true, Status: "completed", Text: "Explain translation layout stability across long mobile replies."},
		asst,
	}
	for _, it := range sv.Items {
		sv.IndexRenderItem(it)
	}
	sv.ContentSeq++
	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	pv := a.chatCtrl().State.EnsurePaneView(blkID)
	pv.OpenAtNewest()
	pv.Scroll.ScrollTo(0, 1e9)
	tt.Frame()
	tt.Frame()
	if !a.viewport.DockedComposer || pv.Scroll.MaxY() <= 60 {
		t.Fatalf("expected mobile docked composer with overflowing content, docked=%v maxY=%.1f", a.viewport.DockedComposer, pv.Scroll.MaxY())
	}
	// Device Phrase Translate settings live in the local node's NodeConfig and
	// are fetched during client bootstrap, so set them after the first frames.
	setTestTranslationEnabled(a, true)
	setTestTranslationReadingMode(a, prefs.TranslationModeBilingual)

	zhChunks := []string{
		"1. 第一条架构说明阐述了为什么输入事件循环、布局阶段以及帧提交必须在每一个动画时钟周期内保持视口边界完全一致，否则滚动位置会出现滞后与回弹。",
		"\n\n2. 第二条细节涵盖了逐词渐显节奏、段落对齐方式以及在窄屏手机视图中开启实时双语对照翻译时连续换行导致的高度增长现象。",
		"\n\n3. 第三条说明了当较早的列表项在视口上方发生换行并增加整行高度时，即使当前会话内容版本号未变，滚动条也必须在同一帧内贴底。",
		"\n\n4. 第四点追踪了布局阶段与绘制阶段的时序差异，避免文字渐显换行后视口先向下跳变一行再在下一帧突然回弹的闪烁问题。\n\n5. 第五条解释了英文原段落与中文双语引用条在列表中的逐块对齐规则。\n\n6. 第六条确认触摸拖拽和惯性滑动不会被自动贴底误伤。\n\n7. 第七条说明渐显结束后空闲帧完全静止。\n\n8. 第八点总结了脏检查策略，确保全部文字渐显完成后恢复静止。\n\n底部锚点段落：内存同步在所有段落换行后依然保持稳定对齐。",
	}
	nonSeqWrapGrows := 0
	prevMaxY := pv.Scroll.MaxY()
	var prevAnchorY float32
	hasPrevAnchor := false
	accum := ""
	for cIdx, chunk := range zhChunks {
		accum += chunk
		a.translation().ApplyExtensionOverlayEvent(chat.NewSessionOverlayTarget(sv, sess.ID), agentproto.SessionEvent{
			SessionID: sess.ID, ItemID: asst.ID, Type: agentproto.SessionEventExtensionOverlay,
			Overlay: &agentproto.TurnItemOverlay{
				PluginID: translationui.PluginID, Kind: "assistant_translation",
				Status: "translating", Translated: accum, ReadingText: accum,
			},
		})
		for f := 0; f < 18; f++ {
			seqUpdated := f == 0
			if f > 0 {
				tt.Advance(16 * time.Millisecond)
			}
			tt.Frame()
			if dist := pv.Scroll.MaxY() - pv.Scroll.Y(); dist > 0.5 {
				t.Fatalf("chunk %d frame %d: scroll lagged behind MaxY by %.2fpt (Y=%.2f MaxY=%.2f)", cIdx, f, dist, pv.Scroll.Y(), pv.Scroll.MaxY())
			}
			if !seqUpdated && pv.Scroll.MaxY() > prevMaxY+1 {
				nonSeqWrapGrows++
			}
			prevMaxY = pv.Scroll.MaxY()
			if anchor, ok := findAccessContaining(tt, "ANCHOR_BOTTOM_LINE"); ok {
				if hasPrevAnchor && anchor.Bounds.Y-prevAnchorY > 1.5 {
					t.Fatalf("chunk %d frame %d: bottom anchor jumped down by %.2fpt (%.2f -> %.2f)", cIdx, f, anchor.Bounds.Y-prevAnchorY, prevAnchorY, anchor.Bounds.Y)
				}
				prevAnchorY, hasPrevAnchor = anchor.Bounds.Y, true
			}
		}
	}
	if nonSeqWrapGrows < 2 {
		t.Fatalf("expected >= 2 non-contentSeq reveal height grows during bilingual stream, got %d", nonSeqWrapGrows)
	}
	a.translation().ApplyExtensionOverlayEvent(chat.NewSessionOverlayTarget(sv, sess.ID), agentproto.SessionEvent{
		SessionID: sess.ID, ItemID: asst.ID, Type: agentproto.SessionEventExtensionOverlay,
		Overlay: &agentproto.TurnItemOverlay{
			PluginID: translationui.PluginID, Kind: "assistant_translation",
			Status: "ready", Translated: accum, ReadingText: accum,
		},
	})
	for range 30 {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	if !pv.Follows() || pv.Scroll.Active() || tt.Animating() {
		t.Fatalf("expected calm pinned idle state after stream settles (pinned=%v scrolling=%v moving=%v)", pv.Follows(), pv.Scroll.Active(), tt.Animating())
	}
}

func runScrollFeelAssistantStreamCheck(t *testing.T) {
	t.Helper()
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionNatural)
	a.prefs.Interface.Motion = int(kit.MotionNatural)
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("Asst-Stream-Scroll", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Assistant reveal pin check", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.Resize(1120, 760)
	tt.SetPreferences(ui.Preferences{ReduceMotion: false, TextScale: 1})
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	sv, pv := seedLongScrollSession(t, a, sess.ID, h.repoDir, 10)
	// Exceed desktop turnCol MinHeight(stageH) before streaming chunks so every wrapped line grows MaxY.
	seedProse := strings.Repeat("Opening context exceeds the desktop active turn stage minimum height so subsequent streamed wraps grow MaxY immediately. ", 16)
	live := &chat.AgentRenderItem{
		ID: "a-live-stream", UIKey: "a-live-stream", TurnID: "turn-live",
		Kind: "assistant", Phase: "final_answer", Completed: false, Status: "running",
		Text: strings.Join([]string{seedProse, seedProse, seedProse}, "\n\n"),
	}
	sv.Status = "running"
	sv.ActiveTurnID = "turn-live"
	sv.Items = append(sv.Items,
		&chat.AgentRenderItem{ID: "u-live", UIKey: "u-live", TurnID: "turn-live", Kind: "user", Completed: true, Status: "completed", Text: "Stream a multi-line reply"},
		live,
	)
	for _, it := range sv.Items[len(sv.Items)-2:] {
		sv.IndexRenderItem(it)
	}
	sv.ContentSeq++
	pv.OpenAtNewest()
	pv.Scroll.ScrollTo(0, 1e9)
	for range 30 {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}

	chunks := []string{
		"\n\nParagraph one adds substantial prose across the width of the chat pane so word-by-word reveal crosses multiple wrapped lines on intermediate animation ticks without new server events arriving. " + strings.Repeat("Additional detail words keep progressive reveal wrapping line after line during playback. ", 6),
		"\n\nParagraph two continues adding explanatory text so we observe repeated layout height expansions during pure client reveal ticks while staying glued to the bottom edge. " + strings.Repeat("Extra explanatory prose wraps across several lines while staying pinned cleanly at the bottom. ", 6),
	}
	nonSeqWrapGrows := 0
	prevMaxY := pv.Scroll.MaxY()
	for cIdx, ch := range chunks {
		live.Text += ch
		sv.ContentSeq++
		for f := 0; f < 16; f++ {
			if f > 0 {
				tt.Advance(16 * time.Millisecond)
			}
			tt.Frame()
			if dist := pv.Scroll.MaxY() - pv.Scroll.Y(); dist > 0.5 {
				t.Fatalf("assistant chunk %d frame %d: scroll lagged behind MaxY by %.2fpt (Y=%.2f MaxY=%.2f)", cIdx, f, dist, pv.Scroll.Y(), pv.Scroll.MaxY())
			}
			if f > 0 && pv.Scroll.MaxY() > prevMaxY+1 {
				nonSeqWrapGrows++
			}
			prevMaxY = pv.Scroll.MaxY()
		}
	}
	if nonSeqWrapGrows < 2 {
		t.Fatalf("expected >= 2 non-contentSeq reveal height grows during assistant stream, got %d", nonSeqWrapGrows)
	}
	live.Completed = true
	live.Status = "completed"
	sv.Status = "idle"
	sv.ActiveTurnID = ""
	sv.ContentSeq++
	for range 30 {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	if pv.Scroll.Active() || tt.Animating() {
		t.Fatalf("expected settled idle state after assistant stream (scrolling=%v moving=%v)", pv.Scroll.Active(), tt.Animating())
	}
}

func pumpRevealBurstForUnpinTest(tt *testpreview.Tester, sv *chat.SessionView, live *chat.AgentRenderItem, line string) {
	live.Text += line
	sv.ContentSeq++
	tt.Frame()
	if !tt.Animating() {
		// Ensure the first frame leaves buffered reveal work pending.
		live.Text += "\n\nExtra buffered paragraph with many words to keep markdown reveal active across frames while testing input unpinning behavior."
		sv.ContentSeq++
		tt.Frame()
	}
}

func runScrollFeelUnpinDuringActiveRevealCheck(t *testing.T) {
	t.Helper()
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionNatural)
	a.prefs.Interface.Motion = int(kit.MotionNatural)
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("Reveal-Unpin", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Unpin during reveal", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.Resize(1120, 760)
	tt.SetPreferences(ui.Preferences{ReduceMotion: false, TextScale: 1})
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	sv, pv := seedLongScrollSession(t, a, sess.ID, h.repoDir, 16)
	live := &chat.AgentRenderItem{
		ID: "a-unpin-stream", UIKey: "a-unpin-stream", TurnID: "turn-unpin",
		Kind: "assistant", Phase: "final_answer", Completed: false, Status: "running",
		Text: "Starting active reveal.",
	}
	sv.Status = "running"
	sv.ActiveTurnID = "turn-unpin"
	sv.Items = append(sv.Items, live)
	sv.IndexRenderItem(live)
	sv.ContentSeq++
	pv.OpenAtNewest()
	pv.Scroll.ScrollTo(0, 1e9)
	tt.Frame()
	tt.Frame()

	vp := messagesAt(pv)
	cx, cy := vp.X+vp.W*0.5, vp.Y+vp.H*0.45

	// 1. Mouse wheel up during active reveal unpins and resists snap-back on reveal frames.
	pumpRevealBurstForUnpinTest(tt, sv, live, "\n\nStreaming wheel burst with enough extra tokens to wrap multiple lines during glide and keep words coming in.")
	if !tt.Animating() {
		t.Fatal("expected words still coming in before wheel unpin")
	}
	tt.MoveTo(ui.Point{X: cx, Y: cy})
	tt.Wheel(ui.Point{X: cx, Y: cy}, 0, -140, false, 0)
	tt.Advance(220 * time.Millisecond)
	for range 5 {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	if pv.Follows() || pv.Scroll.Y() >= pv.Scroll.MaxY()-40 {
		t.Fatalf("wheel up during reveal failed to stay unpinned: pinned=%v Y=%.1f MaxY=%.1f", pv.Follows(), pv.Scroll.Y(), pv.Scroll.MaxY())
	}
	tt.Wheel(ui.Point{X: cx, Y: cy}, 0, 500, false, 0)
	tt.Advance(260 * time.Millisecond)
	if !pv.Follows() {
		t.Fatalf("wheel down did not re-pin (Y=%.1f MaxY=%.1f)", pv.Scroll.Y(), pv.Scroll.MaxY())
	}

	// 2. Phased trackpad swipe up during active reveal unpins cleanly.
	pumpRevealBurstForUnpinTest(tt, sv, live, "\n\nStreaming trackpad burst with many words so progressive reveal stays active while swiping away from bottom.")
	tt.SendScroll(ui.Point{X: cx, Y: cy}, ui.ScrollEvent{DX: 0, DY: 0, Precise: true, Phase: ui.ScrollBegan})
	for range 5 {
		tt.SendScroll(ui.Point{X: cx, Y: cy}, ui.ScrollEvent{DX: 0, DY: -14, Precise: true, Phase: ui.ScrollMoved})
	}
	tt.SendScroll(ui.Point{X: cx, Y: cy}, ui.ScrollEvent{DX: 0, DY: 0, Precise: true, Phase: ui.ScrollEnded})
	tt.SendScroll(ui.Point{X: cx, Y: cy}, ui.ScrollEvent{DX: 0, DY: 0, Precise: true, Phase: ui.ScrollNoPhase, Momentum: true})
	for range 5 {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	if pv.Follows() || pv.Scroll.Y() >= pv.Scroll.MaxY()-20 {
		t.Fatalf("trackpad swipe up during reveal failed to stay unpinned: pinned=%v Y=%.1f MaxY=%.1f", pv.Follows(), pv.Scroll.Y(), pv.Scroll.MaxY())
	}
	tt.SendScroll(ui.Point{X: cx, Y: cy}, ui.ScrollEvent{DX: 0, DY: 260, Precise: true, Phase: ui.ScrollBegan})
	tt.SendScroll(ui.Point{X: cx, Y: cy}, ui.ScrollEvent{DX: 0, DY: 0, Precise: true, Phase: ui.ScrollEnded})
	tt.SendScroll(ui.Point{X: cx, Y: cy}, ui.ScrollEvent{DX: 0, DY: 0, Precise: true, Phase: ui.ScrollNoPhase, Momentum: true})
	tt.Frame()
	if !pv.Follows() {
		t.Fatalf("trackpad swipe down did not re-pin (Y=%.1f MaxY=%.1f)", pv.Scroll.Y(), pv.Scroll.MaxY())
	}

	// 3. Scrollbar thumb drag up during active reveal unpins cleanly.
	pumpRevealBurstForUnpinTest(tt, sv, live, "\n\nStreaming thumb drag burst with enough words to keep markdown reveal ticks active during drag.")
	barX := vp.X + vp.W - 7
	thumbY := vp.Y + vp.H - 20
	tt.MoveTo(ui.Point{X: barX, Y: thumbY})
	tt.Frame()
	tt.Press(ui.Point{X: barX, Y: thumbY}, 0)
	tt.Frame()
	tt.MoveTo(ui.Point{X: barX, Y: thumbY - 110})
	tt.Frame()
	tt.Release(ui.Point{X: barX, Y: thumbY - 110})
	for range 5 {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	if pv.Follows() || pv.Scroll.Y() >= pv.Scroll.MaxY()-50 {
		t.Fatalf("scrollbar drag up during reveal failed to stay unpinned: pinned=%v Y=%.1f MaxY=%.1f", pv.Follows(), pv.Scroll.Y(), pv.Scroll.MaxY())
	}
}

func TestScrollFeelStreamingRevealDoesNotBounceOrBlockUnpin(t *testing.T) {
	t.Run("bilingual_translation_stream", runScrollFeelBilingualStreamCheck)
	t.Run("assistant_markdown_stream", runScrollFeelAssistantStreamCheck)
	t.Run("three_inputs_unpin_during_active_reveal", runScrollFeelUnpinDuringActiveRevealCheck)
}

func setupVirtualizationBoundaryApp(t *testing.T, winW, winH float32) (*app, string, *chat.SessionView, *chat.PaneView, *testpreview.Tester) {
	t.Helper()
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("Virt-Stability", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Virtualization Convergence", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.Resize(winW, winH)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: 1})
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	sv, pv := seedLongScrollSession(t, a, sess.ID, h.repoDir, 14)

	// Make turn 11 tall and ensure turn 12 + 13 exceed (vpH + overscan) at winH
	// so turn 11 collapses cleanly during warmup.
	for _, it := range sv.Items {
		switch it.ID {
		case "a-11":
			it.Text += "\n\n" + strings.Repeat("Boundary turn prose paragraph adding deterministic vertical height to reproduce stale placeholder deltas cleanly.\n\n", 8)
		case "a-12":
			it.Text += "\n\n" + strings.Repeat("Lower turn filler paragraph pushing turn 11 just past overscan at tight viewport height.\n\n", 10)
		}
	}
	sv.ContentSeq++
	pv.OpenAtNewest()
	pv.Scroll.ScrollTo(0, 1e9)
	for range 4 {
		tt.Frame()
	}
	return a, sess.ID, sv, pv, tt
}

// runTallerWindowCheck makes the window of a chat that stands at its end taller, so
// that a turn comes into view whose height the list did not know yet.
func runTallerWindowCheck(t *testing.T) {
	const smallWinH = 520
	_, _, sv, pv, tt := setupVirtualizationBoundaryApp(t, 1120, smallWinH)

	var a13 *chat.AgentRenderItem
	for _, it := range sv.Items {
		if it.ID == "a-13" {
			a13 = it
			break
		}
	}
	if a13 == nil {
		t.Fatal("missing a-13 item")
	}
	// Grow turn 13 just past smallWinH's (viewH + overscan + hysteresis) so turn 11 collapses cleanly.
	for step := 0; tt.HasText("Turn 11 answer") && step < 60; step++ {
		a13.Text += "\n\nBoundary filler paragraph adding deterministic height below turn 11 so turn 11 moves past collapse hysteresis."
		sv.ContentSeq++
		for range 3 {
			tt.Frame()
		}
	}
	if tt.HasText("Turn 11 answer") {
		t.Fatalf("expected turn 11 collapsed offscreen at winH=%d (MaxY=%.1f)", smallWinH, pv.Scroll.MaxY())
	}

	// Expand viewport height while keeping width constant so colMaxW stays identical
	// and turn 11 enters [bandTop, bandBot] while pinned at bottom.
	const expandH = 1000
	tt.Resize(1120, expandH)

	type sample struct {
		y, maxY         float32
		pinned, mounted bool
	}
	samples := make([]sample, 12)
	for i := range samples {
		tt.Frame()
		samples[i] = sample{
			y:       pv.Scroll.Y(),
			maxY:    pv.Scroll.MaxY(),
			pinned:  pv.Follows(),
			mounted: tt.HasText("Turn 11 answer"),
		}
	}
	if !samples[len(samples)-1].mounted {
		t.Fatalf("expected turn 11 to remain mounted after viewport growth (winH %d -> %d); samples=%+v", smallWinH, expandH, samples)
	}
	for i := 3; i < len(samples); i++ {
		if !samples[i].pinned {
			t.Fatalf("frame %d lost PinnedBottom: %+v", i, samples[i])
		}
		if dMax := math.Abs(float64(samples[i].maxY - samples[3].maxY)); dMax > 0.5 {
			t.Fatalf("frame %d MaxY oscillated by %.2fpx (samples=%+v)", i, dMax, samples)
		}
		if dY := math.Abs(float64(samples[i].y - samples[3].y)); dY > 0.5 {
			t.Fatalf("frame %d Scroll.Y() oscillated by %.2fpx (samples=%+v)", i, dY, samples)
		}
	}
}

func TestScrollFeelTurnsComeIntoViewWithoutFlicker(t *testing.T) {
	t.Run("taller_window_pinned_bottom", runTallerWindowCheck)

	t.Run("translation_toggle_refreshes_turn_heights", func(t *testing.T) {
		a, sessID, sv, pv, tt := setupVirtualizationBoundaryApp(t, 1120, 760)
		for _, it := range sv.Items {
			if it.Kind != "assistant" {
				continue
			}
			zh := strings.Repeat("这是用于验证双语切换后立即刷新缓存高度并平稳贴底的中文对照译文段落。\n\n", 3)
			a.translation().ApplyExtensionOverlayEvent(chat.NewSessionOverlayTarget(sv, sessID), agentproto.SessionEvent{
				SessionID: sessID, ItemID: it.ID, Type: agentproto.SessionEventExtensionOverlay,
				Overlay: &agentproto.TurnItemOverlay{
					PluginID: translationui.PluginID, Kind: "assistant_translation",
					Status: "ready", Translated: zh, ReadingText: zh,
				},
			})
		}
		for range 3 {
			tt.Frame()
		}
		oldMaxY := pv.Scroll.MaxY()

		setTestTranslationEnabled(a, true)
		setTestTranslationReadingMode(a, prefs.TranslationModeBilingual)
		for range 4 {
			tt.Frame()
		}
		if pv.Scroll.MaxY() <= oldMaxY+20 {
			t.Fatalf("expected the translations to make the turns taller: old=%.1f new=%.1f", oldMaxY, pv.Scroll.MaxY())
		}
		baseMaxY := pv.Scroll.MaxY()
		baseY := pv.Scroll.Y()
		for i := range 8 {
			tt.Frame()
			if !pv.Follows() {
				t.Fatalf("frame %d lost PinnedBottom after translation toggle", i)
			}
			if dMax := math.Abs(float64(pv.Scroll.MaxY() - baseMaxY)); dMax > 0.5 {
				t.Fatalf("frame %d MaxY drifted by %.2fpx after translation toggle", i, dMax)
			}
			if dY := math.Abs(float64(pv.Scroll.Y() - baseY)); dY > 0.5 {
				t.Fatalf("frame %d Scroll.Y() drifted by %.2fpx after translation toggle", i, dY)
			}
		}
	})

	t.Run("boundary_hysteresis_no_thrashing", func(t *testing.T) {
		_, _, _, pv, tt := setupVirtualizationBoundaryApp(t, 1120, 760)
		expandY := float32(-1)
		for y := pv.Scroll.MaxY(); y >= 0; y -= 40 {
			pv.Scroll.ScrollTo(0, y)
			tt.Frame()
			tt.Frame()
			if tt.HasText("Turn 08 answer") {
				expandY = y
				break
			}
		}
		if expandY < 0 {
			t.Fatal("failed to find scroll position where collapsed turn 08 expands")
		}
		baseMaxY := pv.Scroll.MaxY()
		for i := range 10 {
			if i%2 == 0 {
				pv.Scroll.ScrollTo(0, min(pv.Scroll.MaxY(), expandY+30))
			} else {
				pv.Scroll.ScrollTo(0, max(0, expandY-30))
			}
			tt.Frame()
			if dMax := math.Abs(float64(pv.Scroll.MaxY() - baseMaxY)); dMax > 0.5 {
				t.Fatalf("boundary oscillation iteration %d changed MaxY by %.2fpx (%.1f vs %.1f)", i, dMax, pv.Scroll.MaxY(), baseMaxY)
			}
		}
	})
}

func TestScrollUpNearTopPrefetchesOlderTurnsAndDefersWhileActive(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.prefs.Interface.Motion = int(kit.MotionOff)
	gw := a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("Prefetch-Scroll", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Prefetch Scroll Session", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.Resize(1120, 760)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: 1})
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	sv, pv := seedLongScrollSession(t, a, sess.ID, h.repoDir, 24)
	sv.Truncated = true
	sv.OlderPull.OldestLoadedTurnID = "turn-00"
	sv.ContentSeq++
	pv.OpenAtNewest()
	pv.Scroll.ScrollTo(0, 1e9)
	for range 4 {
		tt.Frame()
	}

	var olderCalls atomic.Int32
	gw.Handle("agent.session.older_turns", func(_ context.Context, _ string, _ json.RawMessage) (any, error) {
		olderCalls.Add(1)
		return agentproto.OlderTurnsResult{
			Turns: []agentproto.HydrateTurn{
				{
					TurnID: "turn-old-0",
					Status: "completed",
					Items: []agentproto.TurnItem{
						{ID: "u-old-0", Kind: "user", Text: "Old question 0", Status: "completed"},
						{ID: "a-old-0", Kind: "assistant", Text: "Old answer 0\n\n" + strings.Repeat("Older turn paragraph 0.\n", 4), Status: "completed"},
					},
				},
				{
					TurnID: "turn-old-1",
					Status: "completed",
					Items: []agentproto.TurnItem{
						{ID: "u-old-1", Kind: "user", Text: "Old question 1", Status: "completed"},
						{ID: "a-old-1", Kind: "assistant", Text: "Old answer 1\n\n" + strings.Repeat("Older turn paragraph 1.\n", 4), Status: "completed"},
					},
				},
			},
			HasMore: false,
		}, nil
	})

	if olderCalls.Load() != 0 {
		t.Fatalf("expected 0 older_turns calls while pinned at bottom, got %d", olderCalls.Load())
	}
	initialItems := len(sv.Items)
	vp := messagesAt(pv)
	cx, cy := vp.X+vp.W*0.5, vp.Y+vp.H*0.45
	prefetchMargin := max(float32(480), vp.H*0.75)

	// Scroll upward smoothly into the top prefetch band using ScrollPhaseChanged so Scroll.Active() stays true.
	tt.SendScroll(ui.Point{X: cx, Y: cy}, ui.ScrollEvent{DX: 0, DY: 0, Precise: true, Phase: ui.ScrollBegan})
	for step := 0; step < 30 && (pv.Scroll.Y() > prefetchMargin || olderCalls.Load() == 0); step++ {
		tt.SendScroll(ui.Point{X: cx, Y: cy}, ui.ScrollEvent{DX: 0, DY: -220, Precise: true, Phase: ui.ScrollMoved})
		tt.Frame()
		if pv.Scroll.Y() <= 1 {
			break
		}
	}
	if olderCalls.Load() != 1 {
		t.Fatalf("expected upward scroll into prefetch margin (<=%.1f) to trigger 1 older_turns call (Y=%.1f), got %d", prefetchMargin, pv.Scroll.Y(), olderCalls.Load())
	}
	if !pv.Scroll.Active() {
		t.Fatal("expected Scroll.Active() true while ScrollPhaseChanged gesture is in flight")
	}
	if sv.OlderPull.PendingOlder == nil || len(sv.Items) != initialItems {
		t.Fatalf("expected older_turns result deferred in PendingOlder while scroll is active: pending=%v items=%d/%d", sv.OlderPull.PendingOlder != nil, len(sv.Items), initialItems)
	}

	// Finish scroll gesture and advance frames until PendingOlder commits and prependAnchor settles.
	yDuringActive := pv.Scroll.Y()
	tt.SendScroll(ui.Point{X: cx, Y: cy}, ui.ScrollEvent{DX: 0, DY: 0, Precise: true, Phase: ui.ScrollEnded})
	tt.SendScroll(ui.Point{X: cx, Y: cy}, ui.ScrollEvent{DX: 0, DY: 0, Precise: true, Phase: ui.ScrollNoPhase, Momentum: true})
	tt.Advance(250 * time.Millisecond)
	for range 4 {
		tt.Frame()
	}

	if sv.OlderPull.PendingOlder != nil {
		t.Fatal("expected PendingOlder committed after scroll settled")
	}
	if len(sv.Items) != initialItems+4 {
		t.Fatalf("expected 4 prepended items (%d -> %d), got %d", initialItems, initialItems+4, len(sv.Items))
	}
	if sv.Truncated {
		t.Fatal("expected Truncated=false after HasMore=false older page applied")
	}
	if pv.Scroll.Y() <= yDuringActive {
		t.Fatalf("expected prependAnchor to shift Scroll.Y() down cleanly (was %.1f, now %.1f)", yDuringActive, pv.Scroll.Y())
	}

	// Scroll back down to bottom -> PinnedBottom recovers cleanly.
	for range 4 {
		tt.Wheel(ui.Point{X: cx, Y: cy}, 0, 3000, false, 0)
		tt.Advance(150 * time.Millisecond)
	}
	tt.Frame()
	if !pv.Follows() {
		t.Fatalf("expected scrolling back to bottom to re-pin (Y=%.1f MaxY=%.1f)", pv.Scroll.Y(), pv.Scroll.MaxY())
	}
}

// Glass pane surfaces are translucent, so any transcript drawn behind the
// composer shows through it.
func TestDesktopTranscriptEndsAboveComposer(t *testing.T) {
	a, _, _, sess, blk, _ := newMobileAdaptiveTestApp(t, true)
	a.material = 0
	seedLongScrollSession(t, a, sess.ID, t.TempDir(), 4)
	a.chatCtrl().SwitchBlockSession(blk, sess.ID)
	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)

	tt := newClockTester(t, a.inWindow(), 900, 640)
	for range 3 {
		tt.Frame()
	}
	viewport := messagesAt(pv)
	if viewport.H <= 0 || pv.ComposerH <= 0 {
		t.Fatalf("expected laid out transcript and composer: viewport=%+v composerH=%.1f", viewport, pv.ComposerH)
	}
	if bottom := viewport.Y + viewport.H + pv.ComposerH; bottom > 640.5 {
		t.Fatalf("transcript runs under the composer: viewport=%+v composerH=%.1f", viewport, pv.ComposerH)
	}
}
