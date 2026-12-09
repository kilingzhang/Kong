//go:build !ios && !android

package resourcediag

import "testing"

func TestDescendantPIDSetAtDepthExcludesDirectChildren(t *testing.T) {
	entries := []ProcEntry{
		{PID: 100, PPID: 1},
		{PID: 101, PPID: 100},
		{PID: 102, PPID: 101},
		{PID: 103, PPID: 102},
		{PID: 200, PPID: 1},
	}
	got := descendantPIDSetAtDepth(entries, 100, 2)
	if got[101] {
		t.Fatal("direct child must be excluded from service descendants")
	}
	if !got[102] || !got[103] {
		t.Fatalf("expected grandchildren and deeper descendants, got %+v", got)
	}
	if got[200] {
		t.Fatal("unrelated process must be excluded")
	}
}

func TestDescendantPIDSetAtDepthHandlesMissingRoot(t *testing.T) {
	got := descendantPIDSetAtDepth([]ProcEntry{{PID: 2, PPID: 1}}, 99, 2)
	if len(got) != 0 {
		t.Fatalf("expected no descendants, got %+v", got)
	}
}

func TestMatchListeningDescendantPIDsRespectsDepth(t *testing.T) {
	table := []ProcEntry{
		{PID: 100, PPID: 1},
		{PID: 101, PPID: 100},
		{PID: 102, PPID: 101},
	}
	listeners := []ListeningPort{
		{PID: 101, Port: 3000},
		{PID: 102, Port: 5173},
	}
	if got := matchListeningDescendantPIDs(table, listeners, 100, 2); len(got) != 1 || got[0] != 102 {
		t.Fatalf("minDepth 2 = %+v, want [102]", got)
	}
	if got := matchListeningDescendantPIDs(table, listeners, 100, 1); len(got) != 2 {
		t.Fatalf("minDepth 1 = %+v, want both listeners", got)
	}
}

func TestMatchListeningDescendantPIDsProtectsProcessGroupMembers(t *testing.T) {
	table := []ProcEntry{
		{PID: 100, PPID: 1, PGID: 100},
		// The shell exited, so the dev server was reparented, but it is still
		// in the provider's process group and a group kill would terminate it.
		{PID: 150, PPID: 1, PGID: 100},
		{PID: 200, PPID: 1, PGID: 200},
	}
	listeners := []ListeningPort{
		{PID: 150, Port: 3000},
		{PID: 200, Port: 4000},
	}
	got := matchListeningDescendantPIDs(table, listeners, 100, 2)
	if len(got) != 1 || got[0] != 150 {
		t.Fatalf("protected listeners = %+v, want [150]", got)
	}
}

func TestMatchListeningDescendantPIDsNoDescendants(t *testing.T) {
	table := []ProcEntry{{PID: 100, PPID: 1}}
	if got := matchListeningDescendantPIDs(table, []ListeningPort{{PID: 200, Port: 8080}}, 100, 1); len(got) != 0 {
		t.Fatalf("unexpected listeners %+v", got)
	}
}
