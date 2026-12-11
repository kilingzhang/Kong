package goal

import (
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
)

func TestFormatStatusHidesObjectiveReferences(t *testing.T) {
	const wire = `<session_reference>{"session_id":"s-1","thread_id":"t-1","agent_type":"codex","server_id":"local","title":"排查设备卡死"}</session_reference>`
	got := FormatStatus(&agentproto.GoalState{Status: StatusActive, Objective: wire + " 完成迁移"}, time.Unix(0, 0))
	if strings.Contains(got, "session_") {
		t.Fatalf("goal status leaked wire text: %q", got)
	}
	if !strings.HasSuffix(got, "排查设备卡死 完成迁移") {
		t.Fatalf("goal status = %q, want it to end with the display objective", got)
	}
}
