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

	"github.com/dominicnunez/codex-sdk-go/appserver"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/agentsvc"
)

func TestBatch1AgentRPCMethodsEndToEnd(t *testing.T) {
	stateDir := t.TempDir()
	repoDir := filepath.Join(stateDir, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	tr := &stubCodexTransport{}
	client := protocol.NewClient(tr)
	proc := appserver.NewProcessFromClient(client)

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

	tr.onSend = func(ctx context.Context, req protocol.Request) (protocol.Response, error) {
		switch req.Method {
		case "account/read":
			b, _ := json.Marshal(map[string]any{"requiresOpenaiAuth": false})
			return protocol.Response{ID: req.ID, Result: b}, nil
		case "model/list":
			b, _ := json.Marshal(map[string]any{"data": []any{}})
			return protocol.Response{ID: req.ID, Result: b}, nil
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
			return protocol.Response{ID: req.ID, Result: b}, nil
		case "turn/start":
			b, _ := json.Marshal(map[string]any{
				"turn": map[string]any{"id": "turn-rpc-1", "status": "inProgress", "items": []any{}},
			})
			return protocol.Response{ID: req.ID, Result: b}, nil
		case "thread/read":
			b, _ := json.Marshal(map[string]any{"thread": mockThread("thr-rpc-1")})
			return protocol.Response{ID: req.ID, Result: b}, nil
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
			return protocol.Response{ID: req.ID, Result: b}, nil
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
			return protocol.Response{ID: req.ID, Result: b}, nil
		case "thread/rollback", "thread/revert", "thread/metadata/update":
			b, _ := json.Marshal(map[string]any{"thread": mockThread("thr-rpc-1")})
			return protocol.Response{ID: req.ID, Result: b}, nil
		case "thread/loaded/list":
			b, _ := json.Marshal(map[string]any{"data": []string{"thr-rpc-1"}})
			return protocol.Response{ID: req.ID, Result: b}, nil
		case "thread/list", "thread/turns/list":
			b, _ := json.Marshal(map[string]any{"data": []any{}})
			return protocol.Response{ID: req.ID, Result: b}, nil
		case "thread/items/list":
			return protocol.Response{ID: req.ID, Result: json.RawMessage(`{"data":[{"turnId":"turn-rpc-1","item":{"type":"userMessage","id":"first","content":[{"type":"text","text":"hi"}]}}]}`)}, nil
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
			return protocol.Response{ID: req.ID, Result: b}, nil
		case "thread/goal/clear":
			b, _ := json.Marshal(map[string]any{"cleared": true})
			return protocol.Response{ID: req.ID, Result: b}, nil
		case "thread/attachment/add":
			b, _ := json.Marshal(map[string]any{
				"attachment": map[string]any{"attachmentType": "note", "createdAt": 1, "id": "a1", "identityKey": "k1", "payload": map[string]any{"n": 1}},
				"outcome":    "created",
			})
			return protocol.Response{ID: req.ID, Result: b}, nil
		case "thread/attachment/list", "thread/attachmentOwner/list":
			b, _ := json.Marshal(map[string]any{"data": []any{}})
			return protocol.Response{ID: req.ID, Result: b}, nil
		case "thread/unsubscribe":
			b, _ := json.Marshal(map[string]any{"status": "unsubscribed"})
			return protocol.Response{ID: req.ID, Result: b}, nil
		case "review/start":
			b, _ := json.Marshal(map[string]any{
				"reviewThreadId": "thr-rpc-1",
				"turn":           map[string]any{"id": "turn-rev-rpc", "status": "inProgress", "items": []any{}},
			})
			return protocol.Response{ID: req.ID, Result: b}, nil
		default:
			return protocol.Response{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
		}
	}

	resolved, err := ResolveConfig(Config{
		StateDir: stateDir,
		CodexProcessFactory: func(context.Context) (*appserver.Process, string, error) {
			return proc, "/opt/homebrew/bin/codex", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(resolved, log.New(io.Discard, "", 0))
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

	c, _, err := Connect(ctx, ClientOptions{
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
	var sources []agentsvc.MemoryCitationSource
	if _, err := c.Call(ctx, "agent.memory_citations.read", []agentsvc.MemoryCitationEntryMeta{
		{Path: "MEMORY.md", LineStart: 2, LineEnd: 2},
		{Path: "missing.md", LineStart: 1, LineEnd: 1},
	}, &sources); err != nil {
		t.Fatalf("agent.memory_citations.read: %v", err)
	}
	if len(sources) != 2 || sources[0] != (agentsvc.MemoryCitationSource{Path: memoryPath, Excerpt: "Cited statement"}) ||
		sources[1] != (agentsvc.MemoryCitationSource{}) {
		t.Fatalf("unexpected memory sources: %+v", sources)
	}

	var projOut struct {
		Project agentsvc.Project `json:"project"`
	}
	if _, err := c.Call(ctx, "agent.project.add", map[string]any{"name": "RPC", "root_path": repoDir}, &projOut); err != nil {
		t.Fatalf("agent.project.add: %v", err)
	}
	var sessOut struct {
		Session agentsvc.Session `json:"session"`
	}
	if _, err := c.Call(ctx, "agent.session.create", map[string]any{"project_id": projOut.Project.ID, "title": "Base"}, &sessOut); err != nil {
		t.Fatalf("agent.session.create: %v", err)
	}
	previews, err := c.AgentFirstUserMessages(ctx, []string{sessOut.Session.ID})
	if item, ok := previews[sessOut.Session.ID]; err != nil || !ok || item != nil {
		t.Fatalf("new session preview: %+v, %v", previews, err)
	}
	if _, err := c.Call(ctx, "agent.turn.start", map[string]any{"session_id": sessOut.Session.ID, "prompt": "hi"}, nil); err != nil {
		t.Fatalf("agent.turn.start: %v", err)
	}
	previews, err = c.AgentFirstUserMessages(ctx, []string{sessOut.Session.ID})
	if item := previews[sessOut.Session.ID]; err != nil || item == nil || item.Text != "hi" {
		t.Fatalf("started session preview: %+v, %v", previews, err)
	}

	var forkOut struct {
		Session agentsvc.Session       `json:"session"`
		Index   agentsvc.IndexSnapshot `json:"index"`
	}
	if _, err := c.Call(ctx, "agent.session.fork", agentsvc.ForkSessionOptions{SessionID: sessOut.Session.ID}, &forkOut); err != nil {
		t.Fatalf("agent.session.fork: %v", err)
	}
	if forkOut.Session.Lineage.ForkedFromID != sessOut.Session.ID {
		t.Fatalf("expected forked_from_id=%q, got %+v", sessOut.Session.ID, forkOut.Session)
	}

	if _, err := c.Call(ctx, "agent.session.archive", map[string]any{"session_id": forkOut.Session.ID}, nil); err != nil {
		t.Fatalf("agent.session.archive: %v", err)
	}
	if _, err := c.Call(ctx, "agent.session.unarchive", map[string]any{"session_id": forkOut.Session.ID}, nil); err != nil {
		t.Fatalf("agent.session.unarchive: %v", err)
	}
	if _, err := c.Call(ctx, "agent.session.delete", map[string]any{"session_id": forkOut.Session.ID}, nil); err != nil {
		t.Fatalf("agent.session.delete: %v", err)
	}

	for _, call := range []struct {
		method string
		params any
	}{
		{"agent.session.rollback", map[string]any{"session_id": sessOut.Session.ID, "num_turns": 1}},
		{"agent.session.revert", map[string]any{"session_id": sessOut.Session.ID, "before_turn_id": "t-1"}},
		{"agent.session.mark_read", map[string]any{"session_id": sessOut.Session.ID}},
		{"agent.threads.sync", map[string]any{"project_id": projOut.Project.ID}},
		{"agent.threads.list", map[string]any{"cwd": repoDir, "limit": 10}},
		{"agent.threads.loaded", map[string]any{}},
		{"agent.thread.turns", map[string]any{"session_id": sessOut.Session.ID}},
		{"agent.thread.items", map[string]any{"session_id": sessOut.Session.ID}},
		{"agent.thread.goal.set", agentsvc.ThreadGoalSetOptions{SessionID: sessOut.Session.ID, Objective: "Verify RPC"}},
		{"agent.thread.goal.get", map[string]any{"session_id": sessOut.Session.ID}},
		{"agent.thread.goal.clear", map[string]any{"session_id": sessOut.Session.ID}},
		{"agent.thread.attachment.add", map[string]any{"session_id": sessOut.Session.ID, "attachment_type": "note", "identity_key": "k1", "payload": json.RawMessage(`{"n":1}`)}},
		{"agent.thread.attachment.list", map[string]any{"session_id": sessOut.Session.ID, "attachment_type": "note"}},
		{"agent.thread.attachment.owners", map[string]any{"attachment_type": "note", "identity_key": "k1"}},
		{"agent.thread.attachment.remove", map[string]any{"session_id": sessOut.Session.ID, "attachment_type": "note", "identity_key": "k1"}},
		{"agent.thread.metadata.update", agentsvc.ThreadMetadataPatch{SessionID: sessOut.Session.ID, ClearBranch: true}},
		{"agent.thread.shell", map[string]any{"session_id": sessOut.Session.ID, "command": "pwd"}},
		{"agent.thread.guardian.approve", map[string]any{"session_id": sessOut.Session.ID, "event": map[string]any{"id": "a1"}}},
		{"agent.thread.inject_items", map[string]any{"session_id": sessOut.Session.ID, "items": []any{map[string]any{"type": "enteredReviewMode", "id": "i1", "review": "ok"}}}},
		{"agent.thread.unsubscribe", map[string]any{"session_id": sessOut.Session.ID}},
		{"agent.review.start", agentsvc.ReviewStartOptions{SessionID: sessOut.Session.ID, TargetKind: "uncommittedChanges"}},
	} {
		if _, err := c.Call(ctx, call.method, call.params, nil); err != nil {
			t.Fatalf("%s failed: %v", call.method, err)
		}
	}
}
