package remotedesktop

import (
	"cmp"
	"context"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"time"
)

func remoteDesktopKeyUpName(name string) string {
	switch name {
	case "cmd":
		return "command"
	case "ctrl":
		return "control"
	}
	return name
}

func remoteDesktopReleaseEvents(mods map[string]bool, displayID uint32) []kongproto.RemoteHostInputEvent {
	events := make([]kongproto.RemoteHostInputEvent, 0, len(mods))
	for _, name := range []string{"cmd", "ctrl", "alt", "shift"} {
		if mods[name] {
			events = append(events, kongproto.RemoteHostInputEvent{
				Kind: "key_up", DisplayID: displayID, Key: remoteDesktopKeyUpName(name),
			})
		}
	}
	return events
}

func releaseRemoteKeys(client *kongrpc.Client, sessionID, leaseID string, mods map[string]bool, displayID uint32) {
	events := remoteDesktopReleaseEvents(mods, displayID)
	for name := range mods {
		delete(mods, name)
	}
	if len(events) == 0 || client == nil {
		return
	}
	go func() {
		ctx := context.Background()
		_ = client.Call(ctx, "remotehost.input.send", map[string]any{
			"session_id": sessionID, "lease_id": leaseID, "events": events,
		}, nil)
	}()
}

func (r *Controller) sendRemoteDesktopInput(events []kongproto.RemoteHostInputEvent) {
	st := r.remoteDesktopState()
	if len(events) == 0 || st.leaseID == "" {
		return
	}
	r.noteInput(st, events)
	if st.isAppleShare() {
		r.sendAppleShareInputEvents(st, events)
		return
	}
	stream := st.stream
	client := st.client
	sessionID := st.sessionID
	leaseID := st.leaseID
	if stream != nil {
		stream.SendInputAsync(leaseID, events)
		return
	}
	if client == nil {
		return
	}
	go func() {
		ctx := context.Background()
		_ = client.Call(ctx, "remotehost.input.send", map[string]any{
			"session_id": sessionID, "lease_id": leaseID, "events": events,
		}, nil)
	}()
}

type rdViewportTransform struct {
	view   ui.Rect
	frameW int
	frameH int
	zoom   float64
	panX   float64
	panY   float64
}

func remoteDesktopNormalizedPointWithViewport(px, py float32, vp rdViewportTransform) (float64, float64, bool) {
	ux, uy := px, py
	if vp.zoom > 1.001 && vp.view.W > 0 && vp.view.H > 0 {
		cx := vp.view.W / 2
		cy := vp.view.H / 2
		ux = float32((float64(px)-float64(cx)-vp.panX*float64(vp.view.W))/vp.zoom) + cx
		uy = float32((float64(py)-float64(cy)-vp.panY*float64(vp.view.H))/vp.zoom) + cy
	}
	x, y, w, h := remoteDesktopLetterbox(vp.view.W, vp.view.H, vp.frameW, vp.frameH)
	if w <= 0 || h <= 0 {
		return 0, 0, false
	}
	nx := (ux - x) / w
	ny := (uy - y) / h
	if nx < 0 || nx > 1 || ny < 0 || ny > 1 {
		return 0, 0, false
	}
	return float64(nx), float64(ny), true
}

// remoteDesktopNormalizedPointClamped maps any pointer coordinate (even in
// letterbox margins during an active drag) into [0, 1] so drags and mouse_up
// are never dropped at screen edges.
func remoteDesktopNormalizedPointClamped(px, py float32, vp rdViewportTransform) (float64, float64, bool) {
	ux, uy := px, py
	if vp.zoom > 1.001 && vp.view.W > 0 && vp.view.H > 0 {
		cx := vp.view.W / 2
		cy := vp.view.H / 2
		ux = float32((float64(px)-float64(cx)-vp.panX*float64(vp.view.W))/vp.zoom) + cx
		uy = float32((float64(py)-float64(cy)-vp.panY*float64(vp.view.H))/vp.zoom) + cy
	}
	x, y, w, h := remoteDesktopLetterbox(vp.view.W, vp.view.H, vp.frameW, vp.frameH)
	if w <= 0 || h <= 0 {
		return 0, 0, false
	}
	return remoteDesktopClamp01(float64((ux - x) / w)), remoteDesktopClamp01(float64((uy - y) / h)), true
}

// remoteDesktopPointToView maps normalized 0..1 display coordinates back into
// view pixel coordinates (accounting for letterbox and GPU zoom/pan) so the
// mobile virtual cursor sits on the exact target pixel.
func remoteDesktopPointToView(nx, ny float64, vp rdViewportTransform) (float32, float32, bool) {
	if vp.view.W <= 0 || vp.view.H <= 0 {
		return 0, 0, false
	}
	x, y, w, h := remoteDesktopLetterbox(vp.view.W, vp.view.H, vp.frameW, vp.frameH)
	if w <= 0 || h <= 0 {
		return 0, 0, false
	}
	ux := x + float32(remoteDesktopClamp01(nx))*w
	uy := y + float32(remoteDesktopClamp01(ny))*h
	if vp.zoom > 1.001 {
		cx := vp.view.W / 2
		cy := vp.view.H / 2
		ux = float32(float64(ux-cx)*vp.zoom+vp.panX*float64(vp.view.W)) + cx
		uy = float32(float64(uy-cy)*vp.zoom+vp.panY*float64(vp.view.H)) + cy
	}
	return ux, uy, true
}

func remoteDesktopUICursor(shape string) s.CursorShape {
	switch shape {
	case "pointer":
		return s.CursorPointer
	case "text":
		return s.CursorText
	case "crosshair":
		return s.CursorCrosshair
	case "grab":
		return s.CursorGrab
	case "grabbing":
		return s.CursorGrabbing
	case "resize_ew":
		return s.CursorResizeEW
	case "resize_ns":
		return s.CursorResizeNS
	case "not_allowed":
		return s.CursorNotAllowed
	default:
		return s.CursorDefault
	}
}

func remoteDesktopClamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func (r *Controller) remoteDesktopSetViewport(zoom, panX, panY float64) {
	st := r.remoteDesktopState()
	if zoom <= 1.01 {
		zoom, panX, panY = 1, 0, 0
	} else if zoom > 4 {
		zoom = 4
	}
	maxPan := (zoom - 1) / 2
	if maxPan < 0 {
		maxPan = 0
	}
	if panX < -maxPan {
		panX = -maxPan
	} else if panX > maxPan {
		panX = maxPan
	}
	if panY < -maxPan {
		panY = -maxPan
	} else if panY > maxPan {
		panY = maxPan
	}
	st.zoom, st.softKB.panX, st.softKB.panY = zoom, panX, panY
	if st.svc != nil {
		_ = st.svc.SetViewport(zoom, panX, panY)
	}
	if zoom <= 1.01 {
		st.viewportHUD.scaleActual = false
	}
}

// remoteDesktopActualScale computes the zoom factor that displays the remote
// display at crisp 1:1 actual pixels relative to the current Fit-to-Window view.
func remoteDesktopActualScale(st *remoteDesktopState) float64 {
	if st == nil || st.decoder.frameW <= 0 || st.decoder.frameH <= 0 || st.viewportHUD.lastCanvasW <= 0 || st.viewportHUD.lastCanvasH <= 0 {
		return 1.5
	}
	_, _, fitW, fitH := remoteDesktopLetterbox(st.viewportHUD.lastCanvasW, st.viewportHUD.lastCanvasH, st.decoder.frameW, st.decoder.frameH)
	if fitW <= 0 || fitH <= 0 {
		return 1.5
	}
	z := float64(st.decoder.frameW) / float64(fitW)
	if z < 1.15 {
		return 1.5
	}
	if z > 4 {
		return 4
	}
	return z
}

func (r *Controller) remoteDesktopToggleScale() {
	st := r.remoteDesktopState()
	if st.phone.lookKey != "" && st.viewportHUD.scaleActual {
		st.viewportHUD.scaleActual = false
		x, y := rdLookStart(st)
		r.remoteDesktopLookAt(st, x, y)
		r.host.InvalidateAllWindows()
		return
	}
	if st.surface != nil && st.svc != nil && st.usesNativeVideoSurface() {
		nextActual := st.zoom <= 1.01 || st.phone.lookKey != ""
		st.viewportHUD.scaleActual = nextActual
		_ = st.svc.SetScaleMode(nextActual)
		r.host.InvalidateAllWindows()
		return
	}
	if st.zoom > 1.01 && st.phone.lookKey == "" {
		st.viewportHUD.scaleActual = false
		r.remoteDesktopSetViewport(1, 0, 0)
	} else {
		st.viewportHUD.scaleActual = true
		r.remoteDesktopSetViewport(remoteDesktopActualScale(st), 0, 0)
	}
	r.host.InvalidateAllWindows()
}

// remoteDesktopTapModifier implements 3-state modifier ergonomics:
// single tap -> one-shot sticky (accent circle, auto-releases after next key),
// double tap within 420ms -> locked (accent circle + white underline bar),
// tap while locked -> unlock & release.
func (r *Controller) remoteDesktopTapModifier(id, keyName string, now time.Time) {
	st := r.remoteDesktopState()
	if st.softKB.modifiers == nil {
		st.softKB.modifiers = map[string]bool{}
	}
	if st.softKB.modLocked == nil {
		st.softKB.modLocked = map[string]bool{}
	}
	if st.softKB.modLastTap == nil {
		st.softKB.modLastTap = map[string]time.Time{}
	}
	if now.IsZero() {
		now = time.Now()
	}
	if st.softKB.modLocked[id] {
		delete(st.softKB.modLocked, id)
		delete(st.softKB.modifiers, id)
		delete(st.softKB.modLastTap, id)
		r.sendRemoteDesktopInput([]kongproto.RemoteHostInputEvent{{
			Kind: "key_up", DisplayID: st.target.DisplayID, Key: keyName,
			Modifiers: remoteDesktopEventModifiers(st, 0),
		}})
		return
	}
	if st.softKB.modifiers[id] {
		if prev := st.softKB.modLastTap[id]; !prev.IsZero() && now.Sub(prev) <= 420*time.Millisecond {
			st.softKB.modLocked[id] = true
			st.softKB.modLastTap[id] = now
			return
		}
		delete(st.softKB.modifiers, id)
		delete(st.softKB.modLastTap, id)
		r.sendRemoteDesktopInput([]kongproto.RemoteHostInputEvent{{
			Kind: "key_up", DisplayID: st.target.DisplayID, Key: keyName,
			Modifiers: remoteDesktopEventModifiers(st, 0),
		}})
		return
	}
	st.softKB.modifiers[id] = true
	st.softKB.modLastTap[id] = now
	r.sendRemoteDesktopInput([]kongproto.RemoteHostInputEvent{{
		Kind: "key_down", DisplayID: st.target.DisplayID, Key: keyName,
		Modifiers: remoteDesktopEventModifiers(st, 0),
	}})
}

// remoteDesktopModifierPressDown handles pointer-down on a 4-state mobile
// modifier key (hold >= 300ms -> active while held, released on lift;
// quick tap -> one-shot sticky; double tap -> locked; tap while locked -> off).
func (r *Controller) remoteDesktopModifierPressDown(id, keyName string, now time.Time) {
	st := r.remoteDesktopState()
	if st.softKB.modifiers == nil {
		st.softKB.modifiers = map[string]bool{}
	}
	if st.softKB.modHoldStart == nil {
		st.softKB.modHoldStart = map[string]time.Time{}
	}
	if st.softKB.modHolding == nil {
		st.softKB.modHolding = map[string]bool{}
	}
	if now.IsZero() {
		now = time.Now()
	}
	st.softKB.modHoldStart[id] = now
	if !st.softKB.modifiers[id] {
		st.softKB.modHolding[id] = true
		st.softKB.modifiers[id] = true
		r.sendRemoteDesktopInput([]kongproto.RemoteHostInputEvent{{
			Kind: "key_down", DisplayID: st.target.DisplayID, Key: keyName,
			Modifiers: remoteDesktopEventModifiers(st, 0),
		}})
	} else {
		st.softKB.modHolding[id] = false
	}
}

// remoteDesktopModifierPressUp resolves pointer-up for a 4-state modifier key.
func (r *Controller) remoteDesktopModifierPressUp(id, keyName string, now time.Time) {
	st := r.remoteDesktopState()
	if now.IsZero() {
		now = time.Now()
	}
	started := st.softKB.modHoldStart[id]
	wasHolding := st.softKB.modHolding[id]
	delete(st.softKB.modHoldStart, id)
	delete(st.softKB.modHolding, id)
	if !started.IsZero() && now.Sub(started) >= 300*time.Millisecond {
		// Press-and-hold released: immediately lift the modifier.
		delete(st.softKB.modLocked, id)
		delete(st.softKB.modifiers, id)
		delete(st.softKB.modLastTap, id)
		r.sendRemoteDesktopInput([]kongproto.RemoteHostInputEvent{{
			Kind: "key_up", DisplayID: st.target.DisplayID, Key: keyName,
			Modifiers: remoteDesktopEventModifiers(st, 0),
		}})
		return
	}
	if wasHolding {
		// Quick tap from Off: key_down already sent on down; mark sticky timestamp.
		if st.softKB.modLastTap == nil {
			st.softKB.modLastTap = map[string]time.Time{}
		}
		st.softKB.modLastTap[id] = now
		return
	}
	// Quick tap while already sticky or locked: delegate to 3-state transition.
	r.remoteDesktopTapModifier(id, keyName, now)
}

// remoteDesktopModifierPressCancel aborts an in-flight pointer hold cleanly,
// releasing the modifier if this press initiated a hold.
func (r *Controller) remoteDesktopModifierPressCancel(id, keyName string) {
	st := r.remoteDesktopState()
	wasHolding := st.softKB.modHolding[id]
	delete(st.softKB.modHoldStart, id)
	delete(st.softKB.modHolding, id)
	if !wasHolding {
		return
	}
	delete(st.softKB.modLocked, id)
	delete(st.softKB.modifiers, id)
	delete(st.softKB.modLastTap, id)
	r.sendRemoteDesktopInput([]kongproto.RemoteHostInputEvent{{
		Kind: "key_up", DisplayID: st.target.DisplayID, Key: keyName,
		Modifiers: remoteDesktopEventModifiers(st, 0),
	}})
}

// remoteDesktopConsumeStickyModifiers releases one-shot sticky modifiers after
// a key or click while preserving double-tap locked modifiers.
func (r *Controller) remoteDesktopConsumeStickyModifiers() {
	st := r.remoteDesktopState()
	if len(st.softKB.modifiers) == 0 {
		return
	}
	var ups []kongproto.RemoteHostInputEvent
	for _, name := range []string{"cmd", "ctrl", "alt", "shift"} {
		if st.softKB.modifiers[name] && !st.softKB.modLocked[name] {
			delete(st.softKB.modifiers, name)
			delete(st.softKB.modLastTap, name)
			ups = append(ups, kongproto.RemoteHostInputEvent{
				Kind: "key_up", DisplayID: st.target.DisplayID, Key: remoteDesktopKeyUpName(name),
				Modifiers: remoteDesktopEventModifiers(st, 0),
			})
		}
	}
	if len(ups) > 0 {
		r.sendRemoteDesktopInput(ups)
		r.host.InvalidateAllWindows()
	}
}

func (r *Controller) remoteDesktopShowToast(text string) {
	r.remoteDesktopShowToastSession(r.remoteDesktopState(), text)
}

func (r *Controller) remoteDesktopShowToastSession(st *remoteDesktopState, text string) {
	r.toastFor(st, text, 1800*time.Millisecond)
}

// rdToastNoEnd is how long words stay that wait for the next ones.
const rdToastNoEnd = time.Hour

// toastFor shows words over the picture for so long, or, for 0, until the next
// ones.
func (r *Controller) toastFor(st *remoteDesktopState, text string, howLong time.Duration) {
	if st == nil || text == "" {
		return
	}
	st.softKB.toastText = text
	st.softKB.toastUntil = time.Now().Add(cmp.Or(howLong, rdToastNoEnd))
	gen := st.gen
	until := st.softKB.toastUntil
	r.host.InvalidateAllWindows()
	if howLong == 0 {
		return
	}
	time.AfterFunc(howLong+50*time.Millisecond, func() {
		r.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
			if cur.softKB.toastUntil.Equal(until) {
				cur.softKB.toastText = ""
				cur.softKB.toastUntil = time.Time{}
			}
		})
	})
}

func (r *Controller) remoteDesktopSyncClipboardToHost() {
	st := r.remoteDesktopState()
	if st.leaseID == "" || (st.stream == nil && !st.isAppleShare()) {
		return
	}
	stream := st.stream
	leaseID := st.leaseID
	text := ""
	if st.cursorClip.readClipboard != nil {
		text = st.cursorClip.readClipboard()
	}
	if st.isAppleShare() {
		if text != "" {
			st.cursorClip.lastClipboard = text
			r.remoteDesktopShowToast(r.host.Tx().RemoteDesktopToastClipboardSent())
			r.sendAppleShareClipboard(st, text)
		}
		return
	}
	if text != "" {
		st.cursorClip.lastClipboard = text
		r.remoteDesktopShowToast(r.host.Tx().RemoteDesktopToastClipboardSent())
		stream.SendClipboardAsync(leaseID, &text, nil)
		return
	}
	// Rich image clipboard fallback when pasteboard holds an image instead of text.
	var png []byte
	if st.svc != nil {
		if b, err := st.svc.ReadClipboardImage(); err == nil && len(b) > 0 {
			png = b
		}
	}
	if len(png) == 0 && st.cursorClip.readClipboardImage != nil {
		png = st.cursorClip.readClipboardImage()
	}
	if len(png) > 0 {
		r.remoteDesktopShowToast(r.host.Tx().RemoteDesktopToastClipboardImageSent())
		stream.SendClipboardAsync(leaseID, nil, png)
	}
}

func (r *Controller) remoteDesktopToggleAudio() {
	st := r.remoteDesktopState()
	st.avDisplay.audioEnabled = !st.avDisplay.audioEnabled
	if st.svc != nil {
		on := st.avDisplay.audioEnabled && st.phase == remoteDesktopStreaming && (!st.isAppleShare() || st.appleShareSupportsAudio())
		_ = st.svc.SetAudioEnabled(on)
	}
	if st.isAppleShare() {
		r.host.InvalidateAllWindows()
		return
	}
	// If audio is enabled now but the active stream didn't enable host audio capture,
	// restart the capture so ScreenCaptureKit starts streaming AAC audio.
	if st.avDisplay.audioEnabled && !st.avDisplay.audioCaptured && st.phase == remoteDesktopStreaming && st.target.Kind == "display" && st.client != nil {
		r.startRemoteDesktopTarget(st.target, false)
		return
	}
	r.host.InvalidateAllWindows()
}

func (r *Controller) remoteDesktopToggleHDR() {
	st := r.remoteDesktopState()
	st.avDisplay.hdrEnabled = !st.avDisplay.hdrEnabled
	if st.avDisplay.hdrEnabled {
		st.avDisplay.chroma444Enabled = false
	}
	if st.targetValid() && st.client != nil && st.target.Kind == "display" {
		r.startRemoteDesktopTarget(st.target, false)
		return
	}
	r.host.InvalidateAllWindows()
}

func (r *Controller) remoteDesktopToggleChroma444() {
	st := r.remoteDesktopState()
	st.avDisplay.chroma444Enabled = !st.avDisplay.chroma444Enabled
	if st.avDisplay.chroma444Enabled {
		st.avDisplay.hdrEnabled = false
	}
	if st.targetValid() && st.client != nil && st.target.Kind == "display" {
		r.startRemoteDesktopTarget(st.target, false)
		return
	}
	r.host.InvalidateAllWindows()
}

func remoteDesktopEffectiveCursorScale(scale float64) float64 {
	if scale <= 0 {
		return 1.0
	}
	if scale < 0.75 {
		return 0.75
	}
	if scale > 2.5 {
		return 2.5
	}
	return scale
}

func (r *Controller) remoteDesktopSetCursorScale(scale float64) {
	st := r.remoteDesktopState()
	st.cursorClip.cursorScale = remoteDesktopEffectiveCursorScale(scale)
	r.syncRemoteDesktopNativeInteraction()
	r.host.InvalidateAllWindows()
}

func (r *Controller) remoteDesktopStartPiP() {
	st := r.remoteDesktopState()
	if st.svc == nil || st.phase != remoteDesktopStreaming {
		return
	}
	st.avDisplay.pipArmed = true
	_ = st.svc.SetPiPEnabled(true)
	_ = st.svc.StartPiP()
	r.host.InvalidateAllWindows()
}
