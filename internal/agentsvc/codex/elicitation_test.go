package codex

import (
	"context"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/botaction"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
)

// Codex asks before an app's tool runs with a form that has no fields, and
// says which tool it is and what it gets only in _meta.
func TestBotToolApprovalCarriesTheCall(t *testing.T) {
	svc, drv, _, sess, _ := setupCodexSubagentTestService(t, nil)
	pending := func(botID, tool string, inputs map[string]any) agentproto.PendingRequest {
		t.Helper()
		if _, _, err := svc.UpdateSessionAny(sess.ID, false, func(st *agentproto.Session) bool {
			st.BotID, st.RuntimeMode = botID, agentproto.RuntimeModeWorkspaceWrite
			return true
		}); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			_, _ = drv.handleMcpElicitation(ctx, protocol.McpServerElicitationRequestParams{
				ThreadID:   "th-root",
				ServerName: "workchat",
				Mode:       "form",
				Message:    `Allow the workchat MCP server to run tool "` + tool + `"?`,
				Meta: map[string]any{
					"codex_approval_kind": "mcp_tool_call",
					"tool_name":           tool,
					"tool_params":         inputs,
				},
			})
		}()
		defer func() {
			cancel()
			<-done
		}()
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			if reqs := svc.PendingRequests(sess.ID); len(reqs) == 1 {
				// A Bot's card stays until it is answered; make room for the next.
				if botID != "" {
					if err := svc.RespondRequest(context.Background(), sess.ID, reqs[0].ID, agentproto.RequestDecision{Action: "decline"}); err != nil {
						t.Fatal(err)
					}
				}
				return reqs[0]
			}
		}
		t.Fatal("no pending request")
		return agentproto.PendingRequest{}
	}
	key := func(req agentproto.PendingRequest) string {
		t.Helper()
		a, ok := botaction.FromRequest(req)
		if !ok {
			t.Fatalf("no action in %+v", req)
		}
		return a.Key()
	}

	list := pending("bot-1", "list_messages", map[string]any{"limit": 5})
	if list.ToolName != "list_messages" || list.ToolArguments != `{"limit":5}` {
		t.Fatalf("tool = %q, inputs = %q", list.ToolName, list.ToolArguments)
	}
	// Codex's own wording of the question says no more than the card's title.
	if list.Reason != "" {
		t.Fatalf("reason = %q", list.Reason)
	}
	send := pending("bot-1", "send_message", map[string]any{"text": "hi"})
	other := pending("bot-1", "send_message", map[string]any{"text": "bye"})
	// A card's answer is kept by key, so one call's must never answer another's.
	if key(list) == key(send) || key(send) == key(other) {
		t.Fatal("different calls share one answer")
	}

	own := pending("", "list_messages", map[string]any{"limit": 5})
	if own.ToolName != "" || own.ToolArguments != "" {
		t.Fatalf("a session of the user's own changed: tool = %q, inputs = %q", own.ToolName, own.ToolArguments)
	}
	if own.Reason == "" {
		t.Fatal("a session of the user's own lost the question")
	}
}
