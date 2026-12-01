//go:build !ios && !android

package claude

import (
	"github.com/kilingzhang/claude-sdk-go/protocol"
	"github.com/kilingzhang/claude-sdk-go/settings"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestClaudeReplayAllFixtures replays every checked-in real CLI transcript fixture
// (starting from the 42 scenarios ported from T3 Code) through the real bidirectional stream-json Claude driver.
func TestClaudeReplayAllFixtures(t *testing.T) {
	fixtures := listAllClaudeReplayFixtures(t)
	if len(fixtures) < 42 {
		t.Fatalf("expected at least 42 Claude replay fixtures, got %d", len(fixtures))
	}

	for _, path := range fixtures {
		scenario := filepath.Base(filepath.Dir(path))
		t.Run(scenario, func(t *testing.T) {
			res := runClaudeReplayScenario(t, path)
			if res.emittedInbound == 0 {
				t.Fatalf("scenario %s emitted zero inbound frames", scenario)
			}
			if res.resultFrames > 0 && res.completedTurns == 0 {
				t.Fatalf("scenario %s emitted %d result frames but 0 turn_completed events", scenario, res.resultFrames)
			}
			assertScenarioSpecificInvariants(t, scenario, res)
		})
	}
}

func assertScenarioSpecificInvariants(t *testing.T, scenario string, res replayHarnessResult) {
	t.Helper()
	switch scenario {
	case "simple":
		if res.completedTurns != 1 {
			t.Fatalf("simple: expected 1 completed turn, got %d", res.completedTurns)
		}
		if !hasEventType(res, "assistant_delta") && !hasEventType(res, "item_completed") {
			t.Fatalf("simple: expected assistant output events")
		}
	case "multi_turn", "multi_turn_restart", "queued_turn":
		if res.completedTurns < 2 {
			t.Fatalf("%s: expected >=2 completed turns, got %d", scenario, res.completedTurns)
		}
	case "claude_auto_mode":
		if res.completedTurns != 1 || len(res.approvalRequests) != 0 {
			t.Fatalf("claude_auto_mode: expected 1 turn with 0 approvals, got turns=%d approvals=%d", res.completedTurns, len(res.approvalRequests))
		}
	case "claude_auto_mode_unavailable":
		if len(res.approvalRequests) == 0 || len(res.approvalResponses) == 0 || res.approvalResponses[0].behavior != "allow" {
			t.Fatalf("claude_auto_mode_unavailable: expected Write approval allow, got reqs=%d resps=%+v", len(res.approvalRequests), res.approvalResponses)
		}
	case "tool_call_denied_write":
		if len(res.approvalResponses) == 0 || res.approvalResponses[0].behavior != "deny" {
			t.Fatalf("tool_call_denied_write: expected deny response, got %+v", res.approvalResponses)
		}
	case "tool_call_restricted_granular", "tool_call_read_only_on_request":
		if len(res.approvalResponses) == 0 || res.approvalResponses[0].behavior != "allow" {
			t.Fatalf("%s: expected allow approval response, got %+v", scenario, res.approvalResponses)
		}
	case "turn_interrupt", "turn_interrupt_mid_tool", "turn_interrupt_restart", "claude_background_task_interrupt":
		if res.interruptsSeen == 0 {
			t.Fatalf("%s: expected interrupt control request", scenario)
		}
	case "thread_fork_native", "thread_fork_native_prior_turn", "thread_fork_native_fork_local_rollback":
		if len(res.forkedIDs) != 1 {
			t.Fatalf("%s: expected 1 forked session ID, got %v", scenario, res.forkedIDs)
		}
	case "thread_merge_back_siblings":
		if len(res.forkedIDs) != 2 {
			t.Fatalf("thread_merge_back_siblings: expected 2 forked session IDs, got %v", res.forkedIDs)
		}
	case "usage_limit", "claude_result_is_error":
		if !hasCompletedTurnWithStatus(res, "failed") {
			t.Fatalf("%s: expected a failed turn_completed event, got %+v", scenario, completedTurnSummaries(res))
		}
	case "claude_background_task_wake", "claude_background_monitor_wake", "claude_background_subagent_after_root", "claude_nested_background_subagent_wake":
		if res.completedTurns < 2 {
			t.Fatalf("%s: expected >=2 completed turns (root + autonomous wake), got %d", scenario, res.completedTurns)
		}
	case "subagent", "claude_background_subagent_lifecycle", "claude_nested_subagent_model":
		if !hasSubagentItemEvent(res) {
			t.Fatalf("%s: expected subagent turn item events", scenario)
		}
	case "claude_compact_after_peer_turn", "claude_compact_after_resume_wake":
		if res.completedTurns != 2 {
			t.Fatalf("%s: expected exactly 2 user turn completions (pre-start peer/wake result must not close /compact turn), got %d (%+v)", scenario, res.completedTurns, completedTurnSummaries(res))
		}
		if !hasCompactionItemEvent(res) {
			t.Fatalf("%s: expected compaction item event on /compact turn", scenario)
		}
	case "message_steering":
		if res.completedTurns != 1 {
			t.Fatalf("message_steering: expected 1 merged turn_completed after aborted pre-steer segment, got %d", res.completedTurns)
		}
	}
}

func hasCompactionItemEvent(res replayHarnessResult) bool {
	for _, ev := range res.events {
		if ev.Item != nil && ev.Item.Kind == "compaction" {
			return true
		}
	}
	return false
}

func hasEventType(res replayHarnessResult, typ string) bool {
	for _, ev := range res.events {
		if ev.Type == typ {
			return true
		}
	}
	return false
}

func hasCompletedTurnWithStatus(res replayHarnessResult, status string) bool {
	for _, ev := range res.events {
		if ev.Type == "turn_completed" && strings.EqualFold(ev.Status, status) {
			return true
		}
	}
	return false
}

func hasSubagentItemEvent(res replayHarnessResult) bool {
	for _, ev := range res.events {
		if ev.Item != nil && len(ev.Item.Subagents) > 0 {
			return true
		}
	}
	return false
}

func completedTurnSummaries(res replayHarnessResult) []string {
	var out []string
	for _, ev := range res.events {
		if ev.Type == "turn_completed" {
			out = append(out, ev.Status+":"+ev.Error)
		}
	}
	return out
}

func TestClaudeSleepTimerAndGitPushHookAlignment(t *testing.T) {
	if !protocol.IsSleepTimerCommand("sleep 30") || !protocol.IsSleepTimerCommand("sleep 1.5s") ||
		!protocol.IsSleepTimerCommand("sleep .5m; date") || !protocol.IsSleepTimerCommand("sleep 1m 30s && printf done") {
		t.Fatal("expected pure and benign-report sleep commands to be recognized as sleep timers")
	}
	if protocol.IsSleepTimerCommand("sleep 5 && rm -rf /tmp/x") || protocol.IsSleepTimerCommand("echo hello") {
		t.Fatal("expected non-report compound or non-sleep commands not to be treated as sleep timers")
	}

	repoDir := t.TempDir()
	hooksDir := filepath.Join(repoDir, ".git", "hooks")
	if err := os.MkdirAll(hooksDir, 0o755); err != nil {
		t.Fatal(err)
	}
	prePush := filepath.Join(hooksDir, "pre-push")
	if err := os.WriteFile(prePush, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if hooks := protocol.DetectGitPushRepoHooks(repoDir, "git push origin main"); len(hooks) != 1 || hooks[0] != "pre-push" {
		t.Fatalf("expected pre-push hook detection, got %v", hooks)
	}
	if hooks := protocol.DetectGitPushRepoHooks(repoDir, "git push --no-verify origin main"); len(hooks) != 0 {
		t.Fatalf("expected --no-verify to skip pre-push hook warning, got %v", hooks)
	}

	avail := settings.ResolveBypassAvailability(t.TempDir(), repoDir, map[string]any{"disableAutoMode": "disable"})
	if !avail.AutoDisabled || avail.AutoSource != agentproto.RuntimeModeLimitUserSettings {
		t.Fatalf("expected launch-arg disableAutoMode to classify as user-settings, got %+v", avail)
	}
}
