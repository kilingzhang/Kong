//go:build !ios && !android

package claude

import (
	"encoding/json"
	"testing"

	"github.com/kilingzhang/claude-sdk-go/protocol"
	"kong/internal/agentproto"
)

func TestClaudeResumedSubagentKeepsRunningAfterSendMessageAck(t *testing.T) {
	s := &Session{sessionID: "sess-subagent-resume", nativeThreadID: "native-subagent-resume", driver: &Driver{}}
	s.turn.activeTurnID = "turn-1"
	const (
		taskID      = "a44c0ed810da9e4f3"
		launchTool  = "toolu_launch_math"
		resumeTool  = "toolu_send_message"
		resumeAck   = `{"success":true,"message":"Resuming agent a44c0ed","resumedAgentId":"a44c0ed810da9e4f3"}`
		firstResult = `"Initial audit complete."`
	)

	s.handleTaskStartedFrame("turn-1", "native-subagent-resume", protocol.TaskStartedFrame{
		TaskID:         taskID,
		ToolUseID:      launchTool,
		TaskType:       "local_agent",
		Description:    "Audit src/math.ts",
		IsBackgrounded: true,
	})
	s.onClaudeSubagentToolResultSettle(launchTool, false, nil, json.RawMessage(firstResult))

	s.mu.Lock()
	firstRun := s.tasks.subagents[taskID]
	settled := firstRun != nil && agentproto.IsSubagentSettledStatus(firstRun.status)
	s.mu.Unlock()
	if !settled || s.RunningBackgroundTaskCount() != 0 {
		t.Fatalf("expected the first run to settle, status=%v bg=%d", firstRun, s.RunningBackgroundTaskCount())
	}

	s.turn.activeTurnID = "turn-2"
	s.handleTaskStartedFrame("turn-2", "native-subagent-resume", protocol.TaskStartedFrame{
		TaskID:         taskID,
		ToolUseID:      resumeTool,
		TaskType:       "local_agent",
		Description:    "Audit src/math.ts",
		IsBackgrounded: true,
	})

	if protocol.ToolResultSettlesSubagent(false, json.RawMessage(resumeAck), nil) {
		t.Fatal("SendMessage resume ACK must not settle the subagent")
	}

	s.mu.Lock()
	sub := s.tasks.subagents[taskID]
	status := ""
	if sub != nil {
		status = sub.status
	}
	s.mu.Unlock()
	if status != agentproto.SubagentStatusRunning {
		t.Fatalf("resumed subagent status = %q, want running", status)
	}
	if s.RunningBackgroundTaskCount() != 1 {
		t.Fatalf("resumed subagent must stay counted as background work, got %d", s.RunningBackgroundTaskCount())
	}
	if sub != nil && sub.toolUseID != launchTool {
		t.Fatalf("resumed subagent launch tool_use id = %q, want %q", sub.toolUseID, launchTool)
	}
}
