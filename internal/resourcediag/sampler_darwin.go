//go:build darwin && !ios

package resourcediag

import (
	"cmp"
	"fmt"
	"os"
	"path"
	"slices"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"golang.org/x/sys/unix"
)

const (
	memoryPressureNormal   = 0x01
	memoryPressureWarning  = 0x02
	memoryPressureCritical = 0x04
	hostVMInfo64           = 4
	rusageInfoV0           = 0
)

// These layouts match RUSAGE_INFO_V0 and HOST_VM_INFO64_REV1_COUNT on macOS.
type processRusage struct {
	_         [16]byte  // UUID
	_         [7]uint64 // CPU, wakeups, page-ins, wired and resident size
	footprint uint64
	_         [2]uint64 // Start and exit absolute times
}

type hostVMStatistics struct {
	_       [14]uint64 // VM page counts through compression counters
	swapIn  uint64
	swapOut uint64
	_       [3]uint64 // Compressor, throttled, external, internal and uncompressed totals
}

type samplerSymbols struct {
	processName  func(int32, *byte, uint32) int32
	processUsage func(int32, int32, *processRusage) int32
	hostStats    func(uint32, int32, *hostVMStatistics, *uint32) int32
	hostPort     uint32
}

var libSystem = sync.OnceValues(func() (uintptr, error) {
	return purego.Dlopen("/usr/lib/libSystem.B.dylib", purego.RTLD_LAZY|purego.RTLD_LOCAL)
})

func loadDarwinFunctions(functions map[string]any) error {
	library, err := libSystem()
	if err != nil {
		return err
	}
	for name, function := range functions {
		symbol, err := purego.Dlsym(library, name)
		if err != nil {
			return fmt.Errorf("load %s: %w", name, err)
		}
		purego.RegisterFunc(function, symbol)
	}
	return nil
}

var loadSampler = sync.OnceValues(func() (samplerSymbols, error) {
	var symbols samplerSymbols
	var hostSelf func() uint32
	err := loadDarwinFunctions(map[string]any{
		"proc_name":         &symbols.processName,
		"proc_pid_rusage":   &symbols.processUsage,
		"host_statistics64": &symbols.hostStats,
		"mach_host_self":    &hostSelf,
	})
	if err == nil {
		// Share one host send right for the lifetime of the sampler.
		symbols.hostPort = hostSelf()
	}
	return symbols, err
})

func sampleTracked(roots map[int]string, retained map[int]Process) (SampleData, error) {
	data := SampleData{Pressure: currentPressure()}
	symbols, err := loadSampler()
	if err != nil {
		return data, err
	}
	var stats hostVMStatistics
	count := uint32(unsafe.Sizeof(stats) / 4)
	if symbols.hostStats(symbols.hostPort, hostVMInfo64, &stats, &count) == 0 && count >= uint32((unsafe.Offsetof(stats.swapOut)+8)/4) {
		pageSize := uint64(os.Getpagesize())
		data.SwapInBytes = stats.swapIn * pageSize
		data.SwapOutBytes = stats.swapOut * pageSize
		data.SwapAvailable = true
	}
	if len(roots) == 0 && len(retained) == 0 {
		return data, nil
	}

	table, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return data, fmt.Errorf("read the process table: %w", err)
	}
	data.HostAgentFamilies = hostAgentFamilies(table, uint32(os.Getuid()))
	processes := make([]Process, 0, len(table))
	for _, item := range table {
		pid, started := int(item.Proc.P_pid), processStart(item)
		if pid > 0 && started > 0 {
			processes = append(processes, Process{
				PID: pid, PPID: int(item.Eproc.Ppid), Started: started,
				Name: unix.ByteSliceToString(item.Proc.P_comm[:]),
			})
		}
	}
	attributed := attributeProcesses(processes, roots, retained)
	data.Processes = attributed[:0]
	for _, process := range attributed {
		var name [256]byte
		if symbols.processName(int32(process.PID), &name[0], uint32(len(name))) > 0 {
			process.Name = path.Base(unix.ByteSliceToString(name[:]))
		}
		var usage processRusage
		if symbols.processUsage(int32(process.PID), rusageInfoV0, &usage) == 0 {
			process.Footprint = usage.footprint
			process.FootprintAvailable = true
		}
		// Ignore processes that exited or whose PID changed owners between the
		// table read and the per-process queries.
		current, err := unix.SysctlKinfoProc("kern.proc.pid", process.PID)
		if err == nil && processStart(*current) == process.Started {
			data.Processes = append(data.Processes, process)
		}
	}
	return data, nil
}

func hostAgentFamilies(table []unix.KinfoProc, realUID uint32) []HostAgentFamily {
	type familyKey struct {
		executable string
		parentPID  int
	}
	counts := make(map[familyKey]int)
	for i := range table {
		item := &table[i]
		if item.Proc.P_pid <= 0 || item.Eproc.Pcred.P_ruid != realUID {
			continue
		}
		name := unix.ByteSliceToString(item.Proc.P_comm[:])
		switch name {
		case "claude", "codex":
			counts[familyKey{executable: name, parentPID: int(item.Eproc.Ppid)}]++
		}
	}
	if len(counts) == 0 {
		return nil
	}

	families := make([]HostAgentFamily, 0, len(counts))
	for key, count := range counts {
		families = append(families, HostAgentFamily{Executable: key.executable, ParentPID: key.parentPID, Count: count})
	}
	slices.SortFunc(families, func(a, b HostAgentFamily) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), cmp.Compare(a.Executable, b.Executable), cmp.Compare(a.ParentPID, b.ParentPID))
	})
	families = families[:min(8, len(families))]

	parents := make(map[int]string, len(families))
	for _, family := range families {
		parents[family.ParentPID] = ""
	}
	for i := range table {
		item := &table[i]
		if pid := int(item.Proc.P_pid); pid > 0 {
			if _, wanted := parents[pid]; wanted {
				parents[pid] = unix.ByteSliceToString(item.Proc.P_comm[:])
			}
		}
	}
	for i := range families {
		families[i].ParentName = parents[families[i].ParentPID]
	}
	return families
}

func processStart(info unix.KinfoProc) int64 {
	return info.Proc.P_starttime.Sec*1_000_000 + int64(info.Proc.P_starttime.Usec)
}

func currentPressure() string {
	level, err := unix.SysctlUint32("kern.memorystatus_vm_pressure_level")
	if err == nil {
		switch level {
		case memoryPressureNormal:
			return PressureNormal
		case memoryPressureWarning:
			return PressureWarning
		case memoryPressureCritical:
			return PressureCritical
		}
	}
	return PressureUnknown
}
