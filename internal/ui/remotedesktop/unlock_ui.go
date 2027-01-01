package remotedesktop

import (
	"context"
	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
	"runtime"
	"strconv"
	"strings"
	"time"
)

func (r *Controller) remoteDesktopInputZoom(st *remoteDesktopState, ev ui.InputEvent, view ui.Rect, zoom float64) bool {
	if view.W <= 0 || view.H <= 0 || ev.Scale <= 0 {
		return false
	}
	nextZoom := zoom * float64(ev.Scale)
	if nextZoom < 1 {
		nextZoom = 1
	} else if nextZoom > 4 {
		nextZoom = 4
	}
	cx, cy := float64(view.W)/2, float64(view.H)/2
	relX, relY := (float64(ev.X)-cx)/float64(view.W), (float64(ev.Y)-cy)/float64(view.H)
	ratio := nextZoom / zoom
	r.remoteDesktopSetViewport(nextZoom, relX-(relX-st.softKB.panX)*ratio, relY-(relY-st.softKB.panY)*ratio)
	r.host.InvalidateAllWindows()
	return true
}

func (r *Controller) remoteDesktopInputPointerDown(st *remoteDesktopState, ev ui.InputEvent, view ui.Rect, zoom float64) bool {
	if st.leaseID == "" || st.target.Kind != "display" {
		return false
	}
	displayID := st.target.DisplayID
	if st.cursorClip.trackpadMode {
		st.leaseInput.pressActive = true
		st.leaseInput.pressTouch = true
		st.leaseInput.pressX, st.leaseInput.pressY = ev.X, ev.Y
		st.leaseInput.lastDragX, st.leaseInput.lastDragY = ev.X, ev.Y
		st.leaseInput.pressAt = ev.Time
		st.leaseInput.pressDragged = false
		if !ev.Time.IsZero() && !st.leaseInput.lastTapAt.IsZero() && ev.Time.Sub(st.leaseInput.lastTapAt) <= 300*time.Millisecond {
			st.leaseInput.trackpadDrag = true
			st.leaseInput.lastClickAt = time.Now()
			r.sendRemoteDesktopInput([]kongproto.RemoteHostInputEvent{{
				Kind: "mouse_down", DisplayID: displayID,
				X: st.cursorClip.cursorNX, Y: st.cursorClip.cursorNY, Button: "left", Clicks: 1,
				Modifiers: remoteDesktopEventModifiers(st, ev.Mods),
			}})
			r.host.InvalidateAllWindows()
		}
		return true
	}
	if ev.Button < 0 || ev.Button > 2 {
		return false
	}
	var x, y float64
	if runtime.GOOS == "windows" && st.viewportHUD.pointerLocked {
		x, y = st.cursorClip.cursorNX, st.cursorClip.cursorNY
	} else {
		var ok bool
		x, y, ok = remoteDesktopNormalizedPointWithViewport(ev.X, ev.Y, rdViewportTransform{view: view, frameW: st.decoder.frameW, frameH: st.decoder.frameH, zoom: zoom, panX: st.softKB.panX, panY: st.softKB.panY})
		if !ok {
			return false
		}
	}
	btn := remoteDesktopButtonName(ev.Button)
	clicks := max(1, ev.Clicks)
	st.leaseInput.pressActive = true
	st.leaseInput.pressButton = btn
	st.leaseInput.pressClicks = clicks
	st.leaseInput.pressTouch = ev.Pointer == ui.PointerTouch
	st.leaseInput.pressX, st.leaseInput.pressY = ev.X, ev.Y
	st.leaseInput.lastDragX, st.leaseInput.lastDragY = ev.X, ev.Y
	st.leaseInput.pressNX, st.leaseInput.pressNY = x, y
	st.cursorClip.cursorNX, st.cursorClip.cursorNY = x, y
	st.leaseInput.pressAt = ev.Time
	st.leaseInput.pressDragged = false
	if !st.leaseInput.pressTouch {
		r.sendRemoteDesktopInput([]kongproto.RemoteHostInputEvent{{
			Kind: "mouse_down", DisplayID: displayID, X: x, Y: y, Button: btn, Clicks: clicks,
			Modifiers: remoteDesktopEventModifiers(st, ev.Mods),
		}})
	}
	return true
}

func (r *Controller) remoteDesktopInputPointerMove(st *remoteDesktopState, ev ui.InputEvent, view ui.Rect, zoom float64) bool {
	if st.leaseID == "" || st.target.Kind != "display" {
		return false
	}
	displayID := st.target.DisplayID
	if st.cursorClip.trackpadMode {
		if !st.leaseInput.pressActive {
			return false
		}
		dx, dy := float64(ev.X-st.leaseInput.lastDragX), float64(ev.Y-st.leaseInput.lastDragY)
		st.leaseInput.lastDragX, st.leaseInput.lastDragY = ev.X, ev.Y
		if !st.leaseInput.pressDragged && (kit.AbsF(ev.X-st.leaseInput.pressX) > remoteDesktopPressSlop || kit.AbsF(ev.Y-st.leaseInput.pressY) > remoteDesktopPressSlop) {
			st.leaseInput.pressDragged = true
		}
		if !st.leaseInput.pressDragged || view.W <= 0 || view.H <= 0 {
			return true
		}
		speed := kit.AbsF(float32(dx)) + kit.AbsF(float32(dy))
		gain := 1.25
		if speed > 14 {
			gain = 1.95
		} else if speed > 6 {
			gain = 1.55
		}
		accel := gain / zoom
		st.cursorClip.cursorNX = remoteDesktopClamp01(st.cursorClip.cursorNX + (dx/float64(view.W))*accel)
		st.cursorClip.cursorNY = remoteDesktopClamp01(st.cursorClip.cursorNY + (dy/float64(view.H))*accel)
		r.sendRemoteDesktopInput([]kongproto.RemoteHostInputEvent{{
			Kind: "mouse_move", DisplayID: displayID, X: st.cursorClip.cursorNX, Y: st.cursorClip.cursorNY,
			Modifiers: remoteDesktopEventModifiers(st, ev.Mods),
		}})
		r.host.InvalidateAllWindows()
		return true
	}
	if r.remoteDesktopHandleLockedPointerMove(st, ev, view, zoom) {
		return true
	}
	if !st.leaseInput.pressActive {
		if ev.Pointer == ui.PointerTouch {
			return false
		}
		now := time.Now()
		if now.Sub(st.cursorClip.lastHoverAt) < 8*time.Millisecond {
			return true
		}
		x, y, ok := remoteDesktopNormalizedPointWithViewport(ev.X, ev.Y, rdViewportTransform{view: view, frameW: st.decoder.frameW, frameH: st.decoder.frameH, zoom: zoom, panX: st.softKB.panX, panY: st.softKB.panY})
		if !ok {
			return false
		}
		st.cursorClip.lastHoverAt = now
		st.cursorClip.cursorNX, st.cursorClip.cursorNY = x, y
		r.sendRemoteDesktopInput([]kongproto.RemoteHostInputEvent{{
			Kind: "mouse_move", DisplayID: displayID, X: x, Y: y,
			Modifiers: remoteDesktopEventModifiers(st, ev.Mods),
		}})
		return true
	}
	if st.leaseInput.pressTouch {
		deltaX, deltaY := ev.X-st.leaseInput.pressX, ev.Y-st.leaseInput.pressY
		stepDX, stepDY := float64(ev.X-st.leaseInput.lastDragX), float64(ev.Y-st.leaseInput.lastDragY)
		st.leaseInput.lastDragX, st.leaseInput.lastDragY = ev.X, ev.Y
		isAppTouch := r.remoteDesktopIsAppMode(st) && !st.cursorClip.trackpadMode
		if !st.leaseInput.pressDragged && (kit.AbsF(deltaX) > remoteDesktopPressSlop || kit.AbsF(deltaY) > remoteDesktopPressSlop) {
			st.leaseInput.pressDragged = true
			heldLong := !ev.Time.IsZero() && !st.leaseInput.pressAt.IsZero() && ev.Time.Sub(st.leaseInput.pressAt) >= 500*time.Millisecond
			if isAppTouch && !heldLong {
				st.appStage.pressAppScroll = true
				r.sendRemoteDesktopInput([]kongproto.RemoteHostInputEvent{
					{Kind: "scroll", DisplayID: displayID, X: st.leaseInput.pressNX, Y: st.leaseInput.pressNY, DeltaX: 0, DeltaY: 0, Precise: true, ScrollPhase: "began"},
					{Kind: "scroll", DisplayID: displayID, X: st.leaseInput.pressNX, Y: st.leaseInput.pressNY, DeltaX: stepDX, DeltaY: stepDY, Precise: true, ScrollPhase: "changed"},
				})
				return true
			}
			st.appStage.pressAppScroll = false
			r.sendRemoteDesktopInput([]kongproto.RemoteHostInputEvent{{
				Kind: "mouse_down", DisplayID: displayID, X: st.leaseInput.pressNX, Y: st.leaseInput.pressNY,
				Button: "left", Clicks: 1, Modifiers: remoteDesktopEventModifiers(st, ev.Mods),
			}})
		}
		if st.leaseInput.pressDragged {
			if st.appStage.pressAppScroll {
				if stepDX != 0 || stepDY != 0 {
					r.sendRemoteDesktopInput([]kongproto.RemoteHostInputEvent{{
						Kind: "scroll", DisplayID: displayID, X: st.leaseInput.pressNX, Y: st.leaseInput.pressNY,
						DeltaX: stepDX, DeltaY: stepDY, Precise: true, ScrollPhase: "changed",
					}})
				}
				return true
			}
			vp := rdViewportTransform{view: view, frameW: st.decoder.frameW, frameH: st.decoder.frameH, zoom: zoom, panX: st.softKB.panX, panY: st.softKB.panY}
			if x, y, ok := remoteDesktopNormalizedPointClamped(ev.X, ev.Y, vp); ok {
				st.cursorClip.cursorNX, st.cursorClip.cursorNY = x, y
				r.sendRemoteDesktopInput([]kongproto.RemoteHostInputEvent{{
					Kind: "mouse_move", DisplayID: displayID, X: x, Y: y,
					Modifiers: remoteDesktopEventModifiers(st, ev.Mods),
				}})
			}
		}
		return true
	}
	vp := rdViewportTransform{view: view, frameW: st.decoder.frameW, frameH: st.decoder.frameH, zoom: zoom, panX: st.softKB.panX, panY: st.softKB.panY}
	if x, y, ok := remoteDesktopNormalizedPointClamped(ev.X, ev.Y, vp); ok {
		st.cursorClip.cursorNX, st.cursorClip.cursorNY = x, y
		r.sendRemoteDesktopInput([]kongproto.RemoteHostInputEvent{{
			Kind: "mouse_move", DisplayID: displayID, X: x, Y: y,
			Modifiers: remoteDesktopEventModifiers(st, ev.Mods),
		}})
	}
	return true
}

func (r *Controller) remoteDesktopInputPointerUp(st *remoteDesktopState, ev ui.InputEvent, view ui.Rect, zoom float64) bool {
	if st.leaseID == "" || !st.leaseInput.pressActive {
		return false
	}
	displayID := st.target.DisplayID
	st.leaseInput.pressActive = false
	if st.cursorClip.trackpadMode {
		if st.leaseInput.trackpadDrag {
			st.leaseInput.trackpadDrag = false
			r.sendRemoteDesktopInput([]kongproto.RemoteHostInputEvent{{
				Kind: "mouse_up", DisplayID: displayID, X: st.cursorClip.cursorNX, Y: st.cursorClip.cursorNY,
				Button: "left", Clicks: 1, Modifiers: remoteDesktopEventModifiers(st, ev.Mods),
			}})
			return true
		}
		if st.leaseInput.pressDragged {
			st.leaseInput.pressDragged = false
			return true
		}
		button := "left"
		if !ev.Time.IsZero() && ev.Time.Sub(st.leaseInput.pressAt) >= remoteDesktopLongPress {
			button = "right"
		}
		st.leaseInput.lastTapAt = ev.Time
		st.leaseInput.lastClickAt = time.Now()
		r.sendRemoteDesktopInput([]kongproto.RemoteHostInputEvent{
			{Kind: "mouse_down", DisplayID: displayID, X: st.cursorClip.cursorNX, Y: st.cursorClip.cursorNY, Button: button, Clicks: 1, Modifiers: remoteDesktopEventModifiers(st, ev.Mods)},
			{Kind: "mouse_up", DisplayID: displayID, X: st.cursorClip.cursorNX, Y: st.cursorClip.cursorNY, Button: button, Clicks: 1, Modifiers: remoteDesktopEventModifiers(st, ev.Mods)},
		})
		r.host.InvalidateAllWindows()
		return true
	}
	vp := rdViewportTransform{view: view, frameW: st.decoder.frameW, frameH: st.decoder.frameH, zoom: zoom, panX: st.softKB.panX, panY: st.softKB.panY}
	if !st.leaseInput.pressTouch {
		x, y := st.leaseInput.pressNX, st.leaseInput.pressNY
		if runtime.GOOS == "windows" && st.viewportHUD.pointerLocked {
			x, y = st.cursorClip.cursorNX, st.cursorClip.cursorNY
		} else if px, py, ok := remoteDesktopNormalizedPointClamped(ev.X, ev.Y, vp); ok {
			x, y = px, py
		}
		btn := kit.FirstNonEmptyString(st.leaseInput.pressButton, "left")
		clicks := max(1, st.leaseInput.pressClicks)
		r.sendRemoteDesktopInput([]kongproto.RemoteHostInputEvent{{
			Kind: "mouse_up", DisplayID: displayID, X: x, Y: y, Button: btn, Clicks: clicks,
			Modifiers: remoteDesktopEventModifiers(st, ev.Mods),
		}})
		return true
	}
	if st.leaseInput.pressDragged {
		st.leaseInput.pressDragged = false
		if st.appStage.pressAppScroll {
			st.appStage.pressAppScroll = false
			r.sendRemoteDesktopInput([]kongproto.RemoteHostInputEvent{{
				Kind: "scroll", DisplayID: displayID, X: st.leaseInput.pressNX, Y: st.leaseInput.pressNY,
				DeltaX: 0, DeltaY: 0, Precise: true, ScrollPhase: "ended",
			}})
			return true
		}
		x, y := st.leaseInput.pressNX, st.leaseInput.pressNY
		if px, py, ok := remoteDesktopNormalizedPointClamped(ev.X, ev.Y, vp); ok {
			x, y = px, py
		}
		r.sendRemoteDesktopInput([]kongproto.RemoteHostInputEvent{{
			Kind: "mouse_up", DisplayID: displayID, X: x, Y: y, Button: "left", Clicks: 1,
			Modifiers: remoteDesktopEventModifiers(st, ev.Mods),
		}})
		return true
	}
	button := "left"
	longThreshold := remoteDesktopLongPress
	if r.remoteDesktopIsAppMode(st) && !st.cursorClip.trackpadMode {
		longThreshold = 500 * time.Millisecond
	}
	if !ev.Time.IsZero() && ev.Time.Sub(st.leaseInput.pressAt) >= longThreshold {
		button = "right"
	}
	clicks := st.leaseInput.pressClicks
	if clicks < 1 || button == "right" {
		clicks = 1
	}
	r.sendRemoteDesktopInput([]kongproto.RemoteHostInputEvent{
		{Kind: "mouse_down", DisplayID: displayID, X: st.leaseInput.pressNX, Y: st.leaseInput.pressNY, Button: button, Clicks: clicks, Modifiers: remoteDesktopEventModifiers(st, ev.Mods)},
		{Kind: "mouse_up", DisplayID: displayID, X: st.leaseInput.pressNX, Y: st.leaseInput.pressNY, Button: button, Clicks: clicks, Modifiers: remoteDesktopEventModifiers(st, ev.Mods)},
	})
	return true
}

func (r *Controller) remoteDesktopInputScrollOrKey(st *remoteDesktopState, ev ui.InputEvent, view ui.Rect, zoom float64) bool {
	controlling := st.leaseID != ""
	displayID := st.target.DisplayID
	switch ev.Kind {
	case ui.InputScroll:
		if !controlling || st.target.Kind != "display" {
			if zoom > 1.01 && view.W > 0 && view.H > 0 {
				r.remoteDesktopSetViewport(zoom, st.softKB.panX+float64(ev.DX)/float64(view.W), st.softKB.panY+float64(ev.DY)/float64(view.H))
				r.host.InvalidateAllWindows()
				return true
			}
			return false
		}
		var x, y float64
		if st.cursorClip.trackpadMode || (runtime.GOOS == "windows" && st.viewportHUD.pointerLocked) {
			x, y = st.cursorClip.cursorNX, st.cursorClip.cursorNY
		} else {
			var ok bool
			x, y, ok = remoteDesktopNormalizedPointWithViewport(ev.X, ev.Y, rdViewportTransform{view: view, frameW: st.decoder.frameW, frameH: st.decoder.frameH, zoom: zoom, panX: st.softKB.panX, panY: st.softKB.panY})
			if !ok {
				return false
			}
		}
		scale := float64(10)
		if !ev.Precise {
			scale = 40
		}
		r.sendRemoteDesktopInput([]kongproto.RemoteHostInputEvent{{
			Kind: "scroll", DisplayID: displayID, X: x, Y: y,
			DeltaX: float64(ev.DX) * scale, DeltaY: float64(ev.DY) * scale,
			Precise: ev.Precise, Modifiers: remoteDesktopEventModifiers(st, ev.Mods),
		}})
		return true
	case ui.InputText:
		if !controlling || st.target.Kind != "display" || remoteDesktopIsControlText(ev.Text) {
			return false
		}
		if ev.Mods&(ui.Super|ui.Ctrl|ui.Alt) != 0 || st.softKB.modifiers["cmd"] || st.softKB.modifiers["ctrl"] || st.softKB.modifiers["alt"] {
			return false
		}
		r.sendRemoteDesktopInput([]kongproto.RemoteHostInputEvent{{Kind: "text", DisplayID: displayID, Text: ev.Text}})
		r.remoteDesktopConsumeStickyModifiers()
		return true
	case ui.InputKeyDown, ui.InputKeyUp:
		if !controlling || st.target.Kind != "display" {
			return false
		}
		if ev.Kind == ui.InputKeyDown && runtime.GOOS == "windows" && st.viewportHUD.pointerLocked && ev.Mods&(ui.Ctrl|ui.Alt) == (ui.Ctrl|ui.Alt) {
			st.viewportHUD.pointerLockDesired = false
			r.releaseRemoteDesktopPointerLock()
			r.host.InvalidateAllWindows()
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
		hasPrimary := remoteDesktopHasPrimaryClipboardMod(st.status.Platform, mods)
		if ev.Kind == ui.InputKeyDown && hasPrimary && name == "v" && !st.cursorClip.clipboardSyncDisabled {
			r.remoteDesktopSyncClipboardToHost()
		}
		kind := "key_down"
		if ev.Kind == ui.InputKeyUp {
			kind = "key_up"
		}
		r.sendRemoteDesktopInput([]kongproto.RemoteHostInputEvent{{Kind: kind, DisplayID: displayID, Key: name, Modifiers: mods}})
		if ev.Kind == ui.InputKeyUp && hasPrimary && (name == "c" || name == "x") && !st.cursorClip.clipboardSyncDisabled {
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
	return false
}

func (r *Controller) remoteDesktopInput(ev ui.InputEvent, view ui.Rect) bool {
	st := r.remoteDesktopState()
	if st.phase != remoteDesktopStreaming || (st.stream == nil && !st.isAppleShare()) {
		return false
	}
	zoom := max(1.0, st.zoom)
	if ev.Kind != ui.InputZoom {
		if handled, res := r.remoteDesktopHandleZoomModeInput(st, ev, view, zoom); handled {
			return res
		}
	}
	switch ev.Kind {
	case ui.InputZoom:
		return r.remoteDesktopInputZoom(st, ev, view, zoom)
	case ui.InputPointerDown:
		return r.remoteDesktopInputPointerDown(st, ev, view, zoom)
	case ui.InputPointerMove:
		return r.remoteDesktopInputPointerMove(st, ev, view, zoom)
	case ui.InputPointerUp:
		return r.remoteDesktopInputPointerUp(st, ev, view, zoom)
	default:
		return r.remoteDesktopInputScrollOrKey(st, ev, view, zoom)
	}
}

func itoa(v uint64) string {
	return strconv.FormatUint(v, 10)
}

// ---------------------------------------------------------------------------
// UU-Aligned Lock Screen Auto-Unlock, On-Screen Unlock Modal & Security Menu
// ---------------------------------------------------------------------------

func (r *Controller) remoteDesktopOpenUnlockModal(mode string) {
	st := r.remoteDesktopState()
	if !st.open || st.client == nil {
		return
	}
	if mode == "" {
		mode = "unlock"
	}
	st.unlockUI.unlockModalMode = mode
	st.unlockUI.unlockModalOpen = true
	r.closeMobileSoftKeyboard(nil, st)
	st.unlockUI.unlockModalSave = true
	st.unlockUI.unlockPassDraft = ""
	st.unlockUI.unlockErr = ""
	r.syncRemoteDesktopNativeInteraction()
	r.host.InvalidateAllWindows()
}

// unlockFailureText says why the host stayed locked. detail is the host's
// RemoteHostUnlockResult.Detail, or the error that kept its answer from us.
func (r *Controller) unlockFailureText(detail string) string {
	key := "remoteHostUnlockFailedReason"
	switch detail {
	case "":
		key = "remoteHostUnlockFailed"
	case kongproto.RemoteHostUnlockNoPassword:
		key = "remoteHostUnlockNoPassword"
	case kongproto.RemoteHostUnlockRejected:
		key = "remoteHostUnlockRejected"
	case kongproto.RemoteHostUnlockStillLocked:
		key = "remoteHostUnlockStillLocked"
	}
	return locales.Catalog.Format(r.host.EffectiveLocale(nil), key, map[string]any{"reason": detail})
}

// unlockByItself opens a locked computer with the password it keeps, when the
// picture begins or is back. A covered computer locks after its viewer left.
func (r *Controller) unlockByItself(st *remoteDesktopState) {
	if !st.status.ScreenLocked || !st.status.AutoUnlockEnabled || !st.status.AutoUnlockPasswordSet ||
		st.unlockUI.stayLocked || st.unlockUI.autoUnlocking {
		return
	}
	st.unlockUI.autoUnlocking = true
	go r.remoteDesktopAutoUnlockAsync(st.gen, st.client, r.coversOnUnlock(st))
}

func (r *Controller) remoteDesktopAutoUnlockAsync(gen uint64, client *kongrpc.Client, cover bool) {
	ctx := context.Background()
	var res kongproto.RemoteHostUnlockResult
	err := client.Call(ctx, "remotehost.unlock", kongproto.RemoteHostUnlockRequest{Cover: cover}, &res)
	if err == nil && res.Unlocked {
		r.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			st.unlockUI.autoUnlocking = false
			st.status.ScreenLocked = false
			st.unlockUI.unlockErr = ""
		})
		r.refreshStatusAfterUnlock(gen, client, true)
		return
	}
	var status kongproto.RemoteHostStatus
	sErr := client.Call(ctx, "remotehost.status", map[string]any{}, &status)
	r.remoteDesktopApply(gen, func(st *remoteDesktopState) {
		st.unlockUI.autoUnlocking = false
		if sErr == nil {
			st.status = status
		}
		// Auto-unlock failed: say why, and prompt right over the remote screen
		// for the Mac login password.
		if st.status.ScreenLocked && st.status.RemoteDesktopControl {
			st.unlockUI.unlockModalMode = "unlock"
			st.unlockUI.unlockModalSave = true
			st.unlockUI.unlockModalOpen = true
			r.closeMobileSoftKeyboard(nil, st)
			st.unlockUI.unlockPassDraft = ""
			detail := res.Detail
			if err != nil {
				detail = err.Error()
			}
			st.unlockUI.unlockErr = r.unlockFailureText(detail)
			r.syncRemoteDesktopNativeInteraction()
		}
	})
}

// refreshStatusAfterUnlock asks for the whole status once the computer said
// whether it unlocked.
func (r *Controller) refreshStatusAfterUnlock(gen uint64, client *kongrpc.Client, unlocked bool) {
	var status kongproto.RemoteHostStatus
	if err := client.Call(context.Background(), "remotehost.status", map[string]any{}, &status); err != nil {
		return
	}
	if unlocked {
		status.ScreenLocked = false
	}
	r.remoteDesktopApply(gen, func(st *remoteDesktopState) {
		st.status = status
		r.askPrivacy(st, "remotehost.privacy.status", map[string]any{}, nil) // it may have covered its screen
	})
}

func (r *Controller) remoteDesktopSubmitUnlockModal() {
	st := r.remoteDesktopState()
	if !st.open || st.client == nil || st.unlockUI.unlockBusy || st.unlockUI.unlockPassDraft == "" {
		return
	}
	gen := st.gen
	client := st.client
	mode := st.unlockUI.unlockModalMode
	pw := st.unlockUI.unlockPassDraft
	save := st.unlockUI.unlockModalSave
	cover := r.coversOnUnlock(st)
	st.unlockUI.unlockBusy = true
	st.unlockUI.unlockErr = ""
	r.host.InvalidateAllWindows()
	go func() {
		ctx := context.Background()
		if mode == "configure" {
			on := true
			var status kongproto.RemoteHostStatus
			err := client.Call(ctx, "remotehost.unlock.configure", kongproto.RemoteHostUnlockConfig{
				AutoUnlockEnabled: &on,
				Password:          &pw,
			}, &status)
			r.remoteDesktopApply(gen, func(st *remoteDesktopState) {
				st.unlockUI.unlockBusy = false
				if err != nil {
					st.unlockUI.unlockErr = err.Error()
					return
				}
				st.status = status
				st.unlockUI.unlockModalOpen = false
				st.unlockUI.unlockPassDraft = ""
				st.unlockUI.unlockErr = ""
				r.syncRemoteDesktopNativeInteraction()
			})
			return
		}
		var res kongproto.RemoteHostUnlockResult
		err := client.Call(ctx, "remotehost.unlock", kongproto.RemoteHostUnlockRequest{
			Password: pw,
			Save:     save,
			Cover:    cover,
		}, &res)
		r.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			st.unlockUI.unlockBusy = false
			if err != nil || !res.Unlocked {
				detail := res.Detail
				if err != nil {
					detail = err.Error()
				}
				st.unlockUI.unlockErr = r.unlockFailureText(detail)
				return
			}
			st.status.ScreenLocked = false
			st.unlockUI.stayLocked = false
			st.unlockUI.unlockModalOpen = false
			st.unlockUI.unlockPassDraft = ""
			st.unlockUI.unlockErr = ""
			r.syncRemoteDesktopNativeInteraction()
		})
		r.refreshStatusAfterUnlock(gen, client, err == nil && res.Unlocked)
	}()
}

func (r *Controller) remoteDesktopToggleHostSecurity(cfg kongproto.RemoteHostUnlockConfig) {
	st := r.remoteDesktopState()
	if !st.open || st.client == nil || st.unlockUI.unlockBusy {
		return
	}
	gen := st.gen
	client := st.client
	st.unlockUI.unlockBusy = true
	r.host.InvalidateAllWindows()
	go func() {
		ctx := context.Background()
		var status kongproto.RemoteHostStatus
		err := client.Call(ctx, "remotehost.unlock.configure", cfg, &status)
		r.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			st.unlockUI.unlockBusy = false
			if err == nil {
				st.status = status
				if cfg.ClearPassword {
					st.unlockUI.unlockModalOpen = false
					st.unlockUI.unlockPassDraft = ""
					r.syncRemoteDesktopNativeInteraction()
				}
			}
		})
	}()
}

func (r *Controller) remoteDesktopLockScreen() {
	st := r.remoteDesktopState()
	if !st.open || st.client == nil {
		return
	}
	gen := st.gen
	client := st.client
	isWindowsHost := strings.EqualFold(st.status.Platform, "windows")
	go func() {
		ctx := context.Background()
		if err := client.Call(ctx, "remotehost.lock", map[string]any{}, nil); err != nil {
			if isWindowsHost {
				return
			}
			// Fallback for older macOS servers without remotehost.lock.
			r.remoteDesktopApply(gen, func(st *remoteDesktopState) {
				r.remoteDesktopSendKeyTap("q", "ctrl", "cmd")
			})
			return
		}
		r.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			st.status.ScreenLocked = true
			st.unlockUI.stayLocked = true
			r.askPrivacy(st, "remotehost.privacy.status", map[string]any{}, nil) // the lock takes the cover's place
		})
	}()
}

// saysLocked reports whether the viewer reads that the computer is locked.
func (st *remoteDesktopState) saysLocked() bool {
	return (st.phase == remoteDesktopStreaming || st.phase == remoteDesktopReady) &&
		(st.status.ScreenLocked || st.unlockUI.autoUnlocking)
}

// rdLockBannerRoom is the room the lock's words take at the lower edge of the
// list of apps, which would otherwise lie over them.
const rdLockBannerRoom = float32(62)

// renderRDLockScreenBanner says that the computer is locked and offers to unlock
// it: over the picture inset from its upper edge, over the list of apps in the
// room kept at its lower edge.
func (r *Controller) renderRDLockScreenBanner(c *ui.Context, ch rdChromePalette, inset float32) {
	st := r.remoteDesktopState()
	if !st.saysLocked() {
		return
	}
	rhText := func(key string) string {
		return locales.Catalog.Format(r.host.EffectiveLocale(c), "remoteHost"+key, nil)
	}
	row := ui.Row(c.Key("rd-lock-banner-row")).Absolute().PassThrough().Left(12).Right(12).Justify(ui.Center)
	if r.remoteDesktopShouldShowAppLibrary(st) {
		row.Bottom(inset)
	} else {
		row.Top(inset)
	}
	row.Children(func() {
		ui.Row(c.Key("rd-lock-banner")).Height(38).Padding(0, 12, 0, 14).Gap(10).Radius(19).AlignItems(ui.Center).
			Background(ui.RGBA(20, 23, 32, 0.90)).Border(0.5, ui.RGBA(255, 255, 255, 0.18)).
			Shadow(0, 8, 24, 0, ui.RGBA(0, 0, 0, 0.55)).Children(func() {
			kit.RDLockIcon.StandardView(c, ch.amber).Shrink(0)
			if st.unlockUI.autoUnlocking {
				ui.Text(c, rhText("AutoUnlockingBanner")).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(ch.fgPrimary).SingleLine()
			} else {
				ui.Text(c, rhText("ScreenLockedBanner")).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(ch.fgPrimary).SingleLine()
				if st.status.RemoteDesktopControl && !strings.EqualFold(st.status.Platform, "windows") {
					btn := ui.ButtonBase(c.Key("rd-banner-unlock-btn")).Height(26).Padding(0, 12).Radius(13).Center().Shrink(0).
						Background(ch.accent).Label(rhText("UnlockNow"))
					btn.Children(func() {
						ui.Text(c, rhText("UnlockNow")).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(ui.Hex("#FFFFFF")).SingleLine()
					})
					btn.OnClick(func() {
						kit.PlayTouchHapticSelection(c)
						r.remoteDesktopOpenUnlockModal("unlock")
					})
				}
			}
		})
	})
}

func (r *Controller) renderRDUnlockModal(c *ui.Context, p kit.Palette, ch rdChromePalette, tx locales.Messages) {
	st := r.remoteDesktopState()
	if !st.unlockUI.unlockModalOpen {
		return
	}
	rhText := func(key string) string {
		return locales.Catalog.Format(r.host.EffectiveLocale(c), "remoteHost"+key, nil)
	}
	t := c.Theme()
	_, _, _, _, _, _, _, popupColor := kit.SettingsSurfacesFor(t)
	closeModal := func() {
		st.unlockUI.unlockModalOpen = false
		st.unlockUI.unlockPassDraft = ""
		st.unlockUI.unlockErr = ""
		r.syncRemoteDesktopNativeInteraction()
		r.host.InvalidateAllWindows()
	}

	kit.DialogBase(c.Key("rd-unlock-modal"), &st.unlockUI.unlockModalOpen, func(backdrop, panel ui.Element) {
		scrimAlpha := float32(.42)
		shadowAlpha := float32(.36)
		borderAlpha := float32(.16)
		if t.Dark {
			scrimAlpha = .62
			shadowAlpha = .58
			borderAlpha = .20
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		_, _, dismissed := r.host.BindAdaptiveDialog(c, backdrop, panel, AdaptiveDialogConfig{
			Key:           "rd-unlock-modal",
			MaxWidth:      400,
			BorderColor:   t.Text.Alpha(borderAlpha),
			DesktopRadius: 12,
			TopPad:        18,
			HorizPad:      18,
			BottomPad:     18,
			Open:          &st.unlockUI.unlockModalOpen,
			OnDismiss:     closeModal,
			BaseAlpha:     scrimAlpha,
		})
		panel.Background(popupColor).Shadow(0, 20, 52, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(14).Clip()
		if dismissed {
			return
		}
		btnH := r.host.TouchControlSize(c, 30)
		isConfig := st.unlockUI.unlockModalMode == "configure"
		title := rhText("UnlockModalTitle")
		desc := rhText("UnlockModalDesc")
		submitLabel := rhText("UnlockNow")
		if isConfig {
			title = rhText("AutoUnlockDialogTitle")
			desc = rhText("AutoUnlockDialogDesc")
			submitLabel = rhText("AutoUnlockConfirm")
			if st.status.AutoUnlockEnabled {
				title = rhText("UnlockPasswordEdit")
				submitLabel = rhText("UnlockPasswordSave")
			}
		}
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, closeModal)

			ui.Column(c).FillWidth().Gap(4).Shrink(0).Children(func() {
				ui.Text(c, title).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(p.Text)
				ui.Text(c, desc).FontSize(kit.FontLabel).TextColor(p.Muted)
			})

			ui.Column(c).FillWidth().Gap(5).Shrink(0).Children(func() {
				ui.Text(c, rhText("UnlockPassword")).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Text)
				kit.SettingsTextField(c, "rd-unlock-password-input", &st.unlockUI.unlockPassDraft, rhText("UnlockPassword"), rhText("UnlockPasswordPlaceholder"), 0).
					FillWidth().Password().AutoFocus().
					OnSubmit(r.remoteDesktopSubmitUnlockModal)
			})

			if !isConfig {
				remember := st.unlockUI.unlockModalSave
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
					ui.Text(c, rhText("UnlockRemember")).Grow(1).FontSize(kit.FontLabel).TextColor(p.Muted).SingleLine().Ellipsis("…")
					kit.SettingsSwitchKeyed(c.Key("rd-unlock-remember"), &remember).
						Disabled(st.unlockUI.unlockBusy).
						OnChange(func() {
							st.unlockUI.unlockModalSave = remember
							r.host.InvalidateAllWindows()
						})
				})
			}

			if st.unlockUI.unlockErr != "" {
				ui.Text(c, st.unlockUI.unlockErr).FontSize(kit.FontLabel).TextColor(ch.danger).Selectable()
			}

			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
				if isConfig && st.status.AutoUnlockPasswordSet {
					kit.SettingsButton(c, "rd-unlock-clear", p, rhText("UnlockPasswordClear")).
						MinHeight(btnH).
						Disabled(st.unlockUI.unlockBusy).
						OnClick(func() {
							off := false
							r.remoteDesktopToggleHostSecurity(kongproto.RemoteHostUnlockConfig{
								AutoUnlockEnabled: &off,
								ClearPassword:     true,
							})
						})
				}
				ui.Spacer(c)
				kit.SettingsButton(c, "rd-unlock-cancel", p, rhText("UnlockPasswordCancel")).
					MinHeight(btnH).
					Disabled(st.unlockUI.unlockBusy).
					OnClick(closeModal)
				kit.SettingsPrimaryButton(c, "rd-unlock-submit", p, submitLabel).
					MinHeight(btnH).
					Disabled(st.unlockUI.unlockBusy || st.unlockUI.unlockPassDraft == "").
					OnClick(r.remoteDesktopSubmitUnlockModal)
			})
		})
	})
}
