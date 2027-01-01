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

func TestTouchGestureCancelEndsTheScroll(t *testing.T) {
	var g rdTouchGestureState
	t0 := time.Unix(1_700_000_000, 0)
	g.begin(rdTouchPointArgs{x: 100, y: 100, nx: 0.3, ny: 0.3, displayID: 1, now: t0})
	_ = g.move(rdTouchPointArgs{x: 100, y: 120, nx: 0.3, ny: 0.4, displayID: 1, now: t0.Add(60 * time.Millisecond)})
	if cancelEvs := g.cancel(rdTouchPointArgs{nx: 0.3, ny: 0.4, displayID: 1}); len(cancelEvs) != 1 || cancelEvs[0].Kind != "scroll" || cancelEvs[0].ScrollPhase != "cancelled" {
		t.Fatalf("cancel scroll = %+v, want scroll cancelled", cancelEvs)
	}
}

// In an app a sliding finger scrolls. In the whole computer it looks around,
// and only a finger that rested first drags what lies under it.
func TestPhoneFingerScrollsAnAppAndLooksAroundTheComputer(t *testing.T) {
	r, h := newTestController(t)
	h.desktop, h.phone = false, true
	st := r.remoteDesktopState()
	st.open = true
	st.gen = 1
	st.label = "Mac Studio"
	st.phase = remoteDesktopStreaming
	st.sessionID = "rhs-touch"
	st.leaseID = "lease-touch"
	st.stream = &kongrpc.RemoteHostStream{}
	st.target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}
	st.displays = []kongproto.RemoteHostDisplay{{ID: 1, Width: 1920, Height: 1080, IsMain: true}}
	st.decoder.frameW, st.decoder.frameH = 1920, 1080
	st.decoder.jpeg = makeMockRemoteMacScreen(640, 360)
	st.appLib.viewMode = rdViewModeDesktop

	tt := ui.NewTester(func(c *ui.Context) {
		h.ViewportSize(c)
		r.remoteDesktopDialog(c, kit.Colors(true))
	}, 390, 844)
	tt.Frame()
	tt.Frame()

	t0 := time.Unix(1_700_000_000, 0)
	slide := func(view ui.Rect, rest time.Duration) rdTouchGesturePhase {
		t.Helper()
		touch := func(kind ui.InputKind, y float32, at time.Duration) {
			t.Helper()
			if !r.remoteDesktopHandleTouchInput(ui.InputEvent{Kind: kind, Pointer: ui.PointerTouch, X: 195, Y: y, Time: t0.Add(at)}, view) {
				t.Fatalf("touch %v was not taken", kind)
			}
		}
		touch(ui.InputPointerDown, 300, 0)
		touch(ui.InputPointerMove, 330, rest+50*time.Millisecond)
		during := st.cursorClip.touch.phase
		touch(ui.InputPointerUp, 330, rest+100*time.Millisecond)
		if st.cursorClip.touch.phase != rdTouchPhaseIdle {
			t.Fatalf("touch phase after lift = %v, want idle", st.cursorClip.touch.phase)
		}
		return during
	}
	part := st.phone.lookView
	if part.W != 390 || part.H < 300 {
		t.Fatalf("the part at reading size is %+v", part)
	}
	panBefore := st.softKB.panY
	if got := slide(part, 0); got != rdTouchPhasePan {
		t.Fatalf("a slide over the whole computer is phase %v, want looking around", got)
	}
	if st.softKB.panY <= panBefore {
		t.Fatalf("the picture did not follow the finger: pan %v, was %v", st.softKB.panY, panBefore)
	}
	if got := slide(part, 500*time.Millisecond); got != rdTouchPhaseDrag {
		t.Fatalf("a slide after resting is phase %v, want a drag", got)
	}

	st.appLib.viewMode = rdViewModeApp
	st.appLib.appModeHome = false
	st.appLib.activeAppWindow = &kongproto.RemoteHostWindow{ID: 4, PID: 40, AppName: "Notes"}
	tt.Frame()
	if got := slide(ui.Rect{W: 390, H: 687}, 0); got != rdTouchPhaseScroll {
		t.Fatalf("a slide over an app is phase %v, want a scroll", got)
	}
}
