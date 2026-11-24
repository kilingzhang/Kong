package resourcediag

import (
	"testing"
	"time"
)

func TestProtectionCPURequiresContinuousMatchedDeltas(t *testing.T) {
	now := time.Now()
	var monitor protectionMonitor
	limits := Limits{Mode: ModeEnforce, CPUPercent: 40, CPUWindow: 4 * time.Second}
	getLimits := func(string) Limits { return limits }
	proc := Process{PID: 50, Started: 100, RootPID: 50, RootStarted: 100,
		SessionID: "a", CPUAvailable: true}
	step := func(delta time.Duration, cpu time.Duration, start int64, available bool) []Exceedance {
		now = now.Add(delta)
		proc.CPUNanos, proc.Started, proc.RootStarted, proc.CPUAvailable = uint64(cpu), start, start, available
		_, events := monitor.evaluate(now, SampleData{Processes: []Process{proc}}, nil, getLimits)
		return events
	}
	for _, events := range [][]Exceedance{
		step(0, 10*time.Second, 100, true),
		step(2*time.Second, 12*time.Second, 100, true),
		step(2*time.Second, 90*time.Second, 101, true),
		step(2*time.Second, 92*time.Second, 101, true),
		step(2*time.Second, 94*time.Second, 101, false),
		step(2*time.Second, 96*time.Second, 101, true),
		step(20*time.Second, 116*time.Second, 101, true),
		step(2*time.Second, 118*time.Second, 101, true),
	} {
		if len(events) != 0 {
			t.Fatalf("unverified CPU window emitted: %+v", events)
		}
	}
	events := step(2*time.Second, 120*time.Second, 101, true)
	if len(events) != 1 || !events[0].CPUExceeded || events[0].CPUPercent != 100 || len(events[0].Processes) != 1 ||
		events[0].Processes[0] != (Identity{PID: 50, Started: 101}) {
		t.Fatalf("unexpected breach: %+v", events)
	}
	if events := step(2*time.Second, 122*time.Second, 101, true); len(events) != 0 {
		t.Fatalf("same breach repeated: %+v", events)
	}
}

func TestProtectionFootprintUsesCurrentSessionAndPressure(t *testing.T) {
	now := time.Now()
	limits := func(string) Limits { return Limits{Mode: ModeObserve, MemoryBytes: 100} }
	data := SampleData{Pressure: PressureWarning, Processes: []Process{
		{PID: 10, Started: 1, SessionID: "a", Footprint: 60, FootprintAvailable: true},
		{PID: 12, Started: 3, SessionID: "a", Footprint: 60, FootprintAvailable: true},
		{PID: 13, Started: 4, SessionID: "a"},
		{PID: 20, Started: 1, SessionID: "b", Footprint: 60, FootprintAvailable: true},
		{PID: 12, Started: 3, SessionID: "a", Footprint: 60, FootprintAvailable: true},
		{PID: 30, Started: 1, Footprint: 5000, FootprintAvailable: true},
	}}
	var monitor protectionMonitor
	readings, events := monitor.evaluate(now, data, nil, limits)
	if len(events) != 0 || !readings["a"].memoryHot || readings["a"].memoryComplete ||
		readings["a"].memory != 120 || readings["b"].memoryHot {
		t.Fatalf("first sample readings %+v, events %+v", readings, events)
	}
	// A process disappears, leaving an unknown reading. This invalidates
	// the first ordinary memory-breach sample.
	process := data.Processes[1]
	data.Processes[1].FootprintAvailable = false
	data.Processes[4].FootprintAvailable = false
	_, events = monitor.evaluate(now.Add(time.Second), data, nil, limits)
	if len(events) != 0 {
		t.Fatalf("unknown reading emitted %+v", events)
	}
	data.Processes[1] = process
	data.Pressure = PressureCritical
	_, events = monitor.evaluate(now.Add(2*time.Second), data, map[turnKey]bool{{"a", "turn"}: true}, limits)
	if len(events) != 1 || events[0].SessionID != "a" || !events[0].MemoryExceeded || events[0].MemoryBytes != 120 ||
		events[0].Mode != ModeObserve || events[0].TurnID != "turn" {
		t.Fatalf("critical sample events: %+v", events)
	}
}

func TestProtectionRecheckDoesNotTreatUnverifiedOwnershipAsExit(t *testing.T) {
	process := Identity{PID: 45, Started: 15}
	event := Exceedance{Limits: Limits{Mode: ModeEnforce, CPUPercent: 100, CPUWindow: time.Second, MemoryBytes: 10},
		Processes: []Identity{process}}
	if got := checkReading(event, nil, sessionReading{}); got.err == nil || got.below {
		t.Fatalf("missing process table: %+v", got)
	}
	if got := checkReading(event, map[int]int64{45: process.Started}, sessionReading{}); got.below {
		t.Fatalf("live but unattributed: %+v", got)
	}
	if got := checkReading(event, map[int]int64{45: 0}, sessionReading{}); got.below {
		t.Fatalf("unknown start: %+v", got)
	}
	if got := checkReading(event, map[int]int64{45: 999}, sessionReading{}); !got.below {
		t.Fatalf("confirmed original exit with PID reuse: %+v", got)
	}
	row := sessionReading{hasProcesses: true, processes: []Identity{process}, memory: 9, memoryComplete: true}
	if got := checkReading(event, map[int]int64{45: process.Started}, row); got.below {
		t.Fatalf("missing CPU baseline: %+v", got)
	}
	row.cpuComplete = true
	if got := checkReading(event, map[int]int64{45: process.Started}, row); !got.below {
		t.Fatalf("fully verified below quota: %+v", got)
	}
}
