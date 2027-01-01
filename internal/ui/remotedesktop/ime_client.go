package remotedesktop

import (
	"runtime"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

func bindRemoteDesktopClipboardServices(st *remoteDesktopState, services *ui.Context) {
	if st == nil {
		return
	}
	st.cursorClip.readClipboard = services.Clipboard().Text
	st.cursorClip.writeClipboard = services.WriteClipboard
	st.cursorClip.readClipboardImage = func() []byte {
		d := services.Clipboard().Data(transfer.PNG)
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
		services.Clipboard().SetData(transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, png))))
	}
}

// rdTyping has the system type into the picture on canvas: the text of the
// keyboard, and what an input method of this device composes, which goes to the
// computer once it is settled. While the user keeps those off, the computer's
// own input method composes and gets each letter.
type rdTyping struct {
	r         *Controller
	canvas    ui.Element
	composing string
}

func (k *rdTyping) InsertText(text string, _ bool, _, _ int) {
	k.composing = ""
	if k.r.remoteDesktopState().cursorClip.localIME {
		k.r.remoteDesktopDispatchVirtualText(text)
		return
	}
	k.r.remoteDesktopText(text, ui.Current().Modifiers())
}

func (k *rdTyping) Compose(text string, _ int, _ bool, _, _ int) { k.composing = text }

func (k *rdTyping) EndComposition() {
	text := k.composing
	k.composing = ""
	k.r.remoteDesktopDispatchVirtualText(text)
}

func (k *rdTyping) RefusesComposition() bool { return !k.r.remoteDesktopState().cursorClip.localIME }

// TextInputState puts the input method's list at the computer's pointer.
func (k *rdTyping) TextInputState() ui.TextInputState {
	box, st := k.canvas.LayoutBounds(), k.r.remoteDesktopState()
	x, y, ok := remoteDesktopPointToView(st.cursorClip.cursorNX, st.cursorClip.cursorNY, st.transform(ui.Rect{W: box.W, H: box.H}))
	if !ok {
		x, y = box.W/2, box.H/2
	}
	x, y = max(4, min(x, box.W-24)), max(4, min(y, box.H-24))
	return ui.TextInputState{Caret: ui.Rect{X: box.X + x, Y: box.Y + y, W: 1, H: 18}, Multiline: true}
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
