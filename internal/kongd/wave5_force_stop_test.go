package kongd

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"os"
	"path/filepath"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/daemonctl"
	"kong/internal/kongrpc"
)

func TestAgentSessionForceStopAndInterruptOptions(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	repoDir := t.TempDir()
	tr := &stubCodexTransport{}
	tr.onSend = func(_ context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		switch req.Method {
		case "account/read":
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{"requiresOpenaiAuth":false}`)}, nil
		case "model/list":
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{"data":[]}`)}, nil
		case "thread/start":
			b, _ := json.Marshal(map[string]any{
				"approvalPolicy":    "on-request",
				"approvalsReviewer": "user",
				"cwd":               repoDir,
				"model":             "gpt-5.4",
				"modelProvider":     "openai",
				"sandbox":           map[string]any{"type": "workspaceWrite"},
				"thread": map[string]any{
					"id":            "thr-force-1",
					"projectId":     nil,
					"sessionId":     "ws-force",
					"cliVersion":    "0.169.0",
					"createdAt":     1700000000,
					"cwd":           repoDir,
					"modelProvider": "openai",
					"preview":       "force",
					"source":        "exec",
					"status":        map[string]any{"type": "idle"},
					"turns":         []any{},
					"updatedAt":     1700000000,
					"ephemeral":     false,
				},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "turn/start":
			b, _ := json.Marshal(map[string]any{
				"turn": map[string]any{"id": "turn-force-1", "status": "inProgress", "items": []any{}},
			})
			go tr.emitNotify(context.Background(), "turn/started", map[string]any{
				"threadId": "thr-force-1",
				"turn":     map[string]any{"id": "turn-force-1", "status": "inProgress", "items": []any{}},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "turn/interrupt":
			go tr.emitNotify(context.Background(), "turn/completed", map[string]any{
				"threadId": "thr-force-1",
				"turn":     map[string]any{"id": "turn-force-1", "status": "interrupted", "durationMs": 20, "items": []any{}},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
		default:
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
		}
	}

	stateDir := t.TempDir()
	resolved, err := daemonctl.ResolveConfig(daemonctl.Config{
		StateDir:   stateDir,
		SocketPath: filepath.Join(stateDir, "force-stop.sock"),
	})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(resolved, log.New(io.Discard, "", 0), WithServerDeps(ServerDeps{
		CodexTransportFactory: func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
			return tr, "/opt/homebrew/bin/codex", nil
		},
	}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.agent.Close() })
	t.Cleanup(func() { _ = srv.terms.Close() })

	runCtx, stopRun := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() { errCh <- srv.Run(runCtx) }()
	t.Cleanup(func() {
		stopRun()
		<-errCh
	})

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(resolved.SocketPath); err == nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	cl, _, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
		Config:      resolved,
		ClientLabel: "force-stop-test",
		AutoStart:   false,
	})
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer cl.Close(ctx)

	var projResp struct {
		Project agentproto.Project `json:"project"`
	}
	if _, err := cl.Call(ctx, "agent.project.add", map[string]any{"name": "ForceRepo", "root_path": repoDir}, &projResp); err != nil {
		t.Fatalf("agent.project.add: %v", err)
	}
	var sessResp struct {
		Session agentproto.Session `json:"session"`
	}
	if _, err := cl.Call(ctx, "agent.session.create", map[string]any{"project_id": projResp.Project.ID, "title": "Force"}, &sessResp); err != nil {
		t.Fatalf("agent.session.create: %v", err)
	}
	sid := sessResp.Session.ID

	if _, err := cl.Call(ctx, "agent.turn.start", map[string]any{"session_id": sid, "prompt": "run"}, nil); err != nil {
		t.Fatalf("agent.turn.start: %v", err)
	}
	if _, err := srv.agent.EnqueueTurn(ctx, agentproto.StartTurnOptions{SessionID: sid, Prompt: "queued-1"}); err != nil {
		t.Fatalf("EnqueueTurn: %v", err)
	}
	if _, err := cl.Call(ctx, "agent.turn.interrupt", map[string]any{
		"session_id":  sid,
		"clear_queue": true,
	}, nil); err != nil {
		t.Fatalf("agent.turn.interrupt clear_queue: %v", err)
	}
	if q := srv.agent.QueuedTurns(sid); len(q) != 0 {
		t.Fatalf("expected queue cleared by interrupt clear_queue=true, got %+v", q)
	}

	var resp map[string]any
	if _, err := cl.Call(ctx, "agent.session.force_stop", map[string]any{"session_id": sid}, &resp); err != nil {
		t.Fatalf("agent.session.force_stop: %v", err)
	}
	if ok, _ := resp["ok"].(bool); !ok {
		t.Fatalf("expected ok=true from force_stop, got %+v", resp)
	}

	var forceViaInt map[string]any
	if _, err := cl.Call(ctx, "agent.turn.interrupt", map[string]any{
		"session_id": sid,
		"force":      true,
	}, &forceViaInt); err != nil {
		t.Fatalf("agent.turn.interrupt force=true: %v", err)
	}
	if forced, _ := forceViaInt["forced"].(bool); !forced {
		t.Fatalf("expected forced=true response, got %+v", forceViaInt)
	}
}
