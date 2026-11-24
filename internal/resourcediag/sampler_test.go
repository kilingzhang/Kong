package resourcediag

import "testing"

func TestAttributeProcessesUsesNearestLiveRoot(t *testing.T) {
	processes := []Process{
		{PID: 10, PPID: 1, Started: 100},
		{PID: 20, PPID: 10, Started: 200},
		{PID: 21, PPID: 20, Started: 210},
		{PID: 22, PPID: 10, Started: 220},
		{PID: 30, PPID: 1, Started: 300},
		{PID: 31, PPID: 30, Started: 310},
		{PID: 40, PPID: 1, Started: 450},
		{PID: 41, PPID: 40, Started: 460},
		{PID: 99, PPID: 10, Started: 90},
	}
	roots := map[int]string{10: "kong", 20: "agent"}
	retained := map[int]Process{
		21: {Started: 210, RootPID: 8, RootStarted: 80, Group: "previous-agent"},
		30: {Started: 300, RootPID: 20, RootStarted: 200, Group: "agent"},
		40: {Started: 400, RootPID: 20, RootStarted: 200, Group: "agent"},
	}
	want := map[int]Process{
		10: {RootPID: 10, RootStarted: 100, Group: "kong"},
		20: {RootPID: 20, RootStarted: 200, Group: "agent"},
		21: {RootPID: 20, RootStarted: 200, Group: "agent"},
		22: {RootPID: 10, RootStarted: 100, Group: "kong"},
		30: {RootPID: 20, RootStarted: 200, Group: "agent"},
		31: {RootPID: 20, RootStarted: 200, Group: "agent"},
	}
	got := attributeProcesses(processes, roots, retained)
	if len(got) != len(want) {
		t.Fatalf("got %d attributed processes, want %d: %+v", len(got), len(want), got)
	}
	for _, process := range got {
		root := want[process.PID]
		if process.RootPID != root.RootPID || process.RootStarted != root.RootStarted || process.Group != root.Group {
			t.Errorf("process %d = %+v, want root %+v", process.PID, process, root)
		}
	}
}
