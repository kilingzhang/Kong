//go:build !ios && !android

package ctrlmcp

import (
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"strings"
	"testing"
)

func TestControlMCPWorktreeExposurePolicy(t *testing.T) {
	eligibleIDs := map[string]bool{"sess-local-git": true, "sess-in-wt": true}
	gw, err := NewGateway(Options{
		LazyHTTP: true,
		WorktreeEligible: func(sess *agentproto.Session) bool {
			return sess != nil && eligibleIDs[sess.ID]
		},
	})
	if err != nil {
		t.Fatalf("NewGateway: %v", err)
	}
	defer gw.Close()

	// 1. Non-Git root session exposes baseline session_* tools but NEVER worktree_* tools.
	nonGit := &agentproto.Session{ID: "sess-nongit"}
	for _, td := range gw.VisibleTools(nonGit) {
		if td.Name == ToolWorktreeStatus || td.Name == ToolWorktreeHandoff {
			t.Fatalf("expected no worktree tools for non-Git session, got %q", td.Name)
		}
	}

	// 2. Already-in-worktree session: exposes worktree_status only (hides worktree_handoff).
	inWT := &agentproto.Session{ID: "sess-in-wt", WorktreePath: "/tmp/wt/demo"}
	inWTNames := map[string]bool{}
	for _, td := range gw.VisibleTools(inWT) {
		inWTNames[td.Name] = true
	}
	if !inWTNames[ToolWorktreeStatus] {
		t.Fatalf("expected worktree_status for already-in-worktree session, got %+v", gw.VisibleTools(inWT))
	}
	if inWTNames[ToolWorktreeHandoff] {
		t.Fatalf("expected worktree_handoff hidden for already-in-worktree session")
	}

	// 3. Ordinary local Git non-worktree session: exposes worktree_status & worktree_handoff.
	localGit := &agentproto.Session{ID: "sess-local-git"}
	ep, tok, err := gw.AttachSession(localGit)
	if err != nil || ep == "" || tok == "" {
		t.Fatalf("expected local Git session to attach ctrlmcp, got ep=%q tok=%q err=%v", ep, tok, err)
	}
	if _, _, err := gw.AttachSession(inWT); err != nil {
		t.Fatalf("expected already-in-worktree session to attach ctrlmcp: %v", err)
	}
	tools := gw.VisibleTools(localGit)
	names := map[string]bool{}
	var handoffDesc agentproto.ToolDescriptor
	for _, td := range tools {
		names[td.Name] = true
		if td.Name == ToolWorktreeHandoff {
			handoffDesc = td
		}
	}
	if !names[ToolWorktreeStatus] || !names[ToolWorktreeHandoff] {
		t.Fatalf("expected worktree_status and worktree_handoff, got %+v", tools)
	}
	if !strings.Contains(handoffDesc.Description, "Leave continuation_prompt empty") ||
		!strings.Contains(string(handoffDesc.InputSchema), "Leave empty when the user only asked to create or switch to a worktree") {
		t.Fatalf("expected handoff schema/description to guard continuation_prompt, got desc=%q schema=%s", handoffDesc.Description, string(handoffDesc.InputSchema))
	}

	// 4. Verify CallTool succeeds for both checkout and in-worktree sessions on worktree_status,
	// while denying worktree_handoff once in a worktree and denying non-Git callers.
	_ = gw.SetToolHandler(ToolWorktreeStatus, func(_ context.Context, caller CallerIdentity, _ json.RawMessage) (json.RawMessage, error) {
		return json.Marshal(map[string]any{"session_id": caller.SessionID, "ok": true})
	})
	_ = gw.SetToolHandler(ToolWorktreeHandoff, func(_ context.Context, caller CallerIdentity, _ json.RawMessage) (json.RawMessage, error) {
		return json.Marshal(map[string]any{"session_id": caller.SessionID, "ok": true})
	})
	rawResp, err := gw.CallTool(context.Background(), localGit.ID, ToolWorktreeStatus, json.RawMessage(`{"session_id":"sess-in-wt"}`))
	if err != nil {
		t.Fatalf("CallTool(%s) cross-session failed for local Git session: %v", ToolWorktreeStatus, err)
	}
	if len(rawResp) == 0 {
		t.Fatalf("expected non-empty CallTool response")
	}
	if _, err := gw.CallTool(context.Background(), inWT.ID, ToolWorktreeStatus, json.RawMessage(`{"session_id":"self"}`)); err != nil {
		t.Fatalf("CallTool(%s) failed for in-worktree session: %v", ToolWorktreeStatus, err)
	}
	if _, err := gw.CallTool(context.Background(), inWT.ID, ToolWorktreeHandoff, json.RawMessage(`{}`)); !IsCapabilityDenied(err) {
		t.Fatalf("expected capability_denied for worktree_handoff in worktree, got %v", err)
	}
	if _, err := gw.CallTool(context.Background(), nonGit.ID, ToolWorktreeStatus, json.RawMessage(`{}`)); !IsCapabilityDenied(err) {
		t.Fatalf("expected capability_denied for non-Git session, got %v", err)
	}
}
