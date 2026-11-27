package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/dominicnunez/codex-sdk-go/appserver"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/kongdb"
)

type mockTransport struct {
	mu       sync.Mutex
	closed   bool
	notifyFn protocol.NotificationHandler
	reqFn    protocol.RequestHandler
	onSend   func(ctx context.Context, req protocol.Request) (protocol.Response, error)
}

func (m *mockTransport) Send(ctx context.Context, req protocol.Request) (protocol.Response, error) {
	m.mu.Lock()
	handler := m.onSend
	m.mu.Unlock()
	if handler == nil {
		return protocol.Response{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
	}
	return handler(ctx, req)
}

func (m *mockTransport) Notify(context.Context, protocol.Notification) error { return nil }

func (m *mockTransport) OnRequest(handler protocol.RequestHandler) {
	m.mu.Lock()
	m.reqFn = handler
	m.mu.Unlock()
}

func (m *mockTransport) OnNotify(handler protocol.NotificationHandler) {
	m.mu.Lock()
	m.notifyFn = handler
	m.mu.Unlock()
}

func (m *mockTransport) Close() error {
	m.mu.Lock()
	m.closed = true
	m.mu.Unlock()
	return nil
}

func (m *mockTransport) emitNotify(ctx context.Context, method string, params any) {
	m.mu.Lock()
	fn := m.notifyFn
	m.mu.Unlock()
	if fn == nil {
		return
	}
	raw, _ := json.Marshal(params)
	fn(ctx, protocol.Notification{
		JSONRPC: "2.0",
		Method:  method,
		Params:  raw,
	})
}

func (m *mockTransport) sendServerRequest(ctx context.Context, id any, method string, params any) (protocol.Response, error) {
	m.mu.Lock()
	fn := m.reqFn
	m.mu.Unlock()
	raw, _ := json.Marshal(params)
	return fn(ctx, protocol.Request{
		JSONRPC: "2.0",
		ID:      protocol.RequestID{Value: id},
		Method:  method,
		Params:  raw,
	})
}

func TestStorePersistenceAndDeduplication(t *testing.T) {
	tmp := t.TempDir()
	projDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	storePath := filepath.Join(tmp, "state", "agent_store.json")
	st, err := NewStore(storePath)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	p1, _, created1, err := st.AddProject("", projDir)
	if err != nil {
		t.Fatalf("AddProject 1: %v", err)
	}
	if !created1 || p1.Name != "repo" {
		t.Fatalf("unexpected project 1: created=%v proj=%+v", created1, p1)
	}

	// Same path should return existing project cleanly.
	p2, _, created2, err := st.AddProject("ignored", projDir)
	if err != nil || created2 || p2.ID != p1.ID {
		t.Fatalf("expected existing project, got p2=%+v created2=%v err=%v", p2, created2, err)
	}

	sess, _, err := st.CreateSession(p1.ID, "", "gpt-5.4", "medium")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	reloaded, err := NewStore(storePath)
	if err != nil {
		t.Fatalf("reload store: %v", err)
	}
	snap := reloaded.Snapshot()
	if len(snap.Projects) != 1 || len(snap.Sessions) != 1 || snap.Sessions[0].ID != sess.ID {
		t.Fatalf("unexpected reloaded snapshot: %+v", snap)
	}

	snap, err = reloaded.RemoveProject(p1.ID)
	if err != nil {
		t.Fatalf("RemoveProject: %v", err)
	}
	if len(snap.Projects) != 0 || len(snap.Sessions) != 0 {
		t.Fatalf("expected archived project & session excluded, got %+v", snap)
	}
}

func TestDeltaBatcherOrderingAndUTF8Chunking(t *testing.T) {
	var mu sync.Mutex
	var events []SessionEvent
	b := newDeltaBatcherWithConfig(25*time.Millisecond, 10, func(ev SessionEvent) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
	})
	defer b.Close()

	// Multi-byte UTF-8 text ("你好世界测试") exceeds 10 bytes and must split on rune boundaries.
	b.Add(SessionEvent{SessionID: "s1", TurnID: "t1", ItemID: "i1", Type: "agent_delta", Delta: "你好世界"})
	b.Add(SessionEvent{SessionID: "s1", TurnID: "t1", ItemID: "i1", Type: "agent_delta", Delta: "测试"})
	b.FlushItem("s1", "t1", "i1")

	mu.Lock()
	got := append([]SessionEvent(nil), events...)
	mu.Unlock()

	if len(got) < 2 {
		t.Fatalf("expected chunked events >= 2, got %+v", got)
	}
	var joined strings.Builder
	for idx, ev := range got {
		if !utf8.ValidString(ev.Delta) {
			t.Fatalf("chunk %d invalid UTF-8: %q", idx, ev.Delta)
		}
		if len(ev.Delta) > 10 {
			t.Fatalf("chunk %d exceeded maxBytes: %d", idx, len(ev.Delta))
		}
		if ev.ChunkIndex != idx || ev.ChunkTotal != len(got) {
			t.Fatalf("chunk %d metadata mismatch: %+v", idx, ev)
		}
		joined.WriteString(ev.Delta)
	}
	if joined.String() != "你好世界测试" {
		t.Fatalf("reconstructed delta=%q", joined.String())
	}
}

func TestResolveEnvironmentFallbackFindBinary(t *testing.T) {
	tmp := t.TempDir()
	binDir := filepath.Join(tmp, "shellbin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	fakeCodex := filepath.Join(binDir, "codex")
	if err := os.WriteFile(fakeCodex, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	gotBin, gotEnv, err := resolveEnvironmentWith(
		context.Background(),
		func(k string) string {
			if k == "SHELL" {
				return "/bin/zsh"
			}
			return "/usr/bin"
		},
		func() []string { return []string{"PATH=/usr/bin", "HOME=" + tmp} },
		func() (string, error) { return tmp, nil },
		func(context.Context, string) string { return binDir + ":/usr/local/bin" },
	)
	if err != nil {
		t.Fatalf("resolveEnvironmentWith: %v", err)
	}
	if gotBin != fakeCodex {
		t.Fatalf("codexPath=%q, want %q", gotBin, fakeCodex)
	}
	foundPath := false
	for _, kv := range gotEnv {
		if strings.HasPrefix(kv, "PATH=") && strings.Contains(kv, binDir) {
			foundPath = true
		}
	}
	if !foundPath {
		t.Fatalf("merged PATH missing shell bin in env: %v", gotEnv)
	}
}

func TestServiceMultiTurnStreamInterruptAndHydrate(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "workspace")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	tr := &mockTransport{}
	client := protocol.NewClient(tr, protocol.WithHandlerErrorCallback(func(method string, err error) {
		t.Errorf("protocol handler error %s: %v", method, err)
	}))
	proc := appserver.NewProcessFromClient(client)

	mockThreadWire := func(id string, turns []any) map[string]any {
		return map[string]any{
			"id":            id,
			"projectId":     nil,
			"sessionId":     "sess-wire-1",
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

	var (
		mu             sync.Mutex
		turnStarts     int
		interruptCalls int
		events         []SessionEvent
	)
	tr.onSend = func(ctx context.Context, req protocol.Request) (protocol.Response, error) {
		switch req.Method {
		case "account/read":
			b, err := json.Marshal(map[string]any{
				"requiresOpenaiAuth": false,
				"account": map[string]any{
					"type":     "chatgpt",
					"email":    "dev@example.com",
					"planType": "plus",
				},
			})
			if err != nil {
				return protocol.Response{}, err
			}
			return protocol.Response{ID: req.ID, Result: b}, nil
		case "model/list":
			b, err := json.Marshal(map[string]any{
				"data": []any{
					map[string]any{
						"id":                     "gpt-5.4",
						"model":                  "gpt-5.4",
						"displayName":            "GPT-5.4",
						"description":            "Flagship coding model",
						"hidden":                 false,
						"isDefault":              true,
						"defaultReasoningEffort": "medium",
						"supportedReasoningEfforts": []any{
							map[string]any{"reasoningEffort": "low", "description": "Low"},
							map[string]any{"reasoningEffort": "medium", "description": "Medium"},
							map[string]any{"reasoningEffort": "high", "description": "High"},
						},
					},
				},
			})
			if err != nil {
				return protocol.Response{}, err
			}
			return protocol.Response{ID: req.ID, Result: b}, nil
		case "thread/start":
			b, err := json.Marshal(map[string]any{
				"approvalPolicy":    "on-request",
				"approvalsReviewer": "user",
				"cwd":               repoDir,
				"model":             "gpt-5.4",
				"modelProvider":     "openai",
				"sandbox":           map[string]any{"type": "workspaceWrite"},
				"thread":            mockThreadWire("thr-1", []any{}),
			})
			if err != nil {
				return protocol.Response{}, err
			}
			return protocol.Response{ID: req.ID, Result: b}, nil
		case "turn/start":
			mu.Lock()
			turnStarts++
			turnNum := turnStarts
			mu.Unlock()
			turnID := "turn-1"
			if turnNum == 2 {
				turnID = "turn-2"
			}
			b, err := json.Marshal(map[string]any{
				"turn": map[string]any{"id": turnID, "status": "inProgress", "items": []any{}},
			})
			if err != nil {
				return protocol.Response{}, err
			}

			go func() {
				tr.emitNotify(context.Background(), "turn/started", map[string]any{
					"threadId": "thr-1",
					"turn":     map[string]any{"id": turnID, "status": "inProgress", "items": []any{}},
				})
				tr.emitNotify(context.Background(), "item/started", map[string]any{
					"threadId":    "thr-1",
					"turnId":      turnID,
					"startedAtMs": 1000,
					"item":        map[string]any{"type": "reasoning", "id": "rs-" + turnID},
				})
				tr.emitNotify(context.Background(), "item/reasoning/summaryTextDelta", map[string]any{
					"threadId":     "thr-1",
					"turnId":       turnID,
					"itemId":       "rs-" + turnID,
					"summaryIndex": 0,
					"delta":        "Thinking step",
				})
				tr.emitNotify(context.Background(), "item/completed", map[string]any{
					"threadId":      "thr-1",
					"turnId":        turnID,
					"completedAtMs": 1150,
					"item": map[string]any{
						"type":    "reasoning",
						"id":      "rs-" + turnID,
						"summary": []string{"Thinking step"},
					},
				})
				if turnNum == 1 {
					tr.emitNotify(context.Background(), "item/started", map[string]any{
						"threadId":    "thr-1",
						"turnId":      turnID,
						"startedAtMs": 1160,
						"item":        map[string]any{"type": "agentMessage", "id": "msg-1", "text": ""},
					})
					tr.emitNotify(context.Background(), "item/agentMessage/delta", map[string]any{
						"threadId": "thr-1",
						"turnId":   turnID,
						"itemId":   "msg-1",
						"delta":    "Hello ",
					})
					tr.emitNotify(context.Background(), "item/agentMessage/delta", map[string]any{
						"threadId": "thr-1",
						"turnId":   turnID,
						"itemId":   "msg-1",
						"delta":    "Kong!",
					})
					tr.emitNotify(context.Background(), "item/completed", map[string]any{
						"threadId":      "thr-1",
						"turnId":        turnID,
						"completedAtMs": 1420,
						"item":          map[string]any{"type": "agentMessage", "id": "msg-1", "text": "Hello Kong!"},
					})
					tr.emitNotify(context.Background(), "turn/completed", map[string]any{
						"threadId": "thr-1",
						"turn":     map[string]any{"id": turnID, "status": "completed", "durationMs": 420, "items": []any{}},
					})
				}
			}()

			return protocol.Response{ID: req.ID, Result: b}, nil
		case "turn/interrupt":
			mu.Lock()
			interruptCalls++
			mu.Unlock()
			go tr.emitNotify(context.Background(), "turn/completed", map[string]any{
				"threadId": "thr-1",
				"turn":     map[string]any{"id": "turn-2", "status": "interrupted", "durationMs": 150, "items": []any{}},
			})
			return protocol.Response{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
		case "thread/read":
			b, err := json.Marshal(map[string]any{
				"thread": mockThreadWire("thr-1", []any{
					map[string]any{
						"id":     "turn-1",
						"status": "completed",
						"items": []any{
							map[string]any{
								"type":    "userMessage",
								"id":      "u-1",
								"content": []any{map[string]any{"type": "text", "text": "hi"}},
							},
							map[string]any{
								"type": "agentMessage",
								"id":   "msg-1",
								"text": "Hello Kong!",
							},
						},
					},
				}),
			})
			if err != nil {
				return protocol.Response{}, err
			}
			return protocol.Response{ID: req.ID, Result: b}, nil
		default:
			return protocol.Response{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
		}
	}

	svc, err := New(Options{
		StateDir: filepath.Join(tmp, "state"),
		OnSessionEvent: func(ev SessionEvent) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
		},
		ProcessFactory: func(context.Context) (*appserver.Process, string, error) {
			return proc, "/opt/homebrew/bin/codex", nil
		},
	})
	if err != nil {
		t.Fatalf("New service: %v", err)
	}
	defer svc.Close()

	status := svc.Status(context.Background())
	if !status.Running || !status.Account.SignedIn || status.Account.AccountLabel != "dev@example.com" || len(status.Models) != 1 {
		t.Fatalf("unexpected daemon status: %+v", status)
	}

	proj, _, err := svc.AddProject("Kong", repoDir)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "", "gpt-5.4", "medium")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	updated, turnID, err := svc.StartTurn(context.Background(), sess.ID, "hi codex", "gpt-5.4", "medium")
	if err != nil {
		t.Fatalf("StartTurn 1: %v", err)
	}
	if updated.ActiveNativeThreadID() != "thr-1" || turnID != "turn-1" || updated.Title != "hi codex" {
		t.Fatalf("unexpected StartTurn 1 result: %+v turn=%q", updated, turnID)
	}

	// Wait for turn-1 completion event and verify delta precedes item_completed!
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		done := false
		for _, ev := range events {
			if ev.Type == "turn_completed" && ev.TurnID == "turn-1" {
				done = true
				break
			}
		}
		mu.Unlock()
		if done {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	mu.Lock()
	deltaIdx, completedIdx := -1, -1
	for i, ev := range events {
		if ev.TurnID == "turn-1" && ev.Type == "agent_delta" {
			deltaIdx = i
		}
		if ev.TurnID == "turn-1" && ev.Type == "item_completed" && ev.ItemID == "msg-1" {
			completedIdx = i
		}
	}
	mu.Unlock()
	if deltaIdx < 0 || completedIdx < 0 || deltaIdx >= completedIdx {
		t.Fatalf("expected agent_delta (%d) before item_completed (%d); events=%+v", deltaIdx, completedIdx, events)
	}

	// Turn 2 -> interactive approval decline -> Interrupt
	_, turn2, err := svc.StartTurn(context.Background(), sess.ID, "second turn", "", "")
	if err != nil || turn2 != "turn-2" {
		t.Fatalf("StartTurn 2 failed: turn=%q err=%v", turn2, err)
	}

	type approvalOutcome struct {
		resp protocol.Response
		err  error
	}
	appCh := make(chan approvalOutcome, 1)
	go func() {
		r, rErr := tr.sendServerRequest(context.Background(), 99, "item/commandExecution/requestApproval", protocol.CommandExecutionRequestApprovalParams{
			ThreadID: "thr-1",
			TurnID:   "turn-2",
			ItemID:   "cmd-1",
		})
		appCh <- approvalOutcome{resp: r, err: rErr}
	}()

	var pendingID string
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		reqs := svc.PendingRequests(sess.ID)
		if len(reqs) > 0 {
			pendingID = reqs[0].ID
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if pendingID == "" {
		t.Fatalf("timed out waiting for pending approval request")
	}
	if err := svc.RespondRequest(context.Background(), sess.ID, pendingID, RequestDecision{
		Action:             "decline",
		HandlerAttribution: "user",
	}); err != nil {
		t.Fatalf("RespondRequest: %v", err)
	}
	appRes := <-appCh
	if appRes.err != nil {
		t.Fatalf("approval handler error: %v", appRes.err)
	}
	var dec protocol.CommandExecutionRequestApprovalResponse
	if err := json.Unmarshal(appRes.resp.Result, &dec); err != nil {
		t.Fatalf("decode approval response: %v", err)
	}
	if dec.Decision.Value != protocol.CommandExecutionApprovalDecisionDecline {
		t.Fatalf("unexpected approval decision: %v", dec.Decision.Value)
	}

	if err := svc.InterruptTurn(context.Background(), sess.ID); err != nil {
		t.Fatalf("InterruptTurn: %v", err)
	}
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		interrupted := false
		for _, ev := range events {
			if ev.Type == "turn_completed" && ev.TurnID == "turn-2" && ev.Status == "interrupted" {
				interrupted = true
				break
			}
		}
		mu.Unlock()
		if interrupted {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	ic := interruptCalls
	mu.Unlock()
	if ic != 1 {
		t.Fatalf("interruptCalls=%d, want 1", ic)
	}

	hyd, err := svc.HydrateSession(context.Background(), sess.ID)
	if err != nil {
		t.Fatalf("HydrateSession: %v", err)
	}
	if len(hyd.Turns) != 1 || len(hyd.Turns[0].Items) != 2 || hyd.Turns[0].Items[1].Text != "Hello Kong!" {
		t.Fatalf("unexpected hydrated turns: %+v", hyd)
	}
}

func TestUnwrapShellCommand(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{`/bin/zsh -lc 'cat go.mod'`, `cat go.mod`},
		{`/bin/zsh -lc pwd`, `pwd`},
		{`'/bin/zsh' -lc pwd`, `pwd`},
		{`/bin/bash -c ./script/check.sh`, `./script/check.sh`},
		{`/usr/bin/env zsh -lc 'git status'`, `git status`},
		{`/bin/zsh -l -c pwd`, `pwd`},
		{`/bin/zsh -lc 'echo $1' _ foo`, `/bin/zsh -lc 'echo $1' _ foo`},
		{`bash -lc "rg -n 'foo' ."`, `rg -n 'foo' .`},
		{`/bin/sh -c 'echo '\''hi'\'''`, `echo 'hi'`},
		{`/bin/zsh -lc "echo \"quoted\" && ls"`, `echo "quoted" && ls`},
		{`go test ./...`, `go test ./...`},
		{`/bin/zsh -lc 'echo line1
echo line2'`, "echo line1\necho line2"},
		{"/bin/zsh -lc \"keel-browser nodejs <<'JS'\n\"'console.log(`${url}`);'\"\nJS\"", "keel-browser nodejs <<'JS'\nconsole.log(`${url}`);\nJS"},
	}
	for _, tc := range cases {
		if got := unwrapShellCommand(tc.in); got != tc.want {
			t.Fatalf("unwrapShellCommand(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	if got := unwrapShellArgv([]string{"/bin/zsh", "-lc", "git status --short"}); got != "git status --short" {
		t.Fatalf("unwrapShellArgv = %q, want %q", got, "git status --short")
	}
	if got := unwrapShellArgv([]string{"/bin/zsh", "-lc", "pwd"}); got != "pwd" {
		t.Fatalf("unwrapShellArgv bareword = %q, want %q", got, "pwd")
	}
}

// settleCodexServiceState lets background title and suggestion samples finish
// their final store write before t.TempDir removes the state directory. Close
// cancels and waits for sample RPCs, but a sample that has already claimed its
// slot can still be persisting its result when Close returns.
func settleAgentServiceState(t *testing.T) {
	t.Helper()
	t.Cleanup(func() { time.Sleep(150 * time.Millisecond) })
}

func TestServiceToolItemsCommentarySummaryAndHydrate(t *testing.T) {
	tmp := t.TempDir()
	settleAgentServiceState(t)
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	tr := &mockTransport{}
	client := protocol.NewClient(tr, protocol.WithHandlerErrorCallback(func(method string, err error) {
		t.Errorf("protocol handler error %s: %v", method, err)
	}))
	proc := appserver.NewProcessFromClient(client)
	mockThreadWire := func(id string, turns []any) map[string]any {
		return map[string]any{
			"id":            id,
			"projectId":     nil,
			"sessionId":     "sess-wire-tools",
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
	var (
		mu            sync.Mutex
		events        []SessionEvent
		turnStartBody map[string]any
	)

	tr.onSend = func(ctx context.Context, req protocol.Request) (protocol.Response, error) {
		switch req.Method {
		case "thread/start":
			b, _ := json.Marshal(map[string]any{
				"approvalPolicy":    "on-request",
				"approvalsReviewer": "user",
				"cwd":               repoDir,
				"model":             "gpt-5.4",
				"modelProvider":     "openai",
				"sandbox":           map[string]any{"type": "workspaceWrite"},
				"thread":            mockThreadWire("thr-tools", []any{}),
			})
			return protocol.Response{ID: req.ID, Result: b}, nil
		case "turn/start":
			raw, _ := json.Marshal(req.Params)
			var decoded map[string]any
			_ = json.Unmarshal(raw, &decoded)
			mu.Lock()
			turnStartBody = decoded
			mu.Unlock()

			b, _ := json.Marshal(map[string]any{
				"turn": map[string]any{"id": "turn-tools-1", "status": "inProgress", "items": []any{}},
			})
			go func() {
				tr.emitNotify(context.Background(), "turn/started", map[string]any{
					"threadId": "thr-tools",
					"turn":     map[string]any{"id": "turn-tools-1", "status": "inProgress", "items": []any{}},
				})
				// 1. Interim commentary phase item
				tr.emitNotify(context.Background(), "item/started", map[string]any{
					"threadId":    "thr-tools",
					"turnId":      "turn-tools-1",
					"startedAtMs": 100,
					"item":        map[string]any{"type": "agentMessage", "id": "msg-commentary", "text": "", "phase": "commentary"},
				})
				tr.emitNotify(context.Background(), "item/agentMessage/delta", map[string]any{
					"threadId": "thr-tools",
					"turnId":   "turn-tools-1",
					"itemId":   "msg-commentary",
					"delta":    "Checking go.mod first.",
				})
				tr.emitNotify(context.Background(), "item/completed", map[string]any{
					"threadId":      "thr-tools",
					"turnId":        "turn-tools-1",
					"completedAtMs": 300,
					"item":          map[string]any{"type": "agentMessage", "id": "msg-commentary", "text": "Checking go.mod first.", "phase": "commentary", "startedAtMs": 100, "completedAtMs": 300},
				})
				// 2. CommandExecution (Read + streaming output)
				tr.emitNotify(context.Background(), "item/started", map[string]any{
					"threadId":    "thr-tools",
					"turnId":      "turn-tools-1",
					"startedAtMs": 310,
					"item": map[string]any{
						"type":    "commandExecution",
						"id":      "cmd-1",
						"command": "/bin/zsh -lc 'cat go.mod'",
						"cwd":     repoDir,
						"status":  "inProgress",
						"commandActions": []any{
							map[string]any{"type": "read", "command": "cat go.mod", "name": "go.mod", "path": filepath.Join(repoDir, "go.mod")},
						},
					},
				})
				tr.emitNotify(context.Background(), "item/commandExecution/outputDelta", map[string]any{
					"threadId": "thr-tools",
					"turnId":   "turn-tools-1",
					"itemId":   "cmd-1",
					"delta":    "module kong\n",
				})
				tr.emitNotify(context.Background(), "item/completed", map[string]any{
					"threadId":      "thr-tools",
					"turnId":        "turn-tools-1",
					"completedAtMs": 1160,
					"item": map[string]any{
						"type":             "commandExecution",
						"id":               "cmd-1",
						"command":          "/bin/zsh -lc 'cat go.mod'",
						"cwd":              repoDir,
						"status":           "completed",
						"aggregatedOutput": "module kong\ngo 1.27.3\n",
						"exitCode":         0,
						"durationMs":       850,
						"commandActions": []any{
							map[string]any{"type": "read", "command": "cat go.mod", "name": "go.mod", "path": filepath.Join(repoDir, "go.mod")},
						},
					},
				})
				// 3. FileChange (+2 -1 diff + streaming delta)
				tr.emitNotify(context.Background(), "item/started", map[string]any{
					"threadId":    "thr-tools",
					"turnId":      "turn-tools-1",
					"startedAtMs": 1200,
					"item": map[string]any{
						"type":    "fileChange",
						"id":      "fc-1",
						"status":  "inProgress",
						"changes": []any{map[string]any{"path": filepath.Join(repoDir, "main.go"), "diff": "", "kind": map[string]any{"type": "update"}}},
					},
				})
				tr.emitNotify(context.Background(), "item/fileChange/patchUpdated", map[string]any{
					"threadId": "thr-tools",
					"turnId":   "turn-tools-1",
					"itemId":   "fc-1",
					"changes": []any{
						map[string]any{
							"path": filepath.Join(repoDir, "main.go"),
							"diff": "--- a/main.go\n+++ b/main.go\n@@ -1,2 +1,3 @@\n-old()\n+newA()\n+newB()\n",
							"kind": map[string]any{"type": "update"},
						},
					},
				})
				tr.emitNotify(context.Background(), "item/completed", map[string]any{
					"threadId":      "thr-tools",
					"turnId":        "turn-tools-1",
					"completedAtMs": 1700,
					"item": map[string]any{
						"type":          "fileChange",
						"id":            "fc-1",
						"status":        "completed",
						"startedAtMs":   1200,
						"completedAtMs": 1700,
						"changes": []any{map[string]any{
							"path": filepath.Join(repoDir, "main.go"),
							"diff": "--- a/main.go\n+++ b/main.go\n@@ -1,2 +1,3 @@\n-old()\n+newA()\n+newB()\n",
							"kind": map[string]any{"type": "update"},
						}},
					},
				})
				// 4. MCP tool call + progress
				tr.emitNotify(context.Background(), "item/started", map[string]any{
					"threadId":    "thr-tools",
					"turnId":      "turn-tools-1",
					"startedAtMs": 1710,
					"item": map[string]any{
						"type":      "mcpToolCall",
						"id":        "mcp-1",
						"server":    "docs",
						"tool":      "lookup",
						"status":    "inProgress",
						"arguments": map[string]any{"q": "mygo"},
					},
				})
				tr.emitNotify(context.Background(), "item/mcpToolCall/progress", map[string]any{
					"threadId": "thr-tools",
					"turnId":   "turn-tools-1",
					"itemId":   "mcp-1",
					"message":  "Fetching API index",
				})
				tr.emitNotify(context.Background(), "item/completed", map[string]any{
					"threadId":      "thr-tools",
					"turnId":        "turn-tools-1",
					"completedAtMs": 2130,
					"item": map[string]any{
						"type":       "mcpToolCall",
						"id":         "mcp-1",
						"server":     "docs",
						"tool":       "lookup",
						"status":     "completed",
						"arguments":  map[string]any{"q": "mygo"},
						"durationMs": 420,
						"result":     map[string]any{"content": []any{map[string]any{"type": "text", "text": "Matched UI docs"}}},
					},
				})
				// 5. WebSearch, Plan, Compaction, and final_answer
				tr.emitNotify(context.Background(), "item/completed", map[string]any{
					"threadId":      "thr-tools",
					"turnId":        "turn-tools-1",
					"completedAtMs": 2200,
					"item":          map[string]any{"type": "webSearch", "id": "ws-1", "query": "golang 1.27"},
				})
				tr.emitNotify(context.Background(), "item/completed", map[string]any{
					"threadId":      "thr-tools",
					"turnId":        "turn-tools-1",
					"completedAtMs": 2250,
					"item":          map[string]any{"type": "plan", "id": "pl-1", "text": "1. Read files\n2. Summarize"},
				})
				tr.emitNotify(context.Background(), "item/completed", map[string]any{
					"threadId":      "thr-tools",
					"turnId":        "turn-tools-1",
					"completedAtMs": 2300,
					"item":          map[string]any{"type": "contextCompaction", "id": "cmp-1"},
				})
				tr.emitNotify(context.Background(), "item/completed", map[string]any{
					"threadId":      "thr-tools",
					"turnId":        "turn-tools-1",
					"completedAtMs": 2600,
					"item":          map[string]any{"type": "agentMessage", "id": "msg-final", "text": "Done.", "phase": "final_answer", "startedAtMs": 2000, "completedAtMs": 2600},
				})
				tr.emitNotify(context.Background(), "turn/completed", map[string]any{
					"threadId": "thr-tools",
					"turn":     map[string]any{"id": "turn-tools-1", "status": "completed", "durationMs": 2500, "items": []any{}},
				})
			}()
			return protocol.Response{ID: req.ID, Result: b}, nil
		case "thread/read":
			b, _ := json.Marshal(map[string]any{
				"thread": mockThreadWire("thr-tools", []any{
					map[string]any{
						"id":         "turn-tools-1",
						"status":     "completed",
						"durationMs": 2500,
						"items": []any{
							map[string]any{"type": "userMessage", "id": "u-1", "content": []any{map[string]any{"type": "text", "text": "check repo"}}},
							map[string]any{"type": "agentMessage", "id": "msg-commentary", "text": "Checking go.mod first.", "phase": "commentary"},
							map[string]any{
								"type":             "commandExecution",
								"id":               "cmd-1",
								"command":          "/bin/zsh -lc 'rg -n svc .'",
								"cwd":              repoDir,
								"status":           "completed",
								"aggregatedOutput": "service.go:1",
								"exitCode":         0,
								"durationMs":       310,
								"commandActions":   []any{map[string]any{"type": "search", "command": "rg -n svc .", "query": "svc", "path": repoDir}},
							},
							map[string]any{
								"type":   "fileChange",
								"id":     "fc-1",
								"status": "completed",
								"changes": []any{map[string]any{
									"path": filepath.Join(repoDir, "main.go"),
									"diff": "--- a/main.go\n+++ b/main.go\n-old()\n+newA()\n+newB()\n",
									"kind": map[string]any{"type": "update"},
								}},
							},
							map[string]any{"type": "webSearch", "id": "ws-1", "query": "golang 1.27"},
							map[string]any{"type": "plan", "id": "pl-1", "text": "Plan step"},
							map[string]any{"type": "contextCompaction", "id": "cmp-1"},
							map[string]any{"type": "agentMessage", "id": "msg-final", "text": "Done.", "phase": "final_answer"},
						},
					},
				}),
			})
			return protocol.Response{ID: req.ID, Result: b}, nil
		default:
			return protocol.Response{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
		}
	}

	svc, err := New(Options{
		StateDir: filepath.Join(tmp, "state"),
		OnSessionEvent: func(ev SessionEvent) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
		},
		ProcessFactory: func(context.Context) (*appserver.Process, string, error) {
			return proc, "/opt/homebrew/bin/codex", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	proj, _, err := svc.AddProject("Tools", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.StartTurn(context.Background(), sess.ID, "check repo", "gpt-5.4", "medium"); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		done := false
		for _, ev := range events {
			if ev.Type == "turn_completed" && ev.TurnID == "turn-tools-1" {
				done = true
				break
			}
		}
		mu.Unlock()
		if done {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	mu.Lock()
	summaryVal := turnStartBody["summary"]
	evCopy := append([]SessionEvent(nil), events...)
	mu.Unlock()

	if summaryVal != "auto" {
		t.Fatalf("expected turn/start summary=auto, got %v (body=%+v)", summaryVal, turnStartBody)
	}
	var sawCommentary, sawCmdDelta, sawFcUpdated, sawMcpProgress, sawMcpArgs, sawFinal bool
	for _, ev := range evCopy {
		switch {
		case ev.Type == "item_completed" && ev.ItemID == "msg-commentary" && ev.Status == "commentary" && ev.Phase == "commentary":
			sawCommentary = true
		case ev.Type == "command_output_delta" && ev.ItemID == "cmd-1" && strings.Contains(ev.Delta, "module kong"):
			sawCmdDelta = true
		case ev.Type == "file_change_updated" && ev.ItemID == "fc-1" && ev.Item != nil && len(ev.Item.Changes) == 1 && ev.Item.Changes[0].Additions == 2 && ev.Item.Changes[0].Deletions == 1:
			sawFcUpdated = true
		case ev.Type == "mcp_progress" && ev.ItemID == "mcp-1" && ev.Text == "Fetching API index":
			sawMcpProgress = true
		case ev.Type == "item_completed" && ev.ItemID == "mcp-1" && ev.Item != nil && strings.Contains(ev.Item.Query, `"q":"mygo"`) && strings.Contains(ev.Item.Text, "Matched UI docs"):
			sawMcpArgs = true
		case ev.Type == "item_completed" && ev.ItemID == "msg-final" && ev.Status == "assistant" && ev.Phase == "final_answer":
			sawFinal = true
		}
	}
	if !sawCommentary || !sawCmdDelta || !sawFcUpdated || !sawMcpProgress || !sawMcpArgs || !sawFinal {
		t.Fatalf("missing expected streamed events commentary=%v cmdDelta=%v fcUpdated=%v mcp=%v mcpArgs=%v final=%v",
			sawCommentary, sawCmdDelta, sawFcUpdated, sawMcpProgress, sawMcpArgs, sawFinal)
	}

	hyd, err := svc.HydrateSession(context.Background(), sess.ID)
	if err != nil {
		t.Fatalf("HydrateSession: %v", err)
	}
	if len(hyd.Turns) != 1 || len(hyd.Turns[0].Items) != 8 {
		t.Fatalf("expected 8 hydrated items, got %+v", hyd.Turns)
	}
	items := hyd.Turns[0].Items
	if items[1].Kind != "commentary" || items[1].Phase != "commentary" {
		t.Fatalf("expected item[1] commentary, got %+v", items[1])
	}
	if items[2].Kind != "command" || items[2].Command != "rg -n svc ." || len(items[2].Actions) != 1 || items[2].Actions[0].Kind != "search" {
		t.Fatalf("unexpected hydrated command item: %+v", items[2])
	}
	if items[3].Kind != "file_change" || len(items[3].Changes) != 1 || items[3].Changes[0].Additions != 2 || items[3].Changes[0].Deletions != 1 {
		t.Fatalf("unexpected hydrated fileChange item: %+v", items[3])
	}
	if items[4].Kind != "web_search" || items[4].Query != "golang 1.27" || items[5].Kind != "plan" || items[6].Kind != "compaction" || items[7].Kind != "assistant" {
		t.Fatalf("unexpected remaining hydrated items: %+v", items[4:])
	}
}

func TestConvertThreadItemEnrichedToolMetadata(t *testing.T) {
	ns := "git"
	model := "gpt-5.4"
	prompt := "Review auth changes"
	agentMsg := "Reviewed 2 files cleanly"
	success := true
	results := []json.RawMessage{
		json.RawMessage(`{"title":"MyGo UI Docs","url":"https://example.com/mygo","snippet":"Layout primitives overview"}`),
	}

	mcpItem, ok := convertThreadItem(&protocol.McpToolCallThreadItem{
		ID:        "mcp-arg-test",
		Server:    "docs",
		Tool:      "search",
		Status:    protocol.McpToolCallStatusCompleted,
		Arguments: map[string]any{"query": "uiPalette", "limit": 10},
		Result:    &protocol.McpToolCallResult{StructuredContent: map[string]any{"hits": 3}},
	})
	if !ok || !strings.Contains(mcpItem.Query, `"query":"uiPalette"`) || !strings.Contains(mcpItem.Text, `"hits":3`) {
		t.Fatalf("unexpected MCP item conversion: %+v", mcpItem)
	}

	dynItem, ok := convertThreadItem(&protocol.DynamicToolCallThreadItem{
		ID:        "dyn-1",
		Namespace: &ns,
		Tool:      "status",
		Status:    protocol.DynamicToolCallStatusCompleted,
		Arguments: map[string]any{"short": true},
		Success:   &success,
		ContentItems: []protocol.DynamicToolCallOutputContentItemWrapper{
			{Value: &protocol.InputTextDynamicToolCallOutputContentItem{Text: "On branch main"}},
		},
	})
	if !ok || dynItem.ToolServer != "git" || !strings.Contains(dynItem.Query, `"short":true`) || dynItem.Text != "On branch main" {
		t.Fatalf("unexpected dynamic tool conversion: %+v", dynItem)
	}

	wsItem, ok := convertThreadItem(&protocol.WebSearchThreadItem{
		ID:      "ws-res",
		Query:   "mygo layout",
		Results: &results,
	})
	if !ok || !strings.Contains(wsItem.Output, "MyGo UI Docs — https://example.com/mygo") || !strings.Contains(wsItem.Output, "Layout primitives overview") {
		t.Fatalf("unexpected web search conversion: %+v", wsItem)
	}

	openURL := "https://example.com/article"
	richResults := []json.RawMessage{
		json.RawMessage(`{"name":"Daily Brief","link":"https://example.com/brief","description":"### Summary\r\n> Source: CCTV\n- Point A"}`),
		json.RawMessage(`"Plain quoted summary\nwith second line"`),
	}
	wsRich, ok := convertThreadItem(&protocol.WebSearchThreadItem{
		ID:      "ws-rich",
		Query:   "daily brief",
		Action:  &protocol.WebSearchActionWrapper{Value: &protocol.OpenPageWebSearchAction{URL: &openURL}},
		Results: &richResults,
	})
	if !ok ||
		!strings.Contains(wsRich.Output, "https://example.com/article") ||
		!strings.Contains(wsRich.Output, "Daily Brief — https://example.com/brief") ||
		!strings.Contains(wsRich.Output, "  ### Summary") ||
		!strings.Contains(wsRich.Output, "  > Source: CCTV") ||
		!strings.Contains(wsRich.Output, "  - Point A") ||
		!strings.Contains(wsRich.Output, "Plain quoted summary\nwith second line") {
		t.Fatalf("unexpected rich web search conversion: %+v", wsRich)
	}

	collabItem, ok := convertThreadItem(&protocol.CollabAgentToolCallThreadItem{
		ID:     "collab-1",
		Tool:   protocol.CollabAgentToolSpawnAgent,
		Status: protocol.CollabAgentToolCallStatusCompleted,
		Model:  &model,
		Prompt: &prompt,
		AgentsStates: map[string]protocol.CollabAgentState{
			"reviewer": {Status: protocol.CollabAgentStatusCompleted, Message: &agentMsg},
		},
	})
	if !ok || collabItem.Query != "gpt-5.4" || collabItem.Text != "Review auth changes" || !strings.Contains(collabItem.Output, "reviewer: completed — Reviewed 2 files cleanly") {
		t.Fatalf("unexpected collab conversion: %+v", collabItem)
	}
}

func TestSandboxModePersistenceAndProtocolMapping(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	var (
		mu              sync.Mutex
		notifyWG        sync.WaitGroup
		threadStartBody map[string]any
		turnStartBodies []map[string]any
	)
	mockThreadWire := func(id string, turns []any) map[string]any {
		return map[string]any{
			"id":            id,
			"projectId":     nil,
			"sessionId":     "sess-sb-1",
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
	tr := &mockTransport{}
	tr.onSend = func(ctx context.Context, req protocol.Request) (protocol.Response, error) {
		switch req.Method {
		case "thread/start":
			var raw map[string]any
			_ = json.Unmarshal(req.Params, &raw)
			mu.Lock()
			threadStartBody = raw
			mu.Unlock()
			b, _ := json.Marshal(map[string]any{
				"approvalPolicy":    "never",
				"approvalsReviewer": "user",
				"cwd":               repoDir,
				"model":             "gpt-5.4",
				"modelProvider":     "openai",
				"sandbox":           map[string]any{"type": "dangerFullAccess"},
				"thread":            mockThreadWire("thr-sb", []any{}),
			})
			return protocol.Response{ID: req.ID, Result: b}, nil
		case "turn/start":
			var raw map[string]any
			_ = json.Unmarshal(req.Params, &raw)
			mu.Lock()
			turnStartBodies = append(turnStartBodies, raw)
			turnIdx := len(turnStartBodies)
			mu.Unlock()
			turnID := fmt.Sprintf("turn-sb-%d", turnIdx)
			b, _ := json.Marshal(map[string]any{
				"turn": map[string]any{"id": turnID, "status": "inProgress", "items": []any{}},
			})
			notifyWG.Add(1)
			go func(tid string) {
				defer notifyWG.Done()
				tr.emitNotify(context.Background(), "turn/completed", map[string]any{
					"threadId": "thr-sb",
					"turn":     map[string]any{"id": tid, "status": "completed", "durationMs": 50, "items": []any{}},
				})
			}(turnID)
			return protocol.Response{ID: req.ID, Result: b}, nil
		default:
			return protocol.Response{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
		}
	}

	client := protocol.NewClient(tr)
	proc := appserver.NewProcessFromClient(client)
	svc, err := New(Options{
		StateDir: filepath.Join(tmp, "state"),
		ProcessFactory: func(context.Context) (*appserver.Process, string, error) {
			return proc, "/opt/homebrew/bin/codex", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	proj, _, err := svc.AddProject("SandboxRepo", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "SB Talk", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	if sess.RuntimeMode != RuntimeModeFullAccess {
		t.Fatalf("expected initial runtime_mode=%q, got %q", RuntimeModeFullAccess, sess.RuntimeMode)
	}

	if _, _, err := svc.StartTurn(context.Background(), sess.ID, "full access turn", "", ""); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.StartTurnWithSandbox(context.Background(), sess.ID, "read only turn", "", "", RuntimeModeReadOnly); err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	tsBody := threadStartBody
	turnBodies := append([]map[string]any(nil), turnStartBodies...)
	mu.Unlock()

	if got := tsBody["sandbox"]; got != "danger-full-access" {
		t.Fatalf("expected thread/start sandbox=danger-full-access, got %v (body=%+v)", got, tsBody)
	}
	if got := tsBody["approvalPolicy"]; got != "never" {
		t.Fatalf("expected thread/start approvalPolicy=never, got %v (body=%+v)", got, tsBody)
	}
	if len(turnBodies) != 2 {
		t.Fatalf("expected 2 turn/start calls, got %d", len(turnBodies))
	}
	sp0, _ := turnBodies[0]["sandboxPolicy"].(map[string]any)
	sp1, _ := turnBodies[1]["sandboxPolicy"].(map[string]any)
	if sp0["type"] != "dangerFullAccess" || turnBodies[0]["approvalPolicy"] != "never" {
		t.Fatalf("unexpected turn 1 sandboxPolicy/approvalPolicy: %+v", turnBodies[0])
	}
	if sp1["type"] != "readOnly" || turnBodies[1]["approvalPolicy"] != "on-request" {
		t.Fatalf("unexpected turn 2 sandboxPolicy/approvalPolicy: %+v", turnBodies[1])
	}

	notifyWG.Wait()
	_ = svc.Close()

	// Re-open Store from disk to verify runtime_mode persisted across restarts.
	svc2, err := New(Options{StateDir: filepath.Join(tmp, "state")})
	if err != nil {
		t.Fatal(err)
	}
	defer svc2.Close()
	persisted, _, ok := svc2.store.FindSession(sess.ID)
	if !ok || persisted.RuntimeMode != RuntimeModeReadOnly {
		t.Fatalf("expected persisted runtime_mode=%q, got ok=%v sess=%+v", RuntimeModeReadOnly, ok, persisted)
	}
}

func TestStorePinningAndFractionalReorder(t *testing.T) {
	tmp := t.TempDir()
	projADir := filepath.Join(tmp, "alpha")
	projBDir := filepath.Join(tmp, "beta")
	if err := os.MkdirAll(projADir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(projBDir, 0o755); err != nil {
		t.Fatal(err)
	}

	nowTick := int64(1000)
	stateDir := filepath.Join(tmp, "state")
	svc, err := New(Options{StateDir: stateDir})
	if err != nil {
		t.Fatal(err)
	}
	svc.store.now = func() time.Time {
		nowTick += 10
		return time.UnixMilli(nowTick)
	}
	defer svc.Close()

	pA, _, err := svc.AddProject("Alpha", projADir)
	if err != nil {
		t.Fatal(err)
	}
	pB, snap, err := svc.AddProject("Beta", projBDir)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Projects[0].ID != pA.ID || snap.Projects[1].ID != pB.ID {
		t.Fatalf("expected unpinned projects in creation order, got %+v", snap.Projects)
	}

	// Pinning Beta moves Beta ahead of Alpha.
	if _, snap, err = svc.SetProjectPinned(pB.ID, true); err != nil {
		t.Fatal(err)
	}
	if snap.Projects[0].ID != pB.ID || snap.Projects[0].PinnedAt == nil {
		t.Fatalf("expected pinned project Beta first, got %+v", snap.Projects)
	}
	if _, snap, err = svc.SetProjectPinned(pB.ID, false); err != nil {
		t.Fatal(err)
	}
	if snap.Projects[0].ID != pA.ID || snap.Projects[1].PinnedAt != nil {
		t.Fatalf("expected unpinned project Beta restored after Alpha, got %+v", snap.Projects)
	}

	// Pin 3 sessions and verify fractional PinOrderKey ordering & MovePinnedSession up/down.
	s1, _, err := svc.CreateSession(pA.ID, "S1", "", "")
	if err != nil {
		t.Fatal(err)
	}
	s2, _, err := svc.CreateSession(pA.ID, "S2", "", "")
	if err != nil {
		t.Fatal(err)
	}
	s3, _, err := svc.CreateSession(pB.ID, "S3", "", "")
	if err != nil {
		t.Fatal(err)
	}

	if _, _, err = svc.SetSessionPinned(s1.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, _, err = svc.SetSessionPinned(s2.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, snap, err = svc.SetSessionPinned(s3.ID, true); err != nil {
		t.Fatal(err)
	}
	pinnedIDs := func(s IndexSnapshot) []string {
		var onlyPinned []Session
		for _, item := range s.Sessions {
			if item.PinnedAt != nil {
				onlyPinned = append(onlyPinned, item)
			}
		}
		sorted := SortPinnedSessions(onlyPinned)
		ids := make([]string, len(sorted))
		for i, item := range sorted {
			ids[i] = item.ID
		}
		return ids
	}
	if got := pinnedIDs(snap); strings.Join(got, ",") != s1.ID+","+s2.ID+","+s3.ID {
		t.Fatalf("initial pinned order=%v, want [%s %s %s]", got, s1.ID, s2.ID, s3.ID)
	}

	// Move S3 up twice -> S3 becomes first.
	if _, snap, err = svc.MovePinnedSession(s3.ID, -1); err != nil {
		t.Fatal(err)
	}
	if got := pinnedIDs(snap); strings.Join(got, ",") != s1.ID+","+s3.ID+","+s2.ID {
		t.Fatalf("after 1st move up=%v", got)
	}
	if _, snap, err = svc.MovePinnedSession(s3.ID, -1); err != nil {
		t.Fatal(err)
	}
	if got := pinnedIDs(snap); strings.Join(got, ",") != s3.ID+","+s1.ID+","+s2.ID {
		t.Fatalf("after 2nd move up=%v", got)
	}

	// Re-pinning Beta and reloading from disk must preserve both project pin and session pin order.
	if _, _, err = svc.SetProjectPinned(pB.ID, true); err != nil {
		t.Fatal(err)
	}
	svc2, err := New(Options{StateDir: stateDir})
	if err != nil {
		t.Fatal(err)
	}
	defer svc2.Close()
	snap2 := svc2.Index()
	if snap2.Projects[0].ID != pB.ID || snap2.Projects[0].PinnedAt == nil {
		t.Fatalf("reloaded pinned project lost: %+v", snap2.Projects)
	}
	if got := pinnedIDs(snap2); strings.Join(got, ",") != s3.ID+","+s1.ID+","+s2.ID {
		t.Fatalf("reloaded pinned session order=%v", got)
	}

	// Archiving s3 clears its pin state.
	if snap, err = svc2.ArchiveSession(context.Background(), s3.ID); err != nil {
		t.Fatal(err)
	}
	if got := pinnedIDs(snap); strings.Join(got, ",") != s1.ID+","+s2.ID {
		t.Fatalf("after archive pinned order=%v", got)
	}
}

func TestServiceSetSessionSettledAndAutoReopen(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	mockThreadWire := func(id string, turns []any) map[string]any {
		return map[string]any{
			"id":            id,
			"projectId":     nil,
			"sessionId":     "sess-settle-1",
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
	tr := &mockTransport{}
	tr.onSend = func(ctx context.Context, req protocol.Request) (protocol.Response, error) {
		switch req.Method {
		case "thread/start":
			b, _ := json.Marshal(map[string]any{
				"approvalPolicy":    "on-request",
				"approvalsReviewer": "user",
				"cwd":               repoDir,
				"model":             "gpt-5.4",
				"modelProvider":     "openai",
				"sandbox":           map[string]any{"type": "workspaceWrite"},
				"thread":            mockThreadWire("thr-settle", []any{}),
			})
			return protocol.Response{ID: req.ID, Result: b}, nil
		case "turn/start":
			b, _ := json.Marshal(map[string]any{
				"turn": map[string]any{"id": "turn-settle-1", "status": "inProgress", "items": []any{}},
			})
			return protocol.Response{ID: req.ID, Result: b}, nil
		default:
			return protocol.Response{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
		}
	}

	stateDir := filepath.Join(tmp, "state")
	client := protocol.NewClient(tr)
	proc := appserver.NewProcessFromClient(client)
	svc, err := New(Options{
		StateDir: stateDir,
		ProcessFactory: func(context.Context) (*appserver.Process, string, error) {
			return proc, "/opt/homebrew/bin/codex", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	proj, _, err := svc.AddProject("SettleRepo", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "Settle Target", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	// Pinning then settling clears pin state cleanly.
	if sess, _, err = svc.SetSessionPinned(sess.ID, true); err != nil {
		t.Fatal(err)
	}
	if sess.PinnedAt == nil {
		t.Fatalf("expected PinnedAt set, got %+v", sess)
	}
	if sess, _, err = svc.SetSessionSettled(sess.ID, true); err != nil {
		t.Fatal(err)
	}
	if sess.SettledAt == nil || sess.PinnedAt != nil || sess.PinOrderKey != "" {
		t.Fatalf("expected SettledAt set and Pin cleared, got %+v", sess)
	}

	// Reload from disk preserves settled state.
	svc2, err := New(Options{
		StateDir: stateDir,
		ProcessFactory: func(context.Context) (*appserver.Process, string, error) {
			return proc, "/opt/homebrew/bin/codex", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc2.Close()
	snap2 := svc2.Index()
	if len(snap2.Sessions) != 1 || snap2.Sessions[0].SettledAt == nil {
		t.Fatalf("reloaded SettledAt lost: %+v", snap2.Sessions)
	}

	// Sending a new turn on a settled session clears SettledAt and sets TurnStartedAt.
	updated, _, err := svc2.StartTurn(context.Background(), sess.ID, "reopen work", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if updated.SettledAt != nil || updated.TurnStartedAt == nil || updated.Status != "running" {
		t.Fatalf("expected reopened running session with TurnStartedAt, got %+v", updated)
	}

	// Pinning a settled session also clears SettledAt.
	if sess, _, err = svc2.SetSessionSettled(sess.ID, true); err != nil {
		t.Fatal(err)
	}
	if sess, _, err = svc2.SetSessionPinned(sess.ID, true); err != nil {
		t.Fatal(err)
	}
	if sess.SettledAt != nil || sess.PinnedAt == nil {
		t.Fatalf("expected Pin to clear SettledAt, got %+v", sess)
	}

	// Settling an unread failed session clears HasUnread and syncs AckedUnreadKey,
	// even if SettledAt was already populated.
	if _, _, err := svc2.store.UpdateSession(sess.ID, func(st *Session) {
		st.Status = "error"
		st.HasUnread = true
		st.LastUnreadKey = "turn:fail-1"
		st.AckedUnreadKey = ""
	}); err != nil {
		t.Fatal(err)
	}
	if sess, _, err = svc2.SetSessionSettled(sess.ID, true); err != nil {
		t.Fatal(err)
	}
	if sess.SettledAt == nil || sess.HasUnread || sess.AckedUnreadKey != "turn:fail-1" {
		t.Fatalf("expected SetSessionSettled to clear HasUnread and ack unread key, got %+v", sess)
	}
	// Re-settling an already-settled session that still has HasUnread=true still clears HasUnread.
	if _, _, err := svc2.store.UpdateSession(sess.ID, func(st *Session) {
		st.HasUnread = true
		st.LastUnreadKey = "turn:fail-2"
	}); err != nil {
		t.Fatal(err)
	}
	if sess, _, err = svc2.SetSessionSettled(sess.ID, true); err != nil {
		t.Fatal(err)
	}
	if sess.HasUnread || sess.AckedUnreadKey != "turn:fail-2" {
		t.Fatalf("expected re-settling settled session with unread to clear HasUnread, got %+v", sess)
	}
}

func TestStartTurnCompletionAndInterruptRaces(t *testing.T) {
	tmp := t.TempDir()
	settleAgentServiceState(t)
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	tr := &mockTransport{}
	client := protocol.NewClient(tr, protocol.WithHandlerErrorCallback(func(method string, err error) {
		t.Errorf("protocol error %s: %v", method, err)
	}))
	proc := appserver.NewProcessFromClient(client)

	mockThreadWire := func(id string) map[string]any {
		return map[string]any{
			"id": id, "projectId": nil, "sessionId": "sess-race", "cliVersion": "1.0.0", "createdAt": 1700000000, "cwd": repoDir,
			"modelProvider": "openai", "preview": "", "source": "exec",
			"status": map[string]any{"type": "idle"}, "turns": []any{}, "updatedAt": 1700000000,
			"ephemeral": false,
		}
	}

	var (
		turnNum           int
		inFlightEntered   = make(chan struct{}, 1)
		allowTurn2Return  = make(chan struct{})
		interruptRecorded = make(chan string, 2)
		turnDoneEvents    = make(chan SessionEvent, 8)
		svcRef            *Service
	)
	tr.onSend = func(ctx context.Context, req protocol.Request) (protocol.Response, error) {
		switch req.Method {
		case "thread/start":
			b, _ := json.Marshal(map[string]any{
				"approvalPolicy": "on-request", "approvalsReviewer": "user", "cwd": repoDir,
				"model": "gpt-5.4", "modelProvider": "openai",
				"sandbox": map[string]any{"type": "workspaceWrite"},
				"thread":  mockThreadWire("thr-race"),
			})
			return protocol.Response{ID: req.ID, Result: b}, nil
		case "turn/start":
			turnNum++
			if turnNum == 1 {
				// Emit turn/started + item/started + turn/completed (with DurationMs > 0) BEFORE turn/start returns!
				tr.emitNotify(context.Background(), "turn/started", map[string]any{
					"threadId": "thr-race",
					"turn":     map[string]any{"id": "turn-race-done", "status": "inProgress", "items": []any{}},
				})
				tr.emitNotify(context.Background(), "item/started", map[string]any{
					"threadId": "thr-race", "turnId": "turn-race-done", "startedAtMs": 100,
					"item": map[string]any{"type": "reasoning", "id": "rs-leak", "summary": []any{}, "content": []any{}},
				})
				tr.emitNotify(context.Background(), "turn/completed", map[string]any{
					"threadId": "thr-race",
					"turn":     map[string]any{"id": "turn-race-done", "status": "completed", "durationMs": 320, "items": []any{}},
				})
				// Wait until turn_completed listener finishes before RPC response returns.
				deadline := time.After(2 * time.Second)
			waitLoop:
				for {
					select {
					case ev := <-turnDoneEvents:
						if ev.TurnID == "turn-race-done" {
							break waitLoop
						}
					case <-deadline:
						return protocol.Response{}, fmt.Errorf("timed out waiting for turn_completed listener")
					}
				}
				b, _ := json.Marshal(map[string]any{
					"turn": map[string]any{"id": "turn-race-done", "status": "completed", "items": []any{}},
				})
				return protocol.Response{ID: req.ID, Result: b}, nil
			}
			// Turn 2: hold turn/start in flight so InterruptTurn runs before turnID arrives.
			select {
			case inFlightEntered <- struct{}{}:
			default:
			}
			<-allowTurn2Return
			b, _ := json.Marshal(map[string]any{
				"turn": map[string]any{"id": "turn-race-int", "status": "inProgress", "items": []any{}},
			})
			return protocol.Response{ID: req.ID, Result: b}, nil
		case "turn/interrupt":
			var in struct {
				ThreadID string `json:"threadId"`
				TurnID   string `json:"turnId"`
			}
			_ = json.Unmarshal(req.Params, &in)
			interruptRecorded <- in.TurnID
			go tr.emitNotify(context.Background(), "turn/completed", map[string]any{
				"threadId": in.ThreadID,
				"turn":     map[string]any{"id": in.TurnID, "status": "interrupted", "durationMs": 45, "items": []any{}},
			})
			return protocol.Response{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
		case "thread/read":
			b, _ := json.Marshal(map[string]any{"thread": mockThreadWire("thr-race")})
			return protocol.Response{ID: req.ID, Result: b}, nil
		default:
			return protocol.Response{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
		}
	}

	svc, err := New(Options{
		StateDir: filepath.Join(tmp, "state"),
		ProcessFactory: func(context.Context) (*appserver.Process, string, error) {
			return proc, "/opt/homebrew/bin/codex", nil
		},
		OnSessionEvent: func(ev SessionEvent) {
			if ev.Type == "turn_completed" {
				turnDoneEvents <- ev
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	svcRef = svc
	defer svc.Close()

	proj, _, err := svc.AddProject("RaceRepo", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "Race Session", "", "")
	if err != nil {
		t.Fatal(err)
	}

	// Subcase A: fast turn completes before turn/start returns -> activeTurn & runtime maps stay clean.
	if _, _, err := svc.StartTurn(context.Background(), sess.ID, "fast turn", "", ""); err != nil {
		t.Fatalf("StartTurn 1: %v", err)
	}
	if active := svcRef.activeTurn(sess.ID); active != "" {
		t.Fatalf("expected activeTurn cleared after pre-return completion, got %q", active)
	}
	svcRef.turnRT.runtimeMu.Lock()
	leftTurn := len(svcRef.turnRT.turnStartedAt)
	leftThought := len(svcRef.turnRT.thoughtStartedAt)
	svcRef.turnRT.runtimeMu.Unlock()
	if leftTurn != 0 || leftThought != 0 {
		t.Fatalf("expected runtime timing maps cleaned on completion, got turn=%d thought=%d", leftTurn, leftThought)
	}

	// Subcase B: InterruptTurn called while turn/start RPC is in flight.
	turn2Err := make(chan error, 1)
	go func() {
		_, _, err := svc.StartTurn(context.Background(), sess.ID, "slow turn", "", "")
		turn2Err <- err
	}()
	select {
	case <-inFlightEntered:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for in-flight turn/start")
	}
	if err := svc.InterruptTurn(context.Background(), sess.ID); err != nil {
		t.Fatalf("InterruptTurn while in-flight: %v", err)
	}
	close(allowTurn2Return)
	if err := <-turn2Err; err != nil {
		t.Fatalf("StartTurn 2 failed: %v", err)
	}
	select {
	case tid := <-interruptRecorded:
		if tid != "turn-race-int" {
			t.Fatalf("expected interrupt for turn-race-int, got %q", tid)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("expected deferred turn/interrupt RPC after in-flight turn/start returned")
	}
}

func TestNewServiceRecoversStaleRunningSessions(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	stateDir := filepath.Join(tmp, "state")
	storePath := filepath.Join(stateDir, "agent_store.json")

	st, err := NewStore(storePath)
	if err != nil {
		t.Fatal(err)
	}
	proj, _, _, err := st.AddProject("CrashRepo", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := st.CreateSessionWithSandbox(proj.ID, "Stuck Running", "gpt-5.4", "medium", RuntimeModeWorkspaceWrite)
	if err != nil {
		t.Fatal(err)
	}
	started := time.Now().UnixMilli()
	if _, _, err := st.UpdateSession(sess.ID, func(s *Session) {
		s.Status = "running"
		s.SetActiveNativeThreadID("thr-crashed")
		s.TurnStartedAt = &started
	}); err != nil {
		t.Fatal(err)
	}

	svc, err := New(Options{StateDir: stateDir})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	snap := svc.Index()
	if len(snap.Sessions) != 1 || snap.Sessions[0].Status != "interrupted" || snap.Sessions[0].TurnStartedAt != nil || !snap.Sessions[0].InterruptedByRestart {
		t.Fatalf("expected stale running session recovered to restart-interrupted with nil TurnStartedAt, got %+v", snap.Sessions)
	}

	reopened, err := NewStore(storePath)
	if err != nil {
		t.Fatal(err)
	}
	rs, _, ok := reopened.FindSession(sess.ID)
	if !ok || rs.Status != "interrupted" || rs.TurnStartedAt != nil || !rs.InterruptedByRestart {
		t.Fatalf("expected recovered restart-interrupted state persisted on disk, got %+v ok=%v", rs, ok)
	}
}

// Reopen just the durable session metadata, as a fresh server would after losing its runtime.
func checkBackgroundRestartFromDisk(t *testing.T, svc *Service, sessionID string, wantStatus string, wantContinue bool) {
	t.Helper()
	stateDir := t.TempDir()
	srcDB, err := kongdb.OpenStateDir(svc.stateDir)
	if err != nil {
		t.Fatal(err)
	}
	st, err := srcDB.LoadAgentStore()
	_ = srcDB.Close()
	if err != nil {
		t.Fatal(err)
	}
	copyDB, err := kongdb.OpenStateDir(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := copyDB.SaveAgentStore(st); err != nil {
		_ = copyDB.Close()
		t.Fatal(err)
	}
	_ = copyDB.Close()
	restarted, err := New(Options{StateDir: stateDir})
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	got, _, found := restarted.store.FindSession(sessionID)
	if !found || got.Status != wantStatus || got.InterruptedByRestart != wantContinue || got.HasActiveWork() || got.TurnStartedAt != nil {
		t.Errorf("after restart: status=%q continue=%v active=%v started=%v, want status=%q continue=%v and no live work",
			got.Status, got.InterruptedByRestart, got.HasActiveWork(), got.TurnStartedAt, wantStatus, wantContinue)
	}
}

func TestProviderBackgroundWorkRestartRecovery(t *testing.T) {
	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	proj, _, err := svc.AddProject("Background recovery", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "Build", "", "")
	if err != nil {
		t.Fatal(err)
	}
	provider := &stubBgCountProviderSession{}
	svc.providers.providerMu.Lock()
	svc.providers.providerSessions[sess.ID] = &managedProviderSession{ps: provider}
	svc.providers.providerMu.Unlock()
	setCount := func(n int32) {
		provider.bgCount.Store(n)
		svc.handleDriverSessionEvent(sess.ID, SessionEvent{Type: "background_tasks_changed", BackgroundTaskCount: int(n)})
	}

	setCount(2)
	svc.handleDriverSessionEvent(sess.ID, SessionEvent{Type: "turn_completed", TurnID: "t1", Status: "completed"})
	setCount(1)
	checkBackgroundRestartFromDisk(t, svc, sess.ID, "interrupted", true)
	setCount(0)
	checkBackgroundRestartFromDisk(t, svc, sess.ID, "idle", false)

	setCount(1)
	svc.setSessionAwaitingInput(sess.ID, true)
	checkBackgroundRestartFromDisk(t, svc, sess.ID, "interrupted", false)
	svc.setSessionAwaitingInput(sess.ID, false)
	if err := svc.Close(); err != nil {
		t.Fatal(err)
	}
	checkBackgroundRestartFromDisk(t, svc, sess.ID, "interrupted", true)
}

func TestStartTurnConsumesRestartInterruptionMarker(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	stateDir := filepath.Join(tmp, "state")
	st, err := NewStore(filepath.Join(stateDir, "agent_store.json"))
	if err != nil {
		t.Fatal(err)
	}
	proj, _, _, err := st.AddProject("RestartRepo", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := st.CreateSession(proj.ID, "Restarted Session", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.UpdateSession(sess.ID, func(s *Session) {
		s.Status = "interrupted"
		s.InterruptedByRestart = true
	}); err != nil {
		t.Fatal(err)
	}

	svc, err := New(Options{StateDir: stateDir})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	svc.consumeRestartInterruption(sess.ID)
	got, _, ok := svc.store.FindSession(sess.ID)
	if !ok || got.InterruptedByRestart {
		t.Fatalf("restart marker should be consumed before the next turn, got %+v ok=%v", got, ok)
	}
}

func TestRecoveryDoesNotMarkManualStopOrErrorAsRestart(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	stateDir := filepath.Join(tmp, "state")
	st, err := NewStore(filepath.Join(stateDir, "agent_store.json"))
	if err != nil {
		t.Fatal(err)
	}
	proj, _, _, err := st.AddProject("ExistingEndStates", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	stopped, _, err := st.CreateSession(proj.ID, "Stopped", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	failed, _, err := st.CreateSession(proj.ID, "Failed", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	waiting, _, err := st.CreateSession(proj.ID, "Waiting", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.UpdateSession(stopped.ID, func(s *Session) { s.Status = "interrupted" }); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.UpdateSession(failed.ID, func(s *Session) {
		s.Status = "error"
		s.LastError = "ordinary failure"
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.UpdateSession(waiting.ID, func(s *Session) {
		s.Status = "running"
		s.AwaitingInput = true
	}); err != nil {
		t.Fatal(err)
	}

	svc, err := New(Options{StateDir: stateDir})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	snap := svc.Index()
	for _, sess := range snap.Sessions {
		if sess.ID == waiting.ID {
			if sess.Status != "interrupted" || sess.InterruptedByRestart || sess.AwaitingInput {
				t.Fatalf("waiting session should recover as manually resumable, got %+v", sess)
			}
			continue
		}
		if sess.InterruptedByRestart {
			t.Fatalf("manual stop/error session %s must not be marked as restart-interrupted", sess.ID)
		}
	}
}

func TestAwaitingInputPersistsAcrossPendingRequestLifecycle(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	st, err := NewStore(filepath.Join(tmp, "agent_store.json"))
	if err != nil {
		t.Fatal(err)
	}
	proj, _, _, err := st.AddProject("WaitingRepo", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := st.CreateSession(proj.ID, "Waiting Session", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	svc := &Service{
		store: st,
		reqs: pendingRequestStore{
			pendingReqs: make(map[string]*pendingRequestEntry),
		},
	}
	waitDone := make(chan error, 1)
	go func() {
		_, err := svc.waitPendingRequest(context.Background(), PendingRequest{
			ID:        "req-waiting",
			SessionID: sess.ID,
			Kind:      PendingRequestUserInput,
		}, "cancelled", func(RequestDecision) (any, string, error) {
			return "ok", "answered", nil
		})
		waitDone <- err
	}()

	awaitSessionFlag := func(want bool) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			got, _, ok := st.FindSession(sess.ID)
			if ok && got.AwaitingInput == want {
				return
			}
			time.Sleep(time.Millisecond)
		}
		got, _, ok := st.FindSession(sess.ID)
		t.Fatalf("AwaitingInput = %v (ok=%v), want %v", got.AwaitingInput, ok, want)
	}
	awaitSessionFlag(true)
	if err := svc.RespondRequest(context.Background(), sess.ID, "req-waiting", RequestDecision{}); err != nil {
		t.Fatal(err)
	}
	awaitSessionFlag(false)
	select {
	case err := <-waitDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("pending request did not finish")
	}
}

func TestHydrateSessionSingleTurnBudgetAndProcessError(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	stateDir := filepath.Join(tmp, "state")

	// Subcase A: missing codex binary returns error when session has ThreadID.
	st, err := NewStore(filepath.Join(stateDir, "agent_store.json"))
	if err != nil {
		t.Fatal(err)
	}
	proj, _, _, err := st.AddProject("HydrateRepo", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sessErr, _, err := st.CreateSessionWithSandbox(proj.ID, "Broken Hydrate", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.UpdateSession(sessErr.ID, func(s *Session) {
		s.SetActiveNativeThreadID("thr-broken")
	}); err != nil {
		t.Fatal(err)
	}

	svcBroken, err := New(Options{
		StateDir: stateDir,
		ProcessFactory: func(context.Context) (*appserver.Process, string, error) {
			return nil, "", fmt.Errorf("codex binary missing")
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svcBroken.Close()

	if _, err := svcBroken.HydrateSession(context.Background(), sessErr.ID); err == nil {
		t.Fatal("expected HydrateSession error when ThreadID is non-empty and process fails to start")
	}

	// Subcase B: single oversized turn (> 1.1 MiB) is trimmed strictly below hydrateBudgetBytes.
	hugeText := strings.Repeat("Z", 600*1024)
	hugeOutput := strings.Repeat("out-line\n", 12*1024) // ~108 KiB each before item truncation
	cmdItems := make([]any, 0, 82)
	cmdItems = append(cmdItems, map[string]any{
		"type": "userMessage", "id": "u-big",
		"content": []any{map[string]any{"type": "text", "text": hugeText}},
	})
	for i := range 80 {
		cmdItems = append(cmdItems, map[string]any{
			"type": "commandExecution", "id": fmt.Sprintf("cmd-%02d", i),
			"command":          fmt.Sprintf("echo step-%02d", i),
			"cwd":              repoDir,
			"commandActions":   []any{},
			"aggregatedOutput": hugeOutput,
			"status":           "completed",
		})
	}
	cmdItems = append(cmdItems, map[string]any{
		"type": "agentMessage", "id": "a-big", "text": hugeText,
	})

	tr := &mockTransport{}
	tr.onSend = func(ctx context.Context, req protocol.Request) (protocol.Response, error) {
		if req.Method == "thread/read" {
			b, _ := json.Marshal(map[string]any{
				"thread": map[string]any{
					"id": "thr-big", "projectId": nil, "sessionId": "sess-big", "cliVersion": "1.0.0", "createdAt": 1700000000,
					"cwd": repoDir, "modelProvider": "openai", "preview": "", "source": "exec",
					"status": map[string]any{"type": "idle"}, "updatedAt": 1700000000, "ephemeral": false,
					"turns": []any{
						map[string]any{"id": "turn-big", "status": "completed", "items": cmdItems},
					},
				},
			})
			return protocol.Response{ID: req.ID, Result: b}, nil
		}
		return protocol.Response{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
	}
	client := protocol.NewClient(tr)
	proc := appserver.NewProcessFromClient(client)
	svcBig, err := New(Options{
		StateDir: filepath.Join(tmp, "state-big"),
		ProcessFactory: func(context.Context) (*appserver.Process, string, error) {
			return proc, "/opt/homebrew/bin/codex", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svcBig.Close()

	projBig, _, err := svcBig.AddProject("BigRepo", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sessBig, _, err := svcBig.CreateSession(projBig.ID, "Huge Turn", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svcBig.store.UpdateSession(sessBig.ID, func(s *Session) {
		s.SetActiveNativeThreadID("thr-big")
	}); err != nil {
		t.Fatal(err)
	}

	hyd, err := svcBig.HydrateSession(context.Background(), sessBig.ID)
	if err != nil {
		t.Fatalf("HydrateSession huge single turn: %v", err)
	}
	encoded, err := json.Marshal(hyd)
	if err != nil {
		t.Fatal(err)
	}
	if !hyd.Truncated || len(hyd.Turns) != 1 || len(encoded) > hydrateBudgetBytes {
		t.Fatalf("expected truncated single turn <= %d bytes, got truncated=%v turns=%d bytes=%d", hydrateBudgetBytes, hyd.Truncated, len(hyd.Turns), len(encoded))
	}
}

func TestTrimHydrateResultToBudgetBinarySearchMatchesMinimumDrop(t *testing.T) {
	makeTurns := func(n int) []HydrateTurn {
		turns := make([]HydrateTurn, n)
		for i := range turns {
			turns[i] = HydrateTurn{
				TurnID: fmt.Sprintf("turn-%02d", i),
				Status: "completed",
				Items: []TurnItem{
					{ID: fmt.Sprintf("u-%02d", i), Kind: "user", Text: strings.Repeat("x", 1024)},
					{ID: fmt.Sprintf("a-%02d", i), Kind: "assistant", Text: strings.Repeat("y", 2048)},
				},
			}
		}
		return turns
	}

	full := HydrateResult{
		Session: Session{ID: "sess-budget", Title: "Budget Test", Status: "idle"},
		Turns:   makeTurns(20),
	}
	totalSz, ok := fullHydrateResultSize(&full)
	if !ok {
		t.Fatal("failed to marshal full HydrateResult")
	}

	for _, budgetFrac := range []int{25, 50, 75, 95} {
		budget := (totalSz * budgetFrac) / 100

		// Compute reference minimum drop linearly.
		ref := HydrateResult{
			Session: full.Session,
			Turns:   makeTurns(20),
		}
		for len(ref.Turns) > 1 {
			if sz, _ := fullHydrateResultSize(&ref); sz <= budget {
				break
			}
			ref.Turns = ref.Turns[1:]
			ref.Truncated = true
		}

		got := HydrateResult{
			Session: full.Session,
			Turns:   makeTurns(20),
		}
		trimHydrateResultToBudget(&got, budget)
		if got.Truncated != ref.Truncated || len(got.Turns) != len(ref.Turns) || got.Turns[0].TurnID != ref.Turns[0].TurnID {
			t.Fatalf("budget %d (%d%%): got turns=%d first=%s, want turns=%d first=%s",
				budget, budgetFrac, len(got.Turns), got.Turns[0].TurnID, len(ref.Turns), ref.Turns[0].TurnID)
		}
	}
}

func TestServiceSetSessionUnreadLifecycle(t *testing.T) {
	tmp := t.TempDir()
	settleAgentServiceState(t)
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	mockThreadWire := func(id string) map[string]any {
		return map[string]any{
			"id": id, "projectId": nil, "sessionId": "sess-unread", "cliVersion": "1.0.0",
			"createdAt": 1700000000, "cwd": repoDir, "modelProvider": "openai", "preview": "",
			"source": "exec", "status": map[string]any{"type": "idle"}, "turns": []any{},
			"updatedAt": 1700000000, "ephemeral": false,
		}
	}
	tr := &mockTransport{}
	tr.onSend = func(ctx context.Context, req protocol.Request) (protocol.Response, error) {
		switch req.Method {
		case "thread/start":
			b, _ := json.Marshal(map[string]any{
				"approvalPolicy":    "on-request",
				"approvalsReviewer": "user",
				"cwd":               repoDir,
				"model":             "gpt-5.4",
				"modelProvider":     "openai",
				"sandbox":           map[string]any{"type": "workspaceWrite"},
				"thread":            mockThreadWire("thr-unread"),
			})
			return protocol.Response{ID: req.ID, Result: b}, nil
		case "turn/start":
			b, _ := json.Marshal(map[string]any{
				"turn": map[string]any{"id": "turn-unread-run", "status": "inProgress", "items": []any{}},
			})
			return protocol.Response{ID: req.ID, Result: b}, nil
		default:
			return protocol.Response{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
		}
	}

	stateDir := filepath.Join(tmp, "state")
	client := protocol.NewClient(tr)
	proc := appserver.NewProcessFromClient(client)
	svc, err := New(Options{
		StateDir: stateDir,
		ProcessFactory: func(context.Context) (*appserver.Process, string, error) {
			return proc, "/opt/homebrew/bin/codex", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	proj, _, err := svc.AddProject("UnreadRepo", repoDir)
	if err != nil {
		svc.Close()
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "Unread Target", "gpt-5.4", "medium")
	if err != nil {
		svc.Close()
		t.Fatal(err)
	}
	oldUpdatedAt := sess.UpdatedAt - 48*3600*1000
	if _, _, _, err := svc.store.UpdateSessionAny(sess.ID, false, func(st *Session) bool {
		st.UpdatedAt = oldUpdatedAt
		st.CreatedAt = oldUpdatedAt
		st.LastUnreadKey = "turn:old"
		st.AckedUnreadKey = "turn:old"
		return true
	}); err != nil {
		svc.Close()
		t.Fatal(err)
	}

	// 1. Mark read session unread preserves UpdatedAt and persists across Store reload.
	marked, _, err := svc.SetSessionUnread(sess.ID, true)
	if err != nil {
		svc.Close()
		t.Fatal(err)
	}
	if !marked.HasUnread || marked.ManualUnreadAt == 0 || !marked.IsManuallyUnread() || marked.UpdatedAt != oldUpdatedAt {
		svc.Close()
		t.Fatalf("unexpected manual unread session: %+v (want UpdatedAt=%d)", marked, oldUpdatedAt)
	}
	if err := svc.Close(); err != nil {
		t.Fatal(err)
	}

	client2 := protocol.NewClient(tr)
	proc2 := appserver.NewProcessFromClient(client2)
	svc2, err := New(Options{
		StateDir: stateDir,
		ProcessFactory: func(context.Context) (*appserver.Process, string, error) {
			return proc2, "/opt/homebrew/bin/codex", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc2.Close()

	reloaded, _, ok := svc2.FindSession(sess.ID)
	if !ok || !reloaded.HasUnread || reloaded.ManualUnreadAt == 0 || !reloaded.IsManuallyUnread() {
		t.Fatalf("expected manual unread state to survive store reload, got ok=%v sess=%+v", ok, reloaded)
	}

	// 2. Mark unread session read clears HasUnread & ManualUnreadAt and keeps AckedUnreadKey.
	cleared, _, err := svc2.SetSessionUnread(sess.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if cleared.HasUnread || cleared.ManualUnreadAt != 0 || cleared.IsManuallyUnread() || cleared.AckedUnreadKey != "turn:old" {
		t.Fatalf("expected SetSessionUnread(false) to clear unread and keep AckedUnreadKey, got %+v", cleared)
	}
	if _, _, err := svc2.SetSessionUnread(sess.ID, true); err != nil {
		t.Fatal(err)
	}
	cleared2, _, err := svc2.MarkSessionRead(sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if cleared2.HasUnread || cleared2.ManualUnreadAt != 0 || cleared2.AckedUnreadKey != "turn:old" {
		t.Fatalf("expected MarkSessionRead to clear manual unread, got %+v", cleared2)
	}

	// 3. Settling clears manual unread; marking a settled session unread reopens it while keeping UpdatedAt.
	if _, _, err := svc2.SetSessionUnread(sess.ID, true); err != nil {
		t.Fatal(err)
	}
	settled, _, err := svc2.SetSessionSettled(sess.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	if settled.SettledAt == nil || settled.HasUnread || settled.ManualUnreadAt != 0 {
		t.Fatalf("expected SetSessionSettled to clear manual unread, got %+v", settled)
	}
	settledUpdatedAt := settled.UpdatedAt
	reopened, _, err := svc2.SetSessionUnread(sess.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.SettledAt != nil || !reopened.HasUnread || reopened.ManualUnreadAt == 0 || reopened.UpdatedAt != settledUpdatedAt {
		t.Fatalf("expected SetSessionUnread(true) on settled session to reopen without touching UpdatedAt, got %+v", reopened)
	}

	// 4. Starting a turn marks session running and clears manual unread; marking a running session unread is a no-op.
	running, _, err := svc2.StartTurn(context.Background(), sess.ID, "work", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if running.Status != "running" || running.HasUnread || running.ManualUnreadAt != 0 {
		t.Fatalf("expected StartTurn to clear manual unread, got %+v", running)
	}
	stillRunning, _, err := svc2.SetSessionUnread(sess.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	if stillRunning.HasUnread || stillRunning.ManualUnreadAt != 0 {
		t.Fatalf("expected SetSessionUnread(true) on running session to be a no-op, got %+v", stillRunning)
	}

	// Complete the turn, mark read, then verify stale thread/readState/changed does not clear manual unread.
	tr.emitNotify(context.Background(), "turn/completed", map[string]any{
		"threadId": "thr-unread",
		"turn":     map[string]any{"id": "turn-unread-run", "status": "completed", "items": []any{}},
	})
	deadline := time.Now().Add(2 * time.Second)
	for {
		cur, _, ok := svc2.FindSession(sess.ID)
		if ok && cur.Status == "idle" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for turn/completed")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, _, err := svc2.MarkSessionRead(sess.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc2.SetSessionUnread(sess.ID, true); err != nil {
		t.Fatal(err)
	}
	tr.emitNotify(context.Background(), "thread/readState/changed", map[string]any{
		"threadId": "thr-unread",
		"readState": map[string]any{
			"revision":    "r-acked",
			"firstUnread": map[string]any{"type": "turn", "turnId": "turn-unread-run"},
		},
	})
	time.Sleep(30 * time.Millisecond)
	if cur, _, ok := svc2.FindSession(sess.ID); !ok || !cur.HasUnread || !cur.IsManuallyUnread() {
		t.Fatalf("expected acked thread/readState/changed to preserve manual unread, got %+v", cur)
	}
	tr.emitNotify(context.Background(), "thread/readState/changed", map[string]any{
		"threadId":  "thr-unread",
		"readState": map[string]any{"revision": "r-empty"},
	})
	time.Sleep(30 * time.Millisecond)
	if cur, _, ok := svc2.FindSession(sess.ID); !ok || !cur.HasUnread || !cur.IsManuallyUnread() {
		t.Fatalf("expected empty thread/readState/changed to preserve manual unread, got %+v", cur)
	}
	if _, _, _, err := svc2.store.UpdateSessionAny(sess.ID, false, func(st *Session) bool {
		st.AckedUnreadKey = "turn:turn-stale-ack"
		return true
	}); err != nil {
		t.Fatal(err)
	}
	tr.emitNotify(context.Background(), "thread/readState/changed", map[string]any{
		"threadId": "thr-unread",
		"readState": map[string]any{
			"revision":    "r-stale-ack",
			"firstUnread": map[string]any{"type": "turn", "turnId": "turn-stale-ack"},
		},
	})
	time.Sleep(30 * time.Millisecond)
	cur, _, ok := svc2.FindSession(sess.ID)
	if !ok || !cur.HasUnread || !cur.IsManuallyUnread() {
		t.Fatalf("expected stale thread/readState/changed to preserve manual unread, got %+v", cur)
	}

	// 5. Archived session returns ErrSessionNotFound on SetSessionUnread(true).
	if _, err := svc2.ArchiveSession(context.Background(), sess.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc2.SetSessionUnread(sess.ID, true); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("expected ErrSessionNotFound for archived session, got %v", err)
	}
}
