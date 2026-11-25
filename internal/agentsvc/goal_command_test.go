package agentsvc

import (
	"strings"
	"testing"
)

func TestParseGoalCommand(t *testing.T) {
	tests := []struct {
		name     string
		prompt   string
		context  bool
		wantType GoalCommandType
		wantObj  string
		wantNil  bool
	}{
		{name: "show", prompt: "/goal", wantType: GoalCommandShow},
		{name: "explicit show", prompt: "/goal show", wantType: GoalCommandShow},
		{name: "edit alias", prompt: " /goal edit ", wantType: GoalCommandShow},
		{name: "clear", prompt: "/GOAL clear", wantType: GoalCommandClear},
		{name: "pause", prompt: "/goal pause", wantType: GoalCommandPause},
		{name: "resume", prompt: "/goal resume", wantType: GoalCommandResume},
		{name: "resume with budget flags", prompt: "/goal resume --max-turns 10 --minutes=30", wantType: GoalCommandResume},
		{name: "resume as objective", prompt: "/goal resume the migration", wantType: GoalCommandSet, wantObj: "resume the migration"},
		{name: "explicit set", prompt: "/goal set ship release", wantType: GoalCommandSet, wantObj: "ship release"},
		{name: "set", prompt: "/goal all tests pass", wantType: GoalCommandSet, wantObj: "all tests pass"},
		{name: "unicode objective", prompt: "/goal 完成中文目标", wantType: GoalCommandSet, wantObj: "完成中文目标"},
		{name: "not a goal command", prompt: "/goalship it", wantNil: true},
		{name: "set with non-text context allowed", prompt: "/goal all tests pass", context: true, wantType: GoalCommandSet, wantObj: "all tests pass"},
		{name: "resume with non-text context allowed", prompt: "/goal resume", context: true, wantType: GoalCommandResume},
		{name: "show with non-text context bypassed", prompt: "/goal", context: true, wantNil: true},
		{name: "pause with non-text context bypassed", prompt: "/goal pause", context: true, wantNil: true},
		{name: "clear with non-text context bypassed", prompt: "/goal clear", context: true, wantNil: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ParseGoalCommand(tt.prompt, tt.context)
			if tt.wantNil {
				if got != nil {
					t.Fatalf("expected nil, got %+v", got)
				}
				return
			}
			if got == nil || got.Type != tt.wantType || got.Objective != tt.wantObj {
				t.Fatalf("unexpected command: got %+v want type=%q objective=%q", got, tt.wantType, tt.wantObj)
			}
		})
	}
}

func TestGoalCommandStopsActiveRun(t *testing.T) {
	tests := []struct {
		name    string
		command GoalCommand
		status  string
		want    bool
	}{
		{name: "set always preempts", command: GoalCommand{Type: GoalCommandSet}, status: "paused", want: true},
		{name: "resume always preempts", command: GoalCommand{Type: GoalCommandResume}, status: "", want: true},
		{name: "clear active goal", command: GoalCommand{Type: GoalCommandClear}, status: "active", want: true},
		{name: "clear paused goal", command: GoalCommand{Type: GoalCommandClear}, status: "paused", want: false},
		{name: "pause active goal", command: GoalCommand{Type: GoalCommandPause}, status: "active", want: true},
		{name: "show waits", command: GoalCommand{Type: GoalCommandShow}, status: "active", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := GoalCommandStopsActiveRun(&tt.command, tt.status); got != tt.want {
				t.Fatalf("got %v want %v", got, tt.want)
			}
		})
	}
}

func TestGoalObjectiveLimitUsesCodePoints(t *testing.T) {
	if err := validateGoalObjective(strings.Repeat("界", MaxThreadGoalObjectiveRunes)); err != nil {
		t.Fatalf("4000 code points should be accepted: %v", err)
	}
	if err := validateGoalObjective(strings.Repeat("界", MaxThreadGoalObjectiveRunes+1)); err == nil {
		t.Fatal("expected an objective over 4000 code points to fail")
	}
}

func TestNormalizeThreadGoalStatus(t *testing.T) {
	tests := map[string]string{
		"active":         "active",
		"usageLimited":   "usage_limited",
		"usage_limited":  "usage_limited",
		"budgetLimited":  "budget_limited",
		"budget_limited": "budget_limited",
		"COMPLETE":       "complete",
		"  paused  ":     "paused",
		"unknown-status": "unknown-status",
	}
	for input, want := range tests {
		if got := NormalizeThreadGoalStatus(input); got != want {
			t.Fatalf("NormalizeThreadGoalStatus(%q)=%q want %q", input, got, want)
		}
	}
}

func TestBuiltInControlToolBaseName(t *testing.T) {
	cases := []struct {
		in     string
		want   string
		wantOK bool
	}{
		{"goal_complete", "goal_complete", true},
		{"mcp__kong-ctrlmcp__goal_complete", "goal_complete", true},
		{"mcp_kong-ctrlmcp_3eb8732a_goal_complete", "goal_complete", true},
		{"mcp_kong-ctrlmcp_goal_complete", "goal_complete", true},
		{"kong-ctrlmcp:orc_exit_plan_mode", "orc_exit_plan_mode", true},
		{"kong-ctrlmcp/swarm_wait", "swarm_wait", true},
		{"mcp_kong-ctrlmcp_3eb8732a_kong_thread_read", "kong_thread_read", true},
		{"mcp__other-server__goal_complete", "", false},
		{"Bash", "", false},
		{"", "", false},
	}
	for _, tc := range cases {
		got, ok := BuiltInControlToolBaseName(tc.in)
		if ok != tc.wantOK || got != tc.want {
			t.Fatalf("BuiltInControlToolBaseName(%q) = (%q, %v), want (%q, %v)", tc.in, got, ok, tc.want, tc.wantOK)
		}
	}
}

func TestStripConversationContextNormalizesGoalStartPrompt(t *testing.T) {
	raw := "Active goal set. Begin working toward the objective and call goal_complete({summary, evidence}) once verified: 修复登录鉴权"
	got := StripConversationContext(raw, Session{})
	if got != "/goal 修复登录鉴权" {
		t.Fatalf("expected normalized /goal prompt, got %q", got)
	}
}
