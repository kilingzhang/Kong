package companion

import (
	"testing"

	"kong/internal/agentproto"
	"kong/locales"
)

func TestParseSideChatCommand(t *testing.T) {
	prompt, ok := ParseSideChatCommand("  /BTW  line 1\nline 2  ")
	if !ok || prompt != "line 1\nline 2" {
		t.Fatalf("expected /btw match, got ok=%v prompt=%q", ok, prompt)
	}
	if _, ok := ParseSideChatCommand("/btwist nope"); ok {
		t.Fatalf("unexpected match on /btwist")
	}
}

func TestSubagentAndWorkflowHelpers(t *testing.T) {
	if got := SubagentMiddleTruncate("abcdefghijklmnopqrstuvwxyz", 11); got != "abcd...wxyz" {
		t.Fatalf("unexpected middle truncate %q", got)
	}
	tx := locales.In("en")
	if got := SubagentStatusLabel(tx, agentproto.SubagentStatusRunning); got != tx.AgentSubagentStatusRunning() {
		t.Fatalf("unexpected status label %q", got)
	}
	if eng := SubagentEffectiveEngine(agentproto.SubagentStateMeta{SubagentID: "antigravity:1"}, nil); eng != agentproto.EngineAntigravity {
		t.Fatalf("expected antigravity engine, got %q", eng)
	}
	if eng := SubagentEffectiveEngine(agentproto.SubagentStateMeta{SubagentID: "claude:1"}, nil); eng != agentproto.EngineClaude {
		t.Fatalf("expected claude engine, got %q", eng)
	}

	wf := &agentproto.SubagentWorkflowMeta{
		Agents: []agentproto.SubagentWorkflowAgent{
			{State: "completed"},
			{State: "running"},
		},
	}
	sess := agentproto.Session{
		ProviderSubagent: &agentproto.ProviderSubagentMeta{TaskType: "local_workflow", Workflow: wf},
	}
	if !IsWorkflowSession(sess) {
		t.Fatalf("expected workflow session true")
	}
	done, total := WorkflowProgressCounts(wf)
	if done != 1 || total != 2 {
		t.Fatalf("expected 1/2, got %d/%d", done, total)
	}
	if got := FormatSubagentDisplayTitle(agentproto.SubagentStateMeta{Role: "Reviewer"}, nil); got == "" {
		t.Fatalf("expected non-empty display title")
	}

	if got := WorktreeHandoffNotificationLabel(tx, &RenderItem{Source: agentproto.TurnItemSourceWorktreeHandoff, Text: "feat/mcp"}); got != tx.WtHandoffContinuedBranchFmt("feat/mcp") {
		t.Fatalf("unexpected branch handoff label %q", got)
	}
	if got := WorktreeHandoffNotificationLabel(tx, &RenderItem{Source: agentproto.TurnItemSourceWorktreeHandoff}); got != tx.WtHandoffContinued() {
		t.Fatalf("unexpected default handoff label %q", got)
	}
}
