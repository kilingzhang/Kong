package remotedesktop

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
)

func TestTouchGestureAntiDragScrollOnEarlySlide(t *testing.T) {
	var g rdTouchGestureState
	t0 := time.Unix(1_700_000_000, 0)

	g.begin(rdTouchPointArgs{x: 100, y: 100, nx: 0.5, ny: 0.5, displayID: 1, clicks: 1, now: t0})
	if g.phase != rdTouchPhasePending {
		t.Fatalf("phase = %v, want pending", g.phase)
	}

	// Sub-threshold movement (< 12pt) stays pending and emits nothing.
	if evs := g.move(rdTouchPointArgs{x: 100, y: 108, nx: 0.5, ny: 0.54, displayID: 1, now: t0.Add(50 * time.Millisecond)}); len(evs) != 0 {
		t.Fatalf("expected 0 events below 12pt threshold, got %+v", evs)
	}

	// Crossing 12pt before 450ms transitions to touchSlideScroll with precise=true + scroll_phase.
	evs := g.move(rdTouchPointArgs{x: 100, y: 118, nx: 0.5, ny: 0.59, displayID: 1, now: t0.Add(120 * time.Millisecond)})
	if g.phase != rdTouchPhaseScroll || len(evs) != 2 {
		t.Fatalf("phase=%v len=%d evs=%+v, want scroll with began+changed", g.phase, len(evs), evs)
	}
	if evs[0].Kind != "scroll" || !evs[0].Precise || evs[0].ScrollPhase != "began" {
		t.Fatalf("first event = %+v, want precise scroll began", evs[0])
	}
	if evs[1].Kind != "scroll" || !evs[1].Precise || evs[1].ScrollPhase != "changed" || evs[1].DeltaY != 10 {
		t.Fatalf("second event = %+v, want precise scroll changed dy=10", evs[1])
	}

	// Continuing past 450ms remains in scroll mode without morphing into left-drag.
	evsCont := g.move(rdTouchPointArgs{x: 100, y: 138, nx: 0.5, ny: 0.69, displayID: 1, now: t0.Add(600 * time.Millisecond)})
	if g.phase != rdTouchPhaseScroll || len(evsCont) != 1 || evsCont[0].ScrollPhase != "changed" || evsCont[0].DeltaY != 20 {
		t.Fatalf("continued scroll mismatch: phase=%v evs=%+v", g.phase, evsCont)
	}

	endEvs := g.end(rdTouchPointArgs{nx: 0.5, ny: 0.69, displayID: 1, now: t0.Add(650 * time.Millisecond)})
	if g.phase != rdTouchPhaseIdle || len(endEvs) != 1 || endEvs[0].Kind != "scroll" || !endEvs[0].Precise || endEvs[0].ScrollPhase != "ended" {
		t.Fatalf("end scroll mismatch: phase=%v evs=%+v", g.phase, endEvs)
	}
}

func TestTouchGestureHoldThenDragEntersLeftDrag(t *testing.T) {
	var g rdTouchGestureState
	t0 := time.Unix(1_700_000_000, 0)

	g.begin(rdTouchPointArgs{x: 200, y: 200, nx: 0.4, ny: 0.4, displayID: 2, clicks: 1, now: t0})
	// Small jitter below 12pt after 450ms stays pending.
	if evs := g.move(rdTouchPointArgs{x: 203, y: 204, nx: 0.41, ny: 0.41, displayID: 2, now: t0.Add(460 * time.Millisecond)}); len(evs) != 0 {
		t.Fatalf("unexpected events on 5pt jitter: %+v", evs)
	}

	// Dragging >= 12pt after holding >= 450ms enters left-drag selection.
	evs := g.move(rdTouchPointArgs{x: 220, y: 210, nx: 0.5, ny: 0.45, displayID: 2, now: t0.Add(500 * time.Millisecond)})
	if g.phase != rdTouchPhaseDrag || len(evs) != 2 {
		t.Fatalf("phase=%v len=%d evs=%+v, want drag with mouse_down+mouse_move", g.phase, len(evs), evs)
	}
	if evs[0].Kind != "mouse_down" || evs[0].Button != "left" || evs[0].X != 0.4 || evs[0].Y != 0.4 {
		t.Fatalf("mouse_down = %+v, want left down at origin", evs[0])
	}
	if evs[1].Kind != "mouse_move" || evs[1].X != 0.5 || evs[1].Y != 0.45 {
		t.Fatalf("mouse_move = %+v, want move to (0.5, 0.45)", evs[1])
	}

	upEvs := g.end(rdTouchPointArgs{nx: 0.6, ny: 0.5, displayID: 2, now: t0.Add(620 * time.Millisecond)})
	if g.phase != rdTouchPhaseIdle || len(upEvs) != 1 || upEvs[0].Kind != "mouse_up" || upEvs[0].Button != "left" {
		t.Fatalf("mouse_up = %+v", upEvs)
	}
}

func TestTouchGestureTapAndStationaryLongPress(t *testing.T) {
	var g rdTouchGestureState
	t0 := time.Unix(1_700_000_000, 0)

	// Quick tap -> left click.
	g.begin(rdTouchPointArgs{x: 50, y: 50, nx: 0.25, ny: 0.25, displayID: 1, clicks: 2, now: t0})
	tapEvs := g.end(rdTouchPointArgs{nx: 0.25, ny: 0.25, displayID: 1, now: t0.Add(80 * time.Millisecond)})
	if len(tapEvs) != 2 || tapEvs[0].Button != "left" || tapEvs[0].Clicks != 2 || tapEvs[1].Kind != "mouse_up" {
		t.Fatalf("tap events = %+v, want double left click", tapEvs)
	}

	// Stationary hold >= 450ms -> right click.
	g.begin(rdTouchPointArgs{x: 50, y: 50, nx: 0.25, ny: 0.25, displayID: 1, clicks: 1, now: t0})
	holdEvs := g.end(rdTouchPointArgs{nx: 0.25, ny: 0.25, displayID: 1, now: t0.Add(460 * time.Millisecond)})
	if len(holdEvs) != 2 || holdEvs[0].Button != "right" || holdEvs[0].Clicks != 1 || holdEvs[1].Button != "right" {
		t.Fatalf("long-press events = %+v, want right click", holdEvs)
	}
}

func TestTouchGestureClassicModeToggleAndCancel(t *testing.T) {
	var g rdTouchGestureState
	t0 := time.Unix(1_700_000_000, 0)

	if mode := g.toggleMode(); mode != rdTouchDragClassic || !g.isClassicDrag() {
		t.Fatalf("toggleMode = %q classic=%v, want classic", mode, g.isClassicDrag())
	}

	// In classic mode, immediate >= 12pt slide enters left-drag instead of scroll.
	g.begin(rdTouchPointArgs{x: 100, y: 100, nx: 0.3, ny: 0.3, displayID: 1, now: t0})
	evs := g.move(rdTouchPointArgs{x: 118, y: 100, nx: 0.4, ny: 0.3, displayID: 1, now: t0.Add(40 * time.Millisecond)})
	if g.phase != rdTouchPhaseDrag || len(evs) != 2 || evs[0].Kind != "mouse_down" || evs[0].Button != "left" {
		t.Fatalf("classic mode move mismatch: phase=%v evs=%+v", g.phase, evs)
	}
	if cancelEvs := g.cancel(rdTouchPointArgs{nx: 0.4, ny: 0.3, displayID: 1}); len(cancelEvs) != 1 || cancelEvs[0].Kind != "mouse_up" {
		t.Fatalf("cancel drag = %+v, want mouse_up", cancelEvs)
	}

	// Toggle back to anti-drag and verify scroll cancel emits cancelled phase.
	if mode := g.toggleMode(); mode != rdTouchDragAntiDrag || g.isClassicDrag() {
		t.Fatalf("second toggleMode = %q classic=%v, want anti_drag", mode, g.isClassicDrag())
	}
	g.begin(rdTouchPointArgs{x: 100, y: 100, nx: 0.3, ny: 0.3, displayID: 1, now: t0})
	_ = g.move(rdTouchPointArgs{x: 100, y: 120, nx: 0.3, ny: 0.4, displayID: 1, now: t0.Add(60 * time.Millisecond)})
	if cancelEvs := g.cancel(rdTouchPointArgs{nx: 0.3, ny: 0.4, displayID: 1}); len(cancelEvs) != 1 || cancelEvs[0].Kind != "scroll" || cancelEvs[0].ScrollPhase != "cancelled" {
		t.Fatalf("cancel scroll = %+v, want scroll cancelled", cancelEvs)
	}
}

func TestControllerTouchGestureWiringAndUIPill(t *testing.T) {
	r, h := newTestController(t)
	h.lang = "zh-Hans"
	h.desktop = false
	st := r.remoteDesktopState()
	st.open = true
	st.gen = 1
	st.label = "Mac Studio"
	st.phase = remoteDesktopStreaming
	st.sessionID = "rhs-touch"
	st.leaseID = "lease-touch"
	st.stream = &kongrpc.RemoteHostStream{}
	st.target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}
	st.decoder.frameW, st.decoder.frameH = 1920, 1080
	st.decoder.jpeg = makeMockRemoteMacScreen(640, 360)
	st.appLib.viewMode = rdViewModeDesktop
	st.cursorClip.trackpadMode = false

	tt := ui.NewTester(func(c *ui.Context) {
		h.ViewportSize(c)
		r.remoteDesktopDialog(c, kit.Colors(true))
	}, 390, 844)
	tt.Frame()
	if !tt.HasText(h.Msg().RemoteDesktopTouchModeAntiShort()) {
		t.Fatalf("expected direct-touch anti-drag pill %q; texts=%v", h.Msg().RemoteDesktopTouchModeAntiShort(), tt.Texts())
	}
	tt.Click(h.Msg().RemoteDesktopTouchModeAntiShort())
	tt.Frame()
	if !st.cursorClip.touch.isClassicDrag() || !tt.HasText(h.Msg().RemoteDesktopTouchModeClassicShort()) {
		t.Fatalf("expected classic drag pill after click; classic=%v texts=%v", st.cursorClip.touch.isClassicDrag(), tt.Texts())
	}
	tt.Click(h.Msg().RemoteDesktopTouchModeClassicShort())
	tt.Frame()
	if st.cursorClip.touch.isClassicDrag() {
		t.Fatalf("expected second click to restore anti-drag mode")
	}

	view := ui.Rect{W: 390, H: 844}
	t0 := time.Unix(1_700_000_000, 0)
	if !r.remoteDesktopHandleTouchInput(ui.InputEvent{
		Kind: ui.InputPointerDown, Pointer: ui.PointerTouch, X: 195, Y: 422, Time: t0,
	}, view) {
		t.Fatal("expected PointerTouch down to be handled")
	}
	if !r.remoteDesktopHandleTouchInput(ui.InputEvent{
		Kind: ui.InputPointerMove, Pointer: ui.PointerTouch, X: 195, Y: 450, Time: t0.Add(100 * time.Millisecond),
	}, view) {
		t.Fatal("expected PointerTouch move to be handled")
	}
	if st.cursorClip.touch.phase != rdTouchPhaseScroll {
		t.Fatalf("touch phase = %v, want rdTouchPhaseScroll", st.cursorClip.touch.phase)
	}
	if !r.remoteDesktopHandleTouchInput(ui.InputEvent{
		Kind: ui.InputPointerUp, Pointer: ui.PointerTouch, X: 195, Y: 450, Time: t0.Add(150 * time.Millisecond),
	}, view) {
		t.Fatal("expected PointerTouch up to be handled")
	}
	if st.cursorClip.touch.phase != rdTouchPhaseIdle {
		t.Fatalf("touch phase after lift = %v, want idle", st.cursorClip.touch.phase)
	}
}
