// Active spec: docs/specs/worktrees.md
package worktree

import (
	"context"
	"sync"
	"testing"
	"time"

	"kong/internal/pathfmt"
)

type rpcCall struct {
	serverID string
	method   string
	params   map[string]any
}

type routingHost struct {
	stubHost

	mu    sync.Mutex
	calls []rpcCall
}

func (h *routingHost) SplitServerEntityID(id string) (string, string) {
	return pathfmt.SplitServerEntityID(id)
}

func (h *routingHost) CallAgentRPCWithGeneration(_ context.Context, serverID, method string, params, _ any) error {
	typed, _ := params.(map[string]any)
	h.mu.Lock()
	h.calls = append(h.calls, rpcCall{serverID: serverID, method: method, params: typed})
	h.mu.Unlock()
	return nil
}

func (h *routingHost) nextCall(t *testing.T) rpcCall {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		h.mu.Lock()
		if len(h.calls) > 0 {
			call := h.calls[0]
			h.calls = h.calls[1:]
			h.mu.Unlock()
			return call
		}
		h.mu.Unlock()
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("worktree removal RPC was not sent")
	return rpcCall{}
}

func TestOrphanRemovalTargetsOwningServer(t *testing.T) {
	host := &routingHost{}
	ctrl := NewController(host)

	if got := ctrl.orphanRemovalServerID("@peer-a/sess-1"); got != "peer-a" {
		t.Fatalf("remote session should be removed on its own server, got %q", got)
	}
	if got := ctrl.orphanRemovalServerID("sess-local"); got != "local" {
		t.Fatalf("unqualified session should be removed locally, got %q", got)
	}

	host.orphan = OrphanConfirm{
		Open:         true,
		Action:       "delete",
		SessionID:    "@peer-a/sess-1",
		ProjectID:    "proj-1",
		ProjectRoot:  "/remote/repo",
		WorktreePath: "/remote/wt/feat-a",
		Branch:       "feat/a",
	}

	confirmed := host.OrphanConfirm()
	ctrl.RemoveWorktree(ctrl.orphanRemovalServerID(confirmed.SessionID), confirmed.WorktreePath, confirmed.ProjectRoot, true)
	call := host.nextCall(t)
	if call.serverID != "peer-a" || call.method != "worktree.remove" {
		t.Fatalf("orphan removal went to server=%q method=%q", call.serverID, call.method)
	}
	if call.params["worktree_path"] != "/remote/wt/feat-a" || call.params["project_root"] != "/remote/repo" {
		t.Fatalf("orphan removal sent wrong paths: %+v", call.params)
	}
}
