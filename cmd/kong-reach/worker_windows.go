package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc/mgr"

	"kong/internal/remotehost/reach"
)

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	gdi32    = windows.NewLazySystemDLL("gdi32.dll")
	wtsapi32 = windows.NewLazySystemDLL("wtsapi32.dll")

	procOpenInputDesktop            = user32.NewProc("OpenInputDesktop")
	procSetThreadDesktop            = user32.NewProc("SetThreadDesktop")
	procCloseDesktop                = user32.NewProc("CloseDesktop")
	procGetUserObjectInfo           = user32.NewProc("GetUserObjectInformationW")
	procSendInput                   = user32.NewProc("SendInput")
	procGetDC                       = user32.NewProc("GetDC")
	procReleaseDC                   = user32.NewProc("ReleaseDC")
	procSetDpiAwareness             = user32.NewProc("SetProcessDpiAwarenessContext")
	procCreateCompatibleDC          = gdi32.NewProc("CreateCompatibleDC")
	procCreateDIBSection            = gdi32.NewProc("CreateDIBSection")
	procSelectObject                = gdi32.NewProc("SelectObject")
	procDeleteObject                = gdi32.NewProc("DeleteObject")
	procDeleteDC                    = gdi32.NewProc("DeleteDC")
	procBitBlt                      = gdi32.NewProc("BitBlt")
	procGdiFlush                    = gdi32.NewProc("GdiFlush")
	procWTSQuerySessionInfo         = wtsapi32.NewProc("WTSQuerySessionInformationW")
	dpiAwarePerMonitorV2            = ^uintptr(3) // DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2, -4
	errNoDesktop                    = errors.New("Windows shows no desktop right now")
	desktopAccess           uintptr = 0x01FF // every right to a desktop but changing its owner
)

const (
	uoiName          = 2
	srcCopy          = 0x00CC0020
	captureBlt       = 0x40000000
	wtsSessionInfoEx = 25
	pipeBuffer       = 64 << 10
)

// work answers Kong at the screen of this session until the service ends it.
func work(user string) error {
	_, _, _ = procSetDpiAwareness.Call(dpiAwarePerMonitorV2)
	// Only the account that installed the helper reads and writes. Whoever
	// else is on this computer, or on the network, does not even get in. Kong
	// knows the helper by the owner, the system.
	rights, err := windows.SecurityDescriptorFromString("O:SYD:P(A;;GA;;;SY)(A;;GRGW;;;" + user + ")")
	if err != nil {
		return err
	}
	sa := windows.SecurityAttributes{SecurityDescriptor: rights}
	sa.Length = uint32(unsafe.Sizeof(sa))
	name, err := windows.UTF16PtrFromString(reach.PipeName)
	if err != nil {
		return err
	}
	// The first one fails when some other program took the name before.
	mode := uint32(windows.PIPE_ACCESS_DUPLEX | windows.FILE_FLAG_FIRST_PIPE_INSTANCE)
	for {
		pipe, err := windows.CreateNamedPipe(name, mode,
			windows.PIPE_TYPE_BYTE|windows.PIPE_WAIT|windows.PIPE_REJECT_REMOTE_CLIENTS,
			windows.PIPE_UNLIMITED_INSTANCES, pipeBuffer, pipeBuffer, 0, &sa)
		if err != nil {
			return fmt.Errorf("pipe: %w", err)
		}
		mode &^= windows.FILE_FLAG_FIRST_PIPE_INSTANCE
		if err := windows.ConnectNamedPipe(pipe, nil); err != nil && !errors.Is(err, windows.ERROR_PIPE_CONNECTED) {
			_ = windows.CloseHandle(pipe)
			continue
		}
		go talk(os.NewFile(uintptr(pipe), reach.PipeName))
	}
}

func talk(pipe *os.File) {
	defer pipe.Close()
	// A desktop belongs to a thread. This one never returns to Go's others.
	runtime.LockOSThread()
	var on desktop
	for {
		kind, body, err := reach.ReadAsk(pipe)
		if err != nil {
			return
		}
		answer, err := on.answer(kind, body)
		if reach.WriteAnswer(pipe, answer, err) != nil {
			return
		}
	}
}

// desktop is the one that has the screen and the keyboard, and the thread with it.
type desktop struct {
	handle uintptr
	name   string
}

func (d *desktop) answer(kind uint32, body []byte) ([]byte, error) {
	if err := d.follow(); err != nil {
		return nil, err
	}
	switch kind {
	case reach.AskState:
		return d.state().Line(), nil
	case reach.AskInput:
		if err := reach.CheckInput(body); err != nil {
			return nil, err
		}
		taken, _, _ := procSendInput.Call(uintptr(len(body)/reach.InputSize), uintptr(unsafe.Pointer(&body[0])), reach.InputSize)
		return binary.LittleEndian.AppendUint32(nil, uint32(taken)), nil
	case reach.AskPicture:
		area, err := reach.ReadArea(body)
		if err != nil {
			return nil, err
		}
		return picture(area)
	case reach.AskAttention:
		return nil, askAttention()
	}
	return nil, fmt.Errorf("unknown question %d", kind)
}

// askAttention passes Ctrl+Alt+Delete on: Windows takes it from a service, and
// not from a program at the screen, whatever its rights.
func askAttention() error {
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	s, err := m.OpenService(reach.ServiceName)
	if err != nil {
		return err
	}
	defer s.Close()
	_, err = s.Control(pressAttention)
	return err
}

// follow brings the thread to the desktop on the screen, which changes when the
// computer locks or Windows asks for rights.
func (d *desktop) follow() error {
	now, _, _ := procOpenInputDesktop.Call(0, 0, desktopAccess)
	if now == 0 {
		return errNoDesktop
	}
	name := desktopName(now)
	if name == d.name && d.handle != 0 {
		_, _, _ = procCloseDesktop.Call(now)
		return nil
	}
	if ok, _, err := procSetThreadDesktop.Call(now); ok == 0 {
		_, _, _ = procCloseDesktop.Call(now)
		return fmt.Errorf("desktop %s: %w", name, err)
	}
	if d.handle != 0 {
		_, _, _ = procCloseDesktop.Call(d.handle)
	}
	d.handle, d.name = now, name
	return nil
}

func desktopName(handle uintptr) string {
	var name [128]uint16
	var need uint32
	_, _, _ = procGetUserObjectInfo.Call(handle, uoiName, uintptr(unsafe.Pointer(&name[0])), unsafe.Sizeof(name), uintptr(unsafe.Pointer(&need)))
	return windows.UTF16ToString(name[:])
}

func (d *desktop) state() reach.State {
	return reach.State{
		Locked:  sessionLocked(),
		Secure:  d.name != "Default",
		Program: foregroundProgram(),
	}
}

// sessionLocked tells the lock screen from the question about rights: both
// have the same desktop.
func sessionLocked() bool {
	const current = 0xFFFFFFFF // WTS_CURRENT_SESSION
	var info *struct {
		Level uint32
		_     uint32
		ID    uint32
		State uint32
		Flags int32 // 0 is locked, 1 is open
	}
	var size uint32
	ok, _, _ := procWTSQuerySessionInfo.Call(0, current, wtsSessionInfoEx, uintptr(unsafe.Pointer(&info)), uintptr(unsafe.Pointer(&size)))
	if ok == 0 || info == nil {
		return false
	}
	defer windows.WTSFreeMemory(uintptr(unsafe.Pointer(info)))
	return info.Level == 1 && info.Flags == 0
}

func foregroundProgram() string {
	var pid uint32
	if window := windows.GetForegroundWindow(); window != 0 {
		_, _ = windows.GetWindowThreadProcessId(window, &pid)
	}
	if pid == 0 {
		return ""
	}
	process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(process)
	path := make([]uint16, 1024)
	size := uint32(len(path))
	if err := windows.QueryFullProcessImageName(process, 0, &path[0], &size); err != nil {
		return ""
	}
	return windows.UTF16ToString(path[:size])
}

type bitmapInfo struct {
	Size                         uint32
	Width, Height                int32
	Planes, BitCount             uint16
	Compression, SizeImage       uint32
	XPelsPerMeter, YPelsPerMeter int32
	ClrUsed, ClrImportant        uint32
	_                            uint32 // the first color, unused
}

func picture(area reach.Area) ([]byte, error) {
	screen, _, _ := procGetDC.Call(0)
	if screen == 0 {
		return nil, errNoDesktop
	}
	defer procReleaseDC.Call(0, screen)
	memory, _, _ := procCreateCompatibleDC.Call(screen)
	if memory == 0 {
		return nil, errNoDesktop
	}
	defer procDeleteDC.Call(memory)
	info := bitmapInfo{Width: area.Width, Height: -area.Height, Planes: 1, BitCount: 32}
	info.Size = uint32(unsafe.Offsetof(info.ClrImportant) + 4)
	var bits unsafe.Pointer
	bitmap, _, err := procCreateDIBSection.Call(screen, uintptr(unsafe.Pointer(&info)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if bitmap == 0 || bits == nil {
		return nil, fmt.Errorf("picture: %w", err)
	}
	defer procDeleteObject.Call(bitmap)
	before, _, _ := procSelectObject.Call(memory, bitmap)
	defer procSelectObject.Call(memory, before)
	ok, _, err := procBitBlt.Call(memory, 0, 0, uintptr(area.Width), uintptr(area.Height), screen, uintptr(area.X), uintptr(area.Y), srcCopy|captureBlt)
	if ok == 0 {
		return nil, fmt.Errorf("picture: %w", err)
	}
	_, _, _ = procGdiFlush.Call()
	out := make([]byte, int(area.Width)*int(area.Height)*4)
	copy(out, unsafe.Slice((*byte)(bits), len(out)))
	for i := 3; i < len(out); i += 4 {
		out[i] = 0xFF
	}
	return out, nil
}
