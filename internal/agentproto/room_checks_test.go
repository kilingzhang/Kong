package agentproto

import "testing"

func TestLatestChecksKeepEachCommandsLastRun(t *testing.T) {
	got := LatestChecks([]RoomCheck{
		{Command: "go test ./...", Passed: false},
		{Command: "go vet ./...", Passed: true},
		{Command: "pytest -v", Passed: false},
		{Command: "go test ./... ", Passed: true},
		{Command: "pytest -v", Outdated: true},
	})
	if len(got) != 2 || got[0].Command != "go test ./... " || !got[0].Passed || got[1].Command != "go vet ./..." {
		t.Fatalf("latest checks = %+v", got)
	}
}
