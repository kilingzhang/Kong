package acp_test

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kilingzhang/acp-sdk-go/replay"
)

func TestACPSDKReplayAllFixtures(t *testing.T) {
	pattern := filepath.Join("testdata", "replay", "*", "acp_transcript.ndjson")
	matches, err := filepath.Glob(pattern)
	if err != nil {
		t.Fatalf("Glob(%q): %v", pattern, err)
	}
	slices.Sort(matches)
	if len(matches) < 10 {
		t.Fatalf("expected >= 10 ACP replay fixtures, got %d (%v)", len(matches), matches)
	}

	for _, fixturePath := range matches {
		scenario := filepath.Base(filepath.Dir(fixturePath))
		t.Run(scenario, func(t *testing.T) {
			tr, err := replay.LoadTranscript(fixturePath)
			if err != nil {
				t.Fatalf("LoadTranscript(%s): %v", fixturePath, err)
			}
			if tr.Start.Provider != "acp" {
				t.Fatalf("expected provider=acp, got %q", tr.Start.Provider)
			}

			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()

			sum, err := replay.ReplayTranscript(ctx, tr)
			if err != nil {
				t.Fatalf("ReplayTranscript(%s): %v", scenario, err)
			}
			if len(sum.UnknownUpdates) > 0 {
				t.Fatalf("unexpected unknown updates: %v", sum.UnknownUpdates)
			}

			switch scenario {
			case "simple":
				if sum.UpdatesByKind["agent_thought_chunk"] == 0 || sum.UpdatesByKind["agent_message_chunk"] == 0 {
					t.Fatalf("simple missing thought/message chunks: %+v", sum.UpdatesByKind)
				}
			case "multi_turn":
				if len(sum.CompletedPrompts) != 2 {
					t.Fatalf("expected 2 completed prompts, got %d", len(sum.CompletedPrompts))
				}
			case "tool_call_command_and_file":
				if sum.ToolCallCount < 4 {
					t.Fatalf("expected >=4 tool_call/update events, got %d", sum.ToolCallCount)
				}
			case "permission_allow_and_user_input":
				if sum.PermissionsHandled != 2 {
					t.Fatalf("expected 2 permissions handled, got %d", sum.PermissionsHandled)
				}
			case "elicitation_form":
				if sum.ElicitationsHandled != 1 {
					t.Fatalf("expected 1 elicitation handled, got %d", sum.ElicitationsHandled)
				}
			case "plan_and_slash_commands":
				if len(sum.PlanUpdates) != 1 || len(sum.CommandLists) != 1 {
					t.Fatalf("unexpected plan/commands summary: plans=%d cmds=%d", len(sum.PlanUpdates), len(sum.CommandLists))
				}
			case "hot_switch_model_and_config":
				if sum.UpdatesByKind["config_option_update"] == 0 || sum.UpdatesByKind["current_mode_update"] == 0 {
					t.Fatalf("missing config/mode updates: %+v", sum.UpdatesByKind)
				}
			case "session_resume_and_load_fallback":
				if !slices.Contains(sum.MethodsCalled, "session/load") || sum.UpdatesByKind["user_message_chunk"] == 0 {
					t.Fatalf("expected session/load fallback and user_message_chunk, methods=%v updates=%+v", sum.MethodsCalled, sum.UpdatesByKind)
				}
			case "session_fork_and_dynamic_mcp":
				if !slices.Contains(sum.MethodsCalled, "session/fork") || !slices.Contains(sum.MethodsCalled, "session/set_mcp_servers") {
					t.Fatalf("expected session/fork and session/set_mcp_servers, methods=%v", sum.MethodsCalled)
				}
			case "turn_cancel_and_compaction":
				if !slices.Contains(sum.MethodsCalled, "session/cancel") || len(sum.UsageUpdates) == 0 {
					t.Fatalf("expected session/cancel and usage_update, methods=%v usages=%d", sum.MethodsCalled, len(sum.UsageUpdates))
				}
				if n := len(sum.CompletedPrompts); n == 0 || !strings.EqualFold(sum.CompletedPrompts[n-1].StopReason, "cancelled") {
					t.Fatalf("expected stopReason=cancelled, got %+v", sum.CompletedPrompts)
				}
			}
		})
	}
}
