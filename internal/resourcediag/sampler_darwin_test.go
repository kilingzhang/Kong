//go:build darwin && !ios

package resourcediag

import (
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func BenchmarkProtectionSample(b *testing.B) {
	b.Run("NoRoots", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			data, err := sampleOwned(samplingRequest{})
			if err != nil || data.Live != nil {
				b.Fatalf("idle sample unexpectedly read the process table: %v", err)
			}
		}
	})
	b.Run("SleepingRoot", func(b *testing.B) {
		child := exec.Command("/bin/sleep", "60")
		if err := child.Start(); err != nil {
			b.Fatal(err)
		}
		b.Cleanup(func() {
			_ = child.Process.Kill()
			_ = child.Wait()
		})
		id, err := ProcessIdentity(child.Process.Pid)
		if err != nil || id.Started <= 0 {
			b.Fatalf("sleep identity: %+v, %v", id, err)
		}
		request := samplingRequest{withTable: true, roots: map[int]Event{
			id.PID: {PID: id.PID, Started: id.Started, SessionID: "sleeping", Group: "terminal"},
		}}
		b.ReportAllocs()
		var processes int
		for b.Loop() {
			data, err := sampleOwned(request)
			if err != nil || len(data.Processes) != 1 || data.Processes[0].PID != id.PID ||
				data.Processes[0].SessionID != "sleeping" || !data.Processes[0].CPUAvailable || !data.Processes[0].FootprintAvailable {
				b.Fatalf("sleep root not measured: %+v, %v", data.Processes, err)
			}
			processes = len(data.Live)
		}
		b.ReportMetric(float64(processes), "host-pids")
	})
}

func TestSampleCurrentProcess(t *testing.T) {
	pid := os.Getpid()
	sample, err := Sample(map[int]string{pid: "self"})
	if err != nil {
		t.Fatal(err)
	}
	if !sample.SwapAvailable || sample.Pressure == PressureUnknown {
		t.Errorf("host pressure and swap statistics unavailable: %+v", sample)
	}
	for _, process := range sample.Processes {
		if process.PID == pid {
			if process.RootPID != pid || process.RootStarted != process.Started || process.Group != "self" || process.Started <= 0 || process.Name == "" || strings.Contains(process.Name, "/") || !process.FootprintAvailable || process.Footprint == 0 {
				t.Errorf("unexpected process sample: %+v", process)
			}
			if !process.CPUAvailable || process.CPUNanos == 0 {
				t.Errorf("current CPU time is unavailable: %+v", process)
			}
			if identity, err := ProcessIdentity(pid); err != nil || identity != (Identity{PID: pid, Started: process.Started}) {
				t.Errorf("PID lookup = %+v, %v, sampled %+v", identity, err, process)
			}
			return
		}
	}
	t.Fatal("current process missing from the sample")
}

func TestSampleSingleProcess(t *testing.T) {
	pid := os.Getpid()
	process := SampleProcess(pid)
	if process.PID != pid || process.Started <= 0 || !process.CPUAvailable ||
		!process.FootprintAvailable || process.Footprint == 0 {
		t.Fatalf("single process sample = %+v", process)
	}
	if invalid := SampleProcess(0); invalid != (Process{}) {
		t.Fatalf("invalid process sample = %+v", invalid)
	}
}

func TestWatchPressureCanStopRepeatedly(t *testing.T) {
	stop, err := WatchPressure(func() {})
	if err != nil {
		t.Fatal(err)
	}
	stop()
	stop()
}

func TestDarwinProcessCPUCounterUsesNanoseconds(t *testing.T) {
	symbols, err := loadSampler()
	if err != nil {
		t.Fatal(err)
	}
	cpuTime := func() (uint64, time.Duration) {
		t.Helper()
		var native processRusage
		var unixUsage unix.Rusage
		if symbols.processUsage(int32(os.Getpid()), rusageInfoV0, &native) != 0 {
			t.Fatal("proc_pid_rusage failed")
		}
		if err := unix.Getrusage(unix.RUSAGE_SELF, &unixUsage); err != nil {
			t.Fatal(err)
		}
		return symbols.timebase.nanoseconds(native.userTime + native.systemTime), time.Duration(unixUsage.Utime.Nano() + unixUsage.Stime.Nano())
	}
	firstNative, firstUnix := cpuTime()
	deadline := time.Now().Add(200 * time.Millisecond)
	for time.Now().Before(deadline) {
	}
	secondNative, secondUnix := cpuTime()
	want := secondUnix - firstUnix
	got := time.Duration(secondNative - firstNative)
	t.Logf("Mach timebase %d/%d, normalized proc_pid_rusage delta %v, getrusage delta %v",
		symbols.timebase.numer, symbols.timebase.denom, got, want)
	if want < time.Millisecond || (got-want).Abs() > max(2*time.Millisecond, want/10) {
		t.Fatalf("proc_pid_rusage CPU delta %v, getrusage CPU delta %v", got, want)
	}
}
