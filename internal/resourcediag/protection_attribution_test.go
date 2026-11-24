package resourcediag

import "testing"

func TestProtectionAttributionUsesVerifiedRootsMarkersAndReparenting(t *testing.T) {
	table := []Process{
		{PID: 1, Started: 10},
		{PID: 2, PPID: 1, Started: 20},
		{PID: 3, PPID: 2, Started: 30},
		{PID: 4, PPID: 2, Started: 40},
		{PID: 5, PPID: 4, Started: 50},
		{PID: 6, PPID: 2, Started: 60},
		{PID: 7, PPID: 6, Started: 70},
		{PID: 8, PPID: 1, Started: 80},
		{PID: 9, PPID: 8, Started: 90},
		{PID: 10, PPID: 1, Started: 100},
	}
	roots := map[int]Event{
		1:  {Group: "server", Started: 10},
		2:  {Group: "codex", Started: 20},
		4:  {Group: "terminal", SessionID: "b", Started: 40},
		10: {Group: "terminal", SessionID: "b", Started: 99},
	}
	retained := map[int]Process{
		8: {PID: 8, Started: 80, RootPID: 12, RootStarted: 11, SessionID: "a", Group: "codex"},
	}
	discover := func(_ []Process, verified map[int]Event) map[int]MarkerOwnership {
		if _, stale := verified[10]; stale {
			t.Fatal("offered a reused PID for marker lookup")
		}
		return map[int]MarkerOwnership{3: {SessionID: "a"}, 6: {Conflict: true}}
	}
	got := attributeOwnedProcesses(table, roots, retained, discover)
	want := map[int]string{3: "a", 4: "b", 5: "b", 8: "a", 9: "a"}
	for _, process := range got {
		if process.SessionID != want[process.PID] {
			t.Errorf("PID %d owner = %q, want %q", process.PID, process.SessionID, want[process.PID])
		}
		delete(want, process.PID)
	}
	if len(want) != 0 {
		t.Fatalf("missing owned processes: %+v", want)
	}
}

func TestProtectionAttributionDropsOldTerminalBinding(t *testing.T) {
	table := []Process{
		{PID: 10, Started: 10},
		{PID: 20, PPID: 10, Started: 20},
		{PID: 22, Started: 22}, // A previously attributed, reparented child.
	}
	retained := map[int]Process{
		20: {PID: 20, Started: 20, RootPID: 10, RootStarted: 10, SessionID: "old"},
		22: {PID: 22, Started: 22, RootPID: 10, RootStarted: 10, SessionID: "old"},
	}
	for _, owner := range []string{"new", ""} {
		roots := map[int]Event{10: {Group: "terminal", Started: 10, SessionID: owner}}
		got := attributeOwnedProcesses(append([]Process(nil), table...), roots, retained, nil)
		if len(got) != 2 || got[0].SessionID != owner || got[1].SessionID != owner {
			t.Fatalf("terminal owner %q retains previous session: %+v", owner, got)
		}
	}
}
