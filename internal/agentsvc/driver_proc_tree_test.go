//go:build !ios && !android

package agentsvc

import (
	"context"
	"slices"
	"syscall"
	"testing"
)

func TestDescendantPIDSetAndReapNewDescendants(t *testing.T) {
	entries := []ProcessEntry{
		{PID: 1, PPID: 0, Comm: "launchd"},
		{PID: 100, PPID: 1, Comm: "codex"},
		{PID: 101, PPID: 100, Comm: "preexisting-mcp"},
		{PID: 102, PPID: 101, Comm: "preexisting-worker"},
		{PID: 200, PPID: 100, Comm: "new-shell"},
		{PID: 201, PPID: 200, Comm: "new-go-test"},
		{PID: 999, PPID: 1, Comm: "unrelated"},
	}

	baseline := DescendantPIDSet([]ProcessEntry{
		{PID: 100, PPID: 1},
		{PID: 101, PPID: 100},
		{PID: 102, PPID: 101},
		{PID: 999, PPID: 1},
	}, 100)
	if !baseline[101] || !baseline[102] || baseline[100] || baseline[999] {
		t.Fatalf("unexpected baseline descendant set: %+v", baseline)
	}

	var killed []int
	reaped, err := ReapNewDescendants(
		context.Background(),
		100,
		baseline,
		func(context.Context) ([]ProcessEntry, error) { return entries, nil },
		func(pid int, sig syscall.Signal) error {
			if sig != syscall.SIGTERM {
				t.Fatalf("expected SIGTERM, got %v", sig)
			}
			killed = append(killed, pid)
			return nil
		},
	)
	if err != nil {
		t.Fatalf("ReapNewDescendants: %v", err)
	}
	slices.Sort(killed)
	slices.Sort(reaped)
	if !slices.Equal(killed, []int{200, 201}) || !slices.Equal(reaped, []int{200, 201}) {
		t.Fatalf("reaped=%v killed=%v, want [200 201]", reaped, killed)
	}
}

func TestDescendantTrackerMicrosecondRecordsAndNilSafety(t *testing.T) {
	var nilTracker *DescendantTracker
	nilTracker.RegisterMarker(100, "K=V", 1000)
	nilTracker.MarkWorking(100)
	nilTracker.MarkSettled(100)
	nilTracker.CleanupOnExit(100)
	nilTracker.Stop()

	tr := NewDescendantTracker()
	defer tr.Stop()

	bucket := make(map[trackedProcIdentity]int)
	byPPID := map[int][]ProcessEntry{
		500: {{PID: 501, PPID: 500, PGID: 501, Started: 1_700_000_000_000_000}},
		501: {{PID: 502, PPID: 501, PGID: 501, Started: 1_700_000_000_500_000}},
	}
	recordTrackedDescendantsLocked(500, bucket, byPPID)
	if len(bucket) != 2 {
		t.Fatalf("expected 2 descendant identities captured with microsecond timestamps, got %+v", bucket)
	}
}
