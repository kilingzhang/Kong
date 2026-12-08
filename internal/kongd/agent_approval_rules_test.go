package kongd

import (
	"context"
	"encoding/json"
	"io"
	"kong/internal/agentproto"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"log"
	"testing"
	"time"
)

func TestAgentRequestRespondRememberAndRemoveApprovalRuleRPC(t *testing.T) {
	for _, name := range []string{"KONG_SERVER_SOCK", "KONG_SERVER", "KONG_STATE_DIR"} {
		t.Setenv(name, "")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	resolved, err := daemonctl.ResolveConfig(daemonctl.Config{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	server, err := NewServer(resolved, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.agent.Close() })
	t.Cleanup(func() { _ = server.terms.Close() })

	peer := newTestConn("test-peer", kongproto.Principal{}, nil).cl
	callRPC := func(method string, params, out any) {
		t.Helper()
		var payload json.RawMessage
		if params != nil {
			raw, mErr := json.Marshal(params)
			if mErr != nil {
				t.Fatal(mErr)
			}
			payload = raw
		}
		res, apiErr := server.dispatchAgentMethod(ctx, peer, method, payload)
		if apiErr != nil {
			t.Fatalf("%s failed: %v", method, apiErr)
		}
		if out != nil {
			if uErr := json.Unmarshal(res, out); uErr != nil {
				t.Fatalf("decode %s: %v", method, uErr)
			}
		}
	}

	var projOut struct {
		Project agentproto.Project `json:"project"`
	}
	callRPC("agent.project.add", map[string]any{"name": "RPCRules", "root_path": t.TempDir()}, &projOut)

	sess, _, err := server.agent.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: projOut.Project.ID,
		Engine:    agentproto.EngineClaude,
	})
	if err != nil {
		t.Fatal(err)
	}

	req := agentproto.PendingRequest{
		ID:        "req-rpc-1",
		Kind:      agentproto.PendingRequestCommandExecution,
		SessionID: sess.ID,
		Command:   "go test ./internal/kongd",
	}
	done := make(chan struct{})
	go func() {
		_, _ = server.agent.WaitPendingRequest(ctx, req, nil, func(dec agentproto.RequestDecision) (any, string, error) {
			return dec, dec.Action, nil
		})
		close(done)
	}()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if len(server.agent.PendingRequests(sess.ID)) == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	callRPC("agent.request.respond", map[string]any{
		"session_id":           sess.ID,
		"request_id":           req.ID,
		"action":               "accept",
		"remember_for_project": true,
		"rule_pattern":         "cmd:go test",
		"handlerAttribution":   "user",
	}, nil)
	<-done

	var idxOut agentproto.IndexSnapshot
	callRPC("agent.index.list", nil, &idxOut)
	var savedRuleID string
	for _, p := range idxOut.Projects {
		if p.ID == projOut.Project.ID && len(p.ApprovalRules) == 1 {
			savedRuleID = p.ApprovalRules[0].ID
		}
	}
	if savedRuleID == "" {
		t.Fatalf("expected 1 persisted approval rule via RPC, projects=%+v", idxOut.Projects)
	}

	var remOut struct {
		Project agentproto.Project `json:"project"`
	}
	callRPC("agent.project.approval_rule.remove", map[string]any{
		"project_id": projOut.Project.ID,
		"rule_id":    savedRuleID,
	}, &remOut)
	if len(remOut.Project.ApprovalRules) != 0 {
		t.Fatalf("expected rule removed, got %+v", remOut.Project.ApprovalRules)
	}
}
