package remotedesktop

import (
	"math"
	"strings"
	"time"

	"kong/internal/kongproto"
	"kong/internal/transport/appleshare"
)

const (
	appleMaskLeft   uint8 = 1 << 0
	appleMaskMiddle uint8 = 1 << 1
	appleMaskRight  uint8 = 1 << 2
)

var appleShareKeyTable = map[string]rdAppleKeyEntry{
	"return":     {keysym: 0xff0d, keycode: 0x24, useKeyCode: true},
	"enter":      {keysym: 0xff0d, keycode: 0x24, useKeyCode: true},
	"tab":        {keysym: 0xff09, keycode: 0x30, useKeyCode: true},
	"space":      {keysym: 0x0020, keycode: 0x31, useKeyCode: true},
	"backspace":  {keysym: 0xff08, keycode: 0x33, useKeyCode: true},
	"escape":     {keysym: 0xff1b, keycode: 0x35, useKeyCode: true},
	"delete":     {keysym: 0xffff, keycode: 0x75, useKeyCode: true},
	"home":       {keysym: 0xff50, keycode: 0x73, useKeyCode: true},
	"end":        {keysym: 0xff57, keycode: 0x77, useKeyCode: true},
	"pageup":     {keysym: 0xff55, keycode: 0x74, useKeyCode: true},
	"pagedown":   {keysym: 0xff56, keycode: 0x79, useKeyCode: true},
	"arrowleft":  {keysym: 0xff51, keycode: 0x7b, useKeyCode: true},
	"arrowright": {keysym: 0xff53, keycode: 0x7c, useKeyCode: true},
	"arrowdown":  {keysym: 0xff54, keycode: 0x7d, useKeyCode: true},
	"arrowup":    {keysym: 0xff52, keycode: 0x7e, useKeyCode: true},
	"f1":         {keysym: 0xffbe, keycode: 0x7a, useKeyCode: true},
	"f2":         {keysym: 0xffbf, keycode: 0x78, useKeyCode: true},
	"f3":         {keysym: 0xffc0, keycode: 0x63, useKeyCode: true},
	"f4":         {keysym: 0xffc1, keycode: 0x76, useKeyCode: true},
	"f5":         {keysym: 0xffc2, keycode: 0x60, useKeyCode: true},
	"f6":         {keysym: 0xffc3, keycode: 0x61, useKeyCode: true},
	"f7":         {keysym: 0xffc4, keycode: 0x62, useKeyCode: true},
	"f8":         {keysym: 0xffc5, keycode: 0x64, useKeyCode: true},
	"f9":         {keysym: 0xffc6, keycode: 0x65, useKeyCode: true},
	"f10":        {keysym: 0xffc7, keycode: 0x6d, useKeyCode: true},
	"f11":        {keysym: 0xffc8, keycode: 0x67, useKeyCode: true},
	"f12":        {keysym: 0xffc9, keycode: 0x6f, useKeyCode: true},
	"shift":      {keysym: 0xffe1, keycode: 0x38, useKeyCode: true},
	"ctrl":       {keysym: 0xffe3, keycode: 0x3b, useKeyCode: true},
	"control":    {keysym: 0xffe3, keycode: 0x3b, useKeyCode: true},
	"alt":        {keysym: 0xffe9, keycode: 0x3a, useKeyCode: true},
	"option":     {keysym: 0xffe9, keycode: 0x3a, useKeyCode: true},
	"cmd":        {keysym: 0xffe7, keycode: 0x37, useKeyCode: true},
	"command":    {keysym: 0xffe7, keycode: 0x37, useKeyCode: true},
	"super":      {keysym: 0xffe7, keycode: 0x37, useKeyCode: true},
	"fn":         {keysym: 0xff67, keycode: 0x3f, useKeyCode: true},
	"a":          {keysym: 'a', keycode: 0x00, useKeyCode: true},
	"s":          {keysym: 's', keycode: 0x01, useKeyCode: true},
	"d":          {keysym: 'd', keycode: 0x02, useKeyCode: true},
	"f":          {keysym: 'f', keycode: 0x03, useKeyCode: true},
	"h":          {keysym: 'h', keycode: 0x04, useKeyCode: true},
	"g":          {keysym: 'g', keycode: 0x05, useKeyCode: true},
	"z":          {keysym: 'z', keycode: 0x06, useKeyCode: true},
	"x":          {keysym: 'x', keycode: 0x07, useKeyCode: true},
	"c":          {keysym: 'c', keycode: 0x08, useKeyCode: true},
	"v":          {keysym: 'v', keycode: 0x09, useKeyCode: true},
	"b":          {keysym: 'b', keycode: 0x0b, useKeyCode: true},
	"q":          {keysym: 'q', keycode: 0x0c, useKeyCode: true},
	"w":          {keysym: 'w', keycode: 0x0d, useKeyCode: true},
	"e":          {keysym: 'e', keycode: 0x0e, useKeyCode: true},
	"r":          {keysym: 'r', keycode: 0x0f, useKeyCode: true},
	"y":          {keysym: 'y', keycode: 0x10, useKeyCode: true},
	"t":          {keysym: 't', keycode: 0x11, useKeyCode: true},
	"1":          {keysym: '1', keycode: 0x12, useKeyCode: true},
	"2":          {keysym: '2', keycode: 0x13, useKeyCode: true},
	"3":          {keysym: '3', keycode: 0x14, useKeyCode: true},
	"4":          {keysym: '4', keycode: 0x15, useKeyCode: true},
	"6":          {keysym: '6', keycode: 0x16, useKeyCode: true},
	"5":          {keysym: '5', keycode: 0x17, useKeyCode: true},
	"=":          {keysym: '=', keycode: 0x18, useKeyCode: true},
	"9":          {keysym: '9', keycode: 0x19, useKeyCode: true},
	"7":          {keysym: '7', keycode: 0x1a, useKeyCode: true},
	"-":          {keysym: '-', keycode: 0x1b, useKeyCode: true},
	"8":          {keysym: '8', keycode: 0x1c, useKeyCode: true},
	"0":          {keysym: '0', keycode: 0x1d, useKeyCode: true},
	"]":          {keysym: ']', keycode: 0x1e, useKeyCode: true},
	"o":          {keysym: 'o', keycode: 0x1f, useKeyCode: true},
	"u":          {keysym: 'u', keycode: 0x20, useKeyCode: true},
	"[":          {keysym: '[', keycode: 0x21, useKeyCode: true},
	"i":          {keysym: 'i', keycode: 0x22, useKeyCode: true},
	"p":          {keysym: 'p', keycode: 0x23, useKeyCode: true},
	"l":          {keysym: 'l', keycode: 0x25, useKeyCode: true},
	"j":          {keysym: 'j', keycode: 0x26, useKeyCode: true},
	"'":          {keysym: '\'', keycode: 0x27, useKeyCode: true},
	"k":          {keysym: 'k', keycode: 0x28, useKeyCode: true},
	";":          {keysym: ';', keycode: 0x29, useKeyCode: true},
	"\\":         {keysym: '\\', keycode: 0x2a, useKeyCode: true},
	",":          {keysym: ',', keycode: 0x2b, useKeyCode: true},
	"/":          {keysym: '/', keycode: 0x2c, useKeyCode: true},
	"n":          {keysym: 'n', keycode: 0x2d, useKeyCode: true},
	"m":          {keysym: 'm', keycode: 0x2e, useKeyCode: true},
	".":          {keysym: '.', keycode: 0x2f, useKeyCode: true},
	"`":          {keysym: '`', keycode: 0x32, useKeyCode: true},
}

func (r *Controller) sendAppleShareInputEvents(st *remoteDesktopState, events []kongproto.RemoteHostInputEvent) {
	if st == nil || st.apple == nil || st.apple.inputCh == nil || len(events) == 0 {
		return
	}
	cp := append([]kongproto.RemoteHostInputEvent(nil), events...)
	select {
	case st.apple.inputCh <- cp:
	default:
		// Drop only pure mouse_move when saturated; never drop clicks/keys.
		if len(cp) == 1 && cp[0].Kind == "mouse_move" {
			return
		}
		select {
		case st.apple.inputCh <- cp:
		default:
		}
	}
}

func (r *Controller) runAppleShareInputWriter(sess *appleshare.Session, as *rdAppleShareState, inputCh <-chan []kongproto.RemoteHostInputEvent) {
	for batch := range inputCh {
		for _, ev := range batch {
			r.writeAppleShareSingleInput(sess, as, ev)
		}
	}
}

func appleButtonBit(btn string) uint8 {
	switch strings.ToLower(strings.TrimSpace(btn)) {
	case "left":
		return appleMaskLeft
	case "middle":
		return appleMaskMiddle
	case "right":
		return appleMaskRight
	default:
		return 0
	}
}

func applePixelCoords(sess *appleshare.Session, as *rdAppleShareState, ev kongproto.RemoteHostInputEvent) (int, int) {
	w, h := sess.Size()
	if w <= 0 || h <= 0 {
		return as.lastX, as.lastY
	}
	nx := math.Max(0, math.Min(1, ev.X))
	ny := math.Max(0, math.Min(1, ev.Y))
	x := int(math.Round(nx * float64(w-1)))
	y := int(math.Round(ny * float64(h-1)))
	as.lastX, as.lastY = x, y
	return x, y
}

func lookupAppleKeyEntry(raw string) (rdAppleKeyEntry, bool) {
	key := strings.ToLower(strings.TrimSpace(raw))
	if e, ok := appleShareKeyTable[key]; ok {
		return e, true
	}
	rs := []rune(raw)
	if len(rs) == 1 {
		r := rs[0]
		if r >= 0x20 && r <= 0x7e {
			return rdAppleKeyEntry{keysym: uint32(r)}, true
		}
		if r > 0x7e {
			return rdAppleKeyEntry{keysym: 0x01000000 | uint32(r)}, true
		}
	}
	return rdAppleKeyEntry{}, false
}

func appleSyncModifiers(sess *appleshare.Session, as *rdAppleShareState, mods []string) {
	if as.heldMods == nil {
		as.heldMods = make(map[string]bool)
	}
	want := make(map[string]bool, len(mods))
	for _, m := range mods {
		lm := strings.ToLower(strings.TrimSpace(m))
		if lm != "" {
			want[lm] = true
		}
	}
	for m := range as.heldMods {
		if !want[m] {
			if e, ok := appleShareKeyTable[m]; ok {
				_ = sess.SendAppleKey(e.keysym, e.keycode, e.useKeyCode, false)
			}
			delete(as.heldMods, m)
		}
	}
	for m := range want {
		if !as.heldMods[m] {
			if e, ok := appleShareKeyTable[m]; ok {
				_ = sess.SendAppleKey(e.keysym, e.keycode, e.useKeyCode, true)
				as.heldMods[m] = true
			}
		}
	}
}

func (r *Controller) writeAppleShareSingleInput(sess *appleshare.Session, as *rdAppleShareState, ev kongproto.RemoteHostInputEvent) {
	as.writerMu.Lock()
	defer as.writerMu.Unlock()

	switch ev.Kind {
	case "mouse_move":
		appleSyncModifiers(sess, as, ev.Modifiers)
		x, y := applePixelCoords(sess, as, ev)
		_ = sess.SendPointer(x, y, as.buttonMask)
	case "mouse_down":
		appleSyncModifiers(sess, as, ev.Modifiers)
		as.buttonMask |= appleButtonBit(ev.Button)
		x, y := applePixelCoords(sess, as, ev)
		_ = sess.SendPointer(x, y, as.buttonMask)
	case "mouse_up":
		as.buttonMask &^= appleButtonBit(ev.Button)
		x, y := applePixelCoords(sess, as, ev)
		_ = sess.SendPointer(x, y, as.buttonMask)
		if as.buttonMask == 0 {
			appleSyncModifiers(sess, as, nil)
		}
	case "scroll":
		appleSyncModifiers(sess, as, ev.Modifiers)
		if ev.X != 0 || ev.Y != 0 {
			applePixelCoords(sess, as, ev)
		}
		if ev.DeltaX != 0 || ev.DeltaY != 0 {
			_ = sess.SendScroll(as.lastX, as.lastY, as.buttonMask, ev.DeltaX, ev.DeltaY)
		}
	case "key_down", "key_up":
		down := ev.Kind == "key_down"
		if down {
			appleSyncModifiers(sess, as, ev.Modifiers)
		}
		var entry rdAppleKeyEntry
		var ok bool
		if ev.HasKeyCode && ev.KeyCode >= 0 && ev.KeyCode <= 0xffff {
			entry, ok = lookupAppleKeyEntry(ev.Key)
			entry.keycode = uint16(ev.KeyCode)
			entry.useKeyCode = true
			ok = true
		} else {
			entry, ok = lookupAppleKeyEntry(ev.Key)
		}
		if ok {
			keyID := strings.ToLower(strings.TrimSpace(ev.Key))
			if as.pressedKeys == nil {
				as.pressedKeys = make(map[string]rdAppleKeyEntry)
			}
			if down {
				as.pressedKeys[keyID] = entry
			} else {
				delete(as.pressedKeys, keyID)
			}
			_ = sess.SendAppleKey(entry.keysym, entry.keycode, entry.useKeyCode, down)
		}
		if !down {
			appleSyncModifiers(sess, as, nil)
		}
	case "text":
		appleSyncModifiers(sess, as, nil)
		if ev.Text != "" {
			_ = sess.SendText(ev.Text)
		}
	}
}

func (r *Controller) releaseAppleShareAllKeys(st *remoteDesktopState) {
	if st == nil || st.apple == nil || st.apple.session == nil {
		return
	}
	sess := st.apple.session
	as := st.apple
	go func() {
		as.writerMu.Lock()
		defer as.writerMu.Unlock()
		if as.buttonMask != 0 {
			as.buttonMask = 0
			_ = sess.SendPointer(as.lastX, as.lastY, 0)
		}
		for k, e := range as.pressedKeys {
			_ = sess.SendAppleKey(e.keysym, e.keycode, e.useKeyCode, false)
			delete(as.pressedKeys, k)
		}
		appleSyncModifiers(sess, as, nil)
	}()
}

func (r *Controller) handleAppleShareViewportResize(st *remoteDesktopState, gen uint64, viewW, viewH float64) {
	if st == nil || st.apple == nil || st.apple.session == nil || !st.apple.virtualDisplay {
		return
	}
	if viewW <= 0 || viewH <= 0 {
		return
	}
	desiredW, desiredH := remoteDesktopVirtualDisplayLogicalSize(viewW, viewH)
	if desiredW < 640 || desiredH < 480 {
		return
	}
	as := st.apple
	if absInt(desiredW-as.lastSentW) < 48 && absInt(desiredH-as.lastSentH) < 48 {
		return
	}
	if as.resizeTimer != nil {
		as.resizeTimer.Stop()
	}
	sess := as.session
	as.resizeTimer = time.AfterFunc(450*time.Millisecond, func() {
		r.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
			if cur.apple == nil || cur.apple.session != sess || !cur.apple.virtualDisplay {
				return
			}
			cur.apple.lastSentW = desiredW
			cur.apple.lastSentH = desiredH
			go func() { _ = sess.SendDisplayConfiguration("Kong Display", desiredW, desiredH, 2) }()
		})
	})
}

func (r *Controller) sendAppleShareClipboard(st *remoteDesktopState, text string) {
	if st == nil || st.apple == nil || st.apple.session == nil || text == "" {
		return
	}
	sess := st.apple.session
	go func() { _ = sess.SendClipboard(text) }()
}

func (r *Controller) pullAppleShareClipboard(st *remoteDesktopState) {
	if st == nil || st.apple == nil || st.apple.session == nil {
		return
	}
	sess := st.apple.session
	go func() { _ = sess.RequestClipboard() }()
}

func (r *Controller) requestAppleShareFullUpdate(st *remoteDesktopState) {
	if st == nil || st.apple == nil || st.apple.session == nil {
		return
	}
	sess := st.apple.session
	if st.apple.hpStatus.Active {
		go sess.RequestHPKeyframe()
		return
	}
	go func() { _ = sess.RequestFullUpdate() }()
}

func (r *Controller) toggleAppleShareVirtualDisplay(st *remoteDesktopState) {
	if st == nil || !st.isAppleShare() {
		return
	}
	as := st.ensureApple()
	as.virtualDisplay = !as.virtualDisplay
	if as.virtualDisplay && as.session != nil {
		vw, vh := st.viewportHUD.lastCanvasW, st.viewportHUD.lastCanvasH
		if vw <= 0 || vh <= 0 {
			vw, vh = 1440, 900
		}
		desiredW, desiredH := remoteDesktopVirtualDisplayLogicalSize(float64(vw), float64(vh))
		as.lastSentW, as.lastSentH = desiredW, desiredH
		sess := as.session
		go func() { _ = sess.SendDisplayConfiguration("Kong Display", desiredW, desiredH, 2) }()
	}
	r.host.InvalidateAllWindows()
}
