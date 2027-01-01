package remotedesktop

import (
	"runtime"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// What the user does on the computer's picture, where Kong draws it itself.
// The native views of a Mac and an iPhone take the mouse, the fingers and the
// keys on their own and tell it as remoteview.InputAction (stream_input.go).

// rdPointer is a press on the picture as it moves and ends, or, with rdNoButton,
// the pointer moving over it.
type rdPointer struct {
	ui.PointerEvent
	at time.Time
}

const rdNoButton = -1

// transform is how the picture lies in view.
func (st *remoteDesktopState) transform(view ui.Rect) rdViewportTransform {
	return rdViewportTransform{
		view: view, frameW: st.decoder.frameW, frameH: st.decoder.frameH,
		zoom: max(1, st.zoom), panX: st.softKB.panX, panY: st.softKB.panY,
	}
}

// takesInput reports whether what the user does goes to a computer.
func (st *remoteDesktopState) takesInput() bool {
	return st.phase == remoteDesktopStreaming && (st.stream != nil || st.isAppleShare())
}

func (r *Controller) remoteDesktopPointer(ev rdPointer, view ui.Rect) {
	st := r.remoteDesktopState()
	if !st.takesInput() || r.remoteDesktopHandleTouchInput(ev, view) {
		return
	}
	if st.viewportHUD.zoomMode {
		r.remoteDesktopZoomModePointer(st, ev, view)
		return
	}
	switch ev.Kind {
	case ui.PointerPress:
		r.remoteDesktopInputPointerDown(st, ev, view)
	case ui.PointerMove:
		r.remoteDesktopInputPointerMove(st, ev, view)
	default:
		r.remoteDesktopInputPointerUp(st, ev, view)
	}
}

// remoteDesktopZoomTo zooms the picture around the place x, y of view.
func (r *Controller) remoteDesktopZoomTo(st *remoteDesktopState, zoom float64, x, y float32, view ui.Rect) {
	was := max(1, st.zoom)
	zoom = min(max(zoom, 1), 4)
	relX, relY := (float64(x)-float64(view.W)/2)/float64(view.W), (float64(y)-float64(view.H)/2)/float64(view.H)
	ratio := zoom / was
	r.remoteDesktopSetViewport(zoom, relX-(relX-st.softKB.panX)*ratio, relY-(relY-st.softKB.panY)*ratio)
}

func (r *Controller) remoteDesktopPinch(ev ui.Pinch, view ui.Rect) {
	st := r.remoteDesktopState()
	if !st.takesInput() || view.W <= 0 || view.H <= 0 || ev.Scale <= 0 {
		return
	}
	r.remoteDesktopZoomTo(st, max(1, st.zoom)*float64(ev.Scale), ev.X, ev.Y, view)
}

// remoteDesktopZoomModePointer moves the picture while the magnifier is on.
func (r *Controller) remoteDesktopZoomModePointer(st *remoteDesktopState, ev rdPointer, view ui.Rect) {
	in := &st.leaseInput
	zoom := max(1, st.zoom)
	switch ev.Kind {
	case ui.PointerPress:
		if ev.Button != 0 || ev.Pointer == ui.PointerTouch {
			return
		}
		if ev.Clicks < 2 {
			in.pressActive = true
			in.lastDragX, in.lastDragY = ev.X, ev.Y
			return
		}
		if zoom > 1.01 {
			st.viewportHUD.scaleActual = false
			r.remoteDesktopSetViewport(1, 0, 0)
		} else if view.W > 0 && view.H > 0 {
			r.remoteDesktopZoomTo(st, 2, ev.X, ev.Y, view)
		}
	case ui.PointerMove:
		if !in.pressActive || zoom <= 1.01 || view.W <= 0 || view.H <= 0 {
			return
		}
		dx, dy := float64(ev.X-in.lastDragX), float64(ev.Y-in.lastDragY)
		in.lastDragX, in.lastDragY = ev.X, ev.Y
		r.remoteDesktopSetViewport(zoom, st.softKB.panX+dx/float64(view.W), st.softKB.panY+dy/float64(view.H))
	default:
		in.pressActive = false
	}
}

// remoteDesktopHandleLockedPointerMove moves the computer's pointer by how far
// the mouse went, while Windows keeps the mouse in place.
func (r *Controller) remoteDesktopHandleLockedPointerMove(st *remoteDesktopState, ev rdPointer, view ui.Rect) bool {
	if runtime.GOOS != "windows" || !st.viewportHUD.pointerLocked || st.cursorClip.trackpadMode {
		return false
	}
	dx, dy, warped := st.cursorClip.pointerLock.consumeDelta()
	if warped || dx == 0 && dy == 0 {
		return true
	}
	_, _, lw, lh := remoteDesktopLetterbox(view.W, view.H, st.decoder.frameW, st.decoder.frameH)
	if lw <= 0 || lh <= 0 {
		lw, lh = view.W, view.H
	}
	if lw <= 0 || lh <= 0 {
		return true
	}
	zoom := max(1, st.zoom)
	r.movePointer(st, st.cursorClip.cursorNX+dx/float64(lw)/zoom, st.cursorClip.cursorNY+dy/float64(lh)/zoom, ev.Mods)
	return true
}

// movePointer puts the computer's pointer at a place of the picture.
func (r *Controller) movePointer(st *remoteDesktopState, nx, ny float64, mods ui.Modifiers) {
	st.cursorClip.cursorNX, st.cursorClip.cursorNY = remoteDesktopClamp01(nx), remoteDesktopClamp01(ny)
	r.sendRemoteDesktopInput([]kongproto.RemoteHostInputEvent{{
		Kind: "mouse_move", DisplayID: st.target.DisplayID, X: st.cursorClip.cursorNX, Y: st.cursorClip.cursorNY,
		Modifiers: remoteDesktopEventModifiers(st, mods),
	}})
}

func (r *Controller) remoteDesktopInputPointerDown(st *remoteDesktopState, ev rdPointer, view ui.Rect) {
	in := &st.leaseInput
	if st.leaseID == "" || st.target.Kind != "display" {
		return
	}
	displayID := st.target.DisplayID
	press := func() {
		in.pressActive, in.pressDragged, in.pressAt = true, false, ev.at
		in.pressX, in.pressY = ev.X, ev.Y
		in.lastDragX, in.lastDragY = ev.X, ev.Y
	}
	if st.cursorClip.trackpadMode {
		press()
		in.pressTouch = true
		if !in.lastTapAt.IsZero() && ev.at.Sub(in.lastTapAt) <= 300*time.Millisecond {
			in.trackpadDrag = true
			in.lastClickAt = time.Now()
			r.sendRemoteDesktopInput([]kongproto.RemoteHostInputEvent{{
				Kind: "mouse_down", DisplayID: displayID,
				X: st.cursorClip.cursorNX, Y: st.cursorClip.cursorNY, Button: "left", Clicks: 1,
				Modifiers: remoteDesktopEventModifiers(st, ev.Mods),
			}})
		}
		return
	}
	if ev.Button < 0 || ev.Button > 2 {
		return
	}
	x, y := st.cursorClip.cursorNX, st.cursorClip.cursorNY
	if runtime.GOOS != "windows" || !st.viewportHUD.pointerLocked {
		var ok bool
		if x, y, ok = remoteDesktopNormalizedPointWithViewport(ev.X, ev.Y, st.transform(view)); !ok {
			return
		}
	}
	press()
	in.pressButton, in.pressClicks = remoteDesktopButtonName(ev.Button), max(1, ev.Clicks)
	in.pressTouch = ev.Pointer == ui.PointerTouch
	in.pressNX, in.pressNY = x, y
	st.cursorClip.cursorNX, st.cursorClip.cursorNY = x, y
	if !in.pressTouch {
		r.sendRemoteDesktopInput([]kongproto.RemoteHostInputEvent{{
			Kind: "mouse_down", DisplayID: displayID, X: x, Y: y, Button: in.pressButton, Clicks: in.pressClicks,
			Modifiers: remoteDesktopEventModifiers(st, ev.Mods),
		}})
	}
}

func (r *Controller) remoteDesktopInputPointerMove(st *remoteDesktopState, ev rdPointer, view ui.Rect) {
	in := &st.leaseInput
	if st.leaseID == "" || st.target.Kind != "display" {
		return
	}
	if st.cursorClip.trackpadMode {
		if !in.pressActive {
			return
		}
		dx, dy := float64(ev.X-in.lastDragX), float64(ev.Y-in.lastDragY)
		in.lastDragX, in.lastDragY = ev.X, ev.Y
		in.pressDragged = in.pressDragged || kit.AbsF(ev.X-in.pressX) > remoteDesktopPressSlop || kit.AbsF(ev.Y-in.pressY) > remoteDesktopPressSlop
		if !in.pressDragged || view.W <= 0 || view.H <= 0 {
			return
		}
		gain := 1.25
		if speed := kit.AbsF(float32(dx)) + kit.AbsF(float32(dy)); speed > 14 {
			gain = 1.95
		} else if speed > 6 {
			gain = 1.55
		}
		accel := gain / max(1, st.zoom)
		r.movePointer(st, st.cursorClip.cursorNX+dx/float64(view.W)*accel, st.cursorClip.cursorNY+dy/float64(view.H)*accel, ev.Mods)
		return
	}
	if r.remoteDesktopHandleLockedPointerMove(st, ev, view) {
		return
	}
	vp := st.transform(view)
	if !in.pressActive {
		now := time.Now()
		if ev.Pointer == ui.PointerTouch || now.Sub(st.cursorClip.lastHoverAt) < 8*time.Millisecond {
			return
		}
		if x, y, ok := remoteDesktopNormalizedPointWithViewport(ev.X, ev.Y, vp); ok {
			st.cursorClip.lastHoverAt = now
			r.movePointer(st, x, y, ev.Mods)
		}
		return
	}
	if in.pressTouch && !r.dragsWithFinger(st, ev) {
		return
	}
	if x, y, ok := remoteDesktopNormalizedPointClamped(ev.X, ev.Y, vp); ok {
		r.movePointer(st, x, y, ev.Mods)
	}
}

// dragsWithFinger follows a finger that presses the picture and reports
// whether it drags there. In an app it scrolls instead, unless it was held
// still first.
func (r *Controller) dragsWithFinger(st *remoteDesktopState, ev rdPointer) bool {
	in := &st.leaseInput
	displayID := st.target.DisplayID
	dx, dy := float64(ev.X-in.lastDragX), float64(ev.Y-in.lastDragY)
	in.lastDragX, in.lastDragY = ev.X, ev.Y
	scroll := func(phase string, dx, dy float64) kongproto.RemoteHostInputEvent {
		return kongproto.RemoteHostInputEvent{
			Kind: "scroll", DisplayID: displayID, X: in.pressNX, Y: in.pressNY, DeltaX: dx, DeltaY: dy, Precise: true, ScrollPhase: phase,
		}
	}
	if !in.pressDragged {
		if kit.AbsF(ev.X-in.pressX) <= remoteDesktopPressSlop && kit.AbsF(ev.Y-in.pressY) <= remoteDesktopPressSlop {
			return false
		}
		in.pressDragged = true
		if held := ev.at.Sub(in.pressAt) >= 500*time.Millisecond; r.remoteDesktopIsAppMode(st) && !held {
			st.appStage.pressAppScroll = true
			r.sendRemoteDesktopInput([]kongproto.RemoteHostInputEvent{scroll("began", 0, 0), scroll("changed", dx, dy)})
			return false
		}
		st.appStage.pressAppScroll = false
		r.sendRemoteDesktopInput([]kongproto.RemoteHostInputEvent{{
			Kind: "mouse_down", DisplayID: displayID, X: in.pressNX, Y: in.pressNY,
			Button: "left", Clicks: 1, Modifiers: remoteDesktopEventModifiers(st, ev.Mods),
		}})
	}
	if !st.appStage.pressAppScroll {
		return true
	}
	if dx != 0 || dy != 0 {
		r.sendRemoteDesktopInput([]kongproto.RemoteHostInputEvent{scroll("changed", dx, dy)})
	}
	return false
}

func (r *Controller) remoteDesktopInputPointerUp(st *remoteDesktopState, ev rdPointer, view ui.Rect) {
	in := &st.leaseInput
	if st.leaseID == "" || !in.pressActive {
		return
	}
	in.pressActive = false
	displayID, mods, taken := st.target.DisplayID, remoteDesktopEventModifiers(st, ev.Mods), ev.Kind == ui.PointerCancel
	let := func(kind string, x, y float64, button string, clicks int) kongproto.RemoteHostInputEvent {
		return kongproto.RemoteHostInputEvent{Kind: kind, DisplayID: displayID, X: x, Y: y, Button: button, Clicks: clicks, Modifiers: mods}
	}
	click := func(x, y float64, button string, clicks int) {
		if !taken {
			r.sendRemoteDesktopInput([]kongproto.RemoteHostInputEvent{let("mouse_down", x, y, button, clicks), let("mouse_up", x, y, button, clicks)})
		}
	}
	if st.cursorClip.trackpadMode {
		x, y := st.cursorClip.cursorNX, st.cursorClip.cursorNY
		switch {
		case in.trackpadDrag:
			in.trackpadDrag = false
			r.sendRemoteDesktopInput([]kongproto.RemoteHostInputEvent{let("mouse_up", x, y, "left", 1)})
		case in.pressDragged:
			in.pressDragged = false
		case !taken:
			button := "left"
			if ev.at.Sub(in.pressAt) >= remoteDesktopLongPress {
				button = "right"
			}
			in.lastTapAt, in.lastClickAt = ev.at, time.Now()
			click(x, y, button, 1)
		}
		return
	}
	x, y := in.pressNX, in.pressNY
	if px, py, ok := remoteDesktopNormalizedPointClamped(ev.X, ev.Y, st.transform(view)); ok && !taken {
		x, y = px, py
	}
	switch {
	case !in.pressTouch:
		if taken || runtime.GOOS == "windows" && st.viewportHUD.pointerLocked {
			x, y = st.cursorClip.cursorNX, st.cursorClip.cursorNY
		}
		r.sendRemoteDesktopInput([]kongproto.RemoteHostInputEvent{let("mouse_up", x, y, kit.FirstNonEmptyString(in.pressButton, "left"), max(1, in.pressClicks))})
	case in.pressDragged:
		in.pressDragged = false
		if st.appStage.pressAppScroll {
			st.appStage.pressAppScroll = false
			r.sendRemoteDesktopInput([]kongproto.RemoteHostInputEvent{{
				Kind: "scroll", DisplayID: displayID, X: in.pressNX, Y: in.pressNY, Precise: true, ScrollPhase: "ended",
			}})
			return
		}
		r.sendRemoteDesktopInput([]kongproto.RemoteHostInputEvent{let("mouse_up", x, y, "left", 1)})
	default:
		hold := remoteDesktopLongPress
		if r.remoteDesktopIsAppMode(st) {
			hold = 500 * time.Millisecond
		}
		if ev.at.Sub(in.pressAt) >= hold {
			click(in.pressNX, in.pressNY, "right", 1)
		} else {
			click(in.pressNX, in.pressNY, "left", max(1, in.pressClicks))
		}
	}
}

// remoteDesktopHandleTouchInput takes a finger that acts on the computer right
// where it touches (rdTouchGestureState), and reports whether it did.
func (r *Controller) remoteDesktopHandleTouchInput(ev rdPointer, view ui.Rect) bool {
	st := r.remoteDesktopState()
	if ev.Pointer != ui.PointerTouch || !st.takesInput() || st.target.Kind != "display" ||
		st.cursorClip.trackpadMode || st.viewportHUD.zoomMode || st.leaseID == "" {
		return false
	}
	in, touch := &st.leaseInput, &st.cursorClip.touch
	vp := st.transform(view)
	at := func(nx, ny float64) rdTouchPointArgs {
		return rdTouchPointArgs{
			x: ev.X, y: ev.Y, nx: nx, ny: ny, displayID: st.target.DisplayID, clicks: max(1, ev.Clicks),
			mods: remoteDesktopEventModifiers(st, ev.Mods), now: ev.at,
		}
	}
	if ev.Kind == ui.PointerPress {
		nx, ny, ok := remoteDesktopNormalizedPointWithViewport(ev.X, ev.Y, vp)
		if !ok {
			return false
		}
		st.cursorClip.cursorNX, st.cursorClip.cursorNY = nx, ny
		in.pressActive, in.pressTouch, in.pressDragged, in.pressAt = true, true, false, ev.at
		in.pressX, in.pressY = ev.X, ev.Y
		in.lastDragX, in.lastDragY = ev.X, ev.Y
		in.pressNX, in.pressNY = nx, ny
		touch.begin(at(nx, ny))
		touch.pans = st.zoom > 1.01 && !r.remoteDesktopIsAppMode(st)
		return true
	}
	if touch.phase == rdTouchPhaseIdle {
		return false
	}
	nx, ny, ok := remoteDesktopNormalizedPointClamped(ev.X, ev.Y, vp)
	if ev.Kind == ui.PointerMove {
		if !ok {
			return true
		}
		st.cursorClip.cursorNX, st.cursorClip.cursorNY = nx, ny
		stepX, stepY := ev.X-in.lastDragX, ev.Y-in.lastDragY
		if touch.phase != rdTouchPhasePending || !touch.pans {
			in.lastDragX, in.lastDragY = ev.X, ev.Y
		}
		events := touch.move(at(nx, ny))
		if touch.phase == rdTouchPhasePan {
			in.lastDragX, in.lastDragY = ev.X, ev.Y
			r.panPicture(st, view, stepX, stepY)
		}
		if touch.phase != rdTouchPhasePending {
			in.pressDragged = true
			st.appStage.pressAppScroll = touch.phase == rdTouchPhaseScroll
		}
		r.sendRemoteDesktopInput(events)
		return true
	}
	if !ok {
		nx, ny = st.cursorClip.cursorNX, st.cursorClip.cursorNY
	}
	in.pressActive, in.pressDragged = false, false
	st.appStage.pressAppScroll = false
	if ev.Kind == ui.PointerCancel {
		r.sendRemoteDesktopInput(touch.cancel(at(nx, ny)))
		return true
	}
	events := touch.end(at(nx, ny))
	r.sendRemoteDesktopInput(events)
	for _, item := range events {
		if item.Kind == "mouse_up" {
			in.lastClickAt = time.Now()
			r.remoteDesktopConsumeStickyModifiers()
			break
		}
	}
	return true
}

// remoteDesktopScroll scrolls on the computer, or moves the picture where the
// user only watches. It reports whether it did.
func (r *Controller) remoteDesktopScroll(ev ui.ScrollEvent, view ui.Rect) bool {
	st := r.remoteDesktopState()
	if !st.takesInput() {
		return false
	}
	zoom := max(1, st.zoom)
	if st.viewportHUD.zoomMode {
		if view.W <= 0 || view.H <= 0 || ev.DY == 0 {
			return false
		}
		factor := 1.15
		if ev.DY > 0 {
			factor = 1 / factor
		}
		r.remoteDesktopZoomTo(st, zoom*factor, ev.X, ev.Y, view)
		return true
	}
	if st.leaseID == "" || st.target.Kind != "display" {
		if zoom <= 1.01 || view.W <= 0 || view.H <= 0 {
			return false
		}
		r.remoteDesktopSetViewport(zoom, st.softKB.panX+float64(ev.DX/view.W), st.softKB.panY+float64(ev.DY/view.H))
		return true
	}
	x, y := st.cursorClip.cursorNX, st.cursorClip.cursorNY
	if !st.cursorClip.trackpadMode && !(runtime.GOOS == "windows" && st.viewportHUD.pointerLocked) {
		var ok bool
		if x, y, ok = remoteDesktopNormalizedPointWithViewport(ev.X, ev.Y, st.transform(view)); !ok {
			return false
		}
	}
	scale := float64(10)
	if !ev.Precise {
		scale = 40
	}
	r.sendRemoteDesktopInput([]kongproto.RemoteHostInputEvent{{
		Kind: "scroll", DisplayID: st.target.DisplayID, X: x, Y: y,
		DeltaX: float64(ev.DX) * scale, DeltaY: float64(ev.DY) * scale,
		Precise: ev.Precise, Modifiers: remoteDesktopEventModifiers(st, ev.Mods),
	}})
	return true
}

// remoteDesktopKey sends a key as it goes down or up, and reports whether the
// computer has it. A key that types comes as text instead.
func (r *Controller) remoteDesktopKey(ev ui.KeyEvent, down bool) bool {
	st := r.remoteDesktopState()
	if !st.takesInput() || st.leaseID == "" || st.target.Kind != "display" {
		return false
	}
	if down && runtime.GOOS == "windows" && st.viewportHUD.pointerLocked && ev.Mods&(ui.Ctrl|ui.Alt) == (ui.Ctrl|ui.Alt) {
		st.viewportHUD.pointerLockDesired = false
		r.releaseRemoteDesktopPointerLock()
		return true
	}
	name := remoteDesktopKeyName(ev.Key)
	if name == "" {
		return false
	}
	mods := remoteDesktopEventModifiers(st, ev.Mods)
	if remoteDesktopKeyShouldUseTextInput(ev.Key, mods) {
		return true
	}
	clipboard := remoteDesktopHasPrimaryClipboardMod(st.status.Platform, mods) && !st.cursorClip.clipboardSyncDisabled
	kind := "key_up"
	if down {
		kind = "key_down"
		if clipboard && name == "v" {
			r.remoteDesktopSyncClipboardToHost()
		}
	}
	r.sendRemoteDesktopInput([]kongproto.RemoteHostInputEvent{{Kind: kind, DisplayID: st.target.DisplayID, Key: name, Modifiers: mods}})
	if !down && clipboard && (name == "c" || name == "x") {
		gen := st.gen
		go func() {
			time.Sleep(150 * time.Millisecond)
			r.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
				r.remoteDesktopPullClipboardSession(cur)
			})
		}()
	}
	return true
}

// remoteDesktopText sends what the keyboard typed, as it is. What a held
// modifier makes of it comes as a key.
func (r *Controller) remoteDesktopText(text string, mods ui.Modifiers) {
	st := r.remoteDesktopState()
	held := st.softKB.modifiers
	if !st.takesInput() || st.leaseID == "" || st.target.Kind != "display" || remoteDesktopIsControlText(text) ||
		mods&(ui.Super|ui.Ctrl|ui.Alt) != 0 || held["cmd"] || held["ctrl"] || held["alt"] {
		return
	}
	r.sendRemoteDesktopInput([]kongproto.RemoteHostInputEvent{{Kind: "text", DisplayID: st.target.DisplayID, Text: text}})
	r.remoteDesktopConsumeStickyModifiers()
}

// takeRDHands has the canvas hear the mouse, the fingers and the wheel. What
// moves nothing on this screen does not have the window look again.
func (r *Controller) takeRDHands(st *remoteDesktopState, canvas ui.Element) {
	c := ui.Current()
	view := func() ui.Rect { at := canvas.LayoutBounds(); return ui.Rect{W: at.W, H: at.H} }
	quietly := func(do func()) {
		before := st.handLook()
		do()
		if st.handLook() == before {
			live.Quiet()
		}
	}
	point := func(ev rdPointer) {
		if ev, part, taken := r.lookPress(st, ev, view()); !taken {
			r.remoteDesktopPointer(ev, part)
		}
	}
	canvas.DragAxis().OnPointer(func(ev ui.PointerEvent) {
		if ev.Kind == ui.PointerPress && r.pressRDCanvas(st, canvas, ev) || st.nativeHands() {
			return
		}
		press := rdPointer{PointerEvent: ev, at: c.Now()}
		if ev.Kind == ui.PointerMove {
			quietly(func() { point(press) })
			return
		}
		point(press)
	})
	if !kit.HasTouchPointer() {
		canvas.OnPointerMove(func(x, y float32) {
			quietly(func() {
				if !st.nativeHands() {
					point(rdPointer{PointerEvent: ui.PointerEvent{Kind: ui.PointerMove, X: x, Y: y, Button: rdNoButton, Mods: c.Modifiers()}, at: c.Now()})
				}
			})
		})
	}
	canvas.OnScroll(func(ev ui.ScrollEvent) (took bool) {
		quietly(func() {
			if part, y, ok := r.lookPart(st, ev.Y, view()); ok && !st.nativeHands() {
				ev.Y = y
				took = r.remoteDesktopScroll(ev, part)
			}
		})
		return took
	})
	canvas.OnPinch(func(ev ui.Pinch) {
		if part, y, ok := r.lookPart(st, ev.Y, view()); ok && !st.nativeHands() {
			ev.Y = y
			r.remoteDesktopPinch(ev, part)
		}
	})
}

// rdHandLook is what a moving hand changes on this screen.
type rdHandLook struct {
	zoom, panX, panY, cursorX, cursorY float64
	pressed, dragged                   bool
	phase                              rdTouchGesturePhase
}

func (st *remoteDesktopState) handLook() rdHandLook {
	look := rdHandLook{zoom: st.zoom, panX: st.softKB.panX, panY: st.softKB.panY, pressed: st.leaseInput.pressActive, dragged: st.leaseInput.pressDragged, phase: st.cursorClip.touch.phase}
	if st.cursorClip.trackpadMode {
		look.cursorX, look.cursorY = st.cursorClip.cursorNX, st.cursorClip.cursorNY
	}
	return look
}

// pressRDCanvas does what any press on the picture does, and reports whether
// that is all of it.
func (r *Controller) pressRDCanvas(st *remoteDesktopState, canvas ui.Element, ev ui.PointerEvent) bool {
	if st.appLib.miniMonitor.active && st.leaseID == "" && ev.Button == 0 && ev.Clicks >= 2 {
		r.exitRDMiniMonitor(st)
		return true
	}
	if r.isEmbeddedRemoteDesktop() {
		r.focusEmbeddedRemoteDesktop()
	}
	if m := &st.menusA; m.infoMenuOpen || m.targetMenuOpen || m.clipMenuOpen || m.cmdMenuOpen {
		st.closeMenus()
	}
	if !st.softKB.keyboardOpen {
		canvas.Focus()
	}
	// A press takes control again after an idle while, unless the user chose to
	// only watch.
	if !st.nativeHands() && st.leaseID == "" && !st.decoder.userViewOnly && !st.appLib.miniMonitor.active && st.target.Kind == "display" &&
		st.status.RemoteDesktopControl && st.status.AccessibilityReady && !st.busy && st.sessionID != "" {
		r.remoteDesktopAcquireControl()
	}
	return false
}

func remoteDesktopButtonName(btn int) string {
	switch btn {
	case 1:
		return "right"
	case 2:
		return "middle"
	default:
		return "left"
	}
}
