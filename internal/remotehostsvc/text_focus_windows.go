package remotehostsvc

import (
	"errors"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32              = windows.NewLazySystemDLL("user32.dll")
	kernel32            = windows.NewLazySystemDLL("kernel32.dll")
	procGetLastInput    = user32.NewProc("GetLastInputInfo")
	procGetGUIThread    = user32.NewProc("GetGUIThreadInfo")
	procClientToScreen  = user32.NewProc("ClientToScreen")
	procGetTickCount    = kernel32.NewProc("GetTickCount")
	errNoLastInputKnown = errors.New("the system does not tell its last input")
)

type lastInputInfo struct {
	size uint32
	time uint32
}

type point struct{ x, y int32 }

type rect struct{ left, top, right, bottom int32 }

type guiThreadInfo struct {
	size, flags                                        uint32
	active, focus, capture, menuOwner, moveSize, caret uintptr
	caretRect                                          rect
}

type screenSpot struct{ x, y float64 }

func secondsSinceInput() (float64, error) {
	info := lastInputInfo{size: uint32(unsafe.Sizeof(lastInputInfo{}))}
	if ok, _, _ := procGetLastInput.Call(uintptr(unsafe.Pointer(&info))); ok == 0 {
		return 0, errNoLastInputKnown
	}
	now, _, _ := procGetTickCount.Call()
	// Both count milliseconds and start over after 49 days.
	return float64(uint32(now)-info.time) / 1000, nil
}

// systemCaret is the middle of the text cursor in the window in front. An app
// that draws its own cursor without telling the system has none.
func systemCaret() (screenSpot, bool) {
	info := guiThreadInfo{size: uint32(unsafe.Sizeof(guiThreadInfo{}))}
	if ok, _, _ := procGetGUIThread.Call(0, uintptr(unsafe.Pointer(&info))); ok == 0 || info.caret == 0 {
		return screenSpot{}, false
	}
	at := point{x: info.caretRect.right, y: (info.caretRect.top + info.caretRect.bottom) / 2}
	if ok, _, _ := procClientToScreen.Call(info.caret, uintptr(unsafe.Pointer(&at))); ok == 0 {
		return screenSpot{}, false
	}
	return screenSpot{x: float64(at.x), y: float64(at.y)}, true
}
