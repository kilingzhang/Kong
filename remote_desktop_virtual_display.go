package main

import (
	"context"
	"fmt"
	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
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

func (a *app) remoteDesktopToggleVirtualDisplay() {
	st := a.remoteDesktopState()
	if st.client == nil || st.busy {
		return
	}
	gen := st.gen
	client := st.client
	if st.avDisplay.virtualDisplayOn || st.avDisplay.virtualDisplayID != 0 {
		oldID := st.avDisplay.virtualDisplayID
		st.avDisplay.virtualDisplayOn = false
		st.avDisplay.virtualDisplayID = 0
		st.avDisplay.virtualDisplayW = 0
		st.avDisplay.virtualDisplayH = 0
		st.avDisplay.virtualBaseW = 0
		st.avDisplay.virtualBaseH = 0
		var fallback kongproto.RemoteHostTarget
		filtered := make([]kongproto.RemoteHostDisplay, 0, len(st.displays))
		for _, d := range st.displays {
			if d.ID == oldID {
				continue
			}
			filtered = append(filtered, d)
			if fallback.Kind == "" || d.IsMain {
				fallback = kongproto.RemoteHostTarget{Kind: "display", DisplayID: d.ID}
			}
		}
		st.displays = filtered
		a.remoteDesktopShowToast(a.msg().RemoteDesktopToastVirtualDisplayOff())
		if fallback.Kind != "" {
			a.startRemoteDesktopTarget(fallback, false)
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
			defer cancel()
			_, _ = client.Call(ctx, "remotehost.display.virtual.destroy", map[string]any{}, nil)
		}()
		return
	}
	w, h := remoteDesktopVirtualDisplayLogicalSize(float64(st.viewportHUD.lastCanvasW), float64(st.viewportHUD.lastCanvasH))
	st.busy = true
	a.invalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		var out struct {
			Display kongproto.RemoteHostDisplay `json:"display"`
		}
		if _, err := client.Call(ctx, "remotehost.display.virtual.ensure", map[string]any{
			"width": w, "height": h, "hidpi": true,
		}, &out); err != nil {
			a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
				cur.busy = false
				cur.errText = err.Error()
			})
			return
		}
		a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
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
			a.remoteDesktopShowToast(a.msg().RemoteDesktopToastVirtualDisplayOn())
			a.startRemoteDesktopTarget(kongproto.RemoteHostTarget{Kind: "display", DisplayID: out.Display.ID}, false)
		})
	}()
}

func (a *app) remoteDesktopResizeVirtualDisplay(gen, resizeGen uint64, w, h int) {
	a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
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
			if _, err := client.Call(ctx, "remotehost.display.virtual.ensure", map[string]any{
				"width": w, "height": h, "hidpi": true,
			}, &out); err != nil {
				return
			}
			a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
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
				a.startRemoteDesktopTarget(kongproto.RemoteHostTarget{Kind: "display", DisplayID: out.Display.ID}, false)
			})
		}()
	})
}

func (a *app) remoteDesktopFetchDisplayModes(gen uint64, client *kongrpc.Client, displayID uint32) {
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	var out struct {
		Modes []kongproto.RemoteHostDisplayMode `json:"modes"`
	}
	if _, err := client.Call(ctx, "remotehost.display.modes", map[string]any{"display_id": displayID}, &out); err != nil {
		return
	}
	a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
		if st.target.Kind == "display" && st.target.DisplayID == displayID {
			st.displayModes = out.Modes
			st.displayModesID = displayID
		}
	})
}

func (a *app) remoteDesktopSetDisplayMode(displayID uint32, w, h int, hidpi bool) {
	st := a.remoteDesktopState()
	if st.client == nil || displayID == 0 {
		return
	}
	client := st.client
	gen := st.gen
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		if _, err := client.Call(ctx, "remotehost.display.set_mode", map[string]any{
			"display_id": displayID, "width": w, "height": h, "hidpi": hidpi,
		}, nil); err == nil {
			a.remoteDesktopFetchDisplayModes(gen, client, displayID)
		}
	}()
}

func (a *app) remoteDesktopRestoreDisplayModes() {
	st := a.remoteDesktopState()
	if st.client == nil {
		return
	}
	client := st.client
	gen := st.gen
	displayID := st.target.DisplayID
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		if _, err := client.Call(ctx, "remotehost.display.restore_modes", map[string]any{}, nil); err == nil && displayID != 0 {
			a.remoteDesktopFetchDisplayModes(gen, client, displayID)
		}
	}()
}

func (a *app) remoteDesktopUploadDroppedFiles(paths []string) {
	st := a.remoteDesktopState()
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
				if _, sErr := client.Call(ctx, "remotehost.file.save_desktop", map[string]any{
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
		a.remoteDesktopApply(gen, func(_ *remoteDesktopState) {
			if sent > 0 {
				a.remoteDesktopShowToast(fmt.Sprintf(a.msg().RemoteDesktopDropSent(), sent))
			} else {
				a.remoteDesktopShowToast(a.msg().RemoteDesktopDropFailed())
			}
		})
	}()
}

func (a *app) remoteDesktopPullClipboardFromHost() {
	st := a.remoteDesktopState()
	if st.stream == nil {
		return
	}
	stream := st.stream
	go func() { _ = stream.RequestClipboard() }()
}

func (a *app) remoteDesktopSendRightClickAtCursor() {
	st := a.remoteDesktopState()
	if st.leaseID == "" || st.target.Kind != "display" {
		return
	}
	st.leaseInput.lastClickAt = time.Now()
	mods := remoteDesktopEventModifiers(st, 0)
	a.sendRemoteDesktopInput([]kongproto.RemoteHostInputEvent{
		{Kind: "mouse_down", DisplayID: st.target.DisplayID, X: st.cursorClip.cursorNX, Y: st.cursorClip.cursorNY, Button: "right", Clicks: 1, Modifiers: mods},
		{Kind: "mouse_up", DisplayID: st.target.DisplayID, X: st.cursorClip.cursorNX, Y: st.cursorClip.cursorNY, Button: "right", Clicks: 1, Modifiers: mods},
	})
	a.invalidateAllWindows()
}

func (a *app) remoteDesktopSendKeyTap(key string, extraMods ...string) {
	st := a.remoteDesktopState()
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
	if key == "v" && seen["cmd"] && !st.cursorClip.clipboardSyncDisabled {
		a.remoteDesktopSyncClipboardToHost()
	}
	a.sendRemoteDesktopInput([]kongproto.RemoteHostInputEvent{
		{Kind: "key_down", DisplayID: st.target.DisplayID, Key: key, Modifiers: mods},
		{Kind: "key_up", DisplayID: st.target.DisplayID, Key: key, Modifiers: mods},
	})
	a.remoteDesktopConsumeStickyModifiers()
	if (key == "c" || key == "x") && seen["cmd"] && !st.cursorClip.clipboardSyncDisabled {
		go func() {
			time.Sleep(150 * time.Millisecond)
			a.remoteDesktopPullClipboardFromHost()
		}()
	}
}

func (a *app) remoteDesktopDispatchVirtualText(text string) {
	st := a.remoteDesktopState()
	if st.leaseID == "" || st.target.Kind != "display" || text == "" {
		return
	}
	hasSticky := st.softKB.modifiers["cmd"] || st.softKB.modifiers["ctrl"] || st.softKB.modifiers["alt"]
	if hasSticky && utf8.RuneCountInString(text) == 1 {
		r, _ := utf8.DecodeRuneInString(text)
		lower := strings.ToLower(string(r))
		if len(lower) == 1 && ((lower[0] >= 'a' && lower[0] <= 'z') || (lower[0] >= '0' && lower[0] <= '9') || strings.ContainsRune("-=[]\\;',./` ", r)) {
			key := lower
			if key == " " {
				key = "space"
			}
			a.remoteDesktopSendKeyTap(key)
			a.invalidateAllWindows()
			return
		}
	}
	a.sendRemoteDesktopInput([]kongproto.RemoteHostInputEvent{{
		Kind:      "text",
		DisplayID: st.target.DisplayID,
		Text:      text,
	}})
	a.remoteDesktopConsumeStickyModifiers()
}

func (a *app) remoteDesktopStepZoom(delta float64) {
	st := a.remoteDesktopState()
	if st.svc != nil && st.codec.IsVideo() {
		factor := 1.25
		if delta < 0 {
			factor = 0.8
		}
		_ = st.svc.StepZoom(factor)
		a.invalidateAllWindows()
		return
	}
	z := st.zoom
	if z < 1 {
		z = 1
	}
	a.remoteDesktopSetViewport(z+delta, st.softKB.panX, st.softKB.panY)
	a.invalidateAllWindows()
}

func (a *app) remoteDesktopSetQuality(q string) {
	st := a.remoteDesktopState()
	if q == "" || st.quality == q {
		return
	}
	st.quality = q
	st.decoder.preferJPEG = false
	if st.targetValid() && st.client != nil {
		a.startRemoteDesktopTarget(st.target, false)
	} else {
		a.invalidateAllWindows()
	}
}

func (a *app) remoteDesktopSetFPS(fps int) {
	norm := remoteDesktopEffectiveMaxFPS(fps)
	st := a.remoteDesktopState()
	if st.decoder.targetFPS == norm && a.prefs.RemoteDesktop.MaxFPS == norm {
		return
	}
	st.decoder.targetFPS = norm
	a.prefs.RemoteDesktop.MaxFPS = norm
	a.preferencesChanged()
	if st.quality == rdQualityLow {
		st.quality = rdQualityHigh
	}
	st.decoder.preferJPEG = false
	if st.targetValid() && st.client != nil {
		a.startRemoteDesktopTarget(st.target, false)
	} else {
		a.invalidateAllWindows()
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
	out := remoteDesktopModifierList(mods)
	seen := make(map[string]bool, len(out)+len(st.softKB.modifiers))
	for _, name := range out {
		seen[name] = true
	}
	for _, name := range []string{"cmd", "ctrl", "alt", "shift"} {
		if st.softKB.modifiers[name] && !seen[name] {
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

type rdChromePalette struct {
	stageBg      ui.Color
	barBg        ui.Color
	pillBg       ui.Color
	pillHover    ui.Color
	pillBorder   ui.Color
	popBg        ui.Color
	popBorder    ui.Color
	fgPrimary    ui.Color
	fgMuted      ui.Color
	fgFaint      ui.Color
	emerald      ui.Color
	emeraldBg    ui.Color
	emeraldRim   ui.Color
	amber        ui.Color
	info         ui.Color
	accent       ui.Color
	danger       ui.Color
	dangerBg     ui.Color
	dangerBorder ui.Color
}

func remoteDesktopChrome(p kit.Palette) rdChromePalette {
	return rdChromePalette{
		stageBg:      ui.Hex("#07080C"),
		barBg:        ui.Hex("#11131B"),
		pillBg:       ui.RGBA(255, 255, 255, 0.07),
		pillHover:    ui.RGBA(255, 255, 255, 0.13),
		pillBorder:   ui.RGBA(255, 255, 255, 0.11),
		popBg:        ui.Hex("#171A24"),
		popBorder:    ui.RGBA(255, 255, 255, 0.14),
		fgPrimary:    ui.Hex("#F3F5FA"),
		fgMuted:      ui.RGBA(243, 245, 250, 0.66),
		fgFaint:      ui.RGBA(243, 245, 250, 0.42),
		emerald:      ui.Hex("#34D399"),
		emeraldBg:    ui.RGBA(52, 211, 153, 0.14),
		emeraldRim:   ui.RGBA(52, 211, 153, 0.36),
		amber:        ui.Hex("#FBBF24"),
		info:         ui.Hex("#60A5FA"),
		accent:       p.Accent,
		danger:       ui.Hex("#F87171"),
		dangerBg:     ui.RGBA(248, 113, 113, 0.14),
		dangerBorder: ui.RGBA(248, 113, 113, 0.36),
	}
}

func (a *app) remoteDesktopUseMobileStage(c *ui.Context) bool {
	// Never swap between desktop and mobile stages while resizing a desktop OS
	// window (which would unmount/remount ui.NativeView mid-resize).
	return !a.isDesktopPlatform()
}

func remoteDesktopWindowLabel(w kongproto.RemoteHostWindow, fallback string) string {
	appName := strings.TrimSpace(w.AppName)
	title := strings.TrimSpace(w.Title)
	switch {
	case appName != "" && title != "" && appName != title:
		return appName + " · " + title
	case appName != "":
		return appName
	case title != "":
		return title
	default:
		return fallback
	}
}

func (a *app) remoteDesktopActiveTargetLabel(tx locales.Messages) string {
	st := a.remoteDesktopState()
	switch st.target.Kind {
	case "display":
		for _, d := range st.displays {
			if d.ID == st.target.DisplayID {
				if d.Name != "" {
					return d.Name
				}
				return tx.RemoteDesktopDisplayFallback(strconv.FormatUint(uint64(d.ID), 10))
			}
		}
		if st.target.DisplayID != 0 {
			return tx.RemoteDesktopDisplayFallback(strconv.FormatUint(uint64(st.target.DisplayID), 10))
		}
	case "window":
		for _, w := range st.windows {
			if w.ID == st.target.WindowID {
				return remoteDesktopWindowLabel(w, tx.RemoteDesktopDisplayFallback(strconv.FormatUint(uint64(w.ID), 10)))
			}
		}
	}
	return tx.RemoteDesktopSwitchTarget()
}

func (a *app) remoteDesktopTelemetrySummary(tx locales.Messages) string {
	st := a.remoteDesktopState()
	var parts []string
	if st.codec != "" {
		parts = append(parts, strings.ToUpper(string(st.codec)))
	}
	if st.decoder.frameW > 0 && st.decoder.frameH > 0 {
		parts = append(parts, fmt.Sprintf("%d×%d", st.decoder.frameW, st.decoder.frameH))
	}
	fps := st.decoder.measuredFPS
	if fps <= 0 {
		fps = st.decoder.streamFPS
	}
	if fps > 0 {
		parts = append(parts, fmt.Sprintf("%dfps", fps))
	}
	return strings.Join(parts, " · ")
}

func (a *app) remoteDesktopRouteSummary(tx locales.Messages) string {
	st := a.remoteDesktopState()
	if st.decoder.transportName == "iroh_rtp" {
		pathKind := st.decoder.irohPathKind
		if pathKind == "" && st.client != nil {
			if pi, ok := st.client.IrohPathInfo(); ok {
				pathKind = pi.PathKind
			}
		}
		switch pathKind {
		case "direct":
			return tx.RemoteDesktopRouteDirect()
		case "relay":
			return tx.RemoteDesktopRouteRelay()
		}
		// Fallback when PathKind is unavailable (e.g. headless unit tests):
		// high measured RTT (>= 120ms) indicates relay; otherwise check endpoint.
		if st.viewportHUD.hasRTT && st.viewportHUD.rttUs >= 120_000 {
			return tx.RemoteDesktopRouteRelay()
		}
		if conn, ok := a.remoteConnSnapshot(st.recordID); ok && strings.Contains(strings.ToLower(conn.activeEndpoint), "p2p://") {
			if conn.irohPathKind == "relay" {
				return tx.RemoteDesktopRouteRelay()
			}
			return tx.RemoteDesktopRouteDirect()
		}
		return tx.RemoteDesktopRouteRelay()
	}
	return tx.RemoteDesktopRouteWS()
}

func (a *app) remoteDesktopRetryConnect() {
	st := a.remoteDesktopState()
	if !st.open {
		return
	}
	rec := a.remoteHostRecord(st.recordID)
	oldClient := st.client
	oldSession := st.sessionID
	oldLease := st.leaseID
	st.client = nil
	st.softKB.pausedAt = time.Time{}
	st.softKB.pausedForBackground = false
	st.teardownLocal()
	st.gen++
	gen := st.gen
	st.phase = remoteDesktopConnecting
	st.detail = ""
	st.errText = ""
	st.busy = false
	st.switching = false
	st.leaseInput.autoRecoverAttempts = 0
	st.closeMenus()
	stateDir := a.server.cfg.StateDir
	a.syncRemoteDesktopNativeInteraction()
	a.invalidateAllWindows()
	go func() {
		if oldClient != nil {
			cCtx, cCancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
			if oldLease != "" && oldSession != "" {
				_, _ = oldClient.Call(cCtx, "remotehost.control.release", map[string]any{
					"session_id": oldSession, "lease_id": oldLease,
				}, nil)
			}
			if oldSession != "" {
				_, _ = oldClient.Call(cCtx, "remotehost.capture.stop", map[string]any{"session_id": oldSession}, nil)
			}
			cCancel()
			oldClient.Close(context.Background())
		}
		a.remoteDesktopConnectAsync(gen, a.desktopEndpointFor(rec), rec, stateDir)
	}()
}

// ---------------------------------------------------------------------------
// Host Picker Dialog (for Local Sessions with Multiple Paired Macs)
// ---------------------------------------------------------------------------

func (a *app) remoteDesktopHostPickerDialog(c *ui.Context, p kit.Palette) {
	st := a.remoteDesktopState()
	if !st.pickerOpen {
		return
	}
	tx := a.tx(c)
	t := c.Theme()
	_, _, _, _, _, trackColor, _, popupColor := kit.SettingsSurfacesFor(t)
	hosts := a.enabledRemoteHosts()

	ui.DialogBase(c.Key("remote-desktop-picker"), &st.pickerOpen, func(backdrop, panel ui.Element) {
		scrimAlpha := float32(.30)
		shadowAlpha := float32(.26)
		borderAlpha := float32(.13)
		if t.Dark {
			scrimAlpha = .58
			shadowAlpha = .54
			borderAlpha = .18
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, bodyMaxH := a.configureAdaptiveDialog(c, backdrop, panel, 420)
		panel.Background(popupColor).Shadow(0, 20, 52, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(10).Clip()
		closePicker := func() {
			st.pickerOpen = false
			a.invalidateAllWindows()
		}
		a.styleAdaptiveDialogPanel(c, panel, adaptiveDialogPanelOpts{sheet: sheet, borderColor: t.Text.Alpha(borderAlpha), desktopRadius: 13, topPad: 14, horizPad: 16, bottomPad: 14})
		if a.bindAdaptiveSheetGesture(c, backdrop, panel, adaptiveSheetGestureArgs{key: "remote-desktop-picker", sheet: sheet, open: &st.pickerOpen, onDismiss: closePicker, baseAlpha: scrimAlpha, borderColor: t.Text.Alpha(borderAlpha)}) {
			return
		}
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, closePicker)
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				kit.WSRemoteDesktopIcon.StandardView(c, p.Accent).Shrink(0)
				ui.Text(c, tx.RemoteDesktopPickHostTitle()).Grow(1).MinWidth(0).FontSize(14).FontWeight(600).TextColor(p.Text).SingleLine()
				kit.SettingsButton(c, "rd-picker-close", p, tx.RemoteDesktopClose()).OnClick(closePicker)
			})
			rowH := a.touchControlSize(c, 42)
			ui.Scroll(c.Key("rd-picker-scroll")).FillWidth().MaxHeight(max(160, bodyMaxH)).Children(func() {
				ui.Column(c).FillWidth().Gap(6).Children(func() {
					for _, rec := range hosts {
						hostRec := rec
						conn, _ := a.remoteConnSnapshot(hostRec.ID)
						label := displayHostLabel(hostRec.Label)
						if label == "" {
							label = hostRec.ID
						}
						sub := ""
						if conn.activeEndpoint != "" {
							sub = conn.activeEndpoint
						} else if len(hostRec.Endpoints) > 0 {
							sub = hostRec.Endpoints[0]
						}
						btn := ui.ButtonBase(c.Key("rd-pick-host-"+hostRec.ID)).
							FillWidth().MinHeight(rowH).Padding(8, 12).Radius(10).
							Background(trackColor).Border(0.5, p.Border).
							AlignItems(ui.Center).Label(label)
						if btn.Pressed() {
							btn.Background(p.Pressed)
						} else if btn.Hovered() {
							btn.Background(p.Hover)
						}
						btn.Children(func() {
							ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
								dotColor := p.Muted
								if conn.connected {
									dotColor = p.Success
								} else if conn.connecting {
									dotColor = p.Accent
								}
								ui.Box(c).Size(8, 8).Radius(4).Background(dotColor).Shrink(0)
								ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
									ui.Text(c, label).FontSize(13).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…")
									if sub != "" {
										ui.Text(c, sub).FontSize(11).TextColor(p.Muted).SingleLine().Ellipsis("…")
									}
								})
								kit.WSChevronRightIcon.StandardView(c, p.Muted).Shrink(0)
							})
						})
						btn.OnClick(func() {
							kit.PlayTouchHapticLight(c)
							targetBlockID := st.connMeta.pickerTargetBlockID
							st.pickerOpen = false
							st.connMeta.pickerTargetBlockID = ""
							if a.isDesktopPlatform() {
								if targetBlockID == "" {
									targetBlockID = a.remoteDesktopWorkspaceAnchorBlockID()
								}
								if targetBlockID != "" {
									a.openRemoteDesktopHostEmbedded(hostRec, targetBlockID)
									return
								}
							}
							a.openRemoteDesktopHostInWindow(hostRec, false)
						})
					}
				})
			})
			ui.Row(c).FillWidth().Justify(ui.End).Children(func() {
				kit.SettingsButton(c, "rd-picker-manage", p, tx.RemoteDesktopManageDevices()).MinHeight(a.touchControlSize(c, 30)).OnClick(func() {
					st.pickerOpen = false
					a.openSettingsCategory("devices")
				})
			})
		})
	})
}

// ---------------------------------------------------------------------------
// Dedicated Native Desktop Window View + Adaptive Dialog Entry
// ---------------------------------------------------------------------------

// remoteDesktopWindowView renders the dedicated macOS Remote Desktop window
// (Apple Screen Sharing / Parsec style: 40pt dark toolbar + edge-to-edge video).
func (a *app) remoteDesktopWindowView(c *ui.Context) {
	st := a.remoteDesktopState()
	if !st.open {
		return
	}
	st.syncTelemetryFlags()
	p := a.themePalette(c.Theme().Dark, kit.Colors(c.Theme().Dark))
	tx := a.tx(c)
	services := c.Services()
	st.cursorClip.readClipboard = services.ReadClipboard
	st.cursorClip.writeClipboard = services.WriteClipboard
	a.remoteDesktopDesktopStage(c, p, tx, true, func() { a.closeRemoteDesktop(true) })
}
