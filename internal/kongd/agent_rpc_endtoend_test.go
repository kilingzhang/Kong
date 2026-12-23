package kongd

import (
	"context"
	"encoding/json"
	"io"
	"kong/internal/agentproto"
	"log"
	"os"
	"path/filepath"
	"testing"
	"time"

	"kong/internal/agentsvc"
	"kong/internal/daemonctl"
	"kong/internal/kongrpc"
)

func TestBatch1AgentRPCMethodsEndToEnd(t *testing.T) {
	stateDir := t.TempDir()
	repoDir := filepath.Join(stateDir, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	tr := &stubCodexTransport{}

	mockThread := func(id string) map[string]any {
		return map[string]any{
			"id":            id,
			"projectId":     nil,
			"sessionId":     "rpc-sess",
			"cliVersion":    "1.0.0",
			"createdAt":     1700000000,
			"cwd":           repoDir,
			"modelProvider": "openai",
			"preview":       "",
			"source":        "exec",
			"status":        map[string]any{"type": "idle"},
			"turns":         []any{},
			"updatedAt":     1700000000,
			"ephemeral":     false,
		}
	}

	interruptedTurn := map[string]any{"id": "turn-rpc-1", "status": "interrupted", "items": []any{
		map[string]any{"type": "userMessage", "id": "first", "content": []any{map[string]any{"type": "text", "text": "hi"}}},
	}}
	tr.onSend = func(ctx context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		switch req.Method {
		case "account/read":
			b, _ := json.Marshal(map[string]any{"requiresOpenaiAuth": false})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "model/list":
			b, _ := json.Marshal(map[string]any{"data": []any{}})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "thread/start":
			b, _ := json.Marshal(map[string]any{
				"approvalPolicy":    "on-request",
				"approvalsReviewer": "user",
				"cwd":               repoDir,
				"model":             "gpt-5.4",
				"modelProvider":     "openai",
				"sandbox":           map[string]any{"type": "workspaceWrite"},
				"thread":            mockThread("thr-rpc-1"),
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "turn/start":
			b, _ := json.Marshal(map[string]any{
				"turn": map[string]any{"id": "turn-rpc-1", "status": "inProgress", "items": []any{}},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "thread/read":
			thread := mockThread("thr-rpc-1")
			thread["turns"] = []any{interruptedTurn}
			b, _ := json.Marshal(map[string]any{"thread": thread})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "thread/resume":
			b, _ := json.Marshal(map[string]any{
				"approvalPolicy":    "on-request",
				"approvalsReviewer": "user",
				"cwd":               repoDir,
				"model":             "gpt-5.4",
				"modelProvider":     "openai",
				"sandbox":           map[string]any{"type": "workspaceWrite"},
				"thread":            mockThread("thr-rpc-1"),
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "thread/fork":
			b, _ := json.Marshal(map[string]any{
				"approvalPolicy":    "on-request",
				"approvalsReviewer": "user",
				"cwd":               repoDir,
				"model":             "gpt-5.4",
				"modelProvider":     "openai",
				"sandbox":           map[string]any{"type": "workspaceWrite"},
				"thread":            mockThread("thr-rpc-fork"),
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "thread/metadata/update":
			b, _ := json.Marshal(map[string]any{"thread": mockThread("thr-rpc-1")})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "thread/loaded/list":
			b, _ := json.Marshal(map[string]any{"data": []string{"thr-rpc-1"}})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "turn/interrupt":
			go tr.emitNotify(context.Background(), "turn/completed", map[string]any{
				"threadId": "thr-rpc-1",
				"turn":     interruptedTurn,
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
		case "thread/turns/list":
			b, _ := json.Marshal(map[string]any{"data": []any{interruptedTurn}})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "thread/list":
			b, _ := json.Marshal(map[string]any{"data": []any{}})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "thread/items/list":
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{"data":[{"turnId":"turn-rpc-1","item":{"type":"userMessage","id":"first","content":[{"type":"text","text":"hi"}]}}]}`)}, nil
		case "thread/goal/set", "thread/goal/get":
			b, _ := json.Marshal(map[string]any{
				"goal": map[string]any{
					"createdAt":       1700000100,
					"objective":       "Verify RPC",
					"status":          "active",
					"threadId":        "thr-rpc-1",
					"timeUsedSeconds": 1,
					"tokensUsed":      100,
					"updatedAt":       1700000200,
				},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "thread/goal/clear":
			b, _ := json.Marshal(map[string]any{"cleared": true})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "thread/attachment/add":
			b, _ := json.Marshal(map[string]any{
				"attachment": map[string]any{"attachmentType": "note", "createdAt": 1, "id": "a1", "identityKey": "k1", "payload": map[string]any{"n": 1}},
				"outcome":    "created",
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "thread/attachment/list", "thread/attachmentOwner/list":
			b, _ := json.Marshal(map[string]any{"data": []any{}})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "thread/unsubscribe":
			b, _ := json.Marshal(map[string]any{"status": "unsubscribed"})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "review/start":
			b, _ := json.Marshal(map[string]any{
				"reviewThreadId": "thr-rpc-1",
				"turn":           map[string]any{"id": "turn-rev-rpc", "status": "inProgress", "items": []any{}},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		default:
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
		}
	}

	resolved, err := daemonctl.ResolveConfig(daemonctl.Config{
		StateDir: stateDir,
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

	srvCtx, srvCancel := context.WithCancel(context.Background())
	srvDone := make(chan error, 1)
	go func() { srvDone <- srv.Run(srvCtx) }()
	t.Cleanup(func() {
		srvCancel()
		<-srvDone
	})

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(resolved.SocketPath); err == nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	c, _, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
		Config:      resolved,
		ClientLabel: "batch1-rpc",
		AutoStart:   false,
	})
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer c.Close(ctx)

	memoryHome := t.TempDir()
	t.Setenv("CODEX_HOME", memoryHome)
	if err := os.Mkdir(filepath.Join(memoryHome, "memories"), 0700); err != nil {
		t.Fatal(err)
	}
	memoryPath := filepath.Join(memoryHome, "memories", "MEMORY.md")
	if err := os.WriteFile(memoryPath, []byte("heading\nCited statement\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var sources []agentproto.MemoryCitationSource
	if err := c.Call(ctx, "agent.memory_citations.read", []agentproto.MemoryCitationEntryMeta{
		{Path: "MEMORY.md", LineStart: 2, LineEnd: 2},
		{Path: "missing.md", LineStart: 1, LineEnd: 1},
	}, &sources); err != nil {
		t.Fatalf("agent.memory_citations.read: %v", err)
	}
	if len(sources) != 2 || sources[0] != (agentproto.MemoryCitationSource{Path: memoryPath, Excerpt: "Cited statement"}) ||
		sources[1] != (agentproto.MemoryCitationSource{}) {
		t.Fatalf("unexpected memory sources: %+v", sources)
	}

	var projOut struct {
		Project agentproto.Project `json:"project"`
	}
	if err := c.Call(ctx, "agent.project.add", map[string]any{"name": "RPC", "root_path": repoDir}, &projOut); err != nil {
		t.Fatalf("agent.project.add: %v", err)
	}
	var sessOut struct {
		Session agentproto.Session `json:"session"`
	}
	if err := c.Call(ctx, "agent.session.create", map[string]any{"project_id": projOut.Project.ID, "title": "Base"}, &sessOut); err != nil {
		t.Fatalf("agent.session.create: %v", err)
	}
	if err := c.Call(ctx, "agent.turn.start", map[string]any{"session_id": sessOut.Session.ID, "prompt": "hi"}, nil); err != nil {
		t.Fatalf("agent.turn.start: %v", err)
	}

	var forkOut struct {
		Session agentproto.Session       `json:"session"`
		Index   agentproto.IndexSnapshot `json:"index"`
	}
	if err := c.Call(ctx, "agent.session.fork", agentproto.ForkSessionOptions{SessionID: sessOut.Session.ID}, &forkOut); err != nil {
		t.Fatalf("agent.session.fork: %v", err)
	}
	if forkOut.Session.Lineage.ForkedFromID != sessOut.Session.ID {
		t.Fatalf("expected forked_from_id=%q, got %+v", sessOut.Session.ID, forkOut.Session)
	}

	if err := c.Call(ctx, "agent.session.archive", map[string]any{"session_id": forkOut.Session.ID}, nil); err != nil {
		t.Fatalf("agent.session.archive: %v", err)
	}
	if err := c.Call(ctx, "agent.session.unarchive", map[string]any{"session_id": forkOut.Session.ID}, nil); err != nil {
		t.Fatalf("agent.session.unarchive: %v", err)
	}
	if err := c.Call(ctx, "agent.session.delete", map[string]any{"session_id": forkOut.Session.ID}, nil); err != nil {
		t.Fatalf("agent.session.delete: %v", err)
	}

	for _, call := range []struct {
		method string
		params any
	}{
		{"agent.session.rollback.preview", map[string]any{"session_id": sessOut.Session.ID}},
		{"agent.session.rollback.apply", map[string]any{"session_id": sessOut.Session.ID, "before_turn_id": "turn-rpc-1"}},
		{"agent.session.rollback.undo", map[string]any{"session_id": sessOut.Session.ID}},
		{"agent.session.mark_read", map[string]any{"session_id": sessOut.Session.ID}},
		{"provider.external_sessions.sync", map[string]any{"driver": agentproto.EngineCodex, "project_id": projOut.Project.ID}},
		{"agent.review.start", agentproto.ReviewStartOptions{SessionID: sessOut.Session.ID, TargetKind: "uncommittedChanges"}},
	} {
		if err := c.Call(ctx, call.method, call.params, nil); err != nil {
			t.Fatalf("%s failed: %v", call.method, err)
		}
	}
}
