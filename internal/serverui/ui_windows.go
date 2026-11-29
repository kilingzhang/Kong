//go:build windows

package serverui

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"github.com/egoist/mygo/i18n"
	"golang.org/x/sys/windows"

	"kong/internal/kongproto"
	"kong/locales"
)

var (
	srvUser32   = syscall.NewLazyDLL("user32.dll")
	srvShell32  = syscall.NewLazyDLL("shell32.dll")
	srvKernel32 = syscall.NewLazyDLL("kernel32.dll")

	procGetModuleHandleW        = srvKernel32.NewProc("GetModuleHandleW")
	procGetCurrentThreadID      = srvKernel32.NewProc("GetCurrentThreadId")
	procGetProcessWindowStation = srvUser32.NewProc("GetProcessWindowStation")
	procGetUserObjectInfoW      = srvUser32.NewProc("GetUserObjectInformationW")
	procRegisterClassExW        = srvUser32.NewProc("RegisterClassExW")
	procCreateWindowExW         = srvUser32.NewProc("CreateWindowExW")
	procDefWindowProcW          = srvUser32.NewProc("DefWindowProcW")
	procDestroyWindow           = srvUser32.NewProc("DestroyWindow")
	procGetMessageW             = srvUser32.NewProc("GetMessageW")
	procTranslateMessage        = srvUser32.NewProc("TranslateMessage")
	procDispatchMessageW        = srvUser32.NewProc("DispatchMessageW")
	procPostMessageW            = srvUser32.NewProc("PostMessageW")
	procPostQuitMessage         = srvUser32.NewProc("PostQuitMessage")
	procLoadIconW               = srvUser32.NewProc("LoadIconW")
	procCreatePopupMenu         = srvUser32.NewProc("CreatePopupMenu")
	procDestroyMenu             = srvUser32.NewProc("DestroyMenu")
	procAppendMenuW             = srvUser32.NewProc("AppendMenuW")
	procTrackPopupMenu          = srvUser32.NewProc("TrackPopupMenu")
	procSetForegroundWindow     = srvUser32.NewProc("SetForegroundWindow")
	procGetCursorPos            = srvUser32.NewProc("GetCursorPos")
	procMessageBoxW             = srvUser32.NewProc("MessageBoxW")
	procShellNotifyIconW        = srvShell32.NewProc("Shell_NotifyIconW")
)

const (
	wmDestroy        = 0x0002
	wmClose          = 0x0010
	wmLButtonUp      = 0x0202
	wmRButtonUp      = 0x0205
	wmUser           = 0x0400
	wmTrayCallback   = wmUser + 10
	wmTraySync       = wmUser + 11
	wmTrayHide       = wmUser + 12
	cmdTrayStopAll   = 1001
	cmdTrayQuitSrv   = 1002
	nimAdd           = 0x00000000
	nimModify        = 0x00000001
	nimDelete        = 0x00000002
	nifMessage       = 0x00000001
	nifIcon          = 0x00000002
	nifTip           = 0x00000004
	mfString         = 0x00000000
	mfGrayed         = 0x00000001
	mfSeparator      = 0x00000800
	tpmRightAlign    = 0x0008
	tpmBottomAlign   = 0x0020
	tpmReturnCmd     = 0x0100
	tpmNoNotify      = 0x0080
	mbYesNo          = 0x00000004
	mbIconQuestion   = 0x00000020
	mbDefButton2     = 0x00000100
	mbTopMost        = 0x00040000
	mbSetForeground  = 0x00010000
	idYes            = 6
	idiApplication   = 32512
	uoiFlags         = 1
	wsfVisible       = 0x0001
	winTrayUID       = 1
)

type winUserObjectFlags struct {
	inherit  int32
	reserved int32
	flags    uint32
}

type winWndClassExW struct {
	cbSize        uint32
	style         uint32
	lpfnWndProc   uintptr
	cbClsExtra    int32
	cbWndExtra    int32
	hInstance     uintptr
	hIcon         uintptr
	hCursor       uintptr
	hbrBackground uintptr
	lpszMenuName  *uint16
	lpszClassName *uint16
	hIconSm       uintptr
}

type winPoint struct {
	x int32
	y int32
}

type winMsg struct {
	hwnd    uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      winPoint
}

type winNotifyIconDataW struct {
	cbSize           uint32
	hWnd             uintptr
	uID              uint32
	uFlags           uint32
	uCallbackMessage uint32
	hIcon            uintptr
	szTip            [128]uint16
	dwState          uint32
	dwStateMask      uint32
	szInfo           [256]uint16
	uVersion         uint32
	szInfoTitle      [64]uint16
	dwInfoFlags      uint32
	guidItem         windows.GUID
	hBalloonIcon     uintptr
}

var (
	winUIMu      sync.Mutex
	winUIHWND    uintptr
	winUIThread  uint32
	winUIOpts    Options
	winUISummary kongproto.RemoteHostIndicatorSummary
	winUITrayOn  bool
	winWndProcCB = syscall.NewCallback(winServerWndProc)
)

func hasInteractiveWindowStation() bool {
	hwinsta, _, _ := procGetProcessWindowStation.Call()
	if hwinsta == 0 {
		return false
	}
	var flags winUserObjectFlags
	var needed uint32
	r1, _, _ := procGetUserObjectInfoW.Call(
		hwinsta,
		uoiFlags,
		uintptr(unsafe.Pointer(&flags)),
		unsafe.Sizeof(flags),
		uintptr(unsafe.Pointer(&needed)),
	)
	return r1 != 0 && (flags.flags&wsfVisible) != 0
}

func copyUTF16Tip(dst *[128]uint16, s string) {
	u, err := syscall.UTF16FromString(s)
	if err != nil {
		return
	}
	n := len(u)
	if n > len(dst) {
		n = len(dst) - 1
	}
	for i := 0; i < n; i++ {
		dst[i] = u[i]
	}
	dst[len(dst)-1] = 0
}

func run(ctx context.Context, opts Options) error {
	if !hasInteractiveWindowStation() {
		return errors.New("serverui: no interactive Windows desktop session")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	hInst, _, _ := procGetModuleHandleW.Call(0)
	clsName, _ := syscall.UTF16PtrFromString("KongServerUIWindow")
	winName, _ := syscall.UTF16PtrFromString("Kong Server")
	hIcon, _, _ := procLoadIconW.Call(0, uintptr(idiApplication))
	wcx := winWndClassExW{
		cbSize:        uint32(unsafe.Sizeof(winWndClassExW{})),
		lpfnWndProc:   winWndProcCB,
		hInstance:     hInst,
		hIcon:         hIcon,
		hIconSm:       hIcon,
		lpszClassName: clsName,
	}
	procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wcx)))
	hwnd, _, err := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(clsName)),
		uintptr(unsafe.Pointer(winName)),
		0,
		0, 0, 0, 0,
		0, 0, hInst, 0,
	)
	if hwnd == 0 {
		return errors.New("serverui: failed to create Windows tray host window: " + err.Error())
	}
	tid, _, _ := procGetCurrentThreadID.Call()

	winUIMu.Lock()
	winUIHWND = hwnd
	winUIThread = uint32(tid)
	winUIOpts = opts
	winUIMu.Unlock()

	if ctx != nil {
		go func() {
			<-ctx.Done()
			quit()
		}()
	}

	markReady()
	if opts.OnReady != nil {
		opts.OnReady()
	}

	var msg winMsg
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(ret) <= 0 {
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
	}

	winUIMu.Lock()
	winUIHWND = 0
	winUIThread = 0
	winUITrayOn = false
	winUIMu.Unlock()
	return nil
}

func quit() {
	winUIMu.Lock()
	hwnd := winUIHWND
	winUIMu.Unlock()
	if hwnd != 0 {
		procPostMessageW.Call(hwnd, wmClose, 0, 0)
	}
}

func showConfirm(_ context.Context, title, message string) (bool, error) {
	tPtr, err := syscall.UTF16PtrFromString(title)
	if err != nil {
		return false, err
	}
	mPtr, err := syscall.UTF16PtrFromString(message)
	if err != nil {
		return false, err
	}
	res, _, _ := procMessageBoxW.Call(
		0,
		uintptr(unsafe.Pointer(mPtr)),
		uintptr(unsafe.Pointer(tPtr)),
		mbYesNo|mbIconQuestion|mbDefButton2|mbTopMost|mbSetForeground,
	)
	return int32(res) == idYes, nil
}

func (i *Indicator) show(_ context.Context, summary kongproto.RemoteHostIndicatorSummary) error {
	winUIMu.Lock()
	hwnd := winUIHWND
	winUISummary = summary
	winUIMu.Unlock()
	if hwnd == 0 {
		return kongproto.RemoteHostAPIError(kongproto.ErrCodeIndicatorUnavailable, "The sharing indicator could not be created.")
	}
	i.mu.Lock()
	i.shown = true
	i.summary = summary
	i.mu.Unlock()
	procPostMessageW.Call(hwnd, wmTraySync, 0, 0)
	return nil
}

func (i *Indicator) update(summary kongproto.RemoteHostIndicatorSummary) {
	winUIMu.Lock()
	hwnd := winUIHWND
	winUISummary = summary
	winUIMu.Unlock()
	if hwnd != 0 {
		procPostMessageW.Call(hwnd, wmTraySync, 0, 0)
	}
}

func (i *Indicator) hide() {
	winUIMu.Lock()
	hwnd := winUIHWND
	winUISummary = kongproto.RemoteHostIndicatorSummary{}
	winUIMu.Unlock()
	if hwnd != 0 {
		procPostMessageW.Call(hwnd, wmTrayHide, 0, 0)
	}
}

func winServerWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	switch msg {
	case wmTraySync:
		syncWinTrayIcon(hwnd)
		return 0
	case wmTrayHide:
		removeWinTrayIcon(hwnd)
		return 0
	case wmTrayCallback:
		if uint32(lParam) == wmRButtonUp || uint32(lParam) == wmLButtonUp {
			showWinTrayMenu(hwnd)
		}
		return 0
	case wmClose:
		removeWinTrayIcon(hwnd)
		procDestroyWindow.Call(hwnd)
		return 0
	case wmDestroy:
		removeWinTrayIcon(hwnd)
		procPostQuitMessage.Call(0)
		return 0
	default:
		ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
		return ret
	}
}

func syncWinTrayIcon(hwnd uintptr) {
	winUIMu.Lock()
	summary := winUISummary
	active := winUITrayOn
	winUIMu.Unlock()

	tx := locales.In(i18n.Locale())
	tip := tx.RemoteHostTrayStatus()
	if len(summary.Controllers) > 0 {
		tip = formatWinParticipants(tx.RemoteHostTrayControlling(), summary.Controllers)
	} else if len(summary.Viewers) > 0 {
		tip = formatWinParticipants(tx.RemoteHostTraySharing(), summary.Viewers)
	}

	hIcon, _, _ := procLoadIconW.Call(0, uintptr(idiApplication))
	var nid winNotifyIconDataW
	nid.cbSize = uint32(unsafe.Sizeof(nid))
	nid.hWnd = hwnd
	nid.uID = winTrayUID
	nid.uFlags = nifMessage | nifIcon | nifTip
	nid.uCallbackMessage = wmTrayCallback
	nid.hIcon = hIcon
	copyUTF16Tip(&nid.szTip, tip)

	action := uintptr(nimAdd)
	if active {
		action = nimModify
	}
	ok, _, _ := procShellNotifyIconW.Call(action, uintptr(unsafe.Pointer(&nid)))
	if ok != 0 {
		winUIMu.Lock()
		winUITrayOn = true
		winUIMu.Unlock()
	}
}

func removeWinTrayIcon(hwnd uintptr) {
	winUIMu.Lock()
	active := winUITrayOn
	winUITrayOn = false
	winUIMu.Unlock()
	if !active {
		return
	}
	var nid winNotifyIconDataW
	nid.cbSize = uint32(unsafe.Sizeof(nid))
	nid.hWnd = hwnd
	nid.uID = winTrayUID
	procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))
}

func showWinTrayMenu(hwnd uintptr) {
	winUIMu.Lock()
	summary := winUISummary
	opts := winUIOpts
	winUIMu.Unlock()

	hmenu, _, _ := procCreatePopupMenu.Call()
	if hmenu == 0 {
		return
	}
	defer procDestroyMenu.Call(hmenu)

	appendText := func(flags uintptr, id uintptr, label string) {
		p, err := syscall.UTF16PtrFromString(label)
		if err != nil {
			return
		}
		procAppendMenuW.Call(hmenu, flags, id, uintptr(unsafe.Pointer(p)))
	}

	tx := locales.In(i18n.Locale())
	appendText(mfString|mfGrayed, 0, tx.RemoteHostTrayStatus())
	if line := formatWinParticipants(tx.RemoteHostTrayControlling(), summary.Controllers); line != "" {
		appendText(mfString|mfGrayed, 0, line)
	}
	if line := formatWinParticipants(tx.RemoteHostTraySharing(), summary.Viewers); line != "" {
		appendText(mfString|mfGrayed, 0, line)
	}
	procAppendMenuW.Call(hmenu, mfSeparator, 0, 0)
	appendText(mfString, cmdTrayStopAll, tx.RemoteHostTrayStopAll())
	appendText(mfString, cmdTrayQuitSrv, tx.RemoteHostTrayQuitServer())

	var pt winPoint
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	procSetForegroundWindow.Call(hwnd)
	cmd, _, _ := procTrackPopupMenu.Call(
		hmenu,
		tpmRightAlign|tpmBottomAlign|tpmReturnCmd|tpmNoNotify,
		uintptr(pt.x),
		uintptr(pt.y),
		0,
		hwnd,
		0,
	)
	switch uint32(cmd) {
	case cmdTrayStopAll:
		if opts.OnStopAll != nil {
			go opts.OnStopAll()
		}
	case cmdTrayQuitSrv:
		if opts.OnQuit != nil {
			go opts.OnQuit()
		}
	}
}

func formatWinParticipants(prefix string, names []string) string {
	if len(names) == 0 {
		return prefix
	}
	seen := make(map[string]struct{}, len(names))
	out := make([]string, 0, len(names))
	for _, raw := range names {
		name := strings.TrimSpace(raw)
		if name == "" {
			continue
		}
		if _, dup := seen[name]; dup {
			continue
		}
		seen[name] = struct{}{}
		out = append(out, name)
	}
	if len(out) == 0 {
		return prefix
	}
	return prefix + ": " + strings.Join(out, ", ")
}
