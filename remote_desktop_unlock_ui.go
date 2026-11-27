package main

import (
	"context"
	"github.com/egoist/mygo/ui"
	"kong/internal/kongd"
	"kong/locales"
	"runtime"
	"strconv"
	"strings"
	"time"
)

func (a *app) remoteDesktopInput(ev ui.InputEvent, view ui.Rect) bool {
	st := a.remoteDesktopState()
	if st.phase != remoteDesktopStreaming || st.stream == nil {
		return false
	}
	controlling := st.leaseID != ""
	displayID := st.target.DisplayID
	zoom := st.zoom
	if zoom < 1 {
		zoom = 1
	}
	if ev.Kind != ui.InputZoom {
		if handled, res := a.remoteDesktopHandleZoomModeInput(st, ev, view, zoom); handled {
			return res
		}
	}

	switch ev.Kind {
	case ui.InputZoom:
		if view.W <= 0 || view.H <= 0 || ev.Scale <= 0 {
			return false
		}
		nextZoom := zoom * float64(ev.Scale)
		if nextZoom < 1 {
			nextZoom = 1
		} else if nextZoom > 4 {
			nextZoom = 4
		}
		cx := float64(view.W) / 2
		cy := float64(view.H) / 2
		relX := (float64(ev.X) - cx) / float64(view.W)
		relY := (float64(ev.Y) - cy) / float64(view.H)
		ratio := nextZoom / zoom
		nextPanX := relX - (relX-st.softKB.panX)*ratio
		nextPanY := relY - (relY-st.softKB.panY)*ratio
		a.remoteDesktopSetViewport(nextZoom, nextPanX, nextPanY)
		a.invalidateAllWindows()
		return true

	case ui.InputPointerDown:
		if !controlling || st.target.Kind != "display" {
			return false
		}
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
				a.sendRemoteDesktopInput([]kongd.RemoteHostInputEvent{{
					Kind: "mouse_down", DisplayID: displayID,
					X: st.cursorClip.cursorNX, Y: st.cursorClip.cursorNY, Button: "left", Clicks: 1,
					Modifiers: remoteDesktopEventModifiers(st, ev.Mods),
				}})
				a.invalidateAllWindows()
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
			x, y, ok = remoteDesktopNormalizedPointWithViewport(ev.X, ev.Y, view, st.decoder.frameW, st.decoder.frameH, zoom, st.softKB.panX, st.softKB.panY)
			if !ok {
				return false
			}
		}
		btn := remoteDesktopButtonName(ev.Button)
		clicks := ev.Clicks
		if clicks < 1 {
			clicks = 1
		}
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
			a.sendRemoteDesktopInput([]kongd.RemoteHostInputEvent{{
				Kind: "mouse_down", DisplayID: displayID,
				X: x, Y: y, Button: btn, Clicks: clicks,
				Modifiers: remoteDesktopEventModifiers(st, ev.Mods),
			}})
		}
		return true

	case ui.InputPointerMove:
		if !controlling || st.target.Kind != "display" {
			return false
		}
		if st.cursorClip.trackpadMode {
			if !st.leaseInput.pressActive {
				return false
			}
			dx := float64(ev.X - st.leaseInput.lastDragX)
			dy := float64(ev.Y - st.leaseInput.lastDragY)
			st.leaseInput.lastDragX, st.leaseInput.lastDragY = ev.X, ev.Y
			if !st.leaseInput.pressDragged && (absF(ev.X-st.leaseInput.pressX) > remoteDesktopPressSlop || absF(ev.Y-st.leaseInput.pressY) > remoteDesktopPressSlop) {
				st.leaseInput.pressDragged = true
			}
			if !st.leaseInput.pressDragged || view.W <= 0 || view.H <= 0 {
				return true
			}
			// Gentle macOS-like acceleration curve so slow moves are pixel-accurate
			// and fast flicks cross the full Retina screen in one swipe.
			speed := absF(float32(dx)) + absF(float32(dy))
			gain := 1.25
			if speed > 14 {
				gain = 1.95
			} else if speed > 6 {
				gain = 1.55
			}
			accel := gain / zoom
			st.cursorClip.cursorNX = remoteDesktopClamp01(st.cursorClip.cursorNX + (dx/float64(view.W))*accel)
			st.cursorClip.cursorNY = remoteDesktopClamp01(st.cursorClip.cursorNY + (dy/float64(view.H))*accel)
			a.sendRemoteDesktopInput([]kongd.RemoteHostInputEvent{{
				Kind: "mouse_move", DisplayID: displayID,
				X: st.cursorClip.cursorNX, Y: st.cursorClip.cursorNY,
				Modifiers: remoteDesktopEventModifiers(st, ev.Mods),
			}})
			a.invalidateAllWindows()
			return true
		}
		if a.remoteDesktopHandleLockedPointerMove(st, ev, view, zoom) {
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
			x, y, ok := remoteDesktopNormalizedPointWithViewport(ev.X, ev.Y, view, st.decoder.frameW, st.decoder.frameH, zoom, st.softKB.panX, st.softKB.panY)
			if !ok {
				return false
			}
			st.cursorClip.lastHoverAt = now
			st.cursorClip.cursorNX, st.cursorClip.cursorNY = x, y
			a.sendRemoteDesktopInput([]kongd.RemoteHostInputEvent{{
				Kind: "mouse_move", DisplayID: displayID, X: x, Y: y,
				Modifiers: remoteDesktopEventModifiers(st, ev.Mods),
			}})
			return true
		}
		if st.leaseInput.pressTouch {
			deltaX := ev.X - st.leaseInput.pressX
			deltaY := ev.Y - st.leaseInput.pressY
			stepDX := float64(ev.X - st.leaseInput.lastDragX)
			stepDY := float64(ev.Y - st.leaseInput.lastDragY)
			st.leaseInput.lastDragX, st.leaseInput.lastDragY = ev.X, ev.Y
			isAppTouch := a.remoteDesktopIsAppMode(st) && !st.cursorClip.trackpadMode
			if !st.leaseInput.pressDragged && (absF(deltaX) > remoteDesktopPressSlop || absF(deltaY) > remoteDesktopPressSlop) {
				st.leaseInput.pressDragged = true
				heldLong := !ev.Time.IsZero() && !st.leaseInput.pressAt.IsZero() && ev.Time.Sub(st.leaseInput.pressAt) >= 500*time.Millisecond
				if isAppTouch && !heldLong {
					// Snug TouchTranslator fallback: single-finger swipe in App Mode scrolls
					// smoothly at touchdown origin; holding >=0.5s before dragging selects text.
					st.appStage.pressAppScroll = true
					a.sendRemoteDesktopInput([]kongd.RemoteHostInputEvent{
						{Kind: "scroll", DisplayID: displayID, X: st.leaseInput.pressNX, Y: st.leaseInput.pressNY, DeltaX: 0, DeltaY: 0, Precise: true, ScrollPhase: "began"},
						{Kind: "scroll", DisplayID: displayID, X: st.leaseInput.pressNX, Y: st.leaseInput.pressNY, DeltaX: stepDX, DeltaY: stepDY, Precise: true, ScrollPhase: "changed"},
					})
					return true
				}
				st.appStage.pressAppScroll = false
				a.sendRemoteDesktopInput([]kongd.RemoteHostInputEvent{{
					Kind: "mouse_down", DisplayID: displayID,
					X: st.leaseInput.pressNX, Y: st.leaseInput.pressNY, Button: "left", Clicks: 1,
					Modifiers: remoteDesktopEventModifiers(st, ev.Mods),
				}})
			}
			if st.leaseInput.pressDragged {
				if st.appStage.pressAppScroll {
					if stepDX != 0 || stepDY != 0 {
						a.sendRemoteDesktopInput([]kongd.RemoteHostInputEvent{{
							Kind: "scroll", DisplayID: displayID,
							X: st.leaseInput.pressNX, Y: st.leaseInput.pressNY,
							DeltaX: stepDX, DeltaY: stepDY,
							Precise: true, ScrollPhase: "changed",
						}})
					}
					return true
				}
				if x, y, ok := remoteDesktopNormalizedPointClamped(ev.X, ev.Y, view, st.decoder.frameW, st.decoder.frameH, zoom, st.softKB.panX, st.softKB.panY); ok {
					st.cursorClip.cursorNX, st.cursorClip.cursorNY = x, y
					a.sendRemoteDesktopInput([]kongd.RemoteHostInputEvent{{
						Kind: "mouse_move", DisplayID: displayID, X: x, Y: y,
						Modifiers: remoteDesktopEventModifiers(st, ev.Mods),
					}})
				}
			}
			return true
		}
		if x, y, ok := remoteDesktopNormalizedPointClamped(ev.X, ev.Y, view, st.decoder.frameW, st.decoder.frameH, zoom, st.softKB.panX, st.softKB.panY); ok {
			st.cursorClip.cursorNX, st.cursorClip.cursorNY = x, y
			a.sendRemoteDesktopInput([]kongd.RemoteHostInputEvent{{
				Kind: "mouse_move", DisplayID: displayID, X: x, Y: y,
				Modifiers: remoteDesktopEventModifiers(st, ev.Mods),
			}})
		}
		return true

	case ui.InputPointerUp:
		if !controlling || !st.leaseInput.pressActive {
			return false
		}
		st.leaseInput.pressActive = false
		if st.cursorClip.trackpadMode {
			if st.leaseInput.trackpadDrag {
				st.leaseInput.trackpadDrag = false
				a.sendRemoteDesktopInput([]kongd.RemoteHostInputEvent{{
					Kind: "mouse_up", DisplayID: displayID,
					X: st.cursorClip.cursorNX, Y: st.cursorClip.cursorNY, Button: "left", Clicks: 1,
					Modifiers: remoteDesktopEventModifiers(st, ev.Mods),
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
			a.sendRemoteDesktopInput([]kongd.RemoteHostInputEvent{
				{Kind: "mouse_down", DisplayID: displayID, X: st.cursorClip.cursorNX, Y: st.cursorClip.cursorNY, Button: button, Clicks: 1,
					Modifiers: remoteDesktopEventModifiers(st, ev.Mods)},
				{Kind: "mouse_up", DisplayID: displayID, X: st.cursorClip.cursorNX, Y: st.cursorClip.cursorNY, Button: button, Clicks: 1,
					Modifiers: remoteDesktopEventModifiers(st, ev.Mods)},
			})
			a.invalidateAllWindows()
			return true
		}
		if !st.leaseInput.pressTouch {
			x, y := st.leaseInput.pressNX, st.leaseInput.pressNY
			if runtime.GOOS == "windows" && st.viewportHUD.pointerLocked {
				x, y = st.cursorClip.cursorNX, st.cursorClip.cursorNY
			} else if px, py, ok := remoteDesktopNormalizedPointClamped(ev.X, ev.Y, view, st.decoder.frameW, st.decoder.frameH, zoom, st.softKB.panX, st.softKB.panY); ok {
				x, y = px, py
			}
			btn := st.leaseInput.pressButton
			if btn == "" {
				btn = "left"
			}
			clicks := st.leaseInput.pressClicks
			if clicks < 1 {
				clicks = 1
			}
			a.sendRemoteDesktopInput([]kongd.RemoteHostInputEvent{{
				Kind: "mouse_up", DisplayID: displayID, X: x, Y: y, Button: btn, Clicks: clicks,
				Modifiers: remoteDesktopEventModifiers(st, ev.Mods),
			}})
			return true
		}
		if st.leaseInput.pressDragged {
			st.leaseInput.pressDragged = false
			if st.appStage.pressAppScroll {
				st.appStage.pressAppScroll = false
				a.sendRemoteDesktopInput([]kongd.RemoteHostInputEvent{{
					Kind: "scroll", DisplayID: displayID,
					X: st.leaseInput.pressNX, Y: st.leaseInput.pressNY,
					DeltaX: 0, DeltaY: 0,
					Precise: true, ScrollPhase: "ended",
				}})
				return true
			}
			x, y := st.leaseInput.pressNX, st.leaseInput.pressNY
			if px, py, ok := remoteDesktopNormalizedPointClamped(ev.X, ev.Y, view, st.decoder.frameW, st.decoder.frameH, zoom, st.softKB.panX, st.softKB.panY); ok {
				x, y = px, py
			}
			a.sendRemoteDesktopInput([]kongd.RemoteHostInputEvent{{
				Kind: "mouse_up", DisplayID: displayID, X: x, Y: y, Button: "left", Clicks: 1,
				Modifiers: remoteDesktopEventModifiers(st, ev.Mods),
			}})
			return true
		}
		button := "left"
		longThreshold := remoteDesktopLongPress
		if a.remoteDesktopIsAppMode(st) && !st.cursorClip.trackpadMode {
			longThreshold = 500 * time.Millisecond
		}
		if !ev.Time.IsZero() && ev.Time.Sub(st.leaseInput.pressAt) >= longThreshold {
			button = "right"
		}
		clicks := st.leaseInput.pressClicks
		if clicks < 1 || button == "right" {
			clicks = 1
		}
		a.sendRemoteDesktopInput([]kongd.RemoteHostInputEvent{
			{Kind: "mouse_down", DisplayID: displayID, X: st.leaseInput.pressNX, Y: st.leaseInput.pressNY, Button: button, Clicks: clicks,
				Modifiers: remoteDesktopEventModifiers(st, ev.Mods)},
			{Kind: "mouse_up", DisplayID: displayID, X: st.leaseInput.pressNX, Y: st.leaseInput.pressNY, Button: button, Clicks: clicks,
				Modifiers: remoteDesktopEventModifiers(st, ev.Mods)},
		})
		return true

	case ui.InputScroll:
		if !controlling || st.target.Kind != "display" {
			if zoom > 1.01 && view.W > 0 && view.H > 0 {
				a.remoteDesktopSetViewport(zoom, st.softKB.panX+float64(ev.DX)/float64(view.W), st.softKB.panY+float64(ev.DY)/float64(view.H))
				a.invalidateAllWindows()
				return true
			}
			return false
		}
		var x, y float64
		if st.cursorClip.trackpadMode || (runtime.GOOS == "windows" && st.viewportHUD.pointerLocked) {
			x, y = st.cursorClip.cursorNX, st.cursorClip.cursorNY
		} else {
			var ok bool
			x, y, ok = remoteDesktopNormalizedPointWithViewport(ev.X, ev.Y, view, st.decoder.frameW, st.decoder.frameH, zoom, st.softKB.panX, st.softKB.panY)
			if !ok {
				return false
			}
		}
		scale := float64(10)
		if !ev.Precise {
			scale = 40
		}
		a.sendRemoteDesktopInput([]kongd.RemoteHostInputEvent{{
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
		a.sendRemoteDesktopInput([]kongd.RemoteHostInputEvent{{
			Kind: "text", DisplayID: displayID, Text: ev.Text,
		}})
		a.remoteDesktopConsumeStickyModifiers()
		return true

	case ui.InputKeyDown, ui.InputKeyUp:
		if !controlling || st.target.Kind != "display" {
			return false
		}
		if ev.Kind == ui.InputKeyDown && runtime.GOOS == "windows" && st.viewportHUD.pointerLocked && ev.Mods&(ui.Ctrl|ui.Alt) == (ui.Ctrl|ui.Alt) {
			st.viewportHUD.pointerLockDesired = false
			a.releaseRemoteDesktopPointerLock()
			a.invalidateAllWindows()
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
			a.remoteDesktopSyncClipboardToHost()
		}
		kind := "key_down"
		if ev.Kind == ui.InputKeyUp {
			kind = "key_up"
		}
		a.sendRemoteDesktopInput([]kongd.RemoteHostInputEvent{{
			Kind: kind, DisplayID: displayID, Key: name,
			Modifiers: mods,
		}})
		if ev.Kind == ui.InputKeyUp && hasPrimary && (name == "c" || name == "x") && !st.cursorClip.clipboardSyncDisabled {
			go func() {
				time.Sleep(150 * time.Millisecond)
				a.remoteDesktopPullClipboardFromHost()
			}()
		}
		return true
	}
	return false
}

func absF(v float32) float32 {
	if v < 0 {
		return -v
	}
	return v
}

func itoa(v uint64) string {
	return strconv.FormatUint(v, 10)
}

// ---------------------------------------------------------------------------
// UU-Aligned Lock Screen Auto-Unlock, On-Screen Unlock Modal & Security Menu
// ---------------------------------------------------------------------------

func (a *app) remoteDesktopOpenUnlockModal(mode string) {
	st := a.remoteDesktopState()
	if !st.open || st.client == nil {
		return
	}
	if mode == "" {
		mode = "unlock"
	}
	st.unlockUI.unlockModalMode = mode
	st.unlockUI.unlockModalOpen = true
	st.unlockUI.unlockModalSave = true
	st.unlockUI.unlockPassDraft = ""
	st.unlockUI.unlockErr = ""
	a.syncRemoteDesktopNativeInteraction()
	a.invalidateAllWindows()
}

func (a *app) remoteDesktopAutoUnlockAsync(gen uint64, client *kongd.Client) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var res kongd.RemoteHostUnlockResult
	_, err := client.Call(ctx, "remotehost.unlock", map[string]any{}, &res)
	var status kongd.RemoteHostStatus
	_, sErr := client.Call(ctx, "remotehost.status", map[string]any{}, &status)
	a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
		st.unlockUI.autoUnlocking = false
		if sErr == nil {
			st.status = status
		}
		if err == nil && res.Unlocked {
			st.status.ScreenLocked = false
			st.unlockUI.unlockErr = ""
			return
		}
		// Auto-unlock failed (e.g. password changed on the Mac): prompt user
		// right over the remote screen to enter/update the Mac login password.
		if st.status.ScreenLocked && st.status.RemoteDesktopControl {
			st.unlockUI.unlockModalMode = "unlock"
			st.unlockUI.unlockModalSave = true
			st.unlockUI.unlockModalOpen = true
			st.unlockUI.unlockPassDraft = ""
			st.unlockUI.unlockErr = locales.Catalog.Format(a.effectiveLocale(nil), "remoteHostUnlockFailedHint", nil)
			a.syncRemoteDesktopNativeInteraction()
		}
	})
}

func (a *app) remoteDesktopSubmitUnlockModal() {
	st := a.remoteDesktopState()
	if !st.open || st.client == nil || st.unlockUI.unlockBusy || st.unlockUI.unlockPassDraft == "" {
		return
	}
	gen := st.gen
	client := st.client
	mode := st.unlockUI.unlockModalMode
	pw := st.unlockUI.unlockPassDraft
	save := st.unlockUI.unlockModalSave
	st.unlockUI.unlockBusy = true
	st.unlockUI.unlockErr = ""
	a.invalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if mode == "configure" {
			on := true
			var status kongd.RemoteHostStatus
			_, err := client.Call(ctx, "remotehost.unlock.configure", kongd.RemoteHostUnlockConfig{
				AutoUnlockEnabled: &on,
				Password:          &pw,
			}, &status)
			a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
				st.unlockUI.unlockBusy = false
				if err != nil {
					st.unlockUI.unlockErr = err.Error()
					return
				}
				st.status = status
				st.unlockUI.unlockModalOpen = false
				st.unlockUI.unlockPassDraft = ""
				st.unlockUI.unlockErr = ""
				a.syncRemoteDesktopNativeInteraction()
			})
			return
		}
		var res kongd.RemoteHostUnlockResult
		_, err := client.Call(ctx, "remotehost.unlock", kongd.RemoteHostUnlockRequest{
			Password: pw,
			Save:     save,
		}, &res)
		var status kongd.RemoteHostStatus
		_, sErr := client.Call(ctx, "remotehost.status", map[string]any{}, &status)
		a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			st.unlockUI.unlockBusy = false
			if sErr == nil {
				st.status = status
			}
			if err != nil || !res.Unlocked {
				if err != nil {
					st.unlockUI.unlockErr = err.Error()
				} else {
					st.unlockUI.unlockErr = locales.Catalog.Format(a.effectiveLocale(nil), "remoteHostUnlockFailedHint", nil)
				}
				return
			}
			st.status.ScreenLocked = false
			st.unlockUI.unlockModalOpen = false
			st.unlockUI.unlockPassDraft = ""
			st.unlockUI.unlockErr = ""
			a.syncRemoteDesktopNativeInteraction()
		})
	}()
}

func (a *app) remoteDesktopToggleHostSecurity(cfg kongd.RemoteHostUnlockConfig) {
	st := a.remoteDesktopState()
	if !st.open || st.client == nil || st.unlockUI.unlockBusy {
		return
	}
	gen := st.gen
	client := st.client
	st.unlockUI.unlockBusy = true
	a.invalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var status kongd.RemoteHostStatus
		_, err := client.Call(ctx, "remotehost.unlock.configure", cfg, &status)
		a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			st.unlockUI.unlockBusy = false
			if err == nil {
				st.status = status
				if cfg.ClearPassword {
					st.unlockUI.unlockModalOpen = false
					st.unlockUI.unlockPassDraft = ""
					a.syncRemoteDesktopNativeInteraction()
				}
			}
		})
	}()
}

func (a *app) remoteDesktopLockScreen() {
	st := a.remoteDesktopState()
	if !st.open || st.client == nil {
		return
	}
	gen := st.gen
	client := st.client
	isWindowsHost := strings.EqualFold(st.status.Platform, "windows")
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := client.Call(ctx, "remotehost.lock", map[string]any{}, nil); err != nil {
			if isWindowsHost {
				return
			}
			// Fallback for older macOS servers without remotehost.lock.
			a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
				a.remoteDesktopSendKeyTap("q", "ctrl", "cmd")
			})
			return
		}
		a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			st.status.ScreenLocked = true
		})
	}()
}

func (a *app) renderRDLockScreenBanner(c *ui.Context, ch rdChromePalette, tx locales.Messages, topOffset float32) {
	st := a.remoteDesktopState()
	if st.phase != remoteDesktopStreaming && st.phase != remoteDesktopReady {
		return
	}
	if !st.status.ScreenLocked && !st.unlockUI.autoUnlocking {
		return
	}
	rhText := func(key string) string {
		return locales.Catalog.Format(a.effectiveLocale(c), "remoteHost"+key, nil)
	}
	ui.Row(c.Key("rd-lock-banner-row")).Absolute().Top(topOffset).Left(12).Right(12).Justify(ui.Center).Children(func() {
		ui.Row(c.Key("rd-lock-banner")).Height(38).Padding(0, 12, 0, 14).Gap(10).Radius(19).AlignItems(ui.Center).
			Background(ui.RGBA(20, 23, 32, 0.90)).Border(0.5, ui.RGBA(255, 255, 255, 0.18)).
			Shadow(0, 8, 24, 0, ui.RGBA(0, 0, 0, 0.55)).Children(func() {
			rdLockIcon.standardView(c, ch.amber).Shrink(0)
			if st.unlockUI.autoUnlocking {
				ui.Text(c, rhText("AutoUnlockingBanner")).FontSize(12.5).FontWeight(500).TextColor(ch.fgPrimary).SingleLine()
			} else {
				ui.Text(c, rhText("ScreenLockedBanner")).FontSize(12.5).FontWeight(500).TextColor(ch.fgPrimary).SingleLine()
				if st.status.RemoteDesktopControl && !strings.EqualFold(st.status.Platform, "windows") {
					btn := ui.ButtonBase(c.Key("rd-banner-unlock-btn")).Height(26).Padding(0, 12).Radius(13).Center().Shrink(0).
						Background(ch.accent).Label(rhText("UnlockNow"))
					btn.Children(func() {
						ui.Text(c, rhText("UnlockNow")).FontSize(12).FontWeight(600).TextColor(ui.Hex("#FFFFFF")).SingleLine()
					})
					btn.OnClick(func() {
						playTouchHapticSelection(c)
						a.remoteDesktopOpenUnlockModal("unlock")
					})
				}
			}
		})
	})
}

func (a *app) renderRDUnlockModal(c *ui.Context, p uiPalette, ch rdChromePalette, tx locales.Messages) {
	st := a.remoteDesktopState()
	if !st.unlockUI.unlockModalOpen {
		return
	}
	rhText := func(key string) string {
		return locales.Catalog.Format(a.effectiveLocale(c), "remoteHost"+key, nil)
	}
	t := c.Theme()
	_, _, _, _, _, _, _, popupColor := settingsSurfacesFor(t)
	closeModal := func() {
		st.unlockUI.unlockModalOpen = false
		st.unlockUI.unlockPassDraft = ""
		st.unlockUI.unlockErr = ""
		a.syncRemoteDesktopNativeInteraction()
		a.invalidateAllWindows()
	}

	ui.DialogBase(c.Key("rd-unlock-modal"), &st.unlockUI.unlockModalOpen, func(backdrop, panel ui.Element) {
		scrimAlpha := float32(.42)
		shadowAlpha := float32(.36)
		borderAlpha := float32(.16)
		if t.Dark {
			scrimAlpha = .62
			shadowAlpha = .58
			borderAlpha = .20
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, _ := a.configureAdaptiveDialog(c, backdrop, panel, 400)
		panel.Background(popupColor).Shadow(0, 20, 52, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(14).Clip()
		a.styleAdaptiveDialogPanel(c, panel, sheet, t.Text.Alpha(borderAlpha), 12, 18, 18, 18)
		if a.bindAdaptiveSheetGesture(c, "rd-unlock-modal", sheet, &st.unlockUI.unlockModalOpen, closeModal, backdrop, panel, scrimAlpha, t.Text.Alpha(borderAlpha)) {
			return
		}
		btnH := a.touchControlSize(c, 30)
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
				ui.Text(c, title).FontSize(14.5).FontWeight(600).TextColor(p.Text)
				ui.Text(c, desc).FontSize(12).TextColor(p.Muted)
			})

			ui.Column(c).FillWidth().Gap(5).Shrink(0).Children(func() {
				ui.Text(c, rhText("UnlockPassword")).FontSize(12).FontWeight(500).TextColor(p.Text)
				settingsTextField(c, "rd-unlock-password-input", &st.unlockUI.unlockPassDraft, rhText("UnlockPassword"), rhText("UnlockPasswordPlaceholder"), 0).
					FillWidth().Password().AutoFocus().
					OnSubmit(a.remoteDesktopSubmitUnlockModal)
			})

			if !isConfig {
				remember := st.unlockUI.unlockModalSave
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
					ui.Text(c, rhText("UnlockRemember")).Grow(1).FontSize(12).TextColor(p.Muted).SingleLine().Ellipsis("…")
					settingsSwitchKeyed(c.Key("rd-unlock-remember"), &remember).
						Disabled(st.unlockUI.unlockBusy).
						OnChange(func() {
							st.unlockUI.unlockModalSave = remember
							a.invalidateAllWindows()
						})
				})
			}

			if st.unlockUI.unlockErr != "" {
				ui.Text(c, st.unlockUI.unlockErr).FontSize(11.5).TextColor(ch.danger).Selectable()
			}

			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
				if isConfig && st.status.AutoUnlockPasswordSet {
					settingsButton(c, "rd-unlock-clear", p, rhText("UnlockPasswordClear")).
						MinHeight(btnH).
						Disabled(st.unlockUI.unlockBusy).
						OnClick(func() {
							off := false
							a.remoteDesktopToggleHostSecurity(kongd.RemoteHostUnlockConfig{
								AutoUnlockEnabled: &off,
								ClearPassword:     true,
							})
						})
				}
				ui.Spacer(c)
				settingsButton(c, "rd-unlock-cancel", p, rhText("UnlockPasswordCancel")).
					MinHeight(btnH).
					Disabled(st.unlockUI.unlockBusy).
					OnClick(closeModal)
				settingsPrimaryButton(c, "rd-unlock-submit", p, submitLabel).
					MinHeight(btnH).
					Disabled(st.unlockUI.unlockBusy || st.unlockUI.unlockPassDraft == "").
					OnClick(a.remoteDesktopSubmitUnlockModal)
			})
		})
	})
}
