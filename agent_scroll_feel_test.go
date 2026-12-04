package main

import (
	chat "kong/internal/ui/chat"
	"context"
	"encoding/json"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"math"
	"os"
	"path/filepath"
	"runtime"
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

func TestScrollFeelShortcutRegisterZeroAlloc(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	a := newApp()

	var svcs ui.Services
	view := func(c *ui.Context) {
		svcs = c.Services()
		a.shortcuts().Register(c)
	}
	stTester := ui.NewTester(view, 400, 300)
	stTester.Frame()
	stTester.Frame()

	s := a.shortcuts()
	if got := testing.AllocsPerRun(50, func() { s.EnsureCompiled() }); got > 0 {
		t.Fatalf("expected 0 allocs in ensureCompiledShortcuts, got %.1f", got)
	}
	if got := testing.AllocsPerRun(50, func() { _ = s.CacheForContext(svcs) }); got > 0 {
		t.Fatalf("expected 0 allocs in shortcutCacheForContext, got %.1f", got)
	}
	runtime.KeepAlive(stTester)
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
	tt.SetSize(1180, 780)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: 1})
	a.chatCtrl().BindActivePaneToSession(sess.ID)

	sv, pv := seedLongScrollSession(t, a, sess.ID, h.repoDir, 40)
	tt.Frame()
	tt.Frame()

	if !pv.Creating.PinnedBottom {
		t.Fatal("expected long session initially pinned at bottom")
	}
	if pv.Scroll.MaxY <= 1500 {
		t.Fatalf("expected tall scrollable timeline, got MaxY=%v", pv.Scroll.MaxY)
	}
	// Verify bottom visible turns remained mounted on followBottom frames (not accidentally collapsed by math.MaxFloat32).
	if !tt.HasText("Turn 39 answer referencing sample.go and docs.") && !tt.HasText("Turn 39") {
		t.Fatalf("expected latest turn text mounted while pinned at bottom; sample texts=%v", tt.Texts()[:min(10, len(tt.Texts()))])
	}

	// Unpin into middle of timeline, warm up, and measure steady-state frame allocations.
	pv.Creating.PinnedBottom = false
	pv.Scroll.Y = max(200, pv.Scroll.MaxY-500)
	tt.Frame()
	tt.Frame()

	allocs := testing.AllocsPerRun(15, func() {
		pv.Scroll.Y -= 8
		if pv.Scroll.Y < 100 {
			pv.Scroll.Y = max(200, pv.Scroll.MaxY-400)
		}
		tt.Frame()
	})
	t.Logf("steady-state 40-turn session scroll frame allocs=%.1f (turns=%d, cachedHeights=%d)", allocs, len(sv.Items)/4, len(pv.MdLayout.TurnHeights))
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
			tt.SetSize(1120, 760)
			tt.SetPreferences(ui.Preferences{ReduceMotion: reduce, TextScale: 1})
			a.chatCtrl().BindActivePaneToSession(sess.ID)
			sv, pv := seedLongScrollSession(t, a, sess.ID, h.repoDir, 18)
			tt.Frame()
			tt.Frame()

			vp := pv.MdLayout.ChatViewportBounds
			cx, cy := vp.X+vp.W*0.5, vp.Y+vp.H*0.45

			// 1. Mouse wheel upward unpins cleanly and stays unpinned when new tokens arrive.
			tt.Move(cx, cy)
			tt.Wheel(cx, cy, 0, -140)
			tt.Advance(220 * time.Millisecond)
			if pv.Creating.PinnedBottom {
				t.Fatalf("%s: mouse wheel upward should unpin from bottom (Y=%v MaxY=%v)", motionName, pv.Scroll.Y, pv.Scroll.MaxY)
			}
			savedY := pv.Scroll.Y
			sv.ContentSeq++
			tt.Frame()
			if math.Abs(float64(pv.Scroll.Y-savedY)) > 1 {
				t.Fatalf("%s: contentSeq update snapped scrolled-up wheel position from %v to %v", motionName, savedY, pv.Scroll.Y)
			}

			// Re-pin at bottom with wheel down.
			tt.Wheel(cx, cy, 0, 400)
			tt.Advance(250 * time.Millisecond)
			if !pv.Creating.PinnedBottom {
				t.Fatalf("%s: wheel back to bottom should re-pin (Y=%v MaxY=%v)", motionName, pv.Scroll.Y, pv.Scroll.MaxY)
			}

			// 2. Small-step phased trackpad swipes upward unpin without snapping back.
			tt.ScrollPhase(cx, cy, 0, 0, ui.ScrollPhaseBegan, ui.ScrollPhaseNone)
			for range 5 {
				tt.ScrollPhase(cx, cy, 0, -12, ui.ScrollPhaseChanged, ui.ScrollPhaseNone)
			}
			tt.ScrollPhase(cx, cy, 0, 0, ui.ScrollPhaseEnded, ui.ScrollPhaseNone)
			tt.ScrollPhase(cx, cy, 0, 0, ui.ScrollPhaseNone, ui.ScrollPhaseEnded)
			tt.Frame()
			if pv.Creating.PinnedBottom || pv.Scroll.Y >= pv.Scroll.MaxY-20 {
				t.Fatalf("%s: phased trackpad swipe should unpin upward: Y=%v MaxY=%v pinned=%v", motionName, pv.Scroll.Y, pv.Scroll.MaxY, pv.Creating.PinnedBottom)
			}
			// Re-pin back to bottom with phased trackpad downward.
			tt.ScrollPhase(cx, cy, 0, 200, ui.ScrollPhaseBegan, ui.ScrollPhaseNone)
			tt.ScrollPhase(cx, cy, 0, 0, ui.ScrollPhaseEnded, ui.ScrollPhaseNone)
			tt.ScrollPhase(cx, cy, 0, 0, ui.ScrollPhaseNone, ui.ScrollPhaseEnded)
			tt.Frame()
			if !pv.Creating.PinnedBottom {
				t.Fatalf("%s: phased trackpad down should re-pin (Y=%v MaxY=%v)", motionName, pv.Scroll.Y, pv.Scroll.MaxY)
			}

			// 3. Scrollbar thumb drag upward unpins and keeps position.
			inR, ok := tt.Find(a.msg().AgentComposerPlaceholder())
			if !ok {
				t.Fatalf("%s: expected composer placeholder", motionName)
			}
			barX := vp.X + vp.W - 7
			thumbY := inR.Y - 36
			tt.Move(barX, thumbY)
			tt.Frame()
			tt.Press(barX, thumbY)
			tt.Frame()
			tt.Move(barX, thumbY-110)
			tt.Frame()
			tt.Release(barX, thumbY-110)
			tt.Frame()
			if pv.Creating.PinnedBottom || pv.Scroll.Y >= pv.Scroll.MaxY-50 {
				t.Fatalf("%s: scrollbar thumb drag upward should unpin: Y=%v MaxY=%v pinned=%v", motionName, pv.Scroll.Y, pv.Scroll.MaxY, pv.Creating.PinnedBottom)
			}
		})
	}
}

func TestScrollFeelCodeBlockAxisAndHistoryDisambiguation(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Trackpad = true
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
	tt.SetSize(1120, 760)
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
	startY := pv.Scroll.Y
	tt.Move(cx, cy)
	tt.ScrollPhase(cx, cy, -2, -32, ui.ScrollPhaseBegan, ui.ScrollPhaseNone)
	tt.ScrollPhase(cx, cy, -1.5, -36, ui.ScrollPhaseChanged, ui.ScrollPhaseNone)
	tt.ScrollPhase(cx, cy, 0, 0, ui.ScrollPhaseEnded, ui.ScrollPhaseNone)
	tt.ScrollPhase(cx, cy, 0, 0, ui.ScrollPhaseNone, ui.ScrollPhaseEnded)
	tt.Frame()
	if pv.Scroll.Y >= startY-30 {
		t.Fatalf("expected diagonal vertical swipe over code block to scroll timeline up: startY=%v endY=%v", startY, pv.Scroll.Y)
	}
	if cur := a.wsCtrl().EnsureLayout().Blocks[a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID].SessionID; cur != sess2.ID {
		t.Fatalf("expected diagonal swipe not to navigate session away from %s, got %s", sess2.ID, cur)
	}

	// Scroll back down so code block sits under (cx, cy) again, then swipe strongly LEFT/RIGHT to scroll the code block horizontally.
	pv.Scroll.Y = startY
	tt.Frame()
	codeRect, ok = tt.Find(codeSnippet)
	if !ok {
		t.Fatal("expected wide code block visible after returning to bottom")
	}
	cx = codeRect.X + min(codeRect.W*0.4, 180)
	cy = codeRect.Y + codeRect.H*0.5
	tt.Move(cx, cy)
	tt.ScrollPhase(cx, cy, 45, 0, ui.ScrollPhaseBegan, ui.ScrollPhaseNone)
	tt.ScrollPhase(cx, cy, 55, 0, ui.ScrollPhaseChanged, ui.ScrollPhaseNone)
	tt.ScrollPhase(cx, cy, 0, 0, ui.ScrollPhaseEnded, ui.ScrollPhaseNone)
	tt.Frame()
	if cur := a.wsCtrl().EnsureLayout().Blocks[a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID].SessionID; cur != sess2.ID {
		t.Fatalf("horizontal swipe over scrollable code block navigated away from %s to %s instead of scrolling code block", sess2.ID, cur)
	}
	if a.chatCtrl().State.PaletteNav.SwipeDir != 0 {
		t.Fatalf("expected content history swipe inactive while scrolling wide code block, got swipeDir=%d", a.chatCtrl().State.PaletteNav.SwipeDir)
	}
	if a.collapsed {
		t.Fatal("horizontal swipe over scrollable code block collapsed the desktop sidebar")
	}
	// Even after hitting the code block's horizontal scroll edge during the same
	// finger gesture, continuing to swipe must not suddenly collapse the sidebar.
	tt.ScrollPhase(cx, cy, 45, 0, ui.ScrollPhaseBegan, ui.ScrollPhaseNone)
	for range 25 {
		tt.ScrollPhase(cx, cy, 120, 0, ui.ScrollPhaseChanged, ui.ScrollPhaseNone)
	}
	tt.ScrollPhase(cx, cy, 0, 0, ui.ScrollPhaseEnded, ui.ScrollPhaseNone)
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
	a.prefs.Interface.Trackpad = true
	a.prefs.Interface.Gesture = "Auto"
	a.prefs.Interface.Layout = 1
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
	tt.SetSize(1120, 760)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: 1})
	a.chatCtrl().BindActivePaneToSession(sess1.ID)
	tt.Frame()
	a.chatCtrl().BindActivePaneToSession(sess2.ID)
	tt.Frame()

	// Under macOS Traditional Scrolling (Natural Scrolling OFF):
	// - physical swipe LEFT produces ev.DX < 0, ScrollDirectionTraditional
	// - physical swipe RIGHT produces ev.DX > 0, ScrollDirectionTraditional
	now := time.Now()
	if !a.handleSidebarGesture(ui.InputEvent{
		Kind: ui.InputScroll, Precise: true, DX: -95,
		Phase: ui.ScrollPhaseBegan, ScrollDirection: ui.ScrollDirectionTraditional, Time: now,
	}) || !a.collapsed {
		t.Fatalf("traditional physical swipe LEFT should collapse left sidebar (collapsed=%v)", a.collapsed)
	}
	if !a.handleSidebarGesture(ui.InputEvent{
		Kind: ui.InputScroll, Precise: true, DX: 95,
		Phase: ui.ScrollPhaseBegan, ScrollDirection: ui.ScrollDirectionTraditional, Time: now.Add(400 * time.Millisecond),
	}) || a.collapsed {
		t.Fatalf("traditional physical swipe RIGHT should expand left sidebar (collapsed=%v)", a.collapsed)
	}

	// Right-docked sidebar mirrors physical direction: swipe RIGHT collapses, swipe LEFT opens.
	a.prefs.Interface.Layout = 2
	if !a.handleSidebarGesture(ui.InputEvent{
		Kind: ui.InputScroll, Precise: true, DX: 95,
		Phase: ui.ScrollPhaseBegan, ScrollDirection: ui.ScrollDirectionTraditional, Time: now.Add(800 * time.Millisecond),
	}) || !a.collapsed {
		t.Fatalf("traditional physical swipe RIGHT should collapse right sidebar (collapsed=%v)", a.collapsed)
	}
	if !a.handleSidebarGesture(ui.InputEvent{
		Kind: ui.InputScroll, Precise: true, DX: -95,
		Phase: ui.ScrollPhaseBegan, ScrollDirection: ui.ScrollDirectionTraditional, Time: now.Add(1200 * time.Millisecond),
	}) || a.collapsed {
		t.Fatalf("traditional physical swipe LEFT should expand right sidebar (collapsed=%v)", a.collapsed)
	}
	a.prefs.Interface.Layout = 1

	// Content history navigation under Traditional Scrolling: physical swipe RIGHT goes BACK (sess2 -> sess1),
	// physical swipe LEFT goes FORWARD (sess1 -> sess2).
	tt.ScrollPhaseDirection(700, 360, 0, 0, ui.ScrollPhaseBegan, ui.ScrollPhaseNone, ui.ScrollDirectionTraditional)
	tt.ScrollPhaseDirection(700, 360, 50, 0, ui.ScrollPhaseChanged, ui.ScrollPhaseNone, ui.ScrollDirectionTraditional)
	tt.ScrollPhaseDirection(700, 360, 50, 0, ui.ScrollPhaseChanged, ui.ScrollPhaseNone, ui.ScrollDirectionTraditional)
	tt.ScrollPhaseDirection(700, 360, 0, 0, ui.ScrollPhaseEnded, ui.ScrollPhaseNone, ui.ScrollDirectionTraditional)
	tt.Frame()
	if cur := a.wsCtrl().EnsureLayout().Blocks[a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID].SessionID; cur != sess1.ID {
		t.Fatalf("traditional physical swipe RIGHT should navigate back to %s, got %s", sess1.ID, cur)
	}
	tt.ScrollPhaseDirection(700, 360, 0, 0, ui.ScrollPhaseBegan, ui.ScrollPhaseNone, ui.ScrollDirectionTraditional)
	tt.ScrollPhaseDirection(700, 360, -50, 0, ui.ScrollPhaseChanged, ui.ScrollPhaseNone, ui.ScrollDirectionTraditional)
	tt.ScrollPhaseDirection(700, 360, -50, 0, ui.ScrollPhaseChanged, ui.ScrollPhaseNone, ui.ScrollDirectionTraditional)
	tt.ScrollPhaseDirection(700, 360, 0, 0, ui.ScrollPhaseEnded, ui.ScrollPhaseNone, ui.ScrollDirectionTraditional)
	tt.Frame()
	if cur := a.wsCtrl().EnsureLayout().Blocks[a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID].SessionID; cur != sess2.ID {
		t.Fatalf("traditional physical swipe LEFT should navigate forward to %s, got %s", sess2.ID, cur)
	}

	// Compact drawer under Traditional Scrolling: physical swipe RIGHT opens, physical swipe LEFT closes.
	a.wsCtrl().NavA.CompactWorkspace = true
	a.wsCtrl().NavA.CompactSidebarOpen = false
	a.winLifecycle.gestureX = 0
	if !a.wsCtrl().HandleCompactSidebarTrackpadSwipe(ui.InputEvent{
		Kind: ui.InputScroll, Precise: true, X: 20, DX: 80,
		ScrollDirection: ui.ScrollDirectionTraditional, Time: now.Add(2 * time.Second),
	}) || !a.wsCtrl().NavA.CompactSidebarOpen {
		t.Fatalf("traditional physical swipe RIGHT should open compact sidebar (open=%v)", a.wsCtrl().NavA.CompactSidebarOpen)
	}
	if !a.wsCtrl().HandleCompactSidebarTrackpadCloseWithContext(nil, ui.InputEvent{
		Kind: ui.InputScroll, Precise: true, X: 120, DX: -80,
		ScrollDirection: ui.ScrollDirectionTraditional, Time: now.Add(2500 * time.Millisecond),
	}) || a.wsCtrl().NavA.CompactSidebarOpen {
		t.Fatalf("traditional physical swipe LEFT should close compact sidebar (open=%v)", a.wsCtrl().NavA.CompactSidebarOpen)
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
	tt.SetSize(1120, 760)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	_, pv := seedLongScrollSession(t, a, sess.ID, h.repoDir, 18)

	// 1. AlwaysShowScrollbars renders scrollbar pixels in the right gutter without hover or scroll activity.
	tt.SetPreferences(ui.Preferences{TextScale: 1, AlwaysShowScrollbars: false})
	tt.Frame()
	tt.Advance(2 * time.Second)
	vp := pv.MdLayout.ChatViewportBounds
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
	startY := pv.Scroll.Y
	cx, cy := vp.X+vp.W*0.5, vp.Y+vp.H*0.45
	tt.Wheel(cx, cy, 0, -120)
	immediateY := pv.Scroll.Y
	if immediateY >= startY-100 {
		t.Fatalf("expected DisableScrollAnimation=true wheel to settle immediately (startY=%v immediateY=%v)", startY, immediateY)
	}
	tt.Advance(200 * time.Millisecond)
	if math.Abs(float64(pv.Scroll.Y-immediateY)) > 0.5 {
		t.Fatalf("expected no residual wheel glide when DisableScrollAnimation=true (immediate=%v after=%v)", immediateY, pv.Scroll.Y)
	}

	// 3. ScrollbarClickJumps jumps directly toward top of track when clicking near top.
	barX := vp.X + vp.W - 6
	topTrackY := vp.Y + 24
	tt.Move(barX, topTrackY)
	tt.Press(barX, topTrackY)
	tt.Release(barX, topTrackY)
	tt.Frame()
	if pv.Scroll.Y > pv.Scroll.MaxY*0.2 {
		t.Fatalf("expected ScrollbarClickJumps top track click to jump near top, got Y=%v MaxY=%v", pv.Scroll.Y, pv.Scroll.MaxY)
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
	tt.SetSize(402, 874)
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
	pv.Creating.PinnedBottom = true
	pv.Scroll.Y = 1e9
	tt.Frame()
	tt.Frame()
	if !a.viewport.DockedComposer || pv.Scroll.MaxY <= 60 {
		t.Fatalf("expected mobile docked composer with overflowing content, docked=%v maxY=%.1f", a.viewport.DockedComposer, pv.Scroll.MaxY)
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
	prevMaxY := pv.Scroll.MaxY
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
			if dist := pv.Scroll.MaxY - pv.Scroll.Y; dist > 0.5 {
				t.Fatalf("chunk %d frame %d: scroll lagged behind MaxY by %.2fpt (Y=%.2f MaxY=%.2f)", cIdx, f, dist, pv.Scroll.Y, pv.Scroll.MaxY)
			}
			if !seqUpdated && pv.Scroll.MaxY > prevMaxY+1 {
				nonSeqWrapGrows++
			}
			prevMaxY = pv.Scroll.MaxY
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
	if pv.ScrollAnchor.StreamRevealFrames != 0 {
		t.Fatalf("expected streamRevealFrames=0 after reveal finishes, got %d", pv.ScrollAnchor.StreamRevealFrames)
	}
	if !pv.Creating.PinnedBottom || pv.ScrollAnchor.ScrollMoving {
		t.Fatalf("expected calm pinned idle state after stream settles (pinned=%v moving=%v)", pv.Creating.PinnedBottom, pv.ScrollAnchor.ScrollMoving)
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
	tt.SetSize(1120, 760)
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
	pv.Creating.PinnedBottom = true
	pv.Scroll.Y = 1e9
	for range 30 {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}

	chunks := []string{
		"\n\nParagraph one adds substantial prose across the width of the chat pane so word-by-word reveal crosses multiple wrapped lines on intermediate animation ticks without new server events arriving. " + strings.Repeat("Additional detail words keep progressive reveal wrapping line after line during playback. ", 6),
		"\n\nParagraph two continues adding explanatory text so we observe repeated layout height expansions during pure client reveal ticks while staying glued to the bottom edge. " + strings.Repeat("Extra explanatory prose wraps across several lines while staying pinned cleanly at the bottom. ", 6),
	}
	nonSeqWrapGrows := 0
	prevMaxY := pv.Scroll.MaxY
	for cIdx, ch := range chunks {
		live.Text += ch
		sv.ContentSeq++
		for f := 0; f < 16; f++ {
			if f > 0 {
				tt.Advance(16 * time.Millisecond)
			}
			tt.Frame()
			if dist := pv.Scroll.MaxY - pv.Scroll.Y; dist > 0.5 {
				t.Fatalf("assistant chunk %d frame %d: scroll lagged behind MaxY by %.2fpt (Y=%.2f MaxY=%.2f)", cIdx, f, dist, pv.Scroll.Y, pv.Scroll.MaxY)
			}
			if f > 0 && pv.Scroll.MaxY > prevMaxY+1 {
				nonSeqWrapGrows++
			}
			prevMaxY = pv.Scroll.MaxY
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
	if pv.ScrollAnchor.StreamRevealFrames != 0 || pv.ScrollAnchor.ScrollMoving {
		t.Fatalf("expected settled idle state after assistant stream (revealFrames=%d moving=%v)", pv.ScrollAnchor.StreamRevealFrames, pv.ScrollAnchor.ScrollMoving)
	}
}

func pumpRevealBurstForUnpinTest(tt *testpreview.Tester, pv *chat.PaneView, sv *chat.SessionView, live *chat.AgentRenderItem, line string) {
	live.Text += line
	sv.ContentSeq++
	tt.Frame()
	if pv.ScrollAnchor.StreamRevealFrames == 0 {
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
	tt.SetSize(1120, 760)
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
	pv.Creating.PinnedBottom = true
	pv.Scroll.Y = 1e9
	tt.Frame()
	tt.Frame()

	vp := pv.MdLayout.ChatViewportBounds
	cx, cy := vp.X+vp.W*0.5, vp.Y+vp.H*0.45

	// 1. Mouse wheel up during active reveal unpins and resists snap-back on reveal frames.
	pumpRevealBurstForUnpinTest(tt, pv, sv, live, "\n\nStreaming wheel burst with enough extra tokens to wrap multiple lines during glide and keep streamRevealFrames non-zero.")
	if pv.ScrollAnchor.StreamRevealFrames == 0 {
		t.Fatal("expected active streamRevealFrames before wheel unpin")
	}
	tt.Move(cx, cy)
	tt.Wheel(cx, cy, 0, -140)
	tt.Advance(220 * time.Millisecond)
	for range 5 {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	if pv.Creating.PinnedBottom || pv.Scroll.Y >= pv.Scroll.MaxY-40 {
		t.Fatalf("wheel up during reveal failed to stay unpinned: pinned=%v Y=%.1f MaxY=%.1f", pv.Creating.PinnedBottom, pv.Scroll.Y, pv.Scroll.MaxY)
	}
	tt.Wheel(cx, cy, 0, 500)
	tt.Advance(260 * time.Millisecond)
	if !pv.Creating.PinnedBottom {
		t.Fatalf("wheel down did not re-pin (Y=%.1f MaxY=%.1f)", pv.Scroll.Y, pv.Scroll.MaxY)
	}

	// 2. Phased trackpad swipe up during active reveal unpins cleanly.
	pumpRevealBurstForUnpinTest(tt, pv, sv, live, "\n\nStreaming trackpad burst with many words so progressive reveal stays active while swiping away from bottom.")
	tt.ScrollPhase(cx, cy, 0, 0, ui.ScrollPhaseBegan, ui.ScrollPhaseNone)
	for range 5 {
		tt.ScrollPhase(cx, cy, 0, -14, ui.ScrollPhaseChanged, ui.ScrollPhaseNone)
	}
	tt.ScrollPhase(cx, cy, 0, 0, ui.ScrollPhaseEnded, ui.ScrollPhaseNone)
	tt.ScrollPhase(cx, cy, 0, 0, ui.ScrollPhaseNone, ui.ScrollPhaseEnded)
	for range 5 {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	if pv.Creating.PinnedBottom || pv.Scroll.Y >= pv.Scroll.MaxY-20 {
		t.Fatalf("trackpad swipe up during reveal failed to stay unpinned: pinned=%v Y=%.1f MaxY=%.1f", pv.Creating.PinnedBottom, pv.Scroll.Y, pv.Scroll.MaxY)
	}
	tt.ScrollPhase(cx, cy, 0, 260, ui.ScrollPhaseBegan, ui.ScrollPhaseNone)
	tt.ScrollPhase(cx, cy, 0, 0, ui.ScrollPhaseEnded, ui.ScrollPhaseNone)
	tt.ScrollPhase(cx, cy, 0, 0, ui.ScrollPhaseNone, ui.ScrollPhaseEnded)
	tt.Frame()
	if !pv.Creating.PinnedBottom {
		t.Fatalf("trackpad swipe down did not re-pin (Y=%.1f MaxY=%.1f)", pv.Scroll.Y, pv.Scroll.MaxY)
	}

	// 3. Scrollbar thumb drag up during active reveal unpins cleanly.
	pumpRevealBurstForUnpinTest(tt, pv, sv, live, "\n\nStreaming thumb drag burst with enough words to keep markdown reveal ticks active during drag.")
	inR, ok := tt.Find(a.msg().AgentComposerPlaceholder())
	if !ok {
		t.Fatal("expected composer placeholder")
	}
	barX := vp.X + vp.W - 7
	thumbY := inR.Y - 36
	tt.Move(barX, thumbY)
	tt.Frame()
	tt.Press(barX, thumbY)
	tt.Frame()
	tt.Move(barX, thumbY-110)
	tt.Frame()
	tt.Release(barX, thumbY-110)
	for range 5 {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	if pv.Creating.PinnedBottom || pv.Scroll.Y >= pv.Scroll.MaxY-50 {
		t.Fatalf("scrollbar drag up during reveal failed to stay unpinned: pinned=%v Y=%.1f MaxY=%.1f", pv.Creating.PinnedBottom, pv.Scroll.Y, pv.Scroll.MaxY)
	}
}

func TestScrollFeelStreamingRevealDoesNotBounceOrBlockUnpin(t *testing.T) {
	t.Run("bilingual_translation_stream", runScrollFeelBilingualStreamCheck)
	t.Run("assistant_markdown_stream", runScrollFeelAssistantStreamCheck)
	t.Run("three_inputs_unpin_during_active_reveal", runScrollFeelUnpinDuringActiveRevealCheck)
}

func setupVirtualizationBoundaryApp(t *testing.T, winW, winH int) (*app, string, *chat.SessionView, *chat.PaneView, *testpreview.Tester) {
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
	tt.SetSize(winW, winH)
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
	pv.Creating.PinnedBottom = true
	pv.Scroll.Y = 1e9
	for range 4 {
		tt.Frame()
	}
	return a, sess.ID, sv, pv, tt
}

func runStaleHeightBoundaryPinnedCheck(t *testing.T, delta float32) {
	t.Helper()
	const smallWinH = 520
	_, _, sv, pv, tt := setupVirtualizationBoundaryApp(t, 1120, smallWinH)
	const key11 = "u-u-11"
	actualH11 := pv.MdLayout.TurnHeights[key11]
	if actualH11 < 350 {
		t.Fatalf("expected tall measured turn 11 height, got %.1f", actualH11)
	}

	var a12 *chat.AgentRenderItem
	for _, it := range sv.Items {
		if it.ID == "a-12" {
			a12 = it
			break
		}
	}
	if a12 == nil {
		t.Fatal("missing a-12 item")
	}
	// Grow turn 12 just past smallWinH's (viewH + overscan + hysteresis) so turn 11 collapses cleanly.
	for step := 0; tt.HasText("Turn 11 answer") && step < 12; step++ {
		a12.Text += "\n\nBoundary filler paragraph adding deterministic height below turn 11 so turn 11 moves past collapse hysteresis."
		sv.ContentSeq++
		for range 3 {
			tt.Frame()
		}
	}
	if tt.HasText("Turn 11 answer") {
		t.Fatalf("expected turn 11 collapsed offscreen at winH=%d (MaxY=%.1f)", smallWinH, pv.Scroll.MaxY)
	}

	staleH := max(float32(48), actualH11+delta)
	pv.MdLayout.TurnHeights[key11] = staleH
	// Expand viewport height while keeping width constant so colMaxW stays identical
	// and turn 11 enters [bandTop, bandBot] while pinned at bottom.
	const expandH = 1000
	tt.SetSize(1120, expandH)

	type sample struct {
		y, maxY, cached float32
		pinned          bool
		mounted         bool
	}
	samples := make([]sample, 12)
	for i := range samples {
		tt.Frame()
		samples[i] = sample{
			y:       pv.Scroll.Y,
			maxY:    pv.Scroll.MaxY,
			cached:  pv.MdLayout.TurnHeights[key11],
			pinned:  pv.Creating.PinnedBottom,
			mounted: tt.HasText("Turn 11 answer"),
		}
	}
	if !samples[len(samples)-1].mounted {
		t.Fatalf("expected turn 11 to remain mounted after viewport growth (winH %d -> %d); samples=%+v", smallWinH, expandH, samples)
	}
	if math.Abs(float64(samples[2].cached-actualH11)) > 2.0 {
		t.Fatalf("expected TurnHeights[%q] to converge to %.1f within 3 frames, got %.1f (samples=%+v)", key11, actualH11, samples[2].cached, samples)
	}
	for i := 3; i < len(samples); i++ {
		if !samples[i].pinned {
			t.Fatalf("frame %d lost PinnedBottom: %+v", i, samples[i])
		}
		if dMax := math.Abs(float64(samples[i].maxY - samples[3].maxY)); dMax > 0.5 {
			t.Fatalf("frame %d MaxY oscillated by %.2fpx (samples=%+v)", i, dMax, samples)
		}
		if dY := math.Abs(float64(samples[i].y - samples[3].y)); dY > 0.5 {
			t.Fatalf("frame %d Scroll.Y oscillated by %.2fpx (samples=%+v)", i, dY, samples)
		}
	}
}

func TestScrollFeelVirtualizationStaleHeightConvergesWithoutFlicker(t *testing.T) {
	t.Run("stale_smaller_height_pinned_bottom", func(t *testing.T) {
		runStaleHeightBoundaryPinnedCheck(t, -360)
	})

	t.Run("stale_larger_height_pinned_bottom", func(t *testing.T) {
		runStaleHeightBoundaryPinnedCheck(t, +360)
	})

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
		oldH12 := pv.MdLayout.TurnHeights["u-u-12"]
		if oldH12 <= 0 {
			t.Fatalf("expected positive measured height for turn 12, got %.1f", oldH12)
		}

		setTestTranslationEnabled(a, true)
		setTestTranslationReadingMode(a, prefs.TranslationModeBilingual)
		for range 4 {
			tt.Frame()
		}
		newH12 := pv.MdLayout.TurnHeights["u-u-12"]
		if newH12 <= oldH12+20 {
			t.Fatalf("expected bilingual translation toggle to refresh TurnHeights[u-u-12] upward: old=%.1f new=%.1f", oldH12, newH12)
		}
		baseMaxY := pv.Scroll.MaxY
		baseY := pv.Scroll.Y
		for i := range 8 {
			tt.Frame()
			if !pv.Creating.PinnedBottom {
				t.Fatalf("frame %d lost PinnedBottom after translation toggle", i)
			}
			if dMax := math.Abs(float64(pv.Scroll.MaxY - baseMaxY)); dMax > 0.5 {
				t.Fatalf("frame %d MaxY drifted by %.2fpx after translation toggle", i, dMax)
			}
			if dY := math.Abs(float64(pv.Scroll.Y - baseY)); dY > 0.5 {
				t.Fatalf("frame %d Scroll.Y drifted by %.2fpx after translation toggle", i, dY)
			}
		}
	})

	t.Run("boundary_hysteresis_no_thrashing", func(t *testing.T) {
		_, _, _, pv, tt := setupVirtualizationBoundaryApp(t, 1120, 760)
		pv.Creating.PinnedBottom = false
		expandY := float32(-1)
		for y := pv.Scroll.MaxY; y >= 0; y -= 40 {
			pv.Scroll.Y = y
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
		baseMaxY := pv.Scroll.MaxY
		for i := range 10 {
			if i%2 == 0 {
				pv.Scroll.Y = min(pv.Scroll.MaxY, expandY+30)
			} else {
				pv.Scroll.Y = max(0, expandY-30)
			}
			tt.Frame()
			if dMax := math.Abs(float64(pv.Scroll.MaxY - baseMaxY)); dMax > 0.5 {
				t.Fatalf("boundary oscillation iteration %d changed MaxY by %.2fpx (%.1f vs %.1f)", i, dMax, pv.Scroll.MaxY, baseMaxY)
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
	tt.SetSize(1120, 760)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: 1})
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	sv, pv := seedLongScrollSession(t, a, sess.ID, h.repoDir, 24)
	sv.Truncated = true
	sv.OlderPull.OldestLoadedTurnID = "turn-00"
	sv.ContentSeq++
	pv.Creating.PinnedBottom = true
	pv.Scroll.Y = 1e9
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
	vp := pv.MdLayout.ChatViewportBounds
	cx, cy := vp.X+vp.W*0.5, vp.Y+vp.H*0.45
	prefetchMargin := max(float32(480), vp.H*0.75)

	// Scroll upward smoothly into the top prefetch band using ScrollPhaseChanged so Scroll.Active() stays true.
	tt.ScrollPhase(cx, cy, 0, 0, ui.ScrollPhaseBegan, ui.ScrollPhaseNone)
	for step := 0; step < 30 && (pv.Scroll.Y > prefetchMargin || olderCalls.Load() == 0); step++ {
		tt.ScrollPhase(cx, cy, 0, -220, ui.ScrollPhaseChanged, ui.ScrollPhaseNone)
		tt.Frame()
		if pv.Scroll.Y <= 1 {
			break
		}
	}
	if olderCalls.Load() != 1 {
		t.Fatalf("expected upward scroll into prefetch margin (<=%.1f) to trigger 1 older_turns call (Y=%.1f), got %d", prefetchMargin, pv.Scroll.Y, olderCalls.Load())
	}
	if !pv.Scroll.Active() {
		t.Fatal("expected Scroll.Active() true while ScrollPhaseChanged gesture is in flight")
	}
	if sv.OlderPull.PendingOlder == nil || len(sv.Items) != initialItems {
		t.Fatalf("expected older_turns result deferred in PendingOlder while scroll is active: pending=%v items=%d/%d", sv.OlderPull.PendingOlder != nil, len(sv.Items), initialItems)
	}

	// Finish scroll gesture and advance frames until PendingOlder commits and prependAnchor settles.
	yDuringActive := pv.Scroll.Y
	tt.ScrollPhase(cx, cy, 0, 0, ui.ScrollPhaseEnded, ui.ScrollPhaseNone)
	tt.ScrollPhase(cx, cy, 0, 0, ui.ScrollPhaseNone, ui.ScrollPhaseEnded)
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
	if pv.Scroll.Y <= yDuringActive {
		t.Fatalf("expected prependAnchor to shift Scroll.Y down cleanly (was %.1f, now %.1f)", yDuringActive, pv.Scroll.Y)
	}

	// Scroll back down to bottom -> PinnedBottom recovers cleanly.
	for range 4 {
		tt.Wheel(cx, cy, 0, 3000)
		tt.Advance(150 * time.Millisecond)
	}
	tt.Frame()
	if !pv.Creating.PinnedBottom {
		t.Fatalf("expected scrolling back to bottom to re-pin (Y=%.1f MaxY=%.1f)", pv.Scroll.Y, pv.Scroll.MaxY)
	}
}
