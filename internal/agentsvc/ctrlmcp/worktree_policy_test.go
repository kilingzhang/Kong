//go:build !ios && !android

package ctrlmcp

import (
	"context"
	"encoding/json"
	"kong/internal/agentproto"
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

	// 1. Non-Git session: 0 tools, 0 HTTP sockets started.
	nonGit := &agentproto.Session{ID: "sess-nongit"}
	ep, tok, err := gw.AttachSession(nonGit)
	if err != nil || ep != "" || tok != "" {
		t.Fatalf("expected non-Git session to skip MCP attachment, got ep=%q tok=%q err=%v", ep, tok, err)
	}
	if gw.EndpointURL() != "" {
		t.Fatalf("expected lazy HTTP server NOT started for non-Git session")
	}
	if tools := gw.VisibleTools(nonGit); len(tools) != 0 {
		t.Fatalf("expected 0 tools for non-Git session, got %v", tools)
	}

	// 2. Already-in-worktree session: 0 worktree tools.
	inWT := &agentproto.Session{ID: "sess-local-git", WorktreePath: "/tmp/wt/demo"}
	if tools := gw.VisibleTools(inWT); len(tools) != 0 {
		t.Fatalf("expected 0 tools for already-in-worktree session, got %v", tools)
	}

	// 3. Ordinary local Git non-worktree session: exposes kong_worktree_status & kong_worktree_handoff.
	localGit := &agentproto.Session{ID: "sess-local-git"}
	ep, tok, err = gw.AttachSession(localGit)
	if err != nil || ep == "" || tok == "" {
		t.Fatalf("expected local Git session to attach ctrlmcp, got ep=%q tok=%q err=%v", ep, tok, err)
	}
	tools := gw.VisibleTools(localGit)
	names := map[string]bool{}
	for _, td := range tools {
		names[td.Name] = true
	}
	if !names[ToolWorktreeStatus] || !names[ToolWorktreeHandoff] || len(tools) != 2 {
		t.Fatalf("expected exactly kong_worktree_status and kong_worktree_handoff, got %+v", tools)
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
