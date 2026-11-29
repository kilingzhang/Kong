package appserver_test

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
	"github.com/dominicnunez/codex-sdk-go/appserver/replay"
)

func TestCodexSDKReplayAllFixtures(t *testing.T) {
	paths, err := filepath.Glob(filepath.Join("testdata", "replay", "*", "codex_transcript.ndjson"))
	if err != nil {
		t.Fatalf("glob fixtures: %v", err)
	}
	slices.Sort(paths)
	if len(paths) < 28 {
		t.Fatalf("expected at least 28 replay fixtures, found %d: %v", len(paths), paths)
	}

	for _, p := range paths {
		scenario := filepath.Base(filepath.Dir(p))
		t.Run(scenario, func(t *testing.T) {
			tr, err := replay.LoadTranscript(p)
			if err != nil {
				t.Fatalf("LoadTranscript(%s): %v", p, err)
			}
			if tr.Start.Provider != "codex" {
				t.Fatalf("expected provider codex, got %q", tr.Start.Provider)
			}

			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()

			summary, err := replay.ReplayTranscript(ctx, tr)
			if err != nil {
				t.Fatalf("ReplayTranscript(%s): %v", scenario, err)
			}
			assertScenarioReplayInvariants(t, scenario, summary)
		})
	}
}

func assertScenarioReplayInvariants(t *testing.T, scenario string, s *replay.ReplaySummary) {
	t.Helper()
	if len(s.Segments) == 0 {
		t.Fatalf("expected at least 1 segment")
	}
	if len(s.CompletedTurns) == 0 {
		t.Fatalf("expected at least 1 completed turn")
	}
	switch scenario {
	case "simple":
		if s.ItemsCompletedByType["agentMessage"] < 1 {
			t.Fatalf("expected agentMessage item completed, got %v", s.ItemsCompletedByType)
		}
	case "multi_turn":
		if len(s.CompletedTurns) < 2 {
			t.Fatalf("expected >=2 completed turns, got %d", len(s.CompletedTurns))
		}
	case "message_steering":
		if len(s.Segments[0].TurnsSteered) < 1 {
			t.Fatalf("expected turn/steer call, got %+v", s.Segments[0])
		}
	case "plan_questions":
		if s.ApprovalsHandled < 1 {
			t.Fatalf("expected user input request handled")
		}
	case "proposed_plan":
		if s.NotificationsReceived[protocol.NotifyPlanDelta] < 1 || s.ItemsCompletedByType["plan"] < 1 {
			t.Fatalf("expected plan delta and plan item completion, got notifs=%v items=%v", s.NotificationsReceived, s.ItemsCompletedByType)
		}
	case "todo_list":
		if len(s.PlanUpdates) < 1 {
			t.Fatalf("expected turn/plan/updated notifications")
		}
	case "tool_call_read_only_on_request", "tool_call_restricted_granular", "subagent_v2_approval", "subagent_v2_nested_approval":
		if s.ApprovalsHandled < 1 {
			t.Fatalf("expected at least 1 approval handled, got %d", s.ApprovalsHandled)
		}
	case "subagent", "subagent_continue", "subagent_v2", "subagent_v2_nested":
		if s.ItemsCompletedByType["collabAgentToolCall"]+s.ItemsCompletedByType["subAgentActivity"] < 1 {
			t.Fatalf("expected collabAgentToolCall/subAgentActivity items, got %v", s.ItemsCompletedByType)
		}
	case "codex_model_reroute":
		if len(s.ModelReroutes) < 1 {
			t.Fatalf("expected model/rerouted notification")
		}
	case "provider_thread_resume":
		if len(s.Segments) != 2 || len(s.Segments[1].ThreadsResumed) < 1 {
			t.Fatalf("expected 2 segments with thread/resume in segment 1, got %+v", s.Segments)
		}
	case "thread_rollback_after_restart":
		if len(s.Segments) != 2 || len(s.Segments[1].ThreadsReverted) < 1 {
			t.Fatalf("expected 2 segments with thread/revert in segment 1, got %+v", s.Segments)
		}
	case "thread_rollback", "thread_rollback_to_stopped_turn":
		if len(s.Segments[0].ThreadsReverted) < 1 || s.NotificationsReceived["thread/reverted"] < 1 {
			t.Fatalf("expected thread/revert and thread/reverted, got seg=%+v notifs=%v", s.Segments[0], s.NotificationsReceived)
		}
	case "thread_fork_native_prior_turn", "thread_merge_back_siblings":
		if len(s.Segments[0].ThreadsForked) < 1 {
			t.Fatalf("expected thread/fork call, got %+v", s.Segments[0])
		}
	case "turn_interrupt", "turn_interrupt_mid_tool":
		foundInterrupted := false
		for _, tc := range s.CompletedTurns {
			if tc.Turn.Status == protocol.TurnStatusInterrupted {
				foundInterrupted = true
				break
			}
		}
		if !foundInterrupted {
			t.Fatalf("expected an interrupted turn in %+v", s.CompletedTurns)
		}
	case "web_search":
		if s.ItemsCompletedByType["webSearch"] < 1 {
			t.Fatalf("expected webSearch item completed, got %v", s.ItemsCompletedByType)
		}
	}
}
