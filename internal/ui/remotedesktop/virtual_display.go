package remotedesktop

import (
	"context"
	"fmt"
	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"
)

// After the virtual display goes away, the remote host's displays are
// checked every rdDisplaysReturnEvery for up to rdDisplaysReturnWait until a
// physical one is back.
const (
	rdDisplaysReturnEvery = 200 * time.Millisecond
	rdDisplaysReturnWait  = 2 * time.Second
)

// remoteDesktopVirtualDisplayLogicalSize computes an aspect-matched logical
// resolution for Kong's virtual display: long side >= 800pt, short side >= 526pt
// (even-rounded up above macOS's 525pt HiDPI threshold so 2x Retina is always
// enabled), capped cleanly within 1280pt for Desktop Mode.
func remoteDesktopVirtualDisplayLogicalSize(viewW, viewH float64) (int, int) {
	if viewW <= 0 || viewH <= 0 {
		return 1280, 800
	}
	longSide := viewW
	shortSide := viewH
	if shortSide > longSide {
		longSide, shortSide = shortSide, longSide
	}
	grow := 1.0
	if longSide < 800 {
		if g := 800.0 / longSide; g > grow {
			grow = g
		}
	}
	if shortSide < 526 {
		if g := 526.0 / shortSide; g > grow {
			grow = g
		}
	}
	w := viewW * grow
	h := viewH * grow
	maxLogical := 1280.0
	if w > maxLogical || h > maxLogical {
		shrink := maxLogical / max(w, h)
		w *= shrink
		h *= shrink
	}
	evenUp := func(v float64, minVal int) int {
		n := int(v + 0.999)
		if n%2 != 0 {
			n++
		}
		if n < minVal {
			n = minVal
		}
		return n
	}
	if viewH >= viewW {
		return evenUp(w, 526), evenUp(h, 800)
	}
	return evenUp(w, 800), evenUp(h, 526)
}

// rdAppModeVirtualSize computes the Snug ScreenFit base logical resolution for
// mobile App Mode from the exact unobstructed client viewport (viewW x viewH):
//   - Phone portrait: base width >= 540pt (Snug ScreenFit.minPhoneWidth), height >= 800pt,
//     matching the exact unobstructed aspect ratio (clamped 1.0..2.0) with guaranteed 2x HiDPI.
//   - Phone landscape: narrowest width >= 800pt with height >= 526pt (clamped aspect 0.3..1.0).
//   - Tablet / iPad: logical width / 1.24 (Snug ScreenFit.tabletScale) for comfortable touch reading.
func rdAppModeVirtualSize(viewW, viewH float64, isPhone bool) (int, int) {
	if viewW <= 0 || viewH <= 0 {
		if isPhone {
			return 540, 950
		}
		return 960, 620
	}
	portrait := viewH >= viewW
	ratio := viewH / viewW
	if portrait {
		if ratio < 1.0 {
			ratio = 1.0
		} else if ratio > 2.0 {
			ratio = 2.0
		}
	} else {
		if ratio < 0.35 {
			ratio = 0.35
		} else if ratio > 1.0 {
			ratio = 1.0
		}
	}

	const (
		minLong       = 800.0
		minShort      = 526.0 // even-rounded up above macOS 525pt HiDPI floor
		minPhonePortW = 540.0
		tabletScale   = 1.24
	)

	var baseW float64
	if isPhone && portrait {
		// Snug portrait phone: start at 540pt and step by 10pt until height >= 800pt.
		w := minPhonePortW
		for w < 1080 && (w*ratio+0.5) < minLong {
			w += 10
		}
		baseW = w
	} else {
		var minW, minH, limitW, limitH float64
		if portrait {
			minW, minH = minShort, minLong
			limitW, limitH = 1080, 2160
		} else {
			minW, minH = minLong, minShort
			limitW, limitH = 1920, 1920
		}
		threshold := minW
		if need := (minH - 0.5) / ratio; need > threshold {
			threshold = need
		}
		wanted := threshold
		if !isPhone {
			if tw := viewW / tabletScale; tw > wanted {
				wanted = tw
			}
		}
		maxWByH := limitH / ratio
		maxW := min(limitW, maxWByH)
		if wanted > maxW {
			wanted = maxW
		}
		baseW = wanted
	}

	iw := int(baseW + 0.5)
	if iw%2 != 0 {
		iw++
	}
	ih := int(float64(iw)*ratio + 0.5)
	if ih%2 != 0 {
		ih++
	}
	if portrait {
		if iw < 526 {
			iw = 526
		}
		if ih < 800 {
			ih = 800
		}
	} else {
		if iw < 800 {
			iw = 800
		}
		if ih < 526 {
			ih = 526
		}
	}
	return iw, ih
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func isKongVirtualDisplay(d kongproto.RemoteHostDisplay) bool {
	return strings.EqualFold(strings.TrimSpace(d.Name), "Kong Virtual Display")
}

func hasKongVirtualDisplay(displays []kongproto.RemoteHostDisplay) bool {
	for _, d := range displays {
		if isKongVirtualDisplay(d) {
			return true
		}
	}
	return false
}

func pickPreferredPhysicalDisplay(displays []kongproto.RemoteHostDisplay, excludeID uint32) (kongproto.RemoteHostDisplay, bool) {
	for pass := 0; pass < 4; pass++ {
		for _, d := range displays {
			if excludeID != 0 && d.ID == excludeID {
				continue
			}
			switch pass {
			case 0:
				if !isKongVirtualDisplay(d) && d.IsMain {
					return d, true
				}
			case 1:
				if !isKongVirtualDisplay(d) {
					return d, true
				}
			case 2:
				if d.IsMain {
					return d, true
				}
			case 3:
				return d, true
			}
		}
	}
	return kongproto.RemoteHostDisplay{}, false
}

// remoteDesktopDestroyVirtualAndSwitchDisplay tears down Kong's virtual display
// before querying live displays so WindowServer display renumbering on headless
// Macs never leaves Desktop Mode pinned to a stale display ID.
func (r *Controller) remoteDesktopDestroyVirtualAndSwitchDisplay(st *remoteDesktopState, oldID, preferredID uint32) {
	if st == nil || st.client == nil {
		return
	}
	client := st.client
	gen := st.gen
	st.avDisplay.virtualDisplayOn = false
	st.avDisplay.virtualDisplayID = 0
	st.avDisplay.virtualDisplayW = 0
	st.avDisplay.virtualDisplayH = 0
	st.avDisplay.virtualBaseW = 0
	st.avDisplay.virtualBaseH = 0
	st.avDisplay.virtualResizeGen++
	if st.avDisplay.virtualResizeTimer != nil {
		st.avDisplay.virtualResizeTimer.Stop()
		st.avDisplay.virtualResizeTimer = nil
	}
	filtered := make([]kongproto.RemoteHostDisplay, 0, len(st.displays))
	for _, d := range st.displays {
		if (oldID != 0 && d.ID == oldID) || isKongVirtualDisplay(d) {
			continue
		}
		filtered = append(filtered, d)
	}
	if len(filtered) > 0 {
		st.displays = filtered
	}
	optimisticID := preferredID
	if optimisticID == 0 {
		if fallbackDisp, hasFallback := pickPreferredPhysicalDisplay(st.displays, oldID); hasFallback {
			optimisticID = fallbackDisp.ID
		}
	}
	if optimisticID != 0 {
		st.target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: optimisticID}
	}
	oldSession := st.sessionID
	oldLease := st.leaseID
	closeRemoteHostStreamAsync(st.stream)
	st.stream = nil
	st.sessionID = ""
	st.leaseInput.lastSessionID = ""
	st.localLeaseClear()
	st.residency.reconnecting = false
	st.residency.reconnectSeq++
	st.streamGen++
	teardownGen := st.streamGen
	st.busy = true
	if st.phase == remoteDesktopStreaming || st.phase == remoteDesktopReady {
		st.switching = true
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		if oldSession != "" {
			if oldLease != "" {
				_ = client.Call(ctx, "remotehost.control.release", map[string]any{
					"session_id": oldSession, "lease_id": oldLease,
				}, nil)
			}
			_ = client.Call(ctx, "remotehost.capture.stop", map[string]any{"session_id": oldSession}, nil)
		}
		_ = client.Call(ctx, "remotehost.display.virtual.destroy", map[string]any{}, nil)

		// Wait for the physical displays to come back once the virtual one
		// is gone.
		var liveDisplays []kongproto.RemoteHostDisplay
		kongrpc.PollUntil(ctx, "remotedesktop.displays_after_virtual", rdDisplaysReturnEvery, rdDisplaysReturnWait, func(ctx context.Context) (bool, error) {
			var out struct {
				Displays []kongproto.RemoteHostDisplay `json:"displays"`
			}
			if err := client.Call(ctx, "remotehost.displays", map[string]any{}, &out); err != nil {
				return false, err
			}
			liveDisplays = liveDisplays[:0]
			for _, d := range out.Displays {
				if (oldID != 0 && d.ID == oldID) || isKongVirtualDisplay(d) {
					continue
				}
				liveDisplays = append(liveDisplays, d)
			}
			return len(liveDisplays) > 0, nil
		})

		r.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
			if cur.client != client || cur.streamGen != teardownGen {
				return
			}
			cur.busy = false
			if !cur.open || cur.avDisplay.virtualDisplayOn || r.remoteDesktopIsAppMode(cur) {
				cur.switching = false
				return
			}
			chosenID := preferredID
			if len(liveDisplays) > 0 {
				cur.displays = liveDisplays
				hasPreferred := false
				for _, d := range liveDisplays {
					if chosenID != 0 && d.ID == chosenID {
						hasPreferred = true
						break
					}
				}
				if !hasPreferred {
					if phys, ok := pickPreferredPhysicalDisplay(liveDisplays, oldID); ok {
						chosenID = phys.ID
					} else {
						chosenID = 0
					}
				}
			}
			if chosenID == 0 {
				if phys, ok := pickPreferredPhysicalDisplay(cur.displays, oldID); ok {
					chosenID = phys.ID
				} else {
					chosenID = optimisticID
				}
			}
			if chosenID != 0 {
				r.startRemoteDesktopTargetSession(cur, kongproto.RemoteHostTarget{Kind: "display", DisplayID: chosenID}, false)
			} else {
				cur.switching = false
			}
		})
	}()
}

func (r *Controller) remoteDesktopSelectDisplay(disp kongproto.RemoteHostDisplay) {
	st := r.remoteDesktopState()
	if st == nil || !st.open || st.client == nil {
		return
	}
	if st.avDisplay.virtualDisplayOn && !isKongVirtualDisplay(disp) {
		oldID := st.avDisplay.virtualDisplayID
		if !r.remoteDesktopIsAppMode(st) {
			r.remoteDesktopDestroyVirtualAndSwitchDisplay(st, oldID, disp.ID)
			return
		}
		st.avDisplay.virtualDisplayOn = false
		st.avDisplay.virtualDisplayID = 0
		st.avDisplay.virtualDisplayW = 0
		st.avDisplay.virtualDisplayH = 0
		st.avDisplay.virtualBaseW = 0
		st.avDisplay.virtualBaseH = 0
		st.avDisplay.virtualResizeGen++
		if st.avDisplay.virtualResizeTimer != nil {
			st.avDisplay.virtualResizeTimer.Stop()
			st.avDisplay.virtualResizeTimer = nil
		}
	}
	r.startRemoteDesktopTargetSession(st, kongproto.RemoteHostTarget{Kind: "display", DisplayID: disp.ID}, false)
}

func (r *Controller) remoteDesktopDisableVirtualDisplay(force, showToast bool) {
	st := r.remoteDesktopState()
	if st.client == nil || (!force && st.busy) {
		return
	}
	if !st.avDisplay.virtualDisplayOn && st.avDisplay.virtualDisplayID == 0 && !hasKongVirtualDisplay(st.displays) {
		return
	}
	oldID := st.avDisplay.virtualDisplayID
	if showToast {
		r.remoteDesktopShowToast(r.host.Msg().RemoteDesktopToastVirtualDisplayOff())
	}
	r.remoteDesktopDestroyVirtualAndSwitchDisplay(st, oldID, 0)
}

func (r *Controller) remoteDesktopToggleVirtualDisplay() {
	st := r.remoteDesktopState()
	if st.client == nil || st.busy {
		return
	}
	gen := st.gen
	client := st.client
	if st.avDisplay.virtualDisplayOn || st.avDisplay.virtualDisplayID != 0 {
		r.remoteDesktopDisableVirtualDisplay(false, true)
		return
	}
	w, h := remoteDesktopVirtualDisplayLogicalSize(float64(st.viewportHUD.lastCanvasW), float64(st.viewportHUD.lastCanvasH))
	st.busy = true
	r.host.InvalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		var out struct {
			Display kongproto.RemoteHostDisplay `json:"display"`
		}
		if err := client.Call(ctx, "remotehost.display.virtual.ensure", map[string]any{
			"width": w, "height": h, "hidpi": true,
		}, &out); err != nil {
			r.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
				cur.busy = false
				cur.errText = err.Error()
			})
			return
		}
		r.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
			cur.busy = false
			cur.avDisplay.virtualDisplayOn = true
			cur.avDisplay.virtualDisplayID = out.Display.ID
			cur.avDisplay.virtualDisplayW = w
			cur.avDisplay.virtualDisplayH = h
			cur.avDisplay.virtualBaseW = w
			cur.avDisplay.virtualBaseH = h
			replaced := false
			for i := range cur.displays {
				if cur.displays[i].ID == out.Display.ID {
					cur.displays[i] = out.Display
					replaced = true
					break
				}
			}
			if !replaced {
				cur.displays = append(cur.displays, out.Display)
			}
			r.remoteDesktopShowToast(r.host.Msg().RemoteDesktopToastVirtualDisplayOn())
			r.startRemoteDesktopTarget(kongproto.RemoteHostTarget{Kind: "display", DisplayID: out.Display.ID}, false)
		})
	}()
}

func (r *Controller) remoteDesktopResizeVirtualDisplay(gen, resizeGen uint64, w, h int) {
	r.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
		if !cur.avDisplay.virtualDisplayOn || cur.avDisplay.virtualDisplayID == 0 || cur.avDisplay.virtualResizeGen != resizeGen || cur.client == nil || cur.busy {
			return
		}
		client := cur.client
		oldID := cur.avDisplay.virtualDisplayID
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer cancel()
			var out struct {
				Display kongproto.RemoteHostDisplay `json:"display"`
			}
			if err := client.Call(ctx, "remotehost.display.virtual.ensure", map[string]any{
				"width": w, "height": h, "hidpi": true,
			}, &out); err != nil {
				return
			}
			r.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
				if !cur.avDisplay.virtualDisplayOn || cur.avDisplay.virtualResizeGen != resizeGen {
					return
				}
				cur.avDisplay.virtualDisplayID = out.Display.ID
				cur.avDisplay.virtualDisplayW = w
				cur.avDisplay.virtualDisplayH = h
				for i := range cur.displays {
					if cur.displays[i].ID == out.Display.ID {
						cur.displays[i] = out.Display
					}
				}
				// Hitless live resize: when the virtual display resized in-place
				// (same displayID) and our stream is already capturing it, the host's
				// SCStream.updateConfiguration + inline encoder rebuild emits a fresh
				// stream.config frame without ever disconnecting or dropping control.
				if out.Display.ID == oldID && cur.stream != nil && cur.target.Kind == "display" && cur.target.DisplayID == oldID {
					stream := cur.stream
					go func() {
						time.Sleep(120 * time.Millisecond)
						_ = stream.RequestKeyframe()
					}()
					return
				}
				r.startRemoteDesktopTargetSession(cur, kongproto.RemoteHostTarget{Kind: "display", DisplayID: out.Display.ID}, false)
			})
		}()
	})
}

func (r *Controller) remoteDesktopFetchDisplayModes(gen uint64, client *kongrpc.Client, displayID uint32) {
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	var out struct {
		Modes []kongproto.RemoteHostDisplayMode `json:"modes"`
	}
	if err := client.Call(ctx, "remotehost.display.modes", map[string]any{"display_id": displayID}, &out); err != nil {
		return
	}
	r.remoteDesktopApply(gen, func(st *remoteDesktopState) {
		if st.target.Kind == "display" && st.target.DisplayID == displayID {
			st.displayModes = out.Modes
			st.displayModesID = displayID
		}
	})
}

func (r *Controller) remoteDesktopSetDisplayMode(displayID uint32, w, h int, hidpi bool) {
	st := r.remoteDesktopState()
	if st.client == nil || displayID == 0 {
		return
	}
	client := st.client
	gen := st.gen
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		if err := client.Call(ctx, "remotehost.display.set_mode", map[string]any{
			"display_id": displayID, "width": w, "height": h, "hidpi": hidpi,
		}, nil); err == nil {
			r.remoteDesktopFetchDisplayModes(gen, client, displayID)
		}
	}()
}

func (r *Controller) remoteDesktopRestoreDisplayModes() {
	st := r.remoteDesktopState()
	if st.client == nil {
		return
	}
	client := st.client
	gen := st.gen
	displayID := st.target.DisplayID
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		if err := client.Call(ctx, "remotehost.display.restore_modes", map[string]any{}, nil); err == nil && displayID != 0 {
			r.remoteDesktopFetchDisplayModes(gen, client, displayID)
		}
	}()
}

func (r *Controller) remoteDesktopUploadDroppedFiles(paths []string) {
	st := r.remoteDesktopState()
	if st.client == nil || st.sessionID == "" || st.leaseID == "" || len(paths) == 0 {
		return
	}
	client := st.client
	sessionID := st.sessionID
	leaseID := st.leaseID
	gen := st.gen
	go func() {
		sent := 0
		for _, p := range paths {
			info, err := os.Stat(p)
			if err != nil || info.IsDir() || info.Size() > 100<<20 {
				continue
			}
			data, err := os.ReadFile(p)
			if err != nil {
				continue
			}
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			upPath, uErr := client.UploadAttachmentBytes(ctx, filepath.Base(p), "application/octet-stream", data)
			if uErr == nil && upPath != "" {
				if sErr := client.Call(ctx, "remotehost.file.save_desktop", map[string]any{
					"session_id":  sessionID,
					"lease_id":    leaseID,
					"upload_path": upPath,
					"filename":    filepath.Base(p),
				}, nil); sErr == nil {
					sent++
				}
			}
			cancel()
		}
		r.remoteDesktopApply(gen, func(_ *remoteDesktopState) {
			if sent > 0 {
				r.remoteDesktopShowToast(fmt.Sprintf(r.host.Msg().RemoteDesktopDropSent(), sent))
			} else {
				r.remoteDesktopShowToast(r.host.Msg().RemoteDesktopDropFailed())
			}
		})
	}()
}

func (r *Controller) remoteDesktopPullClipboardFromHost() {
	r.remoteDesktopPullClipboardSession(r.remoteDesktopState())
}

func (r *Controller) remoteDesktopPullClipboardSession(st *remoteDesktopState) {
	if st == nil {
		return
	}
	if st.isAppleShare() {
		r.pullAppleShareClipboard(st)
		return
	}
	if st.stream == nil {
		return
	}
	stream := st.stream
	go func() { _ = stream.RequestClipboard() }()
}

func (r *Controller) remoteDesktopSendRightClickAtCursor() {
	st := r.remoteDesktopState()
	if st.leaseID == "" || st.target.Kind != "display" {
		return
	}
	st.leaseInput.lastClickAt = time.Now()
	mods := remoteDesktopEventModifiers(st, 0)
	r.sendRemoteDesktopInput([]kongproto.RemoteHostInputEvent{
		{Kind: "mouse_down", DisplayID: st.target.DisplayID, X: st.cursorClip.cursorNX, Y: st.cursorClip.cursorNY, Button: "right", Clicks: 1, Modifiers: mods},
		{Kind: "mouse_up", DisplayID: st.target.DisplayID, X: st.cursorClip.cursorNX, Y: st.cursorClip.cursorNY, Button: "right", Clicks: 1, Modifiers: mods},
	})
	r.host.InvalidateAllWindows()
}

func (r *Controller) remoteDesktopSendKeyTap(key string, extraMods ...string) {
	st := r.remoteDesktopState()
	if st.leaseID == "" || st.target.Kind != "display" || key == "" {
		return
	}
	mods := remoteDesktopEventModifiers(st, 0)
	seen := make(map[string]bool, len(mods)+len(extraMods))
	for _, m := range mods {
		seen[m] = true
	}
	for _, m := range extraMods {
		if !seen[m] {
			mods = append(mods, m)
			seen[m] = true
		}
	}
	if key == "v" && remoteDesktopHasPrimaryClipboardMod(st.status.Platform, mods) && !st.cursorClip.clipboardSyncDisabled {
		r.remoteDesktopSyncClipboardToHost()
	}
	r.sendRemoteDesktopInput([]kongproto.RemoteHostInputEvent{
		{Kind: "key_down", DisplayID: st.target.DisplayID, Key: key, Modifiers: mods},
		{Kind: "key_up", DisplayID: st.target.DisplayID, Key: key, Modifiers: mods},
	})
	r.remoteDesktopConsumeStickyModifiers()
	if (key == "c" || key == "x") && remoteDesktopHasPrimaryClipboardMod(st.status.Platform, mods) && !st.cursorClip.clipboardSyncDisabled {
		gen := st.gen
		go func() {
			time.Sleep(150 * time.Millisecond)
			r.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
				r.remoteDesktopPullClipboardSession(cur)
			})
		}()
	}
}

var shiftedSymbolToBaseKey = map[rune]string{
	'!': "1", '@': "2", '#': "3", '$': "4", '%': "5",
	'^': "6", '&': "7", '*': "8", '(': "9", ')': "0",
	'_': "-", '+': "=", '{': "[", '}': "]", '|': "\\",
	':': ";", '"': "'", '<': ",", '>': ".", '?': "/", '~': "`",
}

func (r *Controller) remoteDesktopDispatchVirtualText(text string) {
	st := r.remoteDesktopState()
	if st.leaseID == "" || st.target.Kind != "display" || text == "" {
		return
	}
	hasSticky := st.softKB.modifiers["cmd"] || st.softKB.modifiers["ctrl"] || st.softKB.modifiers["alt"] || st.softKB.modifiers["shift"]
	if hasSticky && utf8.RuneCountInString(text) == 1 {
		ru, _ := utf8.DecodeRuneInString(text)
		lower := strings.ToLower(string(ru))
		if len(lower) == 1 && ((lower[0] >= 'a' && lower[0] <= 'z') || (lower[0] >= '0' && lower[0] <= '9') || strings.ContainsRune("-=[]\\;',./` ", ru)) {
			key := lower
			if key == " " {
				key = "space"
			}
			r.remoteDesktopSendKeyTap(key)
			r.host.InvalidateAllWindows()
			return
		}
		if baseKey, ok := shiftedSymbolToBaseKey[ru]; ok {
			r.remoteDesktopSendKeyTap(baseKey, "shift")
			r.host.InvalidateAllWindows()
			return
		}
	}
	r.sendRemoteDesktopInput([]kongproto.RemoteHostInputEvent{{
		Kind:      "text",
		DisplayID: st.target.DisplayID,
		Text:      text,
	}})
	r.remoteDesktopConsumeStickyModifiers()
}

func (r *Controller) remoteDesktopStepZoom(delta float64) {
	st := r.remoteDesktopState()
	if st.surface != nil && st.svc != nil && st.usesNativeVideoSurface() {
		factor := 1.25
		if delta < 0 {
			factor = 0.8
		}
		_ = st.svc.StepZoom(factor)
		r.host.InvalidateAllWindows()
		return
	}
	z := st.zoom
	if z < 1 {
		z = 1
	}
	r.remoteDesktopSetViewport(z+delta, st.softKB.panX, st.softKB.panY)
	r.host.InvalidateAllWindows()
}

func (r *Controller) remoteDesktopSetQuality(q string) {
	st := r.remoteDesktopState()
	if q == "" || st.quality == q {
		return
	}
	st.quality = q
	st.decoder.preferJPEG = false
	if st.targetValid() && st.client != nil {
		r.startRemoteDesktopTarget(st.target, false)
	} else {
		r.host.InvalidateAllWindows()
	}
}

func (r *Controller) remoteDesktopSetFPS(fps int) {
	norm := remoteDesktopEffectiveMaxFPS(fps)
	st := r.remoteDesktopState()
	if st.decoder.targetFPS == norm && r.host.MaxFPS() == norm {
		return
	}
	st.decoder.targetFPS = norm
	r.host.SetMaxFPS(norm)
	if st.quality == rdQualityLow {
		st.quality = rdQualityHigh
	}
	st.decoder.preferJPEG = false
	if st.targetValid() && st.client != nil {
		r.startRemoteDesktopTarget(st.target, false)
	} else {
		r.host.InvalidateAllWindows()
	}
}

func remoteDesktopModifierList(mods ui.Modifiers) []string {
	out := make([]string, 0, 4)
	if mods&ui.Super != 0 {
		out = append(out, "cmd")
	}
	if mods&ui.Ctrl != 0 {
		out = append(out, "ctrl")
	}
	if mods&ui.Alt != 0 {
		out = append(out, "alt")
	}
	if mods&ui.Shift != 0 {
		out = append(out, "shift")
	}
	return out
}

func remoteDesktopEventModifiers(st *remoteDesktopState, mods ui.Modifiers) []string {
	remotePlatform := ""
	if st != nil {
		remotePlatform = st.status.Platform
	}
	out := remoteDesktopMapModifiersForOS(runtime.GOOS, remotePlatform, mods)
	var stickyMap map[string]bool
	if st != nil {
		stickyMap = st.softKB.modifiers
	}
	seen := make(map[string]bool, len(out)+len(stickyMap))
	for _, name := range out {
		seen[name] = true
	}
	for _, name := range []string{"cmd", "ctrl", "alt", "shift"} {
		if stickyMap[name] && !seen[name] {
			out = append(out, name)
			seen[name] = true
		}
	}
	return out
}

var remoteDesktopKeyNames = map[ui.Key]string{
	ui.KeyEnter:        "return",
	ui.KeyEscape:       "escape",
	ui.KeyBackspace:    "backspace",
	ui.KeyTab:          "tab",
	ui.KeySpace:        "space",
	ui.KeyDelete:       "delete",
	ui.KeyHome:         "home",
	ui.KeyEnd:          "end",
	ui.KeyPageUp:       "pageup",
	ui.KeyPageDown:     "pagedown",
	ui.KeyLeft:         "arrowleft",
	ui.KeyRight:        "arrowright",
	ui.KeyUp:           "arrowup",
	ui.KeyDown:         "arrowdown",
	ui.KeyF1:           "f1",
	ui.KeyF2:           "f2",
	ui.KeyF3:           "f3",
	ui.KeyF4:           "f4",
	ui.KeyF5:           "f5",
	ui.KeyF6:           "f6",
	ui.KeyF7:           "f7",
	ui.KeyF8:           "f8",
	ui.KeyF9:           "f9",
	ui.KeyF10:          "f10",
	ui.KeyF11:          "f11",
	ui.KeyF12:          "f12",
	ui.KeyMinus:        "-",
	ui.KeyEqual:        "=",
	ui.KeyBracketLeft:  "[",
	ui.KeyBracketRight: "]",
	ui.KeyBackslash:    "\\",
	ui.KeySemicolon:    ";",
	ui.KeyQuote:        "'",
	ui.KeyComma:        ",",
	ui.KeyPeriod:       ".",
	ui.KeySlash:        "/",
	ui.KeyBackquote:    "`",
}

func remoteDesktopKeyName(key ui.Key) string {
	if name, ok := remoteDesktopKeyNames[key]; ok {
		return name
	}
	if key >= ui.KeyA && key <= ui.KeyZ {
		return string(rune('a' + (key - ui.KeyA)))
	}
	if key >= ui.Key0 && key <= ui.Key9 {
		return string(rune('0' + (key - ui.Key0)))
	}
	return ""
}

// ---------------------------------------------------------------------------
// Palette & Chrome Helpers (Obsidian Dark Cinema Surface)
// ---------------------------------------------------------------------------

