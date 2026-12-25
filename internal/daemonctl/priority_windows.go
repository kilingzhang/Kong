//go:build windows

package daemonctl

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// What Windows gives a program that a person starts.
const (
	normalIOPriority     uint32 = 2
	normalMemoryPriority uint32 = 5
)

// LiftToNormalPriority gives this process the priority of a program that a
// person starts, if it began with less. A process takes over the priority of
// the one that starts it, and what the task scheduler starts gets less
// processor time, waits behind others for the disk, and loses its memory
// first. On 2026-12-24 a server that such a task had started after an update
// took up to 9.7 s to list a folder instead of 17 ms, until it was lifted.
func LiftToNormalPriority() {
	self := windows.CurrentProcess()
	class, err := windows.GetPriorityClass(self)
	if err == nil && (class == windows.BELOW_NORMAL_PRIORITY_CLASS || class == windows.IDLE_PRIORITY_CLASS) {
		_ = windows.SetPriorityClass(self, windows.NORMAL_PRIORITY_CLASS)
	}
	liftTo(windows.ProcessIoPriority, normalIOPriority)
	liftTo(windows.ProcessPagePriority, normalMemoryPriority)
}

func liftTo(kind int32, normal uint32) {
	if now, err := processPriority(kind); err != nil || now >= normal {
		return
	}
	_ = setProcessPriority(kind, normal)
}

func processPriority(kind int32) (uint32, error) {
	var now, size uint32
	err := windows.NtQueryInformationProcess(windows.CurrentProcess(), kind, unsafe.Pointer(&now), uint32(unsafe.Sizeof(now)), &size)
	return now, err
}

func setProcessPriority(kind int32, to uint32) error {
	return windows.NtSetInformationProcess(windows.CurrentProcess(), kind, unsafe.Pointer(&to), uint32(unsafe.Sizeof(to)))
}
