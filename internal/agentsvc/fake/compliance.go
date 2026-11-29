//go:build !ios && !android

// Active spec: docs/specs/scheduling-and-sessions.md

package fake

import (
	"context"
	"strings"

	"github.com/kilingzhang/fake-agent-sdk-go/fakeagent"
)

func newComplianceClient() *fakeagent.Client {
	return fakeagent.NewClient(fakeagent.ClientConfig{
		Capabilities: fakeagent.DefaultCapabilities(),
		Models: []fakeagent.ModelInfo{
			{
				ID:               "fake-gpt-5",
				Model:            "fake-gpt-5",
				DisplayName:      "Fake GPT-5",
				IsDefault:        true,
				DefaultEffort:    "medium",
				SupportedEfforts: []string{"low", "medium", "high"},
				InputModalities:  []string{"text", "image"},
			},
		},
		DefaultTurn: runComplianceScript,
	})
}

func runComplianceScript(ctx context.Context, ctrl *fakeagent.TurnController) {
	switch strings.TrimSpace(ctrl.Input().Prompt) {
	case "compliance:interleave":
		ctrl.EmitThoughtDelta("th-1", "Checking workspace", "Checking workspace...")
		ctrl.CompleteThought("th-1", "Checking workspace", "Checking workspace...", 25)

		var zero int32
		ctrl.EmitCommand(fakeagent.CommandEvent{
			ItemID:  "cmd-1",
			Command: "ls -la",
			Status:  "running",
		})
		ctrl.EmitCommandOutputDelta("cmd-1", "README.md\n")
		ctrl.EmitCommand(fakeagent.CommandEvent{
			ItemID:     "cmd-1",
			Command:    "ls -la",
			Output:     "README.md\n",
			Status:     "completed",
			ExitCode:   &zero,
			DurationMs: 15,
		})

		ctrl.EmitThoughtDelta("th-2", "Synthesizing", "Preparing response...")
		ctrl.CompleteThought("th-2", "Synthesizing", "Preparing response...", 20)
		ctrl.EmitTextDelta("msg-1", "final_answer", "Found README.md.")
		ctrl.CompleteText("msg-1", "final_answer", "Found README.md.")
		ctrl.Complete()

	case "compliance:interrupt":
		ctrl.EmitThoughtDelta("th-int", "Working", "Long step...")
		if err := ctrl.AwaitInterrupt(ctx); err != nil {
			ctrl.CompleteInterrupted()
			return
		}
		ctrl.Complete()

	case "compliance:steer":
		ctrl.EmitThoughtDelta("th-st", "Initial plan", "Starting...")
		in, err := ctrl.AwaitSteer(ctx)
		if err != nil {
			ctrl.CompleteInterrupted()
			return
		}
		ctrl.CompleteThought("th-st", "Initial plan", "Starting...", 10)
		reply := "Steered: " + strings.TrimSpace(in.Prompt)
		ctrl.EmitTextDelta("msg-st", "final_answer", reply)
		ctrl.CompleteText("msg-st", "final_answer", reply)
		ctrl.Complete()

	case "compliance:error":
		ctrl.Fail("synthetic upstream failure")

	default:
		ctrl.EmitTextDelta("msg-default", "final_answer", "ok")
		ctrl.CompleteText("msg-default", "final_answer", "ok")
		ctrl.Complete()
	}
}
