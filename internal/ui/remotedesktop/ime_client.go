package remotedesktop

import (
	"kong/internal/kongproto"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

type rdCanvasTextInputClient struct {
	ctrl       *Controller
	markedText string
	hasMarked  bool
	markedSel  ui.TextInputRange
}

func bindRemoteDesktopClipboardServices(st *remoteDesktopState, services ui.Services) {
	if st == nil {
		return
	}
	st.cursorClip.readClipboard = services.ReadClipboard
	st.cursorClip.writeClipboard = services.WriteClipboard
	st.cursorClip.readClipboardImage = func() []byte {
		d := services.ReadClipboardData(transfer.PNG)
		b, err := d.Read(transfer.PNG)
		if err != nil || len(b) == 0 {
			return nil
		}
		return b
	}
	st.cursorClip.writeClipboardImage = func(png []byte) {
		if len(png) == 0 {
			return
		}
		services.WriteClipboardData(transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, png))))
	}
}

func (r *Controller) ensureRemoteDesktopIMEClient(st *remoteDesktopState) ui.TextInputClient {
	if st == nil {
		return nil
	}
	if st.cursorClip.imeClient == nil {
		st.cursorClip.imeClient = &rdCanvasTextInputClient{ctrl: r}
	}
	return st.cursorClip.imeClient
}

func clampUTF16Range(s string, r ui.TextInputRange) (string, ui.TextInputRange) {
	total := ui.UTF16Len(s)
	start := max(0, min(r.Start, total))
	end := max(start, min(r.End, total))
	b0 := ui.UTF16ByteOffset(s, start)
	b1 := ui.UTF16ByteOffset(s, end)
	if b0 > b1 || b1 > len(s) {
		return "", ui.TextInputRange{Start: start, End: start}
	}
	return s[b0:b1], ui.TextInputRange{Start: start, End: end}
}

func (c *rdCanvasTextInputClient) TextForRange(r ui.TextInputRange) (string, ui.TextInputRange) {
	if !c.hasMarked || c.markedText == "" {
		return "", ui.TextInputRange{}
	}
	return clampUTF16Range(c.markedText, r)
}

func (c *rdCanvasTextInputClient) Selection() ui.TextInputSelection {
	if !c.hasMarked {
		return ui.TextInputSelection{}
	}
	return ui.TextInputSelection{Range: c.markedSel}
}

func (c *rdCanvasTextInputClient) MarkedRange() (ui.TextInputRange, bool) {
	if !c.hasMarked {
		return ui.TextInputRange{}, false
	}
	return ui.TextInputRange{Start: 0, End: ui.UTF16Len(c.markedText)}, true
}

func (c *rdCanvasTextInputClient) ReplaceText(_ *ui.TextInputRange, text string) {
	c.markedText = ""
	c.hasMarked = false
	c.markedSel = ui.TextInputRange{}
	if text == "" || c.ctrl == nil {
		return
	}
	c.ctrl.remoteDesktopDispatchVirtualText(text)
}

func (c *rdCanvasTextInputClient) SetMarkedText(_ *ui.TextInputRange, text string, sel ui.TextInputRange) {
	c.markedText = text
	c.hasMarked = text != ""
	total := ui.UTF16Len(text)
	start := max(0, min(sel.Start, total))
	end := max(start, min(sel.End, total))
	c.markedSel = ui.TextInputRange{Start: start, End: end}
}

func (c *rdCanvasTextInputClient) UnmarkText() {
	pending := c.markedText
	wasMarked := c.hasMarked
	c.markedText = ""
	c.hasMarked = false
	c.markedSel = ui.TextInputRange{}
	if wasMarked && pending != "" && c.ctrl != nil {
		c.ctrl.remoteDesktopDispatchVirtualText(pending)
	}
}

func (c *rdCanvasTextInputClient) BoundsForRange(r ui.TextInputRange) (ui.Rect, ui.TextInputRange, bool) {
	if c.ctrl == nil {
		return ui.Rect{}, r, false
	}
	st := c.ctrl.remoteDesktopState()
	viewW := st.viewportHUD.lastCanvasW
	viewH := st.viewportHUD.lastCanvasH
	if viewW <= 0 || viewH <= 0 {
		return ui.Rect{X: 32, Y: 32, W: 1, H: 18}, r, true
	}
	fw, fh := st.decoder.frameW, st.decoder.frameH
	if fw <= 0 || fh <= 0 {
		fw, fh = 1920, 1080
	}
	vx, vy, ok := remoteDesktopPointToView(
		st.cursorClip.cursorNX,
		st.cursorClip.cursorNY,
		rdViewportTransform{
			view:   ui.Rect{W: viewW, H: viewH},
			frameW: fw,
			frameH: fh,
			zoom:   max(1.0, st.zoom),
			panX:   st.softKB.panX,
			panY:   st.softKB.panY,
		},
	)
	if !ok {
		vx, vy = viewW/2, viewH/2
	}
	vx = max(4, min(vx, viewW-24))
	vy = max(4, min(vy, viewH-24))
	return ui.Rect{X: vx, Y: vy, W: 1, H: 18}, r, true
}

func (c *rdCanvasTextInputClient) IndexForPoint(_ ui.Point) (int, bool) {
	return 0, true
}

// remoteDesktopMapModifiersForOS maps local OS modifier keys onto remote host
// expectations. When controlling a macOS (or legacy unspecified) host from Windows,
// local Ctrl acts as macOS Command and Windows/Super acts as macOS Control.
func remoteDesktopMapModifiersForOS(localGOOS, remotePlatform string, mods ui.Modifiers) []string {
	out := make([]string, 0, 4)
	swapCtrlCmd := localGOOS == "windows" && (remotePlatform == "" || remotePlatform == "darwin")
	if swapCtrlCmd {
		if mods&ui.Ctrl != 0 {
			out = append(out, "cmd")
		}
		if mods&ui.Super != 0 {
			out = append(out, "ctrl")
		}
	} else {
		if mods&ui.Super != 0 {
			out = append(out, "cmd")
		}
		if mods&ui.Ctrl != 0 {
			out = append(out, "ctrl")
		}
	}
	if mods&ui.Alt != 0 {
		out = append(out, "alt")
	}
	if mods&ui.Shift != 0 {
		out = append(out, "shift")
	}
	return out
}

func remoteDesktopHasPrimaryClipboardMod(remotePlatform string, mods []string) bool {
	want := "cmd"
	if remotePlatform == "windows" {
		want = "ctrl"
	}
	for _, m := range mods {
		if m == want {
			return true
		}
	}
	return false
}

func remoteDesktopHasNonShiftModifier(mods []string) bool {
	for _, m := range mods {
		if m == "cmd" || m == "ctrl" || m == "alt" {
			return true
		}
	}
	return false
}

func remoteDesktopIsPrintableKey(key ui.Key) bool {
	if (key >= ui.KeyA && key <= ui.KeyZ) || (key >= ui.Key0 && key <= ui.Key9) {
		return true
	}
	switch key {
	case ui.KeyMinus, ui.KeyEqual, ui.KeyBracketLeft, ui.KeyBracketRight,
		ui.KeyBackslash, ui.KeySemicolon, ui.KeyQuote, ui.KeyComma,
		ui.KeyPeriod, ui.KeySlash, ui.KeyBackquote:
		return true
	}
	return false
}

// remoteDesktopKeyShouldUseTextInput returns true for unmodified or Shift-modified
// printable keys so desktop platforms let InputText / TextInputClient deliver
// the final localized/shifted character once rather than double-typing via key_down.
func remoteDesktopKeyShouldUseTextInput(key ui.Key, mods []string) bool {
	return remoteDesktopIsPrintableKey(key) && !remoteDesktopHasNonShiftModifier(mods)
}

func remoteDesktopIsControlText(text string) bool {
	if text == "" {
		return true
	}
	if text == " " || text == "\r" || text == "\n" || text == "\t" {
		return true
	}
	if utf8.RuneCountInString(text) == 1 {
		r, _ := utf8.DecodeRuneInString(text)
		return r < ' ' || r == 0x7f
	}
	return false
}

func remoteDesktopTransferPaths(d transfer.Data) []string {
	var paths []string
	seen := map[string]bool{}
	add := func(p string) {
		p = strings.TrimSpace(p)
		if p != "" && !seen[p] {
			seen[p] = true
			paths = append(paths, p)
		}
	}
	if files, err := d.Files(); err == nil {
		for _, f := range files {
			add(f)
		}
	}
	if urls, err := d.URLs(); err == nil {
		for _, raw := range urls {
			if strings.HasPrefix(strings.ToLower(strings.TrimSpace(raw)), "file://") {
				p := strings.TrimPrefix(strings.TrimSpace(raw), "file://")
				if runtime.GOOS == "windows" && len(p) >= 3 && p[0] == '/' && p[2] == ':' {
					p = p[1:]
				}
				add(p)
			}
		}
	}
	return paths
}

func (r *Controller) releaseRemoteDesktopPointerLock() {
	st := r.remoteDesktopState()
	st.cursorClip.pointerLock.release()
	if st.viewportHUD.pointerLocked {
		st.viewportHUD.pointerLocked = false
		st.viewportHUD.pointerLockHintUntil = time.Time{}
	}
}

func (r *Controller) syncRemoteDesktopWindowsPointerLock(st *remoteDesktopState, activelyControlling, pointerLockDesired, chromeBlocking bool) {
	if runtime.GOOS != "windows" || st.surface != nil {
		return
	}
	wantLock := activelyControlling && pointerLockDesired && !st.viewportHUD.zoomMode && !chromeBlocking
	if wantLock {
		if !st.cursorClip.pointerLock.active && st.cursorClip.pointerLock.engage() {
			st.viewportHUD.pointerLocked = true
			gen := st.gen
			until := time.Now().Add(3 * time.Second)
			st.viewportHUD.pointerLockHintUntil = until
			go func() {
				time.Sleep(3050 * time.Millisecond)
				r.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
					if cur.viewportHUD.pointerLockHintUntil.Equal(until) {
						cur.viewportHUD.pointerLockHintUntil = time.Time{}
					}
				})
			}()
		}
		return
	}
	r.releaseRemoteDesktopPointerLock()
}

func (r *Controller) remoteDesktopHandleZoomModeInput(st *remoteDesktopState, ev ui.InputEvent, view ui.Rect, zoom float64) (handled bool, res bool) {
	if !st.viewportHUD.zoomMode {
		return false, false
	}
	switch ev.Kind {
	case ui.InputPointerDown:
		if ev.Button != 0 || ev.Pointer == ui.PointerTouch {
			return true, false
		}
		if ev.Clicks >= 2 {
			if zoom > 1.01 {
				st.viewportHUD.scaleActual = false
				r.remoteDesktopSetViewport(1, 0, 0)
			} else if view.W > 0 && view.H > 0 {
				const targetZoom = 2.0
				relX := (float64(ev.X) - float64(view.W)/2) / float64(view.W)
				relY := (float64(ev.Y) - float64(view.H)/2) / float64(view.H)
				r.remoteDesktopSetViewport(targetZoom, relX*(1-targetZoom), relY*(1-targetZoom))
			}
			r.host.InvalidateAllWindows()
			return true, true
		}
		st.leaseInput.pressActive = true
		st.leaseInput.lastDragX, st.leaseInput.lastDragY = ev.X, ev.Y
		return true, true
	case ui.InputPointerMove:
		if !st.leaseInput.pressActive || zoom <= 1.01 || view.W <= 0 || view.H <= 0 {
			return true, false
		}
		dx := float64(ev.X - st.leaseInput.lastDragX)
		dy := float64(ev.Y - st.leaseInput.lastDragY)
		st.leaseInput.lastDragX, st.leaseInput.lastDragY = ev.X, ev.Y
		r.remoteDesktopSetViewport(zoom, st.softKB.panX+dx/float64(view.W), st.softKB.panY+dy/float64(view.H))
		r.host.InvalidateAllWindows()
		return true, true
	case ui.InputPointerUp:
		st.leaseInput.pressActive = false
		return true, true
	case ui.InputScroll:
		if view.W > 0 && view.H > 0 && ev.DY != 0 {
			factor := 1.15
			if ev.DY > 0 {
				factor = 1.0 / 1.15
			}
			nextZoom := max(1.0, min(4.0, zoom*factor))
			cx := float64(view.W) / 2
			cy := float64(view.H) / 2
			relX := (float64(ev.X) - cx) / float64(view.W)
			relY := (float64(ev.Y) - cy) / float64(view.H)
			ratio := nextZoom / zoom
			r.remoteDesktopSetViewport(nextZoom, relX-(relX-st.softKB.panX)*ratio, relY-(relY-st.softKB.panY)*ratio)
			r.host.InvalidateAllWindows()
			return true, true
		}
		return true, false
	}
	return false, false
}

func (r *Controller) remoteDesktopHandleLockedPointerMove(st *remoteDesktopState, ev ui.InputEvent, view ui.Rect, zoom float64) bool {
	if runtime.GOOS != "windows" || !st.viewportHUD.pointerLocked || st.cursorClip.trackpadMode || st.leaseID == "" || st.target.Kind != "display" {
		return false
	}
	dx, dy, warped := st.cursorClip.pointerLock.consumeDelta()
	if warped {
		return true
	}
	if dx == 0 && dy == 0 {
		return true
	}
	_, _, lw, lh := remoteDesktopLetterbox(view.W, view.H, st.decoder.frameW, st.decoder.frameH)
	if lw <= 0 || lh <= 0 {
		lw, lh = view.W, view.H
	}
	if lw <= 0 || lh <= 0 {
		return true
	}
	st.cursorClip.cursorNX = remoteDesktopClamp01(st.cursorClip.cursorNX + dx/float64(lw)/zoom)
	st.cursorClip.cursorNY = remoteDesktopClamp01(st.cursorClip.cursorNY + dy/float64(lh)/zoom)
	r.sendRemoteDesktopInput([]kongproto.RemoteHostInputEvent{{
		Kind: "mouse_move", DisplayID: st.target.DisplayID,
		X: st.cursorClip.cursorNX, Y: st.cursorClip.cursorNY,
		Modifiers: remoteDesktopEventModifiers(st, ev.Mods),
	}})
	return true
}
