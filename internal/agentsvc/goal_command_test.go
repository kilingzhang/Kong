package agentsvc

import (
	"kong/internal/agentproto"
	"strings"
	"testing"
)

func TestParseGoalCommand(t *testing.T) {
	tests := []struct {
		name     string
		prompt   string
		context  bool
		wantType agentproto.GoalCommandType
		wantObj  string
		wantNil  bool
	}{
		{name: "show", prompt: "/goal", wantType: agentproto.GoalCommandShow},
		{name: "explicit show", prompt: "/goal show", wantType: agentproto.GoalCommandShow},
		{name: "edit alias", prompt: " /goal edit ", wantType: agentproto.GoalCommandShow},
		{name: "clear", prompt: "/GOAL clear", wantType: agentproto.GoalCommandClear},
		{name: "pause", prompt: "/goal pause", wantType: agentproto.GoalCommandPause},
		{name: "resume", prompt: "/goal resume", wantType: agentproto.GoalCommandResume},
		{name: "resume with budget flags", prompt: "/goal resume --max-turns 10 --minutes=30", wantType: agentproto.GoalCommandResume},
		{name: "resume as objective", prompt: "/goal resume the migration", wantType: agentproto.GoalCommandSet, wantObj: "resume the migration"},
		{name: "explicit set", prompt: "/goal set ship release", wantType: agentproto.GoalCommandSet, wantObj: "ship release"},
		{name: "set", prompt: "/goal all tests pass", wantType: agentproto.GoalCommandSet, wantObj: "all tests pass"},
		{name: "unicode objective", prompt: "/goal 完成中文目标", wantType: agentproto.GoalCommandSet, wantObj: "完成中文目标"},
		{name: "not a goal command", prompt: "/goalship it", wantNil: true},
		{name: "set with non-text context allowed", prompt: "/goal all tests pass", context: true, wantType: agentproto.GoalCommandSet, wantObj: "all tests pass"},
		{name: "resume with non-text context allowed", prompt: "/goal resume", context: true, wantType: agentproto.GoalCommandResume},
		{name: "show with non-text context bypassed", prompt: "/goal", context: true, wantNil: true},
		{name: "pause with non-text context bypassed", prompt: "/goal pause", context: true, wantNil: true},
		{name: "clear with non-text context bypassed", prompt: "/goal clear", context: true, wantNil: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := agentproto.ParseGoalCommand(tt.prompt, tt.context)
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
		command agentproto.GoalCommand
		status  string
		want    bool
	}{
		{name: "set always preempts", command: agentproto.GoalCommand{Type: agentproto.GoalCommandSet}, status: "paused", want: true},
		{name: "resume always preempts", command: agentproto.GoalCommand{Type: agentproto.GoalCommandResume}, status: "", want: true},
		{name: "clear active goal", command: agentproto.GoalCommand{Type: agentproto.GoalCommandClear}, status: "active", want: true},
		{name: "clear paused goal", command: agentproto.GoalCommand{Type: agentproto.GoalCommandClear}, status: "paused", want: false},
		{name: "pause active goal", command: agentproto.GoalCommand{Type: agentproto.GoalCommandPause}, status: "active", want: true},
		{name: "show waits", command: agentproto.GoalCommand{Type: agentproto.GoalCommandShow}, status: "active", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := agentproto.GoalCommandStopsActiveRun(&tt.command, tt.status); got != tt.want {
				t.Fatalf("got %v want %v", got, tt.want)
			}
		})
	}
}

func TestGoalObjectiveLimitUsesCodePoints(t *testing.T) {
	if err := agentproto.ValidateGoalObjective(strings.Repeat("界", agentproto.MaxThreadGoalObjectiveRunes)); err != nil {
		t.Fatalf("4000 code points should be accepted: %v", err)
	}
	if err := agentproto.ValidateGoalObjective(strings.Repeat("界", agentproto.MaxThreadGoalObjectiveRunes+1)); err == nil {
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
		if got := agentproto.NormalizeThreadGoalStatus(input); got != want {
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
		{"kong-ctrlmcp:session_list", "session_list", true},
		{"kong-ctrlmcp/room_say", "room_say", true},
		{"mcp_kong-ctrlmcp_3eb8732a_session_read", "session_read", true},
		{"mcp__other-server__goal_complete", "", false},
		{"mcp__kong__task", "task", true},
		{"mcp_kong-ctrlmcp_3eb8732a_task", "task", true},
		{"Task", "", false}, // an agent's own tool for its subagents
		{"task", "", false},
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

// Every tool Kong hands out directly is known as Kong's own: a call to one
// that is not would wait for a permission, or not run at all.
func TestBuiltInControlToolsCoverTheDirectOnes(t *testing.T) {
	for _, name := range agentproto.CtrlMCPDirectToolNames() {
		for _, in := range []string{"mcp__kong__" + name, "mcp_kong-ctrlmcp_3eb8732a_" + name} {
			if got, ok := BuiltInControlToolBaseName(in); !ok || got != name {
				t.Errorf("BuiltInControlToolBaseName(%q) = (%q, %v)", in, got, ok)
			}
		}
	}
}

func TestStripConversationContextNormalizesGoalStartPrompt(t *testing.T) {
	raw := "Active goal set. Begin working toward the objective and call goal_complete({summary, evidence}) once verified: 修复登录鉴权"
	got := agentproto.StripConversationContext(raw, agentproto.Session{})
	if got != "/goal 修复登录鉴权" {
		t.Fatalf("expected normalized /goal prompt, got %q", got)
	}
}
