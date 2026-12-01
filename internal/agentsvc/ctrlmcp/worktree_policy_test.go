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
	eligibleIDs := map[string]bool{"sess-local-git": true}
	gw, err := NewGateway(Options{
		LazyHTTP: true,
		WorktreeEligible: func(sess *agentproto.Session) bool {
			return sess != nil && sess.WorktreePath == "" && eligibleIDs[sess.ID]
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

	// 2. Already-in-worktree session: 0 worktree tools.
	inWT := &agentproto.Session{ID: "sess-local-git", WorktreePath: "/tmp/wt/demo"}
	for _, td := range gw.VisibleTools(inWT) {
		if td.Name == ToolWorktreeStatus || td.Name == ToolWorktreeHandoff {
			t.Fatalf("expected no worktree tools for already-in-worktree session, got %q", td.Name)
		}
	}

	// 3. Ordinary local Git non-worktree session: exposes worktree_status & worktree_handoff.
	localGit := &agentproto.Session{ID: "sess-local-git"}
	ep, tok, err := gw.AttachSession(localGit)
	if err != nil || ep == "" || tok == "" {
		t.Fatalf("expected local Git session to attach ctrlmcp, got ep=%q tok=%q err=%v", ep, tok, err)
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

	// 4. Verify CallTool succeeds for ordinary local Git session (does NOT return capability_denied!).
	_ = gw.SetToolHandler(ToolWorktreeStatus, func(_ context.Context, caller CallerIdentity, _ json.RawMessage) (json.RawMessage, error) {
		return json.Marshal(map[string]any{"session_id": caller.SessionID, "ok": true})
	})
	rawResp, err := gw.CallTool(context.Background(), localGit.ID, ToolWorktreeStatus, json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("CallTool(%s) failed for ordinary local Git session: %v", ToolWorktreeStatus, err)
	}
	if len(rawResp) == 0 {
		t.Fatalf("expected non-empty CallTool response")
	}
	// Calling from non-Git session must fail with capability_denied.
	if _, err := gw.CallTool(context.Background(), nonGit.ID, ToolWorktreeStatus, json.RawMessage(`{}`)); !IsCapabilityDenied(err) {
		t.Fatalf("expected capability_denied for non-Git session, got %v", err)
	}
}
