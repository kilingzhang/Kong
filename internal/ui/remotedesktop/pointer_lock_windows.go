//go:build windows

package remotedesktop

import (
	"syscall"
	"unsafe"
)

var (
	rdUser32             = syscall.NewLazyDLL("user32.dll")
	rdGetForegroundWin   = rdUser32.NewProc("GetForegroundWindow")
	rdGetClientRect      = rdUser32.NewProc("GetClientRect")
	rdClientToScreen     = rdUser32.NewProc("ClientToScreen")
	rdClipCursor         = rdUser32.NewProc("ClipCursor")
	rdGetCursorPos       = rdUser32.NewProc("GetCursorPos")
	rdSetCursorPos       = rdUser32.NewProc("SetCursorPos")
	rdShowCursor         = rdUser32.NewProc("ShowCursor")
	rdGetDpiForWindow    = rdUser32.NewProc("GetDpiForWindow")
)

type winRect struct {
	Left, Top, Right, Bottom int32
}

type winPoint struct {
	X, Y int32
}

type rdWinPointerLock struct {
	active        bool
	cursorHidden  bool
	centerScreenX int32
	centerScreenY int32
	dpiScale      float64
}

func (p *rdWinPointerLock) engage() bool {
	if p.active {
		return true
	}
	hwnd, _, _ := rdGetForegroundWin.Call()
	if hwnd == 0 {
		return false
	}
	var cr winRect
	ok, _, _ := rdGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&cr)))
	if ok == 0 || cr.Right <= cr.Left+4 || cr.Bottom <= cr.Top+4 {
		return false
	}
	tl := winPoint{X: cr.Left, Y: cr.Top}
	br := winPoint{X: cr.Right, Y: cr.Bottom}
	okTL, _, _ := rdClientToScreen.Call(hwnd, uintptr(unsafe.Pointer(&tl)))
	okBR, _, _ := rdClientToScreen.Call(hwnd, uintptr(unsafe.Pointer(&br)))
	if okTL == 0 || okBR == 0 {
		return false
	}
	clip := winRect{Left: tl.X, Top: tl.Y, Right: br.X, Bottom: br.Y}
	resClip, _, _ := rdClipCursor.Call(uintptr(unsafe.Pointer(&clip)))
	if resClip == 0 {
		return false
	}

	scale := 1.0
	if rdGetDpiForWindow.Find() == nil {
		if dpi, _, _ := rdGetDpiForWindow.Call(hwnd); dpi >= 96 {
			scale = float64(dpi) / 96.0
		}
	}
	cx := tl.X + (br.X-tl.X)/2
	cy := tl.Y + (br.Y-tl.Y)/2
	rdSetCursorPos.Call(uintptr(cx), uintptr(cy))
	if !p.cursorHidden {
		rdShowCursor.Call(0)
		p.cursorHidden = true
	}
	p.centerScreenX = cx
	p.centerScreenY = cy
	p.dpiScale = scale
	p.active = true
	return true
}

func (p *rdWinPointerLock) consumeDelta() (dx, dy float64, warped bool) {
	if !p.active {
		return 0, 0, false
	}
	var pt winPoint
	ok, _, _ := rdGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	if ok == 0 {
		return 0, 0, false
	}
	if pt.X == p.centerScreenX && pt.Y == p.centerScreenY {
		return 0, 0, true
	}
	scale := p.dpiScale
	if scale <= 0 {
		scale = 1.0
	}
	dx = float64(pt.X-p.centerScreenX) / scale
	dy = float64(pt.Y-p.centerScreenY) / scale
	rdSetCursorPos.Call(uintptr(p.centerScreenX), uintptr(p.centerScreenY))
	return dx, dy, false
}

func (p *rdWinPointerLock) release() {
	if p.active {
		rdClipCursor.Call(0)
		p.active = false
	}
	if p.cursorHidden {
		rdShowCursor.Call(1)
		p.cursorHidden = false
	}
}
