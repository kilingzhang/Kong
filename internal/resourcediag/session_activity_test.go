package resourcediag

import (
	"testing"
	"time"
)

func TestSessionActivitySingleCoreSpinAndIdleDetection(t *testing.T) {
	prevStatic := activityStaticWindow
	activityStaticWindow = 5 * time.Second
	t.Cleanup(func() { activityStaticWindow = prevStatic })

	base := time.Now()
	var tracker activityTracker

	step := func(at time.Time, procs ...Process) map[string]SessionActivity {
		return tracker.update(at, SampleData{Processes: procs})
	}

	spinCPU := uint64(0)
	spinProc := func(cpu time.Duration, mem uint64) Process {
		return Process{
			PID: 97228, Started: 1000, Name: "python3.12", SessionID: "s-spin",
			CPUAvailable: true, CPUNanos: uint64(cpu),
			FootprintAvailable: true, Footprint: mem,
		}
	}
	idleProc := func(cpu time.Duration, mem uint64) Process {
		return Process{
			PID: 97229, Started: 1001, Name: "sleep", SessionID: "s-idle",
			CPUAvailable: true, CPUNanos: uint64(cpu),
			FootprintAvailable: true, Footprint: mem,
		}
	}

	// Sample 0 establishes baseline.
	got := step(base, spinProc(0, 10<<20), idleProc(0, 4<<20))
	if got["s-spin"].SingleCoreSpinFor != 0 || got["s-idle"].IdleHungFor != 0 {
		t.Fatalf("unexpected initial accumulation: %+v", got)
	}

	// Before activityStaticWindow (4s), neither spin nor idle accumulates.
	for i := 1; i <= 2; i++ {
		spinCPU += uint64(2 * time.Second)
		got = step(base.Add(time.Duration(i*2)*time.Second), spinProc(time.Duration(spinCPU), 10<<20), idleProc(0, 4<<20))
		if got["s-spin"].SingleCoreSpinFor != 0 || got["s-idle"].IdleHungFor != 0 {
			t.Fatalf("must not accumulate before static window at step %d: %+v", i, got)
		}
	}

	// Past static window: single-core spin (100% CPU) and idle hang (0% CPU) accumulate.
	spinCPU += uint64(2 * time.Second)
	got = step(base.Add(6*time.Second), spinProc(time.Duration(spinCPU), 10<<20), idleProc(0, 4<<20))
	if got["s-spin"].SingleCoreSpinFor != 2*time.Second || got["s-spin"].TopProcessName != "python3.12" || got["s-spin"].TopProcessPID != 97228 {
		t.Fatalf("expected SingleCoreSpinFor=2s for s-spin, got %+v", got["s-spin"])
	}
	if got["s-idle"].IdleHungFor != 2*time.Second || got["s-idle"].TopProcessName != "sleep" {
		t.Fatalf("expected IdleHungFor=2s for s-idle, got %+v", got["s-idle"])
	}

	// Unverified or exited processes are evicted and do not leak.
	got = step(base.Add(8*time.Second), Process{
		PID: 97228, Started: 1000, Name: "python3.12", SessionID: "s-spin", Unverified: true,
	})
	if len(got) != 0 || len(tracker.sessions) != 0 {
		t.Fatalf("expected unverified/exited sessions evicted, got out=%+v tracked=%d", got, len(tracker.sessions))
	}
}

func TestSessionActivityActiveBuildResetsStallCounters(t *testing.T) {
	prevStatic := activityStaticWindow
	activityStaticWindow = 3 * time.Second
	t.Cleanup(func() { activityStaticWindow = prevStatic })

	base := time.Now()
	var tracker activityTracker

	p1 := Process{PID: 10, Started: 100, Name: "go", SessionID: "s-build", CPUAvailable: true, FootprintAvailable: true, Footprint: 50 << 20}
	tracker.update(base, SampleData{Processes: []Process{p1}})

	// Accumulate 2s of static 100% CPU first.
	p1.CPUNanos = uint64(2 * time.Second)
	tracker.update(base.Add(2*time.Second), SampleData{Processes: []Process{p1}})
	p1.CPUNanos = uint64(4 * time.Second)
	got := tracker.update(base.Add(4*time.Second), SampleData{Processes: []Process{p1}})
	if got["s-build"].SingleCoreSpinFor != 2*time.Second {
		t.Fatalf("expected initial spin accumulation 2s, got %+v", got["s-build"])
	}

	// Spawning a child PID resets spin counter.
	p1.CPUNanos = uint64(6 * time.Second)
	p2 := Process{PID: 11, Started: 105, Name: "compile", SessionID: "s-build", CPUAvailable: true, FootprintAvailable: true, Footprint: 20 << 20}
	got = tracker.update(base.Add(6*time.Second), SampleData{Processes: []Process{p1, p2}})
	if got["s-build"].SingleCoreSpinFor != 0 {
		t.Fatalf("expected child process spawn to reset spin counter, got %+v", got["s-build"])
	}

	// Multi-core work (> 125% total CPU) does not accumulate spin even after static window.
	p1.CPUNanos = uint64(10 * time.Second)
	p2.CPUNanos = uint64(4 * time.Second)
	got = tracker.update(base.Add(8*time.Second), SampleData{Processes: []Process{p1, p2}})
	p1.CPUNanos = uint64(14 * time.Second)
	p2.CPUNanos = uint64(8 * time.Second)
	got = tracker.update(base.Add(10*time.Second), SampleData{Processes: []Process{p1, p2}})
	if got["s-build"].SingleCoreSpinFor != 0 || got["s-build"].IdleHungFor != 0 || got["s-build"].TotalCPUPercent < 300 {
		t.Fatalf("expected active multi-core build to avoid spin/idle counters, got %+v", got["s-build"])
	}

	// Memory growth (> 5%) resets idle counter.
	p3 := Process{PID: 20, Started: 200, Name: "ld", SessionID: "s-mem", CPUAvailable: true, FootprintAvailable: true, Footprint: 100 << 20}
	tracker.update(base.Add(12*time.Second), SampleData{Processes: []Process{p3}})
	tracker.update(base.Add(14*time.Second), SampleData{Processes: []Process{p3}})
	got = tracker.update(base.Add(16*time.Second), SampleData{Processes: []Process{p3}})
	if got["s-mem"].IdleHungFor != 2*time.Second {
		t.Fatalf("expected idle accumulation before memory shift, got %+v", got["s-mem"])
	}
	p3.Footprint = 120 << 20
	got = tracker.update(base.Add(18*time.Second), SampleData{Processes: []Process{p3}})
	if got["s-mem"].IdleHungFor != 0 {
		t.Fatalf("expected memory growth to reset idle counter, got %+v", got["s-mem"])
	}
}

func TestRecorderSessionActivityExpiryAndNilSafety(t *testing.T) {
	var nilRec *Recorder
	if _, ok := nilRec.SessionActivity("s1"); ok {
		t.Fatal("nil Recorder must return ok=false")
	}

	rec := &Recorder{
		sessionActivity: map[string]SessionActivity{
			"fresh": {SampledAt: time.Now(), ProcessCount: 1, TopProcessName: "go"},
			"stale": {SampledAt: time.Now().Add(-maxActivityInterval - time.Second), ProcessCount: 1},
		},
	}
	act, ok := rec.SessionActivity("fresh")
	if !ok || act.TopProcessName != "go" {
		t.Fatalf("expected fresh SessionActivity, got ok=%v act=%+v", ok, act)
	}
	if _, ok := rec.SessionActivity("stale"); ok {
		t.Fatal("expected stale SessionActivity to be rejected")
	}
	if _, ok := rec.SessionActivity(""); ok {
		t.Fatal("empty sessionID must return ok=false")
	}
}
