package replay

import (
	"errors"
	"fmt"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
)

// VerifyScenario reports whether a replay reproduced the behavior its scenario
// exists to cover. The returned error names the behavior that is missing, so
// both the fixture suite and the recorder can reject a transcript that only
// looks like the scenario.
func VerifyScenario(scenario string, s *ReplaySummary) error {
	if s == nil {
		return errors.New("replay summary is nil")
	}
	if len(s.Segments) == 0 {
		return errors.New("expected at least 1 segment")
	}
	if len(s.CompletedTurns) == 0 {
		return errors.New("expected at least 1 completed turn")
	}
	switch scenario {
	case "simple":
		if s.ItemsCompletedByType["agentMessage"] < 1 {
			return fmt.Errorf("expected agentMessage item completed, got %v", s.ItemsCompletedByType)
		}
	case "multi_turn":
		if len(s.CompletedTurns) < 2 {
			return fmt.Errorf("expected >=2 completed turns, got %d", len(s.CompletedTurns))
		}
	case "message_steering":
		if len(s.Segments[0].TurnsSteered) < 1 {
			return fmt.Errorf("expected turn/steer call, got %+v", s.Segments[0])
		}
	case "plan_questions":
		if s.ApprovalsHandled < 1 {
			return errors.New("expected user input request handled")
		}
	case "proposed_plan":
		if s.NotificationsReceived[protocol.NotifyPlanDelta] < 1 || s.ItemsCompletedByType["plan"] < 1 {
			return fmt.Errorf("expected plan delta and plan item completion, got notifs=%v items=%v", s.NotificationsReceived, s.ItemsCompletedByType)
		}
	case "todo_list":
		if len(s.PlanUpdates) < 1 {
			return errors.New("expected turn/plan/updated notifications")
		}
	case "tool_call_read_only_on_request", "tool_call_restricted_granular", "subagent_v2_approval", "subagent_v2_nested_approval":
		if s.ApprovalsHandled < 1 {
			return fmt.Errorf("expected at least 1 approval handled, got %d", s.ApprovalsHandled)
		}
	case "subagent", "subagent_continue", "subagent_v2", "subagent_v2_nested":
		if s.ItemsCompletedByType["collabAgentToolCall"]+s.ItemsCompletedByType["subAgentActivity"] < 1 {
			return fmt.Errorf("expected collabAgentToolCall/subAgentActivity items, got %v", s.ItemsCompletedByType)
		}
	case "codex_model_reroute":
		if len(s.ModelReroutes) < 1 {
			return errors.New("expected model/rerouted notification")
		}
	case "provider_thread_resume":
		if len(s.Segments) != 2 || len(s.Segments[1].ThreadsResumed) < 1 {
			return fmt.Errorf("expected 2 segments with thread/resume in segment 1, got %+v", s.Segments)
		}
	case "thread_rollback_after_restart":
		if len(s.Segments) != 2 || len(s.Segments[1].ThreadsReverted) < 1 {
			return fmt.Errorf("expected 2 segments with thread/revert in segment 1, got %+v", s.Segments)
		}
	case "thread_rollback", "thread_rollback_to_stopped_turn":
		if len(s.Segments[0].ThreadsReverted) < 1 || s.NotificationsReceived["thread/reverted"] < 1 {
			return fmt.Errorf("expected thread/revert and thread/reverted, got seg=%+v notifs=%v", s.Segments[0], s.NotificationsReceived)
		}
	case "thread_fork_native_prior_turn", "thread_merge_back_siblings":
		if len(s.Segments[0].ThreadsForked) < 1 {
			return fmt.Errorf("expected thread/fork call, got %+v", s.Segments[0])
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
			return fmt.Errorf("expected an interrupted turn in %+v", s.CompletedTurns)
		}
	case "web_search":
		if s.ItemsCompletedByType["webSearch"] < 1 {
			return fmt.Errorf("expected webSearch item completed, got %v", s.ItemsCompletedByType)
		}
	}
	return nil
}
