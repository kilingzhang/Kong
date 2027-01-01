package approvals

import (
	"testing"

	"kong/internal/agentproto"
)

// TestControlMCPSemanticConfirmationCards says in words what a tool of Kong
// would do, and does it only once the user says so.
func TestControlMCPSemanticConfirmationCards(t *testing.T) {
	reqs := []agentproto.PendingRequest{
		{
			ID:            "req-del-1",
			Kind:          agentproto.PendingRequestPermissions,
			SessionID:     "sess-root",
			ServerName:    "kong-ctrlmcp",
			ToolName:      "session_delete",
			Reason:        "Delete 2 session(s): remove stale scratch branches",
			ToolArguments: `{"session_ids":["sess-old-1","sess-old-2"],"force_worktree_cleanup":true,"reason":"remove stale scratch branches"}`,
		},
		{
			ID:            "req-mode-1",
			Kind:          agentproto.PendingRequestPermissions,
			SessionID:     "sess-root",
			ServerName:    "kong-ctrlmcp",
			ToolName:      "session_update",
			Reason:        `Raise permission mode on session "Build Pipeline" (workspace-write -> full-access)`,
			ToolArguments: `{"session_id":"sess-build","runtime_mode":"full-access"}`,
		},
	}

	pn := newPane(t, options{locale: "zh-Hans"}, reqs...)
	tx := pn.tx
	pn.shows(tx.CtrlConfirmDeleteSessionsTitleFmt(2), tx.CtrlConfirmDeleteWorktreeWarn(), "sess-old-1", "sess-old-2", tx.AgentReqQueueBadge(1, 2))
	picture(t, pn.Tester, "confirm-delete")
	pn.click(tx.CtrlConfirmDeleteSessionsButton())
	if d := pn.last(); d.Action != "accept" || pn.answered[0] != "req-del-1" {
		t.Fatalf("answer = %+v to %v", d, pn.answered)
	}
	pn.reqs = reqs[1:]
	pn.Settle()
	pn.shows(tx.CtrlConfirmRaiseModeTitle(), tx.CtrlConfirmTargetModeFmt("full-access"))
	pn.hides(tx.CtrlConfirmDeleteWorktreeWarn(), tx.AgentReqQueueBadge(1, 2))
	picture(t, pn.Tester, "confirm-mode")
	pn.click(tx.CtrlConfirmRaiseModeButton())
	if d := pn.last(); d.Action != "accept" || pn.answered[1] != "req-mode-1" {
		t.Fatalf("answer = %+v to %v", d, pn.answered)
	}
	pn.click(tx.AgentReqDecline())
	if d := pn.last(); d.Action != "decline" {
		t.Fatalf("answer = %+v", d)
	}

	hashed := agentproto.PendingRequest{
		Kind:       agentproto.PendingRequestPermissions,
		ServerName: "kong-ctrlmcp_34d5132d",
		ToolName:   "mcp_kong-ctrlmcp_34d5132d_schedule_delete",
	}
	if title, ok := controlMCPConfirmationTitle(tx, hashed); !ok || title != tx.CtrlConfirmDeleteScheduleTitle() {
		t.Fatalf("expected hashed Antigravity schedule_delete confirmation title, got (%q, %v)", title, ok)
	}
}
