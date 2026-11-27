//go:build windows

package resourcediag

import (
	"cmp"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	winStillActive                = 259
	lowMemoryResourceNotification = 0
	criticalAvailBytesThreshold   = 512 << 20
	criticalMinTotalPhys          = 4 << 30
)

var (
	kernel32DiagDLL           = windows.NewLazySystemDLL("kernel32.dll")
	procGlobalMemoryStatusEx  = kernel32DiagDLL.NewProc("GlobalMemoryStatusEx")
	procK32GetProcessMemInfo  = kernel32DiagDLL.NewProc("K32GetProcessMemoryInfo")
	procCreateMemNotification = kernel32DiagDLL.NewProc("CreateMemoryResourceNotification")
	procQueryMemNotification  = kernel32DiagDLL.NewProc("QueryMemoryResourceNotification")
)

type winMemoryStatusEx struct {
	Length               uint32
	MemoryLoad           uint32
	TotalPhys            uint64
	AvailPhys            uint64
	TotalPageFile        uint64
	AvailPageFile        uint64
	TotalVirtual         uint64
	AvailVirtual         uint64
	AvailExtendedVirtual uint64
}

type winProcessMemoryCountersEx struct {
	CB                         uint32
	PageFaultCount             uint32
	PeakWorkingSetSize         uintptr
	WorkingSetSize             uintptr
	QuotaPeakPagedPoolUsage    uintptr
	QuotaPagedPoolUsage        uintptr
	QuotaPeakNonPagedPoolUsage uintptr
	QuotaNonPagedPoolUsage     uintptr
	PagefileUsage              uintptr
	PeakPagefileUsage          uintptr
	PrivateUsage               uintptr
}

func currentWindowsPressure() string {
	if err := procGlobalMemoryStatusEx.Find(); err != nil {
		return PressureUnknown
	}
	var st winMemoryStatusEx
	st.Length = uint32(unsafe.Sizeof(st))
	r1, _, _ := procGlobalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&st)))
	if r1 == 0 {
		return PressureUnknown
	}
	if st.MemoryLoad >= 92 || (st.TotalPhys >= criticalMinTotalPhys && st.AvailPhys < criticalAvailBytesThreshold) {
		return PressureCritical
	}
	if st.MemoryLoad >= 82 {
		return PressureWarning
	}
	return PressureNormal
}

func pressureFlagsFromState(pressure string) PressureFlags {
	switch pressure {
	case PressureCritical:
		return PressureFlagCritical
	case PressureWarning:
		return PressureFlagWarning
	default:
		// LowMemoryResourceNotification fires when Windows physical memory drops low.
		return PressureFlagWarning
	}
}

// WatchPressure delivers native Windows low-memory notifications with zero idle timers.
func WatchPressure(notify func()) (func(), error) {
	if notify == nil {
		return nil, errors.New("memory pressure notification callback is required")
	}
	return WatchPressureEvents(func(PressureEvent) { notify() })
}

// WatchPressureEvents subscribes to Windows LowMemoryResourceNotification objects.
func WatchPressureEvents(notify func(PressureEvent)) (func(), error) {
	if notify == nil {
		return nil, errors.New("memory pressure notification callback is required")
	}
	if err := procCreateMemNotification.Find(); err != nil {
		return nil, err
	}
	if err := procQueryMemNotification.Find(); err != nil {
		return nil, err
	}
	lowMemRaw, _, callErr := procCreateMemNotification.Call(lowMemoryResourceNotification)
	lowMem := windows.Handle(lowMemRaw)
	if lowMem == 0 {
		if callErr != nil && !errors.Is(callErr, windows.ERROR_SUCCESS) {
			return nil, callErr
		}
		return nil, errors.New("CreateMemoryResourceNotification failed")
	}
	stopEvt, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		_ = windows.CloseHandle(lowMem)
		return nil, err
	}
	done := make(chan struct{})
	go watchWindowsPressureLoop(stopEvt, lowMem, notify, done)
	return sync.OnceFunc(func() {
		_ = windows.SetEvent(stopEvt)
		<-done
		_ = windows.CloseHandle(stopEvt)
		_ = windows.CloseHandle(lowMem)
	}), nil
}

func watchWindowsPressureLoop(stopEvt, lowMem windows.Handle, notify func(PressureEvent), done chan struct{}) {
	defer close(done)
	handles := []windows.Handle{stopEvt, lowMem}
	for {
		ev, err := windows.WaitForMultipleObjects(handles, false, windows.INFINITE)
		if err != nil || ev == windows.WAIT_OBJECT_0 {
			return
		}
		if ev != windows.WAIT_OBJECT_0+1 {
			continue
		}
		notify(PressureEvent{At: time.Now().UTC(), Flags: pressureFlagsFromState(currentWindowsPressure())})
		for windowsLowMemoryActive(lowMem) {
			w, wErr := windows.WaitForSingleObject(stopEvt, 5000)
			if wErr != nil || w == windows.WAIT_OBJECT_0 {
				return
			}
		}
		notify(PressureEvent{At: time.Now().UTC(), Flags: PressureFlagNormal})
	}
}

func windowsLowMemoryActive(lowMem windows.Handle) bool {
	var state uint32
	r1, _, _ := procQueryMemNotification.Call(uintptr(lowMem), uintptr(unsafe.Pointer(&state)))
	return r1 != 0 && state != 0
}

func sampleTracked(roots map[int]string, retained map[int]Process) (SampleData, error) {
	return readSample(roots, samplingRequest{
		retained:   retained,
		withTable:  len(roots) > 0 || len(retained) > 0,
		diagnostic: true,
	})
}

func sampleOwned(request samplingRequest) (SampleData, error) {
	return readSample(nil, request)
}

func readSample(legacyRoots map[int]string, request samplingRequest) (SampleData, error) {
	data := SampleData{Pressure: currentWindowsPressure()}
	if !request.withTable {
		return data, nil
	}
	table, err := snapshotWindowsProcesses()
	if err != nil {
		return data, err
	}
	if request.diagnostic {
		data.HostAgentFamilies = hostAgentFamiliesWindows(table)
	}
	data.Live = make(map[int]int64, len(table))
	for i := range table {
		if table[i].PID > 0 {
			data.Live[table[i].PID] = table[i].Started
		}
	}

	var attributed []Process
	if legacyRoots != nil {
		attributed = attributeProcesses(table, legacyRoots, request.retained)
	} else {
		attributed = attributeOwnedProcesses(table, request.roots, request.retained, request.discover)
	}
	data.Processes = attributed[:0]
	for _, process := range attributed {
		if !request.diagnostic && process.SessionID == "" {
			continue
		}
		if verifyAndSampleWindowsProcess(&process) {
			data.Processes = append(data.Processes, process)
		} else if process.SessionID != "" {
			process.FootprintAvailable, process.CPUAvailable = false, false
			process.Unverified = true
			data.Processes = append(data.Processes, process)
		}
	}
	return data, nil
}

func snapshotWindowsProcesses() ([]Process, error) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, fmt.Errorf("read the process table: %w", err)
	}
	defer windows.CloseHandle(snap)

	var pe windows.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	if err := windows.Process32First(snap, &pe); err != nil {
		return nil, fmt.Errorf("read the process table: %w", err)
	}

	processes := make([]Process, 0, 128)
	for {
		pid := int(pe.ProcessID)
		if pid > 0 {
			var started int64
			if h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pe.ProcessID); err == nil {
				started, _ = queryWindowsProcessStart(h)
				_ = windows.CloseHandle(h)
			}
			if started > 0 {
				processes = append(processes, Process{
					PID:     pid,
					PPID:    int(pe.ParentProcessID),
					Started: started,
					Name:    filepath.Base(windows.UTF16ToString(pe.ExeFile[:])),
				})
			}
		}
		if err := windows.Process32Next(snap, &pe); err != nil {
			break
		}
	}
	return processes, nil
}

func verifyAndSampleWindowsProcess(process *Process) bool {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(process.PID))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)

	var exitCode uint32
	if err := windows.GetExitCodeProcess(h, &exitCode); err != nil || exitCode != winStillActive {
		return false
	}
	var creation, exit, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &creation, &exit, &kernel, &user); err != nil {
		return false
	}
	if creation.Nanoseconds()/1000 != process.Started {
		return false
	}
	process.CPUNanos = (filetimeTo100ns(kernel) + filetimeTo100ns(user)) * 100
	process.CPUAvailable = true

	if memBytes, ok := queryWindowsProcessMemory(h); ok {
		process.Footprint = memBytes
		process.FootprintAvailable = true
	}
	return true
}

func queryWindowsProcessMemory(h windows.Handle) (uint64, bool) {
	if err := procK32GetProcessMemInfo.Find(); err != nil {
		return 0, false
	}
	var pmc winProcessMemoryCountersEx
	pmc.CB = uint32(unsafe.Sizeof(pmc))
	r1, _, _ := procK32GetProcessMemInfo.Call(uintptr(h), uintptr(unsafe.Pointer(&pmc)), uintptr(pmc.CB))
	if r1 == 0 {
		return 0, false
	}
	if pmc.PrivateUsage > 0 {
		return uint64(pmc.PrivateUsage), true
	}
	if pmc.WorkingSetSize > 0 {
		return uint64(pmc.WorkingSetSize), true
	}
	return 0, true
}

func filetimeTo100ns(ft windows.Filetime) uint64 {
	return (uint64(ft.HighDateTime) << 32) | uint64(ft.LowDateTime)
}

func hostAgentFamiliesWindows(table []Process) []HostAgentFamily {
	type familyKey struct {
		executable string
		parentPID  int
	}
	counts := make(map[familyKey]int)
	namesByPID := make(map[int]string, len(table))
	for _, p := range table {
		namesByPID[p.PID] = p.Name
		norm := strings.ToLower(strings.TrimSuffix(p.Name, ".exe"))
		if norm == "claude" || norm == "codex" {
			counts[familyKey{executable: norm, parentPID: p.PPID}]++
		}
	}
	if len(counts) == 0 {
		return nil
	}
	families := make([]HostAgentFamily, 0, len(counts))
	for key, count := range counts {
		families = append(families, HostAgentFamily{
			Executable: key.executable,
			ParentPID:  key.parentPID,
			ParentName: namesByPID[key.parentPID],
			Count:      count,
		})
	}
	slices.SortFunc(families, func(a, b HostAgentFamily) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), cmp.Compare(a.Executable, b.Executable), cmp.Compare(a.ParentPID, b.ParentPID))
	})
	return families[:min(8, len(families))]
}

// ProcessIdentity checks a specific PID independently of the sampler.
// A zero identity with no error means the PID was absent.
func ProcessIdentity(pid int) (Identity, error) {
	if pid <= 0 || pid > 1<<31-1 {
		return Identity{}, fmt.Errorf("invalid process ID %d", pid)
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
			return Identity{}, nil
		}
		return Identity{}, err
	}
	defer windows.CloseHandle(h)

	var exitCode uint32
	if err := windows.GetExitCodeProcess(h, &exitCode); err != nil {
		return Identity{}, err
	}
	if exitCode != winStillActive {
		return Identity{}, nil
	}
	started, ok := queryWindowsProcessStart(h)
	if !ok {
		return Identity{}, fmt.Errorf("unavailable identity for process %d", pid)
	}
	return Identity{PID: pid, Started: started}, nil
}
