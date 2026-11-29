//go:build windows

package daemonctl

import (
	"syscall"
	"unsafe"
)

var (
	consoleUser32                  = syscall.NewLazyDLL("user32.dll")
	procGetProcessWindowStation    = consoleUser32.NewProc("GetProcessWindowStation")
	procGetUserObjectInformationWS = consoleUser32.NewProc("GetUserObjectInformationW")
)

const (
	uoiFlags   = 1
	wsfVisible = 0x0001
)

type userObjectFlags struct {
	inherit  int32
	reserved int32
	flags    uint32
}

// hasGraphicalConsole reports whether Kong Server runs in an interactive,
// visible Windows window station rather than a non-interactive service session.
func hasGraphicalConsole() bool {
	hwinsta, _, _ := procGetProcessWindowStation.Call()
	if hwinsta == 0 {
		return false
	}
	var flags userObjectFlags
	var needed uint32
	r1, _, _ := procGetUserObjectInformationWS.Call(
		hwinsta,
		uintptr(uoiFlags),
		uintptr(unsafe.Pointer(&flags)),
		unsafe.Sizeof(flags),
		uintptr(unsafe.Pointer(&needed)),
	)
	if r1 == 0 {
		return false
	}
	return flags.flags&wsfVisible != 0
}
