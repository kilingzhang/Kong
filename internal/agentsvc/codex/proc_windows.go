//go:build windows

package codex

import (
	"context"
	"syscall"
	"unsafe"
)

func defaultKillProcess(pid int, _ syscall.Signal) error {
	if pid <= 0 {
		return nil
	}
	h, err := syscall.OpenProcess(syscall.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		return err
	}
	defer syscall.CloseHandle(h)
	return syscall.TerminateProcess(h, 1)
}

// SampleProcessTable snapshots active Windows processes via CreateToolhelp32Snapshot
// without spawning an external subprocess.
func SampleProcessTable(ctx context.Context) ([]ProcessEntry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	snap, err := syscall.CreateToolhelp32Snapshot(syscall.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer syscall.CloseHandle(snap)

	var pe syscall.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	if err := syscall.Process32First(snap, &pe); err != nil {
		return nil, err
	}
	var entries []ProcessEntry
	for {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		entries = append(entries, ProcessEntry{
			PID:  int(pe.ProcessID),
			PPID: int(pe.ParentProcessID),
			Comm: syscall.UTF16ToString(pe.ExeFile[:]),
		})
		if err := syscall.Process32Next(snap, &pe); err != nil {
			break
		}
	}
	return entries, nil
}

func processHasEnvMarker(int, string) bool {
	return false
}

func killProcessGroup(int, syscall.Signal, func(int, syscall.Signal) error) {}
