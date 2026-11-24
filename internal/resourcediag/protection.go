package resourcediag

import (
	"cmp"
	"math"
	"slices"
	"time"
)

const (
	ModeOff     = "off"
	ModeObserve = "observe"
	ModeEnforce = "enforce"

	memoryConfirmInterval = time.Second
	maxProtectionInterval = 3 * pressureInterval
)

type Limits struct {
	Mode        string        `json:"mode"`
	CPUPercent  float64       `json:"cpu_percent,omitempty"`
	CPUWindow   time.Duration `json:"cpu_window_ns,omitempty"`
	MemoryBytes uint64        `json:"memory_bytes,omitempty"`
}

func (l Limits) cpuEnabled() bool {
	return l.CPUPercent > 0 && !math.IsInf(l.CPUPercent, 0) && l.CPUWindow > 0
}

func (l Limits) enabled() bool {
	return (l.Mode == ModeObserve || l.Mode == ModeEnforce) && (l.cpuEnabled() || l.MemoryBytes > 0)
}

type Identity struct {
	PID     int   `json:"pid"`
	Started int64 `json:"start_unix_us"`
}

type Exceedance struct {
	SessionID        string        `json:"session_id"`
	TurnID           string        `json:"turn_id,omitempty"`
	Mode             string        `json:"mode"`
	At               time.Time     `json:"ts"`
	Limits           Limits        `json:"limits"`
	CPUPercent       float64       `json:"cpu_percent,omitempty"`
	MemoryBytes      uint64        `json:"memory_bytes,omitempty"`
	CPUExceeded      bool          `json:"cpu_exceeded,omitempty"`
	MemoryExceeded   bool          `json:"memory_exceeded,omitempty"`
	CPUIncomplete    bool          `json:"cpu_incomplete,omitempty"`
	MemoryIncomplete bool          `json:"memory_incomplete,omitempty"`
	Processes        []Identity    `json:"processes"`
	MarkerProofs     []MarkerProof `json:"marker_proofs,omitempty"`
}

type protectionTransition struct {
	At          time.Time `json:"ts"`
	Kind        string    `json:"kind"`
	HostID      string    `json:"host_id,omitempty"`
	SessionID   string    `json:"session_id"`
	TurnID      string    `json:"turn_id,omitempty"`
	TriggeredAt time.Time `json:"triggered_at"`
	Phase       string    `json:"phase"`
	Reason      string    `json:"reason,omitempty"`
}

type ProtectionOptions struct {
	HostID string
	Limits func(sessionID string) Limits
	// OnExceeded is called only in enforce mode. It must enqueue the
	// intervention and return without waiting for it.
	OnExceeded func(Exceedance)
}

type sessionReading struct {
	cpu            float64
	memory         uint64
	hasProcesses   bool
	cpuKnown       bool
	cpuComplete    bool
	memoryComplete bool
	memoryKnown    bool
	memoryHot      bool
	processes      []Identity
}

type sessionWindow struct {
	limits      Limits
	cpuFor      time.Duration
	memorySince time.Time
	firedCPU    bool
	firedMemory bool
}

type protectionMonitor struct {
	at       time.Time
	previous map[int]Process
	windows  map[string]sessionWindow
}

func (m *protectionMonitor) invalidate() {
	m.at = time.Time{}
	m.previous = nil
	for id, window := range m.windows {
		window.cpuFor = 0
		window.memorySince = time.Time{}
		m.windows[id] = window
	}
}

func (m *protectionMonitor) evaluate(now time.Time, data SampleData, turns map[turnKey]bool, getLimits func(string) Limits) (map[string]sessionReading, []Exceedance) {
	interval := now.Sub(m.at)
	validInterval := saneInterval(now, m.at, maxProtectionInterval)
	if !validInterval {
		m.invalidate()
	}
	current := make(map[int]Process)
	readings := make(map[string]sessionReading)
	for _, p := range data.Processes {
		if p.SessionID == "" || p.Started <= 0 {
			continue
		}
		if _, counted := current[p.PID]; counted {
			continue
		}
		current[p.PID] = p
		row, exists := readings[p.SessionID]
		if !exists {
			row.hasProcesses, row.cpuComplete, row.memoryComplete = true, true, true
		}
		if !p.Unverified {
			row.processes = append(row.processes, Identity{PID: p.PID, Started: p.Started})
		}
		if p.FootprintAvailable {
			row.memoryKnown = true
			row.memory += p.Footprint
		} else {
			row.memoryComplete = false
		}
		old, seen := m.previous[p.PID]
		if validInterval && seen && p.Started == old.Started && p.SessionID == old.SessionID &&
			p.RootPID == old.RootPID && p.RootStarted == old.RootStarted &&
			p.CPUAvailable && old.CPUAvailable && p.CPUNanos >= old.CPUNanos {
			row.cpu += 100 * float64(p.CPUNanos-old.CPUNanos) / float64(interval)
			row.cpuKnown = true
		} else {
			row.cpuComplete = false
		}
		readings[p.SessionID] = row
	}
	m.at, m.previous = now, current

	nextWindows := make(map[string]sessionWindow)
	var exceeded []Exceedance
	for id, row := range readings {
		limits := getLimits(id)
		if !limits.enabled() {
			continue
		}
		window := m.windows[id]
		samePolicy := window.limits == limits
		if !samePolicy {
			window = sessionWindow{limits: limits}
		}
		cpuHot := limits.cpuEnabled() && row.cpuKnown && row.cpu > limits.CPUPercent
		if cpuHot && samePolicy {
			window.cpuFor += interval
		} else {
			window.cpuFor = 0
			if row.cpuComplete {
				window.firedCPU = false
			}
		}
		cpuExceeded := cpuHot && window.cpuFor >= limits.CPUWindow
		row.memoryHot = limits.MemoryBytes > 0 && row.memory > limits.MemoryBytes
		readings[id] = row
		memoryExceeded := false
		if row.memoryHot {
			memoryExceeded = data.Pressure == PressureCritical ||
				(!window.memorySince.IsZero() && now.Sub(window.memorySince) >= memoryConfirmInterval)
			if window.memorySince.IsZero() {
				window.memorySince = now
			}
		} else {
			window.memorySince = time.Time{}
			if row.memoryComplete {
				window.firedMemory = false
			}
		}
		if (cpuExceeded || memoryExceeded) && !window.firedCPU && !window.firedMemory {
			slices.SortFunc(row.processes, func(a, b Identity) int { return cmp.Compare(a.PID, b.PID) })
			exceeded = append(exceeded, Exceedance{
				SessionID: id, TurnID: uniqueActiveTurn(turns, id), Mode: limits.Mode, At: now.UTC(), Limits: limits,
				CPUPercent: row.cpu, MemoryBytes: row.memory, CPUExceeded: cpuExceeded, MemoryExceeded: memoryExceeded,
				CPUIncomplete: !row.cpuComplete, MemoryIncomplete: !row.memoryComplete,
				Processes: row.processes,
			})
		}
		window.firedCPU = window.firedCPU || cpuExceeded
		window.firedMemory = window.firedMemory || memoryExceeded
		nextWindows[id] = window
	}
	m.windows = nextWindows
	return readings, exceeded
}

func (m *protectionMonitor) needsMemoryConfirmation() bool {
	for _, window := range m.windows {
		if !window.memorySince.IsZero() && !window.firedMemory {
			return true
		}
	}
	return false
}

func uniqueActiveTurn(turns map[turnKey]bool, id string) string {
	var turn string
	for key := range turns {
		if key.session == id {
			if turn != "" && turn != key.turn {
				return ""
			}
			turn = key.turn
		}
	}
	return turn
}

func saneInterval(now, previous time.Time, maxGap time.Duration) bool {
	if previous.IsZero() {
		return false
	}
	elapsed := now.Sub(previous)
	wallElapsed := now.Round(0).Sub(previous.Round(0))
	return elapsed > 0 && elapsed <= maxGap && (wallElapsed-elapsed).Abs() <= time.Second
}
