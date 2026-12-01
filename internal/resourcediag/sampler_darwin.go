//go:build darwin && !ios

package resourcediag

import (
	"cmp"
	"errors"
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
	_          [16]byte // UUID
	userTime   uint64   // CPU time in nanoseconds
	systemTime uint64
	_          [5]uint64 // Wakeups, page-ins, wired and resident size
	footprint  uint64
	_          [2]uint64 // Start and exit absolute times
}

type hostVMStatistics struct {
	free     uint32
	_        uint32 // Active pages
	inactive uint32
	_        uint32     // Wired pages
	_        [12]uint64 // Zero fills through compressions
	swapIn   uint64
	swapOut  uint64
	_        [3]uint64 // Compressor, throttled, external, internal and uncompressed totals
}

type machTimebase struct {
	numer uint32
	denom uint32
}

func (t machTimebase) nanoseconds(ticks uint64) uint64 {
	numer, denom := uint64(t.numer), uint64(t.denom)
	return (ticks/denom)*numer + (ticks%denom)*numer/denom
}

type samplerSymbols struct {
	processName  func(int32, *byte, uint32) int32
	processUsage func(int32, int32, *processRusage) int32
	hostStats    func(uint32, int32, *hostVMStatistics, *uint32) int32
	hostPort     uint32
	timebase     machTimebase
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
	var timebaseInfo func(*machTimebase) int32
	err := loadDarwinFunctions(map[string]any{
		"proc_name":          &symbols.processName,
		"proc_pid_rusage":    &symbols.processUsage,
		"host_statistics64":  &symbols.hostStats,
		"mach_host_self":     &hostSelf,
		"mach_timebase_info": &timebaseInfo,
	})
	if err != nil {
		return symbols, err
	}
	if code := timebaseInfo(&symbols.timebase); code != 0 || symbols.timebase.denom == 0 || symbols.timebase.numer == 0 {
		return symbols, fmt.Errorf("read Mach timebase: code %d", code)
	}
	// Share one host send right for the lifetime of the sampler.
	symbols.hostPort = hostSelf()
	return symbols, nil
})

// AvailableMemoryBytes estimates immediately available RAM from free and inactive
// pages. The kernel already includes speculative pages in the free count.
func AvailableMemoryBytes() uint64 {
	symbols, err := loadSampler()
	if err != nil {
		return 0
	}
	var stats hostVMStatistics
	count := uint32(unsafe.Sizeof(stats) / 4)
	if symbols.hostStats(symbols.hostPort, hostVMInfo64, &stats, &count) != 0 || count < 4 {
		return 0
	}
	return (uint64(stats.free) + uint64(stats.inactive)) * uint64(os.Getpagesize())
}

func sampleTracked(roots map[int]string, retained map[int]Process) (SampleData, error) {
	return readSample(roots, samplingRequest{retained: retained, withTable: len(roots) > 0 || len(retained) > 0, diagnostic: true})
}

func sampleOwned(request samplingRequest) (SampleData, error) {
	return readSample(nil, request)
}

func readSample(legacyRoots map[int]string, request samplingRequest) (SampleData, error) {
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
	if !request.withTable {
		return data, nil
	}

	table, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return data, fmt.Errorf("read the process table: %w", err)
	}
	if request.diagnostic {
		data.HostAgentFamilies = hostAgentFamilies(table, uint32(os.Getuid()))
	}
	data.Live = make(map[int]int64, len(table))
	processes := make([]Process, 0, len(table))
	for i := range table {
		item := &table[i]
		pid, started := int(item.Proc.P_pid), processStart(*item)
		if pid > 0 {
			data.Live[pid] = started
		}
		if pid > 0 && started > 0 {
			process := Process{PID: pid, PPID: int(item.Eproc.Ppid), Started: started}
			if request.diagnostic {
				process.Name = unix.ByteSliceToString(item.Proc.P_comm[:])
			}
			processes = append(processes, process)
		}
	}
	var attributed []Process
	if legacyRoots != nil {
		attributed = attributeProcesses(processes, legacyRoots, request.retained)
	} else {
		attributed = attributeOwnedProcesses(processes, request.roots, request.retained, request.discover)
	}
	data.Processes = attributed[:0]
	for _, process := range attributed {
		if !request.diagnostic && process.SessionID == "" {
			continue
		}
		var name [256]byte
		if request.diagnostic && symbols.processName(int32(process.PID), &name[0], uint32(len(name))) > 0 {
			process.Name = path.Base(unix.ByteSliceToString(name[:]))
		}
		symbols.readProcessUsage(&process)
		// Ignore processes that exited or whose PID changed owners between the
		// table read and the per-process queries.
		current, err := unix.SysctlKinfoProc("kern.proc.pid", process.PID)
		if err == nil && processStart(*current) == process.Started {
			if process.Name == "" {
				process.Name = unix.ByteSliceToString(current.Proc.P_comm[:])
			}
			data.Processes = append(data.Processes, process)
		} else if process.SessionID != "" {
			// Retain the table identity as unknown for this reading, so a
			// racing exit or failed query cannot prove a healthy total.
			process.FootprintAvailable, process.CPUAvailable = false, false
			process.Unverified = true
			data.Processes = append(data.Processes, process)
		}
	}
	return data, nil
}

// SampleProcess reads CPU time and physical memory for a single macOS process.
// Its identity is checked on both sides of the usage query.
func SampleProcess(pid int) Process {
	identity, err := ProcessIdentity(pid)
	if err != nil || identity.PID == 0 {
		return Process{}
	}
	symbols, err := loadSampler()
	if err != nil {
		return Process{}
	}
	process := Process{PID: pid, Started: identity.Started}
	symbols.readProcessUsage(&process)
	if current, err := ProcessIdentity(pid); err != nil || current != identity {
		return Process{}
	}
	return process
}

func (symbols samplerSymbols) readProcessUsage(process *Process) {
	var usage processRusage
	if symbols.processUsage(int32(process.PID), rusageInfoV0, &usage) == 0 {
		process.Footprint = usage.footprint
		process.FootprintAvailable = true
		process.CPUNanos = symbols.timebase.nanoseconds(usage.userTime + usage.systemTime)
		process.CPUAvailable = true
	}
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

// ProcessIdentity checks a specific PID independently of the sampler.
// A zero identity with no error means the PID was absent.
func ProcessIdentity(pid int) (Identity, error) {
	if pid <= 0 || pid > 1<<31-1 {
		return Identity{}, fmt.Errorf("invalid process ID %d", pid)
	}
	rows, err := unix.SysctlKinfoProcSlice("kern.proc.pid", pid)
	if errors.Is(err, unix.ESRCH) || (err == nil && len(rows) == 0) {
		return Identity{}, nil
	}
	if err != nil {
		return Identity{}, err
	}
	if len(rows) != 1 || int(rows[0].Proc.P_pid) != pid || processStart(rows[0]) <= 0 {
		return Identity{}, fmt.Errorf("unavailable identity for process %d", pid)
	}
	return Identity{PID: pid, Started: processStart(rows[0])}, nil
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
