package main

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func seedLongScrollSession(t *testing.T, a *app, sessID, repoDir string, turns int) (*agentSessionView, *agentPaneView) {
	t.Helper()
	// Create a real file so Markdown inline code-link resolution succeeds.
	if err := os.WriteFile(filepath.Join(repoDir, "sample.go"), []byte("package demo\nfunc Run() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	wideLine := strings.Repeat("segment_alpha_beta_gamma_1234567890_", 8)
	sv := a.agent.ensureSessionView(sessID)
	sv.hydration.hydrated = true
	sv.status = "idle"
	baseMs := time.Now().Add(-time.Hour).UnixMilli()
	var items []*agentRenderItem
	for i := range turns {
		tid := fmt.Sprintf("turn-%02d", i)
		sentAt := baseMs + int64(i)*15000
		items = append(items, &agentRenderItem{
			ID:        fmt.Sprintf("u-%02d", i),
			TurnID:    tid,
			Kind:      "user",
			Completed: true,
			Status:    "completed",
			SentAtMs:  sentAt,
			Text:      fmt.Sprintf("User prompt %02d asking about `sample.go` and timeline speed.", i),
		})
		items = append(items, &agentRenderItem{
			ID:          fmt.Sprintf("th-%02d", i),
			TurnID:      tid,
			Kind:        "thought",
			Completed:   true,
			Status:      "completed",
			DurationMs:  900,
			ThoughtText: fmt.Sprintf("Checked indexing step %02d for performance.", i),
		})
		items = append(items, &agentRenderItem{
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
		items = append(items, &agentRenderItem{
			ID:        fmt.Sprintf("a-%02d", i),
			TurnID:    tid,
			Kind:      "assistant",
			Completed: true,
			Status:    "completed",
			SentAtMs:  sentAt + 2500,
			Text:      body,
		})
	}
	sv.items = items
	for _, it := range sv.items {
		sv.indexRenderItem(it)
	}
	sv.contentSeq++
	blkID := a.ensureLayout().activeWindow().FocusedBlockID
	pv := a.agent.ensurePaneView(blkID)
	return sv, pv
}

func TestScrollFeelShortcutRegisterZeroAlloc(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	a := newApp()

	var svcs ui.Services
	view := func(c *ui.Context) {
		svcs = c.Services()
		a.registerShortcuts(c)
	}
	stTester := ui.NewTester(view, 400, 300)
	stTester.Frame()
	stTester.Frame()

	s := &a.subsystems.shortcuts
	if got := testing.AllocsPerRun(50, func() { a.ensureCompiledShortcuts(s) }); got > 0 {
		t.Fatalf("expected 0 allocs in ensureCompiledShortcuts, got %.1f", got)
	}
	if got := testing.AllocsPerRun(50, func() { _ = a.shortcutCacheForContext(s, svcs) }); got > 0 {
		t.Fatalf("expected 0 allocs in shortcutCacheForContext, got %.1f", got)
	}
	runtime.KeepAlive(stTester)
}

func TestScrollFeelSessionTimelineBudgetAndWindowing(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(motionOff)
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("Scroll-Budget", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Long Scroll Thread", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.applyAgentIndex(snap)

	tt := newTester(t, a)
	tt.SetSize(1180, 780)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: 1})
	a.bindActivePaneToSession(sess.ID)

	sv, pv := seedLongScrollSession(t, a, sess.ID, h.repoDir, 40)
	tt.Frame()
	tt.Frame()

	if !pv.creating.pinnedBottom {
		t.Fatal("expected long session initially pinned at bottom")
	}
	if pv.scroll.MaxY <= 1500 {
		t.Fatalf("expected tall scrollable timeline, got MaxY=%v", pv.scroll.MaxY)
	}
	// Verify bottom visible turns remained mounted on followBottom frames (not accidentally collapsed by math.MaxFloat32).
	if !tt.HasText("Turn 39 answer referencing sample.go and docs.") && !tt.HasText("Turn 39") {
		t.Fatalf("expected latest turn text mounted while pinned at bottom; sample texts=%v", tt.Texts()[:min(10, len(tt.Texts()))])
	}

	// Unpin into middle of timeline, warm up, and measure steady-state frame allocations.
	pv.creating.pinnedBottom = false
	pv.scroll.Y = max(200, pv.scroll.MaxY-500)
	tt.Frame()
	tt.Frame()

	allocs := testing.AllocsPerRun(15, func() {
		pv.scroll.Y -= 8
		if pv.scroll.Y < 100 {
			pv.scroll.Y = max(200, pv.scroll.MaxY-400)
		}
		tt.Frame()
	})
	t.Logf("steady-state 40-turn session scroll frame allocs=%.1f (turns=%d, cachedHeights=%d)", allocs, len(sv.items)/4, len(pv.mdLayout.turnHeights))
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
				a.motion = int(motionOff)
				a.prefs.Interface.Motion = int(motionOff)
			} else {
				a.motion = int(motionNatural)
				a.prefs.Interface.Motion = int(motionNatural)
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
			a.applyAgentIndex(snap)

			tt := newTester(t, a)
			tt.SetSize(1120, 760)
			tt.SetPreferences(ui.Preferences{ReduceMotion: reduce, TextScale: 1})
			a.bindActivePaneToSession(sess.ID)
			sv, pv := seedLongScrollSession(t, a, sess.ID, h.repoDir, 18)
			tt.Frame()
			tt.Frame()

			vp := pv.mdLayout.chatViewportBounds
			cx, cy := vp.X+vp.W*0.5, vp.Y+vp.H*0.45

			// 1. Mouse wheel upward unpins cleanly and stays unpinned when new tokens arrive.
			tt.Move(cx, cy)
			tt.Wheel(cx, cy, 0, -140)
			tt.Advance(220 * time.Millisecond)
			if pv.creating.pinnedBottom {
				t.Fatalf("%s: mouse wheel upward should unpin from bottom (Y=%v MaxY=%v)", motionName, pv.scroll.Y, pv.scroll.MaxY)
			}
			savedY := pv.scroll.Y
			sv.contentSeq++
			tt.Frame()
			if math.Abs(float64(pv.scroll.Y-savedY)) > 1 {
				t.Fatalf("%s: contentSeq update snapped scrolled-up wheel position from %v to %v", motionName, savedY, pv.scroll.Y)
			}

			// Re-pin at bottom with wheel down.
			tt.Wheel(cx, cy, 0, 400)
			tt.Advance(250 * time.Millisecond)
			if !pv.creating.pinnedBottom {
				t.Fatalf("%s: wheel back to bottom should re-pin (Y=%v MaxY=%v)", motionName, pv.scroll.Y, pv.scroll.MaxY)
			}

			// 2. Small-step phased trackpad swipes upward unpin without snapping back.
			tt.ScrollPhase(cx, cy, 0, 0, ui.ScrollPhaseBegan, ui.ScrollPhaseNone)
			for range 5 {
				tt.ScrollPhase(cx, cy, 0, -12, ui.ScrollPhaseChanged, ui.ScrollPhaseNone)
			}
			tt.ScrollPhase(cx, cy, 0, 0, ui.ScrollPhaseEnded, ui.ScrollPhaseNone)
			tt.ScrollPhase(cx, cy, 0, 0, ui.ScrollPhaseNone, ui.ScrollPhaseEnded)
			tt.Frame()
			if pv.creating.pinnedBottom || pv.scroll.Y >= pv.scroll.MaxY-20 {
				t.Fatalf("%s: phased trackpad swipe should unpin upward: Y=%v MaxY=%v pinned=%v", motionName, pv.scroll.Y, pv.scroll.MaxY, pv.creating.pinnedBottom)
			}
			// Re-pin back to bottom with phased trackpad downward.
			tt.ScrollPhase(cx, cy, 0, 200, ui.ScrollPhaseBegan, ui.ScrollPhaseNone)
			tt.ScrollPhase(cx, cy, 0, 0, ui.ScrollPhaseEnded, ui.ScrollPhaseNone)
			tt.ScrollPhase(cx, cy, 0, 0, ui.ScrollPhaseNone, ui.ScrollPhaseEnded)
			tt.Frame()
			if !pv.creating.pinnedBottom {
				t.Fatalf("%s: phased trackpad down should re-pin (Y=%v MaxY=%v)", motionName, pv.scroll.Y, pv.scroll.MaxY)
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
			if pv.creating.pinnedBottom || pv.scroll.Y >= pv.scroll.MaxY-50 {
				t.Fatalf("%s: scrollbar thumb drag upward should unpin: Y=%v MaxY=%v pinned=%v", motionName, pv.scroll.Y, pv.scroll.MaxY, pv.creating.pinnedBottom)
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
	a.motion = int(motionOff)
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
	a.applyAgentIndex(snap)

	tt := newTester(t, a)
	tt.SetSize(1120, 760)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: 1})
	a.bindActivePaneToSession(sess1.ID)
	tt.Frame()
	a.bindActivePaneToSession(sess2.ID)
	sv, pv := seedLongScrollSession(t, a, sess2.ID, h.repoDir, 10)
	// Place a wide horizontal code block inside the last turn so it's visible near bottom.
	codeSnippet := `const wide = "` + strings.Repeat("wide_horizontal_scroll_segment_", 12) + `"`
	lastAns := sv.items[len(sv.items)-1]
	lastAns.Text = "Inspect this wide snippet:\n\n```go\n" + codeSnippet + "\n```"
	sv.contentSeq++
	tt.Frame()
	tt.Frame()

	codeRect, ok := tt.Find(codeSnippet)
	if !ok {
		t.Fatalf("expected wide code block visible, texts=%v", tt.Texts())
	}
	cx := codeRect.X + min(codeRect.W*0.4, 180)
	cy := codeRect.Y + codeRect.H*0.5

	// 1. Diagonal-vertical swipe over the wide code block must scroll the vertical timeline (not trigger horizontal code jitter or session back).
	startY := pv.scroll.Y
	tt.Move(cx, cy)
	tt.ScrollPhase(cx, cy, -2, -32, ui.ScrollPhaseBegan, ui.ScrollPhaseNone)
	tt.ScrollPhase(cx, cy, -1.5, -36, ui.ScrollPhaseChanged, ui.ScrollPhaseNone)
	tt.ScrollPhase(cx, cy, 0, 0, ui.ScrollPhaseEnded, ui.ScrollPhaseNone)
	tt.ScrollPhase(cx, cy, 0, 0, ui.ScrollPhaseNone, ui.ScrollPhaseEnded)
	tt.Frame()
	if pv.scroll.Y >= startY-30 {
		t.Fatalf("expected diagonal vertical swipe over code block to scroll timeline up: startY=%v endY=%v", startY, pv.scroll.Y)
	}
	if cur := a.ensureLayout().Blocks[a.ensureLayout().activeWindow().FocusedBlockID].SessionID; cur != sess2.ID {
		t.Fatalf("expected diagonal swipe not to navigate session away from %s, got %s", sess2.ID, cur)
	}

	// Scroll back down so code block sits under (cx, cy) again, then swipe strongly LEFT/RIGHT to scroll the code block horizontally.
	pv.scroll.Y = startY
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
	if cur := a.ensureLayout().Blocks[a.ensureLayout().activeWindow().FocusedBlockID].SessionID; cur != sess2.ID {
		t.Fatalf("horizontal swipe over scrollable code block navigated away from %s to %s instead of scrolling code block", sess2.ID, cur)
	}
	if a.agent.paletteNav.swipeDir != 0 {
		t.Fatalf("expected content history swipe inactive while scrolling wide code block, got swipeDir=%d", a.agent.paletteNav.swipeDir)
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
	a.motion = int(motionOff)
	a.setTestAgentService(h.svc)

	mult := a.terminalScrollMultiplierFromPrefs()
	if mult.Precision != 1 || mult.Discrete != 3 {
		t.Fatalf("default terminal scroll multiplier = %+v, want {Precision:1 Discrete:3}", mult)
	}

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
	a.applyAgentIndex(snap)

	tt := newTester(t, a)
	tt.SetSize(1120, 760)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: 1})
	a.bindActivePaneToSession(sess1.ID)
	tt.Frame()
	a.bindActivePaneToSession(sess2.ID)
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
	if cur := a.ensureLayout().Blocks[a.ensureLayout().activeWindow().FocusedBlockID].SessionID; cur != sess1.ID {
		t.Fatalf("traditional physical swipe RIGHT should navigate back to %s, got %s", sess1.ID, cur)
	}
	tt.ScrollPhaseDirection(700, 360, 0, 0, ui.ScrollPhaseBegan, ui.ScrollPhaseNone, ui.ScrollDirectionTraditional)
	tt.ScrollPhaseDirection(700, 360, -50, 0, ui.ScrollPhaseChanged, ui.ScrollPhaseNone, ui.ScrollDirectionTraditional)
	tt.ScrollPhaseDirection(700, 360, -50, 0, ui.ScrollPhaseChanged, ui.ScrollPhaseNone, ui.ScrollDirectionTraditional)
	tt.ScrollPhaseDirection(700, 360, 0, 0, ui.ScrollPhaseEnded, ui.ScrollPhaseNone, ui.ScrollDirectionTraditional)
	tt.Frame()
	if cur := a.ensureLayout().Blocks[a.ensureLayout().activeWindow().FocusedBlockID].SessionID; cur != sess2.ID {
		t.Fatalf("traditional physical swipe LEFT should navigate forward to %s, got %s", sess2.ID, cur)
	}

	// Compact drawer under Traditional Scrolling: physical swipe RIGHT opens, physical swipe LEFT closes.
	a.compactNavA.compactWorkspace = true
	a.compactNavA.compactSidebarOpen = false
	a.winLifecycle.gestureX = 0
	if !a.handleCompactSidebarTrackpadSwipe(ui.InputEvent{
		Kind: ui.InputScroll, Precise: true, X: 20, DX: 80,
		ScrollDirection: ui.ScrollDirectionTraditional, Time: now.Add(2 * time.Second),
	}) || !a.compactNavA.compactSidebarOpen {
		t.Fatalf("traditional physical swipe RIGHT should open compact sidebar (open=%v)", a.compactNavA.compactSidebarOpen)
	}
	if !a.handleCompactSidebarTrackpadCloseWithContext(nil, ui.InputEvent{
		Kind: ui.InputScroll, Precise: true, X: 120, DX: -80,
		ScrollDirection: ui.ScrollDirectionTraditional, Time: now.Add(2500 * time.Millisecond),
	}) || a.compactNavA.compactSidebarOpen {
		t.Fatalf("traditional physical swipe LEFT should close compact sidebar (open=%v)", a.compactNavA.compactSidebarOpen)
	}
}

func TestScrollFeelSystemScrollbarPreferences(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(motionNatural)
	a.prefs.Interface.Motion = int(motionNatural)
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("System-Scrollbars", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Scrollbar Prefs Session", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.applyAgentIndex(snap)

	tt := newTester(t, a)
	tt.SetSize(1120, 760)
	a.bindActivePaneToSession(sess.ID)
	_, pv := seedLongScrollSession(t, a, sess.ID, h.repoDir, 18)

	// 1. AlwaysShowScrollbars renders scrollbar pixels in the right gutter without hover or scroll activity.
	tt.SetPreferences(ui.Preferences{TextScale: 1, AlwaysShowScrollbars: false})
	tt.Frame()
	tt.Advance(2 * time.Second)
	vp := pv.mdLayout.chatViewportBounds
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
	startY := pv.scroll.Y
	cx, cy := vp.X+vp.W*0.5, vp.Y+vp.H*0.45
	tt.Wheel(cx, cy, 0, -120)
	immediateY := pv.scroll.Y
	if immediateY >= startY-100 {
		t.Fatalf("expected DisableScrollAnimation=true wheel to settle immediately (startY=%v immediateY=%v)", startY, immediateY)
	}
	tt.Advance(200 * time.Millisecond)
	if math.Abs(float64(pv.scroll.Y-immediateY)) > 0.5 {
		t.Fatalf("expected no residual wheel glide when DisableScrollAnimation=true (immediate=%v after=%v)", immediateY, pv.scroll.Y)
	}

	// 3. ScrollbarClickJumps jumps directly toward top of track when clicking near top.
	barX := vp.X + vp.W - 6
	topTrackY := vp.Y + 24
	tt.Move(barX, topTrackY)
	tt.Press(barX, topTrackY)
	tt.Release(barX, topTrackY)
	tt.Frame()
	if pv.scroll.Y > pv.scroll.MaxY*0.2 {
		t.Fatalf("expected ScrollbarClickJumps top track click to jump near top, got Y=%v MaxY=%v", pv.scroll.Y, pv.scroll.MaxY)
	}
}
