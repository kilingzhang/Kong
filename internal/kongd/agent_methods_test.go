package kongd

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"kong/internal/agentproto"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentsvc"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

type testWireUserInput struct {
	Type   string `json:"type"`
	Path   string `json:"path,omitempty"`
	Detail string `json:"detail,omitempty"`
}

type stubCodexTransport struct {
	mu       sync.Mutex
	notifyFn agentsvc.MockJSONRPCNotificationHandler
	reqFn    agentsvc.MockJSONRPCRequestHandler
	onSend   func(ctx context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error)
}

func (m *stubCodexTransport) Send(ctx context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
	m.mu.Lock()
	fn := m.onSend
	m.mu.Unlock()
	if fn == nil {
		return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
	}
	return fn(ctx, req)
}

func (m *stubCodexTransport) Notify(context.Context, agentsvc.MockJSONRPCNotification) error {
	return nil
}
func (m *stubCodexTransport) OnRequest(h agentsvc.MockJSONRPCRequestHandler) {
	m.mu.Lock()
	m.reqFn = h
	m.mu.Unlock()
}
func (m *stubCodexTransport) OnNotify(h agentsvc.MockJSONRPCNotificationHandler) {
	m.mu.Lock()
	m.notifyFn = h
	m.mu.Unlock()
}
func (m *stubCodexTransport) Close() error { return nil }

func (m *stubCodexTransport) emitNotify(ctx context.Context, method string, params any) {
	m.mu.Lock()
	fn := m.notifyFn
	m.mu.Unlock()
	if fn == nil {
		return
	}
	raw, _ := json.Marshal(params)
	fn(ctx, agentsvc.MockJSONRPCNotification{JSONRPC: "2.0", Method: method, Params: raw})
}

func (m *stubCodexTransport) sendServerRequest(ctx context.Context, id any, method string, params any) (agentsvc.MockJSONRPCResponse, error) {
	m.mu.Lock()
	fn := m.reqFn
	m.mu.Unlock()
	raw, _ := json.Marshal(params)
	return fn(ctx, agentsvc.MockJSONRPCRequest{
		JSONRPC: "2.0",
		ID:      agentsvc.MockJSONRPCID{Value: id},
		Method:  method,
		Params:  raw,
	})
}

func TestAgentSideChatRPCsAndSessionDeleteCascade(t *testing.T) {
	for _, name := range []string{"KONG_SERVER_SOCK", "KONG_SERVER", "KONG_STATE_DIR"} {
		t.Setenv(name, "")
	}
	ctx := context.Background()
	repoDir := t.TempDir()
	completedTurn := map[string]any{
		"id": "side-turn", "status": "completed", "items": []any{
			map[string]any{"type": "userMessage", "id": "side-question", "content": []any{
				map[string]any{"type": "text", "text": "Why does it fail?"},
			}},
			map[string]any{"type": "agentMessage", "id": "side-reply", "text": "The input is missing."},
		},
	}
	transport := &stubCodexTransport{onSend: func(_ context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		thread := map[string]any{
			"id": "side-thread", "cwd": repoDir, "modelProvider": "openai", "source": "exec",
			"cliVersion": "1.0.0", "status": map[string]any{"type": "idle"}, "turns": []any{},
			"createdAt": 1700000000, "updatedAt": 1700000000, "preview": "", "ephemeral": false,
			"projectId": nil, "sessionId": "side-session",
		}
		var result any = map[string]any{}
		switch req.Method {
		case "account/read":
			result = map[string]any{"requiresOpenaiAuth": false}
		case "model/list":
			result = map[string]any{"data": []any{}}
		case "thread/start":
			result = map[string]any{
				"approvalPolicy": "on-request", "approvalsReviewer": "user",
				"cwd": repoDir, "model": "gpt-5.4", "modelProvider": "openai",
				"sandbox": map[string]any{"type": "workspaceWrite"}, "thread": thread,
			}
		case "turn/start":
			result = map[string]any{"turn": map[string]any{"id": "side-turn", "status": "inProgress", "items": []any{}}}
		case "thread/read":
			thread["turns"] = []any{completedTurn}
			result = map[string]any{"thread": thread}
		}
		body, err := json.Marshal(result)
		return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: body}, err
	}}
	resolved, err := daemonctl.ResolveConfig(daemonctl.Config{
		StateDir: t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	server, err := NewServer(resolved, log.New(io.Discard, "", 0), WithServerDeps(ServerDeps{
		CodexTransportFactory: func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
			return transport, "/opt/homebrew/bin/codex", nil
		},
	}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.agent.Close() })
	t.Cleanup(func() { _ = server.terms.Close() })
	project, _, err := server.agent.AddProject("Side chats", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	parent, _, err := server.agent.CreateSession(project.ID, "Main", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	peer := &controlConn{outCh: make(chan []byte, 16)}
	call := func(method, key, id string, out any) *kongproto.APIError {
		t.Helper()
		payload, err := json.Marshal(map[string]string{key: id})
		if err != nil {
			t.Fatal(err)
		}
		raw, apiErr := server.dispatchAgentMethod(ctx, peer, method, payload)
		if apiErr == nil && out != nil {
			if err := json.Unmarshal(raw, out); err != nil {
				t.Fatalf("decode %s: %v", method, err)
			}
		}
		return apiErr
	}
	type sessionReply struct {
		Session agentproto.Session       `json:"session"`
		Index   agentproto.IndexSnapshot `json:"index"`
	}
	createSide := func() agentproto.Session {
		t.Helper()
		var reply sessionReply
		if apiErr := call("agent.sidechat.create", "parent_session_id", parent.ID, &reply); apiErr != nil {
			t.Fatal(apiErr)
		}
		side := reply.Session
		if side.ID == "" || side.Lineage.ParentSessionID != parent.ID || !side.IsSideChat() ||
			side.SideChat == nil || !side.SideChat.ForkPending || side.IsRetainedSideChat() || !slices.ContainsFunc(reply.Index.Sessions, func(session agentproto.Session) bool {
			return session.ID == side.ID
		}) {
			t.Fatalf("unexpected created side chat: %+v", reply)
		}
		return side
	}
	if apiErr := call("agent.sidechat.create", "parent_session_id", "missing", nil); apiErr == nil || apiErr.Code != kongproto.ErrCodeNotFound {
		t.Fatalf("create with missing parent returned %v", apiErr)
	}
	side := createSide()
	if apiErr := call("agent.sidechat.merge_back", "session_id", side.ID, nil); apiErr == nil || apiErr.Code != kongproto.ErrCodeBadRequest {
		t.Fatalf("merge-back of unstarted side chat returned %v", apiErr)
	}

	if _, _, err := server.agent.StartTurnWithOptions(ctx, side.ID, "Why does it fail?", agentproto.TurnOptions{}); err != nil {
		t.Fatal(err)
	}
	if apiErr := call("agent.sidechat.merge_back", "session_id", side.ID, nil); apiErr == nil || apiErr.Message != "Available after a finished reply." {
		t.Fatalf("merge-back while running returned %v", apiErr)
	}
	transport.emitNotify(ctx, "turn/completed", map[string]any{"threadId": "side-thread", "turn": completedTurn})
	var promoted sessionReply
	if apiErr := call("agent.sidechat.promote", "session_id", side.ID, &promoted); apiErr != nil {
		t.Fatal(apiErr)
	}
	if promoted.Session.ID != side.ID || promoted.Session.ActiveNativeThreadID() != "side-thread" ||
		promoted.Session.Lineage.ParentSessionID != parent.ID || !promoted.Session.IsRetainedSideChat() || promoted.Session.MessageCount != 1 {
		t.Fatalf("promotion did not retain the existing side chat: %+v", promoted.Session)
	}

	var merged sessionReply
	if apiErr := call("agent.sidechat.merge_back", "session_id", side.ID, &merged); apiErr != nil {
		t.Fatal(apiErr)
	}
	if merged.Session.ID != parent.ID || merged.Session.SideChat == nil || !merged.Session.SideChat.MergeBackPending || merged.Session.SideChat.MergeBackSourceSessionID != side.ID ||
		merged.Session.SideChat.MergeBackDigest != "" {
		t.Fatalf("unexpected merge-back wire parent: %+v", merged.Session)
	}
	storedParent, _, ok := server.agent.FindSession(parent.ID)
	if !ok || storedParent.SideChat == nil || storedParent.SideChat.MergeBackDigest != "- User: Why does it fail?\n- Assistant: The input is missing." {
		t.Fatalf("unexpected merge-back stored parent: ok=%v sess=%+v", ok, storedParent)
	}
	if apiErr := call("agent.sidechat.merge_back", "session_id", side.ID, nil); apiErr != nil {
		t.Fatalf("refreshing same-side merge-back returned %v", apiErr)
	}

	unused := createSide()
	sibling := createSide()
	if apiErr := call("agent.sidechat.merge_back", "session_id", sibling.ID, nil); apiErr == nil || !strings.Contains(apiErr.Message, "already has side chat context") {
		t.Fatalf("merge-back from a different side chat returned %v", apiErr)
	}
	other, _, err := server.agent.CreateSession(project.ID, "Unrelated", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	for _, sessionID := range []string{parent.ID, side.ID, unused.ID, sibling.ID, other.ID} {
		server.attachAgentSession(peer, sessionID)
		if _, err := server.terms.Create(kongproto.CreateParams{
			ProjectID: project.ID, AgentSessionID: sessionID, Cwd: repoDir, Command: []string{"/bin/sh"},
		}); err != nil {
			t.Fatal(err)
		}
	}
	closeSide := func(sessionID string, wantDeleted bool) {
		t.Helper()
		var reply struct {
			Deleted bool `json:"deleted"`
		}
		if apiErr := call("agent.sidechat.close", "session_id", sessionID, &reply); apiErr != nil || reply.Deleted != wantDeleted {
			t.Fatalf("close side chat %s: deleted=%v error=%v", sessionID, reply.Deleted, apiErr)
		}
	}
	closeSide(side.ID, false)
	closeSide(unused.ID, true)
	if _, active := server.findActiveSession(unused.ID); active || server.agentSubState.agentSubs[unused.ID] != nil ||
		slices.ContainsFunc(server.terms.List(), func(info kongproto.SessionInfo) bool { return info.AgentSessionID == unused.ID }) {
		t.Fatal("unused side chat close left session resources")
	}

	var deleted struct {
		Index agentproto.IndexSnapshot `json:"index"`
	}
	if apiErr := call("agent.session.delete", "session_id", parent.ID, &deleted); apiErr != nil {
		t.Fatal(apiErr)
	}
	if len(deleted.Index.Sessions) != 1 || deleted.Index.Sessions[0].ID != other.ID {
		t.Fatalf("parent deletion left cascading sessions: %+v", deleted.Index.Sessions)
	}
	if len(server.agentSubState.agentSubs) != 1 || len(server.agentSubState.agentSubs[other.ID]) != 1 || len(server.agentSubState.connSubs[peer]) != 1 {
		t.Fatalf("parent deletion left cascading subscriptions: %+v %+v", server.agentSubState.agentSubs, server.agentSubState.connSubs)
	}
	if terminals := server.terms.List(); len(terminals) != 1 || terminals[0].AgentSessionID != other.ID {
		t.Fatalf("parent deletion left cascading terminals: %+v", terminals)
	}
}

func TestAgentWebSocketSubscriptionIsolationAndLifecycle(t *testing.T) {
	stateDir, err := os.MkdirTemp("", "kong-codex-ws-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(stateDir) })
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(stateDir, "claude-config"))

	repoDir := filepath.Join(stateDir, "project")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	tr := &stubCodexTransport{}

	var (
		threadMu   sync.Mutex
		nextThread int
	)
	mockThreadWire := func(id string, turns []any) map[string]any {
		return map[string]any{
			"id":            id,
			"projectId":     nil,
			"sessionId":     "ws-sess",
			"cliVersion":    "1.0.0",
			"createdAt":     1700000000,
			"cwd":           repoDir,
			"modelProvider": "openai",
			"preview":       "",
			"source":        "exec",
			"status":        map[string]any{"type": "idle"},
			"turns":         turns,
			"updatedAt":     1700000000,
			"ephemeral":     false,
		}
	}

	tr.onSend = func(ctx context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		switch req.Method {
		case "account/read":
			b, _ := json.Marshal(map[string]any{"requiresOpenaiAuth": false})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "model/list":
			b, _ := json.Marshal(map[string]any{"data": []any{}})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "thread/start":
			threadMu.Lock()
			nextThread++
			tid := "thr-A"
			if nextThread == 2 {
				tid = "thr-B"
			}
			threadMu.Unlock()
			b, _ := json.Marshal(map[string]any{
				"approvalPolicy":    "on-request",
				"approvalsReviewer": "user",
				"cwd":               repoDir,
				"model":             "gpt-5.4",
				"modelProvider":     "openai",
				"sandbox":           map[string]any{"type": "workspaceWrite"},
				"thread":            mockThreadWire(tid, []any{}),
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "turn/start":
			var in struct {
				ThreadID string `json:"threadId"`
			}
			_ = json.Unmarshal(req.Params, &in)
			turnID := "turn-" + in.ThreadID
			b, _ := json.Marshal(map[string]any{
				"turn": map[string]any{"id": turnID, "status": "inProgress", "items": []any{}},
			})
			go func(tid, tuID string) {
				tr.emitNotify(context.Background(), "turn/started", map[string]any{
					"threadId": tid,
					"turn":     map[string]any{"id": tuID, "status": "inProgress", "items": []any{}},
				})
				tr.emitNotify(context.Background(), "item/started", map[string]any{
					"threadId":    tid,
					"turnId":      tuID,
					"startedAtMs": 1000,
					"item":        map[string]any{"type": "agentMessage", "id": "msg-" + tid, "text": ""},
				})
				tr.emitNotify(context.Background(), "item/agentMessage/delta", map[string]any{
					"threadId": tid,
					"turnId":   tuID,
					"itemId":   "msg-" + tid,
					"delta":    "delta-" + tid,
				})
				if tid == "thr-A" {
					tr.emitNotify(context.Background(), "item/completed", map[string]any{
						"threadId":      tid,
						"turnId":        tuID,
						"completedAtMs": 1200,
						"item":          map[string]any{"type": "agentMessage", "id": "msg-" + tid, "text": "delta-" + tid},
					})
					tr.emitNotify(context.Background(), "turn/completed", map[string]any{
						"threadId": tid,
						"turn":     map[string]any{"id": tuID, "status": "completed", "durationMs": 200, "items": []any{}},
					})
				}
			}(in.ThreadID, turnID)
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "turn/interrupt":
			var in struct {
				ThreadID string `json:"threadId"`
				TurnID   string `json:"turnId"`
			}
			_ = json.Unmarshal(req.Params, &in)
			go tr.emitNotify(context.Background(), "turn/completed", map[string]any{
				"threadId": in.ThreadID,
				"turn":     map[string]any{"id": in.TurnID, "status": "interrupted", "durationMs": 50, "items": []any{}},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
		case "thread/read":
			b, _ := json.Marshal(map[string]any{
				"thread": mockThreadWire("thr-A", []any{
					map[string]any{
						"id":     "turn-thr-A",
						"status": "completed",
						"items": []any{
							map[string]any{"type": "agentMessage", "id": "msg-thr-A", "text": "delta-thr-A"},
						},
					},
				}),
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
	go func() {
		srvDone <- srv.Run(srvCtx)
	}()
	t.Cleanup(func() {
		srvCancel()
		<-srvDone
	})

	// Wait until UNIX socket is listening.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(resolved.SocketPath); err == nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var (
		c1Mu     sync.Mutex
		c1Events []agentproto.SessionEvent
		c1Index  int
		c2Mu     sync.Mutex
		c2Events []agentproto.SessionEvent
		c2Index  int
	)

	c1, boot1, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
		Config:      resolved,
		ClientLabel: "ui-1",
		AutoStart:   false,
		OnEvent: func(ev kongrpc.SequencedEvent) {
			switch ev.Type {
			case "agent_index_changed":
				c1Mu.Lock()
				c1Index++
				c1Mu.Unlock()
			case "agent_session_event":
				var sev agentproto.SessionEvent
				if json.Unmarshal(ev.Data, &sev) == nil {
					c1Mu.Lock()
					c1Events = append(c1Events, sev)
					c1Mu.Unlock()
				}
			}
		},
	})
	if err != nil {
		t.Fatalf("connect c1: %v", err)
	}
	defer c1.Close(ctx)

	c2, _, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
		Config:      resolved,
		ClientLabel: "ui-2",
		AutoStart:   false,
		OnEvent: func(ev kongrpc.SequencedEvent) {
			switch ev.Type {
			case "agent_index_changed":
				c2Mu.Lock()
				c2Index++
				c2Mu.Unlock()
			case "agent_session_event":
				var sev agentproto.SessionEvent
				if json.Unmarshal(ev.Data, &sev) == nil {
					c2Mu.Lock()
					c2Events = append(c2Events, sev)
					c2Mu.Unlock()
				}
			}
		},
	})
	if err != nil {
		t.Fatalf("connect c2: %v", err)
	}
	defer c2.Close(ctx)

	if len(boot1.AgentIndex.Projects) != 0 {
		t.Fatalf("expected empty initial CodexIndex, got %+v", boot1.AgentIndex)
	}

	var projResp struct {
		Project agentproto.Project `json:"project"`
	}
	if _, err := c1.Call(ctx, "agent.project.add", map[string]any{"name": "Repo", "root_path": repoDir}, &projResp); err != nil {
		t.Fatalf("agent.project.add: %v", err)
	}
	var sessAResp, sessBResp struct {
		Session agentproto.Session `json:"session"`
	}
	if _, err := c1.Call(ctx, "agent.session.create", map[string]any{"project_id": projResp.Project.ID, "title": "Sess A"}, &sessAResp); err != nil {
		t.Fatalf("create sess A: %v", err)
	}
	if _, err := c2.Call(ctx, "agent.session.create", map[string]any{"project_id": projResp.Project.ID, "title": "Sess B"}, &sessBResp); err != nil {
		t.Fatalf("create sess B: %v", err)
	}
	sessA := sessAResp.Session.ID
	sessB := sessBResp.Session.ID

	// Attach c1 strictly to sessA, c2 strictly to sessB.
	if _, err := c1.Call(ctx, "agent.session.attach", map[string]any{"session_id": sessA, "hydrate": true}, nil); err != nil {
		t.Fatalf("attach c1: %v", err)
	}
	if _, err := c2.Call(ctx, "agent.session.attach", map[string]any{"session_id": sessB, "hydrate": true}, nil); err != nil {
		t.Fatalf("attach c2: %v", err)
	}

	// Trigger turns in both sessions.
	if _, err := c1.Call(ctx, "agent.turn.start", map[string]any{"session_id": sessA, "prompt": "run A"}, nil); err != nil {
		t.Fatalf("turn start A: %v", err)
	}
	if _, err := c2.Call(ctx, "agent.turn.start", map[string]any{"session_id": sessB, "prompt": "run B"}, nil); err != nil {
		t.Fatalf("turn start B: %v", err)
	}
	if _, err := c2.Call(ctx, "agent.turn.interrupt", map[string]any{"session_id": sessB}, nil); err != nil {
		t.Fatalf("turn interrupt B: %v", err)
	}

	// Wait until c1 sees turn_completed for sessA and c2 sees turn_completed for sessB.
	waitDeadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(waitDeadline) {
		c1Mu.Lock()
		c1Done := false
		for _, ev := range c1Events {
			if ev.SessionID == sessA && ev.Type == "turn_completed" {
				c1Done = true
			}
		}
		c1Mu.Unlock()

		c2Mu.Lock()
		c2Done := false
		for _, ev := range c2Events {
			if ev.SessionID == sessB && ev.Type == "turn_completed" {
				c2Done = true
			}
		}
		c2Mu.Unlock()
		if c1Done && c2Done {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	c1Mu.Lock()
	for _, ev := range c1Events {
		if ev.SessionID != sessA {
			t.Fatalf("c1 received event for unattached session %q: %+v", ev.SessionID, ev)
		}
	}
	if len(c1Events) == 0 || c1Index == 0 {
		t.Fatalf("c1 expected sessA events and index broadcasts, got events=%d idx=%d", len(c1Events), c1Index)
	}
	c1Mu.Unlock()

	c2Mu.Lock()
	for _, ev := range c2Events {
		if ev.SessionID != sessB {
			t.Fatalf("c2 received event for unattached session %q: %+v", ev.SessionID, ev)
		}
	}
	if len(c2Events) == 0 || c2Index == 0 {
		t.Fatalf("c2 expected sessB events and index broadcasts, got events=%d idx=%d", len(c2Events), c2Index)
	}
	c2Mu.Unlock()

	// Verify hydrate returns sessA's history.
	var hyd agentproto.HydrateResult
	if _, err := c1.Call(ctx, "agent.session.attach", map[string]any{"session_id": sessA, "hydrate": true}, &hyd); err != nil {
		t.Fatalf("re-attach hydrate A: %v", err)
	}
	if len(hyd.Turns) != 1 || len(hyd.Turns[0].Items) != 1 || hyd.Turns[0].Items[0].Text != "delta-thr-A" {
		t.Fatalf("unexpected hydrated result: %+v", hyd)
	}

	// Verify detach stops future events for sessA on c1.
	if _, err := c1.Call(ctx, "agent.session.detach", map[string]any{"session_id": sessA}, nil); err != nil {
		t.Fatalf("detach c1: %v", err)
	}
	c1Mu.Lock()
	beforeCount := len(c1Events)
	c1Mu.Unlock()

	if _, err := c1.Call(ctx, "agent.turn.start", map[string]any{"session_id": sessA, "prompt": "after detach"}, nil); err != nil {
		t.Fatalf("turn start A after detach: %v", err)
	}
	time.Sleep(80 * time.Millisecond)

	c1Mu.Lock()
	afterCount := len(c1Events)
	c1Mu.Unlock()
	if afterCount != beforeCount {
		t.Fatalf("expected 0 session events on c1 after detach, got %d -> %d", beforeCount, afterCount)
	}

	// Verify runtime_mode passes cleanly through agent.session.create and agent.turn.start.
	var sbSessResp struct {
		Session agentproto.Session `json:"session"`
	}
	if _, err := c1.Call(ctx, "agent.session.create", map[string]any{
		"project_id":   projResp.Project.ID,
		"title":        "Runtime Mode Sess",
		"runtime_mode": agentproto.RuntimeModeReadOnly,
	}, &sbSessResp); err != nil {
		t.Fatalf("agent.session.create with runtime_mode: %v", err)
	}
	if sbSessResp.Session.RuntimeMode != agentproto.RuntimeModeReadOnly {
		t.Fatalf("expected created runtime_mode=%q, got %q", agentproto.RuntimeModeReadOnly, sbSessResp.Session.RuntimeMode)
	}
	var sbTurnResp struct {
		Session agentproto.Session `json:"session"`
		TurnID  string             `json:"turn_id"`
	}
	if _, err := c1.Call(ctx, "agent.turn.start", map[string]any{
		"session_id":   sbSessResp.Session.ID,
		"prompt":       "switch runtime mode",
		"runtime_mode": agentproto.RuntimeModeFullAccess,
	}, &sbTurnResp); err != nil {
		t.Fatalf("agent.turn.start with runtime_mode: %v", err)
	}
	if sbTurnResp.Session.RuntimeMode != agentproto.RuntimeModeFullAccess || sbTurnResp.TurnID == "" {
		t.Fatalf("expected updated runtime_mode=%q and turn_id, got %+v", agentproto.RuntimeModeFullAccess, sbTurnResp)
	}

	// Verify codex.project.pin, codex.session.pin, and codex.session.pin_move RPCs.
	var pinProjResp struct {
		Project agentproto.Project       `json:"project"`
		Index   agentproto.IndexSnapshot `json:"index"`
	}
	if _, err := c1.Call(ctx, "agent.project.pin", map[string]any{"project_id": projResp.Project.ID, "pinned": true}, &pinProjResp); err != nil {
		t.Fatalf("agent.project.pin: %v", err)
	}
	if pinProjResp.Project.PinnedAt == nil {
		t.Fatalf("expected pinned project timestamp, got %+v", pinProjResp.Project)
	}
	if _, err := c1.Call(ctx, "agent.project.pin", map[string]any{"project_id": "", "pinned": true}, nil); err == nil {
		t.Fatal("expected error for empty project_id on agent.project.pin")
	}

	var pinSessA, pinSessB struct {
		Session agentproto.Session       `json:"session"`
		Index   agentproto.IndexSnapshot `json:"index"`
	}
	if _, err := c1.Call(ctx, "agent.session.pin", map[string]any{"session_id": sessA, "pinned": true}, &pinSessA); err != nil {
		t.Fatalf("agent.session.pin A: %v", err)
	}
	if _, err := c1.Call(ctx, "agent.session.pin", map[string]any{"session_id": sessB, "pinned": true}, &pinSessB); err != nil {
		t.Fatalf("agent.session.pin B: %v", err)
	}
	if pinSessA.Session.PinnedAt == nil || pinSessB.Session.PinOrderKey <= pinSessA.Session.PinOrderKey {
		t.Fatalf("unexpected pin order keys: A=%+v B=%+v", pinSessA.Session, pinSessB.Session)
	}
	var moveResp struct {
		Session agentproto.Session       `json:"session"`
		Index   agentproto.IndexSnapshot `json:"index"`
	}
	if _, err := c1.Call(ctx, "agent.session.pin_move", map[string]any{"session_id": sessB, "delta": -1}, &moveResp); err != nil {
		t.Fatalf("agent.session.pin_move: %v", err)
	}
	if moveResp.Session.PinOrderKey >= pinSessA.Session.PinOrderKey {
		t.Fatalf("expected moved sessB order key < sessA: moved=%q A=%q", moveResp.Session.PinOrderKey, pinSessA.Session.PinOrderKey)
	}

	var settleResp struct {
		Session agentproto.Session       `json:"session"`
		Index   agentproto.IndexSnapshot `json:"index"`
	}
	if _, err := c1.Call(ctx, "agent.session.settle", map[string]any{"session_id": sessB, "settled": true}, &settleResp); err != nil {
		t.Fatalf("agent.session.settle true: %v", err)
	}
	if settleResp.Session.SettledAt == nil || settleResp.Session.PinnedAt != nil || settleResp.Session.PinOrderKey != "" {
		t.Fatalf("expected settled sessB with cleared pin state, got %+v", settleResp.Session)
	}
	var unsettleResp struct {
		Session agentproto.Session       `json:"session"`
		Index   agentproto.IndexSnapshot `json:"index"`
	}
	if _, err := c1.Call(ctx, "agent.session.settle", map[string]any{"session_id": sessB, "settled": false}, &unsettleResp); err != nil {
		t.Fatalf("agent.session.settle false: %v", err)
	}
	if unsettleResp.Session.SettledAt != nil {
		t.Fatalf("expected unsettled sessB, got %+v", unsettleResp.Session)
	}

	// Verify agent.session.unread (including reopening a settled session) and clearing unread.
	if _, err := c1.Call(ctx, "agent.session.settle", map[string]any{"session_id": sessB, "settled": true}, &settleResp); err != nil {
		t.Fatalf("agent.session.settle true before unread: %v", err)
	}
	var unreadResp struct {
		Session agentproto.Session       `json:"session"`
		Index   agentproto.IndexSnapshot `json:"index"`
	}
	if _, err := c1.Call(ctx, "agent.session.unread", map[string]any{"session_id": sessB, "unread": true}, &unreadResp); err != nil {
		t.Fatalf("agent.session.unread true: %v", err)
	}
	if unreadResp.Session.SettledAt != nil || !unreadResp.Session.HasUnread {
		t.Fatalf("expected unread true to reopen sessB with HasUnread=true, got %+v", unreadResp.Session)
	}
	if !slices.ContainsFunc(unreadResp.Index.Sessions, func(s agentproto.Session) bool {
		return s.ID == sessB && s.HasUnread && s.SettledAt == nil
	}) {
		t.Fatalf("expected index snapshot to include unread reopened sessB")
	}
	if _, err := c1.Call(ctx, "agent.session.unread", map[string]any{"session_id": sessB, "unread": false}, &unreadResp); err != nil {
		t.Fatalf("agent.session.unread false: %v", err)
	}
	if unreadResp.Session.HasUnread {
		t.Fatalf("expected unread false to clear unread state, got %+v", unreadResp.Session)
	}
}

func TestAgentM2WebSocketRPCs(t *testing.T) {
	stateDir, err := os.MkdirTemp("", "kong-codex-m2-ws-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(stateDir) })
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(stateDir, "claude-config"))

	repoDir := filepath.Join(stateDir, "project")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("# Test"), 0o644)

	tr := &stubCodexTransport{}

	var (
		rpcMu        sync.Mutex
		startCalls   int
		steerCalls   int
		skillsCalls  int
		compactCalls int
	)

	mockThreadWire := func(id string, turns []any) map[string]any {
		return map[string]any{
			"id":            id,
			"projectId":     nil,
			"sessionId":     "m2-ws-sess",
			"cliVersion":    "1.0.0",
			"createdAt":     1700000000,
			"cwd":           repoDir,
			"modelProvider": "openai",
			"preview":       "",
			"source":        "exec",
			"status":        map[string]any{"type": "idle"},
			"turns":         turns,
			"updatedAt":     1700000000,
			"ephemeral":     false,
		}
	}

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
				"thread":            mockThreadWire("thr-m2-ws", []any{}),
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "turn/start":
			rpcMu.Lock()
			startCalls++
			rpcMu.Unlock()
			b, _ := json.Marshal(map[string]any{
				"turn": map[string]any{"id": "turn-ws-1", "status": "inProgress", "items": []any{}},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "turn/steer":
			var p struct {
				ExpectedTurnID string              `json:"expectedTurnId"`
				Input          []testWireUserInput `json:"input"`
			}
			_ = json.Unmarshal(req.Params, &p)
			rpcMu.Lock()
			steerCalls++
			rpcMu.Unlock()
			b, _ := json.Marshal(map[string]any{"turnId": p.ExpectedTurnID})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "fuzzyFileSearch":
			b, _ := json.Marshal(map[string]any{
				"files": []any{
					map[string]any{
						"root":       repoDir,
						"path":       "README.md",
						"file_name":  "README.md",
						"score":      88,
						"indices":    []uint32{0, 1},
						"match_type": "file",
					},
				},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "skills/list":
			rpcMu.Lock()
			skillsCalls++
			rpcMu.Unlock()
			b, _ := json.Marshal(map[string]any{
				"data": []any{
					map[string]any{
						"cwd":    repoDir,
						"errors": []any{},
						"skills": []any{
							map[string]any{
								"name":        "ws-skill",
								"description": "WS Skill",
								"path":        filepath.Join(repoDir, "SKILL.md"),
								"enabled":     true,
								"scope":       "repo",
							},
						},
					},
				},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "thread/compact/start":
			rpcMu.Lock()
			compactCalls++
			rpcMu.Unlock()
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
		case "thread/read":
			b, _ := json.Marshal(map[string]any{"thread": mockThreadWire("thr-m2-ws", []any{})})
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
	go func() {
		srvDone <- srv.Run(srvCtx)
	}()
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

	var (
		evMu   sync.Mutex
		events []agentproto.SessionEvent
	)
	cl, _, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
		Config:      resolved,
		ClientLabel: "m2-ws-ui",
		AutoStart:   false,
		OnEvent: func(ev kongrpc.SequencedEvent) {
			if ev.Type == "agent_session_event" {
				var sev agentproto.SessionEvent
				if json.Unmarshal(ev.Data, &sev) == nil {
					evMu.Lock()
					events = append(events, sev)
					evMu.Unlock()
				}
			}
		},
	})
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer cl.Close(ctx)

	var projResp struct {
		Project agentproto.Project `json:"project"`
	}
	if _, err := cl.Call(ctx, "agent.project.add", map[string]any{"name": "M2", "root_path": repoDir}, &projResp); err != nil {
		t.Fatal(err)
	}
	var sessResp struct {
		Session agentproto.Session `json:"session"`
	}
	if _, err := cl.Call(ctx, "agent.session.create", map[string]any{"project_id": projResp.Project.ID}, &sessResp); err != nil {
		t.Fatal(err)
	}
	if _, err := cl.Call(ctx, "agent.session.attach", map[string]any{"session_id": sessResp.Session.ID, "hydrate": false}, nil); err != nil {
		t.Fatal(err)
	}

	// 1. codex.turn.start with skills & mentions.
	var turnStartResp struct {
		TurnID string `json:"turn_id"`
	}
	if _, err := cl.Call(ctx, "agent.turn.start", map[string]any{
		"session_id": sessResp.Session.ID,
		"prompt":     "hello",
		"skills":     []map[string]string{{"name": "ws-skill", "path": filepath.Join(repoDir, "SKILL.md")}},
		"mentions":   []map[string]string{{"name": "README.md", "path": filepath.Join(repoDir, "README.md")}},
	}, &turnStartResp); err != nil {
		t.Fatalf("agent.turn.start: %v", err)
	}
	if turnStartResp.TurnID != "turn-ws-1" {
		t.Fatalf("unexpected turn_id %q", turnStartResp.TurnID)
	}

	// 2. codex.turn.steer while turn-ws-1 is active.
	var steerResp struct {
		TurnID string `json:"turn_id"`
	}
	if _, err := cl.Call(ctx, "agent.turn.steer", map[string]any{
		"session_id": sessResp.Session.ID,
		"prompt":     "steer msg",
	}, &steerResp); err != nil {
		t.Fatalf("agent.turn.steer: %v", err)
	}
	if steerResp.TurnID != "turn-ws-1" {
		t.Fatalf("expected steered turn_id turn-ws-1, got %q", steerResp.TurnID)
	}

	// 3. Server approval request -> request_opened -> codex.request.respond -> request_resolved.
	appCh := make(chan agentsvc.MockJSONRPCResponse, 1)
	appErrCh := make(chan error, 1)
	go func() {
		r, rErr := tr.sendServerRequest(ctx, 501, "item/commandExecution/requestApproval", map[string]any{
			"kind":        "command",
			"itemId":      "cmd-ws-1",
			"startedAtMs": 100,
			"threadId":    "thr-m2-ws",
			"turnId":      "turn-ws-1",
			"command":     "go test ./...",
		})
		if rErr != nil {
			appErrCh <- rErr
			return
		}
		appCh <- r
	}()

	var reqID string
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && reqID == "" {
		evMu.Lock()
		for _, ev := range events {
			if ev.Type == "request_opened" && ev.Request != nil {
				reqID = ev.Request.ID
				break
			}
		}
		evMu.Unlock()
		if reqID == "" {
			time.Sleep(5 * time.Millisecond)
		}
	}
	if reqID == "" {
		t.Fatal("timed out waiting for request_opened over WebSocket")
	}

	var idxSnap agentproto.IndexSnapshot
	if _, err := cl.Call(ctx, "agent.index.list", nil, &idxSnap); err != nil {
		t.Fatal(err)
	}
	if len(idxSnap.Sessions) == 0 || idxSnap.Sessions[0].PendingCount != 1 {
		t.Fatalf("expected PendingCount=1 in agent.index.list, got %+v", idxSnap.Sessions)
	}

	// Missing request_id -> 400; unknown request_id -> 404.
	if _, err := cl.Call(ctx, "agent.request.respond", map[string]any{"session_id": sessResp.Session.ID, "request_id": ""}, nil); err == nil {
		t.Fatal("expected error for empty request_id")
	}
	if _, err := cl.Call(ctx, "agent.request.respond", map[string]any{"session_id": sessResp.Session.ID, "request_id": "req-missing", "action": "accept"}, nil); err == nil {
		t.Fatal("expected error for missing request_id")
	}

	if _, err := cl.Call(ctx, "agent.request.respond", map[string]any{
		"session_id": sessResp.Session.ID,
		"request_id": reqID,
		"decision": map[string]any{
			"action":             "accept",
			"handlerAttribution": "user",
		},
	}, nil); err != nil {
		t.Fatalf("agent.request.respond: %v", err)
	}
	select {
	case rErr := <-appErrCh:
		t.Fatalf("server request failed: %v", rErr)
	case r := <-appCh:
		var dec struct {
			Decision string `json:"decision"`
		}
		if err := json.Unmarshal(r.Result, &dec); err != nil || dec.Decision != "accept" {
			t.Fatalf("unexpected approval wire result %s err=%v", r.Result, err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for server approval response")
	}

	// 4. codex.files.search
	var filesResp struct {
		Hits []agentproto.FuzzyFileHit `json:"hits"`
	}
	if _, err := cl.Call(ctx, "agent.files.search", map[string]any{"project_id": projResp.Project.ID, "query": "READ", "limit": 5}, &filesResp); err != nil {
		t.Fatalf("agent.files.search: %v", err)
	}
	if len(filesResp.Hits) != 1 || filesResp.Hits[0].FileName != "README.md" {
		t.Fatalf("unexpected files search response: %+v", filesResp.Hits)
	}

	// 5. codex.skills.list (cached & force_reload)
	var skillsResp struct {
		Skills []agentproto.SkillMeta `json:"skills"`
	}
	if _, err := cl.Call(ctx, "agent.skills.list", map[string]any{"project_id": projResp.Project.ID}, &skillsResp); err != nil {
		t.Fatalf("agent.skills.list: %v", err)
	}
	if len(skillsResp.Skills) != 1 || skillsResp.Skills[0].Name != "ws-skill" {
		t.Fatalf("unexpected skills list: %+v", skillsResp.Skills)
	}
	if _, err := cl.Call(ctx, "agent.skills.list", map[string]any{"project_id": projResp.Project.ID, "force_reload": true}, &skillsResp); err != nil {
		t.Fatalf("agent.skills.list force_reload: %v", err)
	}

	// 6. Token usage update + codex.session.compact + hydrate.
	tr.emitNotify(ctx, "thread/tokenUsage/updated", map[string]any{
		"threadId": "thr-m2-ws",
		"turnId":   "turn-ws-1",
		"tokenUsage": map[string]any{
			"total": map[string]any{"totalTokens": 777, "inputTokens": 500, "cachedInputTokens": 0, "outputTokens": 277, "reasoningOutputTokens": 0},
			"last":  map[string]any{"totalTokens": 777, "inputTokens": 500, "cachedInputTokens": 0, "outputTokens": 277, "reasoningOutputTokens": 0},
		},
	})
	if _, err := cl.Call(ctx, "agent.session.compact", map[string]any{"session_id": sessResp.Session.ID}, nil); err != nil {
		t.Fatalf("agent.session.compact: %v", err)
	}

	var hydResp agentproto.HydrateResult
	if _, err := cl.Call(ctx, "agent.session.attach", map[string]any{"session_id": sessResp.Session.ID, "hydrate": true}, &hydResp); err != nil {
		t.Fatalf("agent.session.attach hydrate: %v", err)
	}
	if hydResp.TokenUsage == nil || hydResp.TokenUsage.TotalTokens != 777 || hydResp.Session.PendingCount != 0 {
		t.Fatalf("unexpected hydrate response: %+v", hydResp)
	}

	rpcMu.Lock()
	if startCalls != 1 || steerCalls != 1 || skillsCalls != 2 || compactCalls != 1 {
		t.Fatalf("unexpected RPC counts start=%d steer=%d skills=%d compact=%d", startCalls, steerCalls, skillsCalls, compactCalls)
	}
	rpcMu.Unlock()

	var sawSteer, sawResolved, sawToken, sawCompact bool
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		evMu.Lock()
		for _, ev := range events {
			if ev.Type == "item_completed" && ev.Phase == "steer" {
				sawSteer = true
			}
			if ev.Type == "request_resolved" && ev.RequestID == reqID && ev.Outcome == "accepted" && ev.HandlerAttribution == "user" {
				sawResolved = true
			}
			if ev.Type == "token_usage_updated" && ev.TokenUsage != nil && ev.TokenUsage.TotalTokens == 777 {
				sawToken = true
			}
			if ev.Type == "compacted" {
				sawCompact = true
			}
		}
		evMu.Unlock()
		if sawSteer && sawResolved && sawToken && sawCompact {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !sawSteer || !sawResolved || !sawToken || !sawCompact {
		t.Fatalf("missing expected WS events: steer=%v resolved=%v token=%v compact=%v", sawSteer, sawResolved, sawToken, sawCompact)
	}
}

func TestAgentM2MultimodalWebSocketRPCs(t *testing.T) {
	stateDir, err := os.MkdirTemp("", "kong-codex-mm-ws-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(stateDir) })

	repoDir := filepath.Join(stateDir, "project")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	imgPath := filepath.Join(repoDir, "ui.png")
	audPath := filepath.Join(repoDir, "note.wav")
	svgPath := filepath.Join(repoDir, "icon.svg")
	_ = os.WriteFile(imgPath, []byte("png"), 0o644)
	_ = os.WriteFile(audPath, []byte("wav"), 0o644)
	_ = os.WriteFile(svgPath, []byte("<svg/>"), 0o644)

	tr := &stubCodexTransport{}

	var (
		rpcMu      sync.Mutex
		turnStarts []struct {
			Input []testWireUserInput `json:"input"`
		}
		turnSteers []struct {
			ExpectedTurnID string              `json:"expectedTurnId"`
			Input          []testWireUserInput `json:"input"`
		}
	)
	mockThreadWire := func(id string) map[string]any {
		return map[string]any{
			"id":            id,
			"projectId":     nil,
			"sessionId":     "mm-ws-sess",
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

	tr.onSend = func(ctx context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		switch req.Method {
		case "account/read":
			b, _ := json.Marshal(map[string]any{"requiresOpenaiAuth": false})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "model/list":
			b, _ := json.Marshal(map[string]any{
				"data": []any{
					map[string]any{
						"id":                        "m-def",
						"model":                     "gpt-def",
						"displayName":               "GPT Default",
						"description":               "Default",
						"hidden":                    false,
						"isDefault":                 true,
						"defaultReasoningEffort":    "medium",
						"supportedReasoningEfforts": []any{map[string]any{"reasoningEffort": "medium", "description": "Medium"}},
					},
					map[string]any{
						"id":                        "m-mm",
						"model":                     "gpt-mm",
						"displayName":               "GPT MM",
						"description":               "Audio+Text",
						"hidden":                    false,
						"isDefault":                 false,
						"defaultReasoningEffort":    "medium",
						"inputModalities":           []string{"text", "audio"},
						"supportedReasoningEfforts": []any{map[string]any{"reasoningEffort": "medium", "description": "Medium"}},
					},
				},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "thread/start":
			b, _ := json.Marshal(map[string]any{
				"approvalPolicy":    "on-request",
				"approvalsReviewer": "user",
				"cwd":               repoDir,
				"model":             "gpt-def",
				"modelProvider":     "openai",
				"sandbox":           map[string]any{"type": "workspaceWrite"},
				"thread":            mockThreadWire("thr-mm-ws"),
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "turn/start":
			var p struct {
				Input []testWireUserInput `json:"input"`
			}
			_ = json.Unmarshal(req.Params, &p)
			rpcMu.Lock()
			turnStarts = append(turnStarts, p)
			rpcMu.Unlock()
			b, _ := json.Marshal(map[string]any{
				"turn": map[string]any{"id": "turn-mm-ws-1", "status": "inProgress", "items": []any{}},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "turn/steer":
			var p struct {
				ExpectedTurnID string              `json:"expectedTurnId"`
				Input          []testWireUserInput `json:"input"`
			}
			_ = json.Unmarshal(req.Params, &p)
			rpcMu.Lock()
			turnSteers = append(turnSteers, p)
			rpcMu.Unlock()
			b, _ := json.Marshal(map[string]any{"turnId": p.ExpectedTurnID})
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
	go func() {
		srvDone <- srv.Run(srvCtx)
	}()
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

	var (
		evMu   sync.Mutex
		events []agentproto.SessionEvent
	)
	cl, _, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
		Config:      resolved,
		ClientLabel: "mm-ws-ui",
		AutoStart:   false,
		OnEvent: func(ev kongrpc.SequencedEvent) {
			if ev.Type == "agent_session_event" {
				var sev agentproto.SessionEvent
				if json.Unmarshal(ev.Data, &sev) == nil {
					evMu.Lock()
					events = append(events, sev)
					evMu.Unlock()
				}
			}
		},
	})
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer cl.Close(ctx)

	// 1. provider.status(codex) exposes input_modalities over WebSocket.
	var statusResp agentproto.ProviderStatusSnapshot
	if _, err := cl.Call(ctx, "provider.status", map[string]any{"driver": agentproto.EngineCodex}, &statusResp); err != nil {
		t.Fatalf("provider.status(codex): %v", err)
	}
	if len(statusResp.Models) != 2 ||
		!slices.Equal(statusResp.Models[0].InputModalities, []string{"text", "image"}) ||
		!slices.Equal(statusResp.Models[1].InputModalities, []string{"text", "audio"}) {
		t.Fatalf("unexpected provider.status(codex) model modalities: %+v", statusResp.Models)
	}

	var projResp struct {
		Project agentproto.Project `json:"project"`
	}
	if _, err := cl.Call(ctx, "agent.project.add", map[string]any{"name": "MM", "root_path": repoDir}, &projResp); err != nil {
		t.Fatal(err)
	}
	var sessResp struct {
		Session agentproto.Session `json:"session"`
	}
	if _, err := cl.Call(ctx, "agent.session.create", map[string]any{"project_id": projResp.Project.ID}, &sessResp); err != nil {
		t.Fatal(err)
	}
	if _, err := cl.Call(ctx, "agent.session.attach", map[string]any{"session_id": sessResp.Session.ID, "hydrate": false}, nil); err != nil {
		t.Fatal(err)
	}

	// 2. codex.turn.start with media-only payload across all multimodal kinds.
	var startResp struct {
		TurnID string `json:"turn_id"`
	}
	if _, err := cl.Call(ctx, "agent.turn.start", map[string]any{
		"session_id": sessResp.Session.ID,
		"prompt":     "",
		"media": []agentproto.MediaInput{
			{Kind: agentproto.MediaKindLocalImage, Path: imgPath, Detail: agentproto.ImageDetailHigh},
			{Kind: agentproto.MediaKindImage, URL: "https://example.com/pic.png", Detail: agentproto.ImageDetailLow},
			{Kind: agentproto.MediaKindLocalAudio, Path: audPath, Name: "Note", DurationMs: 2500, MimeType: "audio/wav"},
			{Kind: agentproto.MediaKindAudio, FileID: "file-aud-ws"},
			{Kind: agentproto.MediaKindFile, Path: svgPath},
		},
	}, &startResp); err != nil {
		t.Fatalf("agent.turn.start with media: %v", err)
	}
	if startResp.TurnID != "turn-mm-ws-1" {
		t.Fatalf("unexpected turn_id %q", startResp.TurnID)
	}
	rpcMu.Lock()
	if len(turnStarts) != 1 || len(turnStarts[0].Input) != 5 {
		rpcMu.Unlock()
		t.Fatalf("expected 5 wire UserInputs on agent.turn.start, got %+v", turnStarts)
	}
	if li := turnStarts[0].Input[0]; li.Type != "localImage" || li.Detail != "high" {
		rpcMu.Unlock()
		t.Fatalf("unexpected turnStarts[0].Input[0]: %+v", turnStarts[0].Input[0])
	}
	if mn := turnStarts[0].Input[4]; mn.Type != "mention" || mn.Path != svgPath {
		rpcMu.Unlock()
		t.Fatalf("expected MentionUserInput for .svg, got %+v", turnStarts[0].Input[4])
	}
	rpcMu.Unlock()

	// 3. codex.turn.steer with media-only payload and live SessionEvent propagation.
	var steerResp struct {
		TurnID string `json:"turn_id"`
	}
	if _, err := cl.Call(ctx, "agent.turn.steer", map[string]any{
		"session_id": sessResp.Session.ID,
		"prompt":     "",
		"media": []agentproto.MediaInput{
			{Kind: agentproto.MediaKindLocalAudio, Path: audPath, Name: "Voice steer", DurationMs: 900, MimeType: "audio/wav"},
		},
	}, &steerResp); err != nil {
		t.Fatalf("agent.turn.steer with media: %v", err)
	}
	rpcMu.Lock()
	if len(turnSteers) != 1 || len(turnSteers[0].Input) != 1 {
		rpcMu.Unlock()
		t.Fatalf("expected 1 wire UserInput on agent.turn.steer, got %+v", turnSteers)
	}
	if la := turnSteers[0].Input[0]; la.Type != "localAudio" || la.Path != audPath {
		rpcMu.Unlock()
		t.Fatalf("unexpected turnSteers[0].Input[0]: %+v", turnSteers[0].Input[0])
	}
	rpcMu.Unlock()

	var sawSteerMedia bool
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && !sawSteerMedia {
		evMu.Lock()
		for _, ev := range events {
			if ev.Type == "item_completed" && ev.Phase == "steer" && ev.Item != nil && len(ev.Item.Media) == 1 && ev.Item.Media[0].Name == "Voice steer" && ev.Item.Media[0].DurationMs == 900 {
				sawSteerMedia = true
				break
			}
		}
		evMu.Unlock()
		if !sawSteerMedia {
			time.Sleep(10 * time.Millisecond)
		}
	}
	if !sawSteerMedia {
		t.Fatalf("expected steered item_completed WS event with Media metadata")
	}
}

func buildRPCMockCodexArchive(t *testing.T, version, target string) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	writeFile := func(name string, mode int64, body []byte) {
		hdr := &tar.Header{Name: name, Mode: mode, Size: int64(len(body)), Typeflag: tar.TypeReg}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	manifest, _ := json.Marshal(map[string]any{
		"layoutVersion": 1,
		"version":       version,
		"target":        target,
		"entrypoint":    "bin/codex",
	})
	writeFile("codex-package.json", 0644, manifest)
	writeFile("bin/codex", 0755, []byte(fmt.Sprintf("#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo \"codex-cli %s\"; exit 0; fi\nexit 0\n", version)))
	writeFile("bin/codex-code-mode-host", 0755, []byte("#!/bin/sh\nexit 0\n"))
	writeFile("codex-path/rg", 0755, []byte("#!/bin/sh\nexit 0\n"))
	_ = tw.Close()
	_ = gz.Close()
	data := buf.Bytes()
	sum := sha256.Sum256(data)
	return data, hex.EncodeToString(sum[:])
}

func TestCodexBinaryRPCsAndEvents(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell mock")
	}
	target := "aarch64-apple-darwin"
	if runtime.GOOS == "darwin" && runtime.GOARCH == "amd64" {
		target = "x86_64-apple-darwin"
	} else if runtime.GOOS == "linux" && runtime.GOARCH == "arm64" {
		target = "aarch64-unknown-linux-musl"
	} else if runtime.GOOS == "linux" && runtime.GOARCH == "amd64" {
		target = "x86_64-unknown-linux-musl"
	}

	arc1, sha1 := buildRPCMockCodexArchive(t, "0.169.0", target)
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/feed":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"version": "0.169.0",
				"assets": map[string]any{
					target: map[string]any{
						"version":       "0.169.0",
						"target":        target,
						"url":           srv.URL + "/pkg.tar.gz",
						"sha256":        sha1,
						"archive_bytes": len(arc1),
					},
				},
			})
		case "/pkg.tar.gz":
			_, _ = w.Write(arc1)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	t.Setenv("KONG_CODEX_RELEASE_FEED_URL", srv.URL+"/feed")
	t.Setenv("KONG_CODEX_PURE_PATH", "1")
	t.Setenv("PATH", t.TempDir())

	stateDir := t.TempDir()
	sockPath := filepath.Join(stateDir, "srv.sock")
	cfg := daemonctl.Config{StateDir: stateDir, SocketPath: sockPath}
	resolved, err := daemonctl.ResolveConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	server, err := NewServer(resolved, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errCh := make(chan error, 1)
	go func() { errCh <- server.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		<-errCh
	})

	sockDeadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(sockDeadline) {
		if _, statErr := os.Stat(resolved.SocketPath); statErr == nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	var (
		evMu   sync.Mutex
		events []agentproto.ProviderBinaryState
	)
	cl, _, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
		Config:      resolved,
		ClientLabel: "bin-rpc-test",
		AutoStart:   false,
		OnEvent: func(ev kongrpc.SequencedEvent) {
			if ev.Type == "provider_binary_changed" {
				var st agentproto.ProviderBinaryState
				if json.Unmarshal(ev.Data, &st) == nil && st.Driver == agentproto.EngineCodex {
					evMu.Lock()
					events = append(events, st)
					evMu.Unlock()
				}
			}
		},
	})
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer cl.Close(ctx)

	var st agentproto.ProviderBinaryState
	if _, err := cl.Call(ctx, "provider.binary.status", map[string]any{"driver": agentproto.EngineCodex}, &st); err != nil {
		t.Fatalf("provider.binary.status: %v", err)
	}
	if st.Installed || !st.CanInstallManaged {
		t.Fatalf("unexpected initial RPC binary status: %+v", st)
	}

	if _, err := cl.Call(ctx, "provider.binary.check_updates", map[string]any{"driver": agentproto.EngineCodex}, &st); err != nil {
		t.Fatalf("provider.binary.check_updates: %v", err)
	}
	if st.LatestVersion != "0.169.0" {
		t.Fatalf("expected LatestVersion 0.169.0, got %+v", st)
	}

	if _, err := cl.Call(ctx, "provider.binary.install", map[string]any{"driver": agentproto.EngineCodex}, &st); err != nil {
		t.Fatalf("provider.binary.install: %v", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := cl.Call(ctx, "provider.binary.status", map[string]any{"driver": agentproto.EngineCodex}, &st); err != nil {
			t.Fatal(err)
		}
		if st.Phase == agentproto.BinaryPhaseSucceeded && st.InstalledVersion == "0.169.0" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if st.Phase != agentproto.BinaryPhaseSucceeded || !st.ManagedInstalled || st.InstalledVersion != "0.169.0" {
		t.Fatalf("expected installed 0.169.0 over RPC, got %+v", st)
	}

	if _, err := cl.Call(ctx, "provider.binary.configure", map[string]any{
		"driver": agentproto.EngineCodex,
		"config": agentproto.ProviderBinaryConfig{
			Mode:              agentproto.BinaryModeManaged,
			Channel:           agentproto.BinaryChannelStable,
			AutoUpdateEngines: true,
		},
	}, &st); err != nil {
		t.Fatalf("provider.binary.configure: %v", err)
	}
	if !st.Config.AutoUpdateEngines || st.Config.Mode != agentproto.BinaryModeManaged {
		t.Fatalf("expected configured binary state, got %+v", st)
	}

	if _, err := cl.Call(ctx, "provider.binary.uninstall", map[string]any{"driver": agentproto.EngineCodex}, &st); err != nil {
		t.Fatalf("provider.binary.uninstall: %v", err)
	}
	if st.Installed || st.ManagedInstalled || st.CanRemoveManaged {
		t.Fatalf("expected uninstalled state over RPC, got %+v", st)
	}

	evMu.Lock()
	gotEvents := len(events)
	evMu.Unlock()
	if gotEvents == 0 {
		t.Fatalf("expected provider_binary_changed WebSocket events")
	}
}

func TestAgentExperimentalPromptSuggestionsRPC(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	repoDir := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	mockThreadWire := func(id string) map[string]any {
		return map[string]any{
			"id":            id,
			"projectId":     nil,
			"sessionId":     "ws-exp",
			"cliVersion":    "0.169.0",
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

	mockFactory := func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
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
					"thread":            mockThreadWire("thr-exp-1"),
				})
				return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
			case "turn/start":
				b, _ := json.Marshal(map[string]any{
					"turn": map[string]any{"id": "turn-exp-1", "status": "inProgress", "items": []any{}},
				})
				go func() {
					time.Sleep(15 * time.Millisecond)
					tr.emitNotify(context.Background(), "turn/completed", map[string]any{
						"threadId": "thr-exp-1",
						"turn":     map[string]any{"id": "turn-exp-1", "status": "completed", "items": []any{}},
					})
				}()
				return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
			case "thread/sample":
				b, _ := json.Marshal(map[string]any{
					"responseId":   "resp-exp-1",
					"sourceTurnId": "turn-exp-1",
					"text":         "Check the build output next",
				})
				return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
			default:
				return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
			}
		}
		return tr, "mock-codex", nil
	}

	stateDir := t.TempDir()
	resolved, err := daemonctl.ResolveConfig(daemonctl.Config{
		StateDir:   stateDir,
		SocketPath: filepath.Join(stateDir, "exp.sock"),
	})
	if err != nil {
		t.Fatal(err)
	}
	server, err := NewServer(resolved, log.New(io.Discard, "", 0), WithServerDeps(ServerDeps{
		CodexTransportFactory: mockFactory,
	}))
	if err != nil {
		t.Fatal(err)
	}
	runCtx, stopRun := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() { errCh <- server.Run(runCtx) }()
	t.Cleanup(func() {
		stopRun()
		<-errCh
	})

	sockDeadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(sockDeadline) {
		if _, statErr := os.Stat(resolved.SocketPath); statErr == nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	var (
		mu          sync.Mutex
		expEvents   []agentproto.ExperimentalState
		sessEvents  []agentproto.SessionEvent
		suggestionC = make(chan agentproto.SessionEvent, 4)
	)
	cl, _, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
		Config:      resolved,
		ClientLabel: "exp-rpc-test",
		AutoStart:   false,
		OnEvent: func(ev kongrpc.SequencedEvent) {
			switch ev.Type {
			case "agent_experimental_changed":
				var st agentproto.ExperimentalState
				if json.Unmarshal(ev.Data, &st) == nil {
					mu.Lock()
					expEvents = append(expEvents, st)
					mu.Unlock()
				}
			case "agent_session_event":
				var sev agentproto.SessionEvent
				if json.Unmarshal(ev.Data, &sev) == nil {
					mu.Lock()
					sessEvents = append(sessEvents, sev)
					mu.Unlock()
					if sev.Type == "prompt_suggestion" {
						select {
						case suggestionC <- sev:
						default:
						}
					}
				}
			}
		},
	})
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer cl.Close(ctx)

	var initSt agentproto.ExperimentalState
	if _, err := cl.Call(ctx, "agent.experimental.status", nil, &initSt); err != nil {
		t.Fatalf("agent.experimental.status: %v", err)
	}
	if initSt.Config.PromptSuggestions || !initSt.SupportsPromptSuggestion {
		t.Fatalf("unexpected initial experimental state: %+v", initSt)
	}

	var nextSt agentproto.ExperimentalState
	if _, err := cl.Call(ctx, "agent.experimental.configure", agentproto.ExperimentalConfig{PromptSuggestions: true}, &nextSt); err != nil {
		t.Fatalf("agent.experimental.configure: %v", err)
	}
	if !nextSt.Config.PromptSuggestions {
		t.Fatalf("expected PromptSuggestions=true after configure")
	}

	var projResp struct {
		Project agentproto.Project `json:"project"`
	}
	if _, err := cl.Call(ctx, "agent.project.add", map[string]any{"name": "Repo", "root_path": repoDir}, &projResp); err != nil {
		t.Fatalf("agent.project.add: %v", err)
	}
	var sessResp struct {
		Session agentproto.Session `json:"session"`
	}
	if _, err := cl.Call(ctx, "agent.session.create", map[string]any{"project_id": projResp.Project.ID, "title": "Existing Session"}, &sessResp); err != nil {
		t.Fatalf("agent.session.create: %v", err)
	}
	if _, err := cl.Call(ctx, "agent.session.attach", map[string]any{"session_id": sessResp.Session.ID}, nil); err != nil {
		t.Fatalf("agent.session.attach: %v", err)
	}
	if _, err := cl.Call(ctx, "agent.turn.start", map[string]any{"session_id": sessResp.Session.ID, "prompt": "hi"}, nil); err != nil {
		t.Fatalf("agent.turn.start: %v", err)
	}

	select {
	case sev := <-suggestionC:
		if sev.SessionID != sessResp.Session.ID || sev.TurnID != "turn-exp-1" || sev.Text != "Check the build output next" {
			t.Fatalf("unexpected prompt_suggestion RPC event: %+v", sev)
		}
	case <-time.After(4 * time.Second):
		mu.Lock()
		got := append([]agentproto.SessionEvent(nil), sessEvents...)
		mu.Unlock()
		t.Fatalf("timed out waiting for prompt_suggestion session event; saw %+v", got)
	}

	mu.Lock()
	gotExp := len(expEvents)
	mu.Unlock()
	if gotExp == 0 {
		t.Fatal("expected codex_experimental_changed broadcast")
	}

	// Detach and re-attach with hydrate: false (both after_seq and without after_seq)
	// to verify PromptSuggestion survives leaving and returning to the session.
	if _, err := cl.Call(ctx, "agent.session.detach", map[string]any{"session_id": sessResp.Session.ID}, nil); err != nil {
		t.Fatalf("agent.session.detach: %v", err)
	}
	var attachNoSeq agentproto.HydrateResult
	if _, err := cl.Call(ctx, "agent.session.attach", map[string]any{
		"session_id": sessResp.Session.ID,
		"hydrate":    false,
	}, &attachNoSeq); err != nil {
		t.Fatalf("agent.session.attach (no after_seq): %v", err)
	}
	if attachNoSeq.PromptSuggestion == nil || attachNoSeq.PromptSuggestion.TurnID != "turn-exp-1" || attachNoSeq.PromptSuggestion.Text != "Check the build output next" {
		t.Fatalf("expected PromptSuggestion on hydrate=false attach, got %+v", attachNoSeq.PromptSuggestion)
	}
	if _, err := cl.Call(ctx, "agent.session.detach", map[string]any{"session_id": sessResp.Session.ID}, nil); err != nil {
		t.Fatalf("agent.session.detach 2: %v", err)
	}
	var attachReplay agentproto.HydrateResult
	if _, err := cl.Call(ctx, "agent.session.attach", map[string]any{
		"session_id":   sessResp.Session.ID,
		"hydrate":      false,
		"after_seq":    attachNoSeq.LastSeq,
		"batch_replay": true,
	}, &attachReplay); err != nil {
		t.Fatalf("agent.session.attach (after_seq replay): %v", err)
	}
	if !attachReplay.Replayed || attachReplay.PromptSuggestion == nil || attachReplay.PromptSuggestion.TurnID != "turn-exp-1" || attachReplay.PromptSuggestion.Text != "Check the build output next" {
		t.Fatalf("expected PromptSuggestion on replay attach even with 0 new events, got %+v", attachReplay)
	}
}

func TestAgentExperimentalConfigureRequiresLocalPeer(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	stateDir := t.TempDir()
	resolved, err := daemonctl.ResolveConfig(daemonctl.Config{StateDir: stateDir, SocketPath: filepath.Join(stateDir, "exp-guard.sock")})
	if err != nil {
		t.Fatal(err)
	}
	server, err := NewServer(resolved, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.agent.Close() })
	t.Cleanup(func() { _ = server.terms.Close() })
	runCtx, stopRun := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() { errCh <- server.Run(runCtx) }()
	t.Cleanup(func() {
		stopRun()
		<-errCh
	})
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, statErr := os.Stat(resolved.SocketPath); statErr == nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	var (
		mu     sync.Mutex
		events int
	)
	cl, _, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
		Config:      resolved,
		ClientLabel: "exp-guard-test",
		AutoStart:   false,
		OnEvent: func(ev kongrpc.SequencedEvent) {
			if ev.Type == "agent_experimental_changed" {
				mu.Lock()
				events++
				mu.Unlock()
			}
		},
	})
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer cl.Close(ctx)

	uid := os.Getuid()
	local := &controlConn{principal: kongproto.Principal{Kind: "peer", Transport: "unix", UID: &uid}}
	untrusted := &controlConn{principal: kongproto.Principal{Kind: "anonymous", Transport: "tcp"}}
	paired := &controlConn{principal: kongproto.Principal{Kind: kongproto.PrincipalKindExternal, Admission: kongproto.AdmissionPairedBearer, PairedClientID: "paired-test-client", Transport: "tsnet"}}
	configure := func(cc *controlConn, enabled bool) (agentproto.ExperimentalState, *kongproto.APIError) {
		t.Helper()
		payload, err := json.Marshal(agentproto.ExperimentalConfig{PromptSuggestions: enabled})
		if err != nil {
			t.Fatal(err)
		}
		raw, apiErr := server.dispatchAgentMethod(ctx, cc, "agent.experimental.configure", payload)
		if apiErr != nil {
			return agentproto.ExperimentalState{}, apiErr
		}
		var st agentproto.ExperimentalState
		if err := json.Unmarshal(raw, &st); err != nil {
			t.Fatalf("decode configure response: %v", err)
		}
		return st, nil
	}
	eventCount := func() int {
		mu.Lock()
		defer mu.Unlock()
		return events
	}

	if _, apiErr := configure(untrusted, true); apiErr == nil || apiErr.Code != kongproto.ErrCodeRefused || apiErr.Status != 403 {
		t.Fatalf("expected untrusted configure to be refused with 403, got %+v", apiErr)
	}
	if server.agent.ExperimentalStatus().Config.PromptSuggestions {
		t.Fatal("untrusted configure must not mutate local experimental config")
	}
	time.Sleep(150 * time.Millisecond)
	if got := eventCount(); got != 0 {
		t.Fatalf("untrusted configure must not broadcast, saw %d events", got)
	}

	// Paired interconnected devices are permitted to configure experimental flags remotely.
	if st, apiErr := configure(paired, true); apiErr != nil || !st.Config.PromptSuggestions {
		t.Fatalf("paired configure: st=%+v err=%+v", st, apiErr)
	}
	if st, apiErr := configure(paired, false); apiErr != nil || st.Config.PromptSuggestions {
		t.Fatalf("paired reset configure: st=%+v err=%+v", st, apiErr)
	}
	time.Sleep(100 * time.Millisecond)
	baseEvents := eventCount()

	st, apiErr := configure(local, true)
	if apiErr != nil {
		t.Fatalf("local configure: %v", apiErr)
	}
	if !st.Config.PromptSuggestions {
		t.Fatal("expected local configure to enable prompt suggestions")
	}
	waitFor := func(want int) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if eventCount() >= want {
				return
			}
			time.Sleep(15 * time.Millisecond)
		}
		t.Fatalf("expected at least %d agent_experimental_changed events, saw %d", want, eventCount())
	}
	waitFor(baseEvents + 1)

	if _, apiErr := configure(local, true); apiErr != nil {
		t.Fatalf("repeat local configure: %v", apiErr)
	}
	time.Sleep(200 * time.Millisecond)
	if got := eventCount(); got != baseEvents+1 {
		t.Fatalf("unchanged config must not re-broadcast, saw %d events (want %d)", got, baseEvents+1)
	}

	if st, apiErr := configure(local, false); apiErr != nil || st.Config.PromptSuggestions {
		t.Fatalf("expected local disable to succeed, st=%+v err=%+v", st, apiErr)
	}
	waitFor(2)
}

func TestAgentArchivePolicyRPCBroadcastAndImmediateSweep(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	stateDir := t.TempDir()
	repoDir := t.TempDir()
	resolved, err := daemonctl.ResolveConfig(daemonctl.Config{
		StateDir:   stateDir,
		SocketPath: filepath.Join(stateDir, "archive-policy.sock"),
	})
	if err != nil {
		t.Fatalf("ResolveConfig: %v", err)
	}
	server, err := NewServer(resolved, log.New(io.Discard, "", 0), WithServerDeps(ServerDeps{
		CodexTransportFactory: func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
			return nil, "", fmt.Errorf("unused")
		},
	}))
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	runCtx, stopRun := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() { errCh <- server.Run(runCtx) }()
	t.Cleanup(func() {
		stopRun()
		<-errCh
	})

	sockDeadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(sockDeadline) {
		if _, statErr := os.Stat(resolved.SocketPath); statErr == nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	var (
		evMu   sync.Mutex
		events []agentproto.ArchivePolicyConfig
	)
	cl, _, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
		Config:      resolved,
		ClientLabel: "archive-policy-client",
		AutoStart:   false,
		OnEvent: func(ev kongrpc.SequencedEvent) {
			if ev.Type == "agent_archive_policy_changed" {
				var cfg agentproto.ArchivePolicyConfig
				if json.Unmarshal(ev.Data, &cfg) == nil {
					evMu.Lock()
					events = append(events, cfg)
					evMu.Unlock()
				}
			}
		},
	})
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer cl.Close(ctx)

	var initial agentproto.ArchivePolicyConfig
	if _, err := cl.Call(ctx, "agent.archive_policy.status", nil, &initial); err != nil {
		t.Fatalf("agent.archive_policy.status: %v", err)
	}
	if initial.SettledAfter != agentproto.AutoArchiveSettled3d {
		t.Fatalf("initial policy = %+v, want 3d", initial)
	}

	var projOut struct {
		Project agentproto.Project `json:"project"`
	}
	if _, err := cl.Call(ctx, "agent.project.add", map[string]any{"name": "P", "root_path": repoDir}, &projOut); err != nil {
		t.Fatalf("agent.project.add: %v", err)
	}
	var sessOut struct {
		Session agentproto.Session `json:"session"`
	}
	if _, err := cl.Call(ctx, "agent.session.create", map[string]any{"project_id": projOut.Project.ID, "title": "Done task"}, &sessOut); err != nil {
		t.Fatalf("agent.session.create: %v", err)
	}

	var updated agentproto.ArchivePolicyConfig
	if _, err := cl.Call(ctx, "agent.archive_policy.configure", agentproto.ArchivePolicyConfig{SettledAfter: agentproto.AutoArchiveSettled7d}, &updated); err != nil {
		t.Fatalf("agent.archive_policy.configure(7d): %v", err)
	}
	if updated.SettledAfter != agentproto.AutoArchiveSettled7d {
		t.Fatalf("updated policy = %+v, want 7d", updated)
	}

	deadline := time.Now().Add(3 * time.Second)
	for {
		evMu.Lock()
		n := len(events)
		evMu.Unlock()
		if n >= 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for agent_archive_policy_changed event")
		}
		time.Sleep(15 * time.Millisecond)
	}

	// Re-applying identical policy must not re-broadcast.
	if _, err := cl.Call(ctx, "agent.archive_policy.configure", agentproto.ArchivePolicyConfig{SettledAfter: agentproto.AutoArchiveSettled7d}, &updated); err != nil {
		t.Fatalf("repeat configure: %v", err)
	}
	time.Sleep(150 * time.Millisecond)
	evMu.Lock()
	if len(events) != 1 {
		evMu.Unlock()
		t.Fatalf("unchanged archive policy re-broadcasted: %+v", events)
	}
	evMu.Unlock()
}

func TestAgentSessionCreateAttachAndBatchedAfterSeqZeroReplay(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	repoDir := t.TempDir()
	var (
		mu              sync.Mutex
		threadReadCalls int
	)

	mockFactory := func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
		tr := &stubCodexTransport{}
		tr.onSend = func(_ context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
			switch req.Method {
			case "account/read":
				return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{"requiresOpenaiAuth":false}`)}, nil
			case "model/list":
				return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{"data":[]}`)}, nil
			case "thread/read":
				mu.Lock()
				threadReadCalls++
				mu.Unlock()
				b, _ := json.Marshal(map[string]any{
					"thread": map[string]any{
						"id":            "thr-fast-1",
						"projectId":     nil,
						"sessionId":     "ws-fast",
						"cliVersion":    "0.169.0",
						"createdAt":     1700000000,
						"cwd":           repoDir,
						"modelProvider": "openai",
						"preview":       "fast",
						"source":        "exec",
						"status":        map[string]any{"type": "idle"},
						"turns":         []any{},
						"updatedAt":     1700000000,
						"ephemeral":     false,
					},
				})
				return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
			case "thread/start":
				b, _ := json.Marshal(map[string]any{
					"approvalPolicy":    "on-request",
					"approvalsReviewer": "user",
					"cwd":               repoDir,
					"model":             "gpt-5.4",
					"modelProvider":     "openai",
					"sandbox":           map[string]any{"type": "workspaceWrite"},
					"thread": map[string]any{
						"id":            "thr-fast-1",
						"projectId":     nil,
						"sessionId":     "ws-fast",
						"cliVersion":    "0.169.0",
						"createdAt":     1700000000,
						"cwd":           repoDir,
						"modelProvider": "openai",
						"preview":       "fast",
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
					"turn": map[string]any{"id": "turn-fast-1", "status": "inProgress", "items": []any{}},
				})
				go func() {
					time.Sleep(10 * time.Millisecond)
					tr.emitNotify(context.Background(), "item/started", map[string]any{
						"threadId": "thr-fast-1",
						"turnId":   "turn-fast-1",
						"item":     map[string]any{"id": "msg-fast-1", "type": "agentMessage", "text": "Instant reply"},
					})
					tr.emitNotify(context.Background(), "item/completed", map[string]any{
						"threadId": "thr-fast-1",
						"turnId":   "turn-fast-1",
						"item":     map[string]any{"id": "msg-fast-1", "type": "agentMessage", "text": "Instant reply"},
					})
					tr.emitNotify(context.Background(), "turn/completed", map[string]any{
						"threadId": "thr-fast-1",
						"turn":     map[string]any{"id": "turn-fast-1", "status": "completed", "items": []any{}},
					})
				}()
				return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
			default:
				return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
			}
		}
		return tr, "mock-codex", nil
	}

	stateDir := t.TempDir()
	resolved, err := daemonctl.ResolveConfig(daemonctl.Config{
		StateDir:   stateDir,
		SocketPath: filepath.Join(stateDir, "fast.sock"),
	})
	if err != nil {
		t.Fatal(err)
	}
	server, err := NewServer(resolved, log.New(io.Discard, "", 0), WithServerDeps(ServerDeps{
		CodexTransportFactory: mockFactory,
	}))
	if err != nil {
		t.Fatal(err)
	}
	runCtx, stopRun := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() { errCh <- server.Run(runCtx) }()
	t.Cleanup(func() {
		stopRun()
		<-errCh
	})

	sockDeadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(sockDeadline) {
		if _, statErr := os.Stat(resolved.SocketPath); statErr == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	var (
		evMu        sync.Mutex
		singleCount int
		batchCount  int
		batchEvents []agentproto.SessionEvent
		turnDoneC   = make(chan struct{}, 2)
	)
	cl, _, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
		Config:      resolved,
		ClientLabel: "fast-attach-test",
		AutoStart:   false,
		OnEvent: func(ev kongrpc.SequencedEvent) {
			switch ev.Type {
			case "agent_session_event":
				var sev agentproto.SessionEvent
				if json.Unmarshal(ev.Data, &sev) == nil {
					evMu.Lock()
					singleCount++
					evMu.Unlock()
					if sev.Type == "turn_completed" {
						select {
						case turnDoneC <- struct{}{}:
						default:
						}
					}
				}
			case "agent_session_events_batch":
				var batch []agentproto.SessionEvent
				if json.Unmarshal(ev.Data, &batch) == nil {
					evMu.Lock()
					batchCount++
					batchEvents = append(batchEvents, batch...)
					evMu.Unlock()
				}
			}
		},
	})
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer cl.Close(ctx)

	var projResp struct {
		Project agentproto.Project `json:"project"`
	}
	if _, err := cl.Call(ctx, "agent.project.add", map[string]any{"name": "Repo", "root_path": repoDir}, &projResp); err != nil {
		t.Fatalf("agent.project.add: %v", err)
	}

	// 1. Create with attach=true subscribes atomically without needing codex.session.attach.
	var createResp struct {
		Session  agentproto.Session `json:"session"`
		Attached bool               `json:"attached"`
	}
	if _, err := cl.Call(ctx, "agent.session.create", map[string]any{
		"project_id": projResp.Project.ID,
		"title":      "Atomic Attach",
		"attach":     true,
	}, &createResp); err != nil {
		t.Fatalf("agent.session.create(attach=true): %v", err)
	}
	if !createResp.Attached {
		t.Fatal("expected attached=true from agent.session.create")
	}

	// 2. Detach, verify after_seq=0 fast re-attach on an idle session with 0 events does NOT invoke thread/read.
	if _, err := cl.Call(ctx, "agent.session.detach", map[string]any{"session_id": createResp.Session.ID}, nil); err != nil {
		t.Fatalf("agent.session.detach: %v", err)
	}
	var idleAttach agentproto.HydrateResult
	if _, err := cl.Call(ctx, "agent.session.attach", map[string]any{
		"session_id":   createResp.Session.ID,
		"hydrate":      false,
		"after_seq":    uint64(0),
		"batch_replay": true,
	}, &idleAttach); err != nil {
		t.Fatalf("agent.session.attach(after_seq=0): %v", err)
	}
	if !idleAttach.Replayed || idleAttach.LastSeq != 0 {
		t.Fatalf("expected Replayed=true LastSeq=0 on idle session, got %+v", idleAttach)
	}
	mu.Lock()
	reads := threadReadCalls
	mu.Unlock()
	if reads != 0 {
		t.Fatalf("expected 0 thread/read calls on after_seq=0 re-attach, got %d", reads)
	}

	// 3. Detach again, run a background turn starting from seq 0, then re-attach with after_seq=0 + batch_replay=true.
	if _, err := cl.Call(ctx, "agent.session.detach", map[string]any{"session_id": createResp.Session.ID}, nil); err != nil {
		t.Fatalf("agent.session.detach: %v", err)
	}
	if _, err := cl.Call(ctx, "agent.turn.start", map[string]any{"session_id": createResp.Session.ID, "prompt": "background"}, nil); err != nil {
		t.Fatalf("agent.turn.start: %v", err)
	}
	waitDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(waitDeadline) {
		if server.agent.ActiveTurnID(createResp.Session.ID) == "" && server.agent.SessionLastSeq(createResp.Session.ID) >= 4 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	evMu.Lock()
	singleBefore := singleCount
	evMu.Unlock()

	var replayRes agentproto.HydrateResult
	if _, err := cl.Call(ctx, "agent.session.attach", map[string]any{
		"session_id":   createResp.Session.ID,
		"hydrate":      false,
		"after_seq":    uint64(0),
		"batch_replay": true,
	}, &replayRes); err != nil {
		t.Fatalf("agent.session.attach(after_seq=0 replay): %v", err)
	}
	if !replayRes.Replayed || len(replayRes.ReplayedEvents) != 0 || replayRes.LastSeq == 0 {
		t.Fatalf("expected single-delivery batched replay (ReplayedEvents omitted from RPC body), got replayed=%v len=%d lastSeq=%d",
			replayRes.Replayed, len(replayRes.ReplayedEvents), replayRes.LastSeq)
	}

	batchDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(batchDeadline) {
		evMu.Lock()
		n := len(batchEvents)
		evMu.Unlock()
		if uint64(n) >= replayRes.LastSeq {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	evMu.Lock()
	gotBatches := batchCount
	gotBatchEvents := len(batchEvents)
	gotSinglesDuringReplay := singleCount - singleBefore
	evMu.Unlock()
	if gotBatches != 1 || gotBatchEvents == 0 || gotSinglesDuringReplay != 0 {
		t.Fatalf("expected 1 batched replay frame and 0 per-event frames, got batches=%d batchEvents=%d singles=%d",
			gotBatches, gotBatchEvents, gotSinglesDuringReplay)
	}
}

func TestAgentSessionCreateWithInitialTurnAtomicAndRollback(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	repoDir := t.TempDir()
	var (
		mu              sync.Mutex
		failThreadStart bool
		turnStarts      int
	)

	mockFactory := func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
		tr := &stubCodexTransport{}
		tr.onSend = func(_ context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
			switch req.Method {
			case "account/read":
				return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{"requiresOpenaiAuth":false}`)}, nil
			case "model/list":
				return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{"data":[]}`)}, nil
			case "thread/start":
				mu.Lock()
				shouldFail := failThreadStart
				mu.Unlock()
				if shouldFail {
					return agentsvc.MockJSONRPCResponse{}, errors.New("provider unavailable")
				}
				b, _ := json.Marshal(map[string]any{
					"approvalPolicy":    "on-request",
					"approvalsReviewer": "user",
					"cwd":               repoDir,
					"model":             "gpt-5.4",
					"modelProvider":     "openai",
					"sandbox":           map[string]any{"type": "workspaceWrite"},
					"thread": map[string]any{
						"id":            "thr-atomic-1",
						"projectId":     nil,
						"sessionId":     "ws-atomic",
						"cliVersion":    "0.169.0",
						"createdAt":     1700000000,
						"cwd":           repoDir,
						"modelProvider": "openai",
						"preview":       "atomic",
						"source":        "exec",
						"status":        map[string]any{"type": "idle"},
						"turns":         []any{},
						"updatedAt":     1700000000,
						"ephemeral":     false,
					},
				})
				return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
			case "turn/start":
				mu.Lock()
				turnStarts++
				mu.Unlock()
				b, _ := json.Marshal(map[string]any{
					"turn": map[string]any{"id": "turn-atomic-1", "status": "inProgress", "items": []any{}},
				})
				return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
			default:
				return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
			}
		}
		return tr, "mock-codex", nil
	}

	stateDir := t.TempDir()
	resolved, err := daemonctl.ResolveConfig(daemonctl.Config{
		StateDir:   stateDir,
		SocketPath: filepath.Join(stateDir, "atomic.sock"),
	})
	if err != nil {
		t.Fatal(err)
	}
	server, err := NewServer(resolved, log.New(io.Discard, "", 0), WithServerDeps(ServerDeps{
		CodexTransportFactory: mockFactory,
	}))
	if err != nil {
		t.Fatal(err)
	}
	runCtx, stopRun := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() { errCh <- server.Run(runCtx) }()
	t.Cleanup(func() {
		stopRun()
		<-errCh
	})

	sockDeadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(sockDeadline) {
		if _, statErr := os.Stat(resolved.SocketPath); statErr == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	cl, _, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
		Config:      resolved,
		ClientLabel: "atomic-create-test",
		AutoStart:   false,
	})
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer cl.Close(ctx)

	var projResp struct {
		Project agentproto.Project `json:"project"`
	}
	if _, err := cl.Call(ctx, "agent.project.add", map[string]any{"name": "Repo", "root_path": repoDir}, &projResp); err != nil {
		t.Fatalf("agent.project.add: %v", err)
	}

	// 1. If starting the initial turn fails before creating a provider thread,
	// agent.session.create must roll back the empty shell instead of leaving a
	// title-only orphan session behind.
	mu.Lock()
	failThreadStart = true
	mu.Unlock()
	if _, err := cl.Call(ctx, "agent.session.create", map[string]any{
		"project_id": projResp.Project.ID,
		"title":      "Should Not Orphan",
		"auto_title": true,
		"attach":     true,
		"initial_turn": map[string]any{
			"prompt": "Should Not Orphan",
		},
	}, nil); err == nil {
		t.Fatal("expected agent.session.create(initial_turn) to fail when thread/start fails")
	}
	if got := server.agent.Index().Sessions; len(got) != 0 {
		t.Fatalf("expected failed atomic create to roll back empty session, got %+v", got)
	}

	// 2. When provider succeeds, agent.session.create creates, attaches, and
	// starts the first turn atomically in one RPC with last_seq captured before
	// live turn events.
	mu.Lock()
	failThreadStart = false
	mu.Unlock()
	var createResp struct {
		Session     agentproto.Session       `json:"session"`
		Index       agentproto.IndexSnapshot `json:"index"`
		Attached    bool                     `json:"attached"`
		LastSeq     uint64                   `json:"last_seq"`
		TurnStarted bool                     `json:"turn_started"`
		TurnID      string                   `json:"turn_id"`
	}
	if _, err := cl.Call(ctx, "agent.session.create", map[string]any{
		"project_id": projResp.Project.ID,
		"title":      "Atomic First Prompt",
		"auto_title": true,
		"attach":     true,
		"initial_turn": map[string]any{
			"prompt": "Atomic First Prompt",
		},
	}, &createResp); err != nil {
		t.Fatalf("agent.session.create(initial_turn): %v", err)
	}
	if !createResp.Attached || !createResp.TurnStarted || createResp.TurnID != "turn-atomic-1" {
		t.Fatalf("unexpected atomic create response: %+v", createResp)
	}
	if createResp.LastSeq != 0 {
		t.Fatalf("expected last_seq=0 captured before initial turn events, got %d", createResp.LastSeq)
	}
	if createResp.Session.ActiveNativeThreadID() != "thr-atomic-1" {
		t.Fatalf("expected created session to have active thread thr-atomic-1, got %q", createResp.Session.ActiveNativeThreadID())
	}
	mu.Lock()
	gotStarts := turnStarts
	mu.Unlock()
	if gotStarts != 1 {
		t.Fatalf("expected exactly 1 turn/start call, got %d", gotStarts)
	}
}

func TestAgentSessionRefreshRPC(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	repoDir := t.TempDir()
	var (
		mu        sync.Mutex
		readCount int
		replyText = "Initial reply v1"
		extraTurn bool
	)

	mockFactory := func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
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
						"id":            "thr-refresh-1",
						"projectId":     nil,
						"sessionId":     "ws-refresh",
						"cliVersion":    "0.169.0",
						"createdAt":     1700000000,
						"cwd":           repoDir,
						"modelProvider": "openai",
						"preview":       "refresh",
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
					"turn": map[string]any{"id": "turn-1", "status": "completed", "items": []any{}},
				})
				return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
			case "thread/read":
				mu.Lock()
				readCount++
				curReply := replyText
				withExtra := extraTurn
				mu.Unlock()
				turns := []any{
					map[string]any{
						"id":     "turn-1",
						"status": "completed",
						"items": []any{
							map[string]any{"type": "userMessage", "id": "u-1", "content": []any{map[string]any{"type": "text", "text": "Hello"}}},
							map[string]any{"type": "agentMessage", "id": "a-1", "text": curReply},
						},
					},
				}
				if withExtra {
					turns = append(turns, map[string]any{
						"id":     "turn-2",
						"status": "completed",
						"items": []any{
							map[string]any{"type": "userMessage", "id": "u-2", "content": []any{map[string]any{"type": "text", "text": "Follow up"}}},
							map[string]any{"type": "agentMessage", "id": "a-2", "text": "Second turn latest"},
						},
					})
				}
				b, _ := json.Marshal(map[string]any{
					"thread": map[string]any{
						"id":            "thr-refresh-1",
						"projectId":     nil,
						"sessionId":     "ws-refresh",
						"cliVersion":    "0.169.0",
						"createdAt":     1700000000,
						"cwd":           repoDir,
						"modelProvider": "openai",
						"preview":       "Hello",
						"source":        "exec",
						"status":        map[string]any{"type": "idle"},
						"turns":         turns,
						"updatedAt":     1700000001,
						"ephemeral":     false,
					},
				})
				return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
			default:
				return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
			}
		}
		return tr, "mock-codex", nil
	}

	stateDir := t.TempDir()
	resolved, err := daemonctl.ResolveConfig(daemonctl.Config{
		StateDir:   stateDir,
		SocketPath: filepath.Join(stateDir, "refresh.sock"),
	})
	if err != nil {
		t.Fatal(err)
	}
	server, err := NewServer(resolved, log.New(io.Discard, "", 0), WithServerDeps(ServerDeps{
		CodexTransportFactory: mockFactory,
	}))
	if err != nil {
		t.Fatal(err)
	}
	runCtx, stopRun := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() { errCh <- server.Run(runCtx) }()
	t.Cleanup(func() {
		stopRun()
		<-errCh
	})

	sockDeadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(sockDeadline) {
		if _, statErr := os.Stat(resolved.SocketPath); statErr == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	cl, _, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
		Config:      resolved,
		ClientLabel: "refresh-test",
		AutoStart:   false,
	})
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer cl.Close(ctx)

	// 1. Validation: missing session_id -> 400; unknown session_id -> 404.
	var apiErr *kongproto.APIError
	if _, err := cl.Call(ctx, "agent.session.refresh", map[string]any{}, nil); !errors.As(err, &apiErr) || apiErr.Status != 400 {
		t.Fatalf("expected 400 for empty session_id, got %v", err)
	}
	if _, err := cl.Call(ctx, "agent.session.refresh", map[string]any{"session_id": "missing-sess"}, nil); !errors.As(err, &apiErr) || apiErr.Status != 404 {
		t.Fatalf("expected 404 for unknown session_id, got %v", err)
	}

	var projResp struct {
		Project agentproto.Project `json:"project"`
	}
	if _, err := cl.Call(ctx, "agent.project.add", map[string]any{"name": "Repo", "root_path": repoDir}, &projResp); err != nil {
		t.Fatalf("agent.project.add: %v", err)
	}
	var createResp struct {
		Session agentproto.Session `json:"session"`
	}
	if _, err := cl.Call(ctx, "agent.session.create", map[string]any{
		"project_id":   projResp.Project.ID,
		"title":        "Refresh Session",
		"initial_turn": map[string]any{"prompt": "Hello"},
	}, &createResp); err != nil {
		t.Fatalf("agent.session.create: %v", err)
	}

	// 2. First force refresh pulls v1 turns and attaches the client.
	var hyd1 agentproto.HydrateResult
	if _, err := cl.Call(ctx, "agent.session.refresh", map[string]any{"session_id": createResp.Session.ID}, &hyd1); err != nil {
		t.Fatalf("agent.session.refresh (v1): %v", err)
	}
	if len(hyd1.Turns) != 1 || len(hyd1.Turns[0].Items) < 2 || hyd1.Turns[0].Items[1].Text != "Initial reply v1" {
		t.Fatalf("unexpected v1 refresh turns: %+v", hyd1.Turns)
	}

	// 3. Backend updates messages; second force refresh pulls v2 + turn-2 fresh.
	mu.Lock()
	replyText = "Fresh reply v2"
	extraTurn = true
	mu.Unlock()

	var hyd2 agentproto.HydrateResult
	if _, err := cl.Call(ctx, "agent.session.refresh", map[string]any{"session_id": createResp.Session.ID}, &hyd2); err != nil {
		t.Fatalf("agent.session.refresh (v2): %v", err)
	}
	if len(hyd2.Turns) != 2 || hyd2.Turns[0].Items[1].Text != "Fresh reply v2" || hyd2.Turns[1].Items[1].Text != "Second turn latest" {
		t.Fatalf("unexpected v2 refresh turns: %+v", hyd2.Turns)
	}
	mu.Lock()
	gotReads := readCount
	mu.Unlock()
	if gotReads < 2 {
		t.Fatalf("expected at least 2 fresh thread/read calls, got %d", gotReads)
	}
}

func TestAgentTurnExtendStallRPC(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	srv, _, dir := startPhase1TestServer(t, daemonctl.Config{}, WithServerDeps(isolatedResourceDeps(t)))
	sock := filepath.Join(dir, "s.sock")
	cl, _, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
		Config: daemonctl.Config{
			StateDir:   dir,
			SocketPath: sock,
			Endpoint:   "unix://" + sock,
		},
		ClientLabel: "extend-stall-rpc-test",
		AutoStart:   false,
	})
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer cl.Close(ctx)

	var apiErr *kongproto.APIError
	if _, err := cl.Call(ctx, "agent.turn.extend_stall", map[string]any{}, nil); !errors.As(err, &apiErr) || apiErr.Status != 400 {
		t.Fatalf("expected 400 for empty session_id, got %v", err)
	}
	if _, err := cl.Call(ctx, "agent.turn.extend_stall", map[string]any{"session_id": "missing-session"}, nil); !errors.As(err, &apiErr) || apiErr.Status != 404 {
		t.Fatalf("expected 404 for unknown session_id, got %v", err)
	}

	proj, _, err := srv.agent.AddProject("Extend Stall", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := srv.agent.CreateSession(proj.ID, "Stall RPC", "", "")
	if err != nil {
		t.Fatal(err)
	}

	var okResp struct {
		OK bool `json:"ok"`
	}
	if _, err := cl.Call(ctx, "agent.turn.extend_stall", map[string]any{
		"session_id":       sess.ID,
		"duration_seconds": 1800,
	}, &okResp); err != nil {
		t.Fatalf("agent.turn.extend_stall: %v", err)
	}
	if !okResp.OK {
		t.Fatalf("expected ok=true, got %+v", okResp)
	}
}
