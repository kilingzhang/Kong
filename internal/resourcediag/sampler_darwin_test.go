//go:build darwin && !ios

package resourcediag

import (
	"os"
	"strings"
	"testing"
)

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
			return
		}
	}
	t.Fatal("current process missing from the sample")
}

func TestWatchPressureCanStopRepeatedly(t *testing.T) {
	stop, err := WatchPressure(func() {})
	if err != nil {
		t.Fatal(err)
	}
	stop()
	stop()
}
