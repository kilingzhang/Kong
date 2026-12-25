package kongproto

import (
	"testing"
	"time"
)

func TestFileSendBudgetGrowsWithTheFile(t *testing.T) {
	if got := FileSendBudget(0); got != FileReplyBudget {
		t.Fatalf("empty file: %v, want %v", got, FileReplyBudget)
	}
	// The slowest link seen carried 41 KB a second. The largest file must fit
	// on it, with room to spare.
	need := time.Duration(MaxUploadTotalBytes/(41<<10)) * time.Second
	if got := FileSendBudget(MaxUploadTotalBytes); got < 2*need {
		t.Fatalf("largest file: %v, want at least twice the %v it takes", got, need)
	}
}

func TestOnlyLargeFileContentLeavesItsLane(t *testing.T) {
	read, _ := LookupMethod("wsfs.read")
	turns, _ := LookupMethod("agent.session.older_turns")
	for _, tc := range []struct {
		spec MethodSpec
		size int64
		want Lane
	}{
		{read, -1, LaneNormal},
		{read, 4 << 10, LaneNormal},
		{read, 512 << 10, LaneBulk},
		{turns, 2 << 20, turns.Lane},
	} {
		if got := tc.spec.DataLane(tc.size); got != tc.want {
			t.Errorf("%s of %d bytes travels at %s, want %s", tc.spec.Name, tc.size, got, tc.want)
		}
	}
}
