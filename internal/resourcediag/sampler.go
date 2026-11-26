// Package resourcediag provides native process-tree resource attribution and pressure monitoring.
// Active spec: docs/specs/resource-protection.md
package resourcediag

import "errors"

var errSamplerUnavailable = errors.New("resource sampling is unavailable on this platform")

const (
	PressureNormal   = "normal"
	PressureWarning  = "warning"
	PressureCritical = "critical"
	PressureUnknown  = "unknown"
)

// Process is a process attributed to a registered root, including the root itself.
type Process struct {
	PID, PPID int
	// Started and RootStarted are Unix microseconds. Pair each with its PID.
	Started, RootStarted      int64
	RootPID                   int
	Name, Group               string
	SessionID, TurnID, ToolID string
	CPUNanos                  uint64
	CPUAvailable              bool
	OwnershipConflict         bool
	Unverified                bool
	recoveredMarker           bool
	// Footprint is the physical memory footprint in bytes.
	Footprint          uint64
	FootprintAvailable bool
}

// HostAgentFamily counts CLI processes sharing a parent in the sampled process
// table. It carries no Kong ownership or memory attribution.
type HostAgentFamily struct {
	Executable string `json:"executable"`
	ParentPID  int    `json:"parent_pid"`
	ParentName string `json:"parent_name,omitempty"`
	Count      int    `json:"count"`
}

type SampleData struct {
	Processes         []Process
	HostAgentFamilies []HostAgentFamily
	Pressure          string
	// Swap counters are pages transferred since boot, expressed in bytes.
	SwapInBytes, SwapOutBytes uint64
	SwapAvailable             bool
	// Live records process identities independently of metric availability.
	// A nil table means the batch did not inspect process identities.
	Live map[int]int64
}

// Sample collects current pressure and metrics for the given roots and their descendants.
func Sample(roots map[int]string) (SampleData, error) {
	return SampleTracked(roots, nil)
}

// SampleTracked also follows previously attributed processes that have been
// reparented. Their PID and start time must still match. Current registered
// ancestry takes precedence over retained attribution.
func SampleTracked(roots map[int]string, retained map[int]Process) (SampleData, error) {
	return sampleTracked(roots, retained)
}

type MarkerOwnership struct {
	SessionID string
	Conflict  bool
	// recoveredGroup identifies a marker revalidated for this sample only.
	recoveredGroup string
}

type samplingRequest struct {
	roots      map[int]Event
	retained   map[int]Process
	discover   func([]Process, map[int]Event) map[int]MarkerOwnership
	withTable  bool
	diagnostic bool
}

func attributeProcesses(processes []Process, roots map[int]string, retained map[int]Process) []Process {
	byPID := make(map[int]int, len(processes))
	children := make(map[int][]int, len(processes))
	for i, process := range processes {
		byPID[process.PID] = i
		children[process.PPID] = append(children[process.PPID], i)
	}
	queue := make([]int, 0, len(roots)+len(retained))
	assign := func(index int, root Process) {
		processes[index].Group = root.Group
		processes[index].RootPID = root.RootPID
		processes[index].RootStarted = root.RootStarted
		queue = append(queue, index)
	}
	propagate := func(first int) {
		for head := first; head < len(queue); head++ {
			parent := processes[queue[head]]
			for _, index := range children[parent.PID] {
				child := processes[index]
				if child.RootPID == 0 && child.Started >= parent.Started {
					assign(index, parent)
				}
			}
		}
	}
	for pid, group := range roots {
		if index, ok := byPID[pid]; ok {
			assign(index, Process{Group: group, RootPID: pid, RootStarted: processes[index].Started})
		}
	}
	propagate(0)
	firstRetained := len(queue)
	for pid, previous := range retained {
		if index, ok := byPID[pid]; ok && previous.RootPID > 0 && processes[index].RootPID == 0 && processes[index].Started == previous.Started {
			assign(index, previous)
		}
	}
	propagate(firstRetained)
	result := make([]Process, 0, len(queue))
	for _, process := range processes {
		if process.RootPID != 0 {
			result = append(result, process)
		}
	}
	return result
}
