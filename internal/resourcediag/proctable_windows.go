//go:build windows

package resourcediag

import (
	"fmt"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	processCommandLineInfo = 60
	ntInfoLengthMismatch   = 0xC0000004
	ntBufferOverflow       = 0x80000005
	ntBufferTooSmall       = 0xC0000023
	maxCmdLineBufferBytes  = 65536
)

var (
	ntdllDLL                  = windows.NewLazySystemDLL("ntdll.dll")
	procNtQueryInfoProcess    = ntdllDLL.NewProc("NtQueryInformationProcess")
)

type winUnicodeString struct {
	Length        uint16
	MaximumLength uint16
	Buffer        *uint16
}

func snapshotProcessTable(includeCommand bool) ([]ProcEntry, error) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, fmt.Errorf("CreateToolhelp32Snapshot: %w", err)
	}
	defer windows.CloseHandle(snap)

	var pe windows.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	if err := windows.Process32First(snap, &pe); err != nil {
		return nil, fmt.Errorf("Process32First: %w", err)
	}

	entries := make([]ProcEntry, 0, 128)
	for {
		pid := int(pe.ProcessID)
		if pid > 0 {
			exeName := windows.UTF16ToString(pe.ExeFile[:])
			entry := ProcEntry{
				PID:  pid,
				PPID: int(pe.ParentProcessID),
				Comm: exeName,
			}
			if h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pe.ProcessID); err == nil {
				if started, ok := queryWindowsProcessStart(h); ok {
					entry.Started = started
				}
				if fullPath, ok := queryWindowsImagePath(h); ok {
					entry.Comm = fullPath
				}
				if includeCommand {
					if cmdLine, ok := ntQueryProcessCommandLine(h); ok {
						entry.Command = cmdLine
					} else {
						entry.Command = entry.Comm
					}
				}
				_ = windows.CloseHandle(h)
			} else if includeCommand {
				entry.Command = entry.Comm
			}
			entries = append(entries, entry)
		}
		if err := windows.Process32Next(snap, &pe); err != nil {
			break
		}
	}
	return entries, nil
}

func processCommandLine(pid int) (string, bool) {
	if pid <= 0 {
		return "", false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return "", false
	}
	defer windows.CloseHandle(h)
	if cmdLine, ok := ntQueryProcessCommandLine(h); ok {
		return cmdLine, true
	}
	if fullPath, ok := queryWindowsImagePath(h); ok {
		return fullPath, true
	}
	return "", false
}

func queryWindowsProcessStart(h windows.Handle) (int64, bool) {
	var creation, exit, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &creation, &exit, &kernel, &user); err != nil {
		return 0, false
	}
	us := creation.Nanoseconds() / 1000
	return us, us > 0
}

func queryWindowsImagePath(h windows.Handle) (string, bool) {
	var buf [1024]uint16
	size := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &size); err != nil || size == 0 {
		return "", false
	}
	path := windows.UTF16ToString(buf[:size])
	return path, path != ""
}

func ntQueryProcessCommandLine(h windows.Handle) (string, bool) {
	if err := procNtQueryInfoProcess.Find(); err != nil {
		return "", false
	}
	bufLen := uint32(4096)
	for bufLen <= maxCmdLineBufferBytes {
		buf := make([]byte, bufLen)
		var retLen uint32
		r1, _, _ := procNtQueryInfoProcess.Call(
			uintptr(h),
			processCommandLineInfo,
			uintptr(unsafe.Pointer(&buf[0])),
			uintptr(bufLen),
			uintptr(unsafe.Pointer(&retLen)),
		)
		status := uint32(r1)
		if status == ntInfoLengthMismatch || status == ntBufferTooSmall || status == ntBufferOverflow {
			if retLen > bufLen && retLen <= maxCmdLineBufferBytes {
				bufLen = retLen
			} else {
				bufLen *= 2
			}
			continue
		}
		if status != 0 || uintptr(len(buf)) < unsafe.Sizeof(winUnicodeString{}) {
			return "", false
		}
		us := (*winUnicodeString)(unsafe.Pointer(&buf[0]))
		if us.Length == 0 || us.Buffer == nil || us.Length%2 != 0 {
			return "", false
		}
		base := uintptr(unsafe.Pointer(&buf[0]))
		end := base + uintptr(len(buf))
		strStart := uintptr(unsafe.Pointer(us.Buffer))
		strBytes := uintptr(us.Length)
		if strStart < base || strStart > end || strBytes > end-strStart {
			return "", false
		}
		chars := unsafe.Slice(us.Buffer, int(us.Length/2))
		cmd := strings.TrimSpace(windows.UTF16ToString(chars))
		return cmd, cmd != ""
	}
	return "", false
}

func processHasEnvEntry(_ int, _ string) bool {
	return false
}
