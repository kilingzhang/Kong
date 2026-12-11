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

	"os"
	"path/filepath"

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
	peer := newTestConn("test-peer", kongproto.Principal{}, nil).cl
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
			side.SideChat == nil || !side.SideChat.ForkPending || !slices.ContainsFunc(reply.Index.Sessions, func(session agentproto.Session) bool {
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
	var canceled sessionReply
	if apiErr := call("agent.sidechat.merge_back.cancel", "session_id", side.ID, &canceled); apiErr != nil {
		t.Fatalf("cancel merge-back returned %v", apiErr)
	}
	if canceled.Session.ID != parent.ID || (canceled.Session.SideChat != nil && canceled.Session.SideChat.MergeBackPending) {
		t.Fatalf("cancel did not clear the queued merge-back: %+v", canceled.Session.SideChat)
	}
	if apiErr := call("agent.sidechat.merge_back", "session_id", side.ID, nil); apiErr != nil {
		t.Fatalf("re-queue merge-back after cancel returned %v", apiErr)
	}

	var promoted sessionReply
	if apiErr := call("agent.sidechat.promote", "session_id", side.ID, &promoted); apiErr != nil {
		t.Fatal(apiErr)
	}
	if promoted.Session.ID != side.ID || promoted.Session.ActiveNativeThreadID() != "side-thread" ||
		promoted.Session.IsSideChat() || promoted.Session.IsHiddenChild() ||
		promoted.Session.Lineage.Kind != agentproto.LineageKindRoot ||
		promoted.Session.Lineage.ParentSessionID != "" ||
		promoted.Session.Lineage.ForkedFromID != parent.ID ||
		promoted.Session.MessageCount != 1 {
		t.Fatalf("promotion did not detach side chat into standalone session in place: %+v", promoted.Session)
	}
	if apiErr := call("agent.sidechat.merge_back", "session_id", side.ID, nil); apiErr == nil || apiErr.Code != kongproto.ErrCodeBadRequest {
		t.Fatalf("merge-back after promoting to standalone session returned %v", apiErr)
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
	remainingIDs := make([]string, 0, len(deleted.Index.Sessions))
	for _, s := range deleted.Index.Sessions {
		remainingIDs = append(remainingIDs, s.ID)
	}
	if len(remainingIDs) != 2 || !slices.Contains(remainingIDs, side.ID) || !slices.Contains(remainingIDs, other.ID) {
		t.Fatalf("parent deletion should keep promoted standalone %s and unrelated %s, got %+v", side.ID, other.ID, deleted.Index.Sessions)
	}
	if len(server.agentSubState.agentSubs) != 2 || len(server.agentSubState.agentSubs[side.ID]) != 1 || len(server.agentSubState.agentSubs[other.ID]) != 1 || len(server.agentSubState.clientSubs[peer]) != 2 {
		t.Fatalf("parent deletion left unexpected subscriptions: %+v %+v", server.agentSubState.agentSubs, server.agentSubState.clientSubs)
	}
	if terminals := server.terms.List(); len(terminals) != 2 ||
		!slices.ContainsFunc(terminals, func(info kongproto.SessionInfo) bool { return info.AgentSessionID == side.ID }) ||
		!slices.ContainsFunc(terminals, func(info kongproto.SessionInfo) bool { return info.AgentSessionID == other.ID }) {
		t.Fatalf("parent deletion left unexpected terminals: %+v", terminals)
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
	if err := c1.Call(ctx, "agent.project.add", map[string]any{"name": "Repo", "root_path": repoDir}, &projResp); err != nil {
		t.Fatalf("agent.project.add: %v", err)
	}
	var sessAResp, sessBResp struct {
		Session agentproto.Session `json:"session"`
	}
	if err := c1.Call(ctx, "agent.session.create", map[string]any{"project_id": projResp.Project.ID, "title": "Sess A"}, &sessAResp); err != nil {
		t.Fatalf("create sess A: %v", err)
	}
	if err := c2.Call(ctx, "agent.session.create", map[string]any{"project_id": projResp.Project.ID, "title": "Sess B"}, &sessBResp); err != nil {
		t.Fatalf("create sess B: %v", err)
	}
	sessA := sessAResp.Session.ID
	sessB := sessBResp.Session.ID

	if err := c1.Call(ctx, "agent.session.attach", map[string]any{"session_id": sessA, "hydrate": true}, nil); err != nil {
		t.Fatalf("attach c1: %v", err)
	}
	if err := c2.Call(ctx, "agent.session.attach", map[string]any{"session_id": sessB, "hydrate": true}, nil); err != nil {
		t.Fatalf("attach c2: %v", err)
	}

	if err := c1.Call(ctx, "agent.turn.start", map[string]any{"session_id": sessA, "prompt": "run A"}, nil); err != nil {
		t.Fatalf("turn start A: %v", err)
	}
	if err := c2.Call(ctx, "agent.turn.start", map[string]any{"session_id": sessB, "prompt": "run B"}, nil); err != nil {
		t.Fatalf("turn start B: %v", err)
	}
	if err := c2.Call(ctx, "agent.turn.interrupt", map[string]any{"session_id": sessB}, nil); err != nil {
		t.Fatalf("turn interrupt B: %v", err)
	}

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
	if err := c1.Call(ctx, "agent.session.attach", map[string]any{"session_id": sessA, "hydrate": true}, &hyd); err != nil {
		t.Fatalf("re-attach hydrate A: %v", err)
	}
	if len(hyd.Turns) != 1 || len(hyd.Turns[0].Items) != 1 || hyd.Turns[0].Items[0].Text != "delta-thr-A" {
		t.Fatalf("unexpected hydrated result: %+v", hyd)
	}

	if err := c1.Call(ctx, "agent.session.detach", map[string]any{"session_id": sessA}, nil); err != nil {
		t.Fatalf("detach c1: %v", err)
	}
	c1Mu.Lock()
	beforeCount := len(c1Events)
	c1Mu.Unlock()

	if err := c1.Call(ctx, "agent.turn.start", map[string]any{"session_id": sessA, "prompt": "after detach"}, nil); err != nil {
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
	if err := c1.Call(ctx, "agent.session.create", map[string]any{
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
	if err := c1.Call(ctx, "agent.turn.start", map[string]any{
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
	if err := c1.Call(ctx, "agent.project.pin", map[string]any{"project_id": projResp.Project.ID, "pinned": true}, &pinProjResp); err != nil {
		t.Fatalf("agent.project.pin: %v", err)
	}
	if pinProjResp.Project.PinnedAt == nil {
		t.Fatalf("expected pinned project timestamp, got %+v", pinProjResp.Project)
	}
	if err := c1.Call(ctx, "agent.project.pin", map[string]any{"project_id": "", "pinned": true}, nil); err == nil {
		t.Fatal("expected error for empty project_id on agent.project.pin")
	}

	var pinSessA, pinSessB struct {
		Session agentproto.Session       `json:"session"`
		Index   agentproto.IndexSnapshot `json:"index"`
	}
	if err := c1.Call(ctx, "agent.session.pin", map[string]any{"session_id": sessA, "pinned": true}, &pinSessA); err != nil {
		t.Fatalf("agent.session.pin A: %v", err)
	}
	if err := c1.Call(ctx, "agent.session.pin", map[string]any{"session_id": sessB, "pinned": true}, &pinSessB); err != nil {
		t.Fatalf("agent.session.pin B: %v", err)
	}
	if pinSessA.Session.PinnedAt == nil || pinSessB.Session.PinOrderKey <= pinSessA.Session.PinOrderKey {
		t.Fatalf("unexpected pin order keys: A=%+v B=%+v", pinSessA.Session, pinSessB.Session)
	}
	var moveResp struct {
		Session agentproto.Session       `json:"session"`
		Index   agentproto.IndexSnapshot `json:"index"`
	}
	if err := c1.Call(ctx, "agent.session.pin_move", map[string]any{"session_id": sessB, "delta": -1}, &moveResp); err != nil {
		t.Fatalf("agent.session.pin_move: %v", err)
	}
	if moveResp.Session.PinOrderKey >= pinSessA.Session.PinOrderKey {
		t.Fatalf("expected moved sessB order key < sessA: moved=%q A=%q", moveResp.Session.PinOrderKey, pinSessA.Session.PinOrderKey)
	}

	var settleResp struct {
		Session agentproto.Session       `json:"session"`
		Index   agentproto.IndexSnapshot `json:"index"`
	}
	if err := c1.Call(ctx, "agent.session.settle", map[string]any{"session_id": sessB, "settled": true}, &settleResp); err != nil {
		t.Fatalf("agent.session.settle true: %v", err)
	}
	if settleResp.Session.SettledAt == nil || settleResp.Session.PinnedAt != nil || settleResp.Session.PinOrderKey != "" {
		t.Fatalf("expected settled sessB with cleared pin state, got %+v", settleResp.Session)
	}
	var unsettleResp struct {
		Session agentproto.Session       `json:"session"`
		Index   agentproto.IndexSnapshot `json:"index"`
	}
	if err := c1.Call(ctx, "agent.session.settle", map[string]any{"session_id": sessB, "settled": false}, &unsettleResp); err != nil {
		t.Fatalf("agent.session.settle false: %v", err)
	}
	if unsettleResp.Session.SettledAt != nil {
		t.Fatalf("expected unsettled sessB, got %+v", unsettleResp.Session)
	}

	if err := c1.Call(ctx, "agent.session.settle", map[string]any{"session_id": sessB, "settled": true}, &settleResp); err != nil {
		t.Fatalf("agent.session.settle true before unread: %v", err)
	}
	var unreadResp struct {
		Session agentproto.Session       `json:"session"`
		Index   agentproto.IndexSnapshot `json:"index"`
	}
	if err := c1.Call(ctx, "agent.session.unread", map[string]any{"session_id": sessB, "unread": true}, &unreadResp); err != nil {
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
	if err := c1.Call(ctx, "agent.session.unread", map[string]any{"session_id": sessB, "unread": false}, &unreadResp); err != nil {
		t.Fatalf("agent.session.unread false: %v", err)
	}
	if unreadResp.Session.HasUnread {
		t.Fatalf("expected unread false to clear unread state, got %+v", unreadResp.Session)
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
	local := newTestConn("local", kongproto.Principal{Kind: "peer", Transport: "unix", UID: &uid}, nil).cl
	untrusted := newTestConn("untrusted", kongproto.Principal{Kind: "anonymous", Transport: "tcp"}, nil).cl
	paired := newTestConn("paired", kongproto.Principal{Kind: kongproto.PrincipalKindExternal, Admission: kongproto.AdmissionPairedBearer, PairedClientID: "paired-test-client", Transport: "tsnet"}, nil).cl
	configure := func(cc *clientState, enabled bool) (agentproto.ExperimentalState, *kongproto.APIError) {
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
	if err := cl.Call(ctx, "agent.project.add", map[string]any{"name": "Repo", "root_path": repoDir}, &projResp); err != nil {
		t.Fatalf("agent.project.add: %v", err)
	}

	// 1. Create with attach=true subscribes atomically without needing codex.session.attach.
	var createResp struct {
		Session  agentproto.Session `json:"session"`
		Attached bool               `json:"attached"`
	}
	if err := cl.Call(ctx, "agent.session.create", map[string]any{
		"project_id": projResp.Project.ID,
		"title":      "Atomic Attach",
		"attach":     true,
	}, &createResp); err != nil {
		t.Fatalf("agent.session.create(attach=true): %v", err)
	}
	if !createResp.Attached {
		t.Fatal("expected attached=true from agent.session.create")
	}

	if err := cl.Call(ctx, "agent.session.detach", map[string]any{"session_id": createResp.Session.ID}, nil); err != nil {
		t.Fatalf("agent.session.detach: %v", err)
	}
	var idleAttach agentproto.HydrateResult
	if err := cl.Call(ctx, "agent.session.attach", map[string]any{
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

	if err := cl.Call(ctx, "agent.session.detach", map[string]any{"session_id": createResp.Session.ID}, nil); err != nil {
		t.Fatalf("agent.session.detach: %v", err)
	}
	if err := cl.Call(ctx, "agent.turn.start", map[string]any{"session_id": createResp.Session.ID, "prompt": "background"}, nil); err != nil {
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
	if err := cl.Call(ctx, "agent.session.attach", map[string]any{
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

func TestAgentSessionAttachHydratesAfterReplayEviction(t *testing.T) {
	var server Server
	svc, err := agentsvc.New(agentsvc.Options{StateDir: t.TempDir(), OnSessionEvent: server.emitAgentSessionEvent})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	server.agent = svc
	proj, _, err := svc.AddProject("Replay", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: proj.ID, Engine: agentproto.EngineFake})
	if err != nil {
		t.Fatal(err)
	}
	const turnID = "in-flight"
	svc.EmitSessionEvent(agentproto.SessionEvent{Type: "turn_started", SessionID: sess.ID, TurnID: turnID})
	delta := agentproto.SessionEvent{Type: "agent_delta", SessionID: sess.ID, TurnID: turnID, ItemID: "answer", Delta: "正在写"}
	svc.EmitSessionEvent(delta)

	// Fill the daemon budget through other sessions, leaving the active turn
	// running while its replay is evicted.
	payload := strings.Repeat("x", 1<<20)
	for i := range 20 {
		svc.EmitSessionEvent(agentproto.SessionEvent{Type: "warning", SessionID: fmt.Sprintf("other-%d", i), Title: payload})
	}
	attach := func(afterSeq uint64) agentproto.HydrateResult {
		t.Helper()
		body, err := json.Marshal(map[string]any{"session_id": sess.ID, "after_seq": afterSeq})
		if err != nil {
			t.Fatal(err)
		}
		raw, apiErr := server.dispatchAgentSessionHydrateMethod(t.Context(), nil, "agent.session.attach", body)
		if apiErr != nil {
			t.Fatal(apiErr)
		}
		var res agentproto.HydrateResult
		if err := json.Unmarshal(raw, &res); err != nil {
			t.Fatal(err)
		}
		return res
	}

	hydrated := attach(0)
	if hydrated.Replayed || hydrated.LastSeq != 2 || hydrated.ActiveTurnID != turnID ||
		len(hydrated.Turns) != 1 || len(hydrated.Turns[0].Items) != 1 || hydrated.Turns[0].Items[0].Text != delta.Delta {
		t.Fatalf("stale cursor did not hydrate the active turn: %+v", hydrated)
	}
	delta.Delta = "完了"
	svc.EmitSessionEvent(delta)
	replayed := attach(hydrated.LastSeq)
	if !replayed.Replayed || replayed.LastSeq != 3 || len(replayed.ReplayedEvents) != 1 ||
		replayed.ReplayedEvents[0].Seq != 3 || replayed.ReplayedEvents[0].Delta != delta.Delta {
		t.Fatalf("current cursor did not replay the next delta: %+v", replayed)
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
	if err := cl.Call(ctx, "agent.project.add", map[string]any{"name": "Repo", "root_path": repoDir}, &projResp); err != nil {
		t.Fatalf("agent.project.add: %v", err)
	}

	mu.Lock()
	failThreadStart = true
	mu.Unlock()
	if err := cl.Call(ctx, "agent.session.create", map[string]any{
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
	if err := cl.Call(ctx, "agent.session.create", map[string]any{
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
	wantSeq := server.agent.SessionLastSeq(createResp.Session.ID)
	if createResp.LastSeq == 0 || createResp.LastSeq != wantSeq {
		t.Fatalf("expected post-initial-turn last_seq=%d, got %d", wantSeq, createResp.LastSeq)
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

func TestAgentSessionSettleCascadeRPC(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	stateDir := t.TempDir()
	resolved, err := daemonctl.ResolveConfig(daemonctl.Config{StateDir: stateDir, SocketPath: filepath.Join(stateDir, "settle-cascade.sock")})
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

	cl, _, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
		Config:      resolved,
		ClientLabel: "settle-cascade-test",
		AutoStart:   false,
	})
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer cl.Close(ctx)

	proj, _, err := server.agent.AddProject("Repo", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	mkSess := func(title string, lineage agentproto.SessionLineage) agentproto.Session {
		t.Helper()
		sess, _, err := server.agent.CreateSessionWithOptions(agentproto.CreateSessionOptions{
			ProjectID: proj.ID,
			Title:     title,
			Lineage:   &lineage,
		})
		if err != nil {
			t.Fatal(err)
		}
		return sess
	}

	parent := mkSess("Parent", agentproto.SessionLineage{Kind: agentproto.LineageKindRoot})
	lineageChild := mkSess("Lineage Child", agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, SpawnedBySessionID: parent.ID})
	grandchild := mkSess("Grandchild", agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, ForkedFromID: lineageChild.ID})
	detachedChild := mkSess("Detached Child", agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, ForkedFromID: parent.ID})
	manualChild := mkSess("Manual Child", agentproto.SessionLineage{Kind: agentproto.LineageKindRoot})

	profile := kongproto.DefaultMeshProfile()
	profile.OriginHostID = server.hostID
	profile.Interface.SidebarSessionGroups = map[string]string{
		detachedChild.ID: kongproto.SidebarSessionGroupDetached,
		manualChild.ID:   parent.ID,
	}
	if _, _, err := server.MergeIncomingMeshProfile(profile); err != nil {
		t.Fatalf("MergeIncomingMeshProfile: %v", err)
	}

	// Explicit session_ids:[lineageChild] settles only lineageChild, not grandchild.
	var childResp struct {
		Session    agentproto.Session       `json:"session"`
		SettledIDs []string                 `json:"settled_ids"`
		Index      agentproto.IndexSnapshot `json:"index"`
	}
	if err := cl.Call(ctx, "agent.session.settle", map[string]any{
		"session_id":  lineageChild.ID,
		"session_ids": []string{lineageChild.ID},
		"settled":     true,
	}, &childResp); err != nil {
		t.Fatalf("explicit child settle: %v", err)
	}
	if !slices.Equal(childResp.SettledIDs, []string{lineageChild.ID}) {
		t.Fatalf("expected only %s settled, got %v", lineageChild.ID, childResp.SettledIDs)
	}
	if got, _, _ := server.agent.FindSession(grandchild.ID); got.SettledAt != nil {
		t.Fatalf("grandchild should remain unsettled when explicit session_ids=[lineageChild]")
	}
	if err := cl.Call(ctx, "agent.session.settle", map[string]any{
		"session_id": lineageChild.ID,
		"settled":    false,
	}, nil); err != nil {
		t.Fatalf("reopen child: %v", err)
	}

	// Settling parent without session_ids cascades to lineage, grandchild, and manual child, respecting "-".
	var parentResp struct {
		Session    agentproto.Session       `json:"session"`
		SettledIDs []string                 `json:"settled_ids"`
		Index      agentproto.IndexSnapshot `json:"index"`
	}
	if err := cl.Call(ctx, "agent.session.settle", map[string]any{
		"session_id": parent.ID,
		"settled":    true,
	}, &parentResp); err != nil {
		t.Fatalf("parent settle cascade: %v", err)
	}
	wantIDs := []string{parent.ID, lineageChild.ID, grandchild.ID, manualChild.ID}
	gotSorted := slices.Clone(parentResp.SettledIDs)
	wantSorted := slices.Clone(wantIDs)
	slices.Sort(gotSorted)
	slices.Sort(wantSorted)
	if len(parentResp.SettledIDs) == 0 || parentResp.SettledIDs[0] != parent.ID || !slices.Equal(gotSorted, wantSorted) {
		t.Fatalf("settled_ids = %v, want %v", parentResp.SettledIDs, wantIDs)
	}
	settledMap := make(map[string]bool, len(parentResp.Index.Sessions))
	for _, s := range parentResp.Index.Sessions {
		settledMap[s.ID] = s.SettledAt != nil
	}
	for _, id := range wantIDs {
		if !settledMap[id] {
			t.Fatalf("expected %s settled in returned snapshot", id)
		}
	}
	if settledMap[detachedChild.ID] {
		t.Fatalf("detached child %s must not settle when parent settles", detachedChild.ID)
	}

	// Reopening parent only reopens parent, leaving settled children settled.
	var reopenResp struct {
		Session    agentproto.Session       `json:"session"`
		SettledIDs []string                 `json:"settled_ids"`
		Index      agentproto.IndexSnapshot `json:"index"`
	}
	if err := cl.Call(ctx, "agent.session.settle", map[string]any{
		"session_id": parent.ID,
		"settled":    false,
	}, &reopenResp); err != nil {
		t.Fatalf("parent reopen: %v", err)
	}
	if reopenResp.Session.SettledAt != nil || !slices.Equal(reopenResp.SettledIDs, []string{parent.ID}) {
		t.Fatalf("expected only parent reopened, got sess=%+v settled_ids=%v", reopenResp.Session, reopenResp.SettledIDs)
	}
	for _, childID := range []string{lineageChild.ID, grandchild.ID, manualChild.ID} {
		if got, _, ok := server.agent.FindSession(childID); !ok || got.SettledAt == nil {
			t.Fatalf("expected child %s to remain settled after reopening parent, got ok=%v sess=%+v", childID, ok, got)
		}
	}
}

func TestAgentSessionFamilyArchiveUnreadUnarchiveRPC(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	stateDir := t.TempDir()
	resolved, err := daemonctl.ResolveConfig(daemonctl.Config{StateDir: stateDir, SocketPath: filepath.Join(stateDir, "family-ops.sock")})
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

	cl, _, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
		Config:      resolved,
		ClientLabel: "family-ops-test",
		AutoStart:   false,
	})
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer cl.Close(ctx)

	proj, _, err := server.agent.AddProject("Repo", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	mkSess := func(title string, lineage agentproto.SessionLineage) agentproto.Session {
		t.Helper()
		sess, _, err := server.agent.CreateSessionWithOptions(agentproto.CreateSessionOptions{
			ProjectID: proj.ID,
			Title:     title,
			Lineage:   &lineage,
		})
		if err != nil {
			t.Fatal(err)
		}
		return sess
	}

	parent := mkSess("Parent", agentproto.SessionLineage{Kind: agentproto.LineageKindRoot})
	child := mkSess("Lineage Child", agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, SpawnedBySessionID: parent.ID})
	manual := mkSess("Manual Child", agentproto.SessionLineage{Kind: agentproto.LineageKindRoot})
	detached := mkSess("Detached", agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, ForkedFromID: parent.ID})

	profile := kongproto.DefaultMeshProfile()
	profile.OriginHostID = server.hostID
	profile.Interface.SidebarSessionGroups = map[string]string{
		manual.ID:   parent.ID,
		detached.ID: kongproto.SidebarSessionGroupDetached,
	}
	if _, _, err := server.MergeIncomingMeshProfile(profile); err != nil {
		t.Fatalf("MergeIncomingMeshProfile: %v", err)
	}

	// Mark parent + children unread, then clear unread in a batch.
	for _, id := range []string{parent.ID, child.ID, manual.ID, detached.ID} {
		if _, _, err := server.agent.SetSessionUnread(id, true); err != nil {
			t.Fatal(err)
		}
	}
	var unreadResp struct {
		Session    agentproto.Session       `json:"session"`
		UpdatedIDs []string                 `json:"updated_ids"`
		Index      agentproto.IndexSnapshot `json:"index"`
	}
	if err := cl.Call(ctx, "agent.session.unread", map[string]any{
		"session_id":  parent.ID,
		"session_ids": []string{parent.ID, child.ID, manual.ID},
		"unread":      false,
	}, &unreadResp); err != nil {
		t.Fatalf("batch unread false: %v", err)
	}
	if !slices.Equal(unreadResp.UpdatedIDs, []string{parent.ID, child.ID, manual.ID}) {
		t.Fatalf("updated_ids = %v", unreadResp.UpdatedIDs)
	}
	for _, id := range []string{parent.ID, child.ID, manual.ID} {
		if got, _, _ := server.agent.FindSession(id); got.HasUnread {
			t.Fatalf("expected %s unread cleared", id)
		}
	}
	if got, _, _ := server.agent.FindSession(detached.ID); !got.HasUnread {
		t.Fatalf("expected detached %s still unread", detached.ID)
	}

	// Archiving parent without session_ids cascades to grouped lineage + manual children, skipping detached.
	var archResp struct {
		ArchivedIDs []string                 `json:"archived_ids"`
		Index       agentproto.IndexSnapshot `json:"index"`
	}
	if err := cl.Call(ctx, "agent.session.archive", map[string]any{
		"session_id": parent.ID,
	}, &archResp); err != nil {
		t.Fatalf("archive parent cascade: %v", err)
	}
	gotSorted := slices.Clone(archResp.ArchivedIDs)
	wantSorted := []string{parent.ID, child.ID, manual.ID}
	slices.Sort(gotSorted)
	slices.Sort(wantSorted)
	if len(archResp.ArchivedIDs) == 0 || archResp.ArchivedIDs[0] != parent.ID || !slices.Equal(gotSorted, wantSorted) {
		t.Fatalf("archived_ids = %v, want %v", archResp.ArchivedIDs, wantSorted)
	}
	if got, _, ok := server.agent.FindSession(detached.ID); !ok || got.ArchivedAt != nil {
		t.Fatalf("expected detached %s active, ok=%v got=%+v", detached.ID, ok, got)
	}

	// Batch unarchive restores all three back into active index.
	var unarchResp struct {
		Session       agentproto.Session       `json:"session"`
		UnarchivedIDs []string                 `json:"unarchived_ids"`
		Index         agentproto.IndexSnapshot `json:"index"`
	}
	if err := cl.Call(ctx, "agent.session.unarchive", map[string]any{
		"session_id":  parent.ID,
		"session_ids": []string{parent.ID, child.ID, manual.ID},
	}, &unarchResp); err != nil {
		t.Fatalf("batch unarchive: %v", err)
	}
	if !slices.Equal(unarchResp.UnarchivedIDs, []string{parent.ID, child.ID, manual.ID}) {
		t.Fatalf("unarchived_ids = %v", unarchResp.UnarchivedIDs)
	}
	for _, id := range []string{parent.ID, child.ID, manual.ID} {
		if got, _, ok := server.agent.FindSession(id); !ok || got.ArchivedAt != nil {
			t.Fatalf("expected %s restored active, ok=%v sess=%+v", id, ok, got)
		}
	}
}
