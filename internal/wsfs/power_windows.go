//go:build windows

package wsfs

import (
	"runtime"
	"syscall"
)

const (
	esContinuous     uintptr = 0x80000000
	esSystemRequired uintptr = 0x00000001
)

var (
	kernel32DLL                 = syscall.NewLazyDLL("kernel32.dll")
	procSetThreadExecutionState = kernel32DLL.NewProc("SetThreadExecutionState")
)

func startPlatformSleepInhibit(_ string) func() {
	if err := procSetThreadExecutionState.Find(); err != nil {
		return nil
	}
	stopCh := make(chan struct{})
	doneCh := make(chan struct{})
	go func() {
		// SetThreadExecutionState applies to the calling OS thread.
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		defer close(doneCh)

		_, _, _ = procSetThreadExecutionState.Call(esContinuous | esSystemRequired)
		<-stopCh
		_, _, _ = procSetThreadExecutionState.Call(esContinuous)
	}()
	return func() {
		close(stopCh)
		<-doneCh
	}
}
